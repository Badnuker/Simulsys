import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { decidePromotion } from './promotion.mjs';

const version = 'v0.1.0-alpha.10';
const commit = 'a'.repeat(40);
const other = 'b'.repeat(40);
const request = { version, commit };
const services = ['panel', 'judge-node', 'go-judge'];
const digest = content => `sha256:${createHash('sha256').update(content).digest('hex')}`;

function candidate(t) {
  const directory = mkdtempSync(join(tmpdir(), 'simulsys-promotion-'));
  t.after(() => rmSync(directory, { recursive: true }));
  const images = {};
  for (const name of services) {
    images[name] = { repository: `ghcr.io/badnuker/simulsys/${name}`, indexDigest: digest(name), tag: version };
  }
  const manifest = { ...request, images, platforms: ['linux/amd64'] };
  const files = {
    'release.json': JSON.stringify(manifest),
    [`simulsys-deploy-${version}.zip`]: 'tested online package',
    [`simulsys-offline-${version}-linux-amd64.zip`]: 'tested offline package',
    'panel.spdx.json': 'SBOM',
  };
  const assets = [];
  function save() {
    files.SHA256SUMS = Object.entries(files).filter(([name]) => name !== 'SHA256SUMS')
      .map(([name, content]) => `${digest(content).slice(7)}  ${name}\n`).join('');
    assets.length = 0;
    for (const [name, content] of Object.entries(files)) {
      writeFileSync(join(directory, name), content);
      assets.push({ name, digest: digest(content), state: 'uploaded', size: Buffer.byteLength(content) });
    }
  }
  save();
  return { input: { ...request, directory }, assets, files, save };
}

function github() {
  const env = {
    GITHUB_REPOSITORY: 'badnuker/Simulsys', GITHUB_REPOSITORY_ID: '42', GH_TOKEN: 'test',
    GITHUB_EVENT_NAME: 'workflow_dispatch', GITHUB_REF: 'refs/heads/main', GITHUB_SHA: commit,
  };
  const runs = {};
  const tags = [];
  const releases = [];
  const uploaded = [];
  const registry = {};
  for (const name of services) {
    registry[name] = { [digest(name)]: digest(name), [version]: digest(name), [`sha-${commit}`]: digest(name) };
  }
  for (const workflow of ['ci', 'main']) {
    runs[workflow] = [{
      repository: { id: 42 }, head_repository: { id: 42 }, event: 'push', head_sha: commit,
      head_branch: workflow === 'ci' ? 'integration/verified' : 'main',
      path: `.github/workflows/${workflow}.yml`, run_number: 5, status: 'completed', conclusion: 'success',
    }];
  }
  const main = { ref: 'refs/heads/main', object: { type: 'commit', sha: commit } };
  async function fetch(url, options) {
    const { hostname, pathname, searchParams } = new URL(url);
    if (hostname === 'ghcr.io') {
      if (pathname === '/token') {
        assert.equal(options.headers?.Authorization, undefined);
        const name = /^repository:badnuker\/simulsys\/(.+):pull$/.exec(searchParams.get('scope'))[1];
        return Response.json({ token: `anonymous-${name}` });
      }
      const [, name, tag] = /^\/v2\/badnuker\/simulsys\/([^/]+)\/manifests\/(.+)$/.exec(pathname);
      assert.equal(options.method, 'HEAD');
      assert.equal(options.headers.Authorization, `Bearer anonymous-${name}`);
      const value = registry[name][tag];
      if (!value) return new Response(null, { status: 404 });
      return new Response(null, { headers: { 'Docker-Content-Digest': value, 'Content-Type': 'application/vnd.oci.image.index.v1+json' } });
    }
    assert.equal(options.method ?? 'GET', 'GET');
    assert.equal(hostname, 'api.github.com');
    const route = pathname.replace('/repos/badnuker/Simulsys/', '');
    if (route === 'git/ref/heads/main') return Response.json(main);
    if (route === 'tags') return Response.json(tags);
    if (route === 'releases') return Response.json(releases);
    if (route === 'releases/1/assets') return Response.json(uploaded);
    const workflow = /^actions\/workflows\/(ci|main)\.yml\/runs$/.exec(route)?.[1];
    if (workflow) {
      const all = runs[workflow];
      const page = Number(searchParams.get('page') ?? 1);
      const headers = page < all.length ? { link: `<${url}>; rel="next"` } : {};
      return Response.json({ workflow_runs: all.slice(page - 1, page), total_count: all.length }, { headers });
    }
    throw new Error(`Unexpected API route: ${route}`);
  }
  return { env, fetch, main, runs, tags, releases, uploaded, registry };
}

