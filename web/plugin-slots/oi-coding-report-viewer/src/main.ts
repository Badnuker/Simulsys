import {
  createPluginBridge,
  type InitMessage,
  type PluginLocale,
  type UpdateContextMessage,
} from '@simulsys/plugin-bridge-sdk';
import { getMessages, type Messages } from './i18n';
import {
  extractCaseSummaries,
  findInteractiveLogArtifacts,
  hasInteractiveData,
  parseInteractiveLog,
  type ArtifactLike,
  type GradeReportLike,
  type InteractiveCaseSummary,
  type ReportPayloadLike,
  type TimelineSectionKind,
} from './interactiveLog';

const CHUNK_SIZE_BYTES = 64 * 1024; // 64 KiB per Range request

interface LogLoadState {
  artifactKey: string;
  totalBytes: number;
  loadedBytes: number;
  text: string;
  loading: boolean;
  error: string | null;
}

const app = document.getElementById('app') as HTMLElement;

let locale: PluginLocale = 'zh-CN';
let report: GradeReportLike | null = null;
let selectedArtifactKey = '';
let showRaw = false;
let initialized = false;
let logState: LogLoadState | null = null;
let readSeq = 0;

const bridge = createPluginBridge({
  onInit(msg: InitMessage) {
    initialized = true;
    locale = msg.locale;
    applyPayload(msg.payload);
  },
  onUpdateContext(msg: UpdateContextMessage) {
    if (msg.locale) {
      locale = msg.locale;
    }
    if (msg.payload !== undefined) {
      applyPayload(msg.payload);
      return;
    }
    render();
  },
});

bridge.observeResize(app);

function artifactKeyOf(art: ArtifactLike): string {
  return art.artifact_id || art.name || art.sha256;
}

function applyPayload(raw: unknown): void {
  const payload = (raw && typeof raw === 'object' ? raw : {}) as ReportPayloadLike;
  const nextReport = payload.report ?? null;
  report = nextReport;

  const interactiveLogs = findInteractiveLogArtifacts(nextReport);
  if (interactiveLogs.length === 0) {
    selectedArtifactKey = '';
    logState = null;
    render();
    return;
  }

  const stillExists = interactiveLogs.some((a) => artifactKeyOf(a) === selectedArtifactKey);
  if (!stillExists) {
    selectedArtifactKey = artifactKeyOf(interactiveLogs[0]);
    logState = null;
    void loadLogChunk(selectedArtifactKey, 0, false);
  } else {
    render();
  }
}

async function loadLogChunk(artifactKey: string, offset: number, append: boolean): Promise<void> {
  const seq = ++readSeq;
  const prevText = append && logState && logState.artifactKey === artifactKey ? logState.text : '';
  const prevTotal = append && logState && logState.artifactKey === artifactKey ? logState.totalBytes : 0;
  const prevLoaded = append && logState && logState.artifactKey === artifactKey ? logState.loadedBytes : 0;

  logState = {
    artifactKey,
    totalBytes: prevTotal,
    loadedBytes: prevLoaded,
    text: prevText,
    loading: true,
    error: null,
  };
  render();

  try {
    const res = await bridge.readArtifact(artifactKey, {
      offset,
      length: CHUNK_SIZE_BYTES,
    });
    if (seq !== readSeq) return;
    const decoded = new TextDecoder('utf-8', { fatal: false }).decode(new Uint8Array(res.buffer));
    logState = {
      artifactKey,
      totalBytes: res.total_bytes,
      loadedBytes: res.offset + res.buffer.byteLength,
      text: prevText + decoded,
      loading: false,
      error: null,
    };
  } catch (err) {
    if (seq !== readSeq) return;
    const message = err instanceof Error ? err.message : String(err);
    logState = {
      artifactKey,
      totalBytes: prevTotal,
      loadedBytes: prevLoaded,
      text: prevText,
      loading: false,
      error: message,
    };
  }
  render();
}

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs?: Record<string, string>,
  text?: string,
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      node.setAttribute(k, v);
    }
  }
  if (text !== undefined) {
    node.textContent = text;
  }
  return node;
}

function verdictBadgeClass(verdict: string): string {
  if (verdict === 'Accepted') return 'badge badge-ok';
  if (verdict === 'Partial' || verdict === 'Skipped') return 'badge badge-warn';
  return 'badge badge-err';
}

