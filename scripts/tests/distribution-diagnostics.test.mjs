import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';
import { attachments, checkDownload, compatibleSource, selection, unsignedArtifact } from '../distribution/diagnostics.mjs';
import { createManifest } from '../distribution/manifest.mjs';
import { commit, fixture, sha256, version } from '../distribution/manifest-fixture.mjs';

const repo = { full_name: 'Badnuker/Simulsys', id: 15 };
const ref = 'refs/heads/diagnostics/probe';
const manual = {
  GITHUB_REPOSITORY: repo.full_name, GITHUB_REPOSITORY_ID: String(repo.id), GITHUB_REF: ref,
  GITHUB_EVENT_NAME: 'workflow_dispatch', GITHUB_SHA: 'b'.repeat(40),
  GITHUB_WORKFLOW_REF: `${repo.full_name}/.github/workflows/distribution-diagnostics.yml@${ref}`,
  MODE: 'standalone', ARCH: 'amd64', SOURCE_RUN_ID: '52909992194', SOURCE_COMMIT: commit, VERSION: version,
};
const plan = selection(manual);

test('dispatch requires upstream branch identity, a supported mode and explicit runtime inputs only', () => {
  for (const override of [
    { GITHUB_EVENT_NAME: 'pull_request_target' }, { GITHUB_REPOSITORY: 'elsewhere/Simulsys' },
    { GITHUB_WORKFLOW_REF: `${repo.full_name}/.github/workflows/release.yml@${ref}` },
    { MODE: 'publish' }, { ARCH: 'x86' }, { SOURCE_COMMIT: commit.slice(0, 7) }, { VERSION: 'alpha' },
    { SOURCE_RUN_ID: '' }, { SOURCE_RUN_ID: '01' }, { SOURCE_RUN_ID: '9007199254740993' }, { MODE: 'installer' },
  ]) assert.throws(() => selection({ ...manual, ...override }), /Require|Unsupported|Supply|Only/);
  const simple = { ...manual, SOURCE_RUN_ID: '', SOURCE_COMMIT: '', VERSION: '' };
  assert.throws(() => selection({ ...simple, MODE: 'registry-contract', ARCH: 'arm64' }), /Unsupported/);
  assert.throws(() => selection({ ...simple, MODE: 'multinode' }), /Supply/);
});

test('borrowed archives cannot cross changes to release inputs, renames, truncated compares or diverged branches', () => {
  const file = { filename: 'scripts/distribution/smoke.mjs', status: 'modified' };
  const source = { sha: commit };
  const comparison = {
    base_commit: source, merge_base_commit: source, status: 'ahead', commits: [{ sha: plan.checkout }],
    total_commits: 1, files: [file],
  };
  compatibleSource(plan, comparison);
  for (const override of [
    { status: 'diverged' }, { merge_base_commit: { sha: plan.checkout } }, { total_commits: 301 },
    { files: [{ filename: 'docker-compose.yml' }] }, { files: Array(300).fill(file) },
    { files: [{ ...file, status: 'renamed', previous_filename: 'scripts/distribution/init.sh' }] },
  ]) assert.throws(() => compatibleSource(plan, { ...comparison, ...override }), /diagnostic-only/);
});

function candidate() {
  const workflow = { id: 700, path: '.github/workflows/candidate.yml' };
  const source = {
    id: plan.runId, repository: repo, head_repository: repo, head_branch: 'integration/candidate', head_sha: commit,
    workflow_id: workflow.id, path: workflow.path, event: 'workflow_dispatch', status: 'completed', conclusion: 'failure',
  };
  const file = {
    id: 789, name: 'unsigned', expired: false, digest: `sha256:${sha256('archive')}`, size_in_bytes: 7,
    workflow_run: { id: source.id, repository_id: repo.id, head_repository_id: repo.id, head_branch: source.head_branch, head_sha: commit },
  };
  const job = { name: 'assemble', conclusion: 'success', head_sha: commit };
  const jobs = { total_count: 1, jobs: [job] };
  const result = { total_count: 1, artifacts: [file] };
  return { source, workflow, job, result, file, select: () => unsignedArtifact(plan, source, workflow, jobs, result) };
}

