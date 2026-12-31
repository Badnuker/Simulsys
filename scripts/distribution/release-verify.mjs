import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { validateManifest } from './manifest.mjs';
import { imageState, inventoryMarker, publishedVersions, reservations } from './promotion.mjs';
import { checkSBOM, inventory, verifyProof } from './release.mjs';

// Anonymous GET/HEAD only. A dropped socket before headers isn't a tag miss,
// and we must never replay a dispatch or rerun on an ambiguous response.
async function anonymous(url, options) {
  for (let i = 0; ; i++) {
    try {
      return await fetch(url, options);
    } catch (error) {
      const code = error.cause?.code;
      if (i === 2 || !['ECONNRESET', 'UND_ERR_SOCKET', 'UND_ERR_CONNECT_TIMEOUT', 'ETIMEDOUT'].includes(code)) {
        throw new Error(`Anonymous read failed: ${new URL(url).hostname} (${code ?? error.name})`, { cause: error });
      }
      await delay(500 * (i + 1));
    }
  }
}

function requireSubjects(statement, expected) {
  const remaining = new Map(expected);
  for (const item of statement.subject) {
    if (remaining.get(item.name) !== `sha256:${item.digest?.sha256}`) throw new Error('Unexpected signed subject or digest');
    remaining.delete(item.name);
  }
  if (remaining.size) throw new Error('Incomplete signed subjects');
}

function verify(item, source) {
  try {
    return verifyProof(item, source);
  } catch (error) {
    throw new Error(`gh attestation verify failed for ${item.name}`, { cause: error });
  }
}

// GitHub calculates the SHA-256 of each uploaded asset. Verify the full set,
// including large ZIPs, against both signed subjects and signed SHA256SUMS.
export function checkInventory({ manifest, assets, body, checksums, statement }) {
  const { online, offline, proofs, sboms, proof } = inventory(manifest);
  const names = ['release.json', online, ...Object.values(offline), ...sboms, ...proofs.map(p => p.name)];
  if (assets.size !== names.length + 2 || ![...names, proof, 'SHA256SUMS'].every(name => assets.has(name))) {
    throw new Error('Unexpected release inventory');
  }
  if (!body?.includes(inventoryMarker(assets)) || body.split('<!-- simulsys-inventory:').length !== 2) {
    throw new Error('Release inventory marker mismatch');
  }
  const remaining = new Set(names);
  for (const line of checksums.trimEnd().split(/\r?\n/)) {
    const [, hash, name] = /^([0-9a-f]{64}) [ *](.+)$/.exec(line) ?? [];
    if (!remaining.delete(name) || assets.get(name) !== `sha256:${hash}`) throw new Error('Invalid release checksum');
  }
  if (remaining.size) throw new Error('Incomplete release checksums');
  requireSubjects(statement, [...assets].filter(([name]) => name !== proof));
}

async function signedManifest(api, state, version, directory) {
  const release = state.byVersion.get(version);
  const commit = state.commits.get(version);
  if (!commit || release?.draft !== false || release.prerelease !== true || !Number.isFinite(Date.parse(release.published_at))) {
    throw new Error('Require the exact Git tag and a public prerelease');
  }
  const source = { directory, commit, repo: api.repo };
  const assets = new Map();
  const sizes = new Map();
  for (const asset of await api.list(`releases/${release.id}/assets`)) {
    const { name, digest, size } = asset;
    if (asset.state !== 'uploaded' || !Number.isSafeInteger(size) || size < 1 || size >= 2 ** 31 ||
        !/^sha256:[a-f0-9]{64}$/.test(digest) || assets.has(name)) throw new Error('Invalid release asset');
    assets.set(name, digest);
    sizes.set(name, size);
  }
  // Only derive paths from the fixed inventory, never asset URLs or arbitrary names.
  function downloadAll(names) {
    for (const name of names) if (!assets.has(name)) throw new Error(`Missing ${name}`);
    const result = spawnSync('gh', ['release', 'download', version, '--repo', `github.com/${api.repo}`, '--dir', directory,
      ...names.flatMap(name => ['--pattern', name])], { stdio: 'ignore', timeout: 300000 });
    if (result.status !== 0) throw new Error(`gh release download failed for ${version} proof files`);
    for (const name of names) {
      const bytes = readFileSync(join(directory, name));
      if (bytes.length !== sizes.get(name) || `sha256:${createHash('sha256').update(bytes).digest('hex')}` !== assets.get(name)) {
        throw new Error(`GitHub digest mismatch: ${name}`);
      }
    }
  }
  const proof = 'attachments.sigstore.json';
  downloadAll(['release.json', 'SHA256SUMS', proof]);
  const sums = join(directory, 'SHA256SUMS');
  const statement = verify({ subject: sums, name: proof }, source);
  const manifest = validateManifest(JSON.parse(readFileSync(join(directory, 'release.json'))));
  if (manifest.version !== version || manifest.commit !== commit) throw new Error('Manifest does not match Git tag');
  checkInventory({ manifest, assets, body: release.body, checksums: readFileSync(sums, 'utf8'), statement });
  return { source, manifest, downloadAll, count: assets.size };
}

