import {
  BRIDGE_PROTOCOL_VERSION,
  BridgeError,
  DEFAULT_CHANGE_DEBOUNCE_MS,
  clampSlotHeight,
  createBridgeId,
  isHandshakeMessage,
  isHostToPluginMessage,
  type AttachmentRef,
  type ClientValidationError,
  type HostToPluginMessage,
  type InitMessage,
  type PickAndUploadFileOptions,
  type PluginToHostMessage,
  type ReadArtifactOptions,
  type ReadArtifactResult,
  type UpdateContextMessage,
  type UploadBlobOptions,
  type WindowEventTargetLike,
} from './protocol';

export interface PluginBridgeOptions {
  /** Called once when the host sends the initial INIT payload. */
  onInit?: (init: InitMessage) => void;
  /** Called on every subsequent live UPDATE_CONTEXT push. */
  onUpdateContext?: (update: UpdateContextMessage) => void;
  /** Debounce window (ms) for emitChange. Set to 0 to send immediately. Default: 120. */
  changeDebounceMs?: number;
  /** When true (default), applies host theme, locale, and CSS tokens to documentElement. */
  applyTokensToDocument?: boolean;
  /** Optional window event source override for unit testing. */
  windowTarget?: WindowEventTargetLike;
}

interface PendingRequest<T> {
  resolve: (value: T) => void;
  reject: (err: unknown) => void;
}

function applyDocumentTheme(
  theme?: string,
  tokens?: Record<string, string>,
  locale?: string,
): void {
  if (typeof document === 'undefined' || !document.documentElement) {
    return;
  }
  const root = document.documentElement;
  if (theme) {
    root.dataset.theme = theme;
  }
  if (locale) {
    root.lang = locale;
  }
  if (tokens) {
    for (const [key, val] of Object.entries(tokens)) {
      if (key.startsWith('--')) {
        root.style.setProperty(key, val);
      }
    }
  }
}

function toTransferableArrayBuffer(input: ArrayBuffer | Uint8Array): ArrayBuffer {
  if (input instanceof ArrayBuffer) {
    return input;
  }
  if (input.byteOffset === 0 && input.byteLength === input.buffer.byteLength) {
    return input.buffer as ArrayBuffer;
  }
  return input.slice().buffer;
}

/**
 * Zero-framework plugin-side client for the Simulsys MessageChannel Bridge (v1).
 * Listens once for BRIDGE_HANDSHAKE, binds the transferred MessagePort, replies READY,
 * and exposes typed methods for CHANGE, RESIZE, ERROR, readArtifact, and uploads.
 */
export class PluginBridgeClient {
  private readonly options: PluginBridgeOptions;
  private readonly windowTarget: WindowEventTargetLike | null;
  private readonly changeDebounceMs: number;
  private readonly applyTokens: boolean;

  private port: MessagePort | null = null;
  private instanceId: string | null = null;
  private initData: InitMessage | null = null;
  private disposed = false;

  private readyPromise: Promise<InitMessage>;
  private resolveReady!: (init: InitMessage) => void;
  private rejectReady!: (err: unknown) => void;

  private pendingReads = new Map<string, PendingRequest<ReadArtifactResult>>();
  private pendingUploads = new Map<string, PendingRequest<AttachmentRef>>();

  private changeTimer: ReturnType<typeof setTimeout> | null = null;
  private pendingChange: { value: unknown; clientErrors?: ClientValidationError[] } | null = null;
  private resizeObserver: ResizeObserver | null = null;

  constructor(options: PluginBridgeOptions = {}) {
    this.options = options;
    this.changeDebounceMs = options.changeDebounceMs ?? DEFAULT_CHANGE_DEBOUNCE_MS;
    this.applyTokens = options.applyTokensToDocument ?? true;
    this.windowTarget =
      options.windowTarget ?? (typeof window !== 'undefined' ? window : null);

    const deferred = createDeferred<InitMessage>();
    this.readyPromise = deferred.promise;
    this.resolveReady = deferred.resolve;
    this.rejectReady = deferred.reject;

    if (this.windowTarget) {
      this.windowTarget.addEventListener('message', this.handleWindowMessage);
    }
  }

  /** Resolves with the host INIT message once handshake and initialization complete. */
  ready(): Promise<InitMessage> {
    return this.readyPromise;
  }

  /** Returns the latest INIT payload if already received. */
  getInit(): InitMessage | null {
    return this.initData;
  }

  /** Returns the bound slot instance_id once handshake completes. */
  getInstanceId(): string | null {
    return this.instanceId;
  }

