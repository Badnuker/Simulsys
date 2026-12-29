/** Canonical Bridge protocol version. */
export const BRIDGE_PROTOCOL_VERSION = '1' as const;

export const MIN_SLOT_HEIGHT_PX = 80;
export const MAX_SLOT_HEIGHT_PX = 4000;
export const DEFAULT_HANDSHAKE_TIMEOUT_MS = 5000;
export const DEFAULT_CHANGE_DEBOUNCE_MS = 120;

export type PluginSlotType = 'problem_editor' | 'answer_input' | 'report_viewer';
export type PluginSlotMode = 'edit' | 'readonly' | 'review';
export type ReportViewerMode = 'augment' | 'replace';
export type PluginTheme = 'light' | 'dark';
export type PluginLocale = 'zh-CN' | 'en-US';

export interface ClientValidationError {
  path: string;
  message: string;
}

export interface AttachmentRef {
  reference_id?: string;
  name: string;
  sha256: string;
  size_bytes: number;
  kind: 'blob';
  media_type: string;
}

export interface HandshakeMessage {
  type: 'BRIDGE_HANDSHAKE';
  bridge_protocol_version: typeof BRIDGE_PROTOCOL_VERSION;
  instance_id: string;
}

export interface InitMessage {
  type: 'INIT';
  slot: PluginSlotType;
  mode: PluginSlotMode;
  report_mode?: ReportViewerMode;
  theme: PluginTheme;
  tokens: Record<string, string>;
  locale: PluginLocale;
  payload: unknown;
}

export interface UpdateContextMessage {
  type: 'UPDATE_CONTEXT';
  theme?: PluginTheme;
  tokens?: Record<string, string>;
  locale?: PluginLocale;
  mode?: PluginSlotMode;
  payload?: unknown;
}

export interface ReadArtifactOkMessage {
  type: 'READ_ARTIFACT_RESULT';
  request_id: string;
  ok: true;
  total_bytes: number;
  offset: number;
  buffer: ArrayBuffer;
}

export interface ReadArtifactErrMessage {
  type: 'READ_ARTIFACT_RESULT';
  request_id: string;
  ok: false;
  code: string;
  message: string;
}

export interface UploadOkMessage {
  type: 'UPLOAD_RESULT';
  request_id: string;
  ok: true;
  attachment: AttachmentRef;
}

export interface UploadErrMessage {
  type: 'UPLOAD_RESULT';
  request_id: string;
  ok: false;
  code: string;
  message: string;
}

export type HostToPluginMessage =
  | InitMessage
  | UpdateContextMessage
  | ReadArtifactOkMessage
  | ReadArtifactErrMessage
  | UploadOkMessage
  | UploadErrMessage;

export interface ReadyMessage {
  type: 'READY';
  bridge_protocol_version: typeof BRIDGE_PROTOCOL_VERSION;
  instance_id: string;
}

export interface ChangeMessage {
  type: 'CHANGE';
  value: unknown;
  client_errors?: ClientValidationError[];
}

export interface ResizeMessage {
  type: 'RESIZE';
  height: number;
}

export interface ErrorMessage {
  type: 'ERROR';
  code: string;
  message: string;
}

export interface ReadArtifactRequestMessage {
  type: 'READ_ARTIFACT';
  request_id: string;
  artifact_id: string;
  offset?: number;
  length?: number;
}

export interface PickAndUploadFileRequestMessage {
  type: 'PICK_AND_UPLOAD_FILE';
  request_id: string;
  accept?: string;
  max_bytes?: number;
}

export interface UploadBlobRequestMessage {
  type: 'UPLOAD_BLOB';
  request_id: string;
  name: string;
  media_type?: string;
  buffer: ArrayBuffer;
}

export type PluginToHostMessage =
  | ReadyMessage
  | ChangeMessage
  | ResizeMessage
  | ErrorMessage
  | ReadArtifactRequestMessage
  | PickAndUploadFileRequestMessage
  | UploadBlobRequestMessage;

export interface ReadArtifactOptions {
  offset?: number;
  length?: number;
}

export interface ReadArtifactResult {
  total_bytes: number;
  offset: number;
  buffer: ArrayBuffer;
}

export interface PickAndUploadFileOptions {
  accept?: string;
  max_bytes?: number;
}

export interface UploadBlobOptions {
  name: string;
  media_type?: string;
  buffer: ArrayBuffer | Uint8Array;
}

/** Structured error surfaced across the MessageChannel Bridge boundary. */
export class BridgeError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.name = 'BridgeError';
    this.code = code;
  }
}

/** Minimal postMessage target abstraction (satisfied by Window and iframe.contentWindow). */
export interface MessageTargetLike {
  postMessage(message: unknown, targetOrigin: string, transfer?: Transferable[]): void;
}

/** Minimal window event source abstraction for plugin-side handshake listening. */
export interface WindowEventTargetLike {
  addEventListener(type: 'message', listener: (ev: MessageEvent) => void): void;
  removeEventListener(type: 'message', listener: (ev: MessageEvent) => void): void;
}

const VALID_SLOTS = new Set<string>(['problem_editor', 'answer_input', 'report_viewer']);
const VALID_MODES = new Set<string>(['edit', 'readonly', 'review']);
const VALID_THEMES = new Set<string>(['light', 'dark']);
const VALID_LOCALES = new Set<string>(['zh-CN', 'en-US']);

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function isStringRecord(value: unknown): value is Record<string, string> {
  if (!isRecord(value)) return false;
  return Object.values(value).every((v) => typeof v === 'string');
}

function isNonEmptyString(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0;
}

