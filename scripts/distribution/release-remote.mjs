import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdtempSync, openAsBlob, readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';

const indexType = 'application/vnd.oci.image.index.v1+json';
const manifestType = 'application/vnd.oci.image.manifest.v1+json';
const sha256 = bytes => `sha256:${createHash('sha256').update(bytes).digest('hex')}`;
const live = { env: process.env, fetch: globalThis.fetch };

// ORAS may leave lock files beside config.json. Own the entire directory and
// never change the caller's Docker configuration, even if login or copy fails.
export async function withRegistryLogin(origin, env, run) {
  const directory = mkdtempSync(join(env.RUNNER_TEMP, 'ghcr-publish.'));
  const scoped = { ...env, DOCKER_CONFIG: directory };
  try {
    execFileSync('oras', ['login', origin, '--username', env.GITHUB_ACTOR, '--password-stdin',
      '--registry-config', join(directory, 'config.json')], { env: scoped, input: env.GH_TOKEN, stdio: ['pipe', 'inherit', 'inherit'] });
    return await run(scoped);
  } finally {
    rmSync(directory, { recursive: true });
  }
}

async function ghcr(repo, env, fetch) {
  const basic = Buffer.from(`${env.GITHUB_ACTOR}:${env.GH_TOKEN}`).toString('base64');
  const auth = await fetch(`https://ghcr.io/token?service=ghcr.io&scope=repository:${repo}:pull,push`, {
    headers: { Authorization: `Basic ${basic}` }, redirect: 'error',
  });
  if (!auth.ok) throw new Error(`GHCR authentication: HTTP ${auth.status}`);
  const { token } = await auth.json();
  if (!token) throw new Error('Missing GHCR token');
  return { origin: 'https://ghcr.io', headers: { Authorization: `Bearer ${token}` } };
}

async function registry(repository, { env, fetch, connect = ghcr }) {
  if (!/^ghcr\.io\/badnuker\/simulsys\/(panel|judge-node|go-judge)$/.test(repository)) throw new Error('Wrong GHCR repository');
  const repo = repository.slice('ghcr.io/'.length);
  const { origin, headers: auth } = await connect(repo, env, fetch);
  const base = new URL(`/v2/${repo}/`, origin);
  async function request(method, path, body, headers) {
    const url = new URL(path, base);
    if (url.origin !== origin) throw new Error('Unexpected upload location');
    const response = await fetch(url, {
      method, redirect: 'error', body,
      headers: { ...auth, Accept: `${indexType}, ${manifestType}`, ...headers }
    });
    if (method === 'HEAD' && response.status === 404) return null;
    if (!response.ok) throw new Error(`GHCR ${method} ${repo}: HTTP ${response.status}`);
    return response;
  }
  async function head(ref) {
    const response = await request('HEAD', `manifests/${ref}`);
    if (!response) return null;
    const id = response.headers.get('docker-content-digest');
    if (!/^sha256:[a-f0-9]{64}$/.test(id)) throw new Error(`Unknown digest: ${ref}`);
    return id;
  }
  async function put(ref, bytes, type, condition) {
    const response = await request('PUT', `manifests/${ref}`, bytes, { 'Content-Type': type, ...condition });
    if (response.headers.get('docker-content-digest') !== sha256(bytes)) throw new Error(`GHCR changed ${ref}`);
  }
  function copy(source) {
    const flags = base.protocol === 'http:' ? ['--to-plain-http'] : [];
    execFileSync('oras', ['cp', '--from-oci-layout', ...flags, source, `${base.host}/${repo}`], { env, stdio: 'inherit' });
  }
  return { head, request, put, copy };
}

