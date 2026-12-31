#!/usr/bin/env node
import { createHash } from 'node:crypto';
import { createReadStream } from 'node:fs';
import { readdir, readFile, stat } from 'node:fs/promises';
import { join } from 'node:path';
import { parseAlphaVersion } from './manifest.mjs';
const fullCommit = /^[0-9a-f]{40}$/;

function github(env, fetch) {
  const repo = env.GITHUB_REPOSITORY;
  const id = Number(env.GITHUB_REPOSITORY_ID);
  if (!/^[\w.-]+\/[\w.-]+$/.test(repo) || !Number.isSafeInteger(id) || id <= 0 || !env.GH_TOKEN) {
    throw new Error('Require GITHUB_REPOSITORY, GITHUB_REPOSITORY_ID and GH_TOKEN');
  }
  async function get(path) {
    const response = await fetch(`https://api.github.com/repos/${repo}/${path}`, {
      headers: { Authorization: `Bearer ${env.GH_TOKEN}`, Accept: 'application/vnd.github+json' },
      redirect: 'error', signal: AbortSignal.timeout(30000),
    });
    if (!response.ok) throw new Error(`GitHub ${path}: HTTP ${response.status}`);
    return response;
  }
  async function list(path, field) {
    const items = [];
    let total;
    for (let page = 1; ; page++) {
      const response = await get(`${path}${path.includes('?') ? '&' : '?'}per_page=100&page=${page}`);
      const data = await response.json();
      const batch = field ? data[field] : data;
      if (!Array.isArray(batch)) throw new Error(`Invalid GitHub listing: ${path}`);
      if (field) {
        if (page === 1) total = data.total_count;
        if (total !== data.total_count) throw new Error(`Changed GitHub listing: ${path}`);
      }
      items.push(...batch);
      if (!response.headers.get('link')?.includes('rel="next"')) break;
    }
    if (field && total !== items.length) throw new Error(`Incomplete GitHub listing: ${path}`);
    return items;
  }
  return { id, get: async path => (await get(path)).json(), list };
}

async function requireSuccess(api, workflow, commit) {
  const path = `actions/workflows/${workflow}.yml/runs?event=push&head_sha=${commit}`;
  let latest;
  for (const run of await api.list(path, 'workflow_runs')) {
    if (run.repository?.id !== api.id || run.head_repository?.id !== api.id ||
        run.event !== 'push' || run.head_sha !== commit || run.path !== `.github/workflows/${workflow}.yml` ||
        !(workflow === 'ci' ? /^integration\/.+/.test(run.head_branch) : run.head_branch === 'main')) continue;
    if (!Number.isSafeInteger(run.run_number)) throw new Error(`Invalid ${workflow} run number`);
    if (!latest || run.run_number > latest.run_number) latest = run;
  }
  if (latest?.status !== 'completed' || latest.conclusion !== 'success') {
    throw new Error(`Require a successful latest ${workflow}.yml push for ${commit}`);
  }
}

export async function reservations(api, version, commit) {
  const [tags, releases] = await Promise.all([api.list('tags'), api.list('releases')]);
  const commits = new Map();
  const byVersion = new Map();
  function check(name, sha) {
    if (name === version && sha !== commit) throw new Error(`Conflicting version: ${version}`);
    if (name !== version && sha === commit) throw new Error(`Requested commit already reserved by ${name}`);
  }
  for (const tag of tags) {
    if (!/^v\d+\.\d+\.\d+(?:[-+].+)?$/.test(tag.name)) continue;
    if (commits.has(tag.name) || !fullCommit.test(tag.commit.sha)) throw new Error('Invalid Git tag listing');
    check(tag.name, tag.commit.sha);
    commits.set(tag.name, tag.commit.sha);
  }
  for (const release of releases) {
    const { tag_name: name, target_commitish: target } = release;
    if (!parseAlphaVersion(name)) continue;
    if (byVersion.has(name)) throw new Error(`Duplicate Release for ${name}`);
    const tagged = commits.get(name);
    // GitHub may return a branch name as target_commitish; the peeled tag is authoritative.
    if (fullCommit.test(target)) check(name, target);
    if (!tagged && (!release.draft || !fullCommit.test(target))) throw new Error(`Unresolved Release ${name}`);
    if (typeof release.draft !== 'boolean' || !Number.isSafeInteger(release.id)) throw new Error('Invalid Release listing');
    byVersion.set(name, release);
  }
  return { tagged: commits.has(version), release: byVersion.get(version), byVersion, commits };
}

