#!/usr/bin/env node
import { randomBytes, randomInt } from 'node:crypto';
import { readFileSync, statSync } from 'node:fs';
import { createRequire } from 'node:module';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { accepted, command, createCodingProblem, freePorts, login, smokeOptions, submitCoding, withBundle } from './smoke.mjs';

const ports = { panel: [2077, 2079], 'judge-node': [2080], postgres: [], 'go-judge': [] };
const services = Object.keys(ports);

function check(ok, message) {
  if (!ok) throw new Error(message);
}

function inspectPackage({ root, env, images, offline }) {
  command(root, env, 'sh', ['-n', 'init.sh']);
  const model = JSON.parse(readFileSync(join(root, 'standalone/compose.yaml'), 'utf8'));
  check(Object.keys(model.services).length === services.length + 1, 'Unexpected Standalone services');
  for (const name of [...services, 'caddy-web']) {
    const service = model.services[name];
    const image = images[name === 'caddy-web' ? 'caddy' : name];
    check(service?.image === image.ref && !service.build && service.pull_policy === (offline ? 'never' : 'missing'),
      `${name}: expected the release image and pull policy`);
    check(!service.privileged && service.network_mode !== 'host', `${name}: privileged or host networking`);
    check(!service.volumes?.some(mount => mount.type !== 'volume' && name !== 'caddy-web'), `${name}: host mount`);
    if (name !== 'caddy-web') {
      const published = (service.ports ?? []).map(port => Number(port.target ?? port.split(':').at(-1)));
      check(published.sort().join() === ports[name].join(), `${name}: unexpected published ports`);
    }
  }
  check(model.services['go-judge'].cgroup === 'private', 'go-judge: expected private cgroup namespace');
  for (const resource of [...Object.values(model.volumes), ...Object.values(model.networks)]) {
    check(!resource.name && !resource.external, 'Standalone must not adopt another project’s resources');
  }
}

const url = port => `http://127.0.0.1:${port}`;

async function health(port) {
  for (const path of ['healthz', 'readyz', 'metrics']) {
    const response = await fetch(`${url(port)}/${path}`, { redirect: 'error', signal: AbortSignal.timeout(5000) });
    check(response.status === 200, `${path} on ${port}: HTTP ${response.status}`);
    const body = await response.text();
    if (path === 'metrics') {
      check(/^simulsys_/m.test(body) && !/(submission|evaluation|work_unit|user|problem|assessment|lease)_id=/.test(body),
        `Missing or high-cardinality metrics on ${port}`);
    }
  }
}

async function localNode(api) {
  const { plugins } = await api('/plugins');
  for (const id of ['builtin.objective', 'builtin.subjective', 'plugin.oi_coding']) {
    check(plugins.some(p => p.plugin_id === id && p.enabled), `Missing enabled plugin ${id}`);
  }
  for (let i = 0; i < 30; i++) {
    const { nodes } = await api('/admin/nodes');
    const node = nodes?.[0];
    if (node?.online && node.status === 'active' && node.plugins?.some(p => p.plugin_id === 'plugin.oi_coding') &&
        ['sandbox:precision_sandbox', 'lang:c', 'lang:cpp', 'lang:python3'].every(c => node.capabilities?.includes(c))) {
      check(nodes.length === 1 && node.id, 'Expected one persistent local Judge Node');
      return node.id;
    }
    await delay(1000);
  }
  throw new Error('Local Judge Node did not advertise the required sandbox and toolchains');
}

