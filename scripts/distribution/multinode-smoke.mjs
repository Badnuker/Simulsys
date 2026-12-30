#!/usr/bin/env node
import assert from 'node:assert/strict';
import { randomBytes, randomUUID } from 'node:crypto';
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { get } from 'node:https';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { accepted, command, createCodingProblem, freePorts, login, probe, runInstaller, smokeOptions, submitCoding, withBundle } from './smoke.mjs';

// The Panel reports the same route for HEAD, PUT and GET. A cache probe is
// not an upload; a counter from another submission is not evidence either.
function transfers(metrics) {
  const counts = { uploads: 0, downloads: 0, datasets: 0 };
  for (const [, labels, count] of metrics.matchAll(/^simulsys_http_request_duration_seconds_count\{(.+)\} (\d+)$/gm)) {
    if (labels.includes('route="/data/v1/nodes/{node_id}/blobs/{sha256}"')) {
      if (labels.includes('method="PUT"')) counts.uploads = Number(count);
      if (labels.includes('method="GET"')) counts.downloads = Number(count);
    }
    if (labels.includes('route="/data/v1/datasets/{dataset_digest}/blobs/{sha256}"') && labels.includes('method="GET"')) {
      counts.datasets = Number(count);
    }
  }
  return counts;
}

function verifyStages(node, { work_units: units }) {
  const executions = units.filter(unit => unit.kind === 'execute_unit');
  assert.ok(executions.some(unit => unit.stage_id === 'build') &&
    executions.some(unit => unit.stage_id && unit.stage_id !== 'build'), 'expected build and case execution');
  for (const unit of executions) {
    assert.equal(unit.status, 'Succeeded', 'unsuccessful execution stage');
    assert.equal(unit.node_id, node, 'wrong Judge Node handled the execution');
  }
}

export function verifyRemoteExecution(node, timeline, before, after) {
  verifyStages(node, timeline);
  const previous = transfers(before);
  const current = transfers(after);
  assert.ok(current.uploads > previous.uploads, 'missing remote artifact upload');
  assert.ok(current.downloads > previous.downloads, 'missing remote artifact download');
  assert.ok(current.datasets > previous.datasets, 'missing remote dataset download');
  return {
    node, artifactUploads: current.uploads - previous.uploads, artifactDownloads: current.downloads - previous.downloads,
    datasetDownloads: current.datasets - previous.datasets
  };
}

// Sharing within a deployment (e.g. the Standalone storage volume) is fine.
// Between deployments neither a common bridge nor a bind/volume is allowed.
export function verifyIsolation({ bind, control, data }, ...deployments) {
  const listeners = new Map([['2078/tcp', control], ['2081/tcp', data]]);
  const networks = new Set();
  const mounts = new Map();
  for (const containers of deployments) {
    const local = new Set();
    for (const { networks: attached, mounts: sources, ports } of containers) {
      for (const [target, bindings] of Object.entries(ports)) {
        for (const { HostIp, HostPort } of bindings ?? []) {
          if (['2077/tcp', '2079/tcp', '2080/tcp'].includes(target) && HostIp === '127.0.0.1') continue;
          assert.ok(HostIp === bind && listeners.get(target) === Number(HostPort), 'unexpected listener');
          listeners.delete(target);
        }
      }
      const links = Object.values(attached);
      assert.ok(links.length === 1 && links[0].NetworkID, 'expected a single deployment network');
      local.add(links[0].NetworkID);
      for (const { Source, Type } of sources) {
        if (Type !== 'bind' && Type !== 'volume') continue;
        assert.ok(Source && (!mounts.has(Source) || mounts.get(Source) === containers), 'shared mount across deployments');
        mounts.set(Source, containers);
      }
    }
    assert.equal(local.size, 1, 'expected a single deployment network');
    const [network] = local;
    assert.ok(!networks.has(network), 'shared network across deployments');
    networks.add(network);
  }
  assert.equal(listeners.size, 0, 'missing control or data listener');
}

async function until(description, check) {
  const deadline = Date.now() + 60_000;
  do {
    const result = await check();
    if (result) return result;
    await delay(500);
  } while (Date.now() < deadline);
  throw new Error(`Timed out waiting for ${description}`);
}

