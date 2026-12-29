import {
  createPluginBridge,
  type AttachmentRef,
  type InitMessage,
  type PluginLocale,
  type PluginSlotMode,
  type PluginTheme,
  type UpdateContextMessage,
} from '@simulsys/plugin-bridge-sdk';

interface AnswerInputPayload {
  value?: Record<string, unknown>;
  attachments?: AttachmentRef[];
}

const app = document.getElementById('app') as HTMLElement;

let locale: PluginLocale = 'zh-CN';
let theme: PluginTheme = 'light';
let mode: PluginSlotMode = 'edit';
let answerText = '';
let attachments: AttachmentRef[] = [];
let uploadStatus = '';
let uploadError = '';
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
  const payload = (raw && typeof raw === 'object' ? raw : {}) as AnswerInputPayload;
  if (payload.value) {
    answerText = typeof payload.value.answer_text === 'string' ? payload.value.answer_text : '';
  }
  if (Array.isArray(payload.attachments)) {
    attachments = [...payload.attachments];
  }
}

function emitCurrentChange(flush = false): void {
  bridge.emitChange({
    content: { answer_text: answerText },
    attachments,
  });
  if (flush) {
    bridge.flushChange();
  }
}

async function handleUploadGeneratedBlob(): Promise<void> {
  uploadError = '';
  uploadStatus = locale === 'en-US' ? 'Uploading blob...' : '正在上传二进制附件...';
  render();
  try {
    const body = `reference-answer-blob\nanswer_text=${answerText || '(empty)'}\n`;
    const bytes = new TextEncoder().encode(body);
    const ref = await bridge.uploadBlob({
      name: 'reference-sketch.txt',
      media_type: 'text/plain',
      buffer: bytes,
    });
    attachments = [...attachments, ref];
    uploadStatus = `Uploaded ${ref.name} (${ref.size_bytes} B, sha256=${ref.sha256.slice(0, 12)}...)`;
    emitCurrentChange(true);
  } catch (err) {
    uploadStatus = '';
    uploadError = err instanceof Error ? err.message : String(err);
  }
  render();
}

async function handlePickFile(): Promise<void> {
  uploadError = '';
  uploadStatus = locale === 'en-US' ? 'Opening host file picker...' : '正在打开宿主文件选择器...';
  render();
  try {
    const ref = await bridge.pickAndUploadFile({
      accept: '.txt,.json,.md,.png',
      max_bytes: 5 * 1024 * 1024,
    });
    attachments = [...attachments, ref];
    uploadStatus = `Uploaded ${ref.name} (${ref.size_bytes} B)`;
    emitCurrentChange(true);
  } catch (err) {
    uploadStatus = '';
    uploadError = err instanceof Error ? err.message : String(err);
  }
  render();
}

function render(): void {
  const zh = locale !== 'en-US';
  app.replaceChildren();

  if (!initialized) {
    const p = document.createElement('div');
    p.className = 'muted';
    p.textContent = zh ? '等待宿主初始化 answer_input...' : 'Waiting for answer_input INIT...';
    app.appendChild(p);
    return;
  }

  const head = document.createElement('div');
  head.className = 'row';
  const title = document.createElement('strong');
  title.textContent = zh ? '参考作答槽位 (answer_input)' : 'Reference Answer Input Slot';
  const ctxBadge = document.createElement('span');
  ctxBadge.className = 'badge mono';
  ctxBadge.setAttribute('data-testid', 'ref-answer-context');
  ctxBadge.textContent = `theme=${theme} locale=${locale} mode=${mode}`;
  head.append(title, ctxBadge);
  app.appendChild(head);

  const card = document.createElement('div');
  card.className = 'card';

  const label = document.createElement('label');
  label.textContent = zh ? '作答内容 (answer_text)' : 'Answer Text (answer_text)';
  const textarea = document.createElement('textarea');
  textarea.className = 'textarea';
  textarea.rows = 4;
  textarea.setAttribute('data-testid', 'ref-answer-textarea');
  textarea.value = answerText;
  textarea.disabled = mode !== 'edit';
  textarea.addEventListener('input', () => {
    answerText = textarea.value;
    emitCurrentChange(false);
  });
  label.appendChild(textarea);

  const btnRow = document.createElement('div');
  btnRow.className = 'row';

  const blobBtn = document.createElement('button');
  blobBtn.type = 'button';
  blobBtn.className = 'btn btn-primary';
  blobBtn.setAttribute('data-testid', 'ref-upload-blob-btn');
  blobBtn.disabled = mode !== 'edit';
  blobBtn.textContent = zh ? '通过 uploadBlob 上传附件' : 'Upload Blob Attachment';
  blobBtn.addEventListener('click', () => void handleUploadGeneratedBlob());

  const pickBtn = document.createElement('button');
  pickBtn.type = 'button';
  pickBtn.className = 'btn';
  pickBtn.setAttribute('data-testid', 'ref-pick-file-btn');
  pickBtn.disabled = mode !== 'edit';
  pickBtn.textContent = zh ? '选择本地文件上传' : 'Pick & Upload File';
  pickBtn.addEventListener('click', () => void handlePickFile());

  btnRow.append(blobBtn, pickBtn);
  card.append(label, btnRow);

  if (uploadStatus) {
    const ok = document.createElement('div');
    ok.className = 'badge badge-ok mono';
    ok.setAttribute('data-testid', 'ref-upload-status');
    ok.textContent = uploadStatus;
    card.appendChild(ok);
  }
  if (uploadError) {
    const errEl = document.createElement('div');
    errEl.className = 'badge badge-err mono';
    errEl.setAttribute('data-testid', 'ref-upload-error');
    errEl.textContent = uploadError;
    card.appendChild(errEl);
  }

  const listEl = document.createElement('pre');
  listEl.className = 'code-block';
  listEl.setAttribute('data-testid', 'ref-attachments-list');
  listEl.textContent =
    attachments.length > 0
      ? JSON.stringify(attachments, null, 2)
      : zh
        ? '暂无已上传附件'
        : 'No attachments uploaded yet';
  card.appendChild(listEl);

  app.appendChild(card);
  bridge.reportResize(Math.ceil(app.scrollHeight));
}

render();