test('offline failure can reuse its original successful assembly, never a different workflow or job', () => {
  assert.equal(candidate().select().id, 789);
  for (const mutate of [
    x => x.source.id++, x => { x.source.head_repository = { ...repo, id: 99 }; },
    x => { x.source.event = 'pull_request'; }, x => { x.source.head_branch = 'feature'; },
    x => { x.source.head_sha = plan.checkout; }, x => { x.source.status = 'in_progress'; },
    x => { x.source.path = x.workflow.path = '.github/workflows/distribution-diagnostics.yml'; },
    x => x.workflow.id++, x => { x.job.name = 'other / assemble'; }, x => { x.job.conclusion = 'failure'; },
  ]) {
    const x = candidate();
    mutate(x);
    assert.throws(x.select, /Expected|Missing/);
  }
});

test('a release can lend only the main candidate assembly, not another branch or a sealed promotion artifact', () => {
  const { source, workflow, job, file, select } = candidate();
  source.path = workflow.path = '.github/workflows/release.yml';
  job.name = 'candidate / assemble';
  assert.throws(select, /trusted branch/);
  source.head_branch = file.workflow_run.head_branch = 'main';
  assert.equal(select().id, 789);
  file.name = 'sealed';
  assert.throws(select, /unsigned artifact/);
});

test('reject ambiguous, expired, unbound or foreign artifacts before download', () => {
  for (const mutate of [
    x => x.result.total_count++, x => x.result.artifacts.push(x.file), x => { x.file.expired = true; },
    x => { x.file.digest = null; }, x => { x.file.id = '../archive'; }, x => { x.file.workflow_run.id++; },
    x => { x.file.workflow_run.head_repository_id++; }, x => { x.file.workflow_run.head_sha = plan.checkout; },
    x => { x.file.workflow_run.head_branch = 'main'; },
  ]) {
    const x = candidate();
    mutate(x);
    assert.throws(x.select, /unsigned artifact/);
  }
});

test('reject a truncated or substituted download even if the artifact metadata was valid', async t => {
  const { root } = fixture(t);
  const path = join(root, 'unsigned.zip');
  const file = candidate().select();
  writeFileSync(path, 'archive');
  await checkDownload(path, file);
  writeFileSync(path, 'changed');
  await assert.rejects(checkDownload(path, file), /digest mismatch/);
  writeFileSync(path, 'arch');
  await assert.rejects(checkDownload(path, file), /Truncated/);
});

test('only the requested manifest identity and native architecture determine the ZIP inventory', t => {
  const { input } = fixture(t);
  const manifest = createManifest(input);
  assert.deepEqual(attachments(plan, manifest), [
    'release.json', 'SHA256SUMS', `simulsys-deploy-${version}.zip`,
    `simulsys-offline-${version}-linux-amd64.zip`, `simulsys-offline-${version}-linux-arm64.zip`,
  ]);
  for (const override of [{ version: 'v1.0.0-alpha.1' }, { commit: plan.checkout }, { platform: 'linux/riscv64' }]) {
    assert.throws(() => attachments({ ...plan, ...override }, manifest), /Wrong diagnostic archive/);
  }
});

test('offline-engine refuses non-hosted execution before accessing Docker or sudo', () => {
  const result = spawnSync(process.execPath, ['scripts/distribution/diagnostics-engine.mjs'], {
    encoding: 'utf8', env: { ...process.env, GITHUB_ACTIONS: 'false', RUNNER_ENVIRONMENT: 'self-hosted', PATH: '' },
  });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /requires a disposable GitHub-hosted Linux runner/);
});
