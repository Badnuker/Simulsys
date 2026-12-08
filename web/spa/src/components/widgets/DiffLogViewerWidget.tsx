import { useMemo, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';

export interface DiffLogViewerWidgetProps {
  content: string;
  title?: string;
  mode?: 'auto' | 'diff' | 'log';
  truncated?: boolean;
  maxHeight?: number;
}

function classifyDiffLine(line: string, isDiffMode: boolean): string {
  if (!isDiffMode) {
    return 'diff-log-line';
  }
  if (line.startsWith('@@')) {
    return 'diff-log-line diff-line-hunk';
  }
  if (line.startsWith('+++') || line.startsWith('---')) {
    return 'diff-log-line diff-line-hunk';
  }
  if (line.startsWith('+')) {
    return 'diff-log-line diff-line-add';
  }
  if (line.startsWith('-')) {
    return 'diff-log-line diff-line-del';
  }
  return 'diff-log-line';
}

export function DiffLogViewerWidget({
  content,
  title,
  mode = 'auto',
  truncated = false,
  maxHeight = 320,
}: DiffLogViewerWidgetProps) {
  const { t } = useLocale();
  const [copied, setCopied] = useState(false);

  const lines = useMemo(() => {
    if (!content) {
      return [];
    }
    return content.replace(/\r\n/g, '\n').split('\n');
  }, [content]);

  const isDiff = useMemo(() => {
    if (mode === 'diff') return true;
    if (mode === 'log') return false;
    return lines.some(
      (line) =>
        line.startsWith('@@') ||
        line.startsWith('--- ') ||
        line.startsWith('+++ ') ||
        line.startsWith('diff --git'),
    );
  }, [lines, mode]);

  async function handleCopy() {
    if (!content || !navigator.clipboard?.writeText) {
      return;
    }
    try {
      await navigator.clipboard.writeText(content);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      // Clipboard API unavailable in restricted environment.
    }
  }

  return (
    <div data-testid="widget-diff-log-viewer">
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '8px',
          marginBottom: '6px',
          flexWrap: 'wrap',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <span style={{ fontSize: '13px', fontWeight: 600, color: 'var(--text-muted)' }}>
            {title || t('widgets.diffViewerTitle')}
          </span>
          {truncated && (
            <span className="badge badge-warn">{t('widgets.diffLogTruncated')}</span>
          )}
        </div>
        {content && (
          <button type="button" className="btn btn-xs" onClick={handleCopy}>
            {copied ? t('common.copied') : t('common.copy')}
          </button>
        )}
      </div>

      {lines.length === 0 ? (
        <div
          style={{
            padding: '12px 14px',
            borderRadius: 'var(--radius-sm)',
            border: '1px solid var(--border)',
            background: 'var(--surface-subtle)',
            color: 'var(--text-soft)',
            fontSize: '13.5px',
          }}
        >
          {t('widgets.diffLogEmpty')}
        </div>
      ) : (
        <div className="diff-log-box" style={{ maxHeight }}>
          {lines.map((line, index) => (
            <div key={index} className={classifyDiffLine(line, isDiff)}>
              <span className="diff-log-ln">{index + 1}</span>
              <span>{line || ' '}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