function formatExitTriplet(
  order: number | null,
  code: number | null,
  signal: number | null,
): string {
  const o = order !== null ? `#${order}` : '-';
  const c = code !== null ? String(code) : '-';
  const s = signal !== null && signal > 0 ? `SIG${signal}` : signal === 0 ? '0' : '-';
  return `${o} / ${c} / ${s}`;
}

function formatFirstExited(side: InteractiveCaseSummary['firstExited'], m: Messages): string {
  switch (side) {
    case 'user':
      return m.firstUser;
    case 'interactor':
      return m.firstInteractor;
    case 'simultaneous':
      return m.firstSimultaneous;
    default:
      return m.firstUnknown;
  }
}

function sectionLabel(kind: TimelineSectionKind, m: Messages): string {
  switch (kind) {
    case 'meta':
      return m.sectionMeta;
    case 'user':
      return m.sectionUser;
    case 'interactor':
      return m.sectionInteractor;
    case 'stderr':
      return m.sectionStderr;
    case 'tout':
      return m.sectionTout;
    case 'truncated':
      return m.sectionTruncated;
  }
}

function renderCasesTable(cases: InteractiveCaseSummary[], interactive: boolean, m: Messages): HTMLElement {
  const wrap = el('div', { class: 'table-wrap' });
  const table = el('table');
  const thead = el('thead');
  const trHead = el('tr');

  const headers = interactive
    ? [
        m.colCaseId,
        m.colVerdict,
        m.colUserExit,
        m.colInteractorExit,
        m.colFirstExited,
        m.colDuration,
        m.colMemory,
      ]
    : [m.colCaseId, m.colVerdict, m.colDuration, m.colMemory];

  for (const h of headers) {
    trHead.appendChild(el('th', undefined, h));
  }
  thead.appendChild(trHead);
  table.appendChild(thead);

  const tbody = el('tbody');
  for (const row of cases) {
    const tr = el('tr');
    tr.appendChild(el('td', { class: 'mono' }, row.caseId));

    const tdVerdict = el('td');
    tdVerdict.appendChild(el('span', { class: verdictBadgeClass(row.verdict) }, row.verdict));
    tr.appendChild(tdVerdict);

    if (interactive) {
      tr.appendChild(
        el('td', { class: 'mono' }, formatExitTriplet(row.exitOrder, row.exitCode, row.signal)),
      );
      tr.appendChild(
        el(
          'td',
          { class: 'mono' },
          formatExitTriplet(
            row.interactorExitOrder,
            row.interactorExitCode,
            row.interactorSignal,
          ),
        ),
      );
      tr.appendChild(el('td', undefined, formatFirstExited(row.firstExited, m)));
    }

    const cpu = row.cpuTimeMs !== null ? `${row.cpuTimeMs}ms` : '-';
    const wall = row.clockTimeMs !== null ? `${row.clockTimeMs}ms` : '-';
    tr.appendChild(el('td', { class: 'mono' }, `${cpu} / ${wall}`));

    const mem = row.memoryPeakKb !== null ? `${row.memoryPeakKb} KB` : '-';
    tr.appendChild(el('td', { class: 'mono' }, mem));
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  wrap.appendChild(table);
  return wrap;
}

function render(): void {
  const m = getMessages(locale);
  app.replaceChildren();

  if (!initialized) {
    app.appendChild(el('div', { class: 'muted' }, m.waitingInit));
    return;
  }

  const cases = extractCaseSummaries(report);
  const interactiveLogs = findInteractiveLogArtifacts(report);
  const interactive = hasInteractiveData(report);

  // Standard non-interactive coding problem: keep compact & collapsed by default.
  if (!interactive) {
    const details = el('details', {
      class: 'compact-details',
      'data-testid': 'oi-standard-compact',
    });
    const summary = el('summary');
    summary.appendChild(el('span', undefined, m.compactSummary));
    summary.appendChild(el('span', { class: 'badge mono' }, `${cases.length}`));
    details.appendChild(summary);
    if (cases.length > 0) {
      const inner = el('div', { style: 'margin-top: 10px;' });
      inner.appendChild(renderCasesTable(cases, false, m));
      details.appendChild(inner);
    }
    details.addEventListener('toggle', () => {
      bridge.reportResize(Math.ceil(app.scrollHeight));
    });
    app.appendChild(details);
    bridge.reportResize(Math.ceil(app.scrollHeight));
    return;
  }

  // Header
  const header = el('div', { class: 'header-row' });
  header.appendChild(el('div', { class: 'title' }, m.titleInteractive));
  header.appendChild(
    el('span', { class: 'badge badge-accent mono' }, `cases=${cases.length} logs=${interactiveLogs.length}`),
  );
  app.appendChild(header);

  // Interactive Case Runs table
  if (cases.length > 0) {
    const casePanel = el('section', { class: 'panel', 'data-testid': 'oi-interactive-cases' });
    const head = el('div', { class: 'panel-head' });
    head.appendChild(el('strong', undefined, m.caseRunsTitle));
    head.appendChild(el('span', { class: 'badge mono' }, String(cases.length)));
    casePanel.appendChild(head);
    casePanel.appendChild(renderCasesTable(cases, true, m));
    app.appendChild(casePanel);
  }

  // Interactive Log Timeline
  const logPanel = el('section', { class: 'panel', 'data-testid': 'oi-interactive-timeline' });
  const logHead = el('div', { class: 'panel-head' });
  logHead.appendChild(el('strong', undefined, m.timelineTitle));

  const controls = el('div', { style: 'display:flex;align-items:center;gap:6px;flex-wrap:wrap;' });
  if (interactiveLogs.length > 0) {
    const select = el('select', { class: 'select mono', 'aria-label': m.selectLog });
    for (const art of interactiveLogs) {
      const key = artifactKeyOf(art);
      const opt = el('option', { value: key }, `${art.name} (${art.size_bytes} B)`);
      if (key === selectedArtifactKey) {
        opt.selected = true;
      }
      select.appendChild(opt);
    }
    select.addEventListener('change', () => {
      selectedArtifactKey = select.value;
      void loadLogChunk(selectedArtifactKey, 0, false);
    });
    controls.appendChild(select);

    const toggleBtn = el(
      'button',
      { type: 'button', class: 'btn', 'data-testid': 'oi-toggle-raw' },
      showRaw ? m.toggleTimeline : m.toggleRaw,
    );
    toggleBtn.addEventListener('click', () => {
      showRaw = !showRaw;
      render();
    });
    controls.appendChild(toggleBtn);
  }
  logHead.appendChild(controls);
  logPanel.appendChild(logHead);

  const body = el('div', { class: 'panel-body' });
  if (interactiveLogs.length === 0) {
    body.appendChild(el('div', { class: 'muted' }, m.noInteractiveLogs));
  } else if (!logState || (logState.loading && logState.text.length === 0)) {
    body.appendChild(el('div', { class: 'muted' }, m.loadingChunk));
  } else {
    if (logState.error) {
      body.appendChild(
        el('div', { class: 'error-banner' }, `${m.readFailed}: ${logState.error}`),
      );
    }

    const metaBar = el('div', {
      class: 'header-row',
      style: 'margin-bottom:8px;',
    });
    metaBar.appendChild(
      el(
        'span',
        { class: 'muted mono', 'data-testid': 'oi-chunk-progress' },
        `${m.bytesLoaded}: ${logState.loadedBytes} / ${logState.totalBytes} B`,
      ),
    );
    if (logState.loadedBytes < logState.totalBytes) {
      const moreBtn = el(
        'button',
        {
          type: 'button',
          class: 'btn btn-primary',
          'data-testid': 'oi-load-next-chunk',
        },
        logState.loading ? m.loadingChunk : m.loadNextChunk,
      );
      moreBtn.disabled = logState.loading;
      moreBtn.addEventListener('click', () => {
        if (logState) {
          void loadLogChunk(logState.artifactKey, logState.loadedBytes, true);
        }
      });
      metaBar.appendChild(moreBtn);
    }
    body.appendChild(metaBar);

    if (showRaw) {
      body.appendChild(el('pre', { class: 'code-block' }, logState.text));
    } else {
      const sections = parseInteractiveLog(logState.text);
      const timeline = el('div', { class: 'timeline' });
      for (const sec of sections) {
        const item = el('div', { class: `timeline-item kind-${sec.kind}` });
        item.appendChild(el('div', { class: 'timeline-label' }, sectionLabel(sec.kind, m)));
        item.appendChild(el('pre', { class: 'code-block' }, sec.lines.join('\n')));
        timeline.appendChild(item);
      }
      body.appendChild(timeline);
    }
  }

  logPanel.appendChild(body);
  app.appendChild(logPanel);
  bridge.reportResize(Math.ceil(app.scrollHeight));
}

render();
