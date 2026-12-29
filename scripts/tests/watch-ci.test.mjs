import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const watcher = fileURLToPath(new URL('../watch-ci.ps1', import.meta.url));
const sha = execFileSync('git', ['-C', dirname(watcher), 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
const branch = 'integration/test';
const url = 'https://github.com/example/project/actions/runs';
const ci = {
  id: 41, html_url: `${url}/41`, workflow_id: 7, run_attempt: 2, event: 'push',
  path: '.github/workflows/ci.yml', head_sha: sha, head_branch: branch,
  repository: { id: 12 }, head_repository: { id: 12 }, created_at: '2026-04-05T12:00:01Z',
  status: 'completed', conclusion: 'success',
};
const other = { ...ci, id: 42, html_url: `${url}/42`, workflow_id: 8, path: '.github/workflows/other.yml' };
const main = { ...ci, id: 43, html_url: `${url}/43`, workflow_id: 9, path: '.github/workflows/main.yml', head_branch: 'main' };

// A real child process exercises the CLI boundary, including timeouts and
// interrupted reads. Never fall back to the developer's authenticated gh.
const fixture = String.raw`
const fs = require('node:fs');
const { api, responses, branch, sha } = JSON.parse(fs.readFileSync('scenario.json'));
const [command, endpoint, ...flags] = process.argv.slice(2);
function next(key, entries) {
  const index = fs.existsSync(key) ? Number(fs.readFileSync(key)) : 0;
  fs.writeFileSync(key, String(index + 1));
  return entries[Math.min(index, entries.length - 1)];
}
function pages(key, items) {
  const page = chunk => ({ total_count: items.length, [key]: chunk });
  return items.length ? items.map(item => page([item])) : [page([])];
}
if (command !== 'api') process.exit(99);
let data;
if (endpoint === api + '/git/ref/heads/' + branch) {
  data = { ref: 'refs/heads/' + branch, object: { type: 'commit', sha: next('refs', responses.refs || [sha]) } };
} else if (endpoint === api + '/actions/runs') {
  if (!flags.includes('head_sha=' + sha) || !flags.includes('branch=' + branch)) process.exit(98);
  const poll = next('polls', responses.polls);
  if (poll === 'hang') { setTimeout(() => process.exit(91), 30000); return; }
  if (typeof poll === 'string') {
    console.error(poll + ' token=privateDiagnostic');
    process.exit(poll === 'interrupted' ? 130 : 1);
  }
  data = Array.isArray(poll) ? pages('workflow_runs', poll) : [poll];
} else if (endpoint === api + '/actions/runs/42/attempts/2/jobs') {
  data = pages('jobs', [{ id: 55, conclusion: 'success' }, { id: 56, conclusion: 'failure' }]);
} else if (endpoint === api + '/actions/jobs/56/logs') {
  console.log('2026-04-05T12:02:30.123456Z --- FAIL: TestUpload (0.01s)');
  console.log('2026-04-05T12:02:30.123456Z     api_test.go:51: mismatch token=privateToken');
  console.log('2026-04-05T12:02:31.123456Z FAIL');
  process.exit(0);
} else {
  console.error('HTTP 404 password=privatePassword');
  process.exit(1);
}
console.log(JSON.stringify(data));
`;

function watch(t, responses, options = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'ci watch '));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const windows = process.platform === 'win32';
  const fake = join(dir, windows ? 'gh.cmd' : 'gh');
  if (windows) {
    writeFileSync(fake, `@echo off\r\ncd /d "%~dp0"\r\n"${process.execPath}" fake.cjs %*\r\n`);
    writeFileSync(join(dir, 'fake.cjs'), fixture);
  } else {
    writeFileSync(fake, `#!/usr/bin/env node\nprocess.chdir(__dirname);\n${fixture}`, { mode: 0o755 });
  }
  const params = { Branch: branch, RegistrationSeconds: 0, PollSeconds: 0.02, TimeoutSeconds: 6, ...options };
  writeFileSync(join(dir, 'scenario.json'), JSON.stringify({ api: 'repos/{owner}/{repo}', responses, sha, branch: params.Branch }));
  const result = spawnSync('pwsh', ['-NoProfile', '-NonInteractive', '-Command', `
    $env:PATH = (Split-Path $env:FAKE_GH) + [IO.Path]::PathSeparator + $env:PATH
    if ((Get-Command gh -CommandType Application | Select-Object -First 1).Source -ne $env:FAKE_GH) { exit 99 }
    $options = ConvertFrom-Json -AsHashtable $env:WATCH_PARAMS
    & $env:WATCH_SCRIPT @options
    exit $LASTEXITCODE
  `], {
    env: {
      ...process.env, FAKE_GH: fake,
      WATCH_SCRIPT: watcher, WATCH_PARAMS: JSON.stringify(params)
    },
    encoding: 'utf8', timeout: 10000,
  });
  assert.ifError(result.error);
  const output = result.stdout + result.stderr;
  assert.doesNotMatch(output, /privateDiagnostic|privateToken|privatePassword/);
  return { code: result.status, output };
}

