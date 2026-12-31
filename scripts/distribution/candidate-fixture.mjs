import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

export const version = 'v0.1.0-alpha.2';
export const commit = execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
export const hash = bytes => `sha256:${createHash('sha256').update(bytes).digest('hex')}`;
export const save = (file, value) => fs.writeFileSync(file, JSON.stringify(value));
const oci = 'application/vnd.oci.image.';

// Two tiny native exports and a pinned mirror, with no Docker daemon or registry.
export function fixture(t) {
  const root = fs.mkdtempSync(join(tmpdir(), 'candidate '));
  t.after(() => fs.rmSync(root, { recursive: true }));
  const mirror = join(root, 'mirror');
  const out = join(root, 'candidate');
  const upstream = {};
  const arches = ['arm64', 'amd64'];
  const native = arches.map(arch => join(root, arch));
  const reports = arches.map(arch => ({ platform: `linux/${arch}`, version, revision: commit, images: {} }));
  function layout(dir, service, targets) {
    const path = join(dir, service);
    const blobs = join(path, 'blobs', 'sha256');
    fs.mkdirSync(blobs, { recursive: true });
    save(join(path, 'oci-layout'), { imageLayoutVersion: '1.0.0' });
    function blob(type, content) {
      const bytes = Buffer.isBuffer(content) ? content : Buffer.from(JSON.stringify(content));
      const digest = hash(bytes);
      fs.writeFileSync(join(blobs, digest.slice(7)), bytes);
      return { mediaType: oci + type, digest, size: bytes.length };
    }
    const manifests = targets.map(i => {
      const platform = { os: 'linux', architecture: arches[i] };
      const layer = blob('layer.v1.tar', Buffer.alloc(10240));
      const config = blob('config.v1+json', {
        ...platform, rootfs: { type: 'layers', diff_ids: [layer.digest] },
        config: {
          Labels: {
            'org.opencontainers.image.title': service,
            'org.opencontainers.image.revision': commit, 'org.opencontainers.image.version': version
          }
        }
      });
      const child = blob('manifest.v1+json', { schemaVersion: 2, config, layers: [layer] });
      reports[i].images[service] = { digest: child.digest, id: config.digest, configDigest: config.digest };
      return { ...child, platform, annotations: { 'org.opencontainers.image.ref.name': 'localhost/temporary' } };
    });
    const bytes = JSON.stringify({ schemaVersion: 2, mediaType: oci + 'index.v1+json', manifests });
    fs.writeFileSync(join(path, 'index.json'), bytes);
    return hash(bytes);
  }
  for (const [service, tag] of [['postgres', '16-alpine'], ['caddy', '2-alpine']]) {
    upstream[service] = `docker.io/library/${service}:${tag}@${layout(mirror, service, [0, 1])}`;
  }
  for (const [i, dir] of native.entries()) {
    for (const service of ['panel', 'judge-node', 'go-judge']) layout(dir, service, [i]);
    for (const service of Object.keys(upstream)) reports[i].images[service].ref = upstream[service];
    save(join(dir, 'qualification.json'), reports[i]);
  }
  // Substitute only the pinned dependency inventory, never the repository's real pins.
  const tools = join(root, 'scripts', 'distribution');
  fs.cpSync(import.meta.dirname, tools, { recursive: true });
  for (const path of ['docker-compose.yml', 'docs/distribution.md', 'LICENSE', 'THIRD-PARTY-NOTICES.md', 'docker/caddy']) {
    fs.cpSync(path, join(root, path), { recursive: true });
  }
  save(join(tools, 'upstream.json'), upstream);
  const run = (...args) => spawnSync(process.execPath, [join(tools, 'candidate.mjs'), version, commit, out,
  ...native, '--upstream', mirror, ...args], { encoding: 'utf8' });
  return { root, out, native, reports, run };
}
