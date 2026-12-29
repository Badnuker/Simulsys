import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';

import { checkSlotDrift, SLOT_BUNDLES } from './check-slot-drift.mjs';
import { buildOiCodingReportViewer } from '../web/plugin-slots/oi-coding-report-viewer/build.mjs';
import { buildReferencePluginPackage } from '../web/plugin-slots/reference-all-slots/build.mjs';

function git(cwd, args) {
  return execFileSync('git', ['-c', 'core.quotepath=false', ...args], {
    cwd,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
}

function writeFile(root, relative, content) {
  const fullPath = path.join(root, ...relative.split('/'));
  fs.mkdirSync(path.dirname(fullPath), { recursive: true });
  fs.writeFileSync(fullPath, content);
}

function makeRepo(t) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'simulsys-slot-drift-'));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));

  git(root, ['init', '-q']);
  git(root, ['config', 'user.email', 'slot-drift@example.test']);
  git(root, ['config', 'user.name', 'Slot Drift Test']);

  writeFile(root, '.gitignore', '*.map\n');
  writeFile(root, 'unrelated.txt', 'unrelated\n');
  writeFile(root, 'plugins/oi_coding/web/report-viewer/app.js', '// app\n');
  writeFile(root, 'plugins/oi_coding/web/report-viewer/index.html', '<!doctype html>\n');
  writeFile(root, 'plugins/oi_coding/web/report-viewer/style.css', 'body {}\n');
  for (const bundle of SLOT_BUNDLES.slice(1)) {
    for (const file of bundle.files) {
      writeFile(root, `${bundle.root}/${file}`, `${file}\n`);
    }
  }
  git(root, ['add', '-A']);
  git(root, ['commit', '-q', '-m', 'initial']);

  return root;
}

test('clean checked-in bundles pass, including unrelated working tree changes', (t) => {
  const root = makeRepo(t);
  writeFile(root, 'unrelated.txt', 'changed\n');
  writeFile(root, 'unrelated-new.txt', 'new\n');
  writeFile(root, 'other/notes.txt', 'notes\n');

  const result = checkSlotDrift({ cwd: root });
  assert.deepEqual(result.errors, []);
  assert.equal(result.ok, true);
  assert.equal(result.checkedFiles, 14);
});

test('modified bundle file is reported', (t) => {
  const root = makeRepo(t);
  writeFile(root, 'plugins/oi_coding/web/report-viewer/app.js', '// changed\n');

  const result = checkSlotDrift({ cwd: root });
  assert.equal(result.ok, false);
  assert.ok(
    result.errors.some(
      (error) =>
        error.includes('working tree differs from index') &&
        error.includes('plugins/oi_coding/web/report-viewer/app.js'),
    ),
  );
});

test('newly generated nonignored file is reported but ignored files are not', (t) => {
  const root = makeRepo(t);
  writeFile(root, 'plugins/oi_coding/web/report-viewer/extra.js', '// extra\n');
  writeFile(root, 'plugins/oi_coding/web/report-viewer/app.js.map', '{}\n');

  const result = checkSlotDrift({ cwd: root });
  assert.equal(result.ok, false);
  assert.ok(
    result.errors.some(
      (error) =>
        error === 'unexpected untracked file: plugins/oi_coding/web/report-viewer/extra.js',
    ),
  );
  assert.ok(!result.errors.some((error) => error.includes('app.js.map')));
});

test('staged changes against HEAD are reported even when worktree matches index', (t) => {
  const root = makeRepo(t);
  const relative = 'plugins/oi_coding/web/report-viewer/style.css';
  const original = fs.readFileSync(path.join(root, ...relative.split('/')), 'utf8');
  writeFile(root, relative, 'body { color: red; }\n');
  git(root, ['add', relative]);
  writeFile(root, relative, original);

  const result = checkSlotDrift({ cwd: root });
  assert.equal(result.ok, false);
  assert.ok(
    result.errors.some(
      (error) =>
        error.includes('staged vs HEAD (M)') &&
        error.includes('plugins/oi_coding/web/report-viewer/style.css'),
    ),
  );
});