test('publish before alpha; resume only unfinished aliases and never move them backwards', async t => {
  const api = github();
  const { input, assets } = candidate(t);
  const { marker } = await decidePromotion(input, api);
  const release = { id: 1, tag_name: version, target_commitish: commit, draft: true, prerelease: true, body: marker };
  const previous = 'v0.1.0-alpha.9';
  const newer = 'v0.1.0-alpha.11';
  api.tags.push({ name: version, commit: { sha: commit } }, { name: previous, commit: { sha: other } });
  api.releases.push(release, { id: 2, tag_name: previous, target_commitish: other, draft: false, prerelease: true, published_at: '2026-01-01' });
  // The original run may resume against its reserved inventory after a new main push.
  api.main.object.sha = other;
  await assert.rejects(decidePromotion(request, api), /main tip/);
  assert.equal((await decidePromotion(input, api)).action, 'upload-assets');
  api.uploaded.push(...assets);
  api.registry.panel.alpha = api.registry.panel[previous] = digest('previous');
  assert.equal((await decidePromotion(input, api)).action, 'publish');
  Object.assign(release, { draft: false, published_at: '2026-02-01' });
  api.registry['go-judge'].alpha = digest('go-judge');
  const plan = await decidePromotion(input, api);
  assert.equal(plan.action, 'advance-alpha');
  assert.deepEqual(plan.tags, [
    { repository: 'ghcr.io/badnuker/simulsys/panel', tag: 'alpha', digest: digest('panel'), from: digest('previous') },
    { repository: 'ghcr.io/badnuker/simulsys/judge-node', tag: 'alpha', digest: digest('judge-node'), from: null },
  ]);
  api.registry.panel.alpha = digest('unrecognized');
  await assert.rejects(decidePromotion(input, api), /alpha/);
  for (const name of services) api.registry[name].alpha = digest(name);
  assert.equal((await decidePromotion(input, api)).action, 'complete');
  const next = { id: 3, tag_name: newer, target_commitish: 'c'.repeat(40), draft: true, prerelease: true };
  api.tags.push({ name: newer, commit: { sha: next.target_commitish } });
  api.releases.push(next);
  api.registry.panel.alpha = digest('previous');
  assert.equal((await decidePromotion(input, api)).action, 'advance-alpha');
  Object.assign(next, { draft: false, published_at: '2026-01-15' });
  const stale = await decidePromotion(input, api);
  assert.equal(stale.action, 'complete');
  assert.equal(stale.supersededBy, newer);
  api.uploaded.pop();
  await assert.rejects(decidePromotion(input, api), /public release assets/);
});

test('a concurrent change to the public inventory cancels an in-flight alpha decision', async t => {
  const api = github();
  const { input, assets } = candidate(t);
  const { marker } = await decidePromotion(input, api);
  api.tags.push({ name: version, commit: { sha: commit } });
  const release = { id: 1, tag_name: version, target_commitish: commit, draft: false, prerelease: true, body: marker, published_at: '2026-01-01' };
  api.releases.push(release);
  api.uploaded.push(...assets);
  const fetch = async (url, options) => {
    if (url.endsWith('/manifests/alpha')) release.body = 'different content';
    return api.fetch(url, options);
  };
  await assert.rejects(decidePromotion(input, { env: api.env, fetch }), /changed/);
});

test('only missing immutable references may be created for anonymous, digest-verified indexes', async t => {
  const api = github();
  const { input } = candidate(t);
  const panel = api.registry.panel;
  delete panel[version];
  delete panel[digest('panel')];
  await assert.rejects(decidePromotion(input, api), /digest/);
  panel[digest('panel')] = digest('panel');
  const { marker } = await decidePromotion(input, api);
  api.tags.push({ name: version, commit: { sha: commit } });
  api.releases.push({ id: 1, tag_name: version, target_commitish: commit, draft: true, prerelease: true, body: marker });
  api.registry['go-judge'][`sha-${commit}`] = digest('different-index');
  await assert.rejects(decidePromotion(input, api), /sha-/);
  delete api.registry['go-judge'][`sha-${commit}`];
  panel[version] = digest('different-index');
  await assert.rejects(decidePromotion(input, api), /v0.1.0-alpha.10/);
  delete panel[version];
  const plan = await decidePromotion(input, api);
  assert.equal(plan.action, 'tag-images');
  assert.deepEqual(plan.tags, [
    { repository: 'ghcr.io/badnuker/simulsys/panel', tag: version, digest: digest('panel') },
    { repository: 'ghcr.io/badnuker/simulsys/go-judge', tag: `sha-${commit}`, digest: digest('go-judge') },
  ]);
});

test('a failed GitHub upload can strand an empty draft starter, never replace uploaded content', async t => {
  const api = github();
  const { input, assets } = candidate(t);
  const { marker } = await decidePromotion(input, api);
  api.tags.push({ name: version, commit: { sha: commit } });
  const release = { id: 1, tag_name: version, target_commitish: commit, draft: true, prerelease: true, body: marker };
  api.releases.push(release);
  const starter = { id: 51, name: 'release.json', state: 'starter', size: 0, digest: null };
  api.uploaded.push(starter, ...assets.slice(1));
  const resume = await decidePromotion(input, api);
  assert.equal(resume.action, 'discard-starters');
  assert.deepEqual(resume.starters, [{ id: 51, name: 'release.json' }]);
  release.draft = false;
  await assert.rejects(decidePromotion(input, api), /asset/);
  release.draft = true;
  starter.size = 5;
  await assert.rejects(decidePromotion(input, api), /asset/);
});

