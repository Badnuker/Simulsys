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
const repo = 'Badnuker/Simulsys';
const url = `https://github.com/${repo}/actions/runs`;
const repository = { id: 12, full_name: repo };
const ci = {
  id: 41, html_url: `${url}/41`, workflow_id: 7, run_attempt: 2, event: 'push',
  path: '.github/workflows/ci.yml', head_sha: sha, head_branch: branch,
  repository, head_repository: repository, created_at: '2026-04-05T12:00:01Z',
  status: 'completed', conclusion: 'success',
};
const other = { ...ci, id: 42, html_url: `${url}/42`, workflow_id: 8, path: '.github/workflows/other.yml' };
const main = { ...ci, id: 43, html_url: `${url}/43`, workflow_id: 9, path: '.github/workflows/main.yml', head_branch: 'main' };

// This is a deadlock guard for pwsh, not part of any watch deadline.
const processGuard = { encoding: 'utf8', timeout: 60_000 };
const scenario = fileURLToPath(new URL('./watch-ci-scenario.ps1', import.meta.url));

function watch(polls, options = {}, { jobs = {}, logs = {} } = {}) {
  const push = options.RunId ? {} : { Commit: sha, Branch: branch, RegistrationSeconds: 0 };
  const params = { ...push, PollSeconds: 1, TimeoutSeconds: 60, StartedAt: '2026-04-05T12:00:00Z', ...options };
  const ref = { ref: `refs/heads/${params.Branch}`, object: { type: 'commit', sha } };
  const responses = polls.map(poll => {
    if (poll === 'hang') return null;
    if (poll === 'interrupted') return { ExitCode: 130, StdErr: '' };
    if (typeof poll === 'string') return { ExitCode: 1, StdErr: poll };
    if (params.RunId) return { ExitCode: 0, StdOut: JSON.stringify(poll) };
    const pages = Array.isArray(poll)
      ? (poll.length ? poll.map(run => [run]) : [[]]).map(workflow_runs => ({ total_count: poll.length, workflow_runs }))
      : [poll];
    return { ExitCode: 0, StdOut: JSON.stringify(pages) };
  });
  const child = spawnSync('pwsh', ['-NoProfile', '-NonInteractive', '-File', scenario], {
    ...processGuard,
    input: JSON.stringify({ options: params, ref: JSON.stringify(ref), polls: responses, jobs, logs }),
  });
  assert.ifError(child.error);
  assert.equal(child.status, 0, child.stderr);
  return JSON.parse(child.stdout);
}

