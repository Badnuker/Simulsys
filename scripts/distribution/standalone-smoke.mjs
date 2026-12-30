#!/usr/bin/env node
import { spawnSync } from 'node:child_process';
import { randomBytes, randomInt } from 'node:crypto';
import { readFileSync, renameSync, statSync } from 'node:fs';
import { createRequire } from 'node:module';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { accepted, command, createCodingProblem, freePorts, login, probe, runInstaller, smokeOptions, submitCoding, withBundle } from './smoke.mjs';

const ports = { panel: [2077, 2079], 'judge-node': [2080], postgres: [], 'go-judge': [] };
const services = Object.keys(ports);

function check(ok, message) {
  if (!ok) throw new Error(message);
}

function checkSandboxCapabilities(added, label) {
  const capabilities = (added ?? []).map(cap => cap.replace(/^CAP_/, '')).sort();
  check(capabilities.join() === 'DAC_OVERRIDE,KILL,MKNOD,SETGID,SETUID,SYS_ADMIN,SYS_CHROOT,SYS_PTRACE,SYS_RESOURCE',
    `${label}: unexpected go-judge capabilities`);
}

function inspectPackage({ root, env, images, offline }) {
  command(root, env, 'sh', ['-n', 'init.sh']);
  for (const shell of process.platform === 'win32' ? ['powershell', 'pwsh'] : ['pwsh']) {
    command(root, env, shell, ['-NoProfile', '-NonInteractive', '-Command', `
      $ErrorActionPreference = 'Stop'
      $errors = $null
      [void][Management.Automation.Language.Parser]::ParseFile((Resolve-Path ./init.ps1).Path, [ref]$null, [ref]$errors)
      if ($errors.Count) { exit 1 }`]);
  }
  const settings = {
    ...env, SIMULSYS_CONFIG_DIR: root, SIMULSYS_TLS_DIR: 'tls', SIMULSYS_MTLS_DIR: 'mtls', SIMULSYS_TLS_SERVER_NAME: 'panel.invalid',
    SIMULSYS_REMOTE_BIND: '192.0.2.1', SIMULSYS_CONTROL_PORT: '2078', SIMULSYS_DATA_PORT: '2081',
    SIMULSYS_PANEL_ADDR: 'panel:2078', INTERNAL_DATA_BASE_URL: 'https://panel.invalid:2081',
    POSTGRES_PASSWORD: 'inspect', SIMULSYS_DATA_TOKEN_SECRET: 'inspect', SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD: 'inspect',
    SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN: 'inspect', SIMULSYS_ENROLLMENT_TOKEN: 'inspect',
  };
  for (const file of ['standalone/compose.yaml', 'standalone/compose.remote.yaml', 'panel/compose.yaml', 'node/compose.yaml',
    'standalone/compose.mtls.yaml', 'panel/compose.mtls.yaml', 'node/compose.mtls.yaml']) {
    const raw = JSON.parse(readFileSync(join(root, file), 'utf8'));
    for (const resource of [...Object.values(raw.volumes), ...Object.values(raw.networks)]) {
      check(!resource.name && !resource.external, `${file}: must not adopt another project’s resources`);
    }
    const model = JSON.parse(command(root, settings, 'docker', ['compose', '-p', 'inspection', '-f', file,
      '--profile', 'tls', 'config', '--format', 'json']));
    const remote = file !== 'standalone/compose.yaml';
    const expected = file.startsWith('node/') ? ['judge-node', 'go-judge'] :
      file.startsWith('panel/') ? ['panel', 'postgres', 'caddy', 'caddy-web'] :
        [...services, 'caddy-web', ...remote ? ['caddy'] : []];
    check(Object.keys(model.services).length === expected.length, `${file}: unexpected services`);
    for (const name of expected) {
      const service = model.services[name];
      const image = images[name === 'caddy-web' ? 'caddy' : name];
      const label = `${file}: ${name}`;
      check(service?.image === image.ref && !service.build && service.pull_policy === (offline ? 'never' : 'missing'),
        `${label}: expected the release image and pull policy`);
      check(!service.privileged && service.network_mode !== 'host', `${label}: privileged or host networking`);
      for (const mount of service.volumes ?? []) {
        if (mount.type === 'volume') continue;
        check(mount.type === 'bind' && mount.read_only && !mount.source.includes('docker.sock') &&
          (name.startsWith('caddy') || (remote && ['panel', 'judge-node'].includes(name))), `${label}: host mount`);
      }
      if (name === 'panel' || name === 'judge-node') {
        check(service.user === '10001:10001' && !service.cap_add?.length, `${label}: expected user 10001 without added capabilities`);
        check(service.volumes.some(m => m.target === '/opt/simulsys/plugins' && m.read_only), `${label}: writable plugins`);
      }
      if (name === 'go-judge') {
        check(service.cgroup === 'private' && !service.volumes?.length, `${label}: expected private cgroup namespace and no mounts`);
        checkSandboxCapabilities(service.cap_add, label);
      }
      if (name === 'judge-node') {
        const shared = service.volumes.filter(m => m.source === 'simulsys_storage');
        if (file.startsWith('node/')) check(!shared.length, `${label}: unexpected shared storage`);
        else for (const dir of ['blobs', 'datasets', 'staging']) {
          const mount = shared.find(m => m.volume?.subpath === dir);
          check(mount?.target === `/var/lib/simulsys/storage/${dir}` && !!mount.read_only === (dir !== 'staging'),
            `${label}: incorrect ${dir} access`);
        }
      }
      const targets = name === 'caddy-web' ? [80, 443, 443] : name === 'caddy' ? [2081] :
        name === 'panel' && remote ? [2077, 2078, 2079] : ports[name];
      const published = service.ports ?? [];
      check(published.map(p => p.target).sort((a, b) => a - b).join() === targets.join() &&
        published.every(p => p.host_ip === ([2078, 2081].includes(p.target) ? settings.SIMULSYS_REMOTE_BIND : '127.0.0.1')),
        `${label}: unexpected published ports`);
    }
  }
}