// Each installer invocation owns a new deployment identity, network and set
// of volumes. Only the extracted read-only bundle and Docker daemon are common.
function deployment({ root, env }, role, name, overrides) {
  const config = join(root, `config-${name}`);
  const settings = { ...env, ...overrides, SIMULSYS_NODE_NAME: name };
  const file = join(config, 'deployment.env');
  function install(args = [], secret) {
    runInstaller(root, settings, 'sh', ['init.sh', '--role', role, '--config-dir', config, ...args], config,
      secret === undefined ? undefined : `${secret}\n`);
  }
  function compose(...args) {
    const project = readFileSync(join(config, 'deployment.id'), 'utf8').trim();
    assert.ok(/^simulsys-[a-f0-9]{24}$/.test(project), 'invalid deployment ID');
    const configText = readFileSync(file, 'utf8');
    const expanded = role === 'standalone' && /^SIMULSYS_REMOTE=true$/m.test(configText);
    const model = join(root, role, /^SIMULSYS_MTLS_DIR=/m.test(configText) ? 'compose.mtls.yaml' :
      expanded ? 'compose.remote.yaml' : 'compose.yaml');
    return command(root, { ...settings, SIMULSYS_CONFIG_DIR: config }, 'docker',
      ['compose', '--env-file', file, '--project-name', project, '-f', model, ...args]);
  }
  function inspect() {
    const ids = compose('ps', '--quiet').split(/\s+/);
    const format = '{"networks":{{json .NetworkSettings.Networks}},"ports":{{json .NetworkSettings.Ports}},"mounts":{{json .Mounts}}}';
    return command(root, settings, 'docker', ['inspect', '--format', format, ...ids])
      .split('\n').map(line => JSON.parse(line));
  }
  function down() {
    if (existsSync(file)) compose('down', '--volumes', '--remove-orphans');
  }
  function enroll(profile, token, ...args) {
    install(['--profile', profile, '--token-stdin', ...args], token);
  }
  return { name, install, compose, down, inspect, enroll, profile: join(config, 'node-profile.json') };
}

async function issue(api) {
  const { enrollment_token: token } = await api('/admin/nodes/enrollment-tokens', {});
  assert.ok(token, 'Panel did not issue an Enrollment Token');
  return token;
}

// Require the actual rejection, not merely a failed installer, unreachable
// server, or unhealthy sidecar. Never print the logs, tokens or profile.
async function rejectEnrollment(node, profile, token, reason) {
  node.enroll(profile, token, '--config-only');
  node.compose('up', '-d', '--no-build', '--pull', 'never');
  await until(`${reason} rejection`, () => {
    const logs = node.compose('logs', '--no-color', '--tail', '30', 'judge-node');
    return reason === 'CA' ? /x509: certificate signed by unknown authority/i.test(logs)
      : /Unauthenticated.*already used enrollment token/i.test(logs);
  });
  node.compose('stop', 'judge-node');
}

// A stopped node must still exist, offline, under its original ID. Replacing
// it with a fresh enrollment or registering an unexpected node fails the run.
async function roster(api, online, offline = []) {
  const all = [...online, ...offline];
  return until(`Judge Node roster (${online.map(node => node.name).join(', ')} online)`, async () => {
    const { nodes } = await api('/admin/nodes');
    assert.ok(nodes.length <= all.length, 'unexpected Judge Node registration');
    if (nodes.length !== all.length) return false;
    const byName = new Map(nodes.map(node => [node.name, node]));
    assert.equal(new Set(nodes.map(node => node.id)).size, all.length, 'duplicate Judge Node identity');
    for (const node of all) {
      const current = byName.get(node.name);
      assert.ok(current?.id, 'missing Judge Node identity');
      node.id ??= current.id;
      assert.equal(current.id, node.id, 'Judge Node identity changed');
      const active = online.includes(node);
      if (current.online !== active || (active && (current.status !== 'active' || current.draining))) return false;
    }
    return true;
  });
}