// No discovery or temporary tag: write exactly the tested child and index bytes.
export async function pushIndex(layout, image, transport = live) {
  const { head, copy } = await registry(image.repository, transport);
  for (const tag of [image.tag, `sha-${transport.env.GITHUB_SHA}`]) {
    const current = await head(tag);
    if (current && current !== image.indexDigest) throw new Error(`Conflicting image tag: ${image.repository}:${tag}`);
  }
  const id = image.indexDigest;
  if (!/^sha256:[a-f0-9]{64}$/.test(id)) throw new Error('Invalid index digest');
  if (await head(id) === id) return;
  const index = readFileSync(join(layout, 'blobs', 'sha256', id.slice(7)));
  if (sha256(index) !== id) throw new Error('OCI index digest mismatch');
  // A destination without a tag copies the entire graph without moving any
  // public reference. ORAS verifies blob digests while streaming the layout.
  copy(`${layout}@${id}`);
  if (await head(id) !== id) throw new Error(`Registry did not retain ${image.repository}@${id}`);
}

async function tagImage({ repository, tag, digest, from = null }, transport) {
  const { request, head, put } = await registry(repository, transport);
  const recheck = async () => {
    if (await head(tag) !== from) throw new Error(`Registry changed: ${repository}:${tag}`);
  };
  await recheck();
  const response = await request('GET', `manifests/${digest}`);
  const bytes = Buffer.from(await response.arrayBuffer());
  if (sha256(bytes) !== digest) throw new Error('Cannot copy a different OCI index');
  await recheck();
  // GHCR need not provide CAS; the protected workflow is the only allowed writer.
  await put(tag, bytes, indexType, from ? { 'If-Match': `"${from}"` } : { 'If-None-Match': '*' });
  if (await head(tag) !== digest) throw new Error(`Tag write conflict: ${tag}`);
}

// Perform one bounded mutation. The caller must re-resolve the complete remote
// state before another write, including after an interrupted upload or tag copy.
export async function applyPromotion(plan, directory, transport = live) {
  const { env, fetch } = transport;
  const { action, releaseId, version, commit } = plan;
  async function api(method, path, data, headers) {
    const upload = data instanceof Blob;
    const url = `https://${upload ? 'uploads' : 'api'}.github.com/repos/${env.GITHUB_REPOSITORY}/${path}`;
    const response = await fetch(url, {
      method, redirect: 'error', headers: {
        Authorization: `Bearer ${env.GH_TOKEN}`, Accept: 'application/vnd.github+json',
        'Content-Type': upload ? 'application/octet-stream' : 'application/json', ...headers,
      }, body: upload ? data : JSON.stringify(data)
    });
    if (!response.ok) throw new Error(`GitHub ${method} ${path}: HTTP ${response.status}`);
    return response;
  }
  const release = `releases/${releaseId}`;
  const flags = { prerelease: true, make_latest: 'false' };
  switch (action) {
    case 'create-draft':
      return api('POST', 'releases', {
        ...flags, draft: true, tag_name: version, name: version, target_commitish: commit,
        body: `Self-hosted Alpha preview. [Installation and verification](https://github.com/${env.GITHUB_REPOSITORY}/blob/${commit}/docs/distribution.md) · [Source and licenses](https://github.com/${env.GITHUB_REPOSITORY}/blob/${commit}/THIRD-PARTY-NOTICES.md)\n\n${plan.marker}`
      });
    case 'create-tag':
      return api('POST', 'git/refs', { ref: `refs/tags/${version}`, sha: commit });
    case 'tag-images':
    case 'advance-alpha':
      return tagImage(plan.tags[0], transport);
    case 'discard-starters': {
      const { id, name } = plan.starters[0];
      const path = `releases/assets/${id}`;
      const draft = await (await api('GET', release)).json();
      const response = await api('GET', path);
      const current = await response.json();
      if (draft.draft !== true || current.id !== id || current.name !== name || current.size !== 0 ||
        current.state !== 'starter' || current.digest !== null) throw new Error('Upload starter changed');
      return api('DELETE', path, undefined, { 'If-Match': response.headers.get('etag') ?? '*' });
    }
    case 'upload-assets': {
      const name = plan.assets[0];
      return api('POST', `${release}/assets?name=${encodeURIComponent(name)}`, await openAsBlob(join(directory, name)));
    }
    case 'publish':
      return api('PATCH', release, { ...flags, draft: false });
    default:
      throw new Error(`Unsupported promotion action: ${action}`);
  }
}
