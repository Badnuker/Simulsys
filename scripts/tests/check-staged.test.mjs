import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

// Never inherit the caller's index or global hooks path in the disposable repository.
const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('GIT_')));
// The hook launches its own Node test runner, not a nested suite in this worker.
delete env.NODE_TEST_CONTEXT;
env.GIT_CONFIG_GLOBAL = '/dev/null';
env.GIT_CONFIG_NOSYSTEM = '1';
env.PYTHONDONTWRITEBYTECODE = '1';

function write(root, name, text) {
  const file = path.join(root, name);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, text);
}

function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, env, encoding: 'utf8', stdio: 'pipe' }).trim();
}

function repo(t) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'staged checks '));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  git(root, 'init', '-q');
  git(root, 'config', 'user.email', 'hooks@example.test');
  git(root, 'config', 'user.name', 'Hook Test');
  for (const name of ['install-hooks.ps1', 'check-staged.mjs', 'check-unused-web-files.mjs']) {
    write(root, `scripts/${name}`, fs.readFileSync(new URL(`../${name}`, import.meta.url)));
  }
  write(root, 'go.mod', 'module example.com/hook\n\ngo 1.23\n');
  write(root, 'internal/archguard/guard_test.go', `package archguard
import ("os"; "testing")
func TestGuard(t *testing.T) {
  if _, err := os.Stat("../../forbidden"); err == nil { t.Fatal("architecture violation") }
}
`);
  write(root, 'buf.yaml', 'version: v2\nmodules:\n  - path: proto\n');
  write(root, 'proto/sample/v1/sample.proto', 'syntax = "proto3"; package sample.v1; message Sample {}\n');
  return root;
}

function install(root) {
  git(root, 'add', '-A');
  git(root, 'commit', '-qm', 'test(hooks): seed disposable repository');
  execFileSync('pwsh', ['-NoProfile', '-File', 'scripts/install-hooks.ps1'], { cwd: root, env });
}

function check(root, failure) {
  const { status, stdout, stderr } = spawnSync('git', ['hook', 'run', 'pre-commit'], {
    cwd: root, env, encoding: 'utf8',
  });
  const output = stdout + stderr;
  if (failure) {
    assert.notEqual(status, 0, output);
    assert.match(output, failure);
  } else {
    assert.equal(status, 0, output);
  }
}

test('format the index, vet transitive test callers, and widen on a deleted package', t => {
  const root = repo(t);
  const file = 'api/with space.go';
  write(root, file, 'package api\n\nfunc Value() string { return "base" }\n');
  write(root, 'middle/value.go', 'package middle\nimport "example.com/hook/api"\nvar Value = api.Value()\n');
  write(root, 'caller/use_test.go', 'package caller\nimport "example.com/hook/middle"\nvar _ string = middle.Value\n');
  write(root, 'unrelated/value.go', 'package unrelated\n');
  write(root, 'old/name.go', 'package old\n');
  install(root);

  write(root, file, 'package api;func Value()int{return 2}\n');
  git(root, 'add', file);
  write(root, file, 'package api\n\nfunc Value() int { return 2 }\n');
  check(root, /gofmt.*with space\.go/);
  git(root, 'add', file);
  check(root, /cannot use middle.Value/);

  write(root, file, 'package api\n\nfunc Value() string { return "new" }\n');
  git(root, 'add', file);
  write(root, 'unrelated/value.go', 'package unrelated\nvar _ = undefinedName\n');
  check(root);
  git(root, 'mv', 'old/name.go', 'moved.txt');
  check(root, /undefinedName/);
});

test('docs still enforce architecture rules without vetting unrelated packages', t => {
  const root = repo(t);
  write(root, 'unrelated/value.go', 'package unrelated\nvar _ = undefinedName\n');
  install(root);
  write(root, 'guide.md', 'text');
  git(root, 'add', 'guide.md');
  check(root);
  write(root, 'forbidden', '');
  check(root, /architecture violation/);
});

test('a staged skip cannot be hidden by a passing unstaged distribution test', t => {
  const root = repo(t);
  for (const name of ['scripts/check-distribution.mjs', 'scripts/distribution', 'internal/shared/builtinmanifests',
    'internal/panel/migrations', 'docker/go-judge/Dockerfile', 'plugins/oi_coding/manifest.json']) {
    fs.cpSync(new URL(`../../${name}`, import.meta.url), path.join(root, name), { recursive: true });
  }
  install(root);
  const file = 'scripts/distribution/platform.test.mjs';
  const original = fs.readFileSync(path.join(root, file), 'utf8');
  write(root, file, original + "\ntest.skip('missing native evidence');\n");
  git(root, 'add', file);
  write(root, file, original);
  check(root, /Incomplete distribution checks: .*platform\.test\.mjs/);
});

