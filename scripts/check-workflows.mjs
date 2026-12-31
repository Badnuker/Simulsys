import { execFileSync } from 'node:child_process';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { parse } from 'yaml';

// Deliberately require the same complete condition as the release entry point.
// Checking individual substrings would accept a trailing `|| always()`.
const trusted = "github.event_name == 'workflow_dispatch' && github.repository == 'Badnuker/Simulsys' && " +
  "github.ref == 'refs/heads/main' && github.sha == inputs.commit";

function readOnly(permissions) {
  return permissions === 'read-all' || (permissions && typeof permissions === 'object' &&
    Object.values(permissions).every(value => value === 'read' || value === 'none'));
}

function checkTimeout(task, limit, location) {
  const minutes = task['timeout-minutes'];
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > limit) {
    throw new Error(`${location}: timeout-minutes must be an integer from 1 to ${limit}`);
  }
}

export function checkWorkflow(name, text) {
  const workflow = parse(text);
  if (!readOnly(workflow.permissions)) throw new Error(`${name}: require explicit read-only workflow permissions`);
  const release = name === 'release.yml';
  if (release) {
    const events = Object.keys(workflow.on);
    if (events.length !== 1 || events[0] !== 'workflow_dispatch' || workflow.jobs.authorize?.if !== trusted) {
      throw new Error(`${name}: require trusted upstream main workflow_dispatch for the exact commit`);
    }
  }
  for (const [id, job] of Object.entries(workflow.jobs)) {
    const location = `${name} / ${id}`;
    // GitHub disallows timeout-minutes on reusable workflow calls. Check the callee's jobs instead.
    if (!job.uses) checkTimeout(job, 90, location);
    for (const [index, step] of (job.steps ?? []).entries()) {
      if (/^actions\/download-artifact@/i.test(step.uses)) {
        checkTimeout(step, 5, `${location} / step ${index + 1} (${step.uses})`);
      }
    }
    if (job.permissions === undefined || readOnly(job.permissions)) continue;
    // Main can only remove the verified integration branch, not sign or publish a release.
    if (name === 'main.yml' && id === 'cleanup-candidate' && job.permissions?.contents === 'write' &&
        Object.keys(job.permissions).length === 1) continue;
    if (!release || job.permissions === 'write-all') throw new Error(`${location}: require read-only permissions`);
    const environment = job.environment?.name ?? job.environment;
    if (environment !== 'container-release' || job.if !== trusted) {
      throw new Error(`${location}: release writes require trusted main dispatch and container-release`);
    }
  }
}

if (import.meta.main) {
  const directory = '.github/workflows';
  const names = readdirSync(directory).filter(name => /\.ya?ml$/i.test(name)).sort();
  if (!names.includes('release.yml')) throw new Error('Missing release.yml');
  for (const name of names) checkWorkflow(name, readFileSync(join(directory, name), 'utf8'));
  // Avoid machine-dependent PATH integrations with unversioned shellcheck or pyflakes.
  execFileSync('go', ['run', 'github.com/rhysd/actionlint/cmd/actionlint@v1.7.12', '-shellcheck=', '-pyflakes=',
    ...names.map(name => join(directory, name))], { stdio: 'inherit' });
}
