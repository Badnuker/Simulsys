#!/usr/bin/env node
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { appendFileSync, createReadStream, readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { isDeepStrictEqual } from 'node:util';
import { validateManifest, verifyManifest } from './manifest.mjs';
import { decidePromotion } from './promotion.mjs';
import { applyPromotion, pushIndex } from './release-remote.mjs';

const built = ['panel', 'judge-node', 'go-judge'];
const [command, assets, version, commit, architectures, ...extra] = process.argv.slice(2);
const file = name => join(assets, name);
const json = path => JSON.parse(readFileSync(path));

function subjects(manifest) {
  const include = [];
  for (const name of built) {
    const { repository, indexDigest, platforms } = manifest.images[name];
    include.push({ name: `${name}-index`, repository, digest: indexDigest, sbom: '' });
    for (const [platform, { digest }] of Object.entries(platforms)) {
      const child = `${name}-${platform.replace('/', '-')}`;
      include.push({ name: child, repository, digest, sbom: `${child}.spdx.json` });
    }
  }
  return include;
}

function trusted() {
  const env = process.env;
  if (env.GITHUB_REPOSITORY?.toLowerCase() !== 'badnuker/simulsys' || env.GITHUB_EVENT_NAME !== 'workflow_dispatch' ||
      env.GITHUB_REF !== 'refs/heads/main' || env.GITHUB_SHA !== commit ||
      env.GITHUB_WORKFLOW_REF !== `${env.GITHUB_REPOSITORY}/.github/workflows/release.yml@refs/heads/main`) {
    throw new Error('Require manual release on upstream main');
  }
}

function verifyProof(subject, bundle, sbom) {
  const type = sbom ? 'https://spdx.dev/Document' : 'https://slsa.dev/provenance/v1';
  const repo = process.env.GITHUB_REPOSITORY;
  const result = execFileSync('gh', ['attestation', 'verify', subject, '--repo', repo, '--bundle', file(bundle),
    '--source-digest', commit, '--source-ref', 'refs/heads/main', '--deny-self-hosted-runners',
    '--signer-workflow', `${repo}/.github/workflows/release.yml`, '--predicate-type', type, '--format', 'json'],
  { maxBuffer: 64 * 1024 * 1024, stdio: ['ignore', 'pipe', 'inherit'] });
  const verified = JSON.parse(result);
  if (verified.length !== 1 || (sbom && !isDeepStrictEqual(verified[0].verificationResult.statement.predicate, json(file(sbom))))) {
    throw new Error(`Proof does not match ${subject}`);
  }
}

async function seal(manifest, verifyOnly) {
  const images = subjects(manifest);
  const extras = [];
  for (const { sbom } of images) {
    if (!sbom) continue;
    const doc = json(file(sbom));
    if (!/^SPDX-2\.[23]$/.test(doc.spdxVersion) || doc.SPDXID !== 'SPDXRef-DOCUMENT' ||
        !Array.isArray(doc.packages) || doc.packages.length < 2) throw new Error(`Invalid SPDX inventory: ${sbom}`);
    extras.push(sbom);
  }
  for (const { name, repository, digest, sbom } of images) {
    const subject = `oci://${repository}@${digest}`;
    const proof = `${name}.provenance.sigstore.json`;
    verifyProof(subject, proof);
    extras.push(proof);
    if (sbom) {
      const proof = `${name}.sbom.sigstore.json`;
      verifyProof(subject, proof, sbom);
      extras.push(proof);
    }
  }
  const attachments = ['release.json', `simulsys-deploy-${version}.zip`,
    ...manifest.platforms.map(p => `simulsys-offline-${version}-${p.replace('/', '-')}.zip`), ...extras];
  const proof = 'attachments.sigstore.json';
  const allowed = [...attachments, 'SHA256SUMS'];
  if (verifyOnly) allowed.push(proof);
  if (!isDeepStrictEqual(readdirSync(assets).sort(), allowed.sort())) throw new Error('Unexpected attachment inventory');
  for (const name of allowed) {
    const { size } = statSync(file(name));
    if (!size || size >= 2 ** 31) throw new Error(`Invalid attachment size: ${name}`);
  }
  if (!verifyOnly) {
    for (const name of extras) {
      const hash = createHash('sha256');
      for await (const chunk of createReadStream(file(name))) hash.update(chunk);
      appendFileSync(file('SHA256SUMS'), `${hash.digest('hex')}  ${name}\n`);
    }
  }
  const covered = readFileSync(file('SHA256SUMS'), 'utf8').trimEnd().split('\n').map(line => line.slice(66));
  if (!isDeepStrictEqual(covered.sort(), attachments.sort())) throw new Error('Incomplete attachment checksums');
  execFileSync(process.execPath, [join(import.meta.dirname, 'bundle.mjs'), 'verify', file('release.json'), assets], { stdio: 'inherit' });
  if (verifyOnly) {
    for (const name of [...attachments, 'SHA256SUMS']) verifyProof(file(name), proof);
  }
}

async function run() {
  const manifest = validateManifest(json(file('release.json')));
  if (manifest.version !== version || manifest.commit !== commit || extra.length ||
      manifest.platforms.map(p => p.slice(6)).join(',') !== architectures) throw new Error('Wrong candidate selection');
  if (command === 'subjects') return console.log(JSON.stringify({ include: subjects(manifest) }));
  if (command === 'seal') return seal(manifest, false);
  trusted();
  const images = json(join(import.meta.dirname, 'upstream.json'));
  const layout = name => join(assets, '..', 'oci', name);
  for (const name of built) {
    const image = manifest.images[name];
    const ref = `${image.repository}:${version}@${image.indexDigest}`;
    images[name] = command === 'push' ? { ref, layout: layout(name) } : ref;
  }
  verifyManifest(manifest, { version, commit, platforms: manifest.platforms, images });
  if (command === 'anonymous') return;
  if (command === 'push') {
    for (const name of built) {
      await decidePromotion({ version, commit });
      await pushIndex(layout(name), manifest.images[name]);
    }
    return;
  }
  if (command !== 'promote') throw new Error('Unknown release action');
  await seal(manifest, true);
  const seen = new Set();
  for (;;) {
    const plan = await decidePromotion({ version, commit, directory: assets });
    console.log(JSON.stringify(plan));
    if (plan.action === 'complete') return;
    const key = JSON.stringify(plan);
    if (seen.has(key)) throw new Error('Remote state did not advance; resume the original run after inspection');
    seen.add(key);
    await applyPromotion(plan, assets);
  }
}

try { await run(); } catch (error) { console.error(error.message); process.exitCode = 1; }
