import assert from 'node:assert/strict';
import { execFile, execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { createServer } from 'node:http';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';

const version = 'v0.1.0-alpha.2';
const commit = execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
const services = ['panel', 'judge-node', 'go-judge', 'postgres', 'caddy'];
const platforms = ['linux/amd64', 'linux/arm64'];
const oci = 'application/vnd.oci.image.';

function sha256(bytes) {
  return createHash('sha256').update(bytes).digest('hex');
}

function cli(...args) {
  return spawnSync(process.execPath, [path.join(import.meta.dirname, 'manifest.mjs'), ...args], {
    encoding: 'utf8',
  });
}

function write(file, value) {
  fs.writeFileSync(file, JSON.stringify(value));
  return file;
}

function fixture(t, mutate = () => {}) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'simulsys-manifest-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const images = {};
  const expected = {};
  for (const service of services) {
    const layout = path.join(root, service);
    const blobs = path.join(layout, 'blobs', 'sha256');
    fs.mkdirSync(blobs, { recursive: true });
    write(path.join(layout, 'oci-layout'), { imageLayoutVersion: '1.0.0' });
    function blob(mediaType, value) {
      mutate(service, mediaType, value);
      const bytes = Buffer.from(JSON.stringify(value));
      const hash = sha256(bytes);
      fs.writeFileSync(path.join(blobs, hash), bytes);
      return { mediaType, size: bytes.length, digest: `sha256:${hash}` };
    }
    expected[service] = {};
    const manifests = platforms.map((platform) => {
      const [os, architecture] = platform.split('/');
      const config = blob(`${oci}config.v1+json`, {
        os, architecture, rootfs: { type: 'layers', diff_ids: [] },
        config: { Labels: {
          'org.opencontainers.image.title': service,
          'org.opencontainers.image.version': version,
          'org.opencontainers.image.revision': commit,
        } },
      });
      const mediaType = `${oci}manifest.v1+json`;
      const child = blob(mediaType, { schemaVersion: 2, mediaType, config, layers: [] });
      expected[service][platform] = { digest: child.digest, id: config.digest };
      return { ...child, platform: { os, architecture } };
    });
    const mediaType = `${oci}index.v1+json`;
    const index = blob(mediaType, { schemaVersion: 2, mediaType, manifests });
    write(path.join(layout, 'index.json'), { schemaVersion: 2, manifests: [index] });
    const upstream = { postgres: 'docker.io/library/postgres:16-alpine', caddy: 'docker.io/library/caddy:2-alpine' };
    const tag = upstream[service] ?? `localhost:5000/staging/${service}:${version}`;
    images[service] = { ref: `${tag}@${index.digest}`, layout };
  }
  const input = { version, commit, platforms, images };
  const inputs = write(path.join(root, 'inputs.json'), input);
  return { root, input, inputs, expected };
}

test('release.json binds inspected indexes, platform manifests and config IDs to committed sources', (t) => {
  const { inputs, input, expected } = fixture(t);
  const result = cli('create', inputs);
  assert.equal(result.status, 0, result.stderr);
  const release = JSON.parse(result.stdout);
  assert.equal(release.version, version);
  assert.equal(release.commit, commit);
  assert.deepEqual(release.platforms, platforms);
  assert.equal(release.images.panel.repository, 'ghcr.io/badnuker/simulsys/panel');
  assert.equal(release.images.postgres.repository, 'docker.io/library/postgres');
  assert.equal(release.images.caddy.tag, '2-alpine');
  for (const service of services) {
    assert.equal(release.images[service].indexDigest, input.images[service].ref.split('@')[1]);
    assert.deepEqual(release.images[service].platforms['linux/arm64'], {
      ...expected[service]['linux/arm64'], alias: `simulsys-offline/${service}:${version}-arm64`,
    });
  }
  assert.match(release.sidecarSource, /criyle\/go-judge:v\d/);
  const baseline = fs.readFileSync('internal/panel/migrations/0001_baseline.sql', 'utf8');
  assert.equal(release.baseline.sha256, sha256(baseline.replaceAll('\r\n', '\n')));
  const plugin = JSON.parse(fs.readFileSync('plugins/oi_coding/manifest.json'));
  assert.equal(release.plugins[plugin.plugin_id].version, plugin.version);
  assert.ok(release.plugins['builtin.objective'].version);
  assert.ok(release.plugins['builtin.subjective'].version);
});

