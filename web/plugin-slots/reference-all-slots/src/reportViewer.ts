import {
  createPluginBridge,
  type InitMessage,
  type PluginLocale,
  type PluginSlotMode,
  type PluginTheme,
  type UpdateContextMessage,
} from '@simulsys/plugin-bridge-sdk';
import { runOfflineWasmAdd } from './wasmAdd';

interface ArtifactItem {
  artifact_id?: string;
  name: string;
  sha256: string;
  size_bytes: number;
}

interface ReportPayload {
  report?: {
    verdict?: string | null;
    artifacts?: ArtifactItem[];
  } | null;
}

const CHUNK_BYTES = 1024;
const app = document.getElementById('app') as HTMLElement;
const params = new URLSearchParams(window.location.search);
const simulateMode = params.get('simulate');

let locale: PluginLocale = 'zh-CN';
let theme: PluginTheme = 'light';
let mode: PluginSlotMode = 'readonly';
let artifacts: ArtifactItem[] = [];
let selectedArtifact = '';
let chunkPreview = '';
let chunkOffset = 0;
let chunkTotal = 0;
let chunkError = '';
let wasmStatus = 'pending';
let initialized = false;

// Controllable 5s timeout simulation: when ?simulate=timeout, intentionally withhold READY.
const bridge =
  simulateMode === 'timeout'
    ? null
    : createPluginBridge({
        onInit(msg: InitMessage) {
          initialized = true;
          locale = msg.locale;
          theme = msg.theme;
          mode = msg.mode;
          applyPayload(msg.payload);
          if (simulateMode === 'error') {
            bridge?.reportError('SIMULATED_FATAL', 'Simulated runtime error via ?simulate=error');
            return;
          }
          void verifyOfflineWasm();
          render();
        },
        onUpdateContext(msg: UpdateContextMessage) {
          if (msg.locale) locale = msg.locale;
          if (msg.theme) theme = msg.theme;
          if (msg.mode) mode = msg.mode;
          if (msg.payload !== undefined) applyPayload(msg.payload);
          render();
        },
      });

bridge?.observeResize(app);

function applyPayload(raw: unknown): void {
  const payload = (raw && typeof raw === 'object' ? raw : {}) as ReportPayload;
  artifacts = Array.isArray(payload.report?.artifacts) ? payload.report.artifacts : [];
  if (artifacts.length > 0 && !selectedArtifact) {
    selectedArtifact = artifacts[0].artifact_id || artifacts[0].name || artifacts[0].sha256;
  }
}

async function verifyOfflineWasm(): Promise<void> {
  try {
    const sum = await runOfflineWasmAdd(19, 23);
    wasmStatus = `WASM OK: 19 + 23 = ${sum}`;
  } catch (err) {
    wasmStatus = `WASM ERR: ${err instanceof Error ? err.message : String(err)}`;
  }
  render();
}

async function readNextChunk(reset: boolean): Promise<void> {
  if (!bridge || !selectedArtifact) return;
  chunkError = '';
  const nextOffset = reset ? 0 : chunkOffset;
  try {
    const res = await bridge.readArtifact(selectedArtifact, {
      offset: nextOffset,
      length: CHUNK_BYTES,
    });
    const decoded = new TextDecoder('utf-8', { fatal: false }).decode(new Uint8Array(res.buffer));
    chunkPreview = reset ? decoded : chunkPreview + decoded;
    chunkOffset = res.offset + res.buffer.byteLength;
    chunkTotal = res.total_bytes;
  } catch (err) {
    chunkError = err instanceof Error ? err.message : String(err);
  }
  render();
}

