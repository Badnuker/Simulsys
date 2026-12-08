import { copyFileSync, mkdirSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import * as esbuild from 'esbuild';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const outDir = path.resolve(__dirname, '../../../plugins/oi_coding/web/report-viewer');

mkdirSync(outDir, { recursive: true });

await esbuild.build({
  entryPoints: [path.join(__dirname, 'src/main.ts')],
  bundle: true,
  format: 'esm',
  target: 'es2022',
  minify: true,
  outfile: path.join(outDir, 'app.js'),
});

copyFileSync(path.join(__dirname, 'src/index.html'), path.join(outDir, 'index.html'));
copyFileSync(path.join(__dirname, 'src/style.css'), path.join(outDir, 'style.css'));

console.log(`Built oi-coding report_viewer -> ${outDir}`);
