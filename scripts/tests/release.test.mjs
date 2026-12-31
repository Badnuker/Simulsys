import assert from 'node:assert/strict';
import { test } from 'node:test';
import { fixture, hash } from '../distribution/bundle-fixture.mjs';
import { inventoryMarker } from '../distribution/promotion.mjs';
import { applyPromotion } from '../distribution/release-remote.mjs';
import { inventory } from '../distribution/release.mjs';
import { planRelease, selection } from '../distribution/release-cli.mjs';
import { checkInventory, verifyImage } from '../distribution/release-verify.mjs';

const repository = { full_name: 'Badnuker/Simulsys', id: 1500330023 };
const version = 'v0.1.0-alpha.3';
const commit = 'a'.repeat(40);
const request = { version, commit, platforms: 'amd64,arm64' };
const digest = value => `sha256:${hash(value)}`;

function remote() {
  function run(workflow) {
    return { repository, head_repository: repository, id: 42, run_number: 100, run_attempt: 1,
      status: 'completed', conclusion: 'success', event: 'push', path: `.github/workflows/${workflow}.yml`,
      head_sha: commit, head_branch: workflow === 'ci' ? 'integration/verified' : 'main' };
  }
  const ci = run('ci');
  const main = run('main');
  const candidate = { ...run('candidate'), event: 'workflow_dispatch', display_title: `Rehearse ${version} ${commit} amd64,arm64` };
  const release = { ...run('release'), id: 1000, event: 'workflow_dispatch', conclusion: 'failure', display_title: `Release ${version} ${commit} amd64,arm64` };
  const auth = { name: 'authorize', status: 'completed', conclusion: 'success', run_id: release.id, head_sha: commit };
  const listings = { ci: [ci], main: [main], candidate: [candidate], release: [], tags: [], releases: [] };
  const api = {
    id: repository.id,
    get(path) {
      if (path === 'git/ref/heads/main') return { ref: 'refs/heads/main', object: { type: 'commit', sha: commit } };
      assert.equal(path, 'actions/runs/1000');
      return release;
    },
    list(path) {
      if (path === 'actions/runs/1000/attempts/1/jobs') return [auth];
      const key = path.match(/^actions\/workflows\/(\w+)\.yml\//)?.[1] ?? path;
      return listings[key];
    },
  };
  return { api, listings, ci, main, candidate, release, auth };
}

test('reject implicit, malformed or unapproved release inputs before any requests', () => {
  for (const args of [['publish'], ['publish', version, commit], ['publish', version, commit, 'arm64'],
    ['publish', version, commit, 'amd64,arm64,arm64'], ['publish', version, commit.toUpperCase(), 'amd64'],
    ['resume', version, commit, 'amd64'], ['resume', version, commit, 'amd64', '1e3'], ['publish', version, commit, 'amd64', '999']]) {
    assert.throws(() => selection(args), /Alpha|commit|Platforms|RunId/);
  }
});

test('a successful earlier rehearsal cannot supersede a failed later run or bypass CI, Main or tag reservations', async () => {
  const { api, listings, ci, main, candidate, release } = remote();
  const publish = { action: 'publish', ...request };
  assert.equal((await planRelease(api, publish)).rehearsalId, candidate.id);
  await assert.rejects(planRelease(api, { ...publish, platforms: 'amd64' }), /successful/);
  await assert.rejects(planRelease(api, { ...publish, action: 'rehearse' }), /already dispatched/);
  for (const run of [ci, main]) {
    run.conclusion = 'cancelled';
    await assert.rejects(planRelease(api, publish), /successful latest/);
    run.conclusion = 'success';
  }
  listings.candidate.unshift({ ...candidate, run_number: 101, conclusion: 'failure' });
  await assert.rejects(planRelease(api, publish), /successful/);
  listings.candidate.length = 0;
  assert.equal((await planRelease(api, { ...publish, action: 'rehearse' })).workflow, 'candidate');
  listings.tags.push({ name: version, commit: { sha: commit } });
  await assert.rejects(planRelease(api, publish), /reserved/);
  listings.tags.length = 0;
  listings.release.push(release);
  await assert.rejects(planRelease(api, publish), /dispatched/);
  listings.release[0] = { ...release, head_sha: 'b'.repeat(40), status: 'queued' };
  await assert.rejects(planRelease(api, publish), /still active/);
});

test('resume only an unambiguous authorized failure with exact trusted run and original inputs', async () => {
  const resume = { action: 'resume', ...request, runId: 1000 };
  for (const change of [{ head_sha: 'b'.repeat(40) }, { head_branch: 'other' }, { id: 400 },
    { path: '.github/workflows/candidate.yml' }, { event: 'push' }, { repository: { ...repository, id: 9 } },
    { head_repository: { ...repository, full_name: 'Other/Simulsys' } }, { display_title: 'Publish Alpha distribution' },
    { display_title: `Release ${version} ${commit} amd64` }, { display_title: `Release v0.1.0-alpha.4 ${commit} amd64,arm64` },
    { status: 'queued' }, { conclusion: 'cancelled' }, { conclusion: 'success' }]) {
    const { api, listings, release } = remote();
    listings.release.push({ ...release });
    Object.assign(release, change);
    await assert.rejects(planRelease(api, resume), /exact|failed/);
  }
  const { api, listings, release, auth } = remote();
  listings.release.push(release);
  assert.deepEqual(await planRelease(api, resume), { workflow: 'release', runId: 1000, attempt: 2 });
  auth.conclusion = 'failure';
  await assert.rejects(planRelease(api, resume), /successful/);
  listings.release.push({ ...release, id: 1001 });
  await assert.rejects(planRelease(api, resume), /ambiguous/);
});

test('draft links only verified platforms; publishing never rewrites release notes', async () => {
  for (const platforms of [['linux/amd64'], ['linux/amd64', 'linux/arm64']]) {
    const marker = inventoryMarker(new Map([['release.json', digest('manifest')]]));
    const requests = [];
    const transport = { env: { GITHUB_REPOSITORY: repository.full_name }, fetch(url, options) {
      requests.push(JSON.parse(options.body));
      return new Response(null, { status: 201 });
    } };
    await applyPromotion({ version, commit, action: 'create-draft', marker, platforms }, '.', transport);
    const draft = requests[0];
    assert.ok(draft.name.includes(version) && draft.name.includes('预览'));
    for (const text of ['不建议用于正式考试', '不保证跨版本数据库兼容', 'SHA256SUMS', 'release.json', 'sh init.sh', '.\\init.ps1',
      `blob/${commit}/docs/distribution.md`, `releases/download/${version}/simulsys-deploy-${version}.zip`,
      ...platforms.map(p => `releases/download/${version}/simulsys-offline-${version}-${p.replace('/', '-')}.zip`)]) assert.ok(draft.body.includes(text), text);
    assert.equal(draft.body.split(marker).length, 2);
    assert.equal(draft.body.includes('arm64'), platforms.length === 2);
    await applyPromotion({ action: 'publish', releaseId: 1 }, '.', transport);
    assert.deepEqual(requests[1], { draft: false, prerelease: true, make_latest: 'false' });
  }
});

test('reject tampered ZIP digests even with an updated inventory marker and checksums', t => {
  const { manifest } = fixture(t);
  const { online, offline, sboms, proofs, proof } = inventory(manifest);
  const names = ['release.json', online, ...Object.values(offline), ...sboms, ...proofs.map(p => p.name)];
  const assets = new Map([...names, 'SHA256SUMS', proof].map(name => [name, digest(name)]));
  const statement = { subject: [...names, 'SHA256SUMS'].map(name => ({ name, digest: { sha256: hash(name) } })) };
  const check = () => checkInventory({ manifest, assets, body: inventoryMarker(assets), statement,
    checksums: names.map(name => `${assets.get(name).slice(7)}  ${name}`).join('\n') });
  check();
  assets.set(offline['linux/arm64'], digest('unapproved'));
  assert.throws(check, /signed subject/);
  assets.set('extra', digest('extra'));
  assert.throws(check, /inventory/);
});

test('anonymous GHCR reads require exact children, SHA, highest alpha and no latest', async t => {
  const { manifest } = fixture(t);
  const image = manifest.images.panel;
  const files = new Map();
  const manifests = manifest.platforms.map(p => {
    const child = image.platforms[p];
    const bytes = JSON.stringify({ schemaVersion: 2, config: { digest: child.id }, layers: [] });
    child.digest = digest(bytes);
    files.set(child.digest, bytes);
    return { digest: child.digest, size: bytes.length, mediaType: 'application/vnd.oci.image.manifest.v1+json',
      platform: { os: 'linux', architecture: p.slice(6) } };
  });
  const type = 'application/vnd.oci.image.index.v1+json';
  const tags = new Map();
  function index() {
    const bytes = JSON.stringify({ mediaType: type, schemaVersion: 2, manifests });
    image.indexDigest = digest(bytes);
    files.set(image.indexDigest, bytes);
    for (const tag of [manifest.version, `sha-${manifest.commit}`, 'alpha', image.indexDigest]) tags.set(tag, image.indexDigest);
  }
  async function fetch(url, options) {
    if (url.includes('/token?')) {
      assert.equal(options.headers, undefined);
      return Response.json({ token: 'anonymous' });
    }
    assert.equal(options.headers.Authorization, 'Bearer anonymous');
    const ref = url.split('/').pop();
    if (options.method === 'GET') return new Response(files.get(ref), { headers: { 'Content-Type': options.headers.Accept } });
    assert.equal(options.method, 'HEAD');
    return tags.has(ref) ? new Response(null, { headers: { 'Content-Type': type, 'Docker-Content-Digest': tags.get(ref) } }) : new Response(null, { status: 404 });
  }
  index();
  const verify = () => verifyImage(fetch, manifest, 'panel', manifest);
  assert.equal((await verify()).size, 3);
  tags.set('latest', image.indexDigest);
  await assert.rejects(verify(), /latest/);
  tags.delete('latest');
  tags.set('alpha', digest('old'));
  await assert.rejects(verify(), /alpha/);
  index();
  tags.delete(`sha-${manifest.commit}`);
  await assert.rejects(verify(), /immutable/);
  manifests.pop();
  index();
  await assert.rejects(verify(), /platform/);
});