  /** Emits a CHANGE message to the host, debounced by `changeDebounceMs`. */
  emitChange(value: unknown, clientErrors?: ClientValidationError[]): void {
    if (this.disposed) return;
    if (this.changeDebounceMs <= 0) {
      this.sendChangeNow(value, clientErrors);
      return;
    }
    this.pendingChange = { value, clientErrors };
    if (this.changeTimer !== null) {
      clearTimeout(this.changeTimer);
    }
    this.changeTimer = setTimeout(() => {
      this.flushChange();
    }, this.changeDebounceMs);
  }

  /** Flushes any debounced CHANGE message immediately. */
  flushChange(): void {
    if (this.changeTimer !== null) {
      clearTimeout(this.changeTimer);
      this.changeTimer = null;
    }
    if (!this.pendingChange || this.disposed) {
      this.pendingChange = null;
      return;
    }
    const { value, clientErrors } = this.pendingChange;
    this.pendingChange = null;
    this.sendChangeNow(value, clientErrors);
  }

  /** Reports desired iframe height (clamped to [80, 4000] px). */
  reportResize(height: number): void {
    if (this.disposed || !this.port) return;
    const msg: PluginToHostMessage = {
      type: 'RESIZE',
      height: clampSlotHeight(height),
    };
    this.port.postMessage(msg);
  }

  /** Automatically observes a DOM element's height and reports RESIZE to the host. */
  observeResize(element?: Element | null): () => void {
    if (typeof ResizeObserver === 'undefined' || typeof document === 'undefined') {
      return () => {};
    }
    const target = element ?? document.body ?? document.documentElement;
    if (!target) {
      return () => {};
    }
    this.resizeObserver?.disconnect();
    const report = () => {
      const h = Math.ceil(target.scrollHeight || target.getBoundingClientRect().height);
      if (h > 0) {
        this.reportResize(h);
      }
    };
    this.resizeObserver = new ResizeObserver(report);
    this.resizeObserver.observe(target);
    report();
    return () => {
      this.resizeObserver?.disconnect();
      this.resizeObserver = null;
    };
  }

  /** Reports a fatal or recoverable plugin error to the host. */
  reportError(code: string, message: string): void {
    if (this.disposed || !this.port) return;
    const msg: PluginToHostMessage = {
      type: 'ERROR',
      code: code || 'PLUGIN_ERROR',
      message,
    };
    this.port.postMessage(msg);
  }

  /** Reads a bounded byte range of a redacted GradeReport artifact via host proxy. */
  readArtifact(
    artifactId: string,
    options: ReadArtifactOptions = {},
  ): Promise<ReadArtifactResult> {
    if (this.disposed || !this.port) {
      return Promise.reject(new BridgeError('BRIDGE_NOT_READY', 'Bridge port is not connected'));
    }
    const requestId = createBridgeId('art');
    const deferred = createDeferred<ReadArtifactResult>();
    this.pendingReads.set(requestId, deferred);

    const msg: PluginToHostMessage = {
      type: 'READ_ARTIFACT',
      request_id: requestId,
      artifact_id: artifactId,
      ...(options.offset !== undefined ? { offset: options.offset } : {}),
      ...(options.length !== undefined ? { length: options.length } : {}),
    };
    this.port.postMessage(msg);
    return deferred.promise;
  }

  /** Asks the host to open a file picker and upload the selected attachment. */
  pickAndUploadFile(options: PickAndUploadFileOptions = {}): Promise<AttachmentRef> {
    if (this.disposed || !this.port) {
      return Promise.reject(new BridgeError('BRIDGE_NOT_READY', 'Bridge port is not connected'));
    }
    const requestId = createBridgeId('pick');
    const deferred = createDeferred<AttachmentRef>();
    this.pendingUploads.set(requestId, deferred);

    const msg: PluginToHostMessage = {
      type: 'PICK_AND_UPLOAD_FILE',
      request_id: requestId,
      ...(options.accept !== undefined ? { accept: options.accept } : {}),
      ...(options.max_bytes !== undefined ? { max_bytes: options.max_bytes } : {}),
    };
    this.port.postMessage(msg);
    return deferred.promise;
  }

  /** Transfers an in-memory binary buffer zero-copy to the host for attachment upload. */
  uploadBlob(options: UploadBlobOptions): Promise<AttachmentRef> {
    if (this.disposed || !this.port) {
      return Promise.reject(new BridgeError('BRIDGE_NOT_READY', 'Bridge port is not connected'));
    }
    const requestId = createBridgeId('blob');
    const deferred = createDeferred<AttachmentRef>();
    this.pendingUploads.set(requestId, deferred);

    const buffer = toTransferableArrayBuffer(options.buffer);
    const msg: PluginToHostMessage = {
      type: 'UPLOAD_BLOB',
      request_id: requestId,
      name: options.name,
      ...(options.media_type !== undefined ? { media_type: options.media_type } : {}),
      buffer,
    };
    this.port.postMessage(msg, [buffer]);
    return deferred.promise;
  }