async function metrics(port) {
  const response = await probe(`http://127.0.0.1:${port}/metrics`, { signal: AbortSignal.timeout(5000) });
  assert.equal(response.status, 200, 'Panel metrics unavailable');
  return response.text();
}

async function evaluate(api, node, language, opsPort, existingProblem) {
  // Publication can be the first dataset read; measure from before that point.
  const before = opsPort && await metrics(opsPort);
  const problem = existingProblem ?? await createCodingProblem(api);
  const evaluation = await submitCoding(api, problem, language);
  await accepted(api, evaluation);
  const timeline = await api(`/admin/evaluations/${evaluation}/work-units`);
  if (opsPort) {
    const evidence = verifyRemoteExecution(node.id, timeline, before, await metrics(opsPort));
    console.log(JSON.stringify({ evaluation, language, ...evidence }));
  } else {
    verifyStages(node.id, timeline);
  }
  return { evaluation, problem };
}

async function exportProfile(panel, { bind, control, data }) {
  panel.install(['--action', 'export']);
  const profile = JSON.parse(readFileSync(panel.profile, 'utf8'));
  assert.deepEqual(Object.keys(profile).sort(), ['caPEM', 'controlAddress', 'dataURL', 'serverPEM', 'version']);
  assert.equal(profile.controlAddress, `${bind}:${control}`);
  assert.equal(profile.dataURL, `https://${bind}:${data}`);
  // The data listener must validate against the exported CA but never serve
  // Panel's administrative API. The real nodes exercise gRPC and data below.
  await new Promise((resolve, reject) => {
    get(`${profile.dataURL}/api/v1/admin/nodes`, { ca: profile.caPEM, signal: AbortSignal.timeout(5000) }, response => {
      response.resume();
      if (response.statusCode === 404) resolve();
      else reject(new Error('expected an isolated HTTPS data listener'));
    }).on('error', reject);
  });
}

async function separate(bundle, ports, address) {
  const { web, ops, left, right, remote, baseURL } = ports;
  const panel = deployment(bundle, 'panel', 'panel', { SIMULSYS_HTTP_PORT: web, SIMULSYS_PANEL_OPS_PORT: ops });
  const a = deployment(bundle, 'node', 'first', { SIMULSYS_NODE_OPS_PORT: left });
  const b = deployment(bundle, 'node', 'second', { SIMULSYS_NODE_OPS_PORT: right });
  const password = randomBytes(32).toString('hex');
  try {
    panel.install([...remote, '--password-stdin'], password);
    const api = await login(baseURL, password);
    await exportProfile(panel, ports);
    const token = await issue(api);
    a.enroll(panel.profile, token);
    await roster(api, [a]);
    await rejectEnrollment(b, panel.profile, token, 'reused token');
    await roster(api, [a]);
    b.install(['--action', 'token', '--token-stdin'], await issue(api));
    await roster(api, [a, b]);
    const panelContainers = panel.inspect();
    verifyIsolation(ports, panelContainers, a.inspect(), b.inspect());

    for (const [survivor, stopped, language] of [[a, b, 'cpp'], [b, a, 'c']]) {
      stopped.compose('stop');
      await roster(api, [survivor], [stopped]);
      await evaluate(api, survivor, language, ops);
      stopped.install();
      await roster(api, [a, b]);
    }
    // Reuse the IPAM allocation only after this Compose project is gone.
    const [network] = Object.values(panelContainers[0].networks);
    return { profile: panel.profile, subnet: address(network.NetworkID) };
  } finally {
    await Promise.all([a, b, panel].map(async host => host.down()));
  }
}

