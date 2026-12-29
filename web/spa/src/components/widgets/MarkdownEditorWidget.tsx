import { useEffect, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import type { SubjectivePublicConfig } from '../../types/api';
import { checkSubjectiveAnswer } from '../../utils/subjectiveAnswer';
import { SafeMarkdown } from './SafeMarkdown';

export interface MarkdownEditorWidgetProps {
  value: string;
  onChange: (next: string) => void;
  fieldName?: string;
  config?: Partial<SubjectivePublicConfig>;
  hasAttachments?: boolean;
  errors?: SchemaValidationError[];
  readOnly?: boolean;
}

type ViewMode = 'edit' | 'preview' | 'split';

export function MarkdownEditorWidget({
  value,
  onChange,
  fieldName = 'text',
  config,
  hasAttachments,
  errors,
  readOnly = false,
}: MarkdownEditorWidgetProps) {
  const { t } = useLocale();
  const [mode, setMode] = useState<ViewMode>(readOnly ? 'preview' : 'split');
  const { min_words: minWords, max_words: maxWords, answer_template_md: template } = config ?? {};
  const { words, issue, state } = checkSubjectiveAnswer(config, value, hasAttachments);
  const fieldError = errors?.find((e) => e.field === fieldName || e.path === `/${fieldName}`);
  const editor = useRef<HTMLTextAreaElement>(null);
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
            className={`badge mono ${issue ? 'badge-warn' : 'badge-ok'}`}
            data-testid="markdown-word-count"
          >
            {t('widgets.wordCount')}: {words}
            {typeof minWords === 'number' || typeof maxWords === 'number'
              ? ` (${minWords ?? 0}–${maxWords ?? '∞'})`
              : ''}
          </span>
          {config?.answer_mode && <span aria-live="polite">
            {t(`groupSolving.${state}`)}{issue && ` · ${t(issue)}`}
          </span>}
          {template && !readOnly && <button type="button" className="btn btn-xs" disabled={value === template}
            onClick={() => { if (window.confirm(t('answerControl.confirmRestore'))) onChange(template); }}>
            {t('answerControl.restoreTemplate')}
          </button>}
        </div>
      </div>

      <div
        style={{
          display: 'grid',
          gridTemplateColumns: effectiveMode === 'split' ? '1fr 1fr' : '1fr',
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
            onChange={(e) => onChange(e.target.value)}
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
              <SafeMarkdown content={value} />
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
