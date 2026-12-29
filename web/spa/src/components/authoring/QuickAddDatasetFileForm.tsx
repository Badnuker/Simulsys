import { useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { ConfirmDialog, Dialog, DialogClose } from '../ui/Dialog';
import { PersistentError } from '../ui/Feedback';

export interface QuickAddDatasetFileFormProps {
  uploading: boolean;
  onSubmit: (path: string, content: string) => Promise<boolean>;
  onCancel: () => void;
  error: string | null;
  exists: (path: string) => boolean;
}

export function QuickAddDatasetFileForm({
  uploading,
  onSubmit,
  onCancel,
  error,
  exists,
}: QuickAddDatasetFileFormProps) {
  const { t } = useLocale();
  const [filePath, setFilePath] = useState('');
  const [fileContent, setFileContent] = useState('');
  const [overwrite, setOverwrite] = useState(false);

  async function handleSubmit() {
    const trimmed = filePath.trim();
    if (!trimmed) return;
    if (!overwrite && exists(trimmed)) {
      setOverwrite(true);
      return;
    }
    if (await onSubmit(trimmed, fileContent)) onCancel();
  }

  return (
    <Dialog open title={t('authoring.datasetUploadText')} dirty={!!(filePath || fileContent)} busy={uploading} onClose={onCancel}>
      {!overwrite && <PersistentError message={error} />}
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
      <div className="ui-actions">
        <DialogClose type="button" className="btn btn-sm" disabled={uploading}>{t('common.cancel')}</DialogClose>
        <button
          type="button"
          className="btn btn-sm btn-primary"
          disabled={uploading || !filePath.trim()}
          onClick={() => void handleSubmit()}
        >
          {t('authoring.datasetAddSubmit')}
        </button>
      </div>
      {overwrite && <ConfirmDialog open title={filePath.trim()} description={t('authoring.overwriteFile')}
        confirmLabel={t('authoring.datasetAddSubmit')} busy={uploading} error={error}
        onClose={() => setOverwrite(false)} onConfirm={() => void handleSubmit()} />}
    </Dialog>
  );
}
