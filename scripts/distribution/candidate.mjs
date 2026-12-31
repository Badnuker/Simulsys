#!/usr/bin/env node
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { constants, copyFileSync, createWriteStream, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { isAbsolute, join, resolve } from 'node:path';
import { pipeline } from 'node:stream/promises';
import { parseArgs } from 'node:util';
import { createManifest, imagesFor } from './manifest.mjs';
import { requireSandboxVerdicts } from './smoke.mjs';
import { checkSBOM, inventory } from './release.mjs';

const local = import.meta.dirname;
const json = path => JSON.parse(readFileSync(path));
const save = (path, data) => writeFileSync(path, JSON.stringify(data, null, 2) + '\n', { flag: 'wx' });
const digest = bytes => `sha256:${createHash('sha256').update(bytes).digest('hex')}`;
const script = (name, ...args) => execFileSync(process.execPath, [join(local, `${name}.mjs`), ...args], {
  stdio: ['ignore', 'pipe', 'inherit'], encoding: 'utf8',
});
function blob(layout, id) {
  if (!/^sha256:[a-f0-9]{64}$/.test(id)) throw new Error('Invalid OCI blob digest');
  return join(layout, 'blobs', 'sha256', id.slice(7));
}
function layoutAt(path) {
  mkdirSync(join(path, 'blobs', 'sha256'), { recursive: true });
  save(join(path, 'oci-layout'), { imageLayoutVersion: '1.0.0' });
}

function aggregate(out, service, sources, version) {
  const layout = join(out, 'oci', service);
  layoutAt(layout);
  const manifests = sources.map(({ dir, report }) => {
    const source = join(dir, service);
    const index = json(join(source, 'index.json'));
    const [child] = index.manifests;
    const { digest, size, mediaType, platform } = child;
    const qualified = report.images[service];
    if (index.manifests.length !== 1 || digest !== qualified.digest || mediaType !== 'application/vnd.oci.image.manifest.v1+json' ||
      `${platform.os}/${platform.architecture}` !== report.platform) throw new Error(`Wrong qualified child: ${service}`);
    const manifest = json(blob(source, digest));
    if (manifest.config.digest !== qualified.configDigest || ![digest, qualified.configDigest].includes(qualified.id)) {
      throw new Error(`Wrong qualified config: ${service}`);
    }
    for (const item of [child, manifest.config, ...manifest.layers]) {
      const target = blob(layout, item.digest);
      if (!existsSync(target)) copyFileSync(blob(source, item.digest), target, constants.COPYFILE_FICLONE);
    }
    return { mediaType, digest, size, platform: { os: platform.os, architecture: platform.architecture } };
  });
  // An OCI layout's index.json is its catalogue. Store the multi-platform
  // image index as a separate addressable object, like its child manifests.
  const mediaType = 'application/vnd.oci.image.index.v1+json';
  const bytes = Buffer.from(JSON.stringify({ schemaVersion: 2, mediaType, manifests }));
  const id = digest(bytes);
  writeFileSync(blob(layout, id), bytes);
  save(join(layout, 'index.json'), { schemaVersion: 2, manifests: [{ mediaType, digest: id, size: bytes.length }] });
  return { layout, ref: `ghcr.io/badnuker/simulsys/${service}:${version}@${id}` };
}

// Fetch only the pinned index and selected children, never resolve the upstream tag.
async function mirror(layout, service, ref, platforms) {
  const repo = `library/${service}`;
  const auth = await fetch(`https://auth.docker.io/token?service=registry.docker.io&scope=repository:${repo}:pull`);
  if (!auth.ok) throw new Error(`Anonymous Docker Hub token: HTTP ${auth.status}`);
  const { token } = await auth.json();
  const headers = {
    Authorization: `Bearer ${token}`, Accept: ['application/vnd.oci.image.index.v1+json',
      'application/vnd.oci.image.manifest.v1+json', 'application/vnd.docker.distribution.manifest.list.v2+json',
      'application/vnd.docker.distribution.manifest.v2+json', 'application/octet-stream'].join(', ')
  };
  async function get(type, id, target = blob(layout, id)) {
    if (existsSync(target)) return;
    const response = await fetch(`https://registry-1.docker.io/v2/${repo}/${type}/${id}`, { headers });
    if (!response.ok) throw new Error(`${repo}@${id}: HTTP ${response.status}`);
    await pipeline(response.body, createWriteStream(target, { flags: 'wx' }));
  }
  layoutAt(layout);
  const root = join(layout, 'index.json');
  await get('manifests', ref.split('@')[1], root);
  for (const child of json(root).manifests) {
    if (!platforms.includes(`${child.platform?.os}/${child.platform?.architecture}`)) continue;
    await get('manifests', child.digest);
    const { config, layers } = json(blob(layout, child.digest));
    for (const item of [config, ...layers]) await get('blobs', item.digest);
  }
}

async function assemble() {
  const { positionals: [version, commit, output, ...dirs], values: { upstream, runtime, qualified } } = parseArgs({
    allowPositionals: true, options: { upstream: { type: 'string' }, runtime: { type: 'string' }, qualified: { type: 'boolean' } },
  });
  if (!dirs.length || !dirs.every(isAbsolute)) {
    throw new Error('Usage: candidate.mjs VERSION FULL_SHA NEW_DIR ABSOLUTE_NATIVE_DIR ... [--upstream CACHE_DIR] [--qualified] [--runtime linux/ARCH]');
  }
  const out = resolve(output);
  const sources = dirs.map(dir => ({ dir, report: json(join(dir, 'qualification.json')) }))
    .sort((a, b) => a.report.platform.localeCompare(b.report.platform));
  const platforms = sources.map(({ report }) => report.platform);
  if (!['linux/amd64', 'linux/amd64,linux/arm64'].includes(platforms.join(',')) ||
    sources.some(({ report }) => report.version !== version || report.revision !== commit)) {
    throw new Error('Require matching native qualifications for linux/amd64 and optionally linux/arm64');
  }
  if (runtime !== undefined && (!platforms.includes(runtime) || !upstream)) {
    throw new Error('--runtime requires a selected platform and --upstream cache');
  }
  const native = [];
  for (const { report } of sources) {
    const { platform, host, passed } = report;
    if (!host && !passed && !qualified && !runtime) continue;
    const machine = platform === 'linux/amd64' ? 'x86_64' : 'aarch64';
    if (host?.machine !== machine || ![`${platform} 2`, `linux/${machine} 2`].includes(host.engine) || !Array.isArray(passed)) {
      throw new Error(`${platform}: missing native cgroup v2 and sandbox evidence`);
    }
    requireSandboxVerdicts(passed);
    native.push({ platform, host, passed });
  }
  mkdirSync(out);
  const images = {};
  for (const service of ['panel', 'judge-node', 'go-judge']) images[service] = aggregate(out, service, sources, version);
  const pinned = json(join(local, 'upstream.json'));
  for (const service of ['postgres', 'caddy']) {
    const ref = pinned[service];
    const layout = join(upstream ? resolve(upstream) : join(out, 'upstream'), service);
    if (!upstream) await mirror(layout, service, ref, platforms);
    images[service] = { ref, layout };
  }
  const inputs = { version, commit, platforms, images };
  const manifest = createManifest(inputs);
  const plan = inventory(manifest);
  const sboms = {};
  const catalog = join(out, 'sboms');
  mkdirSync(catalog);
  for (const name of plan.sboms) {
    const { dir } = sources.find(({ report }) => name.endsWith(`-${report.platform.replace('/', '-')}.spdx.json`));
    const source = join(dir, 'sboms', name);
    if (!existsSync(source) && !qualified) continue;
    const target = join(catalog, name);
    copyFileSync(source, target);
    checkSBOM(catalog, name);
    sboms[name] = digest(readFileSync(target));
  }
  for (const { report } of sources) {
    for (const service of ['postgres', 'caddy']) {
      const image = manifest.images[service];
      const { id, digest } = image.platforms[report.platform];
      const actual = report.images[service];
      if (actual.ref !== pinned[service] || ![id, digest, image.indexDigest].includes(actual.id)) {
        throw new Error(`${service} does not match native qualification`);
      }
    }
  }
  save(join(out, 'inputs.json'), inputs);
  const release = join(out, 'release.json');
  save(release, manifest);
  const stage = join(out, 'stage');
  const assets = join(out, 'assets');
  script('compose', stage);
  const pairs = [];
  for (const platform of platforms) {
    const dir = join(out, platform.slice(6));
    execFileSync(process.platform === 'win32' ? 'python' : 'python3', [join(local, 'candidate_archive.py')], {
      input: JSON.stringify({ dir, platform, images, manifest, services: imagesFor(manifest, platform, 'standalone', true) }),
      stdio: ['pipe', 'inherit', 'inherit'],
      env: { ...process.env, PYTHONDONTWRITEBYTECODE: '1' },
    });
    pairs.push(platform, dir);
  }
  script('bundle', 'create', release, stage, assets, ...pairs);
  script('bundle', 'verify', release, assets);
  const sums = readFileSync(join(assets, 'SHA256SUMS'), 'utf8');
  console.log(sums);
  const inspections = [];
  for (const platform of platforms) {
    for (const name of [plan.online, plan.offline[platform]]) {
      inspections.push(JSON.parse(script('standalone-smoke', join(assets, name), platform, '--candidate', '--inspect')));
    }
  }
  const pending = {
    native: platforms.filter(p => !native.some(item => item.platform === p)), runtime: platforms.filter(p => p !== runtime),
    attachments: [...plan.sboms.filter(name => !sboms[name]), ...plan.proofs.map(item => item.name), plan.proof],
    remote: ['CI/Main', 'anonymous pulls', 'formal online/offline acceptance', 'attestations', 'promotion'],
  };
  const evidence = { version, commit, checksums: digest(sums), sboms, native, inspections, runtime: [], pending };
  if (runtime) {
    if (process.platform !== 'linux' || execFileSync('docker', ['--host', 'unix:///var/run/docker.sock', 'ps', '-aq'],
      { encoding: 'utf8' }).trim()) throw new Error('Runtime rehearsal requires a disposable Linux engine without containers');
    const args = [join(assets, plan.offline[runtime]), runtime, '--candidate'];
    const standalone = JSON.parse(script('standalone-smoke', ...args));
    requireSandboxVerdicts(standalone.strictSandbox);
    const multinode = script('multinode-smoke', ...args).trim();
    evidence.runtime.push({ platform: runtime, standalone, multinode });
  }
  save(join(out, 'rehearsal.json'), evidence);
  console.log(runtime ? `Local offline runtime: ${runtime}.` : 'Local archive inspection only.', 'Pending gates:', JSON.stringify(pending));
}

try { await assemble(); } catch (error) { console.error(error.message); process.exitCode = 1; }
