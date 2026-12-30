#!/usr/bin/env node
import { execFileSync } from 'node:child_process';
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { roles } from './manifest.mjs';

const [stage, ...extra] = process.argv.slice(2);
if (!stage || extra.length) throw new Error('usage: node compose.mjs stageDir');

// Compose expands the source anchors, not the builder's environment or paths.
// Discard all generated project/resource names: only deployment.env owns those.
const root = resolve(import.meta.dirname, '../..');
const source = JSON.parse(execFileSync('docker', ['compose', '-f', 'docker-compose.yml', '--profile', '*',
  'config', '--no-interpolate', '--no-path-resolution', '--format', 'json'], { cwd: root }));
const required = key => '${' + key + ':?run init with the original configuration directory}';

function service(name) {
  const result = structuredClone(source.services[name]);
  delete result.build;
  result.image = `@@IMAGE:${name}@@`;
  result.pull_policy = '@@PULL_POLICY@@';
  return result;
}

function panelServices(role, remote) {
  const postgres = service('postgres');
  const panel = service('panel');
  postgres.environment.POSTGRES_PASSWORD = required('POSTGRES_PASSWORD');
  const env = panel.environment;
  env.SIMULSYS_DATABASE_URL = 'postgres://${POSTGRES_USER:-simulsys}:' + postgres.environment.POSTGRES_PASSWORD +
    '@postgres:5432/${POSTGRES_DB:-simulsys}?sslmode=disable';
  for (const key of ['SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD', 'SIMULSYS_DATA_TOKEN_SECRET',
    'SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN', 'INTERNAL_DATA_BASE_URL']) env[key] = required(key);
  if (role === 'panel') {
    delete env.SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN;
    panel.networks.simulsys_net = null;
    env.TRUSTED_PROXIES = '${TRUSTED_PROXIES:-127.0.0.1}';
  }
  const web = service('caddy');
  web.volumes[0] = bind('./Caddyfile', '/etc/caddy/Caddyfile');
  const services = { postgres, panel, 'caddy-web': web };
  if (remote) services.caddy = dataProxy(panel);
  return services;
}

function judgeServices(role, remote) {
  const node = service('judge-node');
  node.environment.SIMULSYS_PANEL_ADDR = required('SIMULSYS_PANEL_ADDR');
  node.environment.SIMULSYS_ENROLLMENT_TOKEN = required('SIMULSYS_ENROLLMENT_TOKEN');
  if (role === 'node') {
    delete node.depends_on.panel;
    node.environment.SIMULSYS_NODE_NAME = '${SIMULSYS_NODE_NAME:-${COMPOSE_PROJECT_NAME}}';
    delete node.environment.SIMULSYS_NODE_BLOBS_DIR;
    delete node.environment.SIMULSYS_NODE_DATA_DIR;
    delete node.environment.SIMULSYS_NODE_STAGING_DIR;
    node.volumes = node.volumes.filter(m => m.source !== 'simulsys_storage');
  }
  if (remote) trustPanel(node);
  return { 'go-judge': service('go-judge'), 'judge-node': node };
}

function bind(source, target) {
  return { type: 'bind', source, target, read_only: true, bind: { create_host_path: false } };
}

function certificate(name) {
  return bind(`${required('SIMULSYS_CONFIG_DIR')}/${required('SIMULSYS_TLS_DIR')}/${name}`, `/etc/simulsys/${name}`);
}

function remotePort(target, port) {
  return { host_ip: required('SIMULSYS_REMOTE_BIND'), target, published: required(port), protocol: 'tcp' };
}

function dataProxy(panel) {
  const cert = certificate('server.crt');
  const key = certificate('server.key');
  panel.volumes.push(cert, key);
  panel.ports.push(remotePort(2078, 'SIMULSYS_CONTROL_PORT'));
  delete panel.environment.SIMULSYS_CONTROL_INSECURE_PRIVATE_CIDRS;
  Object.assign(panel.environment, {
    SIMULSYS_CONTROL_ADDR: ':2078',
    SIMULSYS_LOCAL_INSECURE_TRANSPORT: 'false',
    SIMULSYS_CONTROL_TLS_CERT_FILE: cert.target,
    SIMULSYS_CONTROL_TLS_KEY_FILE: key.target,
  });
  const caddy = service('caddy');
  delete caddy.profiles;
  caddy.environment = { SIMULSYS_TLS_SERVER_NAME: required('SIMULSYS_TLS_SERVER_NAME') };
  caddy.ports = [remotePort(2081, 'SIMULSYS_DATA_PORT')];
  caddy.volumes = [bind('./Caddyfile.data', '/etc/caddy/Caddyfile'), cert, key];
  return caddy;
}

