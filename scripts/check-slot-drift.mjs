#!/usr/bin/env node
// Verifies checked-in plugin web bundles against generated artifacts and git state.
// Run after `pnpm -r build`; never writes or deletes files in the worktree.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

export const SLOT_BUNDLES = [
  {
    root: 'plugins/oi_coding/web',
    files: [
      'report-viewer/app.js',
      'report-viewer/index.html',
      'report-viewer/style.css',
    ],
  },
  {
    root: 'testdata/reference_plugin_package',
    files: ['manifest.json'],
    pathspecs: ['testdata/reference_plugin_package/manifest.json'],
  },
  {
    root: 'testdata/reference_plugin_package/web',
    files: [
      'answer-input/app.js',
      'answer-input/index.html',
      'answer-input/style.css',
      'problem-editor/app.js',
      'problem-editor/index.html',
      'problem-editor/style.css',
      'report-viewer/add.wasm',
      'report-viewer/app.js',
      'report-viewer/index.html',
      'report-viewer/style.css',
    ],
  },
];

function runGit(cwd, args) {
  return execFileSync('git', ['-c', 'core.quotepath=false', ...args], {
    cwd,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
}

function splitNull(value) {
  return value.split('\0').filter(Boolean);
}

function parseNameStatus(value) {
  const parts = splitNull(value);
  const entries = [];
  for (let i = 0; i + 1 < parts.length; i += 2) {
    entries.push({ status: parts[i][0], path: parts[i + 1] });
  }
  return entries;
}

export function checkSlotDrift({ cwd = REPO_ROOT, bundles = SLOT_BUNDLES } = {}) {
  const roots = bundles.flatMap((bundle) => bundle.pathspecs ?? [bundle.root]);
  const expected = new Map();
  for (const bundle of bundles) {
    for (const file of bundle.files) {
      expected.set(`${bundle.root}/${file}`, file);
    }
  }

  const head = new Set(splitNull(runGit(cwd, ['ls-tree', '-r', '-z', '--name-only', 'HEAD', '--', ...roots])));
  const index = new Set(splitNull(runGit(cwd, ['ls-files', '-z', '--', ...roots])));
  const untracked = splitNull(
    runGit(cwd, ['ls-files', '--others', '--exclude-standard', '-z', '--', ...roots]),
  );
  const staged = parseNameStatus(
    runGit(cwd, ['diff', '--cached', '--no-renames', '--name-status', '-z', 'HEAD', '--', ...roots]),
  );
  const unstaged = parseNameStatus(
    runGit(cwd, ['diff', '--no-renames', '--name-status', '-z', '--', ...roots]),
  );

  const errors = [];

  for (const { status, path: file } of staged) {
    errors.push(`staged vs HEAD (${status}): ${file}`);
  }
  for (const { status, path: file } of unstaged) {
    errors.push(`working tree differs from index (${status}): ${file}`);
  }

  for (const file of untracked) {
    if (expected.has(file)) {
      errors.push(`untracked expected bundle file (not checked in): ${file}`);
    } else {
      errors.push(`unexpected untracked file: ${file}`);
    }
  }

  for (const file of expected.keys()) {
    const fullPath = path.join(cwd, ...file.split('/'));
    const exists = fs.existsSync(fullPath) && fs.statSync(fullPath).isFile();
    if (!head.has(file)) errors.push(`missing from HEAD: ${file}`);
    if (!index.has(file)) errors.push(`missing from index: ${file}`);
    if (!exists) errors.push(`missing file: ${file}`);
  }

  const staleTracked = new Set();
  for (const file of head) {
    if (!expected.has(file)) staleTracked.add(file);
  }
  for (const file of index) {
    if (!expected.has(file)) staleTracked.add(file);
  }
  for (const file of [...staleTracked].sort()) {
    errors.push(`stale tracked file (should be deleted): ${file}`);
  }

  const uniqueErrors = [...new Set(errors)].sort();
  return { ok: uniqueErrors.length === 0, errors: uniqueErrors, checkedFiles: expected.size };
}

const isMain =
  process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isMain) {
  const result = checkSlotDrift();
  if (!result.ok) {
    console.error('Plugin web bundle drift detected:');
    for (const error of result.errors) console.error(`  - ${error}`);
    console.error('Run `pnpm -r build` and commit only the regenerated plugin bundle changes.');
    process.exit(1);
  }
  console.log(`OK: ${result.checkedFiles} checked-in plugin web bundle files match.`);
}
