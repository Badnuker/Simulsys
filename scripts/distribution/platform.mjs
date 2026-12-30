#!/usr/bin/env node
import { execFileSync, spawnSync } from 'node:child_process';
import { randomBytes, randomUUID } from 'node:crypto';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { machine, tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { parseArgs } from 'node:util';
import { requireSandboxVerdicts } from './smoke.mjs';

const targets = {
  'linux/amd64': { arch: 'x64', machine: 'x86_64', cpu: /^flags\s*:.*\blm\b/m },
  'linux/arm64': { arch: 'arm64', machine: 'aarch64', cpu: /^CPU architecture\s*:\s*8\b/m },
};

function nativeHost(platform) {
  const target = targets[platform];
  // A Buildx platforms list includes binfmt targets. Check the runner and local daemon instead.
  if (process.platform !== 'linux' || process.arch !== target.arch || machine() !== target.machine ||
      (process.env.RUNNER_ARCH && process.env.RUNNER_ARCH.toLowerCase() !== target.arch) ||
      !target.cpu.test(readFileSync('/proc/cpuinfo', 'utf8'))) {
    throw new Error(`qualification requires native ${platform}; emulation is not supported`);
  }
  delete process.env.DOCKER_CONTEXT;
  delete process.env.DOCKER_DEFAULT_PLATFORM;
  process.env.DOCKER_HOST = 'unix:///var/run/docker.sock';
  const engine = execFileSync('docker', ['info', '--format', '{{.OSType}}/{{.Architecture}} {{.CgroupVersion}}'],
    { encoding: 'utf8', timeout: 30_000 }).trim();
  if (engine !== `linux/${target.machine} 2` && engine !== `${platform} 2`) {
    throw new Error(`qualification requires native ${platform} Docker with cgroup v2; got ${engine}`);
  }
  return { machine: target.machine, engine };
}

const root = resolve(import.meta.dirname, '../..');

function docker(...args) {
  return execFileSync('docker', args, { encoding: 'utf8', timeout: 30_000 }).trim();
}

function inspectImage(ref, platform) {
  const [image] = JSON.parse(docker('image', 'inspect', '--', ref));
  if (`${image.Os}/${image.Architecture}` !== platform) throw new Error(`${ref} is not ${platform}`);
  return { ref, id: image.Id, bytes: image.Size, layers: image.RootFS.Layers.length };
}

async function waitForPort(id, port, check) {
  for (let i = 0; i < 60; i++) {
    const status = docker('inspect', '-f', '{{.State.Status}}', id);
    if (status !== 'running') throw new Error(`${id} ${status} before readiness`);
    const { status: ready } = spawnSync('docker', ['exec', id, ...check], { timeout: 5000, stdio: 'ignore' });
    if (ready === 0) {
      const ports = JSON.parse(docker('inspect', '-f', '{{json .NetworkSettings.Ports}}', id));
      const bindings = ports[`${port}/tcp`];
      if (bindings?.length !== 1 || bindings[0].HostIp !== '127.0.0.1' || !Number(bindings[0].HostPort)) {
        throw new Error(`expected a single loopback binding for ${port}/tcp, got ${JSON.stringify(bindings)}`);
      }
      return `${bindings[0].HostIp}:${bindings[0].HostPort}`;
    }
    await delay(1000);
  }
  throw new Error(`${id} did not become ready`);
}

function strictTests(cwd, env, password) {
  const result = spawnSync('go', ['test', '-json', '-count=1', '-timeout=240s', '-run', '^TestPanel_RealGoJudge_E2E_', './internal/panel/app'], {
    cwd, encoding: 'utf8', maxBuffer: 16 * 1024 * 1024, env: { ...process.env, ...env, SIMULSYS_STRICT_GO_JUDGE: '1' },
  });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    console.error((result.stderr + result.stdout).replaceAll(password, '[redacted]'));
    throw new Error('strict go-judge E2E failed');
  }
  const passed = [];
  for (const line of result.stdout.trim().split('\n')) {
    const event = JSON.parse(line);
    if (event.Action === 'skip') throw new Error(`skipped: ${event.Test ?? event.Package}`);
    if (event.Action === 'pass' && event.Test) passed.push(event.Test);
  }
  requireSandboxVerdicts(passed);
  return passed;
}

