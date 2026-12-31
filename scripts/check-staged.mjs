#!/usr/bin/env node
// Installed verbatim as pre-commit. Git starts the hook in the committing worktree.
import { spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

function run(command, args, { capture = false, input, optional = false, ...options } = {}) {
  if (!capture) console.log('[pre-commit]', command, ...args);
  const result = spawnSync(command, args, {
    stdio: ['pipe', capture ? 'pipe' : 'inherit', 'inherit'], input,
    maxBuffer: 32 * 1024 * 1024, ...options,
  });
  if (optional && result.error?.code === 'ENOENT') {
    console.warn(`[pre-commit] ${command} unavailable; skipping.`);
    return;
  }
  if (result.error) throw result.error;
  if (result.status !== 0) process.exit(result.status ?? 1);
  return result.stdout;
}

function git(...args) {
  return run('git', args, { capture: true });
}

// Include transitive callers and imports made only by tests, not just the edited package.
function vetTargets(directories) {
  const format = '{{.Dir}}\t{{.ImportPath}} {{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}';
  const listing = spawnSync('go', ['list', '-buildvcs=false', '-f', format, './...'], {
    encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'],
  });
  if (listing.status !== 0) return ['./...'];
  const callers = new Map();
  const affected = new Set();
  for (const line of listing.stdout.trimEnd().split(/\r?\n/)) {
    const [directory, imports] = line.split('\t');
    if (!imports) return ['./...'];
    const [name, ...deps] = imports.trimEnd().split(/ +/);
    if (directories.has(directory)) affected.add(name);
    for (const dep of deps) {
      if (!callers.has(dep)) callers.set(dep, []);
      callers.get(dep).push(name);
    }
  }
  if (affected.size !== directories.size) return ['./...'];
  for (const pkg of affected) {
    for (const caller of callers.get(pkg) ?? []) affected.add(caller);
  }
  return [...affected];
}

function checkPython() {
  const common = git('rev-parse', '--path-format=absolute', '--git-common-dir').toString().trimEnd();
  const python = process.platform === 'win32' ? 'Scripts/python.exe' : 'bin/python';
  for (const root of ['.', path.dirname(common)]) {
    const bin = path.resolve(root, 'sdk/python/.venv', python);
    if (!existsSync(bin)) continue;
    const PYTHONPATH = [path.resolve('sdk/python/src'), process.env.PYTHONPATH].filter(Boolean).join(path.delimiter);
    run(bin, ['-m', 'pytest', '-q', 'sdk/python/tests'], { env: { ...process.env, PYTHONPATH } });
    return;
  }
  console.warn('[pre-commit] No Python SDK virtualenv; skipping pytest.');
}

const distributionInputs = new Set([
  'package.json', 'scripts/check-distribution.mjs', 'docker-compose.yml', 'docs/distribution.md',
  'plugins/oi_coding/manifest.json', 'LICENSE', 'THIRD-PARTY-NOTICES.md',
]);
const distributionDirectories = [
  'scripts/distribution/', '.github/workflows/', 'docker/', 'internal/panel/migrations/', 'internal/shared/builtinmanifests/',
];

function checkDistribution() {
  // Test staged scripts, including their relative imports, even for partial commits.
  // Keep cwd in the repository so the manifest can still inspect Git objects by SHA.
  const snapshot = mkdtempSync(path.join(tmpdir(), 'simulsys-staged-'));
  process.on('exit', () => rmSync(snapshot, { recursive: true, force: true }));
  const runner = 'scripts/check-distribution.mjs';
  const input = git('ls-files', '-z', '--', runner, 'scripts/distribution');
  run('git', ['checkout-index', '--stdin', '-z', `--prefix=${snapshot.replaceAll('\\', '/')}/`], { input });
  run(process.execPath, [path.join(snapshot, runner), 'pure']);
}

const workspaces = [
  ['web/spa/', 'spa'],
  ['web/e2e/', 'e2e'],
  ['web/plugin-bridge-sdk/', 'plugin-bridge-sdk'],
  ['web/plugin-slots/oi-coding-report-viewer/', 'slot-oi-coding-report-viewer'],
  ['web/plugin-slots/reference-all-slots/', 'slot-reference-all-slots'],
];
const sharedWebInputs = new Set([
  'package.json', 'pnpm-lock.yaml', 'pnpm-workspace.yaml', '.npmrc', '.pnpmfile.cjs', '.node-version', '.nvmrc',
  'scripts/check-unused-web-files.mjs', 'scripts/check-slot-drift.mjs',
]);
const webConfig = /^(package\.json|tsconfig.*\.json|.+\.config\..+|build\.mjs|\.npmrc)$/;

// Windows pnpm.cmd needs a shell. Only fixed commands and selectors enter it, never Git paths.
// Don't let automatic dependency installation rewrite a partially staged lockfile.
function pnpm(command) {
  const env = { ...process.env, PNPM_CONFIG_FROZEN_LOCKFILE: 'true', PNPM_CONFIG_VERIFY_DEPS_BEFORE_RUN: 'false' };
  run(`pnpm ${command}`, [], { shell: true, env });
}

function checkWeb(packages, full) {
  if (!existsSync('node_modules')) {
    console.warn('[pre-commit] No web dependencies; run pnpm install --frozen-lockfile.');
    return;
  }
  const sdk = packages.has('plugin-bridge-sdk');
  if (full || sdk || packages.has('spa')) pnpm('run lint:unused');
  const needsBridge = packages.size > 1 || !packages.has('e2e');
  if (full || sdk || (needsBridge && !existsSync('web/plugin-bridge-sdk/dist/index.d.ts'))) {
    pnpm('--filter @simulsys/plugin-bridge-sdk build');
  }
  if (full) {
    pnpm('-r typecheck');
    pnpm('-r test');
  } else {
    // Leading and trailing ellipses select dependents and dependencies respectively.
    const filters = [...packages].map(pkg => `--filter "...@simulsys/${pkg}..."`);
    pnpm(`--fail-if-no-match ${filters.join(' ')} typecheck`);
  }
}

// No rename detection: classify both the old deletion and the new addition, even across stacks.
const changes = git('diff', '--cached', '--name-status', '--no-renames', '-z', '--').toString().split('\0');
const directories = new Set();
const packages = new Set();
let fullVet = false;
let fullWeb = false;
let python = false;
let distribution = false;
let workflows = false;
let watcher = false;
for (let i = 0; i < changes.length - 1; i += 2) {
  const status = changes[i];
  const file = changes[i + 1];
  if (file.endsWith('.go')) {
    if (status === 'D') {
      fullVet = true;
    } else {
      directories.add(path.resolve(path.dirname(file)));
      if (!file.startsWith('gen/')) {
        const input = git('show', `:${file}`);
        if (run('gofmt', ['-l'], { capture: true, input }).length) {
          console.error(`[pre-commit] Run gofmt -w and stage the result: ${file}`);
          process.exit(1);
        }
      }
    }
  }
  if (/^(proto\/|gen\/|buf\.)|\.proto$/.test(file)) fullVet = python = true;
  if (/^go\.(mod|sum|work|work\.sum)$|^vendor\/|\.(sql|c|h|s|syso)$/i.test(file)) fullVet = true;
  if (/^(sdk\/python|plugins\/python_reference|testdata\/sdk_conformance)\//.test(file)) python = true;
  distribution ||= distributionInputs.has(file) || distributionDirectories.some(prefix => file.startsWith(prefix));
  workflows ||= /^(\.github\/(workflows|actions)\/|scripts\/(tests\/)?check-workflows(\.test)?\.mjs$)/.test(file);
  watcher ||= /^scripts\/(watch-ci(-core)?\.ps1|tests\/watch-ci(-scenario\.ps1|\.test\.mjs)|summarize-test-logs\.mjs)$/.test(file);

  if (file.startsWith('testdata/subjective/')) {
    packages.add('spa');
  } else if (sharedWebInputs.has(file) || (!file.includes('/') && webConfig.test(file))) {
    fullWeb = true;
  } else if (file.startsWith('web/')) {
    const workspace = workspaces.find(([prefix]) => file.startsWith(prefix));
    if (!workspace || webConfig.test(path.basename(file))) {
      fullWeb = true;
    } else if (!file.endsWith('.md')) {
      packages.add(workspace[1]);
    }
  }
}

if (fullVet) run('go', ['vet', './...']);
else if (directories.size) run('go', ['vet', ...vetTargets(directories)]);
run('go', ['test', '-count=1', './internal/archguard']);
run('buf', ['lint'], { optional: true });
if (workflows) pnpm('run check:workflows');
if (watcher) run(process.execPath, ['--test', 'scripts/tests/watch-ci.test.mjs']);
if (distribution) checkDistribution();
if (python) checkPython();
if (fullWeb || packages.size) checkWeb(packages, fullWeb);
