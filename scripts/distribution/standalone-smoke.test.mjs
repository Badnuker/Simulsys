import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';
import { amd64, fixture, localImages } from './bundle-fixture.mjs';
import { runInstaller } from './smoke.mjs';

test('installer failure identifies the phase without leaking stderr or secret input', () => {
  const script = `console.error('Simulsys: Services not ready. DB password=private', require('fs').readFileSync(0,'utf8')); process.exit(1)`;
  assert.throws(() => runInstaller(import.meta.dirname, process.env, process.execPath,
    ['-e', script], import.meta.dirname, 'private-token'), error => {
      assert.equal(error.message, `${process.execPath} failed (exit 1); readiness`);
      return true;
    });
});

function bundle(t, mutate, role = 'standalone') {
  const setup = fixture(t, [amd64]);
  const { file, stage, out } = setup;
  execFileSync(process.execPath, [join(import.meta.dirname, 'compose.mjs'), stage]);
  if (mutate) {
    const file = join(stage, role, 'compose.yaml');
    const compose = JSON.parse(readFileSync(file, 'utf8'));
    mutate(compose.services, stage);
    writeFileSync(file, JSON.stringify(compose));
  }
  execFileSync(process.execPath, [join(import.meta.dirname, 'bundle.mjs'), 'create', file, stage, out]);
  return setup;
}

function smoke({ root, online, offline }, ...args) {
  const before = readdirSync(root);
  const result = spawnSync(process.execPath, [join(import.meta.dirname, 'standalone-smoke.mjs'), offline ?? online, ...args], {
    encoding: 'utf8', env: { ...process.env, TMPDIR: root, TEMP: root, TMP: root, RUNNER_ENVIRONMENT: 'self-hosted' },
  });
  assert.deepEqual(readdirSync(root), before, 'smoke run left its scratch area behind');
  return result;
}

test('inspect the shipped online ZIP without executing it or claiming native runtime evidence', t => {
  const setup = bundle(t);
  const result = smoke(setup, amd64, '--candidate', '--inspect');
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.equal(report.mode, 'candidate-inspection');
  assert.equal(report.bundle, 'online');
  assert.equal(report.platform, amd64);
  assert.equal(report.images['go-judge'], setup.manifest.images['go-judge'].platforms[amd64].id);
});

test('candidate inspection rejects a PowerShell installer truncated in transit', t => {
  const setup = bundle(t, (_, stage) => writeFileSync(join(stage, 'init.ps1'), 'param([string]$Role'));
  const result = smoke(setup, amd64, '--candidate', '--inspect');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /pwsh|powershell/i);
});

test('inspection refuses swapped Node images even when the set of digests matches', t => {
  const setup = bundle(t, ({ 'go-judge': sandbox, 'judge-node': node }) => {
    [sandbox.image, node.image] = [node.image, sandbox.image];
  }, 'node');
  const result = smoke(setup, amd64, '--candidate', '--inspect');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /node.*release image/);
});

test('inspection refuses root permissions in the independent Panel role', t => {
  const setup = bundle(t, services => { services.panel.user = '0:0'; }, 'panel');
  const result = smoke(setup, amd64, '--candidate', '--inspect');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /panel.*10001/);
});
test('inspection refuses a sandbox with an extra host capability in the independent Node role', t => {
  const setup = bundle(t, services => { services['go-judge'].cap_add.push('NET_ADMIN'); }, 'node');
  const result = smoke(setup, amd64, '--candidate', '--inspect');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /go-judge.*capabilities/);
});

test('a request to quarantine an online bundle fails before any network or Docker change', t => {
  const result = smoke(bundle(t), amd64, '--isolated');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /only for offline ZIPs/);
});

test('reject a privileged sandbox even when its manifest and inventory match', t => {
  const setup = bundle(t, services => { services['go-judge'].privileged = true; });
  const result = smoke(setup, amd64, '--candidate', '--inspect');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /go-judge.*privileged/);
});

test('reject a deployment that would publish the control plane', t => {
  const exposed = bundle(t, services => { services.panel.ports.push('127.0.0.1:2078:2078'); });
  const result = smoke(exposed, amd64, '--candidate', '--inspect');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /panel.*published ports/);
});

test('inspection requires explicit candidate mode and the actual release architecture', t => {
  const setup = bundle(t);
  const formal = smoke(setup, amd64, '--inspect');
  assert.notEqual(formal.status, 0);
  assert.match(formal.stderr, /--candidate/);
  const wrong = smoke(setup, 'linux/arm64', '--candidate', '--inspect');
  assert.notEqual(wrong.status, 0);
  assert.match(wrong.stderr, /Unsupported release platform/);
});

test('inspect loadable offline archives but never count a warm, connected engine as formal proof', t => {
  const { root, stage, file, out, images, refFile, offline, manifest } = localImages(t);
  const cli = join(import.meta.dirname, 'bundle.mjs');
  execFileSync(process.execPath, [join(import.meta.dirname, 'compose.mjs'), stage]);
  execFileSync(process.execPath, [cli, 'prepare', file, amd64, images, '--local', refFile]);
  execFileSync(process.execPath, [cli, 'create', file, stage, out, amd64, images]);
  const setup = { root, offline };
  const result = smoke(setup, amd64, '--candidate', '--inspect');
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.equal(report.mode, 'candidate-inspection');
  assert.equal(report.bundle, 'offline');
  assert.equal(report.images.caddy, manifest.images.caddy.platforms[amd64].id);
  const connected = smoke(setup, amd64);
  assert.notEqual(connected.status, 0);
  assert.match(connected.stderr, /requires explicit --isolated/);
  const privateHost = smoke(setup, amd64, '--isolated');
  assert.notEqual(privateHost.status, 0);
  assert.match(privateHost.stderr, /disposable GitHub-hosted Linux runner/);
});
