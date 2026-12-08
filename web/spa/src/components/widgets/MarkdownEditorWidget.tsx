import { useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { countWords } from '../../utils/safeMarkdown';
import { SafeMarkdown } from './SafeMarkdown';

export interface MarkdownEditorWidgetProps {
  value: string;
  onChange: (next: string) => void;
  fieldName?: string;
  minWords?: number;
  maxWords?: number;
  errors?: SchemaValidationError[];
  readOnly?: boolean;
}

type ViewMode = 'edit' | 'preview' | 'split';

export function MarkdownEditorWidget({
  value,
  onChange,
  fieldName = 'text',
  minWords,
  maxWords,
  errors,
  readOnly = false,
}: MarkdownEditorWidgetProps) {
  const { t } = useLocale();
  const [mode, setMode] = useState<ViewMode>(readOnly ? 'preview' : 'split');
  const words = countWords(value);

  const fieldError = errors?.find((e) => e.field === fieldName || e.path === `/${fieldName}`);
  const overMax = typeof maxWords === 'number' && maxWords > 0 && words > maxWords;
  const underMin = typeof minWords === 'number' && minWords > 0 && words < minWords;

  const effectiveMode: ViewMode = readOnly ? 'preview' : mode;

  return (
    <div
      data-testid="widget-markdown-editor"
      data-readonly={readOnly ? 'true' : 'false'}
      style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}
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
            className={`badge mono ${overMax ? 'badge-err' : underMin ? 'badge-warn' : ''}`}
            data-testid="markdown-word-count"
          >
            {t('widgets.wordCount')}: {words}
            {typeof minWords === 'number' || typeof maxWords === 'number'
              ? ` (${minWords ?? 0}–${maxWords ?? '∞'})`
              : ''}
          </span>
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
