import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

const branch = 'integration/example/a';
const origin = 'git@github.com:Badnuker/Simulsys.git';
const script = new URL('../delivery.ps1', import.meta.url);

// Real local upload-pack/receive-pack exercise Git's ref advertisement, hooks
// and fast-forward checks. The only enabled transport is this private SSH shim.
function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), 'delivery test '));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const cwd = join(dir, 'client');
  const remote = join(dir, 'origin.git');
  const log = join(dir, 'events');
  const receipt = join(cwd, '.git', 'simulsys', 'delivery.json');
  const ssh = join(dir, 'ssh.sh').replaceAll('\\', '/');
  const env = {
    ...Object.fromEntries(Object.entries(process.env).filter(([name]) => !/^(GIT|GH)_/i.test(name))),
    GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_GLOBAL: join(dir, 'empty'),
    GIT_ALLOW_PROTOCOL: 'ssh', GIT_SSH_COMMAND: `sh '${ssh.replaceAll("'", "'\\''")}'`, GIT_SSH_VARIANT: 'ssh',
    GIT_AUTHOR_NAME: 'Tester', GIT_AUTHOR_EMAIL: 'test@example.org',
    GIT_COMMITTER_NAME: 'Tester', GIT_COMMITTER_EMAIL: 'test@example.org',
    REMOTE_DIR: remote.replaceAll('\\', '/'), EVENTS: log.replaceAll('\\', '/'),
  };
  mkdirSync(cwd);
  const git = (...args) => execFileSync('git', args, { cwd, env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }).trim();
  const bare = (...args) => git('--git-dir', remote, ...args);
  writeFileSync(ssh, `#!/bin/sh
set -eu
if test "$1" = -o && test "$2" = SendEnv=GIT_PROTOCOL; then shift 2; fi
test "$1" = git@github.com || exit 91
case "$2" in
  "git-upload-pack 'Badnuker/Simulsys.git'") exec git-upload-pack "$REMOTE_DIR" ;;
  "git-receive-pack 'Badnuker/Simulsys.git'")
    echo push >>"$EVENTS"
    if test -n "\${RACE:-}"; then git --git-dir="$REMOTE_DIR" update-ref refs/heads/main "$RACE"; fi
    exec git-receive-pack "$REMOTE_DIR" ;;
  *) exit 92 ;;
esac
`);
  git('init', '-b', 'main');
  git('init', '--bare', '-b', 'main', remote);
  git('remote', 'add', 'origin', origin);
  git('config', 'core.hooksPath', '.hooks test');
  git('config', 'push.followTags', 'true');
  mkdirSync(join(cwd, 'scripts'));
  copyFileSync(script, join(cwd, 'scripts', 'delivery.ps1'));
  writeFileSync(join(cwd, 'scripts', 'check-delivery.ps1'), `param([int]$GoParallelism)
if ($GoParallelism -ne 2) { exit 95 }
Add-Content -LiteralPath $env:EVENTS gate
if ($env:FAIL_GATE) { exit 2 }
if ($env:DIRTY_GATE) { Set-Content untracked changed }
exit 0
`);
  writeFileSync(join(cwd, 'scripts', 'watch-ci.ps1'), `param([string]$Branch, [string]$Commit, [DateTimeOffset]$Since, [switch]$Progress, [switch]$Json)
$tip = git --git-dir=$env:REMOTE_DIR rev-parse "refs/heads/$Branch"
if (!$Progress -or !$Json -or $Commit -cne $tip -or $Since.Offset.Ticks -ne 0) { exit 96 }
Add-Content -LiteralPath $env:EVENTS "watch $Branch $Commit $($Since.ToUnixTimeMilliseconds())"
if ($env:FAIL_WATCH -ceq $Branch) { exit 3 }
$ids = if ($Branch -ceq 'main') { 300 } elseif ($env:MISSING_RUN) { 100 } else { 100, 200 }
foreach ($id in $ids) {
  @{ event='run'; commit=$Commit; runId=$id; status='success'; required=($id -ne 200) } | ConvertTo-Json -Compress
}
if (!$env:PARTIAL_WATCH) { @{ event='complete'; status='success' } | ConvertTo-Json -Compress }
exit 0
`);
  mkdirSync(join(cwd, '.hooks test'));
  writeFileSync(join(cwd, '.hooks test', 'pre-push'), `#!/bin/sh
set -eu
test "$PWD" = "$(git rev-parse --show-toplevel)" || test -d .git
echo "hook $1 $2 $(cat)" >>"$EVENTS"
test -z "\${REJECT:-}"
`, { mode: 0o755 });
  git('add', '.');
  git('commit', '-m', 'base');
  const base = git('rev-parse', 'HEAD');
  git('push', 'origin', 'main');
  git('switch', '-c', branch);
  git('commit', '--allow-empty', '-m', 'intermediate');
  const middle = git('rev-parse', 'HEAD');
  git('commit', '--allow-empty', '-m', 'candidate');
  const sha = git('rev-parse', 'HEAD');
  git('tag', '-a', 'private-tag', '-m', 'do not push');
  writeFileSync(log, '');
  function run(action, options = {}, failure, ...pins) {
    const result = spawnSync('pwsh', ['-NoProfile', '-NonInteractive', '-File', 'scripts/delivery.ps1', action, ...pins], {
      cwd, env: { ...env, ...options }, encoding: 'utf8', timeout: 30_000,
    });
    assert.ifError(result.error);
    const output = result.stdout + result.stderr;
    assert.doesNotMatch(output, /privateToken/);
    assert.equal(result.status, failure ? 1 : 0, output);
    if (failure) assert.match(output, failure);
    return result.stdout;
  }
  const events = () => readFileSync(log, 'utf8').split(/\r?\n/).filter(Boolean);
  const state = () => JSON.parse(readFileSync(receipt, 'utf8'));
  return { run, cwd, git, bare, events, base, middle, sha, state, receipt };
}

