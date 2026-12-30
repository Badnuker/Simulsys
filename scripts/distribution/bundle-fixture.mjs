import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

export const amd64 = 'linux/amd64';
export const arm64 = 'linux/arm64';
export const roles = {
  standalone: ['panel', 'postgres', 'judge-node', 'go-judge', 'caddy'],
  panel: ['panel', 'postgres', 'caddy'],
  node: ['judge-node', 'go-judge'],
};

export function hash(bytes) {
  return createHash('sha256').update(bytes).digest('hex');
}

export function fixture(t, platforms = [amd64, arm64], version = 'v0.1.0-alpha.2') {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'simulsys bundles '));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const stage = path.join(root, 'stage');
  const out = path.join(root, 'assets');
  const file = path.join(root, 'release.json');
  const manifest = {
    version, commit: 'a'.repeat(40), platforms, images: {},
    baseline: { name: '0001_baseline.sql', sha256: hash('database') },
    sidecarSource: 'criyle/go-judge:v1.0.0', plugins: {},
  };
  for (const key of ['builtin.objective', 'builtin.subjective', 'plugin.oi_coding']) {
    manifest.plugins[key] = { version: '1.0.0', sha256: hash(key) };
  }
  for (const service of roles.standalone) {
    const tag = { caddy: '2-alpine', postgres: '16-alpine' }[service];
    const repo = tag ? 'docker.io/library' : 'ghcr.io/badnuker/simulsys';
    const image = {
      repository: `${repo}/${service}`, tag: tag ?? version,
      indexDigest: `sha256:${hash(service)}`, platforms: {},
    };
    for (const platform of platforms) {
      image.platforms[platform] = {
        alias: `simulsys-offline/${service}:${version}-${platform.split('/')[1]}`,
        digest: `sha256:${hash(service + platform)}`, id: `sha256:${hash(platform + service)}`,
      };
    }
    manifest.images[service] = image;
  }
  fs.writeFileSync(file, JSON.stringify(manifest));
  fs.mkdirSync(stage);
  for (const name of ['init.sh', 'init.ps1', 'README.md', 'LICENSE', 'THIRD-PARTY-NOTICES.md']) {
    fs.writeFileSync(path.join(stage, name), `${name}\r\n`);
  }
  for (const [role, services] of Object.entries(roles)) {
    const dir = path.join(stage, role);
    fs.mkdirSync(dir);
    fs.writeFileSync(path.join(dir, '.env.example'), 'PORT=8080\n');
    if (role !== 'node') fs.writeFileSync(path.join(dir, 'Caddyfile'), ':443 {}\n');
    const compose = Object.fromEntries(services.map((service) => [service, {
      image: `@@IMAGE:${service}@@`, pull_policy: '@@PULL_POLICY@@',
    }]));
    fs.writeFileSync(path.join(dir, 'compose.yaml'), JSON.stringify({ services: compose }));
    if (role === 'standalone') {
      fs.writeFileSync(path.join(dir, 'compose.remote.yaml'), 'services:\n' + services.map((s) =>
        `  ${s}:\n    image: @@IMAGE:${s}@@\n    pull_policy: @@PULL_POLICY@@\n`).join(''));
    }
  }
  return { root, file, manifest, stage, out, online: path.join(out, `simulsys-deploy-${version}.zip`) };
}
