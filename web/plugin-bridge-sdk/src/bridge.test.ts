import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  BRIDGE_PROTOCOL_VERSION,
  BridgeError,
  MAX_SLOT_HEIGHT_PX,
  MIN_SLOT_HEIGHT_PX,
  clampSlotHeight,
  createHostBridge,
  createPluginBridge,
  isHandshakeMessage,
  isHostToPluginMessage,
  isPluginToHostMessage,
  type AttachmentRef,
  type HostToPluginMessage,
  type MessageTargetLike,
} from './index';

/**
 * Minimal in-process window stub that dispatches postMessage(data, targetOrigin, transfer)
 * to registered 'message' listeners, mirroring iframe.contentWindow behavior in Node.
 */
function createMockWindow(): MessageTargetLike & {
  addEventListener: (type: 'message', listener: (ev: MessageEvent) => void) => void;
  removeEventListener: (type: 'message', listener: (ev: MessageEvent) => void) => void;
} {
  const listeners = new Set<(ev: MessageEvent) => void>();
  return {
    postMessage(data: unknown, _targetOrigin: string, transfer?: Transferable[]) {
      const ports = (transfer ?? []).filter(
        (item): item is MessagePort => typeof MessagePort !== 'undefined' && item instanceof MessagePort,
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
function createSignal(): { promise: Promise<void>; resolve: () => void } {
  let resolve!: () => void;
  const promise = new Promise<void>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}


describe('@simulsys/plugin-bridge-sdk protocol codecs & height clamping', () => {
  it('validates canonical handshake, host, and plugin messages', () => {
    expect(BRIDGE_PROTOCOL_VERSION).toBe('1');
    expect(
      isHandshakeMessage({
        type: 'BRIDGE_HANDSHAKE',
        bridge_protocol_version: '1',
        instance_id: 'slot-1',
      }),
    ).toBe(true);
    expect(
      isHandshakeMessage({
        type: 'BRIDGE_HANDSHAKE',
        bridge_protocol_version: '2',
        instance_id: 'slot-1',
      }),
    ).toBe(false);
    expect(isHandshakeMessage({ type: 'BRIDGE_HANDSHAKE', bridge_protocol_version: '1' })).toBe(
      false,
    );

    const initMsg: HostToPluginMessage = {
      type: 'INIT',
      slot: 'report_viewer',
      mode: 'readonly',
      report_mode: 'augment',
      theme: 'light',
      tokens: { '--bg': '#ffffff' },
      locale: 'en-US',
      payload: { ok: true },
    };
    expect(isHostToPluginMessage(initMsg)).toBe(true);
    expect(isHostToPluginMessage({ type: 'INIT', slot: 'unknown' })).toBe(false);
    expect(isHostToPluginMessage({ type: 'UPDATE_CONTEXT', theme: 'dark' })).toBe(true);

    expect(
      isPluginToHostMessage({
        type: 'READY',
        bridge_protocol_version: '1',
        instance_id: 'slot-1',
      }),
    ).toBe(true);
    expect(isPluginToHostMessage({ type: 'RESIZE', height: 320 })).toBe(true);
    expect(isPluginToHostMessage({ type: 'RESIZE', height: Number.NaN })).toBe(false);
    expect(isPluginToHostMessage({ type: 'ERROR', code: 'BOOM', message: 'failed' })).toBe(true);
    expect(
      isPluginToHostMessage({
        type: 'READ_ARTIFACT',
        request_id: 'req-1',
        artifact_id: 'art-1',
        offset: 0,
        length: 1024,
      }),
    ).toBe(true);
  });

  it('rejects views and objects impersonating transferred buffers in both directions', () => {
    for (const buffer of [new Uint8Array(4), { [Symbol.toStringTag]: 'ArrayBuffer', byteLength: 4 }]) {
      expect(isPluginToHostMessage({ type: 'UPLOAD_BLOB', request_id: 'a', name: 'note', buffer })).toBe(false);
      expect(isHostToPluginMessage({
        type: 'READ_ARTIFACT_RESULT', request_id: 'b', ok: true, total_bytes: 4, offset: 0, buffer,
      })).toBe(false);
    }
  });

  it('clamps slot height strictly to [80, 4000]', () => {
    expect(MIN_SLOT_HEIGHT_PX).toBe(80);
    expect(MAX_SLOT_HEIGHT_PX).toBe(4000);
    expect(clampSlotHeight(10)).toBe(80);
    expect(clampSlotHeight(-50)).toBe(80);
    expect(clampSlotHeight(320.6)).toBe(321);
    expect(clampSlotHeight(99999)).toBe(4000);
    expect(clampSlotHeight(Number.NaN)).toBe(80);
    expect(clampSlotHeight(Number.POSITIVE_INFINITY)).toBe(4000);
  });
});

describe('@simulsys/plugin-bridge-sdk MessageChannel handshake, isolation & channels', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it('completes point-to-point handshake, pushes UPDATE_CONTEXT, debounces CHANGE, and clamps RESIZE', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    const iframeWindow = createMockWindow();
    const initReceived: unknown[] = [];
    const contextUpdates: unknown[] = [];
    const changes: Array<{ value: unknown; clientErrors?: unknown }> = [];
    const resizes: number[] = [];
    const gotUpdate = createSignal();
    const gotChange = createSignal();
    const gotSecondResize = createSignal();

    const plugin = createPluginBridge({
      windowTarget: iframeWindow,
      applyTokensToDocument: false,
      changeDebounceMs: 100,
      onInit: (msg) => initReceived.push(msg),
      onUpdateContext: (msg) => {
        contextUpdates.push(msg);
        gotUpdate.resolve();
      },
    });

    const host = createHostBridge({
      instanceId: 'inst-alpha',
      init: {
        slot: 'problem_editor',
        mode: 'edit',
        theme: 'light',
        tokens: { '--bg': '#f4f6f9' },
        locale: 'zh-CN',
        payload: { draft: 1 },
      },
      onChange: (value, clientErrors) => {
        changes.push({ value, clientErrors });
        gotChange.resolve();
      },
      onResize: (height) => {
        resizes.push(height);
        if (resizes.length === 2) {
          gotSecondResize.resolve();
        }
      },
    });

    host.attach(iframeWindow);
    await plugin.ready();

    expect(host.isReady()).toBe(true);
    expect(initReceived).toHaveLength(1);
    expect(initReceived[0]).toMatchObject({
      type: 'INIT',
      slot: 'problem_editor',
      theme: 'light',
      locale: 'zh-CN',
      payload: { draft: 1 },
    });

    // Live context update without reloading iframe
    host.updateContext({ theme: 'dark', tokens: { '--bg': '#0b101b' }, mode: 'readonly' });
    await gotUpdate.promise;
    expect(contextUpdates).toEqual([
      {
        type: 'UPDATE_CONTEXT',
        theme: 'dark',
        tokens: { '--bg': '#0b101b' },
        mode: 'readonly',
      },
    ]);

    // Debounced CHANGE coalesces rapid emissions
    plugin.emitChange({ step: 1 });
    plugin.emitChange({ step: 2 }, [{ path: '/step', message: 'warning' }]);
    await vi.advanceTimersByTimeAsync(50);
    expect(changes).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(60);
    await gotChange.promise;
    expect(changes).toEqual([
      {
        value: { step: 2 },
        clientErrors: [{ path: '/step', message: 'warning' }],
      },
    ]);

    // RESIZE clamped to [80, 4000]
    plugin.reportResize(12);
    plugin.reportResize(8500);
    await gotSecondResize.promise;
    expect(resizes).toEqual([80, 4000]);

    plugin.destroy();
    host.destroy();
  });

  it('prevents cross-instance broadcast crosstalk between concurrent slot instances', async () => {
    const winA = createMockWindow();
    const winB = createMockWindow();
    const changesA: unknown[] = [];
    const changesB: unknown[] = [];
    const updatesA: unknown[] = [];
    const updatesB: unknown[] = [];
    const gotChangeA = createSignal();
    const gotChangeB = createSignal();
    const gotUpdateA = createSignal();

    const pluginA = createPluginBridge({
      windowTarget: winA,
      applyTokensToDocument: false,
      changeDebounceMs: 0,
      onUpdateContext: (msg) => {
        updatesA.push(msg);
        gotUpdateA.resolve();
      },
    });
    const pluginB = createPluginBridge({
      windowTarget: winB,
      applyTokensToDocument: false,
      changeDebounceMs: 0,
      onUpdateContext: (msg) => updatesB.push(msg),
    });

    const hostA = createHostBridge({
      instanceId: 'slot-A',
      init: {
        slot: 'answer_input',
        mode: 'edit',
        theme: 'light',
        tokens: {},
        locale: 'en-US',
        payload: { id: 'A' },
      },
      onChange: (value) => {
        changesA.push(value);
        gotChangeA.resolve();
      },
    });
    const hostB = createHostBridge({
      instanceId: 'slot-B',
      init: {
        slot: 'answer_input',
        mode: 'edit',
        theme: 'dark',
        tokens: {},
        locale: 'zh-CN',
        payload: { id: 'B' },
      },
      onChange: (value) => {
        changesB.push(value);
        gotChangeB.resolve();
      },
    });

    hostA.attach(winA);
    hostB.attach(winB);
    await Promise.all([pluginA.ready(), pluginB.ready()]);

    // Stray window broadcast noise must be ignored by both plugins
    winA.postMessage({ type: 'UPDATE_CONTEXT', theme: 'dark' }, '*');
    winB.postMessage({ type: 'UPDATE_CONTEXT', theme: 'light' }, '*');

    hostA.updateContext({ payload: { only: 'A' } });
    pluginA.emitChange({ from: 'A' });
    pluginB.emitChange({ from: 'B' });

    await Promise.all([gotUpdateA.promise, gotChangeA.promise, gotChangeB.promise]);
    expect(updatesA).toEqual([{ type: 'UPDATE_CONTEXT', payload: { only: 'A' } }]);
    expect(updatesB).toEqual([]);
    expect(changesA).toEqual([{ from: 'A' }]);
    expect(changesB).toEqual([{ from: 'B' }]);

    pluginA.destroy();
    pluginB.destroy();
    hostA.destroy();
    hostB.destroy();
  });

  it('proxies readArtifact, pickAndUploadFile, and uploadBlob with zero-copy ArrayBuffer transfer and error propagation', async () => {
    const win = createMockWindow();
    const plugin = createPluginBridge({
      windowTarget: win,
      applyTokensToDocument: false,
    });

    const uploadedBlobs: Array<{ name: string; mediaType?: string; text: string }> = [];
    const expectedRef: AttachmentRef = {
      name: 'note.txt',
      sha256: 'a'.repeat(64),
      size_bytes: 5,
      kind: 'blob',
      media_type: 'text/plain',
    };

    const host = createHostBridge({
      instanceId: 'slot-io',
      init: {
        slot: 'report_viewer',
        mode: 'readonly',
        report_mode: 'augment',
        theme: 'light',
        tokens: {},
        locale: 'en-US',
        payload: {},
      },
      onReadArtifact: async ({ artifact_id, offset, length }) => {
        if (artifact_id === 'forbidden') {
          throw new BridgeError('ARTIFACT_NOT_FOUND', 'Artifact not in redacted report');
        }
        const raw = new TextEncoder().encode('hello-world');
        const start = offset ?? 0;
        const end = length !== undefined ? Math.min(raw.byteLength, start + length) : raw.byteLength;
        const slice = raw.slice(start, end);
        return {
          total_bytes: raw.byteLength,
          offset: start,
          buffer: slice.buffer,
        };
      },
      onPickAndUploadFile: async () => expectedRef,
      onUploadBlob: async ({ name, media_type, buffer }) => {
        uploadedBlobs.push({
          name,
          mediaType: media_type,
          text: new TextDecoder().decode(new Uint8Array(buffer)),
        });
        return expectedRef;
      },
    });

    host.attach(win);
    await plugin.ready();

    const chunk = await plugin.readArtifact('interactive-1.log', { offset: 6, length: 5 });
    expect(chunk.total_bytes).toBe(11);
    expect(chunk.offset).toBe(6);
    expect(new TextDecoder().decode(new Uint8Array(chunk.buffer))).toBe('world');

    await expect(plugin.readArtifact('forbidden')).rejects.toMatchObject({
      name: 'BridgeError',
      code: 'ARTIFACT_NOT_FOUND',
    });

    const picked = await plugin.pickAndUploadFile({ accept: '.txt', max_bytes: 1024 });
    expect(picked).toEqual(expectedRef);

    const blobBytes = new TextEncoder().encode('hello');
    const uploaded = await plugin.uploadBlob({
      name: 'note.txt',
      media_type: 'text/plain',
      buffer: blobBytes.buffer,
    });
    expect(uploaded).toEqual(expectedRef);
    expect(uploadedBlobs).toEqual([{ name: 'note.txt', mediaType: 'text/plain', text: 'hello' }]);

    plugin.destroy();
    host.destroy();
  });

  it('triggers 5s handshake timeout circuit-breaker when plugin never sends READY', async () => {
    vi.useFakeTimers();
    const silentWin = createMockWindow();
    const onTimeout = vi.fn();

    const host = createHostBridge({
      instanceId: 'slot-timeout',
      handshakeTimeoutMs: 5000,
      init: {
        slot: 'report_viewer',
        mode: 'readonly',
        theme: 'light',
        tokens: {},
        locale: 'en-US',
        payload: {},
      },
      onTimeout,
    });

    host.attach(silentWin);
    await vi.advanceTimersByTimeAsync(4999);
    expect(onTimeout).not.toHaveBeenCalled();

    await vi.advanceTimersByTimeAsync(1);
    expect(onTimeout).toHaveBeenCalledTimes(1);
    expect(host.isReady()).toBe(false);

    host.destroy();
  });
});
