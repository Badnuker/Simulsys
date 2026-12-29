import { useId, useLayoutEffect, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { SafeMarkdown } from '../widgets/SafeMarkdown';
import { useDraftImages } from './DraftImages';

const formats = [
  ['authoring.subjective.bold', '**', '**'],
  ['authoring.subjective.italic', '*', '*'],
  ['authoring.subjective.heading', '## ', ''],
  ['authoring.subjective.list', '- ', ''],
  ['authoring.subjective.quote', '> ', ''],
  ['authoring.subjective.link', '[', '](https://)'],
  ['authoring.subjective.math', '$', '$'],
  ['authoring.subjective.table', '\n| ', ' | B |\n| --- | --- |\n| 1 | 2 |\n'],
  ['authoring.subjective.code', '\n```\n', '\n```\n'],
] as const;

interface MarkdownFieldProps {
  label: string;
  value: string;
  onChange: (value: string) => void;
  compact?: boolean;
  field?: string;
  invalid?: boolean;
  describedBy?: string;
  reveal?: object;
  testId?: string;
}

export function MarkdownField({ label, value, onChange, compact, field, invalid, describedBy, reveal, testId }: MarkdownFieldProps) {
  const { t } = useLocale();
  const id = useId();
  const input = useRef<HTMLTextAreaElement>(null);
  const images = useDraftImages(input, value, onChange);
  const [tools, setTools] = useState(!compact);
  const [expanded, setExpanded] = useState(false);
  const [preview, setPreview] = useState(false);
  useLayoutEffect(() => { if (reveal) setPreview(false); }, [reveal]);

  function insert(prefix: string, suffix: string) {
    const field = input.current;
    if (!field) return;
    const start = field.selectionStart;
    const end = field.selectionEnd;
    const replacement = prefix + value.slice(start, end) + suffix;
    field.focus();
    // Native editing preserves the textarea's undo/redo stack.
    if (!document.execCommand?.('insertText', false, replacement)) {
      field.setRangeText(replacement, start, end, 'end');
      onChange(field.value);
    }
    field.setSelectionRange(start + prefix.length, end + prefix.length);
  }

  return (
    <div className="subjective-markdown" data-expanded={expanded} onKeyDown={event => {
      if (expanded && event.key === 'Escape') {
        event.stopPropagation();
        setExpanded(false);
      }
    }}>
      <div className="subjective-row">
        <label htmlFor={id}><strong>{label}</strong></label>
        {compact && <button className="btn btn-xs" type="button" aria-expanded={tools}
          onClick={() => setTools(!tools)}>{t('authoring.subjective.tools')}</button>}
        <button className="btn btn-xs" type="button" onClick={() => setPreview(!preview)}>
          {preview ? t('widgets.editorModeEdit') : t('widgets.editorModePreview')}
        </button>
        <button className="btn btn-xs" type="button" onClick={() => setExpanded(!expanded)}>
          {expanded ? t('authoring.subjective.collapse') : t('authoring.subjective.expand')}
        </button>
      </div>
      {tools && !preview && <div className="subjective-row">
        {images.tools}
        {formats.map(([format, prefix, suffix]) => (
          <button key={format} className="btn btn-xs" type="button" onClick={() => insert(prefix, suffix)}>
            {t(format)}
          </button>
        ))}
      </div>}
      {images.error}
      <textarea className="input mono" id={id} ref={input} value={value} hidden={preview} data-testid={testId}
        data-subjective-field={field} aria-invalid={invalid} aria-describedby={describedBy}
        rows={compact ? 4 : 10} onChange={event => images.change(event.target.value)}
        onPaste={event => {
          if (!event.clipboardData.files.length) return;
          event.preventDefault();
          void images.upload(event.clipboardData.files);
        }}
        onDragOver={event => { if (event.dataTransfer.types.includes('Files')) event.preventDefault(); }}
        onDrop={event => {
          if (!event.dataTransfer.files.length) return;
          event.preventDefault();
          void images.upload(event.dataTransfer.files);
        }} />
      {preview && <SafeMarkdown content={value} />}
    </div>
  );
}
