import { createHash } from 'node:crypto';
import { openAsBlob, readFileSync } from 'node:fs';
import { join } from 'node:path';

const indexType = 'application/vnd.oci.image.index.v1+json';
const manifestType = 'application/vnd.oci.image.manifest.v1+json';
const sha256 = bytes => `sha256:${createHash('sha256').update(bytes).digest('hex')}`;
const live = { env: process.env, fetch: globalThis.fetch };

async function registry(repository, { env, fetch }) {
  if (!/^ghcr\.io\/badnuker\/simulsys\/(panel|judge-node|go-judge)$/.test(repository)) throw new Error('Wrong GHCR repository');
  const repo = repository.slice('ghcr.io/'.length);
  const base = `https://ghcr.io/v2/${repo}/`;
  const basic = Buffer.from(`${env.GITHUB_ACTOR}:${env.GH_TOKEN}`).toString('base64');
  const auth = await fetch(`https://ghcr.io/token?service=ghcr.io&scope=repository:${repo}:pull,push`, {
    headers: { Authorization: `Basic ${basic}` }, redirect: 'error',
  });
  if (!auth.ok) throw new Error(`GHCR authentication: HTTP ${auth.status}`);
  const { token } = await auth.json();
  if (!token) throw new Error('Missing GHCR token');
  async function request(method, path, body, headers) {
    const url = new URL(path, base);
    if (url.origin !== 'https://ghcr.io') throw new Error('Unexpected upload location');
    const response = await fetch(url, { method, redirect: 'error', body,
      headers: { Authorization: `Bearer ${token}`, Accept: `${indexType}, ${manifestType}`, ...headers } });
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
  async function upload(item, path) {
    if (await request('HEAD', `blobs/${item.digest}`)) return;
    const start = await request('POST', 'blobs/uploads/', Buffer.alloc(0));
    const location = start.headers.get('location');
    if (!location) throw new Error('Missing blob upload location');
    const url = new URL(location, base);
    url.searchParams.set('digest', item.digest);
    const blob = await openAsBlob(path);
    if (blob.size !== item.size) throw new Error('Blob size mismatch');
    const response = await request('PUT', url, blob, { 'Content-Type': 'application/octet-stream' });
    if (response.headers.get('docker-content-digest') !== item.digest) throw new Error('Uploaded blob digest mismatch');
  }
  return { head, request, put, upload };
}

// No discovery or temporary tag: write exactly the tested child and index bytes.
export async function pushIndex(layout, image, transport = live) {
  const { head, put, upload } = await registry(image.repository, transport);
  const index = readFileSync(join(layout, 'index.json'));
  if (sha256(index) !== image.indexDigest) throw new Error('OCI index digest mismatch');
  for (const tag of [image.tag, `sha-${transport.env.GITHUB_SHA}`]) {
    const current = await head(tag);
    if (current && current !== image.indexDigest) throw new Error(`Conflicting image tag: ${image.repository}:${tag}`);
  }
  if (await head(image.indexDigest) === image.indexDigest) return;
  function path(id) {
    if (!/^sha256:[0-9a-f]{64}$/.test(id)) throw new Error('Invalid digest');
    return join(layout, 'blobs', 'sha256', id.slice(7));
  }
  for (const { digest } of Object.values(image.platforms)) {
    if (await head(digest) === digest) continue;
    const child = readFileSync(path(digest));
    if (sha256(child) !== digest) throw new Error('OCI manifest digest mismatch');
    const { config, layers } = JSON.parse(child);
    for (const item of [config, ...layers]) await upload(item, path(item.digest));
    await put(digest, child, manifestType);
  }
  await put(image.indexDigest, index, indexType);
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
    const response = await fetch(url, { method, redirect: 'error', headers: {
      Authorization: `Bearer ${env.GH_TOKEN}`, Accept: 'application/vnd.github+json',
      'Content-Type': upload ? 'application/octet-stream' : 'application/json', ...headers,
    }, body: upload ? data : JSON.stringify(data) });
    if (!response.ok) throw new Error(`GitHub ${method} ${path}: HTTP ${response.status}`);
    return response;
  }
  const release = `releases/${releaseId}`;
  const flags = { prerelease: true, make_latest: 'false' };
  switch (action) {
    case 'create-draft':
      return api('POST', 'releases', { ...flags, draft: true, tag_name: version, name: version, target_commitish: commit,
        body: `Self-hosted Alpha preview. [Installation and verification](https://github.com/${env.GITHUB_REPOSITORY}/blob/${commit}/docs/distribution.md) · [Source and licenses](https://github.com/${env.GITHUB_REPOSITORY}/blob/${commit}/THIRD-PARTY-NOTICES.md)\n\n${plan.marker}` });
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