// A MessagePort may deliver buffers from a different realm. Check the intrinsic
// brand without copying bytes or trusting a caller-supplied Symbol.toStringTag.
const getBufferLength = Object.getOwnPropertyDescriptor(ArrayBuffer.prototype, 'byteLength')!.get!;
function isArrayBuffer(value: unknown): value is ArrayBuffer {
  if (!isRecord(value)) return false;
  try {
    getBufferLength.call(value);
    return true;
  } catch {
    return false;
  }
}

/** Clamps a plugin-reported iframe height strictly to [80, 4000] pixels. */
export function clampSlotHeight(height: number): number {
  if (!Number.isFinite(height)) {
    return height === Number.POSITIVE_INFINITY ? MAX_SLOT_HEIGHT_PX : MIN_SLOT_HEIGHT_PX;
  }
  const rounded = Math.round(height);
  if (rounded < MIN_SLOT_HEIGHT_PX) return MIN_SLOT_HEIGHT_PX;
  if (rounded > MAX_SLOT_HEIGHT_PX) return MAX_SLOT_HEIGHT_PX;
  return rounded;
}

/** Type guard for the initial host-to-iframe BRIDGE_HANDSHAKE message. */
export function isHandshakeMessage(value: unknown): value is HandshakeMessage {
  if (!isRecord(value)) return false;
  return (
    value.type === 'BRIDGE_HANDSHAKE' &&
    value.bridge_protocol_version === BRIDGE_PROTOCOL_VERSION &&
    isNonEmptyString(value.instance_id)
  );
}

/** Type guard for canonical Host -> Plugin messages over MessagePort. */
export function isHostToPluginMessage(value: unknown): value is HostToPluginMessage {
  if (!isRecord(value) || typeof value.type !== 'string') return false;
  switch (value.type) {
    case 'INIT':
      return (
        typeof value.slot === 'string' &&
        VALID_SLOTS.has(value.slot) &&
        typeof value.mode === 'string' &&
        VALID_MODES.has(value.mode) &&
        (value.report_mode === undefined ||
          value.report_mode === 'augment' ||
          value.report_mode === 'replace') &&
        typeof value.theme === 'string' &&
        VALID_THEMES.has(value.theme) &&
        isStringRecord(value.tokens) &&
        typeof value.locale === 'string' &&
        VALID_LOCALES.has(value.locale)
      );
    case 'UPDATE_CONTEXT':
      return (
        (value.theme === undefined ||
          (typeof value.theme === 'string' && VALID_THEMES.has(value.theme))) &&
        (value.tokens === undefined || isStringRecord(value.tokens)) &&
        (value.locale === undefined ||
          (typeof value.locale === 'string' && VALID_LOCALES.has(value.locale))) &&
        (value.mode === undefined ||
          (typeof value.mode === 'string' && VALID_MODES.has(value.mode)))
      );
    case 'READ_ARTIFACT_RESULT':
      if (!isNonEmptyString(value.request_id) || typeof value.ok !== 'boolean') return false;
      if (value.ok) {
        return (
          typeof value.total_bytes === 'number' &&
          typeof value.offset === 'number' &&
          isArrayBuffer(value.buffer)
        );
      }
      return typeof value.code === 'string' && typeof value.message === 'string';
    case 'UPLOAD_RESULT':
      if (!isNonEmptyString(value.request_id) || typeof value.ok !== 'boolean') return false;
      if (value.ok) {
        return (
          isRecord(value.attachment) &&
          typeof value.attachment.name === 'string' &&
          typeof value.attachment.sha256 === 'string' &&
          typeof value.attachment.size_bytes === 'number' &&
          value.attachment.kind === 'blob' &&
          typeof value.attachment.media_type === 'string'
        );
      }
      return typeof value.code === 'string' && typeof value.message === 'string';
    default:
      return false;
  }
}

/** Type guard for canonical Plugin -> Host messages over MessagePort. */
export function isPluginToHostMessage(value: unknown): value is PluginToHostMessage {
  if (!isRecord(value) || typeof value.type !== 'string') return false;
  switch (value.type) {
    case 'READY':
      return (
        value.bridge_protocol_version === BRIDGE_PROTOCOL_VERSION &&
        isNonEmptyString(value.instance_id)
      );
    case 'CHANGE':
      if (value.client_errors !== undefined) {
        if (!Array.isArray(value.client_errors)) return false;
        const ok = value.client_errors.every(
          (item) =>
            isRecord(item) && typeof item.path === 'string' && typeof item.message === 'string',
        );
        if (!ok) return false;
      }
      return 'value' in value;
    case 'RESIZE':
      return typeof value.height === 'number' && Number.isFinite(value.height);
    case 'ERROR':
      return isNonEmptyString(value.code) && typeof value.message === 'string';
    case 'READ_ARTIFACT':
      return (
        isNonEmptyString(value.request_id) &&
        isNonEmptyString(value.artifact_id) &&
        (value.offset === undefined || typeof value.offset === 'number') &&
        (value.length === undefined || typeof value.length === 'number')
      );
    case 'PICK_AND_UPLOAD_FILE':
      return (
        isNonEmptyString(value.request_id) &&
        (value.accept === undefined || typeof value.accept === 'string') &&
        (value.max_bytes === undefined || typeof value.max_bytes === 'number')
      );
    case 'UPLOAD_BLOB':
      return (
        isNonEmptyString(value.request_id) &&
        isNonEmptyString(value.name) &&
        (value.media_type === undefined || typeof value.media_type === 'string') &&
        isArrayBuffer(value.buffer)
      );
    default:
      return false;
  }
}

/** Generates a collision-resistant identifier without external dependencies. */
export function createBridgeId(prefix: string): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `${prefix}-${crypto.randomUUID()}`;
  }
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}
