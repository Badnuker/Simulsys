import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';
import { fixture, hash } from './bundle-fixture.mjs';
import { applyPromotion, pushIndex } from './release-remote.mjs';

function cli(command, assets, manifest, env = {}) {
  return spawnSync(process.execPath, [join(import.meta.dirname, 'release.mjs'), command, assets,
    manifest.version, manifest.commit, 'amd64,arm64'], { encoding: 'utf8', env: { ...process.env, ...env } });
}

const env = { GH_TOKEN: 'test', GITHUB_REPOSITORY: 'Badnuker/Simulsys', GITHUB_ACTOR: 'maintainer' };

test('conflicting SHA reservation blocks even an untagged index push', async t => {
  const { root, manifest } = fixture(t);
  const image = manifest.images.panel;
  const bytes = JSON.stringify({ schemaVersion: 2, manifests: Object.values(image.platforms) });
  writeFileSync(join(root, 'index.json'), bytes);
  image.indexDigest = `sha256:${hash(bytes)}`;
  const conflict = `sha256:${'e'.repeat(64)}`;
  async function fetch(url, options) {
    if (String(url).includes('/token?')) return Response.json({ token: 'scoped' });
    if (options.method !== 'HEAD') throw new Error('Unexpected mutation');
    if (String(url).endsWith(`/${image.indexDigest}`)) return new Response(null, { headers: { 'docker-content-digest': image.indexDigest } });
    return String(url).endsWith(`/sha-${manifest.commit}`)
      ? new Response(null, { headers: { 'docker-content-digest': conflict } })
      : new Response(null, { status: 404 });
  }
  await assert.rejects(pushIndex(root, image, { env: { ...env, GITHUB_SHA: manifest.commit }, fetch }), /Conflicting image tag/);
});

test('never overwrite a channel whose previous digest changed after planning', async () => {
  const digest = `sha256:${'a'.repeat(64)}`;
  const other = `sha256:${'b'.repeat(64)}`;
  const tag = { repository: 'ghcr.io/badnuker/simulsys/panel', tag: 'alpha', digest, from: null };
  async function fetch(url, options) {
    if (String(url).includes('/token?')) return Response.json({ token: 'scoped' });
    if (options.method === 'HEAD') return new Response(null, { headers: { 'docker-content-digest': other } });
    throw new Error('Unexpected registry request');
  }
  await assert.rejects(applyPromotion({ action: 'advance-alpha', tags: [tag] }, '.', { env, fetch }), /changed.*alpha/);
});

test('a finished upload cannot be discarded as a failed zero-byte starter', async () => {
  const plan = { action: 'discard-starters', releaseId: 3, starters: [{ id: 7, name: 'release.json' }] };
  async function fetch(url, options) {
    if (options.method !== 'GET') throw new Error('Unexpected release mutation');
    if (url.endsWith('/releases/3')) return Response.json({ draft: true });
    return Response.json({ id: 7, name: 'release.json', state: 'uploaded', size: 42 });
  }
  await assert.rejects(applyPromotion(plan, '.', { env, fetch }), /starter changed/);
});
test('a fork or branch cannot start GHCR writes even for a valid release manifest', t => {
  const { root, manifest } = fixture(t);
  for (const [repo, ref] of [['someone/Simulsys', 'refs/heads/main'], ['Badnuker/Simulsys', 'refs/heads/other']]) {
    const result = cli('push', root, manifest, { GITHUB_REPOSITORY: repo, GITHUB_SHA: manifest.commit,
      GITHUB_WORKFLOW_REF: `${repo}/.github/workflows/release.yml@${ref}`,
      GITHUB_EVENT_NAME: 'workflow_dispatch', GITHUB_REF: ref, GH_TOKEN: '' });
    assert.match(result.stderr, /manual release on upstream main/);
  }
});

test('cannot seal attachments with absent or empty SPDX inventories', t => {
  const { root, manifest } = fixture(t);
  const name = 'panel-linux-amd64.spdx.json';
  assert.match(cli('seal', root, manifest).stderr, /panel-linux-amd64.spdx.json/);
  writeFileSync(join(root, name), JSON.stringify({ spdxVersion: 'SPDX-2.3', packages: [] }));
  assert.match(cli('seal', root, manifest).stderr, /Invalid SPDX inventory/);
});

test('every native child has its own SPDX subject; indexes also get provenance', t => {
  const { root, manifest } = fixture(t);
  const result = cli('subjects', root, manifest);
  assert.equal(result.status, 0, result.stderr);
  const { include } = JSON.parse(result.stdout);
  assert.equal(include.length, 9);
  for (const service of ['go-judge', 'judge-node', 'panel']) {
    const image = manifest.images[service];
    const selected = include.filter(x => x.repository === image.repository);
    assert.ok(selected.some(x => !x.sbom && x.digest === image.indexDigest));
    for (const [platform, child] of Object.entries(image.platforms)) {
      assert.ok(selected.some(x => x.sbom === `${service}-${platform.replace('/', '-')}.spdx.json` && x.digest === child.digest));
    }
  }
});
