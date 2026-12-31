import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { detectFormat, parseTestLog, redactText, summarizeLog } from '../summarize-test-logs.mjs';

const scriptPath = fileURLToPath(new URL('../summarize-test-logs.mjs', import.meta.url));

function runCli(args) {
  return spawnSync(process.execPath, [scriptPath, ...args], { encoding: 'utf8' });
}

test('preserves each runner in check.ps1 and strips structured credentials', () => {
  const summary = summarizeLog([
    '==> go vet ./...',
    '==> go test -count=1 ./internal/archguard',
    'ok  simulsys/internal/archguard 0.201s',
    '==> pytest sdk/python/tests',
    '64 passed in 0.31s',
    '==> pnpm -r test',
    'web/spa test: Tests 1 failed | 5 passed (6)',
    'web/spa test: FAIL  src/test.ts > example',
    'web/spa test: Error: {"password":"redaction-sentinel"}',
    'web/spa test: ❯ src/test.ts:12:1',
  ].join('\n'), { exitCode: 1 });
  assert.match(summary, /pytest: 64 passed/);
  assert.match(summary, /vitest: 5 passed, 1 failed/);
  assert.match(summary, /src\/test.ts:12/);
  assert.doesNotMatch(summary, /redaction-sentinel/);
  assert.doesNotMatch(redactText('Error: Cookie: sid=must-hide\nsim_node_must-hide'), /must-hide/);
});

test('summarizes Go failures with assertion, location and package totals', () => {
  const log = [
    '=== RUN   TestOK',
    '--- PASS: TestOK (0.00s)',
    '=== RUN   TestBad',
    '    foo_test.go:42: expected 1, got 2',
    '--- FAIL: TestBad (0.00s)',
    'FAIL',
    'FAIL\texample.com/pkg\t0.123s',
    'ok  \texample.com/okpkg\t0.100s',
    '',
  ].join('\n');
  assert.equal(detectFormat(log), 'go');
  const summary = summarizeLog(log, { logPath: 'go.log', exitCode: 1 });
  assert.match(summary, /Format: go/);
  assert.match(summary, /Result: FAILED/);
  assert.match(summary, /Totals: 1 passed, 1 failed, 0 skipped/);
  assert.match(summary, /Packages: 1 passed, 1 failed/);
  assert.match(summary, /TestBad/);
  assert.match(summary, /assertion: expected 1, got 2/);
  assert.match(summary, /at: foo_test\.go:42/);
  assert.match(summary, /Full log: go\.log/);
});

test('summarizes Go build failures without test markers', () => {
  const log = [
    '# example.com/pkg',
    './foo.go:12:3: undefined: missingThing',
    'FAIL\texample.com/pkg [build failed]',
    '',
  ].join('\n');
  const summary = summarizeLog(log, { logPath: 'go-build.log', exitCode: 1 });
  assert.match(summary, /Format: go/);
  assert.match(summary, /build example\.com\/pkg/);
  assert.match(summary, /foo\.go:12/);
  assert.match(summary, /Result: FAILED/);
});

test('summarizes Vitest logs including pnpm recursive prefixes', () => {
  const log = [
    'web/spa test:  ❯ src/foo.test.ts (3 tests | 1 failed) 12ms',
    'web/spa test:    ✓ passes',
    'web/spa test:    × fails',
    'web/spa test:  FAIL  src/foo.test.ts > suite > fails',
    'web/spa test: AssertionError: expected 1 to be 2',
    'web/spa test:  ❯ src/foo.test.ts:15:20',
    'web/spa test:  Test Files  1 failed | 1 passed (2)',
    'web/spa test:       Tests  1 failed | 4 passed | 1 todo (6)',
    'web/bridge test:  Test Files  2 passed (2)',
    'web/bridge test:       Tests  3 passed (3)',
    '',
  ].join('\n');
  assert.equal(detectFormat(log), 'vitest');
  const summary = summarizeLog(log, { logPath: 'vitest.log', exitCode: 1 });
  assert.match(summary, /Format: vitest/);
  assert.match(summary, /Totals: 7 passed, 1 failed, 1 skipped/);
  assert.match(summary, /Test files: 3 passed, 1 failed, 0 skipped/);
  assert.match(summary, /src\/foo\.test\.ts > suite > fails/);
  assert.match(summary, /AssertionError: expected 1 to be 2/);
  assert.match(summary, /at: src\/foo\.test\.ts:15/);
});

