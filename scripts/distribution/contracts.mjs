// Real external release tools. Only the disposable loopback registry accepts writes.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';
import { fixture, hash, save } from './candidate-fixture.mjs';
import { validateManifest } from './manifest.mjs';
import { checkSBOM, inventory, verifyProof } from './release.mjs';
import { applyPromotion, pushIndex, withRegistryLogin } from './release-remote.mjs';

const json = path => JSON.parse(fs.readFileSync(path));

async function localRegistry(t) {
  const env = Object.fromEntries(Object.entries(process.env).filter(([key]) =>
    !/^DOCKER_(HOST|CONTEXT|DEFAULT_PLATFORM)$/i.test(key)));
  const docker = (...args) => execFileSync('docker', args, { env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim();
  assert.match(docker('context', 'inspect', '--format', '{{.Endpoints.docker.Host}}'), /^(unix:\/\/\/|npipe:\/\/\/\/\.\/pipe\/)/);
  const id = docker('run', '--rm', '-d', '-p', '127.0.0.1::5000',
    'registry:3@sha256:b16f50434f3fc0f545c4b340b166b0d80f229c027859729bff1407396d006586');
  t.after(() => docker('rm', '-fv', id));
  const address = docker('port', id, '5000/tcp');
  assert.match(address, /^127\.0\.0\.1:\d+$/);
  const origin = `http://${address}`;
  const signal = AbortSignal.timeout(10000);
  for (;;) {
    try {
      const response = await fetch(`${origin}/v2/`, { signal, redirect: 'error' });
      assert.equal(response.status, 200);
      return origin;
    } catch (error) {
      if (!['ECONNREFUSED', 'ECONNRESET', 'UND_ERR_SOCKET'].includes(error.cause?.code)) throw error;
      await delay(100, undefined, { signal });
    }
  }
}

test('resume a partial ORAS upload, preserve the entire multiarch graph and never replace reserved tags', async t => {
  const { root, out, run } = fixture(t);
  const result = run();
  assert.equal(result.status, 0, result.stderr);
  const { images, commit, version } = validateManifest(json(join(out, 'release.json')));
  const image = images.panel;
  const layout = join(out, 'oci', 'panel');
  const origin = await localRegistry(t);
  const repo = image.repository.slice('ghcr.io/'.length);
  const destination = `${new URL(origin).host}/${repo}`;
  const shaTag = `sha-${commit}`;
  const login = { ...process.env, RUNNER_TEMP: root, GITHUB_SHA: commit, GITHUB_ACTOR: 'contract', GH_TOKEN: randomUUID() };
  let directory;
  const session = operation => withRegistryLogin(origin, login, async env => {
    directory = env.DOCKER_CONFIG;
    assert.ok(fs.existsSync(join(directory, 'config.json')));
    // ORAS leaves an adjacent lock on Linux but not on every supported OS.
    fs.writeFileSync(join(directory, 'config.json.lock'), '', { flag: 'a' });
    return operation({ env, fetch, connect: () => ({ origin }) });
  });
  const tags = async () => {
    const response = await fetch(`${origin}/v2/${repo}/tags/list`, { redirect: 'error' });
    const listing = await response.json();
    // Distribution only creates the tags directory with the first tag.
    if (response.status === 404 && listing.errors[0].code === 'NAME_UNKNOWN') return [];
    assert.equal(response.status, 200);
    assert.equal(listing.name, repo);
    return (listing.tags ?? []).sort();
  };
  const conflict = { ...images['judge-node'], repository: image.repository };
  const otherLayout = join(out, 'oci', 'judge-node');
  await session(async transport => {
    const oras = (...args) => execFileSync('oras', args, { env: transport.env, encoding: 'utf8' }).trim();
    const resolve = ref => oras('resolve', '--plain-http', `${destination}${ref}`);
    // Stop after one child, as when the upload is interrupted before its index.
    oras('cp', '--from-oci-layout', '--to-plain-http', '--platform', 'linux/amd64', `${layout}@${image.indexDigest}`, destination);
    const child = image.platforms['linux/amd64'].digest;
    assert.equal(resolve(`@${child}`), child);
    await pushIndex(layout, image, transport);
    assert.deepEqual(await tags(), []);
    assert.equal(resolve(`@${image.indexDigest}`), image.indexDigest);
    const restored = join(root, 'restored');
    oras('cp', '--from-plain-http', '--to-oci-layout', `${destination}@${image.indexDigest}`, restored);
    const blobs = dir => join(dir, 'blobs', 'sha256');
    const index = json(join(blobs(restored), image.indexDigest.slice(7)));
    assert.deepEqual(index.manifests.map(m => m.digest), ['linux/amd64', 'linux/arm64'].map(p => image.platforms[p].digest));
    for (const id of fs.readdirSync(blobs(layout))) {
      assert.equal(hash(fs.readFileSync(join(blobs(restored), id))), `sha256:${id}`);
    }

    const promote = (tag, digest = image.indexDigest) => applyPromotion({ action: 'tag-images', tags: [{
      repository: image.repository, tag, digest,
    }] }, out, transport);
    await promote(version);
    assert.deepEqual(await tags(), [version]);
    await assert.rejects(promote(version, conflict.indexDigest), /Registry changed/);
    await assert.rejects(pushIndex(otherLayout, conflict, transport), /Conflicting image tag: .*:v/);
    // A resumed run needs no local blobs once the digest is present.
    fs.renameSync(layout, join(root, 'unavailable'));
    await pushIndex(layout, image, transport);
    await promote(shaTag);
    await pushIndex(layout, image, transport);
    assert.deepEqual(await tags(), [shaTag, version]);
  });
  assert.equal(fs.existsSync(directory), false);
  // A different version cannot repurpose the SHA either. Let the real failure
  // propagate out of the login scope to check its cleanup and error handling.
  await assert.rejects(session(transport => pushIndex(otherLayout, { ...conflict, tag: 'v0.0.0-alpha.1' }, transport)),
    /Conflicting image tag: .*:sha-/);
  assert.equal(fs.existsSync(directory), false);
  assert.deepEqual(await tags(), [shaTag, version]);
  for (const tag of [version, shaTag]) {
    const head = await fetch(`${origin}/v2/${repo}/manifests/${tag}`, {
      method: 'HEAD', redirect: 'error', headers: { Accept: 'application/vnd.oci.image.index.v1+json' },
    });
    assert.equal(head.status, 200);
    assert.equal(head.headers.get('docker-content-digest'), image.indexDigest);
  }
});

test('gh verifies the published Alpha SPDX predicate and rejects a different valid inventory', t => {
  const directory = fs.mkdtempSync(join(tmpdir(), 'simulsys-proof-'));
  t.after(() => fs.rmSync(directory, { recursive: true }));
  const repo = 'Badnuker/Simulsys';
  const version = 'v0.1.0-alpha.2';
  // Pin the source commit and OCI subject via the exact published manifest.
  const pins = {
    'release.json': 'sha256:fb49ed938a3e5ecc6fb3ac1d22b7d6281612282558579b42cd12be6a2d09abf7',
    'panel-linux-amd64.sbom.sigstore.json': 'sha256:01837d8ced65ab536de178778a9adb430d53782759a442c2e80d5f60d955317a',
    'panel-linux-amd64.spdx.json': 'sha256:d85d1bec3c3d07d05832ffd098c82ab6ff5fb4b5ddb1b0a7c7022316f2db3fc4',
  };
  execFileSync('gh', ['release', 'download', version, '--repo', repo, '--dir', directory,
    ...Object.keys(pins).flatMap(name => ['--pattern', name])], { stdio: 'inherit' });
  for (const [name, digest] of Object.entries(pins)) assert.equal(hash(fs.readFileSync(join(directory, name))), digest, name);
  const manifest = validateManifest(json(join(directory, 'release.json')));
  assert.equal(manifest.version, version);
  const proof = inventory(manifest).proofs.find(item => item.sbom === 'panel-linux-amd64.spdx.json');
  const source = { directory, repo, commit: manifest.commit };
  checkSBOM(directory, proof.sbom);
  verifyProof(proof, source);

  const path = join(directory, proof.sbom);
  const changed = json(path);
  changed.packages[0].name += '-changed';
  save(path, changed);
  checkSBOM(directory, proof.sbom);
  assert.throws(() => verifyProof(proof, source), /Proof does not match oci:/);
});
