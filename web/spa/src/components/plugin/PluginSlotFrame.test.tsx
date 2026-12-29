import { DEFAULT_CHANGE_DEBOUNCE_MS, createPluginBridge, type PluginBridgeClient } from '@simulsys/plugin-bridge-sdk';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { submissionsApi } from '../../api/submissions';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import type { ArtifactRefReport } from '../../types/api';
import { validateAgainstJsonSchema } from '../../utils/jsonSchemaValidator';
import { deferredResponse } from '../../test/deferred-response';
import {
  MAX_ARTIFACT_CHUNK_BYTES,
  MAX_SESSION_ARTIFACT_BYTES,
  createArtifactProxy,
} from './artifactProxy';
import { AnswerInputSlot } from './AnswerInputSlot';
import { PluginSlotFrame } from './PluginSlotFrame';
import { GradeReportWidget } from '../widgets/GradeReportWidget';
import { MAX_ATTACHMENT_UPLOAD_BYTES, createUploadProxy } from './uploadProxy';

function createFakeIframeWindow() {
  const listeners = new Set<(ev: MessageEvent) => void>();
  return {
    postMessage(data: unknown, _targetOrigin: string, transfer?: Transferable[]) {
      const ports = (transfer ?? []).filter(
        (item): item is MessagePort =>
          typeof MessagePort !== 'undefined' && item instanceof MessagePort,
      );
      const event = { data, ports } as unknown as MessageEvent;
      for (const listener of Array.from(listeners)) {
        listener(event);
      }
    },
    addEventListener(_type: 'message', listener: (ev: MessageEvent) => void) {
      listeners.add(listener);
    },
    removeEventListener(_type: 'message', listener: (ev: MessageEvent) => void) {
      listeners.delete(listener);
    },
  };
}

function attachFakeContentWindow(iframe: HTMLIFrameElement, fakeWin: unknown) {
  Object.defineProperty(iframe, 'contentWindow', {
    configurable: true,
    value: fakeWin,
  });
}

function wrapProviders(ui: React.ReactElement) {
  return (
    <ThemeProvider>
      <LocaleProvider>{ui}</LocaleProvider>
    </ThemeProvider>
  );
}