test('workspace selectors include SDK consumers; lockfile changes restore the full test gate', t => {
  const root = repo(t);
  write(root, 'package.json', JSON.stringify({
    private: true, scripts: { 'lint:unused': 'node scripts/check-unused-web-files.mjs' },
  }));
  write(root, 'pnpm-workspace.yaml', "packages:\n  - 'web/*'\n  - 'web/plugin-slots/*'\n");
  for (const [dir, name] of [['spa', 'spa'], ['e2e', 'e2e'], ['plugin-bridge-sdk', 'plugin-bridge-sdk'],
  ['plugin-slots/reference-all-slots', 'slot-reference-all-slots']]) {
    const sdk = name === 'plugin-bridge-sdk';
    write(root, `web/${dir}/package.json`, JSON.stringify({
      name: `@simulsys/${name}`, version: '1.0.0',
      dependencies: sdk || name === 'e2e' ? {} : { '@simulsys/plugin-bridge-sdk': 'workspace:*' },
      scripts: {
        typecheck: 'node --check src/main.mjs', test: 'node unit.test.mjs',
        ...(sdk && { build: 'node build.mjs' })
      },
    }));
    write(root, `web/${dir}/src/main.mjs`, 'export const version = 1;\n');
    write(root, `web/${dir}/unit.test.mjs`, "import './src/main.mjs';\n");
  }
  write(root, 'web/plugin-bridge-sdk/build.mjs', `import fs from 'node:fs';
fs.mkdirSync('dist', { recursive: true });
fs.copyFileSync('src/main.mjs', 'dist/index.d.ts');
`);
  install(root);
  fs.mkdirSync(path.join(root, 'node_modules'));
  write(root, 'web/spa/unit.test.mjs', 'throw Error("full suite ran");\n');
  write(root, 'web/plugin-slots/reference-all-slots/src/main.mjs', 'invalid slot syntax;');
  const spa = 'web/spa/src/main.mjs';
  const bridge = 'web/plugin-bridge-sdk/src/main.mjs';
  const example = 'testdata/subjective/scoring.json';
  write(root, example, '[]\n');
  git(root, 'add', example);
  write(root, spa, 'invalid consumer syntax;');
  check(root, /invalid consumer syntax/);
  git(root, 'rm', '-q', '--cached', example);
  write(root, spa, 'export const version = 2;\n');
  git(root, 'add', spa);
  check(root);
  write(root, bridge, 'invalid sdk syntax;');
  check(root, /invalid sdk syntax/);

  write(root, spa, 'export const version = 1;\n');
  write(root, bridge, 'export const version = 3;\n');
  git(root, 'add', spa, bridge);
  check(root, /invalid slot syntax/);

  write(root, 'web/plugin-slots/reference-all-slots/src/main.mjs', 'export const version = 1;\n');
  write(root, bridge, 'export const version = 1;\n');
  git(root, 'add', bridge);
  git(root, 'mv', spa, 'removed.mjs');
  check(root, /Cannot find module.*main\.mjs/);
  git(root, 'mv', 'removed.mjs', spa);
  write(root, 'pnpm-lock.yaml', "lockfileVersion: '9.0'\n");
  git(root, 'add', 'pnpm-lock.yaml');
  check(root, /full suite ran/);
  assert.equal(git(root, 'diff', '--name-only', '--', 'pnpm-lock.yaml'), '');
});

test('linked worktrees use the shared virtualenv but import their own SDK sources', t => {
  const common = git(new URL('../../', import.meta.url), 'rev-parse', '--path-format=absolute', '--git-common-dir');
  const venv = path.resolve(common, '../sdk/python/.venv');
  if (!fs.existsSync(venv)) return t.skip('Requires the Python SDK development virtualenv');
  const root = repo(t);
  write(root, 'sdk/python/src/fixture_sdk.py', 'version = 1\n');
  write(root, 'sdk/python/tests/test_version.py', `from fixture_sdk import version

def test_version():
    assert version == 1, 'linked SDK changed'
`);
  install(root);
  const linked = path.join(root, 'linked checkout');
  git(root, 'worktree', 'add', '--detach', linked);
  write(linked, 'sdk/python/src/fixture_sdk.py', 'version = 2\n');
  git(linked, 'add', 'sdk/python/src/fixture_sdk.py');
  const localVenv = path.join(root, 'sdk/python/.venv');
  fs.symlinkSync(venv, localVenv, 'junction');
  try {
    check(linked, /linked SDK changed/);
  } finally {
    fs.unlinkSync(localVenv);
  }
});