const url = port => `http://127.0.0.1:${port}`;

async function health(port) {
  for (const path of ['healthz', 'readyz', 'metrics']) {
    const response = await probe(`${url(port)}/${path}`, { redirect: 'error', signal: AbortSignal.timeout(5000) });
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
  await api('/admin/users/import', {
    users: [{
      username, password, email: `${username}@simulsys.local`,
      display_name: username, global_role: 'student'
    }]
  });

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
      checkSandboxCapabilities(host.CapAdd, name);
      const cmdline = docker('exec', cid, 'sh', '-ec',
        'cd /sys/fs/cgroup; test -e cgroup.kill && test -r memory.max && test -r memory.peak && cat /proc/1/cmdline');
      check(cmdline.split('\0').includes('-no-fallback'), 'go-judge allows fallback');
    }
  }
  return ids;
}

async function exercise(context, docker, compose, published, admin, init, recovery) {
  const baseURL = url(published[2077]);
  const verify = async () => {
    const ids = inspectRuntime(context, docker, compose, published);
    await Promise.all([health(published[2079]), health(published[2080])]);
    const api = await login(baseURL, admin);
    return { ids, api, node: await localNode(api) };
  };
  const { ids, api, node } = await verify();
  if (recovery) {
    // Exercise re-entry with live listeners, then recover a partially running
    // deployment from the original private settings, not a fresh enrollment.
    init();
    check((await verify()).node === node, 'PowerShell re-entry replaced the node');
    compose('down');
    compose('up', '--detach', '--wait', '--no-build', '--pull', 'never', 'postgres');
    recovery();
    const restored = await verify();
    check(restored.node === node, 'PowerShell recovery replaced the node');
    return ids;
  }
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

async function install(context, shell) {
  const { root, env, platform } = context;
  const [web, panel, node] = await freePorts(3);
  const subnet = `10.207.${randomInt(1, 255)}`;
  Object.assign(env, {
    SIMULSYS_HTTP_PORT: String(web), SIMULSYS_PANEL_OPS_PORT: String(panel), SIMULSYS_NODE_OPS_PORT: String(node),
    SIMULSYS_SUBNET: `${subnet}.0/24`, SIMULSYS_PANEL_PRIVATE_IP: `${subnet}.10`,
  });
  const docker = (...args) => command(root, env, 'docker', args);
  const config = join(root, `config-${shell}`);
  const installer = shell === 'pwsh' ? ['-NoProfile', '-NonInteractive', '-File', './init.ps1', '-ConfigDir'] :
    ['init.sh', '--config-dir'];
  const init = (...args) => runInstaller(root, env, shell, [...installer, config, ...args], config);
  const volumeNames = (...args) => docker('volume', 'ls', '-q', ...args).split('\n').filter(Boolean);
  const before = volumeNames();
  const snapshot = () => before.length ? docker('volume', 'inspect', '--format', '{{.Name}} {{.CreatedAt}}', ...before) : '';
  const previous = snapshot();
  // Generate the identity first so even a partially failed startup has an unambiguous cleanup boundary.
  init(shell === 'pwsh' ? '-ConfigOnly' : '--config-only');
  const project = readFileSync(join(config, 'deployment.id'), 'utf8').trim();
  check(/^simulsys-[a-f0-9]{24}$/.test(project), 'Invalid generated project identity');
  const filter = `label=com.docker.compose.project=${project}`;
  check(!before.some(v => v.startsWith(`${project}_`)) && !docker('ps', '-aq', '--filter', filter) &&
    !docker('network', 'ls', '-q', '--filter', filter), 'Refusing to reuse existing deployment resources');
  const file = join(config, 'deployment.env');
  check((statSync(file).mode & 0o077) === 0, 'Readable deployment secrets');
  const settings = readFileSync(file, 'utf8');
  const admin = settings.match(/^SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD='([^']+)'$/m)?.[1];
  check(admin, 'Missing generated admin password');
  const compose = (...args) => command(root, { ...env, SIMULSYS_CONFIG_DIR: config }, 'docker',
    ['compose', '--env-file', file, '--project-name', project, '-f', 'standalone/compose.yaml', ...args]);
  function restoreSettings() {
    const backup = join(root, 'saved-settings');
    renameSync(file, backup);
    const result = spawnSync(shell, [...installer, config], { cwd: root, env, encoding: 'utf8', timeout: 30_000 });
    renameSync(backup, file);
    check(result.status === 1 && /restore.*deployment\.env/i.test(result.stderr),
      'PowerShell did not require recovery of missing deployment settings');
    init();
  }
  let ids;
  try {
    init();
    ids = await exercise(context, docker, compose, { 2077: web, 2079: panel, 2080: node }, admin, init,
      shell === 'pwsh' ? restoreSettings : null);
    check(readFileSync(file, 'utf8') === settings && readFileSync(join(config, 'deployment.id'), 'utf8').trim() === project,
      `${shell}: restart changed credentials or deployment identity`);
  } finally {
    compose('down');
    const owned = volumeNames('--filter', filter);
    check(owned.every(v => v.startsWith(`${project}_`) && !before.includes(v)), 'Refusing to remove unowned volumes');
    if (owned.length) docker('volume', 'rm', ...owned);
    check(!volumeNames().some(v => v.startsWith(`${project}_`)) && previous === snapshot(), 'Unexpected volume change');
  }
  if (shell === 'pwsh') return ids;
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
      ...(options.inspect ? {} : { ...await install(context, 'sh'), powerShellRecovery: await install(context, 'pwsh') }),
    };
  });
  console.log(JSON.stringify(report));
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
