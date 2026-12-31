#!/usr/bin/env node
import { execFileSync, spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { checkSelection, releaseEligibility, requireMain } from './promotion.mjs';
import { verifyRelease } from './release-verify.mjs';

const repo = 'Badnuker/Simulsys';
const id = 1500330023;
const root = resolve(import.meta.dirname, '../..');
const env = { ...process.env, GH_HOST: 'github.com', GH_REPO: repo, GH_PROMPT_DISABLED: '1', GH_DEBUG: '' };
const positive = value => Number.isSafeInteger(value) && value > 0;
const trusted = repository => repository?.id === id && repository.full_name === repo;
const upstream = /^(?:https:\/\/github\.com\/|git@github\.com:|ssh:\/\/git@github\.com\/)Badnuker\/Simulsys(?:\.git)?$/i;

function command(tool, args, input) {
  try {
    return execFileSync(tool, args, { cwd: root, env, input, timeout: 60000, maxBuffer: 32 * 1024 * 1024,
      encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe'] }).trim();
  } catch (error) {
    // Child errors may include authentication, request data or untrusted remote text.
    throw new Error(`${tool} ${args[0]} failed; check access and network connectivity`, { cause: error });
  }
}

function github(path, flags = [], body) {
  const args = ['api', '--hostname', 'github.com', '-H', 'X-GitHub-Api-Version: 2026-03-10',
    `repos/${repo}${path && '/' + path}`, ...flags];
  for (let i = 0; ; i++) {
    try {
      return JSON.parse(command('gh', args, body && JSON.stringify(body)));
    } catch (error) {
      if (body || i === 2 || !/\bEOF\s*$/.test(error.cause?.stderr)) throw error;
    }
  }
}

const api = {
  repo, id, get: github,
  list(path, field) {
    const pages = github(`${path}${path.includes('?') ? '&' : '?'}per_page=100`, ['--paginate', '--slurp']);
    if (!Array.isArray(pages) || !pages.length) throw new Error('Missing GitHub listing');
    const items = pages.flatMap(page => {
      const batch = field ? page[field] : page;
      if (!Array.isArray(batch)) throw new Error('Malformed GitHub listing');
      return batch;
    });
    if (field && pages.some(page => page.total_count !== items.length)) throw new Error('Incomplete GitHub listing');
    return items;
  },
};

function requireCheckout(commit) {
  if (command('git', ['rev-parse', '--verify', 'HEAD']) !== commit || command('git', ['status', '--porcelain', '--untracked-files=all'])) {
    throw new Error('Require a clean checkout of the exact requested commit');
  }
}

export function selection([action, version, commit, platforms, runId, ...extra]) {
  if (!['status', 'preflight', 'verify', 'rehearse', 'publish', 'resume'].includes(action) || extra.length) throw new Error('Invalid release action');
  if (action === 'resume') {
    if (!/^[1-9]\d*$/.test(runId) || !positive(Number(runId))) throw new Error('Resume requires an explicit numeric -RunId');
  } else if (runId) throw new Error('-RunId is only valid with resume');
  if (action === 'status' && !version && !commit && !platforms) return { action };
  checkSelection(version, commit);
  if (!['amd64', 'amd64,arm64'].includes(platforms)) throw new Error('Specify -Platforms amd64 or amd64,arm64');
  return { action, version, commit, platforms, runId: runId ? Number(runId) : undefined };
}

function title(workflow, { version, commit, platforms }) {
  return `${workflow === 'candidate' ? 'Rehearse' : 'Release'} ${version} ${commit} ${platforms}`;
}

export function checkRun(run, workflow, request, runId) {
  if (!positive(runId) || run.id !== runId || !trusted(run.repository) || !trusted(run.head_repository) ||
      run.path !== `.github/workflows/${workflow}.yml` || run.event !== 'workflow_dispatch' || run.head_branch !== 'main' ||
      run.head_sha !== request.commit || run.display_title !== title(workflow, request) ||
      !positive(run.run_attempt) || !positive(run.run_number)) throw new Error('Cannot prove exact upstream workflow run and inputs');
  return run;
}

function dispatches(api, workflow, commit) {
  const path = `actions/workflows/${workflow}.yml/runs?event=workflow_dispatch&branch=main&head_sha=${commit}`;
  return api.list(path, 'workflow_runs');
}

function successful(run) {
  if (run?.status !== 'completed' || run.conclusion !== 'success') throw new Error('Require a successful matching workflow run');
}

export async function planRelease(api, request) {
  const { action, commit, runId } = request;
  const state = await releaseEligibility(api, request);
  // Release jobs share one concurrency group: a second dispatch can evict an
  // already queued publication, including one on a different main commit.
  const history = await api.list('actions/workflows/release.yml/runs', 'workflow_runs');
  if (history.some(run => run.status !== 'completed')) throw new Error('An upstream release is still active');
  const releases = history.filter(run => run.head_sha === commit);
  if (action === 'resume') {
    if (releases.length !== 1 || releases[0].id !== runId) throw new Error('Missing or ambiguous original release run');
    const run = checkRun(await api.get(`actions/runs/${runId}`), 'release', request, runId);
    if (run.status !== 'completed' || run.conclusion !== 'failure') throw new Error('Only a failed release may be resumed');
    const jobs = await api.list(`actions/runs/${runId}/attempts/1/jobs`, 'jobs');
    const authorization = jobs.filter(job => job.name === 'authorize' && job.run_id === runId && job.head_sha === commit);
    if (authorization.length !== 1) throw new Error('Missing original release authorization');
    successful(authorization[0]);
    if (state.release && (state.release.prerelease !== true || !/<!-- simulsys-inventory:sha256:[a-f0-9]{64} -->/.test(state.release.body))) {
      throw new Error('Cannot resume an unpinned release');
    }
    // As in promotion, only a reserved tag and inventory can survive a main advance.
    if (!state.tagged || !state.release) await requireMain(api, commit);
    return { workflow: 'release', runId, attempt: run.run_attempt + 1 };
  }
  if (state.tagged || state.release || releases.length) throw new Error('Already reserved or dispatched; inspect the original run, do not dispatch again');
  const rehearsals = await dispatches(api, 'candidate', commit);
  let latest;
  for (const run of rehearsals) {
    if (run.display_title !== title('candidate', request)) continue;
    checkRun(run, 'candidate', request, run.id);
    if (!latest || run.run_number > latest.run_number) latest = run;
  }
  if (action === 'publish') successful(latest);
  if (action === 'rehearse' && latest) throw new Error(`Rehearsal already dispatched: ${latest.id}`);
  await requireMain(api, commit);
  return { workflow: action === 'rehearse' ? 'candidate' : 'release', attempt: 1, rehearsalId: latest?.id ?? null };
}

function save(path, data) {
  const temporary = `${path}.${randomUUID()}`;
  writeFileSync(temporary, JSON.stringify(data) + '\n', { flag: 'wx', mode: 0o600 });
  renameSync(temporary, path);
}

async function start(request, receipt) {
  const { version, commit, platforms } = request;
  const lock = `${receipt}.lock`;
  writeFileSync(lock, '', { flag: 'wx' });
  try {
    requireCheckout(commit);
    const { workflow, runId, attempt } = await planRelease(api, request);
    const previous = existsSync(receipt) && JSON.parse(readFileSync(receipt, 'utf8'));
    if (previous?.commit === commit && previous.workflow === workflow &&
        (workflow === 'release' || (previous.version === version && previous.platforms === platforms)) &&
        (!runId || previous.attempt >= attempt)) throw new Error('An earlier request may already have started; inspect Actions before retrying');
    requireCheckout(commit);
    const record = { repo, workflow, version, commit, platforms, attempt, runId: runId ?? null };
    save(receipt, record);
    if (runId) {
      command('gh', ['run', 'rerun', String(runId), '--failed', '--repo', repo]);
    } else {
      const inputs = { version, commit, arm64: platforms === 'amd64,arm64' };
      const result = github(`actions/workflows/${workflow}.yml/dispatches`, ['--method', 'POST', '--input', '-'], { ref: 'main', inputs });
      if (!positive(result.workflow_run_id)) throw new Error('Unknown dispatch outcome; inspect Actions, do not re-dispatch');
      record.runId = result.workflow_run_id;
      save(receipt, record);
    }
    return record;
  } finally {
    rmSync(lock);
  }
}

async function watch(record) {
  const { workflow, runId, attempt } = record;
  console.log(`https://github.com/${repo}/actions/runs/${runId} (attempt ${attempt})`);
  const current = () => checkRun(api.get(`actions/runs/${runId}`), workflow, record, runId);
  // A rerun can briefly expose the previous attempt's terminal failure.
  let run = current();
  for (let i = 0; i < 6 && run.run_attempt < attempt; i++) {
    await delay(2000);
    run = current();
  }
  if (run.run_attempt !== attempt) throw new Error('Cannot confirm requested run attempt');
  const watcher = spawnSync('pwsh', ['-NoProfile', '-File', join(root, 'scripts/watch-ci.ps1'), '-RunId', String(runId),
    '-Progress', '-TimeoutSeconds', '21600'], { env, cwd: root, stdio: 'inherit' });
  if (watcher.status !== 0) throw new Error(`Watch failed for ${runId}; inspect this run before any further action`);
  run = current();
  if (run.run_attempt !== attempt) throw new Error('Run attempt changed');
  successful(run);
}

async function run(request) {
  if (!upstream.test(command('git', ['remote', 'get-url', '--all', 'origin']))) throw new Error('Require a single upstream origin');
  const repository = api.get('');
  if (!trusted(repository) || repository.private !== false || repository.default_branch !== 'main') throw new Error('Unexpected upstream repository');
  const { action, commit } = request;
  if (action === 'status') {
    const main = api.get('git/ref/heads/main');
    if (main.ref !== 'refs/heads/main' || main.object?.type !== 'commit' || !/^[0-9a-f]{40}$/.test(main.object.sha)) throw new Error('Invalid main ref');
    const sha = commit || main.object.sha;
    const runs = ['release', 'candidate'].flatMap(workflow => dispatches(api, workflow, sha).map(run => {
      if (!positive(run.id) || !trusted(run.repository) || !trusted(run.head_repository) || run.head_sha !== sha ||
          run.event !== 'workflow_dispatch' || run.head_branch !== 'main' || run.path !== `.github/workflows/${workflow}.yml`) {
        throw new Error('Invalid run identity');
      }
      return { workflow, runId: run.id, matching: commit ? run.display_title === title(workflow, request) : null,
        status: run.status, conclusion: run.conclusion };
    }));
    return { main: main.object.sha, commit: sha, runs };
  }
  if (action === 'verify') return verifyRelease(api, request);
  if (action === 'preflight') return { ...request, ...await planRelease(api, request) };
  const directory = join(command('git', ['rev-parse', '--path-format=absolute', '--git-common-dir']), 'simulsys');
  mkdirSync(directory, { recursive: true });
  const record = await start(request, join(directory, 'release.json'));
  await watch(record);
  if (action === 'rehearse') return record;
  return { runId: record.runId, ...await verifyRelease(api, request) };
}

if (import.meta.main) {
  try {
    console.log(JSON.stringify(await run(selection(process.argv.slice(2)))));
  } catch (error) {
    console.error(error instanceof SyntaxError ? 'Invalid JSON from GitHub or local receipt' : error.message);
    process.exitCode = 1;
  }
}