test('summarizes pytest failures and errors', () => {
  const log = [
    '=================================== FAILURES ===================================',
    '_______________________________ test_bad _______________________________________',
    '    def test_bad():',
    '>       assert 1 == 2',
    'E       assert 1 == 2',
    'tests/test_x.py:12: AssertionError',
    '=========================== short test summary info ============================',
    'FAILED tests/test_x.py::test_bad - assert 1 == 2',
    'ERROR tests/test_y.py - ImportError: missing',
    '================== 1 failed, 3 passed, 1 error in 0.12s ==================',
    '',
  ].join('\n');
  assert.equal(detectFormat(log), 'pytest');
  const summary = summarizeLog(log, { logPath: 'pytest.log', exitCode: 1 });
  assert.match(summary, /Format: pytest/);
  assert.match(summary, /Totals: 3 passed, 1 failed, 0 skipped, 1 errors/);
  assert.match(summary, /tests\/test_x\.py::test_bad/);
  assert.match(summary, /assertion: assert 1 == 2/);
  assert.match(summary, /at: tests\/test_x\.py:12/);
  assert.match(summary, /ERROR|tests\/test_y\.py/);
});

test('summarizes Playwright failures with assertion details', () => {
  const log = [
    'Running 3 tests using 1 worker',
    '',
    '  1) [chromium] › tests/foo.spec.ts:10:5 › Suite › test bad ─────────────────────',
    '    Error: expect(received).toBe(expected)',
    '    Expected: 2',
    '    Received: 1',
    '    at /repo/web/e2e/tests/foo.spec.ts:15:10',
    '',
    '  1 failed',
    '    [chromium] › tests/foo.spec.ts:10:5 › Suite › test bad ───',
    '  2 passed (5.0s)',
    '  1 skipped',
    '',
  ].join('\n');
  assert.equal(detectFormat(log), 'playwright');
  const summary = summarizeLog(log, { logPath: 'pw.log', exitCode: 1 });
  assert.match(summary, /Format: playwright/);
  assert.match(summary, /Totals: 2 passed, 1 failed, 1 skipped/);
  assert.match(summary, /\[chromium\] › tests\/foo\.spec\.ts:10:5 › Suite › test bad/);
  assert.match(summary, /Error: expect\(received\)\.toBe\(expected\)/);
  assert.match(summary, /Expected: 2/);
  assert.match(summary, /at: \/repo\/web\/e2e\/tests\/foo\.spec\.ts:15/);
});

test('passing logs report totals and exit status', () => {
  const vitest = ' Test Files  2 passed (2)\n      Tests  8 passed (8)\n';
  const passed = summarizeLog(vitest, { logPath: 'pass.log', exitCode: 0 });
  assert.match(passed, /Result: PASSED/);
  assert.match(passed, /Totals: 8 passed, 0 failed, 0 skipped/);
  const failedExit = summarizeLog(vitest, { logPath: 'pass.log', exitCode: 3 });
  assert.match(failedExit, /Exit code: 3/);
  assert.match(failedExit, /Result: FAILED/);
});

test('generic build failure shows bounded diagnostics', () => {
  const log = 'web/spa build: ERROR: Cannot find module "./missing"\nweb/spa build: ELIFECYCLE Command failed.\n';
  const summary = summarizeLog(log, { logPath: 'build.log', exitCode: 1 });
  assert.match(summary, /Format: generic/);
  assert.match(summary, /Result: FAILED/);
  assert.match(summary, /Diagnostics:/);
  assert.match(summary, /Cannot find module/);
});

test('keeps the process error ahead of many incidental test failures under a tight budget', () => {
  const log = [
    ...Array.from({ length: 30 }, (_, i) => `--- FAIL: TestNoise${i} (0.01s)`),
    'Error: spawnSync pwsh ETIMEDOUT token=privateToken',
  ].join('\n');
  const summary = summarizeLog(log, { maxBytes: 300, exitCode: 1 });
  assert.match(summary, /spawnSync pwsh ETIMEDOUT token=\[REDACTED\]/);
  assert.doesNotMatch(summary, /privateToken/);
});

