import {
  createPluginBridge,
  type InitMessage,
  type PluginLocale,
  type PluginSlotMode,
  type PluginTheme,
  type UpdateContextMessage,
} from '@simulsys/plugin-bridge-sdk';

interface DatasetFileSummary {
  path: string;
  size_bytes: number;
  mode?: string;
  sha256?: string;
}

interface DatasetSummaryLike {
  dataset_digest?: string;
  file_count?: number;
  total_bytes?: number;
  files?: DatasetFileSummary[];
}

interface ProblemEditorPayload {
  problem_config?: Record<string, unknown>;
  dataset_files_summary?: DatasetSummaryLike | null;
}

const app = document.getElementById('app') as HTMLElement;

let locale: PluginLocale = 'zh-CN';
let theme: PluginTheme = 'light';
let mode: PluginSlotMode = 'edit';
let config: Record<string, unknown> = { prompt_note: '', max_points: 100 };
let datasetSummary: DatasetSummaryLike | null = null;
let initialized = false;

const bridge = createPluginBridge({
  onInit(msg: InitMessage) {
    initialized = true;
    locale = msg.locale;
    theme = msg.theme;
    mode = msg.mode;
    applyPayload(msg.payload);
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

bridge.observeResize(app);

function applyPayload(raw: unknown): void {
  const payload = (raw && typeof raw === 'object' ? raw : {}) as ProblemEditorPayload;
  if (payload.problem_config && typeof payload.problem_config === 'object') {
    config = { ...payload.problem_config };
  }
  if ('dataset_files_summary' in payload) {
    datasetSummary = payload.dataset_files_summary ?? null;
  }
}

function render(): void {
  const zh = locale !== 'en-US';
  app.replaceChildren();

  if (!initialized) {
    const p = document.createElement('div');
    p.className = 'muted';
    p.textContent = zh ? '等待宿主初始化 problem_editor...' : 'Waiting for problem_editor INIT...';
    app.appendChild(p);
    return;
  }

  const head = document.createElement('div');
  head.className = 'row';
  const title = document.createElement('strong');
  title.textContent = zh ? '参考题目配置槽位 (problem_editor)' : 'Reference Problem Editor Slot';
  const ctxBadge = document.createElement('span');
  ctxBadge.className = 'badge mono';
  ctxBadge.setAttribute('data-testid', 'ref-editor-context');
  ctxBadge.textContent = `theme=${theme} locale=${locale} mode=${mode}`;
  head.append(title, ctxBadge);
  app.appendChild(head);

  // Dataset summary card
  const dsCard = document.createElement('div');
  dsCard.className = 'card';
  dsCard.setAttribute('data-testid', 'ref-dataset-summary');
  const dsTitle = document.createElement('strong');
  const files = datasetSummary?.files ?? [];
  dsTitle.textContent = zh
    ? `只读数据包摘要 (${datasetSummary?.file_count ?? files.length} 个文件)`
    : `Read-only dataset_files_summary (${datasetSummary?.file_count ?? files.length} files)`;
  dsCard.appendChild(dsTitle);

  if (files.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'muted';
    empty.textContent = zh ? '暂无数据包文件' : 'No dataset files uploaded';
    dsCard.appendChild(empty);
  } else {
    const pre = document.createElement('pre');
    pre.className = 'code-block';
    pre.textContent = files
      .map((f) => `${f.path} (${f.size_bytes} B${f.mode ? `, ${f.mode}` : ''})`)
      .join('\n');
    dsCard.appendChild(pre);
  }
  app.appendChild(dsCard);

  // Config editor card
  const formCard = document.createElement('div');
  formCard.className = 'card';

  const noteLabel = document.createElement('label');
  noteLabel.textContent = zh ? '题面附加说明 (prompt_note)' : 'Prompt Note (prompt_note)';
  const noteInput = document.createElement('input');
  noteInput.className = 'input';
  noteInput.setAttribute('data-testid', 'ref-prompt-note-input');
  noteInput.value = typeof config.prompt_note === 'string' ? config.prompt_note : '';
  noteInput.disabled = mode !== 'edit';
  noteInput.addEventListener('input', () => {
    config = { ...config, prompt_note: noteInput.value };
    bridge.emitChange(config);
  });
  noteLabel.appendChild(noteInput);

  const ptsLabel = document.createElement('label');
  ptsLabel.textContent = zh ? '满分 (max_points)' : 'Max Points (max_points)';
  const ptsInput = document.createElement('input');
  ptsInput.className = 'input mono';
  ptsInput.type = 'number';
  ptsInput.setAttribute('data-testid', 'ref-max-points-input');
  ptsInput.value = String(typeof config.max_points === 'number' ? config.max_points : 100);
  ptsInput.disabled = mode !== 'edit';
  ptsInput.addEventListener('input', () => {
    config = { ...config, max_points: Number(ptsInput.value) };
    bridge.emitChange(config);
  });
  ptsLabel.appendChild(ptsInput);

  const fileLabel = document.createElement('label');
  fileLabel.textContent = zh ? '关联数据包文件 (selected_dataset_file)' : 'Dataset File (selected_dataset_file)';
  const fileSelect = document.createElement('select');
  fileSelect.className = 'select mono';
  fileSelect.setAttribute('data-testid', 'ref-dataset-file-select');
  fileSelect.disabled = mode !== 'edit';
  const noneOpt = document.createElement('option');
  noneOpt.value = '';
  noneOpt.textContent = zh ? '-- 未选择 --' : '-- None --';
  fileSelect.appendChild(noneOpt);
  for (const f of files) {
    const opt = document.createElement('option');
    opt.value = f.path;
    opt.textContent = f.path;
    if (config.selected_dataset_file === f.path) opt.selected = true;
    fileSelect.appendChild(opt);
  }
  fileSelect.addEventListener('change', () => {
    const next = { ...config };
    if (fileSelect.value) {
      next.selected_dataset_file = fileSelect.value;
    } else {
      delete next.selected_dataset_file;
    }
    config = next;
    bridge.emitChange(config);
  });
  fileLabel.appendChild(fileSelect);

  const actions = document.createElement('div');
  actions.className = 'row';
  const invalidBtn = document.createElement('button');
  invalidBtn.type = 'button';
  invalidBtn.className = 'btn btn-danger';
  invalidBtn.setAttribute('data-testid', 'ref-emit-invalid-schema');
  invalidBtn.disabled = mode !== 'edit';
  invalidBtn.textContent = zh ? '发送非法 Schema 值（验证宿主二次校验）' : 'Emit Invalid Schema Value';
  invalidBtn.addEventListener('click', () => {
    const invalid = { prompt_note: '', max_points: -5 };
    config = invalid;
    bridge.emitChange(invalid);
    bridge.flushChange();
  });
  actions.appendChild(invalidBtn);

  formCard.append(noteLabel, ptsLabel, fileLabel, actions);
  app.appendChild(formCard);

  bridge.reportResize(Math.ceil(app.scrollHeight));
}

render();
