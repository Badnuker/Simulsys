import { useEffect, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import type { AnswerAttachment, SubjectivePublicConfig } from '../../types/api';
import type { AttachmentUploadContext } from '../../api/submissions';
import { ConfirmDialog } from '../ui/Dialog';
import { AnswerMarkdown } from './AnswerMarkdown';
import { useInlineImageUpload, type TrialInput } from './useInlineImageUpload';
import { checkSubjectiveAnswer } from '../../utils/subjectiveAnswer';
import { SafeMarkdown } from './SafeMarkdown';

export interface MarkdownEditorWidgetProps {
  value: string;
  onChange: (next: string, images?: Record<string, string>) => void;
  fieldName?: string;
  config?: Partial<SubjectivePublicConfig>;
  attachments?: AnswerAttachment[];
  trial?: TrialInput;
  images?: Record<string, string>;
  uploadContext?: AttachmentUploadContext;
  errors?: SchemaValidationError[];
  readOnly?: boolean;
}

type ViewMode = 'edit' | 'preview' | 'split';

export function MarkdownEditorWidget({
  value,
  onChange,
  fieldName = 'text',
  config,
  attachments,
  trial,
  images,
  uploadContext,
  errors,
  readOnly = false,
}: MarkdownEditorWidgetProps) {
  const { t } = useLocale();
  const [mode, setMode] = useState<ViewMode>(readOnly ? 'preview' : 'split');
  const [restoring, setRestoring] = useState(false);
  const { min_words: minWords, max_words: maxWords, answer_template_md: template } = config ?? {};
  const { words, issue, state, fileIssue } = checkSubjectiveAnswer(config, value,
    !!(trial?.files ?? attachments)?.length, trial?.images ?? images);
  const fieldError = errors?.find((e) => e.field === fieldName || e.path === `/${fieldName}`);
  const editor = useRef<HTMLTextAreaElement>(null);
  const disabled = config?.allow_inline_images === false;
  const context = !disabled && !readOnly && config?.answer_mode ? uploadContext : undefined;
  const local = !disabled && !readOnly ? trial : undefined;
  const upload = useInlineImageUpload({ editor, context, trial: local, attachments, text: value, onChange });
  useEffect(() => {
    if (!fieldError) return;
    if (mode === 'preview') setMode('edit');
    else editor.current?.focus();
  }, [fieldError, mode]);

  const effectiveMode: ViewMode = readOnly ? 'preview' : mode;

  return (
    <div
      data-testid="widget-markdown-editor"
      data-readonly={readOnly ? 'true' : 'false'}
      style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}
    >
      {config?.answer_instructions_md && <div>
        <strong>{t('authoring.subjective.instructions')}</strong>
        <SafeMarkdown content={config.answer_instructions_md} />
      </div>}
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '8px',
          flexWrap: 'wrap',
        }}
      >
        {!readOnly && (
          <div style={{ display: 'inline-flex', gap: '4px' }}>
            {(['edit', 'split', 'preview'] as const).map((m) => (
              <button
                key={m}
                type="button"
                className={`btn btn-xs${effectiveMode === m ? ' btn-primary' : ''}`}
                onClick={() => setMode(m)}
              >
                {m === 'edit'
                  ? t('widgets.editorModeEdit')
                  : m === 'split'
                    ? t('widgets.editorModeSplit')
                    : t('widgets.editorModePreview')}
              </button>
            ))}
          </div>
        )}

        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
          <span
            className={`badge mono ${issue ? 'badge-warn' : 'badge-answered'}`}
            data-testid="markdown-word-count"
          >
            {t('widgets.wordCount')}: {words}
            {typeof minWords === 'number' || typeof maxWords === 'number'
              ? ` (${minWords ?? 0}–${maxWords ?? '∞'})`
              : ''}
          </span>
          {config?.answer_mode && <span aria-live="polite">
            {t(`groupSolving.${trial?.invalid ? 'partial' : state}`)}{issue && ` · ${t(issue)}`}{fileIssue && ` · ${t(fileIssue)}`}
          </span>}
          {template && !readOnly && <>
            <button type="button" className="btn btn-xs" disabled={value === template} onClick={() => setRestoring(true)}>
              {t('answerControl.restoreTemplate')}
            </button>
            <ConfirmDialog open={restoring} title={t('answerControl.restoreTemplate')}
              description={t('answerControl.confirmRestore')} confirmLabel={t('answerControl.restoreTemplate')}
              onClose={() => setRestoring(false)} onConfirm={() => {
                setRestoring(false);
                upload.cancel();
                onChange(template);
              }} />
          </>}
        </div>
      </div>

      {!readOnly && config?.answer_mode && <small>
        {disabled ? t('answerControl.disabledImages') : upload.uploading && !local ? t('answerControl.imageUploading')
          : context || local ? t('answerControl.imageHint') : t('answerControl.allowImages')}
      </small>}
      {upload.error && <div role="alert" className="alert alert-err">{upload.error}</div>}
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: effectiveMode === 'split' ? 'repeat(auto-fit, minmax(min(100%, 17rem), 1fr))' : 'minmax(0, 1fr)',
          gap: '12px',
        }}
      >
        {effectiveMode !== 'preview' && (
          <textarea
            data-testid="markdown-editor-textarea"
            ref={editor}
            aria-label={t('problems.answerAreaTitle')}
            className="input mono"
            rows={12}
            style={{ resize: 'vertical', minHeight: '240px', lineHeight: 1.55 }}
            placeholder={t('widgets.markdownPlaceholder')}
            value={value}
            disabled={readOnly}
            onPaste={event => {
              if (!event.clipboardData.files.length) return;
              event.preventDefault();
              void upload.insert(event.clipboardData.files);
            }}
            onDragOver={event => { if (event.dataTransfer.types.includes('Files')) event.preventDefault(); }}
            onDrop={event => {
              if (!event.dataTransfer.files.length) return;
              event.preventDefault();
              event.stopPropagation();
              void upload.insert(event.dataTransfer.files);
            }}
            onChange={event => {
              if (!event.target.value) upload.cancel();
              onChange(event.target.value);
            }}
          />
        )}

        {effectiveMode !== 'edit' && (
          <div
            data-testid="markdown-editor-preview"
            style={{
              minHeight: '240px',
              padding: '12px 14px',
              borderRadius: 'var(--radius-sm)',
              border: '1px solid var(--border)',
              background: 'var(--surface-subtle)',
              overflowY: 'auto',
            }}
          >
            {value.trim() ? (
              <AnswerMarkdown text={value} images={images} config={config} local={local?.images} />
            ) : (
              <span style={{ color: 'var(--text-soft)', fontSize: '13.5px' }}>
                {t('widgets.previewEmpty')}
              </span>
            )}
          </div>
        )}
      </div>

      {fieldError && (
        <div style={{ fontSize: '13px', color: 'var(--err)' }}>{fieldError.message}</div>
      )}
    </div>
  );
}
