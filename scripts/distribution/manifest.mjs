import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

const built = ['panel', 'judge-node', 'go-judge'];
const services = [...built, 'postgres', 'caddy'];
const baselineName = '0001_baseline.sql';
const pluginIds = ['builtin.objective', 'builtin.subjective', 'plugin.oi_coding'];
const hashPattern = /^[a-f0-9]{64}$/;
const digestPattern = /^sha256:[a-f0-9]{64}$/;

function sha256(bytes) {
  return createHash('sha256').update(bytes).digest('hex');
}

function check(ok, message) {
  if (!ok) throw new Error(message);
}

function sourceIdentity(commit) {
  const git = (...args) => execFileSync('git', args, { encoding: 'utf8' });
  check(git('rev-parse', 'HEAD').trim() === commit, 'Expected the checked-out Git commit');
  const source = (file) => git('show', `${commit}:${file}`).replaceAll('\r\n', '\n');
  const baseline = source(`internal/panel/migrations/${baselineName}`);
  const dockerfile = source('docker/go-judge/Dockerfile');
  const sidecarSource = dockerfile.match(/^FROM\s+(\S*criyle\/go-judge:\S+)/m)?.[1];
  const plugins = {};
  function add(text) {
    const { plugin_id: id, version } = JSON.parse(text);
    check(!Object.hasOwn(plugins, id), `Duplicate bundled plugin: ${id}`);
    plugins[id] = { version, sha256: sha256(text) };
  }
  // The embedded Go manifests are raw JSON literals with a constant plugin ID inserted.
  const go = source('internal/shared/builtinmanifests/manifests.go');
  const ids = new Map(Array.from(go.matchAll(/^\s*(\w+ID)\s+= "(builtin\.\w+)"/gm), (m) => [m[1], m[2]]));
  for (const [, text] of go.matchAll(/^const \w+ManifestJSON = `([\s\S]*?)`$/gm)) {
    add(text.replace(/` \+ (\w+ID) \+ `/g, (_, name) => ids.get(name)));
  }
  add(source('plugins/oi_coding/manifest.json'));
  return { baseline: { name: baselineName, sha256: sha256(baseline) }, sidecarSource, plugins };
}

function alias(service, version, platform) {
  return `simulsys-offline/${service}:${version}-${platform.slice('linux/'.length)}`;
}

function repository(service) {
  return built.includes(service) ? `ghcr.io/badnuker/simulsys/${service}` : `docker.io/library/${service}`;
}

function keys(value, expected, field) {
  check(value && typeof value === 'object' && !Array.isArray(value) &&
    Object.keys(value).length === expected.length && expected.every((name) => Object.hasOwn(value, name)),
  `Expected ${field}: ${expected.join(', ')}`);
}

export function parseAlphaVersion(version) {
  // Offline tags append -amd64 or -arm64 within Docker's 128-character limit.
  if (typeof version !== 'string' || version.length > 122) return null;
  return /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)-alpha\.(0|[1-9]\d*)$/.exec(version);
}

function validateRelease({ version, commit, platforms, images }) {
  check(parseAlphaVersion(version), 'Expected an exact vX.Y.Z-alpha.N version');
  check(typeof commit === 'string' && /^[a-f0-9]{40}$/.test(commit), 'Expected a full Git commit SHA');
  check(Array.isArray(platforms) && platforms.includes('linux/amd64') &&
    platforms.every((p) => ['linux/amd64', 'linux/arm64'].includes(p)) && new Set(platforms).size === platforms.length,
  'Expected linux/amd64 and optionally linux/arm64');
  keys(images, services, 'images');
}

function checkTag(service, tag, version) {
  check(built.includes(service) ? tag === version : typeof tag === 'string' && /^\d+(\.\d+)*-alpine$/.test(tag),
    `${service}: invalid image tag`);
}