test('show resolves only the requested role from a complete release, without a registry or Git', (t) => {
  const { root, inputs, input, expected } = fixture(t);
  const manifest = JSON.parse(cli('create', inputs).stdout);
  const file = write(path.join(root, 'release.json'), manifest);
  const show = (...args) => cli('show', file, ...args);
  const node = show('linux/amd64', 'node');
  assert.equal(node.status, 0, node.stderr);
  const images = JSON.parse(node.stdout);
  assert.deepEqual(Object.keys(images).sort(), ['go-judge', 'judge-node']);
  assert.deepEqual(images['judge-node'], {
    ...expected['judge-node']['linux/amd64'],
    online: `ghcr.io/badnuker/simulsys/judge-node:${version}@${input.images['judge-node'].ref.split('@')[1]}`,
    alias: `simulsys-offline/judge-node:${version}-amd64`,
  });
  const panel = JSON.parse(show('linux/arm64', 'panel', '--caddy').stdout);
  assert.deepEqual(JSON.parse(show('linux/arm64', 'panel').stdout), panel);
  assert.deepEqual(Object.keys(panel).sort(), ['caddy', 'panel', 'postgres']);
  assert.equal(panel.postgres.online, input.images.postgres.ref);
  assert.deepEqual(Object.keys(JSON.parse(show('linux/arm64', 'standalone').stdout)).sort(),
    ['go-judge', 'judge-node', 'panel', 'postgres']);
  for (const args of [['linux/amd64', 'node', '--caddy'], ['linux/amd64', 'all'], ['linux/x86', 'panel']]) {
    assert.notEqual(show(...args).status, 0, args.join(' '));
  }
  for (const change of [
    (m) => delete m.images.caddy,
    (m) => delete m.images.postgres.platforms['linux/arm64'],
    (m) => { m.images.panel.indexDigest = 'sha256:123'; },
    (m) => { m.images.panel.tag = 'alpha'; },
    (m) => { m.images.panel.platforms['linux/amd64'].alias = 'other:tag'; },
    (m) => { m.images.panel.platforms['linux/amd64'].online = 'other:tag'; },
    (m) => { m.images.panel.platforms['linux/amd64'].id = m.images.panel.platforms['linux/arm64'].id; },
    (m) => { m.version = 'v0.1.0'; },
    (m) => { m.commit = 'abcdef'; },
    (m) => delete m.plugins['builtin.subjective'],
    (m) => delete m.baseline.sha256,
  ]) {
    const invalid = structuredClone(manifest);
    change(invalid);
    write(file, invalid);
    const result = show('linux/amd64', 'node');
    assert.notEqual(result.status, 0, String(change));
    assert.equal(result.stdout, '');
  }
});

