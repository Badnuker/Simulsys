import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { chmodSync, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { after, before } from 'node:test';

const hosts = [['sh', './init.sh']];
if (process.platform === 'win32') {
  for (const shell of ['powershell', 'pwsh']) {
    hosts.push([shell, '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', './init.ps1']);
  }
}
const staging = mkdtempSync(join(tmpdir(), 'stage installers '));
let engineArch;
const occupied = createServer();
after(() => occupied.close());
before(async () => {
  execFileSync(process.execPath, [join(import.meta.dirname, 'compose.mjs'), staging]);
  const arch = execFileSync('docker', ['info', '--format', '{{.Architecture}}'], { encoding: 'utf8' }).trim();
  engineArch = ['aarch64', 'arm64'].includes(arch) ? 'arm64' : 'amd64';
  // A developer may already have the default Compose stack running. Allocate
  // distinct ports together, keeping just the deliberate collision open.
  occupied.listen(0, '127.0.0.1');
  await once(occupied, 'listening');
  const ports = ['SIMULSYS_HTTP_PORT', 'SIMULSYS_PANEL_OPS_PORT', 'SIMULSYS_NODE_OPS_PORT'];
  const listeners = ports.map(() => createServer().listen(0, '127.0.0.1'));
  try {
    await Promise.all(listeners.map(server => once(server, 'listening')));
    ports.forEach((key, i) => { cleanEnv[key] = String(listeners[i].address().port); });
  } finally {
    for (const server of listeners) server.close();
  }
});
after(() => rmSync(staging, { recursive: true }));

const sentinel = 'private-value-must-not-appear';
const cleanEnv = Object.fromEntries(Object.entries(process.env)
  .filter(([key]) => !/^(COMPOSE_|SIMULSYS_|POSTGRES_|INTERNAL_DATA_BASE_URL)/i.test(key)));

function bundle(t, [shell, ...args]) {
  const root = mkdtempSync(join(tmpdir(), 'bundle with spaces '));
  t.after(() => rmSync(root, { recursive: true }));
  cpSync(staging, root, { recursive: true });
  function reject(message, options = [], env = {}) {
    const result = spawnSync(shell, [...args, ...options], {
      cwd: root, env: { ...cleanEnv, ...env }, input: sentinel, encoding: 'utf8', timeout: 15000,
    });
    assert.ifError(result.error);
    const output = result.stdout + result.stderr;
    assert.notEqual(result.status, 0, output);
    assert.ok(!output.includes(sentinel), 'installer printed a secret');
    assert.match(output, message);
  }
  return { root, reject };
}

function offline(root, arch = 'amd64') {
  const version = 'v0.1.0-alpha.2';
  writeFileSync(join(root, 'release.json'), JSON.stringify({ version }));
  const hash = 'a'.repeat(64);
  const rows = ['panel', 'postgres', 'judge-node', 'go-judge', 'caddy'].map(service =>
    `linux/${arch} ${service} simulsys-offline/${service}:${version}-${arch} sha256:${hash} ${hash} sha256:${hash} sha256:${hash}\n`);
  writeFileSync(join(root, 'images.txt'), rows.join(''));
  return rows;
}

for (const host of hosts) {
  test(`${host[0]}: a shell override cannot replace the generated database password`, (t) => {
    const { root, reject } = bundle(t, host);
    reject(/POSTGRES_PASSWORD/, ['--role', 'standalone'], { POSTGRES_PASSWORD: sentinel });
    assert.equal(existsSync(join(root, 'config')), false);
  });

  test(`${host[0]}: a copied or incomplete deployment never silently reuses or resets the original identity`, (t) => {
    const { root, reject } = bundle(t, host);
    const dir = join(root, 'config');
    mkdirSync(dir);
    const id = 'simulsys-0123456789abcdef01234567';
    writeFileSync(join(dir, 'deployment.id'), `${id}\n`);
    const args = ['--config-dir', 'config', '--config-only'];
    reject(/restore.*deployment.env/i, args);
    const env = `COMPOSE_PROJECT_NAME=${id}\nSIMULSYS_ROLE=standalone\nSIMULSYS_BOOTSTRAP_ADMIN_PASSWORD='${sentinel}'\n`;
    writeFileSync(join(dir, 'deployment.env'), env);
    reject(/--config-dir/i);
    writeFileSync(join(dir, 'deployment.id'), 'simulsys-000000000000000000000000\n');
    reject(/identity conflict/i, args);
    assert.equal(readFileSync(join(dir, 'deployment.env'), 'utf8'), env);
  });

  test(`${host[0]}: client identity needs a private directory and cannot come from the shell`, t => {
    const { root, reject } = bundle(t, host);
    reject(/SIMULSYS_MTLS_DIR/, [], { SIMULSYS_MTLS_DIR: sentinel });
    reject(/--mtls-dir/i, ['--action', 'mtls']);
    mkdirSync(join(root, 'identity'));
    reject(/remote access/i, ['--mtls-dir', 'identity']);
    assert.equal(existsSync(join(root, 'config')), false);
  });

  test(`${host[0]}: reject duplicate or unsafe inventory before invoking any image`, (t) => {
    const { root, reject } = bundle(t, host);
    const rows = offline(root);
    const path = join(root, 'images.txt');
    writeFileSync(path, rows.join('') + rows[0]);
    reject(/invalid image inventory/i);
    writeFileSync(path, rows.join('').replace('simulsys-offline/panel', 'other.example/panel'));
    reject(/invalid image inventory/i);
    assert.equal(existsSync(join(root, 'config')), false);
  });

  test(`${host[0]}: fail before preparing images for a port conflict or missing Node profile`, (t) => {
    const { root, reject } = bundle(t, host);
    offline(root);
    const port = cleanEnv.SIMULSYS_PANEL_OPS_PORT;
    reject(new RegExp(`port.*${port}`, 'i'), [], { SIMULSYS_HTTP_PORT: port });
    reject(/trusted.*--profile/i, ['--role', 'node', '--token-stdin']);
    reject(/--bind/, ['--role', 'panel']);
    assert.equal(existsSync(join(root, 'config')), false);
  });

  if (host[0] !== 'sh' || process.platform === 'linux') {
    test(`${host[0]}: detect an occupied Web port before writing a new deployment`, (t) => {
      const { root, reject } = bundle(t, host);
      const port = String(occupied.address().port);
      offline(root);
      reject(new RegExp(`port ${port} .*use`, 'i'), [], { SIMULSYS_HTTP_PORT: port });
      assert.equal(existsSync(join(root, 'config')), false);
    });
  }

  test(`${host[0]}: reject an otherwise well-formed offline inventory for another platform`, (t) => {
    const { root, reject } = bundle(t, host);
    offline(root, engineArch === 'amd64' ? 'arm64' : 'amd64');
    writeFileSync(join(root, 'node-profile.json'), '{}');
    reject(/wrong architecture/i, host[0] === 'sh' ? ['--role', 'node', '--profile', 'node-profile.json']
      : ['-Role', 'node', '-Profile', 'node-profile.json']);
    assert.equal(existsSync(join(root, 'config')), false);
  });

  test(`${host[0]}: a partial first start cannot recreate missing data volumes before readiness`, (t) => {
    const { root, reject } = bundle(t, host);
    offline(root, engineArch);
    const dir = join(root, 'config');
    mkdirSync(dir);
    const id = `simulsys-${randomBytes(12).toString('hex')}`;
    const volume = `${id}_simulsys_pgdata`;
    execFileSync('docker', ['volume', 'create', '--label', `com.docker.compose.project=${id}`,
      '--label', 'com.docker.compose.volume=simulsys_pgdata', volume]);
    t.after(() => execFileSync('docker', ['volume', 'rm', volume]));
    writeFileSync(join(dir, 'deployment.id'), `${id}\n`);
    const settings = `COMPOSE_PROJECT_NAME=${id}\nSIMULSYS_ROLE=standalone\nSIMULSYS_VERSION=v0.1.0-alpha.2\n`;
    writeFileSync(join(dir, 'deployment.env'), settings);
    reject(/restore.*volume/i, ['--config-dir', 'config']);
    assert.equal(readFileSync(join(dir, 'deployment.env'), 'utf8'), settings);
  });

  test(`${host[0]}: previously started projects cannot recreate a missing credential volume`, (t) => {
    const { root, reject } = bundle(t, host);
    offline(root, engineArch);
    const dir = join(root, 'config');
    mkdirSync(dir);
    const id = `simulsys-${randomBytes(12).toString('hex')}`;
    writeFileSync(join(dir, 'deployment.id'), `${id}\n`);
    writeFileSync(join(dir, 'deployment.started'), `${id}\n`);
    writeFileSync(join(dir, 'deployment.env'), `COMPOSE_PROJECT_NAME=${id}\nSIMULSYS_ROLE=node\nSIMULSYS_VERSION=v0.1.0-alpha.2\nSIMULSYS_ENROLLMENT_TOKEN=${sentinel}\n`);
    if (process.platform === 'linux') {
      chmodSync(dir, 0o755);
      chmodSync(join(dir, 'deployment.env'), 0o644);
    }
    reject(/restore.*volume/i, ['--role', 'node', '--config-dir', 'config']);
    if (process.platform === 'linux') {
      assert.equal(statSync(dir).mode & 0o777, 0o700);
      assert.equal(statSync(join(dir, 'deployment.env')).mode & 0o777, 0o600);
    } else if (host[0] !== 'sh') {
      execFileSync('powershell', ['-NoProfile', '-NonInteractive', '-Command', `
        $ErrorActionPreference = 'Stop'
        $user = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
        foreach ($file in 'config','config/deployment.env') {
          $acl = (Get-Item $file).GetAccessControl()
          if (!$acl.AreAccessRulesProtected) { throw 'Inherited public permissions' }
          foreach ($rule in $acl.GetAccessRules($true,$true,[Security.Principal.SecurityIdentifier])) {
            if ($rule.IdentityReference.Value -notin $user,'S-1-5-18') { throw 'Non-private ACL' }
          }
        }`], { cwd: root });
    }
  });

  test(`${host[0]}: an interrupted helper requires explicit recovery without disclosing or replacing credentials`, (t) => {
    const { root, reject } = bundle(t, host);
    offline(root);
    const dir = join(root, 'config');
    mkdirSync(dir);
    mkdirSync(join(dir, '.writer'));
    const id = 'simulsys-0123456789abcdef01234567';
    const settings = `COMPOSE_PROJECT_NAME=${id}\nSIMULSYS_ROLE=standalone\nSIMULSYS_VERSION=v0.1.0-alpha.2\nSIMULSYS_BOOTSTRAP_ADMIN_PASSWORD='${sentinel}'\n`;
    writeFileSync(join(dir, 'deployment.id'), `${id}\n`);
    writeFileSync(join(dir, 'deployment.env'), settings);
    reject(/no writer.*\.writer/i, ['--action', 'check', '--config-dir', 'config']);
    assert.equal(readFileSync(join(dir, 'deployment.env'), 'utf8'), settings);
    assert.equal(existsSync(join(dir, '.writer')), true);
  });

  test(`${host[0]}: a corrupt Node archive fails before token input, ignoring absent Panel images`, (t) => {
    const { root, reject } = bundle(t, host);
    offline(root, engineArch);
    mkdirSync(join(root, 'images'));
    writeFileSync(join(root, 'images/judge-node.tar'), 'damaged');
    writeFileSync(join(root, 'node-profile.json'), '{}');
    reject(/checksum.*judge-node/i, ['--role', 'node', '--profile', 'node-profile.json', '--config-dir', 'config']);
    assert.equal(existsSync(join(root, 'config')), false);
  });
}