// Offline structural checks. Use verify with the build inputs to authenticate content against the inspected images.
export function validateManifest(manifest) {
  validateRelease(manifest);
  const { version, platforms, images, plugins, baseline, sidecarSource } = manifest;
  check(typeof sidecarSource === 'string' && /^(?:docker\.io\/)?criyle\/go-judge:v\d+\.\d+\.\d+(?:@sha256:[a-f0-9]{64})?$/.test(sidecarSource),
    'Invalid go-judge source');
  check(baseline?.name === baselineName && typeof baseline.sha256 === 'string' && hashPattern.test(baseline.sha256),
    'Invalid database baseline');
  keys(plugins, pluginIds, 'bundled plugins');
  for (const id of pluginIds) {
    const plugin = plugins[id];
    check(typeof plugin?.version === 'string' && /^\d+\.\d+\.\d+$/.test(plugin.version) &&
      typeof plugin.sha256 === 'string' && hashPattern.test(plugin.sha256), `Invalid plugin: ${id}`);
  }
  const seen = new Set();
  function identity(value, field) {
    check(typeof value === 'string' && digestPattern.test(value) && !seen.has(value), `Invalid or repeated ${field}`);
    seen.add(value);
  }
  for (const service of services) {
    const image = images[service];
    check(image?.repository === repository(service), `${service}: wrong repository`);
    checkTag(service, image.tag, version);
    identity(image.indexDigest, `${service} index digest`);
    keys(image.platforms, platforms, `${service} platforms`);
    for (const platform of platforms) {
      const item = image.platforms[platform];
      keys(item, ['alias', 'digest', 'id'], `${service} ${platform}`);
      check(item?.alias === alias(service, version, platform), `${service} ${platform}: wrong offline alias`);
      identity(item.digest, `${service} ${platform} manifest digest`);
      identity(item.id, `${service} ${platform} image ID`);
    }
  }
  return manifest;
}

export const roles = {
  standalone: { panel: true, judge: true, remote: false },
  panel: { panel: true, judge: false, remote: true },
  node: { panel: false, judge: true, remote: true },
};

export function imagesFor(manifest, platform, role, caddy = false) {
  const { platforms, images } = validateManifest(manifest);
  check(platforms.includes(platform), `Unsupported release platform: ${platform}`);
  check(Object.hasOwn(roles, role), `Unknown deployment role: ${role}`);
  const { panel, judge, remote } = roles[role];
  check(typeof caddy === 'boolean' && (panel || !caddy), 'Caddy requires a Panel');
  const result = {};
  const selected = [];
  if (panel) selected.push('panel', 'postgres');
  if (judge) selected.push('judge-node', 'go-judge');
  if (panel && (remote || caddy)) selected.push('caddy');
  for (const service of selected) {
    const image = images[service];
    const online = `${image.repository}:${image.tag}@${image.indexDigest}`;
    result[service] = { online, ...image.platforms[platform] };
  }
  return result;
}

const indexTypes = ['application/vnd.oci.image.index.v1+json', 'application/vnd.docker.distribution.manifest.list.v2+json'];
const manifestTypes = ['application/vnd.oci.image.manifest.v1+json', 'application/vnd.docker.distribution.manifest.v2+json'];
const configTypes = ['application/vnd.oci.image.config.v1+json', 'application/vnd.docker.container.image.v1+json'];

function descriptor(value, types, field) {
  check(typeof value?.digest === 'string' && digestPattern.test(value.digest), `${field}: invalid digest`);
  check(types.includes(value.mediaType) && Number.isSafeInteger(value.size) && value.size > 0,
    `${field}: invalid OCI descriptor`);
}

function verified(bytes, { digest, size }, field) {
  check(`sha256:${sha256(bytes)}` === digest, `${field}: digest mismatch`);
  check(size === undefined || bytes.length === size, `${field}: descriptor size mismatch`);
  return JSON.parse(bytes);
}

// BuildKit exports may wrap the publishable index in the layout's own index.json.
function inspectLayout(layout, service, indexDigest) {
  check(typeof layout === 'string' && layout && JSON.parse(readFileSync(join(layout, 'oci-layout'))).imageLayoutVersion === '1.0.0',
    `${service}: expected an OCI image layout`);
  function blob(item) {
    const bytes = readFileSync(join(layout, 'blobs', 'sha256', item.digest.slice(7)));
    return verified(bytes, item, service);
  }
  const bytes = readFileSync(join(layout, 'index.json'));
  const root = JSON.parse(bytes);
  check(root.schemaVersion === 2 && Array.isArray(root.manifests), `${service}: invalid layout index`);
  if (`sha256:${sha256(bytes)}` === indexDigest) return { index: root, manifest: blob, config: blob };
  const entry = root.manifests.find((item) => item.digest === indexDigest);
  descriptor(entry, indexTypes, `${service} index`);
  return { index: blob(entry), manifest: blob, config: blob };
}

function inspectRegistry(source, indexDigest) {
  function inspect({ digest }, ...args) {
    return execFileSync('docker', ['buildx', 'imagetools', 'inspect', ...args, `${source}@${digest}`]);
  }
  function manifest(item) {
    return verified(inspect(item, '--raw'), item, source);
  }
  // Buildx resolves the config from the pinned child, never from the moving tag.
  function config(_, child) {
    return JSON.parse(inspect(child, '--format', '{{json .Image}}'));
  }
  return { index: manifest({ digest: indexDigest }), manifest, config };
}