function trustPanel(node) {
  const ca = certificate('ca.crt');
  node.volumes.push(ca);
  delete node.environment.SIMULSYS_ALLOWED_INSECURE_PRIVATE_CIDRS;
  Object.assign(node.environment, {
    SIMULSYS_LOCAL_INSECURE_TRANSPORT: 'false',
    SIMULSYS_TLS_SERVER_NAME: required('SIMULSYS_TLS_SERVER_NAME'),
    SIMULSYS_TLS_CA_FILE: ca.target,
    // Go's default HTTPS client reads both the root file and root directories.
    SSL_CERT_FILE: ca.target,
    SSL_CERT_DIR: '/etc/simulsys',
  });
}

function clientAuthentication(services) {
  function mount(service, key, name) {
    const source = `${required('SIMULSYS_CONFIG_DIR')}/${required('SIMULSYS_MTLS_DIR')}/${name}`;
    const file = bind(source, `/etc/simulsys-client/${name}`);
    service.volumes.push(file);
    service.environment[key] = file.target;
  }
  if (services.panel) mount(services.panel, 'SIMULSYS_CONTROL_TLS_CLIENT_CA_FILE', 'client-ca.crt');
  const node = services['judge-node'];
  if (node) {
    mount(node, 'SIMULSYS_TLS_CERT_FILE', 'client.crt');
    mount(node, 'SIMULSYS_TLS_KEY_FILE', 'client.key');
  }
}

function generate(role, dir, mode) {
  const { panel, judge, remote } = roles[role];
  const expanded = mode !== undefined;
  const services = {};
  if (panel) Object.assign(services, panelServices(role, expanded || remote));
  if (judge) Object.assign(services, judgeServices(role, expanded || remote));
  if (mode === 'mtls') clientAuthentication(services);
  const volumes = {};
  for (const service of Object.values(services)) {
    for (const mount of service.volumes ?? []) {
      if (mount.type === 'volume') volumes[mount.source] = {};
    }
  }
  const { driver, ipam } = source.networks.simulsys_net;
  const network = role === 'standalone' ? { driver, ipam } : { driver };
  const model = { services, networks: { simulsys_net: network }, volumes };
  const file = expanded ? `compose.${mode}.yaml` : 'compose.yaml';
  writeFileSync(join(dir, file), JSON.stringify(model, null, 2) + '\n');
}

mkdirSync(stage, { recursive: true });
copyFileSync(join(root, 'docs/distribution.md'), join(stage, 'README.md'));
for (const name of ['LICENSE', 'THIRD-PARTY-NOTICES.md']) copyFileSync(join(root, name), join(stage, name));
copyFileSync(join(import.meta.dirname, 'init.ps1'), join(stage, 'init.ps1'));
// The stage must also be runnable before packaging on a CRLF checkout.
writeFileSync(join(stage, 'init.sh'), readFileSync(join(import.meta.dirname, 'init.sh'), 'utf8').replaceAll('\r\n', '\n'));

for (const role of Object.keys(roles)) {
  const dir = join(stage, role);
  mkdirSync(dir, { recursive: true });
  generate(role, dir);
  if (role === 'standalone') generate(role, dir, 'remote');
  generate(role, dir, 'mtls');
  const example = ['# Optional overrides only. Keep generated deployment.env unchanged.'];
  if (role !== 'node') {
    for (const file of ['Caddyfile', 'Caddyfile.data']) copyFileSync(join(root, 'docker/caddy', file), join(dir, file));
    example.push('SIMULSYS_HTTP_BIND=127.0.0.1', 'SIMULSYS_HTTP_PORT=2077', 'SIMULSYS_PANEL_OPS_PORT=2079',
      '# Optional Compose profile: tls (Web HTTPS, separate from the Judge Node data service)',
      'SIMULSYS_TLS_BIND=127.0.0.1', 'SIMULSYS_TLS_DOMAIN=localhost', 'SIMULSYS_TLS_HTTP_PORT=80',
      'SIMULSYS_TLS_HTTPS_PORT=443', '# PUBLIC_BASE_URL=https://exam.example.org');
  }
  if (role !== 'panel') example.push('SIMULSYS_NODE_OPS_PORT=2080', '# SIMULSYS_NODE_NAME=judge-1',
    '# SIMULSYS_EXTRA_PLUGINS=school.example,school.another');
  if (role === 'standalone') example.push('SIMULSYS_SUBNET=172.30.0.0/24', 'SIMULSYS_PANEL_PRIVATE_IP=172.30.0.10');
  writeFileSync(join(dir, '.env.example'), example.join('\n') + '\n');
}