async function objective(api, baseURL) {
  const { problem } = await api('/problems', {
    title: 'Deployment objective', statement_md: '2 + 2 = 4', visibility: 'public',
    plugin_id: 'builtin.objective', plugin_version: '1.0.0', draft_config: { kind: 'true_false', answer_key: true, points: 10 },
  });
  await api(`/problems/${problem.id}/publish`, {});
  const username = 'learner_' + randomBytes(6).toString('hex');
  const password = randomBytes(24).toString('base64url');
  await api('/admin/users/import', { users: [{ username, password, email: `${username}@simulsys.local`,
    display_name: username, global_role: 'student' }] });

  const require = createRequire(new URL('../../web/e2e/package.json', import.meta.url));
  const { chromium, expect } = require('@playwright/test');
  const browser = await chromium.launch();
  let step = 'login';
  try {
    const page = await browser.newPage({ baseURL });
    await page.goto('/login');
    await page.locator('#login-username').fill(username);
    await page.locator('#login-password').fill(password);
    await page.locator('form button[type="submit"]').click();
    await page.waitForURL(u => u.pathname === '/');
    await page.getByRole('heading', { level: 1, name: /工作台|Dashboard/ }).waitFor();
    step = 'answer';
    await page.goto(`/problems/${problem.id}`);
    await page.getByTestId('objective-tf-true').getByRole('radio').check();
    const [sent] = await Promise.all([
      page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/submissions')),
      page.getByTestId('submit-answer-button').click(),
    ]);
    const { evaluation } = await sent.json();
    step = 'report';
    await page.getByTestId('subpage-report').waitFor();
    await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, { timeout: 30_000 });
    await expect(page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);
    return evaluation.id;
  } catch {
    // Playwright's assertion and locator diagnostics can contain form values.
    throw new Error(`Browser objective ${step} failed`);
  } finally {
    await browser.close();
  }
}

function inspectRuntime({ images, platform }, docker, compose, published) {
  const ids = {};
  for (const name of services) {
    const cid = compose('ps', '-q', name);
    const [container] = JSON.parse(docker('inspect', cid));
    const { HostConfig: host, State: state, Config: config, Mounts: mounts } = container;
    const image = images[name];
    const [loaded] = JSON.parse(docker('image', 'inspect', image.ref));
    const known = [image.id, image.digest, image.index];
    check(known.includes(container.Image) && known.includes(loaded.Id) && `${loaded.Os}/${loaded.Architecture}` === platform,
      `${name}: running image is not the release identity`);
    ids[name] = loaded.Id;
    check(state.Running && state.Health?.Status === 'healthy', `${name}: not healthy`);
    check(!host.Privileged && host.NetworkMode !== 'host' && !mounts.some(m => m.Type !== 'volume' || m.Destination.includes('docker.sock')),
      `${name}: privileged, host network or unexpected mount`);
    check(Object.keys(host.PortBindings ?? {}).length === ports[name].length, `${name}: unexpected published port`);
    for (const port of ports[name]) {
      const bindings = host.PortBindings[`${port}/tcp`];
      check(bindings?.length === 1 && bindings[0].HostIp === '127.0.0.1' && Number(bindings[0].HostPort) === published[port],
        `${name}: expected only a loopback binding for ${port}`);
    }
    if (name === 'panel' || name === 'judge-node') {
      check(config.User === '10001:10001' && !host.CapAdd?.length, `${name}: expected non-root without additional capabilities`);
    }
    if (name === 'judge-node') {
      for (const dir of ['blobs', 'datasets', 'staging']) {
        const volume = mounts.find(m => m.Destination === `/var/lib/simulsys/storage/${dir}`);
        check(volume?.RW === (dir === 'staging'), `Incorrect node ${dir} access`);
      }
    }
    if (name === 'go-judge') {
      check(host.CgroupnsMode === 'private' && !mounts.length, 'Expected an isolated go-judge cgroup and no mounts');
      const capabilities = host.CapAdd.map(cap => cap.replace(/^CAP_/, '')).sort();
      check(capabilities.join() === 'DAC_OVERRIDE,KILL,MKNOD,SETGID,SETUID,SYS_ADMIN,SYS_CHROOT,SYS_PTRACE,SYS_RESOURCE',
        'Unexpected go-judge capabilities');
      const cmdline = docker('exec', cid, 'sh', '-ec',
        'cd /sys/fs/cgroup; test -e cgroup.kill && test -r memory.max && test -r memory.peak && cat /proc/1/cmdline');
      check(cmdline.split('\0').includes('-no-fallback'), 'go-judge allows fallback');
    }
  }
  return ids;
}

