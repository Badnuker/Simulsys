import {
  BRIDGE_PROTOCOL_VERSION,
  BridgeError,
  DEFAULT_HANDSHAKE_TIMEOUT_MS,
  clampSlotHeight,
  createBridgeId,
  isPluginToHostMessage,
  type AttachmentRef,
  type ClientValidationError,
  type HandshakeMessage,
  type HostToPluginMessage,
  type InitMessage,
  type MessageTargetLike,
  type PickAndUploadFileRequestMessage,
  type PluginToHostMessage,
  type ReadArtifactRequestMessage,
  type ReadArtifactResult,
  type UpdateContextMessage,
  type UploadBlobRequestMessage,
} from './protocol';

export type HostInitPayload = Omit<InitMessage, 'type'>;
export type HostContextPatch = Omit<UpdateContextMessage, 'type'>;

export interface HostBridgeOptions {
  /** Optional explicit slot instance ID; defaults to a generated unique ID. */
  instanceId?: string;
  /** Handshake timeout in milliseconds before circuit-breaking. Default: 5000. */
  handshakeTimeoutMs?: number;
  /** Initial INIT message payload sent immediately after receiving READY. */
  init: HostInitPayload;
  /** Called once READY is verified and INIT has been sent. */
  onReady?: () => void;
  /** Called when handshake times out without READY. */
  onTimeout?: () => void;
  /** Called when the plugin emits CHANGE. */
  onChange?: (value: unknown, clientErrors?: ClientValidationError[]) => void;
  /** Called when the plugin emits RESIZE (already clamped to [80, 4000]). */
  onResize?: (clampedHeightPx: number) => void;
  /** Called when the plugin emits ERROR. */
  onPluginError?: (code: string, message: string) => void;
  /** Host handler for READ_ARTIFACT requests. */
  onReadArtifact?: (req: ReadArtifactRequestMessage) => Promise<ReadArtifactResult>;
  /** Host handler for PICK_AND_UPLOAD_FILE requests. */
  onPickAndUploadFile?: (req: PickAndUploadFileRequestMessage) => Promise<AttachmentRef>;
  /** Host handler for UPLOAD_BLOB requests. */
  onUploadBlob?: (req: UploadBlobRequestMessage) => Promise<AttachmentRef>;
}

/**
 * Zero-framework host-side controller for a single sandboxed Plugin UI Slot iframe.
 * Establishes a point-to-point MessageChannel, enforces the 5s READY timeout,
 * clamps RESIZE to [80, 4000], and proxies artifact reads & attachment uploads.
 */
export class HostBridgeController {
  readonly instanceId: string;

  private readonly options: HostBridgeOptions;
  private readonly handshakeTimeoutMs: number;

  private port: MessagePort | null = null;
  private ready = false;
  private disposed = false;
  private handshakeTimer: ReturnType<typeof setTimeout> | null = null;
  private queuedUpdates: HostContextPatch[] = [];

  constructor(options: HostBridgeOptions) {
    this.options = options;
    this.instanceId = options.instanceId || createBridgeId('slot');
    this.handshakeTimeoutMs = options.handshakeTimeoutMs ?? DEFAULT_HANDSHAKE_TIMEOUT_MS;
  }

  /** Returns true once the plugin has replied READY and received INIT. */
  isReady(): boolean {
    return this.ready && !this.disposed;
  }

  /**
   * Attaches to an iframe's contentWindow by creating a fresh MessageChannel and
   * transferring port2 alongside BRIDGE_HANDSHAKE (targetOrigin '*' for opaque origin).
   */
  attach(targetWindow: MessageTargetLike): void {
    if (this.disposed) return;
    this.teardownPort();

    const channel = new MessageChannel();
    this.port = channel.port1;
    this.port.onmessage = (event: MessageEvent) => {
      this.handlePortMessage(event.data);
    };
    this.port.start();

    this.handshakeTimer = setTimeout(() => {
      if (this.ready || this.disposed) return;
      this.teardownPort();
      this.options.onTimeout?.();
    }, this.handshakeTimeoutMs);

    const handshake: HandshakeMessage = {
      type: 'BRIDGE_HANDSHAKE',
      bridge_protocol_version: BRIDGE_PROTOCOL_VERSION,
      instance_id: this.instanceId,
    };
    // Opaque-origin sandboxed iframes (sandbox="allow-scripts") require targetOrigin "*";
    // subsequent traffic is strictly isolated to the transferred MessagePort.
    targetWindow.postMessage(handshake, '*', [channel.port2]);
  }

  /** Pushes live context updates (theme, tokens, locale, mode, payload) without reloading iframe. */
  updateContext(patch: HostContextPatch): void {
    if (this.disposed) return;
    if (!this.ready || !this.port) {
      this.queuedUpdates.push(patch);
      return;
    }
    const msg: HostToPluginMessage = {
      type: 'UPDATE_CONTEXT',
      ...patch,
    };
    this.port.postMessage(msg);
  }

  /** Tears down the MessagePort and cancels any pending handshake timer. */
  destroy(): void {
    if (this.disposed) return;
    this.disposed = true;
    this.ready = false;
    this.queuedUpdates = [];
    this.teardownPort();
  }

