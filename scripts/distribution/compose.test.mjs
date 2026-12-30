import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';

const cli = join(import.meta.dirname, 'compose.mjs');
const project = 'simulsys-9876abcd';
const standalone = {
  COMPOSE_PROJECT_NAME: project,
  POSTGRES_PASSWORD: 'private-db',
  SIMULSYS_DATA_TOKEN_SECRET: 'private-data',
  SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD: "'not expanded # admin'",
  SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN: 'first-registration',
  SIMULSYS_ENROLLMENT_TOKEN: 'node-registration',
  SIMULSYS_PANEL_ADDR: 'panel:2078',
  INTERNAL_DATA_BASE_URL: 'http://panel:2077',
};

function stage(t) {
  const root = mkdtempSync(join(tmpdir(), 'deployment bundle '));
  t.after(() => rmSync(root, { recursive: true }));
  execFileSync(process.execPath, [cli, root], { cwd: root });
  return root;
}

function config(root, role, settings, { expanded, online, tls, missing } = {}) {
  const file = join(root, role, settings.SIMULSYS_MTLS_DIR ? 'compose.mtls.yaml' : expanded ? 'compose.remote.yaml' : 'compose.yaml');
  const image = online ? 'registry.example.org/$1:v1@sha256:' + 'a'.repeat(64) : 'offline/$1:v1';
  const installed = readFileSync(file, 'utf8').replaceAll(/@@IMAGE:([a-z-]+)@@/g, image)
    .replaceAll('@@PULL_POLICY@@', online ? 'missing' : 'never');
  writeFileSync(join(root, role, 'installed.yaml'), installed);
  writeFileSync(join(root, 'deployment.env'), Object.entries(settings)
    .filter(([key]) => key !== missing).map(([key, value]) => `${key}=${value}\n`).join(''));
  const env = Object.fromEntries(Object.entries(process.env)
    .filter(([key]) => !/^(COMPOSE_|SIMULSYS_|POSTGRES_|INTERNAL_DATA_BASE_URL)/i.test(key)));
  env.SIMULSYS_CONFIG_DIR = root;
  const result = spawnSync('docker', ['compose', '--env-file', 'deployment.env', '-f', `${role}/installed.yaml`,
    ...tls ? ['--profile', 'tls'] : [], 'config', '--format', 'json'], { cwd: root, env, encoding: 'utf8' });
  if (missing) {
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, new RegExp(missing));
    return;
  }
  assert.equal(result.status, 0, result.stderr);
  const model = JSON.parse(result.stdout);
  assert.equal(model.name, project);
  for (const service of Object.values(model.services)) {
    assert.equal(service.build, undefined);
    assert.equal(service.pull_policy, online ? 'missing' : 'never');
    assert.match(service.image, online ? /@sha256:[a-f0-9]{64}$/ : /^offline\//);
    assert.ok(!service.privileged);
    assert.ok(!service.volumes?.some(m => m.source.includes('docker.sock') || m.target.includes('bundled-plugins')));
  }
  return model;
}

test('offline Standalone is loopback-only, shares read-only inputs and keeps a private sandbox', (t) => {
  const root = stage(t);
  const { services } = config(root, 'standalone', standalone);
  assert.deepEqual(Object.keys(services).sort(), ['go-judge', 'judge-node', 'panel', 'postgres']);
  const { panel, postgres, 'judge-node': node, 'go-judge': sandbox } = services;
  assert.equal(postgres.ports, undefined);
  assert.equal(sandbox.ports, undefined);
  assert.equal(sandbox.cgroup, 'private');
  assert.equal(panel.user, '10001:10001');
  assert.equal(node.user, '10001:10001');
  assert.deepEqual([...panel.ports, ...node.ports].map(p => [p.host_ip, p.target]),
    [['127.0.0.1', 2077], ['127.0.0.1', 2079], ['127.0.0.1', 2080]]);
  assert.equal(panel.environment.SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD, 'not expanded # admin');
  assert.equal(panel.environment.SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN, 'first-registration');
  assert.equal(node.environment.SIMULSYS_ENROLLMENT_TOKEN, 'node-registration');
  const storage = panel.volumes.find(m => m.target === panel.environment.SIMULSYS_STORAGE_DIR);
  const shared = node.volumes.filter(m => m.source === storage.source);
  assert.deepEqual(shared.map(m => [m.volume.subpath, !!m.read_only]),
    [['blobs', true], ['datasets', true], ['staging', false]]);
  for (const missing of ['POSTGRES_PASSWORD', 'SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD', 'SIMULSYS_DATA_TOKEN_SECRET',
    'SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN', 'SIMULSYS_ENROLLMENT_TOKEN']) {
    config(root, 'standalone', standalone, { missing });
  }
});

