import { useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';

export interface QuickAddDatasetFileFormProps {
  uploading: boolean;
  onSubmit: (path: string, content: string) => Promise<boolean>;
  onCancel?: () => void;
  variant?: 'inline' | 'elevated';
}

export function QuickAddDatasetFileForm({
  uploading,
  onSubmit,
  onCancel,
  variant = 'inline',
}: QuickAddDatasetFileFormProps) {
  const { t } = useLocale();
  const [filePath, setFilePath] = useState('');
  const [fileContent, setFileContent] = useState('');

  async function handleSubmit() {
    const trimmed = filePath.trim();
    if (!trimmed) return;
    const ok = await onSubmit(trimmed, fileContent);
    if (ok) {
      setFilePath('');
      setFileContent('');
      onCancel?.();
    }
  }

  return (
    <div
      style={{
        border: variant === 'elevated' ? '1px solid var(--border-strong)' : '1px solid var(--border)',
        borderRadius: 'var(--radius-sm)',
        padding: variant === 'elevated' ? '12px' : '10px',
        background: variant === 'elevated' ? 'var(--surface-subtle)' : undefined,
        display: 'flex',
        flexDirection: 'column',
        gap: '8px',
      }}
    >
      <input
        className="input mono"
        placeholder={t('authoring.datasetAddPathPlaceholder')}
        value={filePath}
        onChange={(e) => setFilePath(e.target.value)}
      />
      <textarea
        className="input mono"
        rows={4}
        placeholder={t('authoring.datasetAddContentPlaceholder')}
        value={fileContent}
        onChange={(e) => setFileContent(e.target.value)}
      />
      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
        {onCancel && (
          <button type="button" className="btn btn-sm" onClick={onCancel}>
            {t('authoring.cancel')}
          </button>
        )}
        <button
          type="button"
          className="btn btn-sm btn-primary"
          disabled={uploading}
          onClick={() => void handleSubmit()}
        >
          {t('authoring.datasetAddSubmit')}
        </button>
      </div>
    </div>
  );
}