// The caller supplies only final, verified attachments. Pin the entire inventory
// on draft creation, including assets not uploaded yet when a run is interrupted.
async function inventory(directory, version, commit) {
  const assets = new Map();
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    const { name } = entry;
    if (!entry.isFile() || !/^[\w-][\w.-]*$/.test(name)) throw new Error(`Invalid release asset: ${name}`);
    const path = join(directory, name);
    const { size } = await stat(path);
    if (!size || size >= 2 ** 31) throw new Error(`Invalid release asset size: ${name}`);
    const hash = createHash('sha256');
    for await (const chunk of createReadStream(path)) hash.update(chunk);
    assets.set(name, `sha256:${hash.digest('hex')}`);
  }
  const manifest = JSON.parse(await readFile(join(directory, 'release.json'), 'utf8'));
  if (manifest.commit !== commit || manifest.version !== version) throw new Error('Wrong release.json version or commit');
  const platforms = manifest.platforms;
  if (!Array.isArray(platforms) || !platforms.includes('linux/amd64') ||
      !platforms.every(p => p === 'linux/amd64' || p === 'linux/arm64')) throw new Error('Invalid release platforms');
  const sums = new Set();
  for (const line of (await readFile(join(directory, 'SHA256SUMS'), 'utf8')).trimEnd().split(/\r?\n/)) {
    const [, hash, name] = /^([a-f0-9]{64}) [ *](.+)$/.exec(line) ?? [];
    if (sums.has(name) || assets.get(name) !== `sha256:${hash}`) throw new Error('Invalid asset in SHA256SUMS');
    sums.add(name);
  }
  const required = ['release.json', `simulsys-deploy-${version}.zip`,
    ...platforms.map(p => `simulsys-offline-${version}-${p.replace('/', '-')}.zip`)];
  for (const name of required) {
    if (!sums.has(name)) throw new Error(`Missing asset or checksum: ${name}`);
  }
  return { assets, manifest, marker: inventoryMarker(assets) };
}

export function inventoryMarker(assets) {
  const digest = createHash('sha256').update(JSON.stringify([...assets].sort())).digest('hex');
  return `<!-- simulsys-inventory:sha256:${digest} -->`;
}

const sha256 = /^sha256:[a-f0-9]{64}$/;
const indexType = 'application/vnd.oci.image.index.v1+json';

// Never send the workflow token to the registry. Prove anonymous access by
// digest first: a private or missing repository must not look like a free tag.
export async function imageState(fetch, manifest, service) {
  const path = `badnuker/simulsys/${service}`;
  const repository = `ghcr.io/${path}`;
  const image = manifest.images?.[service];
  if (image?.repository !== repository || image.tag !== manifest.version || !sha256.test(image.indexDigest)) {
    throw new Error(`Invalid image identity: ${service}`);
  }
  const response = await fetch(`https://ghcr.io/token?service=ghcr.io&scope=repository:${path}:pull`, {
    redirect: 'error', signal: AbortSignal.timeout(30000),
  });
  if (!response.ok) throw new Error(`Anonymous pull denied for ${repository}: HTTP ${response.status}`);
  const { token } = await response.json();
  if (!token) throw new Error(`Missing anonymous pull token for ${repository}`);
  function request(method, ref, type) {
    return fetch(`https://ghcr.io/v2/${path}/manifests/${ref}`, {
      method, headers: { Authorization: `Bearer ${token}`, Accept: type },
      redirect: 'error', signal: AbortSignal.timeout(30000),
    });
  }
  async function read(ref, type = indexType) {
    if (!sha256.test(ref)) throw new Error('Require an immutable OCI digest');
    const response = await request('GET', ref, type);
    if (!response.ok || response.headers.get('Content-Type')?.split(';')[0] !== type) {
      throw new Error(`Cannot read ${repository}@${ref}: HTTP ${response.status}`);
    }
    const bytes = Buffer.from(await response.arrayBuffer());
    if (`sha256:${createHash('sha256').update(bytes).digest('hex')}` !== ref) throw new Error(`OCI digest mismatch: ${repository}`);
    return bytes;
  }
  async function lookup(ref) {
    const head = await request('HEAD', ref, indexType);
    if (head.status === 404) return null;
    const digest = head.headers.get('Docker-Content-Digest');
    if (!head.ok || !sha256.test(digest) || head.headers.get('Content-Type')?.split(';')[0] !== indexType) {
      throw new Error(`Cannot verify ${repository}:${ref}: HTTP ${head.status}`);
    }
    return digest;
  }
  const digest = image.indexDigest;
  if (await lookup(digest) !== digest) throw new Error(`Cannot verify ${repository} by digest`);
  const missing = [];
  for (const tag of [manifest.version, `sha-${manifest.commit}`]) {
    const current = await lookup(tag);
    if (!current) missing.push({ repository, tag, digest });
    else if (current !== digest) throw new Error(`Conflicting image tag: ${repository}:${tag}`);
  }
  return { repository, digest, missing, lookup, read };
}

export function publishedVersions(state) {
  const versions = [];
  for (const [name, release] of state.byVersion) {
    if (!release.draft) versions.push(name);
  }
  return versions.sort((a, b) => {
    const left = parseAlphaVersion(a);
    const right = parseAlphaVersion(b);
    for (let i = 1; i <= 4; i++) {
      if (left[i] !== right[i]) return BigInt(left[i]) > BigInt(right[i]) ? -1 : 1;
    }
    return 0;
  });
}