async function probeSandbox(cwd, images) {
  // Disposable test DB and sidecar only. Never touch an installed instance's volumes or publish beyond loopback.
  const password = randomBytes(24).toString('hex');
  const db = execFileSync('docker', ['run', '-d', '--pull=never', '-p', '127.0.0.1::5432', '-e', 'POSTGRES_PASSWORD', images.postgres.id], {
    encoding: 'utf8', env: { ...process.env, POSTGRES_PASSWORD: password },
  }).trim();
  try {
    const judge = docker('run', '-d', '--pull=never', '-p', '127.0.0.1::5051', '--cgroupns=private', '--shm-size=256m',
      '--cap-add=SYS_ADMIN', '--cap-add=SYS_PTRACE', '--cap-add=SYS_CHROOT', '--cap-add=SETUID', '--cap-add=SETGID',
      '--cap-add=DAC_OVERRIDE', '--cap-add=MKNOD', '--cap-add=SYS_RESOURCE', '--cap-add=KILL',
      '--security-opt=apparmor=unconfined', '--security-opt=seccomp=unconfined', '--security-opt=systempaths=unconfined', images['go-judge'].id);
    try {
      const host = JSON.parse(docker('inspect', '-f', '{{json .HostConfig}}', judge));
      if (host.Privileged || host.CgroupnsMode !== 'private' || host.Binds?.length || host.Mounts?.length) {
        throw new Error('expected an unprivileged private cgroup namespace without host mounts');
      }
      const addr = await waitForPort(judge, 5051, ['curl', '-fsS', '--max-time', '3', 'http://127.0.0.1:5050/version']);
      const argv = docker('exec', judge, 'sh', '-ec',
        'cd /sys/fs/cgroup; test -e cgroup.kill; test -r memory.max; test -r memory.peak; cat /proc/1/cmdline');
      if (!argv.split('\0').includes('-no-fallback')) throw new Error('go-judge is missing -no-fallback');
      const pg = await waitForPort(db, 5432, ['pg_isready', '-h', '127.0.0.1', '-U', 'postgres']);
      return strictTests(cwd, {
        TEST_DATABASE_URL: `postgres://postgres:${password}@${pg}/postgres?sslmode=disable`,
        SIMULSYS_GO_JUDGE_CONTAINER: judge, SIMULSYS_GO_JUDGE_ADDR: addr,
      }, password);
    } finally {
      docker('rm', '-fv', judge);
    }
  } finally {
    docker('rm', '-fv', db);
  }
}

const buildkit = 'docker.io/moby/buildkit:buildx-stable-1@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c';
const readJSON = path => JSON.parse(readFileSync(path, 'utf8'));
const elapsed = start => Math.round(performance.now() - start);

function cacheUsage(builder) {
  const records = docker('buildx', 'du', '--builder', builder, '--format=json').split('\n');
  let bytes = 0;
  let reused = 0;
  for (const line of records) {
    const entry = JSON.parse(line);
    // Buildx versions report either bytes or a rounded decimal-unit size.
    const size = /^(\d+(?:\.\d+)?)(B|kB|MB|GB|TB)?$/.exec(entry.Size);
    if (!size) throw new Error(`invalid Buildx cache size: ${entry.Size}`);
    bytes += Math.round(Number(size[1]) * 1000 ** ['B', 'kB', 'MB', 'GB', 'TB'].indexOf(size[2] ?? 'B'));
    if (entry.UsageCount > 1) reused++;
  }
  if (!Number.isSafeInteger(bytes)) throw new Error('invalid Buildx cache measurement');
  return { estimatedBytes: bytes, records: records.length, reused };
}

function buildImage(cwd, builder, service, dir) {
  const start = performance.now();
  const ref = `localhost/${builder}/${service}:${version}`;
  const layout = join(dir, service);
  const archive = join(dir, `${service}.tar`);
  // One export, with both an OCI layout and Docker's compatibility manifest. Load those exact bytes.
  // Record build provenance separately from the single-platform manifest (signed at release).
  execFileSync('docker', ['buildx', 'build', '--builder', builder, '--platform', platform, '--progress=plain',
    '--file', `docker/${service}/Dockerfile`, '--tag', ref,
    '--label', `org.opencontainers.image.title=${service}`, '--label', `org.opencontainers.image.version=${version}`,
    '--label', `org.opencontainers.image.revision=${revision}`, '--label', 'org.opencontainers.image.source=https://github.com/badnuker/Simulsys',
    '--metadata-file', join(dir, `${service}.build.json`), '--provenance=false',
    '--output', `type=docker,oci-mediatypes=true,dest=${archive}`, '.'], {
    cwd, stdio: ['ignore', 2, 2], env: { ...process.env, BUILDX_METADATA_PROVENANCE: 'max' },
  });
  const buildMs = elapsed(start);
  mkdirSync(layout);
  execFileSync('tar', ['-xf', archive, '-C', layout]);
  execFileSync('docker', ['load', '--input', archive], { stdio: ['ignore', 2, 2] });
  rmSync(archive);
  const image = inspectImage(ref, platform);
  const indexPath = join(layout, 'index.json');
  const index = readJSON(indexPath);
  const [descriptor] = index.manifests;
  if (index.manifests.length !== 1 || descriptor.mediaType !== 'application/vnd.oci.image.manifest.v1+json') {
    throw new Error(`expected a single native OCI manifest for ${service}`);
  }
  const manifest = readJSON(join(layout, 'blobs', ...descriptor.digest.split(':')));
  // Classic Docker identifies a config, whereas containerd identifies the imported manifest.
  if (image.id !== manifest.config.digest && image.id !== descriptor.digest) {
    throw new Error(`loaded ${service} differs from the OCI export`);
  }
  // A layout for a single platform may omit descriptor.platform. Supply it from the verified config.
  const [os, architecture] = platform.split('/');
  descriptor.platform = { os, architecture };
  index.mediaType = 'application/vnd.oci.image.index.v1+json';
  writeFileSync(indexPath, JSON.stringify(index));
  return { ...image, buildMs, digest: descriptor.digest, configDigest: manifest.config.digest,
    compressedLayerBytes: manifest.layers.map(layer => layer.size),
    cacheAfterBuild: cacheUsage(builder) };
}