test('missing checked-in bundle file is reported', (t) => {
  const root = makeRepo(t);
  const relative = 'testdata/reference_plugin_package/web/report-viewer/add.wasm';
  fs.rmSync(path.join(root, ...relative.split('/')));

  const result = checkSlotDrift({ cwd: root });
  assert.equal(result.ok, false);
  assert.ok(result.errors.includes(`missing file: ${relative}`));
});

test('stale tracked files are reported without deleting user files', (t) => {
  const root = makeRepo(t);
  const stale = 'plugins/oi_coding/web/old-slot/app.js';
  writeFile(root, stale, '// stale\n');
  git(root, ['add', stale]);
  git(root, ['commit', '-q', '-m', 'stale bundle']);

  const result = checkSlotDrift({ cwd: root });
  assert.equal(result.ok, false);
  assert.ok(
    result.errors.includes(`stale tracked file (should be deleted): ${stale}`),
  );
  assert.equal(fs.existsSync(path.join(root, ...stale.split('/'))), true);
});

function listFiles(root, current = root, files = []) {
  for (const entry of fs.readdirSync(current, { withFileTypes: true })) {
    const fullPath = path.join(current, entry.name);
    if (entry.isDirectory()) {
      listFiles(root, fullPath, files);
    } else {
      const relative = path.relative(root, fullPath).split(path.sep).join('/');
      files.push(relative);
    }
  }
  return files.sort();
}

function readTree(root) {
  const tree = new Map();
  for (const file of listFiles(root)) {
    tree.set(file, fs.readFileSync(path.join(root, ...file.split('/'))));
  }
  return tree;
}

test('slot builds are repeatable across output directories and use LF newlines', async (t) => {
  const tempRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'simulsys-slot-build-'));
  t.after(() => fs.rmSync(tempRoot, { recursive: true, force: true }));

  const oiSrc = path.join(tempRoot, 'oi-src');
  writeFile(oiSrc, 'main.ts', "console.log('slot');\n");
  writeFile(oiSrc, 'index.html', '<!doctype html>\n');
  writeFile(oiSrc, 'style.css', 'body {}\n');

  const referenceSrc = path.join(tempRoot, 'reference-src');
  writeFile(referenceSrc, 'manifest.json', '{"plugin_id":"fixture"}\n');
  writeFile(referenceSrc, 'src/problemEditor.ts', "console.log('problem-editor');\n");
  writeFile(referenceSrc, 'src/answerInput.ts', "console.log('answer-input');\n");
  writeFile(referenceSrc, 'src/reportViewer.ts', "console.log('report-viewer');\n");
  writeFile(referenceSrc, 'src/style.css', 'body {}\n');

  const firstRoot = path.join(tempRoot, 'first');
  const secondRoot = path.join(tempRoot, 'second');

  await buildOiCodingReportViewer({ webRoot: path.join(firstRoot, 'oi'), srcRoot: oiSrc });
  await buildReferencePluginPackage({ pkgRoot: path.join(firstRoot, 'reference'), srcRoot: referenceSrc });
  await buildOiCodingReportViewer({ webRoot: path.join(secondRoot, 'oi'), srcRoot: oiSrc });
  await buildReferencePluginPackage({ pkgRoot: path.join(secondRoot, 'reference'), srcRoot: referenceSrc });

  const referenceFiles = [
    ...SLOT_BUNDLES[1].files,
    ...SLOT_BUNDLES[2].files.map((file) => `web/${file}`),
  ];

  const targets = [
    { dir: 'oi', files: SLOT_BUNDLES[0].files },
    { dir: 'reference', files: referenceFiles },
  ];

  for (const { dir, files } of targets) {
    const firstTree = readTree(path.join(firstRoot, dir));
    const secondTree = readTree(path.join(secondRoot, dir));

    assert.deepEqual([...firstTree.keys()], files);
    assert.deepEqual([...secondTree.keys()], files);
    for (const file of files) {
      assert.ok(
        firstTree.get(file).equals(secondTree.get(file)),
        `${dir}/${file} is not byte-for-byte repeatable`,
      );
      if (/\.(?:js|html|css|json)$/.test(file)) {
        assert.ok(
          !firstTree.get(file).includes(0x0d),
          `${dir}/${file} contains non-LF newline bytes`,
        );
      }
    }
  }
});

