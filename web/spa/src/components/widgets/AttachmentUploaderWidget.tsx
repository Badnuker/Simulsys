import { useEffect, useRef, useState } from 'react';
import { ApiError } from '../../api/client';
import { submissionsApi, type AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { AnswerAttachment, SubjectivePublicConfig } from '../../types/api';
import { effectiveLimits, useFileLimits, type AttachmentLimits } from '../../utils/answerFiles';
import { LocalAttachmentPreview } from './AnswerAttachments';
import { formatBytes } from '../../utils/format';

export interface AttachmentUploaderWidgetProps {
  attachments?: AnswerAttachment[];
  trial?: {
    files: File[];
    issues: (string | undefined)[];
    limits?: AttachmentLimits | null;
    change: (files: File[]) => void;
  };
  validationError?: { message: string };
  onChange?: (next: AnswerAttachment[]) => void;
  preview?: boolean;
  uploadContext?: AttachmentUploadContext;
  rules?: Partial<SubjectivePublicConfig>;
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
      return name.length > rule.length && name.endsWith(rule);
    }
    if (rule.endsWith('/*')) {
      const prefix = rule.slice(0, -1);
      return type.startsWith(prefix);
    }
    return type === rule;
  });
}

export function attachmentIssue(
  file: File, count: number, total: number, limits: AttachmentLimits, accept: string | undefined,
  t: ReturnType<typeof useLocale>['t'],
) {
  if (count > limits.count) return t('widgets.attachmentMaxReached', { max: limits.count });
  if (file.size > limits.file_bytes) return t('widgets.attachmentTooLarge', { size: formatBytes(limits.file_bytes) });
  if (total > limits.total_bytes) return t('answerFiles.totalError', { total: formatBytes(limits.total_bytes) });
  if (!file.name || file.name.trim() !== file.name || /[/\\\r\n\0]/.test(file.name) || /^\.{1,2}$/.test(file.name)) {
    return t('answerFiles.invalidName');
  }
  if (!matchesAccept(file, accept)) return t('widgets.attachmentTypeNotAllowed', { accept: accept ?? '' });
}

const empty: AnswerAttachment[] = [];

