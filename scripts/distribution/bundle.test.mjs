import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { amd64, arm64, fixture, hash, localImages, roles } from './bundle-fixture.mjs';

const python = process.platform === 'win32' ? 'python' : 'python3';

function cli(...args) {
  return spawnSync(process.execPath, [path.join(import.meta.dirname, 'bundle.mjs'), ...args], { encoding: 'utf8' });
}

function ok(result) {
  assert.equal(result.status, 0, result.stderr);
}

function reject(pattern, ...args) {
  const result = cli(...args);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, pattern);
}

function extract(zip, dir) {
  execFileSync(python, ['-m', 'zipfile', '-e', zip, dir]);
  return (name) => fs.readFileSync(path.join(dir, name), 'utf8');
}

test('online ZIP unpacks at its root with pinned role images and an inventory for every platform', (t) => {
  const { root, file, manifest, stage, out, online } = fixture(t);
  ok(cli('create', file, stage, out));
  const read = extract(online, path.join(root, 'deploy'));
  assert.equal(read('init.sh'), 'init.sh\n');
  assert.equal(read('release.json'), fs.readFileSync(file, 'utf8'));
  assert.equal(fs.existsSync(path.join(root, 'deploy/images')), false);
  const rows = read('images.txt').trimEnd().split('\n');
  assert.equal(rows.length, 10);
  for (const [role, expected] of Object.entries(roles)) {
    const { services } = JSON.parse(read(`${role}/compose.yaml`));
    assert.deepEqual(Object.keys(services).sort(), expected.toSorted());
    for (const service of expected) {
      const { repository, tag, indexDigest, platforms } = manifest.images[service];
      const ref = `${repository}:${tag}@${indexDigest}`;
      assert.equal(services[service].image, ref);
      for (const [platform, { id, digest }] of Object.entries(platforms)) {
        assert.ok(rows.includes(`${platform} ${service} ${ref} ${id} - ${digest} ${indexDigest}`));
      }
    }
  }
  assert.match(read('standalone/compose.remote.yaml'), /image: docker.io\/library\/caddy:2-alpine@sha256:/);
  assert.equal(fs.readFileSync(path.join(out, 'SHA256SUMS'), 'utf8').split('\n').includes(
    `${hash(fs.readFileSync(online))}  ${path.basename(online)}`), true);
});

test('offline ZIP carries independent loadable images from one exact release without registry access', (t) => {
  const { file, stage, out, root, refFile, images, offline, manifest } = localImages(t);
  ok(cli('prepare', file, amd64, images, '--local', refFile));
  ok(cli('create', file, stage, out, amd64, images));
  const dir = path.join(root, 'offline');
  const read = extract(offline, dir);
  const rows = read('images.txt').trimEnd().split('\n');
  assert.equal(rows.length, 5);
  const { services } = JSON.parse(read('standalone/compose.yaml'));
  for (const service of roles.standalone) {
    const { alias, id, digest } = manifest.images[service].platforms[amd64];
    assert.equal(services[service].image, alias);
    assert.equal(services[service].pull_policy, 'never');
    const tar = path.join(dir, 'images', `${service}.tar`);
    const sha = hash(fs.readFileSync(tar));
    assert.ok(rows.includes(`${amd64} ${service} ${alias} ${id} ${sha} ${digest} ${manifest.images[service].indexDigest}`));
  }
  const node = manifest.images['judge-node'].platforms[amd64];
  execFileSync('docker', ['image', 'rm', node.alias]);
  execFileSync('docker', ['image', 'load', '--input', path.join(dir, 'images', 'judge-node.tar')]);
  const inspect = execFileSync('docker', ['image', 'inspect', node.alias], { encoding: 'utf8' });
  assert.equal(JSON.parse(inspect)[0].Config.Labels.service, 'judge-node');
  ok(cli('verify', file, out));
  const invalid = path.join(root, 'invalid');
  const wrong = structuredClone(manifest);
  wrong.platforms.push(arm64);
  for (const [service, image] of Object.entries(wrong.images)) {
    image.platforms[arm64] = {
      ...image.platforms[amd64], digest: `sha256:${hash(service + arm64)}`,
      alias: `simulsys-offline/${service}:${wrong.version}-arm64`,
    };
    image.platforms[amd64].id = `sha256:${hash(amd64 + service)}`;
  }
  fs.writeFileSync(file, JSON.stringify(wrong));
  reject(/platform linux\/arm64/, 'create', file, stage, invalid, arm64, images);
  fs.writeFileSync(file, JSON.stringify(manifest));
  fs.appendFileSync(path.join(images, 'judge-node.tar'), 'corruption');
  reject(/inventory mismatch/, 'create', file, stage, invalid, amd64, images);
  assert.equal(fs.existsSync(path.join(invalid, path.basename(offline))), false);
  fs.copyFileSync(path.join(images, 'postgres.tar'), path.join(images, 'panel.tar'));
  reject(/panel.*config ID/, 'create', file, stage, invalid, amd64, images);
  fs.unlinkSync(path.join(images, 'panel.tar'));
  reject(/panel\.tar/, 'create', file, stage, invalid, amd64, images);
});