describe('createArtifactProxy 3-layer quotas and allowlist security', () => {
  const allowedArtifacts: ArtifactRefReport[] = [
    {
      artifact_id: 'art-1',
      name: 'interactive-1.log',
      sha256: '1'.repeat(64),
      size_bytes: 16,
    },
    {
      artifact_id: 'art-big',
      name: 'huge.bin',
      sha256: '2'.repeat(64),
      size_bytes: 100 * 1024 * 1024, // 100 MiB
    },
  ];

  it('resolves allowed artifacts by artifact_id/name/sha256 and fetches via Range header', async () => {
    const fetchMock = vi.fn(async (_url: RequestInfo | URL, _init?: RequestInit) => {
      const data = new TextEncoder().encode('0123456789abcdef').slice(4, 10);
      return new Response(data, { status: 206 });
    });

    const proxy = createArtifactProxy({
      submissionId: 'sub-42',
      getArtifacts: () => allowedArtifacts,
      fetchFn: fetchMock as unknown as typeof fetch,
    });

    const res = await proxy.readArtifact({
      type: 'READ_ARTIFACT',
      request_id: 'r1',
      artifact_id: 'interactive-1.log',
      offset: 4,
      length: 6,
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [calledUrl, calledInit] = fetchMock.mock.calls[0];
    expect(calledUrl).toBe(`/data/v1/submissions/sub-42/artifacts/${'1'.repeat(64)}`);
    expect((calledInit?.headers as Record<string, string>).Range).toBe('bytes=4-9');
    expect(res.total_bytes).toBe(16);
    expect(res.offset).toBe(4);
    expect(new TextDecoder().decode(new Uint8Array(res.buffer))).toBe('456789');
  });

  it('rejects unauthorized artifact_id without issuing any network call', async () => {
    const fetchMock = vi.fn();
    const proxy = createArtifactProxy({
      submissionId: 'sub-42',
      getArtifacts: () => allowedArtifacts,
      fetchFn: fetchMock as unknown as typeof fetch,
    });

    await expect(
      proxy.readArtifact({
        type: 'READ_ARTIFACT',
        request_id: 'r-unauth',
        artifact_id: 'secret-unredacted.log',
      }),
    ).rejects.toMatchObject({ code: 'ARTIFACT_NOT_FOUND' });

    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('enforces 4 MiB single-chunk cap including rejecting omitted length for >4 MiB artifacts', async () => {
    const fetchMock = vi.fn();
    const proxy = createArtifactProxy({
      submissionId: 'sub-42',
      getArtifacts: () => allowedArtifacts,
      fetchFn: fetchMock as unknown as typeof fetch,
    });

    await expect(
      proxy.readArtifact({
        type: 'READ_ARTIFACT',
        request_id: 'r-omit',
        artifact_id: 'art-big',
      }),
    ).rejects.toMatchObject({ code: 'CHUNK_TOO_LARGE' });

    await expect(
      proxy.readArtifact({
        type: 'READ_ARTIFACT',
        request_id: 'r-too-big',
        artifact_id: 'art-big',
        offset: 0,
        length: MAX_ARTIFACT_CHUNK_BYTES + 1,
      }),
    ).rejects.toMatchObject({ code: 'CHUNK_TOO_LARGE' });

    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('enforces max 4 concurrent requests per slot instance', async () => {
    const held: Array<ReturnType<typeof deferredResponse>> = [];
    const fetchMock = vi.fn(() => {
      const pending = deferredResponse();
      held.push(pending);
      return pending.response;
    });

    const proxy = createArtifactProxy({
      submissionId: 'sub-42',
      getArtifacts: () => allowedArtifacts,
      fetchFn: fetchMock as unknown as typeof fetch,
    });

    const inflight = [1, 2, 3, 4].map((idx) =>
      proxy.readArtifact({
        type: 'READ_ARTIFACT',
        request_id: `r-${idx}`,
        artifact_id: 'art-1',
        offset: 0,
        length: 4,
      }),
    );

    await expect(
      proxy.readArtifact({
        type: 'READ_ARTIFACT',
        request_id: 'r-5',
        artifact_id: 'art-1',
        offset: 0,
        length: 4,
      }),
    ).rejects.toMatchObject({ code: 'CONCURRENCY_LIMIT_EXCEEDED' });

    for (const pending of held) pending.resolve(new Response(new Uint8Array(4), { status: 206 }));
    await Promise.all(inflight);
    expect(proxy.getStats().inFlight).toBe(0);
  });

  it('enforces 64 MiB cumulative session quota per slot instance', async () => {
    const chunkBytes = MAX_ARTIFACT_CHUNK_BYTES; // 4 MiB
    const fetchMock = vi.fn(async () => new Response(new ArrayBuffer(chunkBytes), { status: 206 }));

    const proxy = createArtifactProxy({
      submissionId: 'sub-42',
      getArtifacts: () => allowedArtifacts,
      fetchFn: fetchMock as unknown as typeof fetch,
    });

    const totalChunksAllowed = MAX_SESSION_ARTIFACT_BYTES / chunkBytes; // 16 chunks = 64 MiB
    for (let i = 0; i < totalChunksAllowed; i += 1) {
      await proxy.readArtifact({
        type: 'READ_ARTIFACT',
        request_id: `chunk-${i}`,
        artifact_id: 'art-big',
        offset: i * chunkBytes,
        length: chunkBytes,
      });
    }

    expect(proxy.getStats().sessionBytesUsed).toBe(MAX_SESSION_ARTIFACT_BYTES);

    await expect(
      proxy.readArtifact({
        type: 'READ_ARTIFACT',
        request_id: 'chunk-overflow',
        artifact_id: 'art-big',
        offset: MAX_SESSION_ARTIFACT_BYTES,
        length: 1,
      }),
    ).rejects.toMatchObject({ code: 'SESSION_QUOTA_EXCEEDED' });
  });
});

describe('createUploadProxy validation & routing', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('routes uploads to practice or assessment endpoints and enforces 50 MiB / readonly / accept limits', async () => {
    const uploadSpy = vi.spyOn(submissionsApi, 'uploadAttachment').mockResolvedValue({
      sha256: 'b'.repeat(64),
      size_bytes: 5,
      media_type: 'text/plain',
    });

    const practiceProxy = createUploadProxy({
      getMode: () => 'edit',
      getUploadContext: () => undefined,
      pickFileFn: async () => new File(['hello'], 'notes.exe', { type: 'application/octet-stream' }),
    });

    await expect(
      practiceProxy.pickAndUploadFile({
        type: 'PICK_AND_UPLOAD_FILE',
        request_id: 'p1',
        accept: '.txt,.pdf',
      }),
    ).rejects.toMatchObject({ code: 'INVALID_FILE_TYPE' });

    const blobRef = await practiceProxy.uploadBlob({
      type: 'UPLOAD_BLOB',
      request_id: 'b1',
      name: 'solution.txt',
      media_type: 'text/plain',
      buffer: new TextEncoder().encode('hello').buffer,
    });
    expect(blobRef).toEqual({
      name: 'solution.txt',
      sha256: 'b'.repeat(64),
      size_bytes: 5,
      kind: 'blob',
      media_type: 'text/plain',
    });
    expect(uploadSpy).toHaveBeenLastCalledWith(expect.any(File), undefined);

    const assessmentProxy = createUploadProxy({
      getMode: () => 'edit',
      getUploadContext: () => ({ assessmentId: 'asm-1', itemId: 'item-2' }),
    });
    await assessmentProxy.uploadBlob({
      type: 'UPLOAD_BLOB',
      request_id: 'b2',
      name: 'diagram.txt',
      media_type: 'text/plain',
      buffer: new TextEncoder().encode('hello').buffer,
    });
    expect(uploadSpy).toHaveBeenLastCalledWith(expect.any(File), {
      assessmentId: 'asm-1',
      itemId: 'item-2',
    });

    await expect(
      assessmentProxy.uploadBlob({
        type: 'UPLOAD_BLOB',
        request_id: 'b3',
        name: 'huge.bin',
        buffer: new ArrayBuffer(MAX_ATTACHMENT_UPLOAD_BYTES + 1),
      }),
    ).rejects.toMatchObject({ code: 'FILE_TOO_LARGE' });

    const readonlyProxy = createUploadProxy({
      getMode: () => 'readonly',
      getUploadContext: () => undefined,
    });
    await expect(
      readonlyProxy.uploadBlob({
        type: 'UPLOAD_BLOB',
        request_id: 'b4',
        name: 'blocked.txt',
        buffer: new ArrayBuffer(4),
      }),
    ).rejects.toMatchObject({ code: 'READONLY_MODE' });
  });
});

describe('PluginSlotFrame sandbox, RESIZE clamping, 5s timeout fallback & dual-end Schema validation', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('enforces sandbox="allow-scripts" (no allow-same-origin), clamps RESIZE, and validates CHANGE via host JSON Schema', async () => {
    const fakeWin = createFakeIframeWindow();
    let pluginBridge: PluginBridgeClient | null = null;
    const schema = {
      type: 'object',
      required: ['language', 'source_code'],
      properties: {
        language: { type: 'string', minLength: 1 },
        source_code: { type: 'string', minLength: 1 },
      },
    };
    const hostValidationErrors: Array<{ field: string; message: string }> = [];

    const onChange = vi.fn((value: unknown) => {
      const errs = validateAgainstJsonSchema(schema, value);
      hostValidationErrors.splice(0, hostValidationErrors.length, ...errs);
    });

    render(
      wrapProviders(
        <PluginSlotFrame
          slot="answer_input"
          pluginId="plugin.reference_slots"
          resolvedVersion="1.0.0"
          slotSpec={{ entry: 'answer-input/index.html' }}
          mode="edit"
          payload={{ value: {} }}
          onChange={onChange}
          fallback={<div data-testid="basic-fallback">Basic Answer Renderer</div>}
        />,
      ),
    );

    const iframe = screen.getByTestId('plugin-slot-iframe-answer_input') as HTMLIFrameElement;
    expect(iframe.getAttribute('sandbox')).toBe('allow-scripts');
    expect(iframe.getAttribute('sandbox')).not.toContain('allow-same-origin');
    expect(iframe.getAttribute('src')).toBe(
      '/plugin-assets/plugin.reference_slots/1.0.0/answer-input/index.html',
    );

    pluginBridge = createPluginBridge({
      windowTarget: fakeWin,
      applyTokensToDocument: false,
      changeDebounceMs: 0,
    });
    attachFakeContentWindow(iframe, fakeWin);
    await act(async () => {
      fireEvent.load(iframe);
      await pluginBridge?.ready();
    });
    act(() => {
      pluginBridge?.reportResize(20);
    });
    await waitFor(() => {
      expect(iframe.style.height).toBe('80px');
    });

    act(() => {
      pluginBridge?.reportResize(9999);
    });
    await waitFor(() => {
      expect(iframe.style.height).toBe('4000px');
    });

    // Dual-end schema check: plugin emits invalid CHANGE payload (missing source_code)
    act(() => {
      pluginBridge?.emitChange({ language: 'cpp' });
    });
    await waitFor(() => {
      expect(onChange).toHaveBeenCalledWith({ language: 'cpp' }, undefined);
    });
    expect(hostValidationErrors.some((e) => e.field === 'source_code')).toBe(true);

    // User clicks "Switch to basic view" -> unmounts iframe and renders deterministic fallback
    fireEvent.click(screen.getByTestId('plugin-slot-switch-basic-answer_input'));
    expect(screen.queryByTestId('plugin-slot-iframe-answer_input')).toBeNull();
    expect(screen.getByTestId('basic-fallback')).toBeInTheDocument();

    pluginBridge.destroy();
  });

  it.each(['standalone', 'member', 'preview', 'revision'])(
    'discards queued and debounced CHANGE on %s reset without losing subsequent edits', async (source) => {
      const embedded = source === 'member' || source === 'preview';
      const edits = vi.fn();
      const attachments = vi.fn();
      function Host() {
        const [value, setValue] = useState<Record<string, unknown>>(embedded ? { text: 'Original' } : {});
        const [resetKey, setResetKey] = useState(0);
        return (
          <>
            {source !== 'standalone' && (
              <button onClick={() => { setValue({}); setResetKey((n) => n + 1); }}>Reset</button>
            )}
            <AnswerInputSlot
              descriptor={{
                plugin_id: 'plugin.custom', requested_version: '1', resolved_version: '1',
                display_name: 'Custom', execution_mode: 'single_shot',
                answer_payload_schema: { type: 'object' },
                ui_schema: { answer_input: { widget: 'markdown_editor' } },
                ui_slots: { answer_input: { entry: 'answer-input/index.html' } },
              }}
              embedded={embedded}
              preview={source === 'preview'}
              resetKey={resetKey}
              value={value}
              onChange={(next) => { setValue(next); edits(next); }}
              onClear={() => setValue({})}
              attachments={[]}
              onAttachmentsChange={attachments}
            />
          </>
        );
      }

      const clients: PluginBridgeClient[] = [];
      async function connect() {
        const iframe = screen.getByTestId<HTMLIFrameElement>('plugin-slot-iframe-answer_input');
        const windowTarget = createFakeIframeWindow();
        const plugin = createPluginBridge({ windowTarget, applyTokensToDocument: false });
        clients.push(plugin);
        attachFakeContentWindow(iframe, windowTarget);
        await act(async () => {
          fireEvent.load(iframe);
          await plugin.ready();
        });
        return { iframe, plugin };
      }

      render(wrapProviders(<Host />));
      const reset = source === 'standalone' ? screen.getByTestId('clear-answer') : screen.getByRole('button', { name: 'Reset' });
      try {
        const before = await connect();
        vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
        // Post one CHANGE to the port, then leave the next one buffered in the plugin.
        // Clear in the same task, before either can reach the host.
        before.plugin.emitChange({ content: { text: 'Queued' }, attachments: [{ name: 'stale' }] });
        vi.advanceTimersByTime(DEFAULT_CHANGE_DEBOUNCE_MS);
        before.plugin.emitChange({ content: { text: 'Buffered' }, attachments: [{ name: 'stale' }] });
        fireEvent.click(reset);
        vi.advanceTimersByTime(DEFAULT_CHANGE_DEBOUNCE_MS);
        vi.useRealTimers();

        const { plugin } = before.iframe.isConnected ? before : await connect();
        for (const text of ['Fresh', 'Fresh again']) {
          plugin.emitChange({ text });
          plugin.flushChange();
          await waitFor(() => expect(edits).toHaveBeenCalledWith({ text }));
        }
        expect(edits).toHaveBeenCalledTimes(2);
        expect(attachments).not.toHaveBeenCalled();

        fireEvent.click(screen.getByTestId('plugin-slot-switch-basic-answer_input'));
        const native = screen.getByTestId('markdown-editor-textarea');
        expect(native).toHaveValue('Fresh again');
        fireEvent.click(reset);
        expect(native).toBeVisible();
        expect(native).toHaveValue('');
      } finally {
        for (const plugin of clients) plugin.destroy();
      }
    },
  );

  it('blocks both sandbox upload RPCs in preview, but accepts answer edits and never imports attachment refs', async () => {
    const upload = vi.spyOn(submissionsApi, 'uploadAttachment').mockRejectedValue(new Error('Unexpected upload'));
    const picker = vi.spyOn(HTMLInputElement.prototype, 'click').mockImplementation(function (this: HTMLInputElement) {
      this.dispatchEvent(new Event('cancel'));
    });
    const onChange = vi.fn();
    const onAttachmentsChange = vi.fn();
    const fakeWin = createFakeIframeWindow();
    render(
      wrapProviders(
        <AnswerInputSlot
          descriptor={{
            plugin_id: 'plugin.reference_slots',
            requested_version: '1.0.0',
            resolved_version: '1.0.0',
            display_name: 'Reference',
            execution_mode: 'single_shot',
            answer_payload_schema: { type: 'object' },
            ui_slots: { answer_input: { entry: 'answer-input/index.html' } },
          }}
          preview
          showStatement
          statementMd="Write **a proof**."
          value={{}}
          attachments={[]}
          onChange={onChange}
          onAttachmentsChange={onAttachmentsChange}
        />,
      ),
    );
    const iframe = screen.getByTestId<HTMLIFrameElement>('plugin-slot-iframe-answer_input');
    const plugin = createPluginBridge({ windowTarget: fakeWin, applyTokensToDocument: false, changeDebounceMs: 0 });
    attachFakeContentWindow(iframe, fakeWin);
    try {
      await act(async () => {
        fireEvent.load(iframe);
        await plugin.ready();
      });
      expect((await plugin.ready()).mode).toBe('edit');
      expect(screen.getByText('a proof')).toBeVisible();
      expect(screen.getByRole('note')).toHaveTextContent(/不能上传附件|uploads are disabled/);
      await expect(plugin.pickAndUploadFile()).rejects.toMatchObject({ code: 'UPLOAD_DISABLED' });
      await expect(plugin.uploadBlob({ name: 'answer.txt', buffer: new ArrayBuffer(4) }))
        .rejects.toMatchObject({ code: 'UPLOAD_DISABLED' });
      expect(picker).not.toHaveBeenCalled();
      expect(upload).not.toHaveBeenCalled();
      plugin.emitChange({ content: { answer_text: 'My proof' }, attachments: [{ name: 'untrusted' }] });
      await waitFor(() => expect(onChange).toHaveBeenCalledWith({ answer_text: 'My proof' }));
      expect(onAttachmentsChange).not.toHaveBeenCalled();
    } finally {
      plugin.destroy();
    }
  });

  it('keeps a single stem and an editable native fallback with uploads blocked after a preview timeout', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    const upload = vi.spyOn(submissionsApi, 'uploadAttachment').mockRejectedValue(new Error('Unexpected upload'));
    const onChange = vi.fn();
    render(
      wrapProviders(
        <AnswerInputSlot
          descriptor={{
            plugin_id: 'plugin.reference_slots',
            requested_version: '1.0.0',
            resolved_version: '1.0.0',
            display_name: 'Reference',
            execution_mode: 'single_shot',
            answer_payload_schema: { type: 'object' },
            ui_schema: { answer_input: { widget: 'markdown_editor', attachments_widget: 'attachment_uploader' } },
            ui_slots: { answer_input: { entry: 'answer-input/index.html' } },
          }}
          preview
          showStatement
          statementMd="Explain the result."
          value={{ text: 'Start here' }}
          attachments={[]}
          onChange={onChange}
          onAttachmentsChange={vi.fn()}
        />,
      ),
    );
    const iframe = screen.getByTestId<HTMLIFrameElement>('plugin-slot-iframe-answer_input');
    attachFakeContentWindow(iframe, createFakeIframeWindow());
    fireEvent.load(iframe);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(screen.getByText('Explain the result.')).toBeVisible();
    const text = screen.getByTestId('markdown-editor-textarea');
    expect(text).toHaveValue('Start here');
    fireEvent.change(text, { target: { value: 'Done' } });
    expect(onChange).toHaveBeenCalledWith({ text: 'Done' });
    const input = screen.getByTestId('attachment-file-input');
    expect(input).toBeDisabled();
    fireEvent.change(input, { target: { files: [new File(['x'], 'note.txt')] } });
    expect(upload).not.toHaveBeenCalled();
  });

  it('triggers 5s fake-timer timeout circuit-breaker and degrades deterministically to fallback with retry', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    const silentWin = createFakeIframeWindow();
    const onFallbackChange = vi.fn();

    render(
      wrapProviders(
        <PluginSlotFrame
          slot="problem_editor"
          pluginId="plugin.reference_slots"
          resolvedVersion="1.0.0"
          slotSpec={{ entry: 'problem-editor/index.html' }}
          mode="edit"
          payload={{ problem_config: {} }}
          onFallbackChange={onFallbackChange}
          fallback={<div data-testid="schema-form-fallback">Basic Schema Form</div>}
        />,
      ),
    );

    const iframe = screen.getByTestId('plugin-slot-iframe-problem_editor') as HTMLIFrameElement;
    attachFakeContentWindow(iframe, silentWin);
    fireEvent.load(iframe);

    // Still waiting at 4999ms
    await act(async () => {
      await vi.advanceTimersByTimeAsync(4999);
    });
    expect(screen.getByTestId('plugin-slot-iframe-problem_editor')).toBeInTheDocument();

    // At 5000ms: circuit-breaker trips, iframe unmounts, fallback & retry appear
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(screen.queryByTestId('plugin-slot-iframe-problem_editor')).toBeNull();
    expect(screen.getByTestId('schema-form-fallback')).toBeInTheDocument();
    expect(screen.getByTestId('plugin-slot-retry-problem_editor')).toBeInTheDocument();
    expect(onFallbackChange).toHaveBeenLastCalledWith(true);

    // Clicking retry remounts the iframe cleanly
    fireEvent.click(screen.getByTestId('plugin-slot-retry-problem_editor'));
    expect(screen.getByTestId('plugin-slot-iframe-problem_editor')).toBeInTheDocument();
  });

  it('supports report_viewer mode="replace" and restores standard host report on plugin ERROR fallback', async () => {
    const fakeWin = createFakeIframeWindow();
    const evaluation = {
      id: 'eval-1',
      submission_id: 'sub-99',
      eval_seq: 1,
      trigger_kind: 'initial',
      status: 'Completed' as const,
      verdict: 'Accepted',
      effective_normalized_score: 1,
      report: {
        verdict: 'Accepted',
        normalized_score: 1,
        stages: [
          {
            stage_id: 'run',
            verdict: 'Accepted',
            case_runs: [{ case_id: 'case_1', verdict: 'Accepted' }],
          },
        ],
        artifacts: [
          {
            artifact_id: 'art-1',
            name: 'interactive-case_1.log',
            sha256: 'a'.repeat(64),
            size_bytes: 128,
          },
        ],
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    };
    const descriptor = {
      plugin_id: 'plugin.reference_slots',
      requested_version: '1.0.0',
      resolved_version: '1.0.0',
      display_name: 'Reference',
      execution_mode: 'single_shot',
      answer_payload_schema: {},
      ui_slots: {
        report_viewer: {
          entry: 'report-viewer/index.html',
          mode: 'replace' as const,
          needs_wasm: true,
        },
      },
    };

    render(
      wrapProviders(
        <GradeReportWidget
          evaluation={evaluation}
          submissionId="sub-99"
          descriptor={descriptor}
          slotMode="review"
        />,
      ),
    );

    // In replace mode while custom slot is healthy: standard stages hidden, host artifacts ALWAYS preserved
    const iframe = screen.getByTestId('plugin-slot-iframe-report_viewer') as HTMLIFrameElement;
    expect(screen.queryByTestId('report-stages')).toBeNull();
    expect(screen.getByTestId('report-artifacts')).toBeInTheDocument();

    const pluginBridge = createPluginBridge({
      windowTarget: fakeWin,
      applyTokensToDocument: false,
    });
    attachFakeContentWindow(iframe, fakeWin);
    await act(async () => {
      fireEvent.load(iframe);
      await pluginBridge.ready();
    });

    // Plugin emits unrecoverable ERROR -> iframe unmounts and standard host report is restored
    await act(async () => {
      pluginBridge.reportError('SIMULATED_FATAL', 'Crash in custom report viewer');
    });
    await waitFor(() => {
      expect(screen.queryByTestId('plugin-slot-iframe-report_viewer')).toBeNull();
      expect(screen.getByTestId('report-stages')).toBeInTheDocument();
      expect(screen.getByTestId('report-artifacts')).toBeInTheDocument();
    });

    pluginBridge.destroy();
  });
});