const remote = {
  ...standalone,
  SIMULSYS_TLS_DIR: 'tls-123',
  SIMULSYS_TLS_SERVER_NAME: 'school.example.org',
  SIMULSYS_REMOTE_BIND: '10.42.0.9',
  SIMULSYS_CONTROL_PORT: '23078',
  SIMULSYS_DATA_PORT: '23081',
  INTERNAL_DATA_BASE_URL: 'https://school.example.org:23081',
};

function tlsFiles(service) {
  const mounts = service.volumes.filter(m => m.type === 'bind' && m.target !== '/etc/caddy/Caddyfile');
  for (const mount of mounts) {
    assert.equal(mount.read_only, true);
    assert.ok(!mount.bind?.create_host_path);
    assert.ok(mount.source.replaceAll('\\', '/').endsWith('/tls-123/' + mount.target.split('/').at(-1)));
  }
  return mounts.map(m => m.target).sort();
}

function checkPanel({ panel, caddy }) {
  const env = panel.environment;
  assert.equal(env.SIMULSYS_LOCAL_INSECURE_TRANSPORT, 'false');
  assert.deepEqual(tlsFiles(panel), ['/etc/simulsys/server.crt', '/etc/simulsys/server.key']);
  assert.deepEqual(tlsFiles(caddy), [env.SIMULSYS_CONTROL_TLS_CERT_FILE, env.SIMULSYS_CONTROL_TLS_KEY_FILE]);
  assert.equal(env.INTERNAL_DATA_BASE_URL, 'https://school.example.org:23081');
  assert.deepEqual([...panel.ports, ...caddy.ports].filter(p => p.host_ip !== '127.0.0.1')
    .map(p => [p.host_ip, p.published, p.target]), [['10.42.0.9', '23078', 2078], ['10.42.0.9', '23081', 2081]]);
  assert.deepEqual(Object.keys(caddy.environment ?? {}), ['SIMULSYS_TLS_SERVER_NAME']);
}

function checkNode(node, address) {
  const env = node.environment;
  assert.equal(env.SIMULSYS_PANEL_ADDR, address);
  assert.equal(env.SIMULSYS_LOCAL_INSECURE_TRANSPORT, 'false');
  assert.equal(env.SIMULSYS_TLS_SERVER_NAME, 'school.example.org');
  assert.deepEqual(tlsFiles(node), ['/etc/simulsys/ca.crt']);
  assert.equal(env.SIMULSYS_TLS_CA_FILE, '/etc/simulsys/ca.crt');
  assert.equal(env.SSL_CERT_FILE, env.SIMULSYS_TLS_CA_FILE);
}

test('mTLS exposes only the required control-plane identity to each service', t => {
  const root = stage(t);
  for (const role of ['standalone', 'panel', 'node']) {
    const { services } = config(root, role, { ...remote, SIMULSYS_MTLS_DIR: 'mtls-456' });
    for (const [name, service] of Object.entries(services)) {
      const certs = name === 'panel' ? { SIMULSYS_CONTROL_TLS_CLIENT_CA_FILE: 'client-ca.crt' } :
        name === 'judge-node' ? { SIMULSYS_TLS_CERT_FILE: 'client.crt', SIMULSYS_TLS_KEY_FILE: 'client.key' } : {};
      const mounts = (service.volumes ?? []).filter(m => m.source.includes('mtls-456'));
      assert.equal(mounts.length, Object.keys(certs).length);
      for (const [key, file] of Object.entries(certs)) {
        const mount = mounts.find(m => m.target === service.environment[key]);
        assert.ok(mount?.read_only && !mount.bind?.create_host_path);
        assert.ok(mount.source.replaceAll('\\', '/').endsWith(`/mtls-456/${file}`));
      }
    }
  }
});