test('HEAD: recovers registration and watch interruptions and waits for later workflows on all pages', (t) => {
  const pending = { status: 'in_progress', conclusion: null };
  const result = watch(t, {
    polls: [
      'TLS handshake timeout', [], [{ ...ci, ...pending }], 'interrupted', [ci], [ci, { ...other, ...pending }], [ci, other],
    ]
  }, { RegistrationSeconds: 2 });
  assert.equal(result.code, 0, result.output);
  assert.match(result.output, /CI: in_progress .*runs\/41/);
  assert.match(result.output, /in_progress .*runs\/42/);
  assert.match(result.output, /success .*runs\/42/);
  assert.match(result.output, /All 2 Actions runs succeeded/);
});

test('main cannot use CI, a PR, fork, previous push or another SHA instead of its Main gate', (t) => {
  const result = watch(t, {
    polls: [[
      { ...ci, head_branch: 'main' }, { ...main, head_branch: 'Main' }, { ...main, head_sha: '0'.repeat(40) },
      { ...main, created_at: '2026-04-05T11:59:59Z' }, { ...main, head_repository: { id: 13 } },
      { ...main, event: 'pull_request' }, { ...other, head_branch: 'main' },
    ]]
  }, { Branch: 'main', Commit: sha, Since: '2026-04-05T12:00:00Z' });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /Required Main push run missing/);
});

test('candidate requires the testing workflow, not the main gate', t => {
  const result = watch(t, { polls: [[{ ...main, head_branch: branch }]] });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /Required CI push run missing/);
});

test('main accepts its own fresh run and rejects the same evidence if the branch moved', (t) => {
  const polls = [[ci, main]];
  const options = { Commit: sha, Branch: 'main', Since: '2026-04-05T12:00:00Z' };
  const ok = watch(t, { polls }, options);
  assert.equal(ok.code, 0, ok.output);
  const changed = watch(t, { polls, refs: [sha, '0'.repeat(40)] }, options);
  assert.equal(changed.code, 1, changed.output);
  assert.match(changed.output, /Remote branch does not point/);
});

test('uses the latest attempt while another workflow is pending', t => {
  const pending = { ...ci, status: 'in_progress', conclusion: null };
  const failure = { ...other, conclusion: 'failure' };
  const rerun = { ...other, run_attempt: 3 };
  const recovered = watch(t, { polls: [[pending, failure], [ci, rerun]] });
  assert.equal(recovered.code, 0, recovered.output);
  const unchanged = watch(t, { polls: [[pending, failure], [ci, failure]] });
  assert.equal(unchanged.code, 1, unchanged.output);
  assert.match(unchanged.output, /did not succeed/);
});

test('reports cancellation and failure separately and summarizes only failed jobs without tokens', (t) => {
  const result = watch(t, { polls: [[{ ...ci, conclusion: 'cancelled' }, { ...other, conclusion: 'failure' }]] });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /cancelled .*runs\/41/);
  assert.match(result.output, /failure .*runs\/42/);
  assert.match(result.output, /runs\/42\/job\/56/);
  assert.doesNotMatch(result.output, /job\/55/);
  assert.match(result.output, /Format: go/);
  assert.match(result.output, /TestUpload/);
  assert.match(result.output, /mismatch token=\[REDACTED\]/);
});

for (const [name, polls, expected] of [
  ['missing runs', [[]], /Required CI push run missing/],
  ['truncated listing', [{ total_count: 2, workflow_runs: [ci] }], /Incomplete GitHub/],
  ['disappearing pending run', [[ci, { ...other, status: 'queued', conclusion: null }], [ci]], /run disappeared/],
  ['repeated transport errors', ['EOF'], /transport error after three attempts/],
  ['permanent GitHub error', ['HTTP 403'], /GitHub API request failed/],
  ['stalled workflow', [[{ ...ci, status: 'queued', conclusion: null }]], /CI watch timed out/],
  ['stalled GitHub CLI', ['hang'], /CI watch timed out/],
]) {
  test(`fails closed on ${name}`, (t) => {
    const result = watch(t, { polls }, { TimeoutSeconds: name.startsWith('stalled') ? 1 : 6 });
    assert.equal(result.code, 1, result.output);
    assert.match(result.output, expected);
  });
}