export async function verifyImage(fetch, manifest, service, highest) {
  const image = manifest.images[service];
  const { missing, read, lookup } = await imageState(fetch, manifest, service);
  if (missing.length) throw new Error(`Missing immutable image tag for ${service}`);
  const expected = highest.images[service].indexDigest;
  if (await lookup('alpha') !== expected || (highest !== manifest && await lookup(highest.version) !== expected)) {
    throw new Error(`alpha must point at ${highest.version} for ${service}`);
  }
  if (await lookup('latest') !== null) throw new Error(`Unexpected latest for ${service}`);
  const index = await read(image.indexDigest);
  const doc = JSON.parse(index);
  if (doc.schemaVersion !== 2 || doc.mediaType !== 'application/vnd.oci.image.index.v1+json' || !Array.isArray(doc.manifests)) {
    throw new Error(`Invalid OCI index for ${service}`);
  }
  const blobs = new Map([[image.indexDigest, index]]);
  const remaining = new Set(manifest.platforms);
  for (const descriptor of doc.manifests) {
    const platform = `${descriptor.platform?.os}/${descriptor.platform?.architecture}`;
    if (platform === 'unknown/unknown' && descriptor.annotations?.['vnd.docker.reference.type'] === 'attestation-manifest') continue;
    const child = image.platforms[platform];
    if (!remaining.delete(platform) || child.digest !== descriptor.digest ||
        descriptor.mediaType !== 'application/vnd.oci.image.manifest.v1+json') throw new Error(`Unexpected ${service} platform or digest`);
    const bytes = await read(child.digest, descriptor.mediaType);
    const data = JSON.parse(bytes);
    if (bytes.length !== descriptor.size || data.schemaVersion !== 2 || data.config?.digest !== child.id || !Array.isArray(data.layers)) {
      throw new Error(`Invalid ${service} child manifest`);
    }
    blobs.set(child.digest, bytes);
  }
  if (remaining.size) throw new Error(`Missing ${service} platform`);
  return blobs;
}

export async function verifyRelease(api, { version, commit, platforms }) {
  const state = await reservations(api, version, commit);
  const highest = publishedVersions(state)[0];
  const directory = mkdtempSync(join(tmpdir(), 'simulsys-verify-'));
  try {
    const { manifest, source, downloadAll, count } = await signedManifest(api, state, version, directory);
    if (manifest.platforms.map(p => p.slice(6)).join(',') !== platforms) throw new Error('Unapproved release platforms');
    const latest = highest === version ? manifest : (await signedManifest(api, state, highest, mkdtempSync(join(directory, 'highest-')))).manifest;
    const { proofs, sboms } = inventory(manifest);
    const services = ['panel', 'judge-node', 'go-judge'];
    const images = await Promise.all(services.map(name => verifyImage(anonymous, manifest, name, latest)));
    downloadAll([...sboms, ...proofs.map(p => p.name)]);
    for (const name of sboms) checkSBOM(directory, name);
    // Verify exact anonymously downloaded bytes instead of letting gh use Docker credentials.
    for (const blobs of images) {
      for (const [digest, bytes] of blobs) writeFileSync(join(directory, digest.slice(7)), bytes);
    }
    for (const item of proofs) {
      const [repository, digest] = item.subject.slice('oci://'.length).split('@');
      const subject = join(directory, digest.slice(7));
      requireSubjects(verify({ ...item, subject }, source), [[repository, digest]]);
    }
    return { version, commit, platforms, publicPrerelease: true, signedAssets: count - 1,
      imageProofs: proofs.length, alpha: highest, latest: false, images: Object.fromEntries(services.map(s => [s, manifest.images[s].indexDigest])) };
  } finally {
    rmSync(directory, { recursive: true });
  }
}
