import assert from 'node:assert/strict';
import { readdirSync } from 'node:fs';
import { join } from 'node:path';
import { run } from 'node:test';
import { spec } from 'node:test/reporters';

const directory = join(import.meta.dirname, 'distribution');
const groups = {
  pure: ['manifest', 'multinode-smoke', 'platform', 'promotion', 'release'],
  docker: ['bundle', 'candidate', 'compose', 'install', 'manifest-registry', 'standalone-smoke'],
};
const group = process.argv[2];
const names = [...groups.pure, ...groups.docker].map(name => `${name}.test.mjs`);
const inventory = readdirSync(directory).filter(name => name.endsWith('.test.mjs'));
assert.deepEqual(inventory.sort(), names.sort(), 'Classify each distribution test file in exactly one group');
const files = group === 'recovery' ? [join(directory, 'recovery.mjs')]
  : groups[group].map(name => join(directory, `${name}.test.mjs`));

// Node normally treats skips and TODOs as successful. Require real evidence in every file.
const pending = new Set(files);
const tests = run({ files, concurrency: group === 'pure' ? true : 1 });
tests.on('test:summary', ({ success, counts, file }) => {
  pending.delete(file);
  if (!success || !counts.passed || counts.skipped || counts.todo) {
    process.exitCode = 1;
    if (file) console.error(`Incomplete distribution checks: ${file}`);
  }
});
tests.once('end', () => {
  if (pending.size) {
    console.error('Missing test summaries:', ...pending);
    process.exitCode = 1;
  }
});
tests.compose(spec).pipe(process.stdout);