  private teardownPort(): void {
    if (this.handshakeTimer !== null) {
      clearTimeout(this.handshakeTimer);
      this.handshakeTimer = null;
    }
    if (this.port) {
      this.port.onmessage = null;
      this.port.close();
      this.port = null;
    }
  }

  private handlePortMessage(raw: unknown): void {
    if (this.disposed || !isPluginToHostMessage(raw)) {
      return;
    }
    this.dispatchPluginMessage(raw);
  }

  private dispatchPluginMessage(msg: PluginToHostMessage): void {
    switch (msg.type) {
      case 'READY': {
        if (this.ready || msg.instance_id !== this.instanceId) {
          return;
        }
        if (this.handshakeTimer !== null) {
          clearTimeout(this.handshakeTimer);
          this.handshakeTimer = null;
        }
        this.ready = true;
        const initMsg: HostToPluginMessage = {
          type: 'INIT',
          ...this.options.init,
        };
        this.port?.postMessage(initMsg);
        for (const patch of this.queuedUpdates) {
          this.port?.postMessage({ type: 'UPDATE_CONTEXT', ...patch });
        }
        this.queuedUpdates = [];
        this.options.onReady?.();
        break;
      }

      case 'CHANGE':
        if (!this.ready) return;
        this.options.onChange?.(msg.value, msg.client_errors);
        break;

      case 'RESIZE':
        if (!this.ready) return;
        this.options.onResize?.(clampSlotHeight(msg.height));
        break;

      case 'ERROR':
        this.options.onPluginError?.(msg.code, msg.message);
        break;

      case 'READ_ARTIFACT':
        if (!this.ready) return;
        void this.handleReadArtifact(msg);
        break;

      case 'PICK_AND_UPLOAD_FILE':
        if (!this.ready) return;
        void this.handlePickAndUploadFile(msg);
        break;

      case 'UPLOAD_BLOB':
        if (!this.ready) return;
        void this.handleUploadBlob(msg);
        break;
    }
  }

  private async handleReadArtifact(req: ReadArtifactRequestMessage): Promise<void> {
    if (!this.options.onReadArtifact) {
      this.postSafe({
        type: 'READ_ARTIFACT_RESULT',
        request_id: req.request_id,
        ok: false,
        code: 'UNSUPPORTED',
        message: 'readArtifact is not enabled for this slot',
      });
      return;
    }
    try {
      const result = await this.options.onReadArtifact(req);
      this.postSafe(
        {
          type: 'READ_ARTIFACT_RESULT',
          request_id: req.request_id,
          ok: true,
          total_bytes: result.total_bytes,
          offset: result.offset,
          buffer: result.buffer,
        },
        [result.buffer],
      );
    } catch (err) {
      const { code, message } = extractBridgeError(err, 'READ_ARTIFACT_FAILED');
      this.postSafe({
        type: 'READ_ARTIFACT_RESULT',
        request_id: req.request_id,
        ok: false,
        code,
        message,
      });
    }
  }

  private async handlePickAndUploadFile(req: PickAndUploadFileRequestMessage): Promise<void> {
    if (!this.options.onPickAndUploadFile) {
      this.postSafe({
        type: 'UPLOAD_RESULT',
        request_id: req.request_id,
        ok: false,
        code: 'UNSUPPORTED',
        message: 'pickAndUploadFile is not enabled for this slot',
      });
      return;
    }
    try {
      const attachment = await this.options.onPickAndUploadFile(req);
      this.postSafe({
        type: 'UPLOAD_RESULT',
        request_id: req.request_id,
        ok: true,
        attachment,
      });
    } catch (err) {
      const { code, message } = extractBridgeError(err, 'UPLOAD_FAILED');
      this.postSafe({
        type: 'UPLOAD_RESULT',
        request_id: req.request_id,
        ok: false,
        code,
        message,
      });
    }
  }

  private async handleUploadBlob(req: UploadBlobRequestMessage): Promise<void> {
    if (!this.options.onUploadBlob) {
      this.postSafe({
        type: 'UPLOAD_RESULT',
        request_id: req.request_id,
        ok: false,
        code: 'UNSUPPORTED',
        message: 'uploadBlob is not enabled for this slot',
      });
      return;
    }
    try {
      const attachment = await this.options.onUploadBlob(req);
      this.postSafe({
        type: 'UPLOAD_RESULT',
        request_id: req.request_id,
        ok: true,
        attachment,
      });
    } catch (err) {
      const { code, message } = extractBridgeError(err, 'UPLOAD_FAILED');
      this.postSafe({
        type: 'UPLOAD_RESULT',
        request_id: req.request_id,
        ok: false,
        code,
        message,
      });
    }
  }

  private postSafe(msg: HostToPluginMessage, transfer?: Transferable[]): void {
    if (this.disposed || !this.port) return;
    if (transfer && transfer.length > 0) {
      this.port.postMessage(msg, transfer);
    } else {
      this.port.postMessage(msg);
    }
  }
}

function extractBridgeError(err: unknown, fallbackCode: string): { code: string; message: string } {
  if (err instanceof BridgeError) {
    return { code: err.code, message: err.message };
  }
  if (err instanceof Error) {
    return { code: fallbackCode, message: err.message };
  }
  return { code: fallbackCode, message: String(err) };
}

/** Creates a host-side MessageChannel Bridge controller. */
export function createHostBridge(options: HostBridgeOptions): HostBridgeController {
  return new HostBridgeController(options);
}
