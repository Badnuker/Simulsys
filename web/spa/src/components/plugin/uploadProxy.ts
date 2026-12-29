import {
  BridgeError,
  type AttachmentRef,
  type PickAndUploadFileRequestMessage,
  type PluginSlotMode,
  type UploadBlobRequestMessage,
} from '@simulsys/plugin-bridge-sdk';
import { submissionsApi, type AttachmentUploadContext } from '../../api/submissions';

/** Platform maximum attachment upload size (50 MiB). */
export const MAX_ATTACHMENT_UPLOAD_BYTES = 50 * 1024 * 1024;

export interface UploadProxyOptions {
  /** Current slot mode; uploads are blocked in readonly/review modes. */
  getMode: () => PluginSlotMode;
  /** Live host policy, independent of whether editing answer text is allowed. */
  getDisabledReason?: () => string | undefined;
  /** Routes uploads to free-practice or assessment-item endpoint. */
  getUploadContext: () => AttachmentUploadContext | undefined;
  /** Optional file picker override for deterministic testing. */
  pickFileFn?: (accept?: string) => Promise<File | null>;
}

export interface UploadProxy {
  pickAndUploadFile: (req: PickAndUploadFileRequestMessage) => Promise<AttachmentRef>;
  uploadBlob: (req: UploadBlobRequestMessage) => Promise<AttachmentRef>;
}

function matchesAcceptRule(fileName: string, mediaType: string, accept?: string): boolean {
  if (!accept || !accept.trim()) {
    return true;
  }
  const lowerName = fileName.toLowerCase();
  const lowerType = (mediaType || '').toLowerCase();
  const rules = accept
    .split(',')
    .map((part) => part.trim().toLowerCase())
    .filter(Boolean);
  if (rules.length === 0) {
    return true;
  }
  return rules.some((rule) => {
    if (rule === '*' || rule === '*/*') return true;
    if (rule.startsWith('.')) return lowerName.endsWith(rule);
    if (rule.endsWith('/*')) return lowerType.startsWith(rule.slice(0, -1));
    return lowerType === rule;
  });
}

function sanitizeFileName(raw: string): string {
  const trimmed = raw.trim().replace(/[\\/]/g, '_');
  if (!trimmed || trimmed === '.' || trimmed === '..') {
    throw new BridgeError('INVALID_FILE_NAME', 'Attachment filename must be a valid non-empty name');
  }
  return trimmed;
}

function openBrowserFilePicker(accept?: string): Promise<File | null> {
  return new Promise<File | null>((resolve) => {
    const input = document.createElement('input');
    input.type = 'file';
    if (accept) {
      input.accept = accept;
    }
    input.style.display = 'none';

    let settled = false;
    const finish = (file: File | null) => {
      if (settled) return;
      settled = true;
      input.remove();
      resolve(file);
    };

    input.addEventListener('change', () => {
      finish(input.files?.[0] ?? null);
    });
    input.addEventListener('cancel', () => {
      finish(null);
    });

    document.body.appendChild(input);
    input.click();
  });
}

/**
 * Creates a host-side attachment upload proxy for pickAndUploadFile and uploadBlob.
 * Enforces edit mode, extension/type validation, 50 MiB ceiling, and practice/assessment routing.
 */
export function createUploadProxy(options: UploadProxyOptions): UploadProxy {
  const pickFile = options.pickFileFn ?? openBrowserFilePicker;

  function assertEditable(): void {
    const disabledReason = options.getDisabledReason?.();
    if (disabledReason) {
      throw new BridgeError('UPLOAD_DISABLED', disabledReason);
    }
    if (options.getMode() !== 'edit') {
      throw new BridgeError('READONLY_MODE', 'Attachment upload is disabled in readonly/review mode');
    }
  }

  async function uploadValidatedFile(
    file: File,
    accept?: string,
    maxBytes?: number,
  ): Promise<AttachmentRef> {
    const ceiling =
      maxBytes !== undefined && Number.isFinite(maxBytes) && maxBytes > 0
        ? Math.min(Math.floor(maxBytes), MAX_ATTACHMENT_UPLOAD_BYTES)
        : MAX_ATTACHMENT_UPLOAD_BYTES;

    if (file.size > ceiling) {
      throw new BridgeError(
        'FILE_TOO_LARGE',
        `File size (${file.size} bytes) exceeds allowed limit (${ceiling} bytes)`,
      );
    }
    if (!matchesAcceptRule(file.name, file.type, accept)) {
      throw new BridgeError(
        'INVALID_FILE_TYPE',
        `File "${file.name}" does not match allowed type filter "${accept ?? ''}"`,
      );
    }

    const uploaded = await submissionsApi.uploadAttachment(file, options.getUploadContext());
    return {
      name: file.name,
      reference_id: uploaded.reference_id,
      sha256: uploaded.sha256,
      size_bytes: uploaded.size_bytes,
      kind: 'blob',
      media_type: uploaded.media_type || file.type || 'application/octet-stream',
    };
  }

  async function pickAndUploadFile(req: PickAndUploadFileRequestMessage): Promise<AttachmentRef> {
    assertEditable();
    const file = await pickFile(req.accept);
    // The host may have entered preview or read-only mode while the picker was open.
    assertEditable();
    if (!file) {
      throw new BridgeError('USER_CANCELLED', 'File selection was cancelled');
    }
    return uploadValidatedFile(file, req.accept, req.max_bytes);
  }

  async function uploadBlob(req: UploadBlobRequestMessage): Promise<AttachmentRef> {
    assertEditable();
    const safeName = sanitizeFileName(req.name);
    if (req.buffer.byteLength > MAX_ATTACHMENT_UPLOAD_BYTES) {
      throw new BridgeError(
        'FILE_TOO_LARGE',
        `Blob size (${req.buffer.byteLength} bytes) exceeds 50 MiB platform limit`,
      );
    }
    const mediaType = req.media_type?.trim() || 'application/octet-stream';
    const file = new File([req.buffer], safeName, { type: mediaType });
    return uploadValidatedFile(file);
  }

  return {
    pickAndUploadFile,
    uploadBlob,
  };
}
