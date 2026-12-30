import { execFileSync } from 'node:child_process';
import { mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { imagesFor, validateManifest } from './manifest.mjs';

function archive(request) {
  const python = process.platform === 'win32' ? 'python' : 'python3';
  return execFileSync(python, ['-I', join(import.meta.dirname, 'bundle_archive.py')], {
    input: JSON.stringify(request), encoding: 'utf8', stdio: ['pipe', 'pipe', 'inherit'],
  });
}

function plan(manifest, target, imagesDir) {
  const rows = [];
  const key = target ? 'alias' : 'online';
  for (const platform of target ? [target] : manifest.platforms) {
    const images = imagesFor(manifest, platform, 'standalone', true);
    for (const [service, image] of Object.entries(images)) {
      rows.push([platform, service, image[key], image.id, '-', image.digest, manifest.images[service].indexDigest]);
    }
  }
  const roles = {};
  for (const role of ['standalone', 'panel', 'node']) {
    const images = imagesFor(manifest, target ?? manifest.platforms[0], role, role !== 'node');
    roles[role] = Object.fromEntries(Object.entries(images).map(([service, image]) => [service, image[key]]));
  }
  const name = target ? `simulsys-offline-${manifest.version}-${target.replace('/', '-')}.zip`
    : `simulsys-deploy-${manifest.version}.zip`;
  return { name, rows, roles, target, imagesDir };
}

export function bundleMetadata(zip) {
  return JSON.parse(archive({ command: 'metadata', zip }));
}

// Single-asset smoke runs may have neither sibling ZIPs nor a registry connection.
// Use the same inventory and archive checks as full release verification.
export function extractBundle(zip, platform, out) {
  const { release, offline } = bundleMetadata(zip);
  const manifest = validateManifest(JSON.parse(release));
  const images = imagesFor(manifest, platform, 'standalone', true);
  for (const [service, image] of Object.entries(images)) {
    image.index = manifest.images[service].indexDigest;
    image.ref = offline ? image.alias : image.online;
  }
  archive({ command: 'extract', zip, release, out, bundle: plan(manifest, offline ? platform : undefined) });
  return { manifest, offline, images };
}

function docker(...args) {
  return execFileSync('docker', ['image', ...args], { encoding: 'utf8' });
}

function prepare(manifest, target, imagesDir, local, refsFile) {
  const bundle = plan(manifest, target, imagesDir);
  const refs = refsFile && JSON.parse(readFileSync(refsFile, 'utf8'));
  // The classic store uses config IDs, containerd may expose a manifest or index ID.
  const loaded = local && !refsFile && new Set(docker('ls', '--all', '--no-trunc', '--format', '{{.ID}}').split(/\r?\n/));
  mkdirSync(imagesDir, { recursive: true });
  for (const [platform, service, alias, id, , digest, index] of bundle.rows) {
    let source;
    if (local) {
      source = refsFile ? refs[service] : [id, digest, index].find((key) => loaded.has(key));
      if (typeof source !== 'string' || !/^[a-z0-9][\w./:@-]*$/.test(source)) {
        throw new Error(`Missing local image for ${service} (${platform})`);
      }
    } else {
      source = `${manifest.images[service].repository}@${digest}`;
      docker('pull', '--platform', platform, source);
    }
    docker('tag', source, alias);
    docker('save', '--platform', platform, '--output', join(imagesDir, `${service}.tar`), alias);
  }
  archive({ command: 'prepare', bundle });
}

function run([command, file, ...args]) {
  const release = file && readFileSync(file, 'utf8');
  const manifest = file && validateManifest(JSON.parse(release));
  if (command === 'prepare' && (args.length === 2 || (args[2] === '--local' && args.length <= 4))) {
    return prepare(manifest, ...args);
  }
  if (command === 'create' && args.length >= 2 && args.length % 2 === 0) {
    const [stage, out, ...pairs] = args;
    const bundles = [plan(manifest)];
    for (let i = 0; i < pairs.length; i += 2) {
      if (bundles.some((b) => b.target === pairs[i])) throw new Error(`Repeated platform: ${pairs[i]}`);
      bundles.push(plan(manifest, pairs[i], pairs[i + 1]));
    }
    return archive({ command, release, stage, out, bundles });
  }
  if (command === 'verify' && args.length >= 1) {
    const [out, ...targets] = args;
    const platforms = targets.length ? targets : manifest.platforms;
    const bundles = [plan(manifest)];
    if (targets.length !== 1 || targets[0] !== 'online') {
      for (const platform of platforms) bundles.push(plan(manifest, platform));
    }
    return archive({ command, release, out, bundles });
  }
  throw new Error('Usage: bundle.mjs prepare release.json linux/ARCH imagesDir [--local [refs.json]] | create release.json stageDir outDir [linux/ARCH imagesDir ...] | verify release.json outDir [online | linux/ARCH ...]');
}

if (import.meta.main) {
  try {
    run(process.argv.slice(2));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
