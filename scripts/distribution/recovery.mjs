// Run the packaged operator commands against disposable local services, never an installation.
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { randomBytes, randomInt } from 'node:crypto';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import test from 'node:test';

const root = resolve(import.meta.dirname, '../..');
const env = Object.fromEntries(Object.entries(process.env).filter(([key]) =>
  !/^(COMPOSE_|POSTGRES_|SIMULSYS_|DOCKER_HOST|DOCKER_CONTEXT|DOCKER_DEFAULT_PLATFORM|PUBLIC_BASE_URL|TRUSTED_PROXIES|INTERNAL_DATA_BASE_URL|MSYS_NO_PATHCONV|BASH_ENV|cfg$|snap$|mode$)/i.test(key)));
// Git sh must translate host paths like /tmp/... for docker.exe, but not container paths.
if (process.platform === 'win32') env.MSYS2_ARG_CONV_EXCL = '/snapshot;type=volume,;cd /snapshot';

function stage(t) {
  const cwd = mkdtempSync(join(tmpdir(), 'simulsys-recovery-'));
  const cleanup = [];
  t.after(() => {
    for (const down of cleanup) down();
    rmSync(cwd, { recursive: true });
  });
  const exec = (command, ...args) => execFileSync(command, args, { cwd, env, encoding: 'utf8', stdio: 'pipe' }).trim();
  assert.match(exec('docker', 'context', 'inspect', '--format', '{{.Endpoints.docker.Host}}'), /^(unix:\/\/\/|npipe:\/\/\/\/\.\/pipe\/)/);
  exec(process.execPath, join(import.meta.dirname, 'compose.mjs'), cwd);
  for (const file of ['LICENSE', 'THIRD-PARTY-NOTICES.md']) {
    assert.ok(readFileSync(join(cwd, file)).equals(readFileSync(join(root, file))), `missing packaged ${file}`);
  }
  const guide = readFileSync(join(cwd, 'README.md'), 'utf8').replaceAll('\r\n', '\n');
  const commands = title => {
    const section = guide.split(`\n### ${title}\n`)[1];
    const code = section?.split(/\n##+ /)[0].match(/```sh\n([\s\S]*?)\n```/);
    assert.ok(code, `Missing executable guide: ${title}`);
    return code[1];
  };
  const shell = commands('选择部署');
  const backup = commands('冷备份');
  const restore = commands('恢复到空环境');
  const run = (code, values = {}) => spawnSync('sh', ['-ec', code], { cwd, encoding: 'utf8', env: { ...env, ...values } });
  const ok = result => {
    assert.ifError(result.error);
    assert.equal(result.status, 0, result.stderr);
    return result.stdout.trim();
  };
  return { cwd, exec, shell, backup, restore, run, ok, cleanup };
}

async function admin(url, password) {
  const login = await fetch(`${url}/api/v1/auth/login`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username: 'admin', password }),
  });
  assert.equal(login.status, 200);
  const cookies = login.headers.getSetCookie().map(value => value.split(';')[0]);
  const csrf = cookies.find(value => value.startsWith('simulsys_csrf='))?.split('=')[1] ?? (await login.json()).csrf_token;
  return async (id, draining) => {
    const res = await fetch(`${url}/api/v1/admin/nodes${id ? `/${id}/drain` : ''}`, {
      headers: { Cookie: cookies.join('; '), 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
      ...(id && { method: 'POST', body: JSON.stringify({ draining }) }),
    });
    assert.equal(res.status, 200);
    const result = await res.json();
    if (id) return result.node;
    assert.equal(result.nodes.length, 1);
    return result.nodes[0];
  };
}

test('packaged restore rejects an extra unverified archive before extracting secrets', t => {
  const { cwd, shell, restore, run, exec } = stage(t);
  const snap = join(cwd, 'snapshot');
  mkdirSync(snap);
  for (const file of ['helper', 'compose.sha256', 'config.tar']) writeFileSync(join(snap, file), randomBytes(32));
  exec('sh', '-ec', 'cd snapshot && sha256sum helper compose.sha256 *.tar > SHA256SUMS');
  writeFileSync(join(snap, 'simulsys_plugins.tar'), randomBytes(32));
  const result = run(`${shell}\n${restore}`);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /snapshot checksum mismatch/);
  assert.throws(() => readFileSync(join(cwd, 'config')), { code: 'ENOENT' });
});