test('a remote failure without diagnostics need not print arbitrary log lines', () => {
  const summary = summarizeLog('ordinary output\npossibly sensitive tail', { exitCode: 1, allowLogTail: false });
  assert.match(summary, /Result: FAILED/);
  assert.doesNotMatch(summary, /ordinary output|sensitive tail/);
});

test('redacts credentials, tokens and cookies from rendered output', () => {
  const log = [
    'Error: request failed',
    'Authorization: Bearer superSecretToken123',
    'Cookie: session=abc123; theme=dark',
    'postgres://simulsys:dbpass@127.0.0.1:55432/simulsys_test?sslmode=disable',
    'api_key=keyvalue123',
    'jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signatureabc',
    'Error: token=inlineSecret https://example.test/path?token=querySecret',
  ].join('\n');
  const summary = summarizeLog(log, { logPath: 'secret.log', exitCode: 1 });
  for (const secret of ['superSecretToken123', 'abc123', 'dbpass', 'keyvalue123', 'inlineSecret', 'querySecret', 'eyJhbGciOiJIUzI1NiJ9']) {
    assert.ok(!summary.includes(secret), `summary leaked ${secret}:\n${summary}`);
  }
  assert.match(summary, /\[REDACTED\]/);
  assert.equal(redactText('password=hunter2'), 'password=[REDACTED]');
});

test('bounds failure count and output bytes while keeping full log location', () => {
  const failures = [];
  for (let i = 0; i < 40; i++) {
    failures.push(`  1) [chromium] › tests/very-long-spec-name-${i}.spec.ts:10:5 › Suite › failing test ${i} with a very long descriptive title ${'x'.repeat(120)} ────`);
    failures.push(`    Error: expected ${'y'.repeat(300)}`);
    failures.push('');
  }
  const log = ['Running 40 tests using 1 worker', ...failures, '  40 failed', ''].join('\n');
  const limited = summarizeLog(log, { logPath: 'C:/logs/large.log', exitCode: 1, maxFailures: 4, maxBytes: 8000 });
  assert.match(limited, /Failures: 40/);
  assert.match(limited, /4\./);
  assert.ok(!limited.includes('5. '), 'should not list failures beyond maxFailures');
  assert.match(limited, /36 more failure\(s\) omitted/);
  assert.match(limited, /Full log: C:\/logs\/large\.log/);
  assert.match(limited, /Result: FAILED/);
  const bounded = summarizeLog(log, { logPath: 'C:/logs/large.log', exitCode: 1, maxFailures: 40, maxBytes: 1400 });
  assert.ok(Buffer.byteLength(bounded, 'utf8') <= 1400, `summary was ${Buffer.byteLength(bounded, 'utf8')} bytes`);
  assert.match(bounded, /Full log: C:\/logs\/large\.log/);
});

test('CLI returns 0 for summarized failing logs and 2 for missing paths', () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'simulsys-summary-'));
  try {
    const logPath = path.join(dir, 'sample.log');
    writeFileSync(logPath, 'FAIL\tpkg\t0.1s\n', 'utf8');
    const ok = runCli(['--exit-code', '1', logPath]);
    assert.equal(ok.status, 0);
    assert.match(ok.stdout, /Format: go/);
    assert.match(ok.stdout, /Result: FAILED/);
    assert.match(ok.stdout, /Full log:/);

    const missing = runCli([path.join(dir, 'nope.log')]);
    assert.equal(missing.status, 2);
    assert.match(missing.stderr, /cannot read/);

    const badFormat = runCli(['--format', 'bogus', logPath]);
    assert.equal(badFormat.status, 2);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('CLI accepts explicit format and multiple logs', () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'simulsys-summary-'));
  try {
    const first = path.join(dir, 'one.log');
    const second = path.join(dir, 'two.log');
    writeFileSync(first, 'vestigial output\n', 'utf8');
    writeFileSync(second, 'Tests  2 passed (2)\n', 'utf8');
    const result = runCli(['--format', 'vitest', first, second]);
    assert.equal(result.status, 0);
    assert.equal((result.stdout.match(/Summary:/g) || []).length, 2);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