async function exercise(context, docker, compose, published, admin, init) {
  const baseURL = url(published[2077]);
  const verify = async () => {
    const ids = inspectRuntime(context, docker, compose, published);
    await Promise.all([health(published[2079]), health(published[2080])]);
    const api = await login(baseURL, admin);
    return { ids, api, node: await localNode(api) };
  };
  const { ids, api, node } = await verify();
  const reports = [await objective(api, baseURL)];
  const id = await createCodingProblem(api);
  for (const language of ['c', 'cpp', 'python3']) {
    const evaluation = await submitCoding(api, id, language);
    await accepted(api, evaluation);
    reports.push(evaluation);
  }
  compose('down'); // Recreate the containers, not just processes. Keep every named volume.
  init();
  const restarted = await verify();
  check(restarted.node === node, 'Judge Node identity changed after restart');
  for (const evaluation of reports) await accepted(restarted.api, evaluation);
  await accepted(restarted.api, await submitCoding(restarted.api, id, 'c'));
  return ids;
}

async function install(context) {
  const { root, env, platform } = context;
  const [web, panel, node] = await freePorts(3);
  const subnet = `10.207.${randomInt(1, 255)}`;
  Object.assign(env, {
    SIMULSYS_HTTP_PORT: String(web), SIMULSYS_PANEL_OPS_PORT: String(panel), SIMULSYS_NODE_OPS_PORT: String(node),
    SIMULSYS_SUBNET: `${subnet}.0/24`, SIMULSYS_PANEL_PRIVATE_IP: `${subnet}.10`,
  });
  const docker = (...args) => command(root, env, 'docker', args);
  const config = join(root, 'config');
  const init = (...args) => command(root, env, 'sh', ['init.sh', '--config-dir', config, ...args]);
  const volumeNames = (...args) => docker('volume', 'ls', '-q', ...args).split('\n').filter(Boolean);
  const before = volumeNames();
  const snapshot = () => before.length ? docker('volume', 'inspect', '--format', '{{.Name}} {{.CreatedAt}}', ...before) : '';
  const previous = snapshot();
  // Generate the identity first so even a partially failed startup has an unambiguous cleanup boundary.
  init('--config-only');
  const project = readFileSync(join(config, 'deployment.id'), 'utf8').trim();
  check(/^simulsys-[a-f0-9]{24}$/.test(project), 'Invalid generated project identity');
  const filter = `label=com.docker.compose.project=${project}`;
  check(!before.some(v => v.startsWith(`${project}_`)) && !docker('ps', '-aq', '--filter', filter) &&
    !docker('network', 'ls', '-q', '--filter', filter), 'Refusing to reuse existing deployment resources');
  const file = join(config, 'deployment.env');
  check((statSync(file).mode & 0o077) === 0, 'Readable deployment secrets');
  const admin = readFileSync(file, 'utf8').match(/^SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD='([^']+)'$/m)?.[1];
  check(admin, 'Missing generated admin password');
  const compose = (...args) => command(root, { ...env, SIMULSYS_CONFIG_DIR: config }, 'docker',
    ['compose', '--env-file', file, '--project-name', project, '-f', 'standalone/compose.yaml', ...args]);
  let ids;
  try {
    init();
    ids = await exercise(context, docker, compose, { 2077: web, 2079: panel, 2080: node }, admin, init);
  } finally {
    compose('down');
    const owned = volumeNames('--filter', filter);
    check(owned.every(v => v.startsWith(`${project}_`) && !before.includes(v)), 'Refusing to remove unowned volumes');
    if (owned.length) docker('volume', 'rm', ...owned);
    check(!volumeNames().some(v => v.startsWith(`${project}_`)) && previous === snapshot(), 'Unexpected volume change');
  }
  const evidence = JSON.parse(command(root, env, process.execPath, [join(import.meta.dirname, 'platform.mjs'),
    '--platform', platform, '--go-judge', ids['go-judge'], '--postgres', ids.postgres]));
  return { runningImages: ids, strictSandbox: evidence.passed };
}

try {
  const options = smokeOptions();
  const report = await withBundle(options.zip, options, async context => {
    inspectPackage(context);
    const { offline, platform, images } = context;
    const mode = options.inspect ? 'candidate-inspection' : options.candidate ? 'candidate-runtime' : 'formal';
    return {
      mode, bundle: offline ? 'offline' : 'online', platform, isolated: Boolean(options.isolated),
      version: context.manifest.version, commit: context.manifest.commit,
      images: Object.fromEntries(Object.entries(images).map(([name, image]) => [name, image.id])),
      ...(options.inspect ? {} : await install(context)),
    };
  });
  console.log(JSON.stringify(report));
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