function inspectImage(service, input, { version, commit, platforms }) {
  const registry = typeof input === 'string';
  const ref = registry ? input : input?.ref;
  const match = typeof ref === 'string' && ref.match(/^([a-z0-9][a-z0-9.-]*(?::\d+)?(?:\/[a-z0-9._-]+)+):([\w.-]+)@(sha256:[a-f0-9]{64})$/);
  check(match, `${service}: expected repository:tag@sha256:digest`);
  const [, source, tag, indexDigest] = match;
  check(built.includes(service) || source === repository(service), `${service}: wrong upstream repository`);
  checkTag(service, tag, version);
  const metadata = registry ? inspectRegistry(source, indexDigest) : inspectLayout(input.layout, service, indexDigest);
  const { index } = metadata;
  check(index.schemaVersion === 2 && (!index.mediaType || indexTypes.includes(index.mediaType)) && Array.isArray(index.manifests),
    `${service}: expected an image index`);
  const children = new Map();
  for (const item of index.manifests) {
    const platform = `${item.platform?.os}/${item.platform?.architecture}`;
    if (!platforms.includes(platform)) {
      // Upstream indexes include other OS/CPU combinations. BuildKit adds non-runnable attestations.
      if (!built.includes(service) || (platform === 'unknown/unknown' &&
        item.annotations?.['vnd.docker.reference.type'] === 'attestation-manifest')) continue;
      throw new Error(`${service}: unexpected platform ${platform}`);
    }
    check(!children.has(platform), `${service}: duplicate platform ${platform}`);
    children.set(platform, item);
  }
  const image = { repository: repository(service), tag, indexDigest, platforms: {} };
  for (const platform of platforms) {
    const field = `${service} ${platform}`;
    const child = children.get(platform);
    check(child, `${field}: missing platform manifest`);
    descriptor(child, manifestTypes, field);
    const { digest } = child;
    const manifest = metadata.manifest(child);
    check(manifest.schemaVersion === 2 && (!manifest.mediaType || manifest.mediaType === child.mediaType) && Array.isArray(manifest.layers),
      `${field}: invalid image manifest`);
    descriptor(manifest.config, configTypes, field);
    const { digest: id } = manifest.config;
    const config = metadata.config(manifest.config, child);
    check(`${config.os}/${config.architecture}` === platform, `${field}: wrong image architecture`);
    if (built.includes(service)) {
      const labels = config.config?.Labels;
      for (const [key, value] of Object.entries({ version, revision: commit, title: service })) {
        check(labels?.[`org.opencontainers.image.${key}`] === value, `${field}: wrong ${key}`);
      }
    }
    image.platforms[platform] = { digest, id, alias: alias(service, version, platform) };
  }
  return image;
}

export function createManifest(input) {
  validateRelease(input);
  const { version, commit, platforms } = input;
  const images = {};
  for (const service of services) images[service] = inspectImage(service, input.images[service], input);
  return validateManifest({ version, commit, platforms, images, ...sourceIdentity(commit) });
}

export function verifyManifest(manifest, input) {
  validateManifest(manifest);
  function compare(actual, expected, field) {
    if (actual === expected) return;
    check(typeof expected === 'object' && expected !== null && typeof actual === 'object' && actual !== null &&
      Array.isArray(expected) === Array.isArray(actual) && Object.keys(expected).length === Object.keys(actual).length,
      `Release content mismatch: ${field}`);
    for (const key of Object.keys(expected)) compare(actual[key], expected[key], `${field}.${key}`);
  }
  compare(manifest, createManifest(input), 'release');
  return manifest;
}

function run([command, file, ...args]) {
  const read = (path) => JSON.parse(readFileSync(path, 'utf8'));
  if (command === 'create' && file && !args.length) return createManifest(read(file));
  if (command === 'verify' && file && args.length === 1) return verifyManifest(read(file), read(args[0]));
  if (command === 'show' && file && (args.length === 2 || (args.length === 3 && args[2] === '--caddy'))) {
    return imagesFor(read(file), args[0], args[1], args.length === 3);
  }
  throw new Error('Usage: manifest.mjs create inputs.json | verify release.json inputs.json | show release.json linux/ARCH standalone|panel|node [--caddy]');
}

if (import.meta.main) {
  try {
    console.log(JSON.stringify(run(process.argv.slice(2)), null, 2));
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