test('create rejects drift in the layout, descriptors, architecture, labels and upstream identity', (t) => {
  const { inputs, input, expected } = fixture(t);
  const reject = (file, message) => {
    const result = cli('create', file);
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, message);
    assert.equal(result.stdout, '');
  };
  const { panel, postgres } = input.images;
  const configFile = path.join(panel.layout, 'blobs', 'sha256', expected.panel['linux/amd64'].id.slice(7));
  fs.appendFileSync(configFile, '\n');
  reject(inputs, /panel.*digest/);
  input.images.panel = input.images['judge-node'];
  reject(write(inputs, input), /panel.*title/);
  input.images.panel = panel;
  write(path.join(panel.layout, 'index.json'), { schemaVersion: 2, manifests: [] });
  reject(write(inputs, input), /panel.*index/);
  const corrupted = [
    ['config', (c) => { c.architecture = 'arm64'; }, /panel.*linux\/amd64/],
    ['config', (c) => { c.config.Labels['org.opencontainers.image.revision'] = 'a'.repeat(40); }, /revision/],
    ['config', (c) => { c.config.Labels['org.opencontainers.image.version'] = 'v0.1.0-alpha.1'; }, /version/],
    ['index', (i) => { i.manifests.pop(); }, /linux\/arm64/],
    ['index', (i) => { i.manifests.push(i.manifests[0]); }, /linux\/amd64/],
    ['index', (i) => { i.manifests[0].digest = 'bad'; }, /digest/],
  ];
  for (const [kind, mutate, message] of corrupted) {
    const sample = fixture(t, (service, mediaType, value) => {
      if (service === 'panel' && mediaType === `${oci}${kind}.v1+json`) mutate(value);
    });
    reject(sample.inputs, message);
  }
  const upstream = fixture(t);
  upstream.input.images.postgres.ref = postgres.ref.replace('docker.io/library', 'localhost/other');
  reject(write(upstream.inputs, upstream.input), /postgres.*repository/);
});

test('a registry digest produces the same release as its unpublished OCI layout', async (t) => {
  const { input, inputs } = fixture(t, (service, type, index) => {
    if (type === `${oci}index.v1+json` && ['panel', 'judge-node', 'go-judge'].includes(service)) {
      index.manifests.pop();
    }
  });
  input.platforms = ['linux/amd64'];
  const { layout, ref } = input.images.panel;
  const published = JSON.parse(cli('create', write(inputs, input)).stdout);
  // Serve the same content-addressed documents through the read-only Distribution endpoints.
  const server = createServer((request, response) => {
    if (request.url === '/v2/') return response.end('{}');
    const match = request.url.match(/^\/v2\/staging\/panel\/(manifests|blobs)\/sha256:([a-f0-9]{64})$/);
    if (!match) return response.writeHead(404).end();
    const bytes = fs.readFileSync(path.join(layout, 'blobs', 'sha256', match[2]));
    response.writeHead(200, {
      'Content-Type': JSON.parse(bytes).mediaType ?? 'application/octet-stream',
      'Content-Length': bytes.length,
      'Docker-Content-Digest': `sha256:${match[2]}`,
    });
    response.end(bytes);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  input.images.panel = ref.replace('localhost:5000', `127.0.0.1:${server.address().port}`);
  const { stdout } = await promisify(execFile)(process.execPath,
    [path.join(import.meta.dirname, 'manifest.mjs'), 'create', write(inputs, input)], { timeout: 10000 });
  assert.deepEqual(JSON.parse(stdout), published);
});

test('verify reinspects direct OCI indexes and reports content drift even for well-formed digests', (t) => {
  const { root, inputs, input } = fixture(t);
  const { layout, ref } = input.images.panel;
  const bytes = fs.readFileSync(path.join(layout, 'blobs', 'sha256', ref.split('sha256:')[1]));
  fs.writeFileSync(path.join(layout, 'index.json'), bytes);
  const release = JSON.parse(cli('create', inputs).stdout);
  const file = write(path.join(root, 'release.json'), release);
  const result = cli('verify', file, inputs);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).commit, commit);
  release.images.panel.platforms['linux/amd64'].id = `sha256:${'e'.repeat(64)}`;
  const mismatch = cli('verify', write(file, release), inputs);
  assert.notEqual(mismatch.status, 0);
  assert.match(mismatch.stderr, /panel.*linux\/amd64.*id/);
  assert.equal(mismatch.stdout, '');
});

test('an amd64-only release cannot publish unqualified custom images from its online index', (t) => {
  const { input, inputs } = fixture(t);
  input.platforms = ['linux/amd64'];
  const result = cli('create', write(inputs, input));
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /panel.*linux\/arm64/);
});