// Stand in for the operator's offline PKI. The signing key never enters a
// deployment or a container, and each node gets a different client leaf.
function clientIdentities({ root, env }) {
  const openssl = (...args) => command(root, env, 'openssl', args);
  openssl('req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes', '-days', '1',
    '-subj', '/CN=Issuer', '-addext', 'basicConstraints=critical,CA:true', '-keyout', 'issuer.key', '-out', 'issuer.crt');
  writeFileSync(join(root, 'usage.cnf'), 'extendedKeyUsage=clientAuth\n');
  return ['local', 'extra'].map(name => {
    const dir = join(root, `identity-${name}`);
    mkdirSync(dir, { mode: 0o700 });
    copyFileSync(join(root, 'issuer.crt'), join(dir, 'client-ca.crt'));
    openssl('req', '-new', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes', '-subj', `/CN=${name}`,
      '-keyout', join(dir, 'client.key'), '-out', `${name}.csr`);
    openssl('x509', '-req', '-in', `${name}.csr`, '-days', '1', '-CA', 'issuer.crt', '-CAkey', 'issuer.key',
      '-extfile', 'usage.cnf', '-out', join(dir, 'client.crt'));
    return dir;
  });
}

async function expand(bundle, ports, untrustedProfile, subnet) {
  const { web, ops, left, right, remote, baseURL } = ports;
  const local = deployment(bundle, 'standalone', 'local', {
    SIMULSYS_HTTP_PORT: web, SIMULSYS_PANEL_OPS_PORT: ops, SIMULSYS_NODE_OPS_PORT: left,
    // Keep the first dynamic addresses free for PostgreSQL and the sidecar.
    SIMULSYS_SUBNET: subnet.Subnet, SIMULSYS_PANEL_PRIVATE_IP: subnet.Gateway.replace(/\d+$/, n => String(Number(n) + 9)),
  });
  const bad = deployment(bundle, 'node', 'untrusted', { SIMULSYS_NODE_OPS_PORT: right });
  const extra = deployment(bundle, 'node', 'extra', { SIMULSYS_NODE_OPS_PORT: right });
  const password = randomBytes(32).toString('hex');
  try {
    local.install(['--password-stdin'], password);
    const original = await login(baseURL, password);
    await roster(original, [local]);
    const saved = await evaluate(original, local, 'cpp');
    const [localIdentity, extraIdentity] = clientIdentities(bundle);
    local.install(['--action', 'remote', ...remote, '--mtls-dir', localIdentity]);
    const api = await login(baseURL, password);
    await roster(api, [local]);
    await accepted(api, saved.evaluation);
    await exportProfile(local, ports);
    // Both Panels used exactly the same addresses. This valid but unrelated
    // profile must fail at the live TLS handshake before consuming the token.
    const token = await issue(api);
    await rejectEnrollment(bad, untrustedProfile, token, 'CA');
    await roster(api, [local]);
    extra.enroll(local.profile, token, '--mtls-dir', extraIdentity);
    await roster(api, [local, extra]);
    verifyIsolation(ports, local.inspect(), extra.inspect());
    local.compose('stop', 'judge-node');
    await roster(api, [extra], [local]);
    await evaluate(api, extra, 'c', ops, saved.problem);
    local.compose('start', 'judge-node');
    await roster(api, [local, extra]);
  } finally {
    await Promise.all([extra, bad, local].map(async host => host.down()));
  }
}

async function smoke(bundle) {
  const docker = (...args) => command(bundle.root, bundle.env, 'docker', args);
  const [web, ops, left, right, control, data] = await freePorts(6);
  // The gateway of an empty bridge supplies a private host interface without
  // exposing a listener on the LAN or connecting the Compose networks.
  const gateway = docker('network', 'create', `simulsys-smoke-${randomUUID()}`);
  const address = id => JSON.parse(docker('network', 'inspect', '--format', '{{json .IPAM.Config}}', id))
    .find(entry => entry.Gateway?.includes('.'));
  try {
    const bind = address(gateway).Gateway;
    const ports = {
      web, ops, left, right, control, data, bind, baseURL: `http://127.0.0.1:${web}`,
      remote: ['--bind', bind, '--control-port', String(control), '--data-port', String(data)]
    };
    const previous = await separate(bundle, ports, address);
    await expand(bundle, ports, previous.profile, previous.subnet);
  } finally {
    docker('network', 'rm', gateway);
  }
}

if (import.meta.main) {
  try {
    const options = smokeOptions();
    if (options.inspect) throw new Error('Multi-node smoke requires live deployments, not --inspect');
    await withBundle(options.zip, options, smoke);
    console.log(`Passed ${options.platform} multi-node smoke on one runner with isolated Compose deployments`);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
