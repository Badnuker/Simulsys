import { copyFileSync, mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as esbuild from 'esbuild';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const DEFAULT_PKG_ROOT = path.resolve(__dirname, '../../../testdata/reference_plugin_package');

const WASM_ADD_BYTES = new Uint8Array([
  0x00, 0x61, 0x73, 0x6d,
  0x01, 0x00, 0x00, 0x00,
  0x01, 0x07, 0x01, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7f,
  0x03, 0x02, 0x01, 0x00,
  0x07, 0x07, 0x01, 0x03, 0x61, 0x64, 0x64, 0x00, 0x00,
  0x0a, 0x09, 0x01, 0x07, 0x00, 0x20, 0x00, 0x20, 0x01, 0x6a, 0x0b,
]);

const slots = [
  {
    dir: 'problem-editor',
    entry: 'src/problemEditor.ts',
    title: 'Reference Problem Editor Slot',
    testId: 'ref-slot-problem-editor',
  },
  {
    dir: 'answer-input',
    entry: 'src/answerInput.ts',
    title: 'Reference Answer Input Slot',
    testId: 'ref-slot-answer-input',
  },
  {
    dir: 'report-viewer',
    entry: 'src/reportViewer.ts',
    title: 'Reference Report Viewer Slot',
    testId: 'ref-slot-report-viewer',
  },
];

export async function buildReferencePluginPackage({
  pkgRoot = DEFAULT_PKG_ROOT,
  srcRoot = __dirname,
} = {}) {
  const webRoot = path.join(pkgRoot, 'web');

  mkdirSync(webRoot, { recursive: true });
  copyFileSync(path.join(srcRoot, 'manifest.json'), path.join(pkgRoot, 'manifest.json'));

  for (const slot of slots) {
    const outDir = path.join(webRoot, slot.dir);
    mkdirSync(outDir, { recursive: true });

    await esbuild.build({
      entryPoints: [path.join(srcRoot, slot.entry)],
      bundle: true,
      format: 'esm',
      target: 'es2022',
      minify: true,
      outfile: path.join(outDir, 'app.js'),
    });

    copyFileSync(path.join(srcRoot, 'src/style.css'), path.join(outDir, 'style.css'));

    const html = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>${slot.title}</title>
    <link rel="stylesheet" href="./style.css" />
  </head>
  <body>
    <main id="app" data-testid="${slot.testId}"></main>
    <script type="module" src="./app.js"></script>
  </body>
</html>
`;
    writeFileSync(path.join(outDir, 'index.html'), html, 'utf8');
  }

  // Emit the matching .wasm binary artifact for /plugin-assets/.../add.wasm MIME verification.
  writeFileSync(path.join(webRoot, 'report-viewer/add.wasm'), WASM_ADD_BYTES);
  return pkgRoot;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const pkgRoot = await buildReferencePluginPackage();
  console.log(`Built reference all-slots Plugin Package -> ${pkgRoot}`);
}
