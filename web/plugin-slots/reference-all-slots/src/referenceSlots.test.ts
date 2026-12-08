import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { WASM_ADD_BYTES, runOfflineWasmAdd } from './wasmAdd';

const __dirname = path.dirname(fileURLToPath(import.meta.url));

describe('reference-all-slots offline package contract', () => {
  it('instantiates and executes the minimal offline WASM module', async () => {
    expect(WASM_ADD_BYTES.byteLength).toBe(41);
    expect(await runOfflineWasmAdd(19, 23)).toBe(42);
    expect(await runOfflineWasmAdd(-5, 12)).toBe(7);
  });

  it('declares all three ui_slots with needs_wasm: true on report_viewer', () => {
    const manifestPath = path.resolve(__dirname, '../manifest.json');
    const manifest = JSON.parse(readFileSync(manifestPath, 'utf8')) as {
      plugin_id: string;
      version: string;
      plugin_api_version: string;
      ui_slots: Record<string, { entry: string; mode?: string; needs_wasm?: boolean }>;
    };

    expect(manifest.plugin_id).toBe('plugin.reference_slots');
    expect(manifest.version).toBe('1.0.0');
    expect(manifest.plugin_api_version).toBe('v1');
    expect(manifest.ui_slots.problem_editor.entry).toBe('problem-editor/index.html');
    expect(manifest.ui_slots.answer_input.entry).toBe('answer-input/index.html');
    expect(manifest.ui_slots.report_viewer).toEqual({
      entry: 'report-viewer/index.html',
      mode: 'augment',
      needs_wasm: true,
    });
  });
});
