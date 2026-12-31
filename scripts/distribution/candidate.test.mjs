import assert from 'node:assert/strict';
import fs from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';
import { extractBundle } from './bundle.mjs';
import { commit, fixture, hash, save, version } from './candidate-fixture.mjs';

const json = file => JSON.parse(fs.readFileSync(file));

test('a malformed supplied inventory fails locally rather than being advertised as a release attachment', t => {
  const { run, native } = fixture(t);
  const dir = join(native[1], 'sboms');
  fs.mkdirSync(dir);
  save(join(dir, 'panel-linux-amd64.spdx.json'), { spdxVersion: 'SPDX-2.3', packages: [] });
  const result = run();
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Invalid SPDX inventory: panel-linux-amd64/);
});
test('runtime rehearsal refuses missing native sandbox evidence before touching Docker', t => {
  const { run } = fixture(t);
  const result = run('--runtime', 'linux/amd64');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /linux\/amd64.*native.*evidence/);
});
test('assembly refuses corrupt layer bytes even when all descriptors and config IDs still match', t => {
  const { native, run } = fixture(t);
  fs.writeFileSync(join(native[1], 'panel', 'blobs', 'sha256', hash(Buffer.alloc(10240)).slice(7)), Buffer.alloc(10240, 1));
  assert.match(run().stderr, /layer digest mismatch/);
});

test('candidate ZIPs and sorted OCI indexes preserve native identities, not temporary build tags', t => {
  const { root, out, reports, run } = fixture(t);
  const result = run();
  assert.equal(result.status, 0, result.stderr);
  const file = name => join(out, 'assets', name);
  const manifest = json(file('release.json'));
  assert.deepEqual(manifest.platforms, ['linux/amd64', 'linux/arm64']);
  assert.deepEqual(extractBundle(file(`simulsys-deploy-${version}.zip`), 'linux/amd64', join(root, 'deploy')).manifest, manifest);
  const evidence = json(join(out, 'rehearsal.json'));
  assert.equal(evidence.commit, commit);
  assert.deepEqual(evidence.inspections.map(({ bundle, platform, mode }) => [bundle, platform, mode]),
    manifest.platforms.flatMap(platform => ['online', 'offline'].map(kind => [kind, platform, 'candidate-inspection'])));
  assert.deepEqual(evidence.runtime, []);
  assert.deepEqual(evidence.pending.native, manifest.platforms);
  assert.deepEqual(evidence.pending.runtime, manifest.platforms);
  assert.ok(evidence.pending.attachments.includes('attachments.sigstore.json'));
  for (const [name, source] of Object.entries({
    'README.md': 'docs/distribution.md', LICENSE: 'LICENSE',
    'THIRD-PARTY-NOTICES.md': 'THIRD-PARTY-NOTICES.md', 'init.sh': 'scripts/distribution/init.sh',
    'init.ps1': 'scripts/distribution/init.ps1'
  })) {
    assert.equal(fs.readFileSync(join(root, 'deploy', name), 'utf8'), fs.readFileSync(source, 'utf8').replaceAll('\r\n', '\n'));
  }
  for (const report of reports) {
    const arch = report.platform.slice(6);
    const zip = file(`simulsys-offline-${version}-linux-${arch}.zip`);
    const { images } = extractBundle(zip, report.platform, join(root, `deploy-${arch}`));
    for (const [service, image] of Object.entries(images)) {
      assert.equal(image.id, report.images[service].id);
      assert.equal(image.digest, report.images[service].digest);
      if (['caddy', 'postgres'].includes(service)) continue;
      const subject = `${service}-linux-${arch}`;
      assert.ok(evidence.pending.attachments.includes(`${subject}.spdx.json`));
      assert.ok(evidence.pending.attachments.includes(`${subject}.provenance.sigstore.json`));
      assert.ok(evidence.pending.attachments.includes(`${subject}.sbom.sigstore.json`));
      assert.ok(evidence.pending.attachments.includes(`${service}-index.provenance.sigstore.json`));
      const layout = join(out, 'oci', service);
      const [index] = json(join(layout, 'index.json')).manifests;
      assert.equal(index.digest, image.index);
      const bytes = fs.readFileSync(join(layout, 'blobs', 'sha256', index.digest.slice(7)));
      assert.equal(index.size, bytes.length);
      assert.equal(hash(bytes), image.index);
      assert.deepEqual(JSON.parse(bytes).manifests.map(m => m.digest), reports.toReversed().map(r => r.images[service].digest));
      assert.ok(!bytes.includes('localhost/temporary'));
    }
  }
});
