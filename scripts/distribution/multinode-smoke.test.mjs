import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { join } from 'node:path';
import test from 'node:test';
import { verifyIsolation, verifyRemoteExecution } from './multinode-smoke.mjs';

const timeline = {
  work_units: [
    { kind: 'execute_unit', stage_id: 'build', node_id: 'first', status: 'Succeeded' },
    { kind: 'execute_unit', stage_id: 'cases', node_id: 'first', status: 'Succeeded' },
  ],
};

function metrics(uploads, probes = 2) {
  return `simulsys_http_request_duration_seconds_count{method="GET",route="/data/v1/datasets/{dataset_digest}/blobs/{sha256}"} 8
simulsys_http_request_duration_seconds_count{method="GET",route="/data/v1/nodes/{node_id}/blobs/{sha256}"} 2
simulsys_http_request_duration_seconds_count{method="HEAD",route="/data/v1/nodes/{node_id}/blobs/{sha256}"} ${probes}
simulsys_http_request_duration_seconds_count{method="PUT",route="/data/v1/nodes/{node_id}/blobs/{sha256}"} ${uploads}
`;
}

test('earlier artifact uploads and fresh HEAD requests cannot qualify another evaluation', () => {
  assert.throws(() => verifyRemoteExecution('first', timeline, metrics(1, 1), metrics(1)), /artifact upload/);
});

test('a successful build and run on the other Judge Node cannot qualify failover', () => {
  assert.throws(() => verifyRemoteExecution('second', timeline, '', metrics(1)), /wrong Judge Node/);
});

test('an accepted remote evaluation reports only its own transfers', () => {
  assert.deepEqual(verifyRemoteExecution('first', timeline, '', metrics(1)),
    { node: 'first', datasetDownloads: 8, artifactUploads: 1, artifactDownloads: 2 });
});

const endpoints = { bind: '172.19.0.1', control: 41001, data: 41002 };

function container(network, source) {
  return { networks: { [network]: { NetworkID: network } }, mounts: [{ Source: source, Type: 'volume' }], ports: {} };
}

test('distinct node identities sharing the Panel data volume cannot qualify', () => {
  assert.throws(() => verifyIsolation(endpoints, [container('panel', '/data')], [container('one', '/work')],
    [container('two', '/data')]), /shared mount/);
});

test('an additional node on the Panel network does not qualify as an independent deployment', () => {
  assert.throws(() => verifyIsolation(endpoints, [container('panel', '/data')], [container('one', '/work')],
    [container('panel', '/another')]), /shared network/);
});

test('the Panel Web listener must not be accessible to remote Judge Nodes', () => {
  const panel = container('panel', '/data');
  panel.ports['2077/tcp'] = [{ HostIp: '0.0.0.0', HostPort: '41000' }];
  assert.throws(() => verifyIsolation(endpoints, [panel], [container('one', '/work')]), /unexpected listener/);
});

test('ZIP inspection alone cannot count as a multi-node smoke pass', () => {
  const result = spawnSync(process.execPath, [join(import.meta.dirname, 'multinode-smoke.mjs'),
    'simulsys-deploy-v0.1.0-alpha.2.zip', 'linux/amd64', '--candidate', '--inspect'], { encoding: 'utf8' });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /requires live deployments/);
});
