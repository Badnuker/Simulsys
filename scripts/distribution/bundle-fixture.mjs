import { execFileSync, spawnSync } from 'node:child_process';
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
    fs.writeFileSync(path.join(dir, 'compose.mtls.yaml'), JSON.stringify({ services: compose }));
    if (role === 'standalone') {
      fs.writeFileSync(path.join(dir, 'compose.remote.yaml'), 'services:\n' + services.map((s) =>
        `  ${s}:\n    image: @@IMAGE:${s}@@\n    pull_policy: @@PULL_POLICY@@\n`).join(''));
    }
  }
  return { root, file, manifest, stage, out, online: path.join(out, `simulsys-deploy-${version}.zip`) };
}

// Load real, tiny single-layer images without a registry or build. Use a unique
// version so parallel runs cannot share Docker tags with each other or releases.
export function localImages(t) {
  const version = `v0.0.0-alpha.${process.pid}${Date.now()}`;
  const setup = fixture(t, [amd64], version);
  const { root, manifest, file } = setup;
  const source = path.join(root, 'input.tar');
  const refs = Object.fromEntries(roles.standalone.map((s) => [s, `bundle-test/${s}:${version}`]));
  const python = process.platform === 'win32' ? 'python' : 'python3';
  const result = execFileSync(python, ['-c', `
import hashlib, io, json, sys, tarfile
refs = json.loads(sys.argv[2])
ids = {}
with tarfile.open(sys.argv[1], 'w') as archive:
    def add(name, data):
        info = tarfile.TarInfo(name)
        info.size = len(data)
        archive.addfile(info, io.BytesIO(data))
    layer = bytes(10240)
    add('layer.tar', layer)
    images = []
    for service, ref in refs.items():
        config = json.dumps({'architecture': 'amd64', 'os': 'linux',
          'config': {'Labels': {'service': service, 'release': ref}},
          'rootfs': {'type': 'layers', 'diff_ids': ['sha256:' + hashlib.sha256(layer).hexdigest()]}}).encode()
        ident = hashlib.sha256(config).hexdigest()
        ids[service] = 'sha256:' + ident
        add(ident + '.json', config)
        images.append({'Config': ident + '.json', 'RepoTags': [ref], 'Layers': ['layer.tar']})
    add('manifest.json', json.dumps(images).encode())
print(json.dumps(ids))
`, source, JSON.stringify(refs)], { encoding: 'utf8' });
  const ids = JSON.parse(result);
  const aliases = [];
  for (const [service, id] of Object.entries(ids)) {
    const item = manifest.images[service].platforms[amd64];
    item.id = id;
    aliases.push(item.alias);
  }
  fs.writeFileSync(file, JSON.stringify(manifest));
  const refFile = path.join(root, 'refs.json');
  fs.writeFileSync(refFile, JSON.stringify(refs));
  t.after(() => spawnSync('docker', ['image', 'rm', ...aliases, ...Object.values(refs)]));
  execFileSync('docker', ['image', 'load', '--input', source]);
  return { ...setup, refFile, images: path.join(root, 'prepared'),
    offline: path.join(setup.out, `simulsys-offline-${version}-linux-amd64.zip`) };
}
