import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const checker = fileURLToPath(new URL('../check-commit-message.mjs', import.meta.url));

test('accepts scoped changes and breaking changes with a separate body', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'commit message '));
  t.after(() => rmSync(dir, { recursive: true }));
  const file = join(dir, 'COMMIT_EDITMSG');
  for (const message of [
    'fix(panel): preserve previous answers',
    'feat(oi-coding)!: require a revision ID\r\n\r\nBREAKING CHANGE: the ID is mandatory.\r\n',
  ]) {
    writeFileSync(file, message);
    const result = spawnSync(process.execPath, [checker, '--file', file]);
    assert.equal(result.status, 0, result.stderr.toString());
  }
  for (const message of [
    'fix: missing scope', 'fix(): empty scope', 'feat(Web): mixed case', 'wip(web): work in progress',
    'fix(web):no space', 'fix(web):  ', 'fix(web): 修复', 'fix(web): a change\nno separator', 'fixup! fix(web): old',
  ]) {
    writeFileSync(file, message);
    const result = spawnSync(process.execPath, [checker, '--file', file]);
    assert.equal(result.status, 1, message);
    assert.match(result.stderr.toString(), /type\(scope\)/);
  }
});