test('a draft reserves even unuploaded content across interruptions', async t => {
  const api = github();
  const { input, assets, files, save } = candidate(t);
  const first = await decidePromotion(input, api);
  assert.equal(first.action, 'create-draft');
  api.releases.push({ id: 1, tag_name: version, target_commitish: commit, draft: true, prerelease: true, body: first.marker });
  api.uploaded.push(assets[0]);
  assert.equal((await decidePromotion(input, api)).action, 'create-tag');
  api.tags.push({ name: version, commit: { sha: commit } });
  const resume = await decidePromotion(input, api);
  assert.equal(resume.action, 'upload-assets');
  assert.deepEqual(resume.assets.sort(), ['SHA256SUMS', 'panel.spdx.json', `simulsys-deploy-${version}.zip`, `simulsys-offline-${version}-linux-amd64.zip`]);
  api.uploaded.push({ ...assets[1], digest: digest('different package') });
  await assert.rejects(decidePromotion(input, api), /asset/);
  api.uploaded.pop();
  files['panel.spdx.json'] = 'new unverified content';
  save();
  await assert.rejects(decidePromotion(input, api), /inventory/);
});

test('Git tags and drafts reserve version and commit in both directions', async () => {
  const api = github();
  const tag = { name: version, commit: { sha: other } };
  api.tags.push(tag);
  await assert.rejects(decidePromotion(request, api), /version/);
  tag.name = 'v0.1.0-alpha.9';
  tag.commit.sha = commit;
  await assert.rejects(decidePromotion(request, api), /commit/);
  api.tags.length = 0;
  const draft = { id: 1, tag_name: tag.name, target_commitish: commit, draft: true, prerelease: true };
  api.releases.push(draft);
  await assert.rejects(decidePromotion(request, api), /commit/);
  draft.tag_name = version;
  draft.target_commitish = other;
  await assert.rejects(decidePromotion(request, api), /version/);
  draft.target_commitish = commit;
  api.tags.push({ name: version, commit: { sha: commit } });
  assert.equal((await decidePromotion(request, api)).releaseId, 1);
  api.releases.push({ ...draft, id: 2 });
  await assert.rejects(decidePromotion(request, api), /Duplicate/);
});

test('preflight leaves room for the architecture suffix in offline tags', async () => {
  const prefix = 'v0.1.0-alpha.';
  const longest = prefix.padEnd(122, '1');
  assert.equal((await decidePromotion({ ...request, version: longest }, github())).action, 'preflight');
  await assert.rejects(decidePromotion({ ...request, version: longest + '1' }, github()), /version/);
});

test('only a manual main dispatch for the tested tip can start a release', async () => {
  const api = github();
  assert.equal((await decidePromotion(request, api)).action, 'preflight');
  for (const [key, value] of Object.entries({ GITHUB_EVENT_NAME: 'push', GITHUB_REF: 'refs/tags/main', GITHUB_SHA: other })) {
    const env = { ...api.env, [key]: value };
    await assert.rejects(decidePromotion(request, { ...api, env }), /dispatch/);
  }
  for (const bad of ['latest', 'v1.0.0', 'v01.0.0-alpha.1', 'v1.0.0-alpha.01', 'v1.0.0-alpha.1+dev']) {
    await assert.rejects(decidePromotion({ ...request, version: bad }, api), /version/);
  }
  await assert.rejects(decidePromotion({ ...request, commit: 'abcdef' }, api), /commit/);
  api.main.object.sha = other;
  await assert.rejects(decidePromotion(request, api), /main tip/);
});

test('latest matching push must be green on both workflows, including later pages', async () => {
  for (const workflow of ['ci', 'main']) {
    const api = github();
    const [green] = api.runs[workflow];
    const latest = { ...green, run_number: 7, status: 'in_progress', conclusion: null };
    api.runs[workflow].push(latest);
    await assert.rejects(decidePromotion(request, api), /successful/);
    Object.assign(latest, { status: 'completed', conclusion: 'failure' });
    await assert.rejects(decidePromotion(request, api), /successful/);
    api.runs[workflow] = [
      { ...green, event: 'pull_request' }, { ...green, head_repository: { id: 999 } },
      { ...green, head_sha: other }, { ...green, path: '.github/workflows/another.yml' },
      { ...green, head_branch: 'feature/example' }, { ...green, repository: { id: 999 } },
    ];
    await assert.rejects(decidePromotion(request, api), /successful/);
  }
});