test('verification distinguishes incomplete sets, unsupported platforms, damage and mismatched releases', (t) => {
  const { file, stage, out, online, manifest } = fixture(t);
  ok(cli('create', file, stage, out));
  ok(cli('verify', file, out, 'online'));
  const sums = path.join(out, 'SHA256SUMS');
  const original = fs.readFileSync(sums);
  fs.appendFileSync(sums, `${'0'.repeat(64)}  ${path.basename(online)}\n`);
  reject(/checksum/, 'verify', file, out, 'online');
  fs.writeFileSync(sums, original);
  reject(/simulsys-offline/, 'verify', file, out);
  reject(/Unsupported release platform/, 'prepare', file, 'linux/386', out, '--local');
  fs.writeFileSync(file, JSON.stringify({ ...manifest, commit: 'e'.repeat(40) }));
  reject(/release\.json/, 'verify', file, out, 'online');
  fs.writeFileSync(file, JSON.stringify(manifest));
  fs.appendFileSync(online, 'corruption');
  reject(/checksum/, 'verify', file, out, 'online');
  fs.truncateSync(online, 2 ** 31);
  reject(/2 GiB/, 'verify', file, out, 'online');
});

test('incomplete legal notices cannot enter an online or offline deployment bundle', t => {
  const { stage, file, out } = fixture(t);
  const notices = path.join(stage, 'THIRD-PARTY-NOTICES.md');
  fs.unlinkSync(notices);
  reject(/THIRD-PARTY-NOTICES/, 'create', file, stage, out);
  fs.writeFileSync(notices, ' \n');
  reject(/THIRD-PARTY-NOTICES/, 'create', file, stage, out);
});
test('packages only runtime files and rejects incomplete or unpinned role inputs', (t) => {
  const { file, stage, out, online, root } = fixture(t);
  fs.writeFileSync(path.join(stage, 'node/.env'), 'PRIVATE=staging\n');
  fs.writeFileSync(path.join(stage, 'Dockerfile'), 'FROM scratch');
  const panel = path.join(stage, 'panel/compose.yaml');
  const compose = JSON.parse(fs.readFileSync(panel));
  compose.services['caddy-web'] = { ...compose.services.caddy, profiles: ['tls'] };
  compose.services.caddy.volumes = ['./Caddyfile.data:/etc/caddy/Caddyfile:ro'];
  fs.writeFileSync(panel, JSON.stringify(compose));
  reject(/Caddyfile\.data/, 'create', file, stage, out);
  fs.writeFileSync(path.join(stage, 'panel/Caddyfile.data'), ':8443 {}');
  ok(cli('create', file, stage, out));
  const dir = path.join(root, 'clean');
  const read = extract(online, dir);
  const { services } = JSON.parse(read('panel/compose.yaml'));
  assert.equal(services.caddy.image, services['caddy-web'].image);
  for (const name of ['node/.env', 'Dockerfile']) assert.equal(fs.existsSync(path.join(dir, name)), false);
  compose.services.panel.image = 'panel:latest';
  fs.writeFileSync(panel, JSON.stringify(compose));
  reject(/panel.*image/i, 'create', file, stage, out);
  compose.services.panel.image = '@@IMAGE:panel@@';
  compose.services.panel.pull_policy = 'always';
  fs.writeFileSync(panel, JSON.stringify(compose));
  reject(/pull_policy/, 'create', file, stage, out);
  fs.unlinkSync(path.join(stage, 'init.ps1'));
  reject(/init\.ps1/, 'create', file, stage, out);
});
