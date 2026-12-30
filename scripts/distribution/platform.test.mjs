import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

const cli = join(import.meta.dirname, 'platform.mjs');

test('a cross-platform target cannot qualify via Docker emulation', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'platform test '));
  t.after(() => rmSync(dir, { recursive: true }));
  const target = process.arch === 'arm64' ? 'linux/amd64' : 'linux/arm64';
  const output = join(dir, 'candidate');
  const result = spawnSync(process.execPath, [cli, '--platform', target, '--version', 'v0.1.0-alpha.2',
    '--revision', 'a'.repeat(40), '--output', output], { encoding: 'utf8' });
  assert.equal(result.status, 1);
  assert.match(result.stderr, new RegExp(`requires native ${target}`));
  assert.equal(existsSync(output), false);
});

test('candidate builds cannot use a moving ref or an unversioned label', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'platform test '));
  t.after(() => rmSync(dir, { recursive: true }));
  const output = join(dir, 'candidate');
  for (const [version, revision] of [['latest', 'b'.repeat(40)], ['v0.1.0-alpha.2', 'main']]) {
    const result = spawnSync(process.execPath, [cli, '--platform', 'linux/amd64', '--version', version,
      '--revision', revision, '--output', output], { encoding: 'utf8' });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /Alpha version and full commit SHA/);
    assert.equal(existsSync(output), false);
  }
});

test('installed image checks never substitute an upstream pull or candidate build', () => {
  for (const args of [
    ['--go-judge', 'local/sidecar:1'],
    ['--postgres', 'local/postgres:1'],
    ['--go-judge', 'local/sidecar:1', '--postgres', 'local/postgres:1', '--output', 'new-build'],
  ]) {
    const result = spawnSync(process.execPath, [cli, '--platform', 'linux/amd64', ...args], { encoding: 'utf8' });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /--go-judge and --postgres together without build options/);
  }
});
