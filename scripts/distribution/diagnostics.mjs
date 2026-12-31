import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { appendFileSync, closeSync, createReadStream, mkdirSync, openSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { run } from 'node:test';
import { spec } from 'node:test/reporters';
import { diagnosticPath } from '../check-diagnostic-scope.mjs';
import { parseAlphaVersion, validateManifest } from './manifest.mjs';
import { inventory } from './release.mjs';

const repo = 'Badnuker/Simulsys';
const contracts = new Map([
  ['registry-contract', /^resume a partial ORAS upload,/],
  ['attestation-contract', /^gh verifies the published Alpha SPDX predicate /],
]);
const runtime = ['standalone', 'multinode'];
const fullSha = /^[a-f0-9]{40}$/;
const validId = id => Number.isSafeInteger(id) && id > 0;
const integration = /^integration\/.+/;

export function selection(env) {
  const { MODE: mode, ARCH: arch, SOURCE_COMMIT: commit, VERSION: version, SOURCE_RUN_ID: id } = env;
  const ref = env.GITHUB_REF;
  const repoId = Number(env.GITHUB_REPOSITORY_ID);
  if (env.GITHUB_REPOSITORY !== repo || !validId(repoId) || env.GITHUB_EVENT_NAME !== 'workflow_dispatch' ||
    !/^refs\/heads\/(main|integration\/.+|diagnostics\/[a-z0-9][a-z0-9_-]*)$/.test(ref) ||
    env.GITHUB_WORKFLOW_REF !== `${repo}/.github/workflows/distribution-diagnostics.yml@${ref}` || !fullSha.test(env.GITHUB_SHA)) {
    throw new Error('Require a manual upstream diagnostic on main, integration/** or diagnostics/<slug>');
  }
  if (![...contracts.keys(), 'offline-engine', 'installer', ...runtime].includes(mode) ||
    !['amd64', 'arm64'].includes(arch) || (mode === 'registry-contract' && arch !== 'amd64')) {
    throw new Error('Unsupported diagnostic or architecture');
  }
  const plan = { mode, platform: `linux/${arch}`, repoId, checkout: env.GITHUB_SHA };
  if (!runtime.includes(mode)) {
    if (id || commit || version) throw new Error('Only standalone and multinode use an archive');
    return plan;
  }
  if (!validId(Number(id)) || String(Number(id)) !== id || !fullSha.test(commit) || !parseAlphaVersion(version)) {
    throw new Error('Supply exact source_run_id, source_commit (40 lowercase hex digits) and version (vX.Y.Z-alpha.N)');
  }
  return { ...plan, runId: Number(id), commit, version };
}

export function compatibleSource({ checkout, commit }, comparison) {
  // The compare API truncates after 300 files. Never authorize a partial list
  // or the three-dot diff of a diverged branch. Check both ends of renames.
  if (comparison.status !== 'ahead' || comparison.base_commit?.sha !== commit || comparison.merge_base_commit?.sha !== commit ||
    comparison.commits?.at(-1)?.sha !== checkout || comparison.commits.length !== comparison.total_commits ||
    !Array.isArray(comparison.files) || comparison.files.length >= 300 || !comparison.files.every(file =>
      diagnosticPath(file.filename) && (file.status !== 'renamed' || diagnosticPath(file.previous_filename)))) {
    throw new Error('Borrowing another SHA requires a complete, diagnostic-only diff from that source');
  }
}

export function sourceWorkflow({ runId, commit, repoId }, source) {
  const upstream = origin => origin?.full_name === repo && origin.id === repoId;
  const { path, head_branch: branch, event } = source;
  if (!upstream(source.repository) || !upstream(source.head_repository) || source.id !== runId || source.head_sha !== commit ||
    source.status !== 'completed' || !['success', 'failure'].includes(source.conclusion) || !validId(source.workflow_id)) {
    throw new Error('Expected the exact completed upstream run and source commit');
  }
  if (event === 'workflow_dispatch') {
    if (path === '.github/workflows/candidate.yml' && (branch === 'main' || integration.test(branch))) return 'assemble';
    if (path === '.github/workflows/release.yml' && branch === 'main') return 'candidate / assemble';
  }
  if (event === 'push' && path === '.github/workflows/container-distribution-check.yml' &&
    branch === 'integration/container-distribution') return 'rehearse / assemble';
  throw new Error('Expected an upstream candidate or release workflow on a trusted branch');
}

export function unsignedArtifact(plan, source, workflow, jobs, result) {
  const assembly = sourceWorkflow(plan, source);
  // An offline smoke failure is precisely when the original ZIP is useful.
  // Require a successful assembly, not a green promotion or a new build.
  if (workflow.id !== source.workflow_id || workflow.path !== source.path || jobs.total_count !== jobs.jobs.length ||
    !jobs.jobs.some(job => job.name === assembly && job.conclusion === 'success' && job.head_sha === plan.commit)) {
    throw new Error('Missing trusted workflow or successful assembly for this commit');
  }
  const [file] = result.artifacts;
  const run = file?.workflow_run;
  if (result.total_count !== 1 || result.artifacts.length !== 1 || file.name !== 'unsigned' || file.expired !== false ||
    !validId(file.id) || !validId(file.size_in_bytes) || !/^sha256:[a-f0-9]{64}$/.test(file.digest) ||
    run?.id !== plan.runId || run.repository_id !== plan.repoId || run.head_repository_id !== plan.repoId ||
    run.head_sha !== plan.commit || run.head_branch !== source.head_branch) {
    throw new Error('Expected exactly one unexpired unsigned artifact from the requested run');
  }
  return file;
}

function toFile(path, command, args) {
  const fd = openSync(path, 'wx');
  try { execFileSync(command, args, { stdio: ['ignore', fd, 'inherit'] }); } finally { closeSync(fd); }
}

export async function checkDownload(path, artifact) {
  if (statSync(path).size !== artifact.size_in_bytes) throw new Error('Truncated unsigned artifact');
  const hash = createHash('sha256');
  for await (const chunk of createReadStream(path)) hash.update(chunk);
  if (`sha256:${hash.digest('hex')}` !== artifact.digest) throw new Error('Unsigned artifact digest mismatch');
}

async function download(plan, archive) {
  const api = path => ['api', '--hostname', 'github.com', `repos/${repo}/${path}`];
  const get = path => JSON.parse(execFileSync('gh', api(path), { maxBuffer: 16 << 20 }));
  const path = `actions/runs/${plan.runId}`;
  const source = get(path);
  sourceWorkflow(plan, source);
  if (plan.commit !== plan.checkout) compatibleSource(plan, get(`compare/${plan.commit}...${plan.checkout}`));
  const file = unsignedArtifact(plan, source, get(`actions/workflows/${source.workflow_id}`),
    get(`${path}/jobs?filter=all&per_page=100`), get(`${path}/artifacts?name=unsigned&per_page=100`));
  // download-artifact v7 only warns on digest mismatches. Verify the exact
  // artifact object's ZIP before any extraction, and drop the token next step.
  toFile(archive, 'gh', api(`actions/artifacts/${file.id}/zip`));
  await checkDownload(archive, file);
  appendFileSync(process.env.GITHUB_STEP_SUMMARY, `Source run ${plan.runId}, commit ${plan.commit}, unsigned artifact ${file.id}, ${file.digest}\n`);
}

export function attachments(plan, manifest) {
  validateManifest(manifest);
  if (manifest.commit !== plan.commit || manifest.version !== plan.version || !manifest.platforms.includes(plan.platform)) {
    throw new Error('Wrong diagnostic archive version, commit or platform');
  }
  const { online, offline } = inventory(manifest);
  return ['release.json', 'SHA256SUMS', online, ...Object.values(offline)];
}

function verify(plan, archive, assets) {
  mkdirSync(assets);
  // Never extract a path, mode or symlink supplied by the archive. Only copy
  // known regular files into a new directory, outside the checkout.
  const extract = name => toFile(join(assets, name), 'unzip', ['-p', archive, name]);
  extract('release.json');
  const release = join(assets, 'release.json');
  const names = attachments(plan, JSON.parse(readFileSync(release)));
  const entries = execFileSync('unzip', ['-Z1', archive], { encoding: 'utf8' }).trimEnd().split('\n');
  if (entries.length !== names.length || names.some(name => !entries.includes(name))) throw new Error('Unexpected unsigned archive contents');
  for (const name of names.slice(1)) extract(name);
  execFileSync(process.execPath, [join(import.meta.dirname, 'bundle.mjs'), 'verify', release, assets], { stdio: 'inherit' });
}

function contract(pattern) {
  const tests = run({ files: [join(import.meta.dirname, 'contracts.mjs')], testNamePatterns: [pattern] });
  let passed = 0;
  tests.on('test:pass', ({ name, skip, todo }) => { if (!skip && !todo && pattern.test(name)) passed++; });
  tests.on('test:fail', () => { process.exitCode = 1; });
  tests.once('end', () => {
    if (passed !== 1) {
      console.error('Expected exactly one passing diagnostic contract');
      process.exitCode = 1;
    }
  });
  tests.compose(spec).pipe(process.stdout);
}

if (import.meta.main) {
  const plan = selection(process.env);
  const action = process.argv[2];
  if (action === 'plan') {
    const text = `Diagnostic only: ${plan.mode} on ${plan.platform} at ${plan.checkout}. Not promotion evidence.`;
    console.log(text);
    appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${text}\n\n`);
  } else if (action === 'contract' && contracts.has(plan.mode)) {
    contract(contracts.get(plan.mode));
  } else if (runtime.includes(plan.mode) && ['download', 'verify'].includes(action)) {
    const archive = join(process.env.RUNNER_TEMP, 'unsigned.zip');
    if (action === 'download') await download(plan, archive);
    else verify(plan, archive, join(process.env.RUNNER_TEMP, 'assets'));
  } else throw new Error('Invalid diagnostic action for this mode');
}