export function AttachmentUploaderWidget({
  attachments = empty,
  trial,
  validationError,
  onChange,
  uploadContext,
  rules,
  maxAttachments: defaultCount = 5,
  maxFileBytes: defaultBytes = DEFAULT_MAX_FILE_BYTES,
  accept: defaultAccept,
  readOnly = false,
  preview = false,
}: AttachmentUploaderWidgetProps) {
  const { t } = useLocale();
  const inputRef = useRef<HTMLInputElement | null>(null);
  const choose = useRef<HTMLButtonElement>(null);
  const [uploading, setUploading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const remote = useFileLimits(Boolean(rules && !trial && !preview && onChange && !readOnly));
  const limits = trial ? trial.limits : rules && remote && effectiveLimits(rules, remote);
  const maxAttachments = limits?.count ?? defaultCount;
  const maxFileBytes = limits?.file_bytes ?? defaultBytes;
  const listed = trial?.files ?? attachments;
  const accept = rules?.allowed_extensions?.join(',') || defaultAccept;
  const disabledReason = preview && !trial ? t('answerControl.previewUploadsDisabled')
    : !onChange && !trial ? t('answerControl.uploadsDisabled')
    : rules && !limits ? t(limits === null ? 'answerFiles.unavailable' : 'common.loading') : undefined;
  useEffect(() => {
    if (validationError && !disabledReason) choose.current?.focus();
  }, [validationError, disabledReason]);
  const pending = useRef<(() => void) | null>(null);
  useEffect(() => {
    setError(null);
    return () => { pending.current?.(); };
  }, [listed, readOnly, accept, maxAttachments, maxFileBytes, limits?.total_bytes]);

  async function handleFiles(files: FileList | null) {
    if (!files?.length || readOnly || disabledReason || pending.current) {
      return;
    }
    setError(null);

    const fileArray = Array.from(files);
    if (inputRef.current) inputRef.current.value = '';
    const bounds = limits ?? { count: maxAttachments || Infinity, file_bytes: maxFileBytes, total_bytes: Infinity };
    let total = listed.reduce((sum, file) => sum + ('size_bytes' in file ? file.size_bytes : file.size), 0);
    for (const file of fileArray) {
      total += file.size;
      const issue = attachmentIssue(file, listed.length + fileArray.length, total, bounds, accept, t);
      if (issue) { setError(issue); return; }
    }
    if (trial) {
      trial.change([...trial.files, ...fileArray]);
      return;
    }
    if (!onChange) return;

    function finish() {
      if (pending.current !== finish) return;
      pending.current = null;
      setUploading(false);
      uploadContext?.onUploading?.(false);
    }
    pending.current = finish;
    uploadContext?.onUploading?.(true);
    setUploading(true);
    try {
      const next = [...attachments];
      for (const file of fileArray) {
        const uploaded = await submissionsApi.uploadAttachment(file, uploadContext, next);
        if (pending.current !== finish) return;
        next.push({
          reference_id: uploaded.reference_id,
          name: file.name,
          sha256: uploaded.sha256,
          size_bytes: uploaded.size_bytes,
          kind: 'blob',
          media_type: uploaded.media_type || file.type || 'application/octet-stream',
        });
      }
      onChange(next);
    } catch (err) {
      if (pending.current !== finish) return;
      setError(t(uploadContext?.memberId && err instanceof ApiError && err.status === 413 ? 'groupSolving.quota'
        : err instanceof ApiError && (err.status === 403 || err.status === 409) ? 'answerFiles.denied'
        : err instanceof ApiError && (err.status === 413 || err.status === 400) ? 'answerFiles.changed'
        : 'widgets.attachmentUploadFailed'));
    } finally {
      finish();
    }
  }

  function handleRemove(index: number) {
    if (trial) trial.change(trial.files.filter((_, i) => i !== index));
    else onChange?.(attachments.filter((_, i) => i !== index));
  }

  return (
    <div
      data-testid="widget-attachment-uploader"
      onDragOver={event => event.preventDefault()}
      onDrop={event => {
        event.preventDefault();
        event.stopPropagation();
        void handleFiles(event.dataTransfer.files);
      }}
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
            {disabledReason ?? (limits ? t('answerFiles.limits', {
              count: limits.count, single: formatBytes(limits.file_bytes), total: formatBytes(limits.total_bytes),
              types: accept || t('answerFiles.any'),
            }) : t('widgets.attachmentLimitHint', { max: maxAttachments, size: formatBytes(maxFileBytes) }))}
            {!disabledReason && !readOnly && <div>{t('answerFiles.drop')}</div>}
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
              disabled={Boolean(disabledReason) || uploading || (maxAttachments > 0 && listed.length >= maxAttachments)}
              ref={choose}
              onClick={() => inputRef.current?.click()}
            >
              {trial ? t('answerFiles.choose') : uploading ? t('widgets.uploading') : t('widgets.uploadButton')}
            </button>
          </div>
        )}
      </div>

      {(error || validationError) && (
        <div role="alert" className="alert alert-err" data-testid="attachment-error">
          {error ?? validationError?.message}
        </div>
      )}

      {listed.length === 0 ? (
        <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
          {t(trial ? 'answerFiles.noneSelected' : 'widgets.attachmentEmpty')}
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
          {listed.map((att, idx) => (
            <div
              key={`${att.name}-${idx}`}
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
                  {'size_bytes' in att
                    ? <>{formatBytes(att.size_bytes)} · {att.media_type || 'application/octet-stream'} · {att.sha256.slice(0, 12)}</>
                    : <>{formatBytes(att.size)} · {att.type || 'application/octet-stream'}</>}
                </div>
                {trial?.issues[idx] && <div role="alert" className="subjective-error">{trial.issues[idx]}</div>}
              </div>
              {'size' in att && <LocalAttachmentPreview file={att} />}
              {!readOnly && (trial || (!preview && onChange)) && (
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