test('enabling remote access preserves Standalone volumes and switches both transports to TLS', (t) => {
  const root = stage(t);
  const local = config(root, 'standalone', standalone, { online: true });
  const expanded = config(root, 'standalone', remote, { online: true, expanded: true });
  checkPanel(expanded.services);
  checkNode(expanded.services['judge-node'], 'panel:2078');
  assert.equal(expanded.services['caddy-web'], undefined);
  assert.deepEqual(expanded.volumes, local.volumes);
  assert.deepEqual(expanded.networks, local.networks);
  for (const name of ['panel', 'postgres', 'judge-node']) {
    assert.deepEqual(expanded.services[name].volumes.filter(m => m.type === 'volume'), local.services[name].volumes);
  }
});

test('Panel and Node run independently; Web HTTPS is optional and separate from node data', (t) => {
  const root = stage(t);
  const panelEnv = { ...remote };
  delete panelEnv.SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN;
  delete panelEnv.SIMULSYS_ENROLLMENT_TOKEN;
  const { services } = config(root, 'panel', panelEnv);
  assert.deepEqual(Object.keys(services).sort(), ['caddy', 'panel', 'postgres']);
  assert.equal(services.panel.environment.SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN, undefined);
  checkPanel(services);
  for (const role of ['standalone', 'panel']) {
    const env = role === 'standalone' ? standalone : panelEnv;
    const { services } = config(root, role, { ...env, SIMULSYS_TLS_DOMAIN: 'exam.example.org' }, { tls: true });
    const web = services['caddy-web'];
    assert.deepEqual(web.environment, { SIMULSYS_TLS_DOMAIN: 'exam.example.org' });
    assert.deepEqual(web.ports.map(p => p.target), [80, 443, 443]);
    assert.ok(web.ports.every(p => p.host_ip === '127.0.0.1'));
    assert.deepEqual(tlsFiles(web), []);
    if (role === 'panel') checkPanel(services);
  }
  const address = 'school.example.org:23078';
  const model = config(root, 'node', {
    COMPOSE_PROJECT_NAME: project,
    SIMULSYS_PANEL_ADDR: address,
    SIMULSYS_TLS_DIR: remote.SIMULSYS_TLS_DIR,
    SIMULSYS_TLS_SERVER_NAME: remote.SIMULSYS_TLS_SERVER_NAME,
    SIMULSYS_ENROLLMENT_TOKEN: 'fresh-registration',
    SIMULSYS_EXTRA_PLUGINS: 'school.example,school.another',
  });
  assert.deepEqual(Object.keys(model.services).sort(), ['go-judge', 'judge-node']);
  const node = model.services['judge-node'];
  checkNode(node, address);
  assert.deepEqual(Object.keys(node.depends_on), ['go-judge']);
  assert.equal(node.environment.SIMULSYS_ENABLED_PLUGINS,
    'builtin.objective,builtin.subjective,plugin.oi_coding,school.example,school.another');
  assert.deepEqual(Object.keys(model.volumes).sort(), ['simulsys_node_work', 'simulsys_plugins']);
  assert.equal(node.environment.SIMULSYS_NODE_BLOBS_DIR, undefined);
  assert.equal(node.environment.SIMULSYS_NODE_DATA_DIR, undefined);
  assert.equal(node.environment.SIMULSYS_NODE_STAGING_DIR, undefined);
  assert.equal(model.networks.simulsys_net.ipam?.config?.[0]?.subnet, undefined);
});