// A real child process exercises the CLI boundary. Never fall back to the
// developer's authenticated gh.
const fixture = String.raw`
const fs = require('node:fs');
const { api, responses, branch, sha } = JSON.parse(fs.readFileSync('scenario.json'));
const [command, endpoint, ...flags] = process.argv.slice(2);
function pages(key, items) {
  if (!flags.includes('--paginate') || !flags.includes('--slurp')) process.exit(97);
  const page = chunk => ({ total_count: items.length, [key]: chunk });
  return items.length ? items.map(item => page([item])) : [page([])];
}
if (command !== 'api' || flags.at(-2) !== '--hostname' || flags.at(-1) !== 'github.com') process.exit(99);
let data;
if (endpoint === api + '/git/ref/heads/' + branch) {
  const tip = responses.moved && fs.existsSync('checked') ? '0'.repeat(40) : sha;
  fs.writeFileSync('checked', '1');
  data = { ref: 'refs/heads/' + branch, object: { type: 'commit', sha: tip } };
} else if (endpoint === api + '/actions/runs') {
  if (!flags.includes('head_sha=' + sha) || !flags.includes('branch=' + branch)) process.exit(98);
  if (responses.error) {
    console.error(responses.error + ' token=privateDiagnostic');
    process.exit(1);
  }
  data = pages('workflow_runs', responses.runs);
} else if (endpoint === api + '/actions/runs/42') {
  data = responses.runs[0];
} else if (endpoint === 'stall') {
  // Orphan safeguard only: never complete within the outer pwsh guard.
  setTimeout(() => process.exit(91), 120000);
  return;
} else if (endpoint === api + '/actions/runs/42/attempts/2/jobs') {
  const job = { run_id: 42, run_attempt: 2, head_sha: sha, status: 'completed', name: 'Unit tests' };
  data = pages('jobs', [{ ...job, id: 55, conclusion: 'success' }, { ...job, id: 56, conclusion: 'failure' }]);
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

function watchCli(t, responses, options = {}) {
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
  const params = options.RunId ? options : { Branch: branch, RegistrationSeconds: 0, ...options };
  writeFileSync(join(dir, 'scenario.json'), JSON.stringify({ api: `repos/${repo}`, responses, sha, branch: params.Branch }));
  const result = spawnSync('pwsh', ['-NoProfile', '-NonInteractive', '-Command', `
    $ErrorActionPreference = 'Stop'
    $env:PATH = (Split-Path $env:FAKE_GH) + [IO.Path]::PathSeparator + $env:PATH
    if ((Get-Command gh -CommandType Application | Select-Object -First 1).Source -ne $env:FAKE_GH) { exit 99 }
    if ($env:WATCH_STALL -eq '1') {
      . (Join-Path (Split-Path $env:WATCH_SCRIPT) 'watch-ci-core.ps1')
      # An already-expired budget exercises process cancellation without waiting.
      $response = Invoke-GitHubProcess $env:FAKE_GH @('stall') 0
      if ($null -ne $response) { exit 98 }
      exit 0
    }
    $options = ConvertFrom-Json -AsHashtable $env:WATCH_PARAMS
    & $env:WATCH_SCRIPT @options
    exit $LASTEXITCODE
  `], {
    env: {
      ...process.env, FAKE_GH: fake,
      WATCH_SCRIPT: watcher, WATCH_PARAMS: JSON.stringify(params), WATCH_STALL: responses.stall ? '1' : '0',
    },
    ...processGuard,
  });
  assert.ifError(result.error);
  const output = result.stdout + result.stderr;
  assert.doesNotMatch(output, /privateDiagnostic|privateToken|privatePassword/);
  return { code: result.status, output };
}

test('recovers registration and watch interruptions and waits for later workflows on all pages', () => {
  const pending = { status: 'in_progress', conclusion: null };
  const result = watch([
    'TLS handshake timeout', [], [{ ...ci, ...pending }], 'interrupted', [ci], [ci, { ...other, ...pending }], [ci, other],
  ], { RegistrationSeconds: 2, PollSeconds: 0.4 });
  assert.equal(result.code, 0, result.output);
  assert.deepEqual(result.pollTimes, [0, 400, 800, 1200, 1600, 2000, 2400]);
  assert.match(result.output, /CI: in_progress .*runs\/41/);
  assert.match(result.output, /in_progress .*runs\/42/);
  assert.match(result.output, /success .*runs\/42/);
  assert.match(result.output, /All 2 Actions runs succeeded/);
});

test('main cannot use CI, a PR, fork, previous push or another SHA instead of its Main gate', () => {
  const result = watch([[
    { ...ci, head_branch: 'main' }, { ...main, head_branch: 'Main' }, { ...main, head_sha: '0'.repeat(40) },
    { ...main, created_at: '2026-04-05T11:59:59Z' }, { ...main, head_repository: { id: 13 } },
    { ...main, event: 'pull_request' }, { ...other, head_branch: 'main' },
  ].map((run, index) => ({ ...run, id: index + 1, html_url: `${url}/${index + 1}` }))],
  { Branch: 'main', Since: '2026-04-05T12:00:00Z' });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /Required Main push run missing/);
});

test('candidate requires the testing workflow, not the main gate', () => {
  const result = watch([[{ ...main, head_branch: branch }]]);
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /Required CI push run missing/);
});

test('main accepts its own fresh run and rejects the same evidence if the branch moved', (t) => {
  const runs = [ci, main];
  const options = { Commit: sha, Branch: 'main', Since: '2026-04-05T12:00:00Z' };
  const ok = watchCli(t, { runs }, options);
  assert.equal(ok.code, 0, ok.output);
  assert.match(ok.output, /Main: success .*runs\/43/);
  const changed = watchCli(t, { runs, moved: true }, options);
  assert.equal(changed.code, 1, changed.output);
  assert.match(changed.output, /Remote branch does not point/);
});

test('uses the latest attempt while another workflow is pending', () => {
  const pending = { ...ci, status: 'in_progress', conclusion: null };
  const failure = { ...other, conclusion: 'failure' };
  const rerun = { ...other, run_attempt: 3 };
  const recovered = watch([[pending, failure], [ci, rerun]]);
  assert.equal(recovered.code, 0, recovered.output);
  const unchanged = watch([[pending, failure], [ci, failure]]);
  assert.equal(unchanged.code, 1, unchanged.output);
  assert.match(unchanged.output, /did not succeed/);
});

test('HEAD: reports cancellation and failure separately and summarizes only failed jobs without tokens', (t) => {
  const result = watchCli(t, { runs: [{ ...ci, conclusion: 'cancelled' }, { ...other, conclusion: 'failure' }] });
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
  ['truncated listing', [{ total_count: 2, workflow_runs: [ci] }], /Incomplete GitHub/],
  ['disappearing pending run', [[ci, { ...other, status: 'queued', conclusion: null }], [ci]], /run disappeared/],
  ['repeated transport errors', ['EOF', 'EOF', 'EOF'], /transport error after three attempts/],
]) {
  test(`fails closed on ${name}`, () => {
    const result = watch(polls);
    assert.equal(result.code, 1, result.output);
    assert.match(result.output, expected);
    assert.equal(result.pollTimes.length, polls.length);
  });
}

test('missing runs fail exactly at the registration deadline', () => {
  const result = watch([[], [], []], { RegistrationSeconds: 2 });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /Required CI push run missing/);
  assert.deepEqual(result.pollTimes, [0, 1000, 2000]);
});

test('a stalled workflow clips the last poll delay to the remaining watch time', () => {
  const queued = { ...ci, status: 'queued', conclusion: null };
  const result = watch([[queued], [queued]], { PollSeconds: 0.6, TimeoutSeconds: 1 });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /CI watch timed out/);
  assert.deepEqual(result.delays, [600, 400]);
  assert.deepEqual(result.pollTimes, [0, 600]);
});

test('stalled requests share the watch deadline across retries', () => {
  const result = watch(['hang', 'hang'], { PollSeconds: 2, TimeoutSeconds: 35 });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /CI watch timed out/);
  assert.deepEqual(result.limits, [30000, 3000]);
  assert.deepEqual(result.pollTimes, [0, 32000]);
});

test('fails closed on a permanent GitHub CLI error without exposing diagnostics', t => {
  const result = watchCli(t, { error: 'HTTP 403' });
  assert.equal(result.code, 1, result.output);
  assert.match(result.output, /GitHub API request failed/);
});

test('the process adapter cuts off a stalled CLI without returning a response', t => {
  const result = watchCli(t, { stall: true });
  assert.equal(result.code, 0, result.output);
});

const manual = { ...other, name: 'Distribution rehearsal', event: 'workflow_dispatch' };
const active = { ...manual, status: 'in_progress', conclusion: null };
const inProgress = { status: 'in_progress', conclusion: null, started_at: '2026-04-05T12:00:00Z' };
const finished = (seconds, conclusion = 'success') => ({
  status: 'completed', conclusion, completed_at: `2026-04-05T12:00:${String(seconds).padStart(2, '0')}Z`,
});
const download = { ...inProgress, number: 2, name: 'Download artifact' };
const install = {
  run_id: 42, run_attempt: 2, head_sha: sha, name: 'offline / install (arm64, standalone)',
  id: 50, ...inProgress, steps: [download],
};
const events = output => output.trim().split(/\r?\n/).map(line => JSON.parse(line));
function jobPages(...pages) {
  const total_count = new Set(pages.flat().map(job => job.id)).size;
  return JSON.stringify(pages.map(jobs => ({ total_count, jobs })));
}

test('manual CLI emits parseable NDJSON including the failed job and exits nonzero', t => {
  const result = watchCli(t, { runs: [{ ...manual, conclusion: 'failure' }] }, { RunId: '42', Progress: true, Json: true });
  assert.equal(result.code, 1, result.output);
  const records = events(result.output);
  assert.equal(records[0].workflow, manual.name);
  assert.equal(records[0].required, false);
  assert.equal(records.at(-1).event, 'error');
  assert.ok(records.every(record => record.runId === 42));
  const failed = records.find(record => record.event === 'failure');
  assert.equal(failed.url, `${url}/42/job/56`);
  assert.match(failed.message, /TestUpload/);
});

test('slow step emits one stall for its attempt and median from matching successful sibling steps only', () => {
  const sibling = (id, seconds, name, conclusion) => ({
    ...install, id, name, ...finished(seconds, conclusion), steps: [{ ...download, ...finished(seconds, conclusion) }],
  });
  const siblings = [
    sibling(51, 1, 'offline / install (amd64, standalone)'),
    sibling(52, 2, 'offline / install (amd64, multinode)'),
    sibling(53, 0, 'offline / install (arm64, multinode)', 'skipped'),
    sibling(54, 0, 'online / install (arm64, standalone)'),
  ];
  const running = jobPages([install, siblings[0]], siblings);
  const last = { ...install, ...finished(5), steps: [{ ...download, ...finished(5) }] };
  const jobs = { '1/42/2': running, '2/42/2': running, '3/42/2': running, '4/42/2': jobPages([...siblings, last]) };
  const result = watch([active, active, active, manual], {
    RunId: 42, Progress: true, Json: true, StallSeconds: 3, StartedAt: '2026-04-05T12:00:02Z',
  }, { jobs });
  assert.equal(result.code, 0, result.output);
  assert.deepEqual(result.pollTimes, [0, 1000, 2000, 3000]);
  const records = events(result.output);
  const changes = records.filter(record => record.jobId === 50);
  assert.deepEqual(changes.map(({ event, status }) => `${event}:${status}`),
    ['job:in_progress', 'step:in_progress', 'stall:stalled', 'job:success', 'step:success']);
  const stall = changes[2];
  assert.equal(stall.step, 'Download artifact');
  assert.equal(stall.elapsedSeconds, 3);
  assert.equal(stall.siblingMedianSeconds, 1.5);
  assert.equal(stall.completedJobs, 4);
  assert.equal(stall.totalJobs, 5);
  assert.equal(changes.at(-1).elapsedSeconds, 5);
  assert.equal(records.at(-1).event, 'complete');
  assert.equal(records.at(-1).runId, 42);
  assert.equal(records.at(-1).commit, sha);
});

test('another step in the same job starts its own timer without reprinting a previous stall', () => {
  const first = jobPages([install]);
  const next = { ...inProgress, number: 3, name: 'Install', started_at: '2026-04-05T12:00:02Z' };
  const nextJob = { ...install, steps: [{ ...download, ...finished(2) }, next] };
  const second = jobPages([nextJob]);
  const end = jobPages([{ ...nextJob, ...finished(4), steps: [nextJob.steps[0], { ...next, ...finished(4) }] }]);
  const jobs = { '1/42/2': first, '2/42/2': first, '3/42/2': second, '4/42/2': second, '5/42/2': end };
  const result = watch([active, active, active, active, manual], { RunId: 42, Progress: true, StallSeconds: 1 }, { jobs });
  assert.equal(result.code, 0, result.output);
  assert.deepEqual(result.output.match(/(?:Download artifact|Install): stalled \(elapsed: \d+s\)/g),
    ['Download artifact: stalled (elapsed: 1s)', 'Install: stalled (elapsed: 1s)']);
});

test('reports failures before the run ends, suppresses duplicate logs, and starts fresh on retry', () => {
  const failed = {
    ...install, ...finished(1, 'failure'), html_url: 'https://evil.test',
    name: 'token=privateJob', steps: [{ ...download, name: 'Health check', ...finished(1, 'failure') }],
  };
  const page = jobPages([failed, { ...install, id: 51, steps: [{ ...download, name: 'password=privateStep' }] }]);
  const jobs = {
    '1/42/2': page, '2/42/2': page,
    '3/42/3': jobPages([{ ...failed, run_attempt: 3 }]), '4/42/3': jobPages([{ ...failed, run_attempt: 3 }]),
  };
  const logs = { 50: [
    ...Array.from({ length: 80 }, (_, i) => `error: minor failure ${i}`),
    'Error: spawnSync pwsh ETIMEDOUT token=privateLog https://evil.test/path?auth=privateUrl',
    'postgres: unhealthy', 'probe: -1', 'exec: 127',
  ].join('\n') };
  const result = watch([active, active, { ...active, run_attempt: 3 }, { ...manual, run_attempt: 3, conclusion: 'failure' }],
    { RunId: 42, Progress: true }, { jobs, logs });
  assert.equal(result.code, 1, result.output);
  assert.deepEqual(result.logRequests, ['1/50', '3/50']);
  assert.match(result.output, /Health check: failure/);
  assert.match(result.output, /postgres: unhealthy/);
  assert.match(result.output, /probe: -1/);
  assert.match(result.output, /exec: 127/);
  assert.equal(result.output.match(/spawnSync pwsh ETIMEDOUT/g)?.length, 2);
  assert.doesNotMatch(result.output, /minor failure 79|private|evil\.test/);
  assert.match(result.output, /did not succeed/);
});

test('push mode keeps the real gate distinct from manual runs in NDJSON across transient failures', () => {
  const result = watch(['EOF', [ci, manual]], { Json: true, Progress: true });
  assert.equal(result.code, 0, result.output);
  const records = events(result.output);
  assert.deepEqual(records.filter(r => r.event === 'run').map(r => [r.runId, r.required, r.attempt, r.status]),
    [[41, true, 2, 'success'], [42, false, 2, 'success']]);
  assert.equal(records.at(-1).event, 'complete');
});

for (const [what, run, jobBody, error] of [
  ['different run', ci, null, /run identity/],
  ['untrusted URL', { ...manual, html_url: 'https://evil.test/Badnuker/Simulsys/actions/runs/42' }, null, /run identity/],
  ['fork', { ...manual, head_repository: { id: 13, full_name: repo } }, null, /run identity/],
  ['truncated jobs', manual, JSON.stringify([{ total_count: 2, jobs: [install] }]), /Incomplete GitHub/],
  ['conflicting jobs', manual, jobPages([install], [{ ...install, ...finished(1) }]), /Conflicting GitHub/],
  ['stale attempt', manual, jobPages([{ ...install, run_attempt: 1 }]), /Invalid job/],
]) {
  test(`rejects ${what} when watching a single run`, () => {
    const result = watch([run], { RunId: 42, Progress: true }, { jobs: { '1/42/2': jobBody } });
    assert.equal(result.code, 1, result.output);
    assert.match(result.output, error);
    assert.doesNotMatch(result.output, /evil\.test/);
  });
}