  /** Tears down listeners, timers, port, and rejects any in-flight requests. */
  destroy(): void {
    if (this.disposed) return;
    this.disposed = true;

    if (this.changeTimer !== null) {
      clearTimeout(this.changeTimer);
      this.changeTimer = null;
    }
    this.pendingChange = null;

    this.resizeObserver?.disconnect();
    this.resizeObserver = null;

    if (this.windowTarget) {
      this.windowTarget.removeEventListener('message', this.handleWindowMessage);
    }

    if (this.port) {
      this.port.onmessage = null;
      this.port.close();
      this.port = null;
    }

    const disposedErr = new BridgeError('BRIDGE_DISPOSED', 'Plugin bridge was destroyed');
    if (!this.initData) {
      this.rejectReady(disposedErr);
    }
    for (const pending of this.pendingReads.values()) {
      pending.reject(disposedErr);
    }
    this.pendingReads.clear();
    for (const pending of this.pendingUploads.values()) {
      pending.reject(disposedErr);
    }
    this.pendingUploads.clear();
  }

  private sendChangeNow(value: unknown, clientErrors?: ClientValidationError[]): void {
    if (!this.port || this.disposed) return;
    const msg: PluginToHostMessage = {
      type: 'CHANGE',
      value,
      ...(clientErrors && clientErrors.length > 0 ? { client_errors: clientErrors } : {}),
    };
    this.port.postMessage(msg);
  }

  private readonly handleWindowMessage = (event: MessageEvent): void => {
    if (this.disposed || this.port !== null) {
      return;
    }
    if (!isHandshakeMessage(event.data)) {
      return;
    }
    const transferredPort = event.ports?.[0];
    if (!transferredPort) {
      return;
    }

    this.port = transferredPort;
    this.instanceId = event.data.instance_id;
    if (this.windowTarget) {
      this.windowTarget.removeEventListener('message', this.handleWindowMessage);
    }

    this.port.onmessage = (portEvent: MessageEvent) => {
      this.handlePortMessage(portEvent.data);
    };
    this.port.start();

    const readyMsg: PluginToHostMessage = {
      type: 'READY',
      bridge_protocol_version: BRIDGE_PROTOCOL_VERSION,
      instance_id: this.instanceId,
    };
    this.port.postMessage(readyMsg);
  };

  private handlePortMessage(raw: unknown): void {
    if (this.disposed || !isHostToPluginMessage(raw)) {
      return;
    }
    this.dispatchHostMessage(raw);
  }

  private dispatchHostMessage(msg: HostToPluginMessage): void {
    switch (msg.type) {
      case 'INIT':
        this.initData = msg;
        if (this.applyTokens) {
          applyDocumentTheme(msg.theme, msg.tokens, msg.locale);
        }
        this.resolveReady(msg);
        this.options.onInit?.(msg);
        break;

      case 'UPDATE_CONTEXT':
        if (this.applyTokens) {
          applyDocumentTheme(msg.theme, msg.tokens, msg.locale);
        }
        this.options.onUpdateContext?.(msg);
        break;

      case 'READ_ARTIFACT_RESULT': {
        const pending = this.pendingReads.get(msg.request_id);
        if (!pending) return;
        this.pendingReads.delete(msg.request_id);
        if (msg.ok) {
          pending.resolve({
            total_bytes: msg.total_bytes,
            offset: msg.offset,
            buffer: msg.buffer,
          });
        } else {
          pending.reject(new BridgeError(msg.code, msg.message));
        }
        break;
      }

      case 'UPLOAD_RESULT': {
        const pending = this.pendingUploads.get(msg.request_id);
        if (!pending) return;
        this.pendingUploads.delete(msg.request_id);
        if (msg.ok) {
          pending.resolve(msg.attachment);
        } else {
          pending.reject(new BridgeError(msg.code, msg.message));
        }
        break;
      }
    }
  }
}

function createDeferred<T>(): {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (err: unknown) => void;
} {
  let resolve!: (value: T) => void;
  let reject!: (err: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

/** Creates a plugin-side MessageChannel Bridge client. */
export function createPluginBridge(options?: PluginBridgeOptions): PluginBridgeClient {
  return new PluginBridgeClient(options);
}
