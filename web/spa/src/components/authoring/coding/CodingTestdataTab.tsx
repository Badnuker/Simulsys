import { useState } from 'react';
import { authoringApi } from '../../../api/authoring';
import { useLocale } from '../../../contexts/LocaleContext';
import type { DatasetSummaryView } from '../../../types/api';
import { classifyDatasetFile } from '../../../utils/codingAuthoring';
import { formatBytes } from '../../../utils/format';
import { QuickAddDatasetFileForm } from '../QuickAddDatasetFileForm';

export interface CodingTestdataTabProps {
  problemId: string;
  dataset: DatasetSummaryView | null;
  uploading: boolean;
  referencedFiles: ReadonlySet<string>;
  onTriggerArchiveUpload: () => void;
  onUploadQuickFile: (path: string, content: string) => Promise<boolean>;
  onAutoPairFromDataset: () => void;
}

export function CodingTestdataTab({
  problemId,
  dataset,
  uploading,
  referencedFiles,
  onTriggerArchiveUpload,
  onUploadQuickFile,
  onAutoPairFromDataset,
}: CodingTestdataTabProps) {
  const { t } = useLocale();
  const [showQuickFile, setShowQuickFile] = useState(false);
  const datasetFiles = dataset?.files ?? [];

  const roleBadge = (filePath: string): { label: string; cls: string } => {
    const role = classifyDatasetFile(filePath);
    if (role === 'input') return { label: t('authoring.coding.fileRoleInput'), cls: 'badge-accent' };
    if (role === 'output') return { label: t('authoring.coding.fileRoleOutput'), cls: 'badge-ok' };
    if (role === 'source') return { label: t('authoring.coding.fileRoleSource'), cls: 'badge-purple' };
    if (role === 'header') return { label: t('authoring.coding.fileRoleHeader'), cls: 'badge-warn' };
    return { label: t('authoring.coding.fileRoleOther'), cls: '' };
  };

  return (
    <section className="card">
      <div className="card-head">
        <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
          <strong>{t('authoring.datasetColTitle')}</strong>
          <span className="badge mono">{dataset ? `${dataset.file_count}` : '0'}</span>
          {dataset && dataset.dataset_digest && (
            <code className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
              {dataset.dataset_digest.slice(0, 20)}...
            </code>
          )}
        </div>
        <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
          <button
            type="button"
            className="btn btn-sm"
            disabled={uploading}
            onClick={onTriggerArchiveUpload}
          >
            {t('authoring.datasetUploadArchive')}
          </button>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => setShowQuickFile((v) => !v)}
          >
            {t('authoring.datasetUploadText')}
          </button>
          <button
            type="button"
            className="btn btn-sm btn-primary"
            disabled={datasetFiles.length === 0}
            onClick={onAutoPairFromDataset}
          >
            {t('authoring.coding.autoPairBtn')}
          </button>
          {dataset && dataset.file_count > 0 && (
            <a
              className="btn btn-sm"
              href={authoringApi.getDatasetDownloadUrl(problemId)}
              title={t('authoring.datasetDownloadAuditHint')}
            >
              {t('authoring.datasetDownloadRaw')}
            </a>
          )}
        </div>
      </div>

      <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            flexWrap: 'wrap',
            gap: '8px',
            fontSize: '12.5px',
            color: 'var(--text-soft)',
          }}
        >
          <span>{t('authoring.datasetReadOnlyHint')}</span>
          <span>{t('authoring.datasetDownloadAuditHint')}</span>
        </div>

        {showQuickFile && (
          <QuickAddDatasetFileForm
            uploading={uploading}
            onSubmit={onUploadQuickFile}
            onCancel={() => setShowQuickFile(false)}
            variant="elevated"
          />
        )}

        {dataset && dataset.file_count > 0 ? (
          <>
            <div className="alert" style={{ padding: '8px 12px', fontSize: '13px' }}>
              <strong>{t('authoring.datasetDigestLabel')}:</strong>{' '}
              <code className="mono">{dataset.dataset_digest}</code>
              {' · '}
              {t('authoring.datasetStats', {
                count: dataset.file_count,
                bytes: formatBytes(dataset.total_bytes),
              })}
            </div>
            <table className="tbl" style={{ fontSize: '13px' }}>
              <thead>
                <tr>
                  <th>{t('authoring.datasetPath')}</th>
                  <th>{t('authoring.coding.fileRoleCol')}</th>
                  <th>{t('authoring.coding.fileBindingCol')}</th>
                  <th>{t('authoring.datasetSize')}</th>
                  <th>{t('authoring.datasetMode')}</th>
                </tr>
              </thead>
              <tbody>
                {dataset.files.map((f) => {
                  const role = roleBadge(f.path);
                  const bound = referencedFiles.has(f.path);
                  return (
                    <tr key={f.path}>
                      <td className="mono" style={{ wordBreak: 'break-all' }}>
                        {f.path}
                      </td>
                      <td>
                        <span className={`badge ${role.cls}`}>{role.label}</span>
                      </td>
                      <td>
                        <span className={`badge ${bound ? 'badge-ok' : 'badge-warn'}`}>
                          {bound ? t('authoring.coding.fileBound') : t('authoring.coding.fileUnbound')}
                        </span>
                      </td>
                      <td className="mono">{formatBytes(f.size_bytes)}</td>
                      <td className="mono">{f.mode}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </>
        ) : (
          <div className="alert" style={{ fontSize: '13.5px' }}>
            {t('authoring.datasetEmpty')}
          </div>
        )}
      </div>
    </section>
  );
}