async function alphaPlan(api, state, manifest, images) {
  if (!state.release.published_at) throw new Error('Release not yet public');
  const versions = publishedVersions(state);
  if (versions[0] !== manifest.version) return { action: 'complete', supersededBy: versions[0] };
  const tags = [];
  for (const { repository, digest, lookup } of images) {
    const from = await lookup('alpha');
    if (from === digest) continue;
    if (from) {
      let known = false;
      for (let i = 1; i < versions.length; i++) {
        if (await lookup(versions[i]) === from) {
          known = true;
          break;
        }
      }
      if (!known) throw new Error(`Unrecognized alpha digest for ${repository}`);
    }
    tags.push({ repository, tag: 'alpha', digest, from });
  }
  if (!tags.length) return { action: 'complete' };
  // Do not use an old Release listing after walking potentially many OCI tags.
  // Writers still need one global concurrency group and must recheck `from`.
  const fresh = await reservations(api, manifest.version, manifest.commit);
  const changed = ['id', 'body', 'updated_at', 'published_at', 'prerelease'].some(key => fresh.release?.[key] !== state.release[key]);
  if (changed || publishedVersions(fresh)[0] !== manifest.version) {
    throw new Error('Release changed while checking alpha; refresh the decision');
  }
  return { action: 'advance-alpha', tags };
}

async function nextAction(api, state, candidate, fetch) {
  const { release, tagged } = state;
  const { marker, assets, manifest } = candidate;
  const images = await Promise.all(['panel', 'judge-node', 'go-judge'].map(name => imageState(fetch, manifest, name)));
  if (!release) return { action: 'create-draft', marker, platforms: manifest.platforms };
  if (release.prerelease !== true || !release.body?.includes(marker) || release.body.split('<!-- simulsys-inventory:').length !== 2) {
    throw new Error('Conflicting prerelease or inventory; restore the original verified attachments');
  }
  const starters = [];
  for (const asset of await api.list(`releases/${release.id}/assets`)) {
    const { id, name, digest, size, state } = asset;
    if (!assets.has(name)) throw new Error(`Unexpected release asset: ${name}`);
    // A 502 during GitHub upload may leave a zero-byte reservation of the name.
    if (release.draft && state === 'starter' && size === 0 && digest === null && Number.isSafeInteger(id)) {
      starters.push({ id, name });
    } else if (digest !== assets.get(name) || state !== 'uploaded') {
      throw new Error(`Conflicting release asset: ${name}`);
    }
    assets.delete(name);
  }
  if (starters.length) return { action: 'discard-starters', starters };
  if (!tagged) return { action: 'create-tag' };
  const tags = images.flatMap(image => image.missing);
  if (tags.length) {
    if (!release.draft) throw new Error('Missing public image tags');
    return { action: 'tag-images', tags };
  }
  if (assets.size) {
    if (!release.draft) throw new Error('Missing public release assets');
    return { action: 'upload-assets', assets: [...assets.keys()] };
  }
  if (release.draft) return { action: 'publish' };
  return alphaPlan(api, state, manifest, images);
}

export async function requireMain(api, commit) {
  const main = await api.get('git/ref/heads/main');
  if (main.ref !== 'refs/heads/main' || main.object?.type !== 'commit' || main.object.sha !== commit) {
    throw new Error('Remote main tip changed');
  }
}

export function checkSelection(version, commit) {
  if (!parseAlphaVersion(version)) throw new Error('Invalid Alpha version');
  if (typeof commit !== 'string' || !fullCommit.test(commit)) throw new Error('Require full lowercase commit SHA');
}

// The local CLI shares the read-only gates, never the workflow's authority.
export async function releaseEligibility(api, { version, commit }) {
  checkSelection(version, commit);
  await Promise.all(['ci', 'main'].map(workflow => requireSuccess(api, workflow, commit)));
  return reservations(api, version, commit);
}

export async function decidePromotion({ version, commit, directory }, { env = process.env, fetch = globalThis.fetch } = {}) {
  checkSelection(version, commit);
  if (env.GITHUB_EVENT_NAME !== 'workflow_dispatch' || env.GITHUB_REF !== 'refs/heads/main' || env.GITHUB_SHA !== commit) {
    throw new Error('Require manual dispatch on main for the requested commit');
  }
  const api = github(env, fetch);
  const state = await releaseEligibility(api, { version, commit });
  const candidate = directory === undefined ? null : await inventory(directory, version, commit);
  const plan = candidate ? await nextAction(api, state, candidate, fetch) : { action: 'preflight' };
  // Only the original promotion with a matching tag and pinned Release inventory
  // can resume after main advances. Never relax the preflight or push gates.
  if (!candidate || !state.tagged || !state.release) {
    await requireMain(api, commit);
  }
  return { ...plan, version, commit, tagged: state.tagged, releaseId: state.release?.id ?? null };
}

if (import.meta.main) {
  try {
    const [version, commit, directory, ...extra] = process.argv.slice(2);
    if (!commit || extra.length) throw new Error('Usage: node promotion.mjs VERSION COMMIT [DIRECTORY]');
    console.log(JSON.stringify(await decidePromotion({ version, commit, directory })));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
