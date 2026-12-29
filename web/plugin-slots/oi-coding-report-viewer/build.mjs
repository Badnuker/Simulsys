import { copyFileSync, mkdirSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as esbuild from 'esbuild';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const DEFAULT_WEB_ROOT = path.resolve(__dirname, '../../../plugins/oi_coding/web');

export async function buildOiCodingReportViewer({
  webRoot = DEFAULT_WEB_ROOT,
  srcRoot = path.join(__dirname, 'src'),
} = {}) {
  const outDir = path.join(webRoot, 'report-viewer');
  mkdirSync(outDir, { recursive: true });

  await esbuild.build({
    entryPoints: [path.join(srcRoot, 'main.ts')],
    bundle: true,
    format: 'esm',
    target: 'es2022',
    minify: true,
    outfile: path.join(outDir, 'app.js'),
  });

  copyFileSync(path.join(srcRoot, 'index.html'), path.join(outDir, 'index.html'));
  copyFileSync(path.join(srcRoot, 'style.css'), path.join(outDir, 'style.css'));
  return outDir;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const outDir = await buildOiCodingReportViewer();
  console.log(`Built oi-coding report_viewer -> ${outDir}`);
}
