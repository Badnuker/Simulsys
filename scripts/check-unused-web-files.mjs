#!/usr/bin/env node
// Checks that every non-entry, non-test .ts/.tsx file under web/spa/src/ is imported
// by at least one other file in web/spa/src/. Zero external dependencies.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const spaSrcDir = path.join(rootDir, 'web', 'spa', 'src');

const ENTRY_FILES = new Set([
  path.normalize('main.tsx'),
  path.normalize('test/setup.ts'),
]);

function walk(dir, acc = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walk(full, acc);
    } else if (/\.(ts|tsx)$/.test(entry.name) && !entry.name.endsWith('.d.ts')) {
      acc.push(full);
    }
  }
  return acc;
}

const allFiles = walk(spaSrcDir);
const imported = new Set();

const importRe = /(?:from\s+|import\s*\(\s*|import\s+)['"]([^'"]+)['"]/g;

function resolveLocal(fromFile, spec) {
  if (!spec.startsWith('.')) return null;
  const base = path.resolve(path.dirname(fromFile), spec);
  const candidates = [
    base,
    `${base}.ts`,
    `${base}.tsx`,
    path.join(base, 'index.ts'),
    path.join(base, 'index.tsx'),
  ];
  for (const c of candidates) {
    if (fs.existsSync(c) && fs.statSync(c).isFile()) {
      return path.normalize(c);
    }
  }
  return null;
}

for (const file of allFiles) {
  const src = fs.readFileSync(file, 'utf8');
  for (const m of src.matchAll(importRe)) {
    const resolved = resolveLocal(file, m[1]);
    if (resolved) imported.add(resolved);
  }
}

const unused = [];
for (const file of allFiles) {
  const rel = path.normalize(path.relative(spaSrcDir, file));
  if (ENTRY_FILES.has(rel) || /\.test\.(ts|tsx)$/.test(rel)) continue;
  if (!imported.has(path.normalize(file))) {
    unused.push(path.relative(rootDir, file).replaceAll('\\', '/'));
  }
}

if (unused.length > 0) {
  console.error('Unreferenced files in web/spa/src/:');
  for (const f of unused) console.error(`  - ${f}`);
  process.exit(1);
}
console.log(`OK: all ${allFiles.length} web/spa/src files are referenced.`);