function render(): void {
  const zh = locale !== 'en-US';
  app.replaceChildren();

  if (simulateMode === 'timeout') {
    const p = document.createElement('div');
    p.className = 'muted mono';
    p.setAttribute('data-testid', 'ref-timeout-sim');
    p.textContent = 'Simulating 5s handshake timeout (READY intentionally suppressed)...';
    app.appendChild(p);
    return;
  }

  if (!initialized) {
    const p = document.createElement('div');
    p.className = 'muted';
    p.textContent = zh ? '等待宿主初始化 report_viewer...' : 'Waiting for report_viewer INIT...';
    app.appendChild(p);
    return;
  }

  const head = document.createElement('div');
  head.className = 'row';
  const title = document.createElement('strong');
  title.textContent = zh
    ? '参考评测报告槽位 (report_viewer + needs_wasm)'
    : 'Reference Report Viewer Slot (needs_wasm)';
  const ctxBadge = document.createElement('span');
  ctxBadge.className = 'badge mono';
  ctxBadge.setAttribute('data-testid', 'ref-report-context');
  ctxBadge.textContent = `origin=${window.origin} theme=${theme} locale=${locale} mode=${mode}`;
  head.append(title, ctxBadge);
  app.appendChild(head);

  // Offline WASM verification card
  const wasmCard = document.createElement('div');
  wasmCard.className = 'card';
  const wasmRow = document.createElement('div');
  wasmRow.className = 'row';
  const wasmLabel = document.createElement('strong');
  wasmLabel.textContent = zh ? '离线 WASM 执行校验' : 'Offline WASM Verification';
  const wasmBadge = document.createElement('span');
  wasmBadge.className = wasmStatus.startsWith('WASM OK') ? 'badge badge-ok mono' : 'badge badge-err mono';
  wasmBadge.setAttribute('data-testid', 'ref-wasm-result');
  wasmBadge.textContent = wasmStatus;
  wasmRow.append(wasmLabel, wasmBadge);
  wasmCard.appendChild(wasmRow);
  app.appendChild(wasmCard);

  // readArtifact Range chunking card
  const artCard = document.createElement('div');
  artCard.className = 'card';
  const artHead = document.createElement('div');
  artHead.className = 'row';
  const artTitle = document.createElement('strong');
  artTitle.textContent = zh ? '产物 Range 分块读取 (readArtifact)' : 'Artifact Range Chunk Reader';
  artHead.appendChild(artTitle);

  if (artifacts.length > 0) {
    const controls = document.createElement('div');
    controls.className = 'row';
    const sel = document.createElement('select');
    sel.className = 'select mono';
    sel.style.width = 'auto';
    for (const a of artifacts) {
      const key = a.artifact_id || a.name || a.sha256;
      const opt = document.createElement('option');
      opt.value = key;
      opt.textContent = `${a.name} (${a.size_bytes} B)`;
      if (key === selectedArtifact) opt.selected = true;
      sel.appendChild(opt);
    }
    sel.addEventListener('change', () => {
      selectedArtifact = sel.value;
      chunkOffset = 0;
      chunkTotal = 0;
      chunkPreview = '';
      render();
    });

    const readBtn = document.createElement('button');
    readBtn.type = 'button';
    readBtn.className = 'btn btn-primary';
    readBtn.setAttribute('data-testid', 'ref-read-artifact-btn');
    readBtn.textContent =
      chunkOffset > 0 && chunkOffset < chunkTotal
        ? zh
          ? '读取下一块'
          : 'Read Next Chunk'
        : zh
          ? '分块读取'
          : 'Read Chunk';
    readBtn.addEventListener('click', () => {
      const shouldReset = chunkOffset === 0 || chunkOffset >= chunkTotal;
      void readNextChunk(shouldReset);
    });
    controls.append(sel, readBtn);
    artHead.appendChild(controls);
  }
  artCard.appendChild(artHead);

  if (chunkError) {
    const errEl = document.createElement('div');
    errEl.className = 'badge badge-err mono';
    errEl.setAttribute('data-testid', 'ref-artifact-error');
    errEl.textContent = chunkError;
    artCard.appendChild(errEl);
  }
  if (chunkPreview || chunkTotal > 0) {
    const progress = document.createElement('div');
    progress.className = 'muted mono';
    progress.setAttribute('data-testid', 'ref-artifact-progress');
    progress.textContent = `bytes: ${chunkOffset} / ${chunkTotal}`;
    const pre = document.createElement('pre');
    pre.className = 'code-block';
    pre.setAttribute('data-testid', 'ref-artifact-preview');
    pre.textContent = chunkPreview;
    artCard.append(progress, pre);
  } else if (artifacts.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'muted';
    empty.textContent = zh ? '当前报告无可见产物' : 'No visible artifacts in report';
    artCard.appendChild(empty);
  }
  app.appendChild(artCard);

  // Controllable fallback triggers
  const faultCard = document.createElement('div');
  faultCard.className = 'card';
  const faultRow = document.createElement('div');
  faultRow.className = 'row';
  const faultTitle = document.createElement('strong');
  faultTitle.textContent = zh ? '可控故障降级开关' : 'Controllable Fallback Triggers';

  const errBtn = document.createElement('button');
  errBtn.type = 'button';
  errBtn.className = 'btn btn-danger';
  errBtn.setAttribute('data-testid', 'ref-trigger-error');
  errBtn.textContent = zh ? '触发运行时 ERROR 降级' : 'Trigger Runtime ERROR Fallback';
  errBtn.addEventListener('click', () => {
    bridge?.reportError('SIMULATED_FATAL', 'Simulated unrecoverable slot error');
  });

  faultRow.append(faultTitle, errBtn);
  const hint = document.createElement('div');
  hint.className = 'muted mono';
  hint.textContent = 'Timeout switch: load entry with ?simulate=timeout | Error switch: button or ?simulate=error';
  faultCard.append(faultRow, hint);
  app.appendChild(faultCard);

  bridge?.reportResize(Math.ceil(app.scrollHeight));
}

render();
