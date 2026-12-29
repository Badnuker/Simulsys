import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin } from 'vite';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const embeddedOutDir = path.resolve(__dirname, '../../internal/panel/webui/dist');
const panelTarget = process.env.SIMULSYS_PANEL_URL || 'http://127.0.0.1:2077';

/**
 * Cleans stale files inside internal/panel/webui/dist before a production build
 * while preserving the tracked placeholder.txt file so `git status` remains clean
 * and `go:embed dist` always succeeds even without running Vite.
 */
function preserveGoEmbedPlaceholder(outDir: string): Plugin {
  const placeholderName = 'placeholder.txt';
  return {
    name: 'simulsys-preserve-go-embed-placeholder',
    apply: 'build',
    generateBundle() {
      this.emitFile({
        type: 'asset',
        fileName: 'assets/radix-ui-LICENSE.txt',
        source: fs.readFileSync(path.join(__dirname, 'node_modules/@radix-ui/react-dialog/LICENSE')),
      });
      for (const font of ['geist', 'geist-mono', 'jetbrains-mono', 'noto-sans-sc']) {
        this.emitFile({
          type: 'asset',
          fileName: `assets/${font}-LICENSE.txt`,
          source: fs.readFileSync(path.join(__dirname, 'node_modules/@fontsource-variable', font, 'LICENSE')),
        });
      }
    },
    buildStart() {
      if (!fs.existsSync(outDir)) {
        fs.mkdirSync(outDir, { recursive: true });
        return;
      }
      for (const entry of fs.readdirSync(outDir)) {
        if (entry === placeholderName) {
          continue;
        }
        fs.rmSync(path.join(outDir, entry), { recursive: true, force: true });
      }
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), preserveGoEmbedPlaceholder(embeddedOutDir)],
  server: {
    host: '127.0.0.1',
    port: 5173,
    proxy: {
      '/api': {
        target: panelTarget,
        changeOrigin: true,
      },
      '/data': {
        target: panelTarget,
        changeOrigin: true,
      },
      '/plugin-assets': {
        target: panelTarget,
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: embeddedOutDir,
    emptyOutDir: false,
    sourcemap: false,
  },
});