test('drain, cold backup, isolated recovery, refusal on collision and on schema drift', async t => {
  const { cwd, exec, shell, backup, restore, run, ok, cleanup } = stage(t);
  const cfg = join(cwd, 'config');
  mkdirSync(cfg);
  execFileSync('go', ['run', './cmd/simulsys-deploy', 'init', '--role', 'standalone', '--dir', cfg,
    '--version', 'v0.0.0-alpha.0'], { cwd: root, env: { ...env, GOPROXY: 'off' } });
  const id = readFileSync(join(cfg, 'deployment.id'), 'utf8').trim();
  assert.match(id, /^simulsys-[0-9a-f]{24}$/);
  const file = join(cwd, 'standalone', 'compose.yaml');
  const model = JSON.parse(readFileSync(file, 'utf8'));
  // Use locally built images, never tag, pull or publish. Docker chooses the loopback ports.
  for (const [name, service] of Object.entries(model.services)) {
    service.image = { postgres: 'postgres:16-alpine', 'caddy-web': 'caddy:2-alpine' }[name] ?? `simulsys-${name}`;
    service.pull_policy = 'never';
    service.healthcheck.interval = '1s';
    service.healthcheck.start_period = '1s';
    if (service.ports) service.ports = service.ports.map(port => typeof port === 'string'
      ? `127.0.0.1::${port.split(':').at(-1)}` : { ...port, host_ip: '127.0.0.1', published: '0' });
  }
  const subnet = `10.${randomInt(1, 255)}.${randomInt(1, 255)}`;
  env.SIMULSYS_SUBNET = `${subnet}.0/24`;
  env.SIMULSYS_PANEL_PRIVATE_IP = `${subnet}.10`;
  writeFileSync(file, JSON.stringify(model));
  const drill = `${id}-drill`;
  const dc = (project, ...args) => exec('docker', 'compose', '--env-file',
    join(cwd, project === drill && args[0] !== 'down' ? 'trial' : 'config', 'deployment.env'), '-p', project, '-f', file, ...args);
  for (const project of [id, drill]) {
    assert.equal(exec('docker', 'volume', 'ls', '-q', '--filter', `name=^${project}_`), '');
    assert.equal(exec('docker', 'ps', '-aq', '--filter', `label=com.docker.compose.project=${project}`), '');
    cleanup.push(() => dc(project, 'down', '-v', '-t', '3'));
  }
  // Exercise installations whose plugin volume already contains an older bundled package.
  const plugins = `${id}_simulsys_plugins`;
  exec('docker', 'volume', 'create', '--label', `com.docker.compose.project=${id}`, '--label',
    'com.docker.compose.volume=simulsys_plugins', plugins);
  exec('docker', 'run', '--rm', '--pull', 'never', '--network', 'none', '--user', '0', '--mount',
    `type=volume,src=${plugins},dst=/snapshot`, '--entrypoint', 'cp', 'simulsys-judge-node', '-a', '/opt/simulsys/bundled-plugins/.', '/snapshot/');
  const up = (project, ...services) => dc(project, 'up', '-d', '--pull', 'never', '--no-build', '--wait', '--wait-timeout', '45', ...services);
  const password = readFileSync(join(cfg, 'deployment.env'), 'utf8').match(/^SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD='?([\w-]+)/m)[1];
  const login = project => admin(`http://${dc(project, 'port', 'panel', '2077')}`, password);
  up(id);
  writeFileSync(join(cfg, 'deployment.started'), `${id}\n`);
  const original = await login(id);
  const node = await original();
  assert.ok(node.online);
  assert.ok((await original(node.id, true)).draining);
  assert.equal((await original()).active_lease_count, 0);
  // Mark independent operator-owned data and check its bytes after recovery.
  const marker = randomBytes(24).toString('hex');
  const checkFiles = (project, operation) => exec('docker', 'run', '--rm', '--pull', 'never', '--network', 'none', '--user', '0',
    ...['storage', 'plugins', 'node_work'].flatMap(key => ['--mount', `type=volume,src=${project}_simulsys_${key},dst=/${key}`]),
    '--entrypoint', 'sh', 'simulsys-panel', '-ec', operation);
  checkFiles(id, `printf ${marker} > /storage/blobs/drill; printf ${marker} > /plugins/.drill`);
  const identity = 'sha256sum /node_work/node_credential.json';
  const credential = checkFiles(id, identity);
  ok(run(`${shell}\n${backup}`));
  assert.equal(dc(id, 'ps', '-q'), '');
  const dest = { cfg: 'recovered' };
  const collision = run(`${shell}\n${restore}`, dest);
  assert.notEqual(collision.status, 0);
  assert.match(collision.stderr, /existing volumes/i);
  ok(run(`${shell}\n${restore}`, { cfg: 'trial', mode: 'drill' }));
  for (const name of ['deployment.id', 'deployment.env', 'deployment.started']) {
    assert.ok(readFileSync(join(cwd, 'trial', name)).equals(readFileSync(join(cfg, name))), `lost ${name}`);
  }
  assert.equal(checkFiles(drill, 'cat /storage/blobs/drill /plugins/.drill'), marker + marker);
  assert.ok(checkFiles(drill, identity) === credential, 'node credential changed');
  // Release only the stopped fixture network. Its volumes must remain untouched.
  dc(id, 'down');
  up(drill, 'panel');
  const recovered = await login(drill);
  assert.equal((await recovered()).id, node.id);
  await recovered(node.id, false);
  up(drill);
  const connected = await recovered();
  assert.ok(connected.online && connected.id === node.id && !connected.draining);
  dc(drill, 'stop', 'judge-node', 'panel');
  const sql = query => dc(drill, 'exec', '-T', 'postgres', 'psql', '-XAt', '-U', 'simulsys', '-v', 'ON_ERROR_STOP=1', '-c', query);
  sql(`CREATE TABLE drill_drift AS SELECT '${marker}'::text AS value`);
  const result = run(`${shell}\nselect_project\ndc run --no-deps --pull never --rm -T panel migrate`, { cfg: 'trial', mode: 'drill' });
  assert.notEqual(result.status, 0);
  assert.match(result.stdout + result.stderr, /database baseline mismatch/);
  assert.equal(sql('SELECT value FROM drill_drift'), marker);
  assert.ok(checkFiles(id, identity) === credential, 'source changed');
});
