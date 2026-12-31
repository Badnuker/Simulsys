import assert from 'node:assert/strict';
import test from 'node:test';
import { checkWorkflow } from '../check-workflows.mjs';

const rehearsal = `
on: workflow_call
permissions: {contents: read}
jobs:
  call:
    uses: ./.github/workflows/distribution-smoke.yml
  assemble:
    runs-on: ubuntu-24.04
    timeout-minutes: 45
    steps:
      - &assets
        uses: actions/download-artifact@v7
        timeout-minutes: 5
      - *assets
`;

test('only concrete jobs require bounded timeouts, including independent bounds for downloads', () => {
  checkWorkflow('candidate.yml', rehearsal);
  for (const bad of ['', '0', '91', '1.5', '${{ inputs.duration }}']) {
    assert.throws(() => checkWorkflow('candidate.yml', rehearsal.replace('45', bad)), /assemble.*timeout-minutes/);
  }
  for (const bad of ['', '6', '-1']) {
    assert.throws(() => checkWorkflow('candidate.yml', rehearsal.replace('minutes: 5', `minutes: ${bad}`)),
      /assemble.*download-artifact.*timeout-minutes/);
  }
});

test('a reusable caller or job cannot override rehearsal read-only permissions', () => {
  for (const permissions of ['', 'write-all', '{packages: write}', '{id-token: write}']) {
    assert.throws(() => checkWorkflow('candidate.yml', rehearsal.replace('{contents: read}', permissions)), /read-only/);
    assert.throws(() => checkWorkflow('distribution-smoke.yml', rehearsal.replace('call:', `call:\n    permissions: ${permissions}`)), /read-only/);
  }
});

const release = `
on: {workflow_dispatch: {inputs: {commit: {type: string, required: true}}}}
permissions: {}
jobs:
  authorize:
    if: &trusted github.event_name == 'workflow_dispatch' && github.repository == 'Badnuker/Simulsys' && github.ref == 'refs/heads/main' && github.sha == inputs.commit
    runs-on: ubuntu-24.04
    timeout-minutes: 10
    steps: [{run: echo authorized}]
  sign:
    if: *trusted
    runs-on: ubuntu-24.04
    timeout-minutes: 10
    permissions: &signing {id-token: write}
    environment: container-release
    steps: [{run: echo sign}]
  publish:
    if: *trusted
    runs-on: ubuntu-24.04
    timeout-minutes: 10
    permissions: *signing
    environment: {name: container-release}
    steps: [{run: echo publish}]
`;

test('release cannot add an event or weaken the upstream main and exact SHA check', () => {
  checkWorkflow('release.yml', release);
  for (const [old, replacement] of [['on: {', 'on: {push: {}, '], ['Badnuker', 'fork'], ['main', 'dev'],
    ['inputs.commit', 'inputs.commit || always()']]) {
    assert.throws(() => checkWorkflow('release.yml', release.replace(old, replacement)), /trusted upstream/);
  }
});

test('every privileged release job needs both guards, including aliased signing permissions', () => {
  for (const [old, replacement] of [['if: *trusted', 'if: always()'], ['environment: container-release', ''],
    ['name: container-release', 'name: preview']]) {
    assert.throws(() => checkWorkflow('release.yml', release.replace(old, replacement)), /container-release/);
  }
});