function candidateImages(cwd, dir) {
  const images = {};
  const upstream = readJSON(join(cwd, 'scripts/distribution/upstream.json'));
  for (const service of ['postgres', 'caddy']) {
    const ref = upstream[service];
    if (!ref.startsWith(`docker.io/library/${service}:`) || !/@sha256:[0-9a-f]{64}$/.test(ref)) {
      throw new Error(`expected pinned upstream ${service}`);
    }
    const start = performance.now();
    execFileSync('docker', ['pull', '--platform', platform, ref], { stdio: ['ignore', 2, 2] });
    images[service] = { ...inspectImage(ref, platform), pullMs: elapsed(start) };
  }
  images.caddy.version = docker('run', '--rm', '--pull=never', '--network=none', '--entrypoint', 'caddy', images.caddy.id, 'version');

  // A new local BuildKit volume per qualification. Share caches only across these three solves,
  // never with developer builds, pull requests, or another release. No external cache imports.
  const builder = `simulsys-${randomUUID()}`;
  docker('buildx', 'create', '--name', builder, '--driver', 'docker-container', '--driver-opt', `image=${buildkit}`, process.env.DOCKER_HOST);
  try {
    for (const service of ['panel', 'judge-node', 'go-judge']) images[service] = buildImage(cwd, builder, service, dir);
  } finally {
    docker('buildx', 'rm', builder);
  }
  for (const [service, binary] of [['panel', 'simulsys-panel'], ['judge-node', 'simulsys-node']]) {
    const arch = docker('run', '--rm', '--network=none', '--pull=never', '--entrypoint', '/bin/sh', images[service].id,
      '-ec', `test "$(id -u)" = 10001; test -x /usr/local/bin/${binary}; uname -m`);
    if (arch !== targets[platform].machine) throw new Error(`${service} runtime architecture mismatch`);
  }
  return images;
}

async function qualify(dir, host) {
  const start = performance.now();
  if (execFileSync('git', ['rev-parse', 'HEAD'], { cwd: root, encoding: 'utf8' }).trim() !== revision) {
    throw new Error('candidate revision is not the checked-out commit');
  }
  mkdirSync(dir);
  const cwd = mkdtempSync(join(tmpdir(), 'simulsys-source-'));
  try {
    // Use only committed inputs, not ignored generated output, linked private files or workspace edits.
    execFileSync('bash', ['-o', 'pipefail', '-c', 'git archive "$1" | tar -x -C "$2"', 'archive', revision, cwd], { cwd: root });
    const images = candidateImages(cwd, dir);
    const testStart = performance.now();
    const passed = await probeSandbox(cwd, images);
    return { platform, version, revision, host, buildkit, images, passed, testMs: elapsed(testStart), totalMs: elapsed(start) };
  } finally {
    rmSync(cwd, { recursive: true });
  }
}

const { values } = parseArgs({ options: {
  platform: { type: 'string' }, version: { type: 'string' }, revision: { type: 'string' },
  output: { type: 'string' }, 'go-judge': { type: 'string' }, postgres: { type: 'string' },
} });
if (!Object.hasOwn(targets, values.platform)) throw new Error('expected --platform linux/amd64 or linux/arm64');
const { platform, version, revision, output, 'go-judge': judge, postgres } = values;
if (judge !== undefined || postgres !== undefined) {
  if (!judge || !postgres || [version, revision, output].some(value => value !== undefined)) {
    throw new Error('use --go-judge and --postgres together without build options');
  }
  const host = nativeHost(platform);
  const images = { 'go-judge': inspectImage(judge, platform), postgres: inspectImage(postgres, platform) };
  const passed = await probeSandbox(root, images);
  console.log(JSON.stringify({ platform, host, images, passed }, null, 2));
} else {
  if (!/^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)-alpha\.(0|[1-9]\d*)$/.test(version) || !/^[a-f0-9]{40}$/.test(revision)) {
    throw new Error('expected --version and --revision: Alpha version and full commit SHA');
  }
  if (!output || resolve(output).includes(',')) throw new Error('--output must name a new directory without commas');
  const evidence = await qualify(resolve(output), nativeHost(platform));
  const report = JSON.stringify(evidence, null, 2);
  writeFileSync(join(output, 'qualification.json'), `${report}\n`, { flag: 'wx' });
  console.log(report);
}
