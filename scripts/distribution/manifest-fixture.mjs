import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

export const version = 'v0.1.0-alpha.2';
export const commit = execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
const services = ['panel', 'judge-node', 'go-judge', 'postgres', 'caddy'];
const platforms = ['linux/amd64', 'linux/arm64'];
export const oci = 'application/vnd.oci.image.';

export function sha256(bytes) {
  return createHash('sha256').update(bytes).digest('hex');
}

export function cli(...args) {
  return spawnSync(process.execPath, [path.join(import.meta.dirname, 'manifest.mjs'), ...args], {
    encoding: 'utf8',
  });
}

export function write(file, value) {
  fs.writeFileSync(file, JSON.stringify(value));
  return file;
}

export function fixture(t, mutate = () => {}) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'simulsys-manifest-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const images = {};
  const expected = {};
  for (const service of services) {
    const layout = path.join(root, service);
    const blobs = path.join(layout, 'blobs', 'sha256');
    fs.mkdirSync(blobs, { recursive: true });
    write(path.join(layout, 'oci-layout'), { imageLayoutVersion: '1.0.0' });
    function blob(mediaType, value) {
      mutate(service, mediaType, value);
      const bytes = Buffer.from(JSON.stringify(value));
      const hash = sha256(bytes);
      fs.writeFileSync(path.join(blobs, hash), bytes);
      return { mediaType, size: bytes.length, digest: `sha256:${hash}` };
    }
    expected[service] = {};
    const manifests = platforms.map((platform) => {
      const [os, architecture] = platform.split('/');
      const config = blob(`${oci}config.v1+json`, {
        os, architecture, rootfs: { type: 'layers', diff_ids: [] },
        config: { Labels: {
          'org.opencontainers.image.title': service,
          'org.opencontainers.image.version': version,
          'org.opencontainers.image.revision': commit,
        } },
      });
      const mediaType = `${oci}manifest.v1+json`;
      const child = blob(mediaType, { schemaVersion: 2, mediaType, config, layers: [] });
      expected[service][platform] = { digest: child.digest, id: config.digest };
      return { ...child, platform: { os, architecture } };
    });
    const mediaType = `${oci}index.v1+json`;
    const index = blob(mediaType, { schemaVersion: 2, mediaType, manifests });
    write(path.join(layout, 'index.json'), { schemaVersion: 2, manifests: [index] });
    const upstream = { postgres: 'docker.io/library/postgres:16-alpine', caddy: 'docker.io/library/caddy:2-alpine' };
    const tag = upstream[service] ?? `localhost:5000/staging/${service}:${version}`;
    images[service] = { ref: `${tag}@${index.digest}`, layout };
  }
  const input = { version, commit, platforms, images };
  const inputs = write(path.join(root, 'inputs.json'), input);
  return { root, input, inputs, expected };
}