test('status is local and read-only; dirty, wrong, untrusted or unverified inputs cannot deliver', t => {
  const { run, cwd, git, base, sha, events, receipt } = fixture(t);
  git('remote', 'set-url', '--push', 'origin', 'https://privateToken@github.com/Badnuker/Simulsys.git');
  writeFileSync(join(cwd, 'untracked'), 'change');
  assert.deepEqual(JSON.parse(run('status')), { branch, head: sha, main: base, dirty: true, receipt: null });
  assert.equal(existsSync(join(cwd, '.git', 'simulsys')), false);
  run('candidate', {}, /clean checkout/);
  rmSync(join(cwd, 'untracked'));
  run('candidate', {}, /checked-out/, '-Commit', base);
  run('candidate', {}, /checked-out/, '-Branch', 'integration/wrong');
  run('candidate', {}, /trusted/);
  git('remote', 'set-url', '--push', 'origin', origin);
  run('merge', {}, /successful candidate receipt/);
  git('switch', 'main');
  run('candidate', {}, /integration/);
  assert.deepEqual(events(), []);
  assert.equal(existsSync(receipt), false);
});

test('gate, post-gate cleanliness and installed pre-push hook all veto candidate writes', t => {
  const { run, bare, cwd, events, base, sha } = fixture(t);
  run('candidate', { FAIL_GATE: '1' }, /gate failed/);
  run('candidate', { DIRTY_GATE: '1' }, /clean checkout/);
  rmSync(join(cwd, 'untracked'));
  run('candidate', { REJECT: '1' }, /push failed/);
  assert.deepEqual(events(), ['gate', 'gate', 'gate', 'push', `hook origin ${origin} ${sha} ${sha} refs/heads/${branch} ${'0'.repeat(40)}`]);
  assert.equal(bare('show-ref'), `${base} refs/heads/main`);
});

test('interrupted watches resume the two distinct pushes, including Main cleanup, without repeating writes', t => {
  const { run, git, bare, base, sha, events, state } = fixture(t);
  const start = Date.now();
  run('candidate', { FAIL_WATCH: branch }, /candidate CI/);
  const since = state().candidateSince;
  assert.ok(since >= start && since <= Date.now());
  assert.equal(bare('rev-parse', 'main'), base);
  run('merge', {}, /successful candidate receipt/);
  run('candidate', {}, null, '-Branch', branch, '-Commit', sha);
  assert.deepEqual(state().candidateRuns, [100, 200]);
  run('merge', { FAIL_WATCH: 'main' }, /main CI/, '-Branch', branch, '-Commit', sha);
  const mainSince = state().mainSince;
  assert.ok(mainSince > since);
  assert.equal(git('rev-parse', 'main'), sha);
  assert.equal(git('branch', '--show-current'), branch);
  assert.equal(bare('rev-parse', 'main'), sha);
  bare('update-ref', '-d', `refs/heads/${branch}`, sha);
  run('merge');
  assert.deepEqual(state().mainRuns, [300]);
  assert.equal(bare('show-ref'), `${sha} refs/heads/main`);
  assert.deepEqual(events().filter(line => !line.startsWith('hook ')), [
    'gate', 'push', `watch ${branch} ${sha} ${since}`, `watch ${branch} ${sha} ${since}`,
    'gate', `watch ${branch} ${sha} ${since}`, 'push', `watch main ${sha} ${mainSince}`, `watch main ${sha} ${mainSince}`,
  ]);
});

test('merge checks both tips, all original CI evidence and full delivery again before fast-forward', t => {
  const { run, git, bare, base, middle, sha, events, receipt } = fixture(t);
  run('candidate');
  bare('update-ref', `refs/heads/${branch}`, middle);
  run('merge', {}, /moved/);
  bare('update-ref', `refs/heads/${branch}`, sha);
  bare('update-ref', 'refs/heads/main', middle);
  run('merge', {}, /moved/);
  bare('update-ref', 'refs/heads/main', base);
  git('update-ref', 'refs/heads/main', middle);
  run('merge', {}, /moved/);
  git('update-ref', 'refs/heads/main', base);
  run('merge', { FAIL_GATE: '1' }, /gate failed/);
  run('merge', { FAIL_WATCH: branch }, /candidate CI/);
  run('merge', { PARTIAL_WATCH: '1' }, /candidate CI/);
  run('merge', { MISSING_RUN: '1' }, /disappeared/);
  assert.equal(git('rev-parse', 'main'), base);
  assert.equal(bare('rev-parse', 'main'), base);
  assert.equal(events().filter(line => line === 'push').length, 1);
  writeFileSync(receipt, '{"branch":"integration/example/a","commit":"privateToken"}');
  run('merge', {}, /Invalid local delivery receipt/);
  rmSync(receipt);
  run('candidate', {}, /Missing original/);
  run('merge', {}, /successful candidate receipt/);
});

test('a rejected main push leaves a recoverable local fast-forward; an advertised ancestor race is not accepted', t => {
  const { run, git, bare, base, middle, sha } = fixture(t);
  run('candidate');
  run('merge', { REJECT: '1' }, /main push failed/);
  assert.equal(git('rev-parse', 'main'), sha);
  assert.equal(bare('rev-parse', 'main'), base);
  run('merge', { RACE: middle }, /main push failed/);
  assert.equal(bare('rev-parse', 'main'), middle);
  run('merge', {}, /moved/);
  bare('update-ref', 'refs/heads/main', base);
  run('merge');
  assert.equal(bare('rev-parse', 'main'), sha);
});
