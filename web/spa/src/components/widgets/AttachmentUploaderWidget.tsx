import { useRef, useState } from 'react';
import { submissionsApi, type AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { AnswerAttachment } from '../../types/api';
import { formatBytes } from '../../utils/format';

export interface AttachmentUploaderWidgetProps {
  attachments: AnswerAttachment[];
  onChange?: (next: AnswerAttachment[]) => void;
  preview?: boolean;
  uploadContext?: AttachmentUploadContext;
  maxAttachments?: number;
  maxFileBytes?: number;
  accept?: string;
  readOnly?: boolean;
}

const DEFAULT_MAX_FILE_BYTES = 10 * 1024 * 1024; // 10 MiB

function matchesAccept(file: File, accept?: string): boolean {
  if (!accept || !accept.trim()) {
    return true;
  }
  const name = file.name.toLowerCase();
  const type = (file.type || '').toLowerCase();
  const rules = accept
    .split(',')
    .map((part) => part.trim().toLowerCase())
    .filter(Boolean);
  if (rules.length === 0) {
    return true;
  }
  return rules.some((rule) => {
    if (rule === '*' || rule === '*/*') {
      return true;
    }
    if (rule.startsWith('.')) {
      return name.endsWith(rule);
    }
    if (rule.endsWith('/*')) {
      const prefix = rule.slice(0, -1);
      return type.startsWith(prefix);
    }
    return type === rule;
  });
}

export function AttachmentUploaderWidget({
  attachments,
  onChange,
  uploadContext,
  maxAttachments = 5,
  maxFileBytes = DEFAULT_MAX_FILE_BYTES,
  accept,
  readOnly = false,
  preview = false,
}: AttachmentUploaderWidgetProps) {
  const { t } = useLocale();
  const inputRef = useRef<HTMLInputElement | null>(null);
  const [uploading, setUploading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const disabledReason = preview
    ? t('answerControl.previewUploadsDisabled')
    : !onChange ? t('answerControl.uploadsDisabled') : undefined;

  async function handleFiles(files: FileList | null) {
    if (!files || files.length === 0 || readOnly || preview || !onChange) {
      return;
    }
    setError(null);

    const fileArray = Array.from(files);
    if (maxAttachments > 0 && attachments.length + fileArray.length > maxAttachments) {
      setError(t('widgets.attachmentMaxReached', { max: maxAttachments }));
      return;
    }

    for (const file of fileArray) {
      if (file.size > maxFileBytes) {
        setError(t('widgets.attachmentTooLarge', { size: formatBytes(maxFileBytes) }));
        return;
      }
      if (!matchesAccept(file, accept)) {
        setError(t('widgets.attachmentTypeNotAllowed', { accept: accept ?? '' }));
        return;
      }
    }

    setUploading(true);
    try {
      const next = [...attachments];
      for (const file of fileArray) {
        const uploaded = await submissionsApi.uploadAttachment(file, uploadContext);
        next.push({
          name: file.name,
          sha256: uploaded.sha256,
          size_bytes: uploaded.size_bytes,
          kind: 'blob',
          media_type: uploaded.media_type || file.type || 'application/octet-stream',
        });
      }
      onChange(next);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('widgets.attachmentUploadFailed'));
    } finally {
      setUploading(false);
      if (inputRef.current) {
        inputRef.current.value = '';
      }
    }
  }

  function handleRemove(index: number) {
    if (readOnly || preview || !onChange) return;
    const next = attachments.filter((_, i) => i !== index);
    onChange(next);
  }

  return (
    <div
      data-testid="widget-attachment-uploader"
      style={{
        border: '1px solid var(--border)',
        borderRadius: 'var(--radius-sm)',
        padding: '12px 14px',
        background: 'var(--surface-subtle)',
        display: 'flex',
        flexDirection: 'column',
        gap: '10px',
      }}
    >
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '8px',
          flexWrap: 'wrap',
        }}
      >
        <div>
          <strong style={{ fontSize: '14px' }}>{t('widgets.attachmentsTitle')}</strong>
          <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
            {disabledReason ?? t('widgets.attachmentLimitHint', {
              max: maxAttachments,
              size: formatBytes(maxFileBytes),
            })}
          </div>
        </div>

        {!readOnly && (
          <div>
            <input
              ref={inputRef}
              type="file"
              multiple
              accept={accept}
              data-testid="attachment-file-input"
              disabled={Boolean(disabledReason) || uploading}
              style={{ display: 'none' }}
              onChange={(e) => void handleFiles(e.target.files)}
            />
            <button
              type="button"
              className="btn btn-sm"
              disabled={Boolean(disabledReason) || uploading || (maxAttachments > 0 && attachments.length >= maxAttachments)}
              onClick={() => inputRef.current?.click()}
            >
              {uploading ? t('widgets.uploading') : t('widgets.uploadButton')}
            </button>
          </div>
        )}
      </div>

      {error && (
        <div className="alert alert-err" data-testid="attachment-error">
          {error}
        </div>
      )}

      {attachments.length === 0 ? (
        <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
          {t('widgets.attachmentEmpty')}
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
          {attachments.map((att, idx) => (
            <div
              key={`${att.sha256}-${idx}`}
              data-testid={`uploaded-attachment-${idx}`}
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: '10px',
                padding: '7px 10px',
                borderRadius: 'var(--radius-sm)',
                border: '1px solid var(--border)',
                background: 'var(--surface)',
              }}
            >
              <div style={{ minWidth: 0 }}>
                <div style={{ fontWeight: 600, fontSize: '13.5px', wordBreak: 'break-all' }}>
                  {att.name}
                </div>
                <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                  {formatBytes(att.size_bytes)} · {att.media_type || 'application/octet-stream'} ·{' '}
                  {att.sha256.slice(0, 12)}
                </div>
              </div>
              {!readOnly && !disabledReason && (
                <button
                  type="button"
                  className="btn btn-xs btn-danger"
                  onClick={() => handleRemove(idx)}
                >
                  {t('widgets.removeAttachment')}
                </button>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
