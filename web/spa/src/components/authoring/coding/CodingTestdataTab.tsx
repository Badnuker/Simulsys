import { useState } from 'react';
import { authoringApi } from '../../../api/authoring';
import { useLocale } from '../../../contexts/LocaleContext';
import type { DatasetSummaryFile } from '../../../types/api';
import { formatBytes } from '../../../utils/format';

interface CodingTestdataTabProps {
  problemId: string;
  datasetDigest?: string;
  files: readonly DatasetSummaryFile[];
  caseSources?: readonly number[] | null;
  uploading: boolean;
  uploadBlocked?: boolean;
  descriptor?: string;
  exportUrl?: string;
  onTriggerArchiveUpload: () => void;
}

const archiveTree = `dataset.json
cases/1.in
cases/1.out
cases/2.in
cases/2.out`;
const flatExample = JSON.stringify({ cases: [{ points: 40 }, { points: 60, visibility: 'public' }] }, null, 2);
const subtaskExample = JSON.stringify({ subtasks: [
  { id: 'basic', points: 40, count: 1 },
  { id: 'advanced', points: 60, count: 1, scoring_mode: 'sum', depends_on: ['basic'] },
] }, null, 2);

const icons = {
  folder: 'M3 19h18V6H11L9 4H3z',
  file: 'M6 3h8l4 4v14H6z M14 3v5h4',
  code: 'M8 6c-3 0-3 2-3 4l-2 2 2 2c0 2 0 4 3 4 M16 6c3 0 3 2 3 4l2 2-2 2c0 2 0 4-3 4',
  chevron: 'm9 6 6 6-6 6',
  upload: 'M12 16V3m-5 5 5-5 5 5M4 16v5h16v-5',
  download: 'M12 3v13m-5-5 5 5 5-5M4 16v5h16v-5',
};

function Icon({ name }: { name: keyof typeof icons }) {
  return <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><path d={icons[name]} /></svg>;
}

type Preview = { path: string; content?: string; error?: string };

export function CodingTestdataTab({ problemId, datasetDigest, files, caseSources, uploading, uploadBlocked, descriptor, exportUrl, onTriggerArchiveUpload }: CodingTestdataTabProps) {
  const { t } = useLocale();
  const [directory, setDirectory] = useState('');
  const [preview, setPreview] = useState<Preview>();
  const [busy, setBusy] = useState(false);
  const [showDescriptor, setShowDescriptor] = useState(true);
  const [exportFormat, setExportFormat] = useState('tar');
  const prefix = directory ? `${directory}/` : '';
  const children = new Map<string, number | undefined>();
  for (const file of files) {
    if (!file.path.startsWith(prefix)) continue;
    const relative = file.path.slice(prefix.length);
    const slash = relative.indexOf('/');
    if (slash < 0) children.set(relative, file.size_bytes);
    else children.set(relative.slice(0, slash), undefined);
  }
  const entries = [...children].sort(([a, av], [b, bv]) =>
    Number(bv === undefined) - Number(av === undefined) || a.localeCompare(b, undefined, { numeric: true }));

  async function openFile(path: string) {
    let source = path;
    const pair = /^cases\/([1-9]\d*)\.(in|out)$/.exec(path);
    if (pair && caseSources) source = `cases/${caseSources[Number(pair[1]) - 1]}.${pair[2]}`;
    setBusy(true);
    setShowDescriptor(false);
    setPreview({ path });
    try {
      const { content_base64 } = await authoringApi.readDatasetFile(problemId, source, datasetDigest);
      const bytes = Uint8Array.from(atob(content_base64), (c) => c.charCodeAt(0));
      let content: string;
      try {
        content = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes);
      } catch {
        throw new Error(t('authoring.workspaceBinary'));
      }
      if (content.includes('\0')) throw new Error(t('authoring.workspaceBinary'));
      setPreview({ path, content });
    } catch (err) {
      setPreview({ path, error: err instanceof Error ? err.message : t('common.unknownError') });
    } finally {
      setBusy(false);
    }
  }

  const showDescriptorEntry = directory === '' && descriptor !== undefined;
  const descriptorSelected = showDescriptor && showDescriptorEntry;
  const visiblePreview: Preview | undefined = showDescriptor
    ? descriptorSelected ? { path: 'dataset.json', content: descriptor } : undefined
    : preview;

  return <section className="dataset-browser" aria-label={t('authoring.coding.tabTestdata')}>
    <header className="dataset-toolbar">
      <div><strong>{t('authoring.coding.tabTestdata')}</strong> <span className="badge">{t('authoring.coding.archiveFileCount', { count: files.length })}</span></div>
      <div className="dataset-actions">
        <select className="input dataset-export-format" aria-label={t('authoring.coding.exportFormat')} value={exportFormat}
          disabled={!exportUrl || uploading} onChange={(event) => setExportFormat(event.target.value)}>
          <option value="tar">TAR (.tar)</option>
          <option value="zip">ZIP (.zip)</option>
        </select>
        {exportUrl && !uploading ? <a className="btn btn-sm" href={`${exportUrl}&format=${exportFormat}`} download><Icon name="download" />{t('authoring.coding.exportArchive')}</a>
          : <button type="button" className="btn btn-sm" disabled><Icon name="download" />{t('authoring.coding.exportArchive')}</button>}
        <button type="button" className="btn btn-primary btn-sm" disabled={uploading || uploadBlocked} onClick={onTriggerArchiveUpload}><Icon name="upload" />{t('authoring.datasetUploadArchive')}</button>
      </div>
    </header>
    <div className="dataset-grid">
      <div className="dataset-sidebar">
        <nav className="dataset-path" aria-label={t('authoring.workspaceBreadcrumb')}>
          <button type="button" onClick={() => setDirectory('')}>{t('authoring.workspaceRoot')}</button>
          {directory.split('/').filter(Boolean).map((part, i, parts) => {
            const path = parts.slice(0, i + 1).join('/');
            return <span key={path}><Icon name="chevron" /><button type="button" onClick={() => setDirectory(path)}>{part}</button></span>;
          })}
        </nav>
        <div className="dataset-entries">
          {showDescriptorEntry && <button type="button" className="dataset-row" aria-pressed={descriptorSelected} onClick={() => setShowDescriptor(true)}>
            <Icon name="code" /><span>dataset.json</span><small>{t('authoring.coding.generatedDescriptor')}</small>
          </button>}
          {entries.map(([name, size]) => {
            const folder = size === undefined;
            return <button key={name} type="button" className="dataset-row" disabled={busy || uploading} aria-pressed={folder ? undefined : !descriptorSelected && preview?.path === prefix + name}
              onClick={() => folder ? setDirectory(prefix + name) : void openFile(prefix + name)}>
              <Icon name={folder ? 'folder' : 'file'} /><span>{name}{folder && '/'}</span>
              {folder ? <Icon name="chevron" /> : <small aria-hidden="true">{formatBytes(size)}</small>}
            </button>;
          })}
          {entries.length === 0 && <p className="dataset-hint">{t('authoring.datasetEmpty')}</p>}
        </div>
      </div>
      <div className="dataset-reader" aria-busy={!descriptorSelected && busy}>
        <div className="dataset-reader-heading"><Icon name={descriptorSelected ? 'code' : 'file'} /><strong>{visiblePreview?.path ?? t('authoring.coding.filePreview')}</strong></div>
        {descriptorSelected && <p className="dataset-hint">{t('authoring.coding.descriptorHint')}</p>}
        {!descriptorSelected && busy ? <p className="dataset-hint" role="status">{t('common.loading')}</p>
          : visiblePreview?.error ? <p className="dataset-hint" role="alert">{visiblePreview.error}</p>
          : visiblePreview?.content !== undefined ? <textarea aria-label={visiblePreview.path} spellCheck={false} value={visiblePreview.content} readOnly />
          : <p className="dataset-hint">{t('authoring.coding.choosePreview')}</p>}
      </div>
    </div>
    <footer className="dataset-footer">
      <p className="dataset-hint">{t('authoring.coding.exportSavedHint')}</p>
      <details>
        <summary>{t('authoring.coding.archiveFormat')}</summary>
        <p>{t('authoring.coding.archiveRules')}</p>
        <pre>{archiveTree}</pre>
        <div className="dataset-examples">
          <div><strong>{t('authoring.coding.archiveFlat')}</strong><pre>{flatExample}</pre></div>
          <div><strong>{t('authoring.coding.archiveSubtasks')}</strong><pre>{subtaskExample}</pre></div>
        </div>
        <p>{t('authoring.coding.archiveScoring')}</p>
        <p>{t('authoring.coding.archiveReplace')}</p>
      </details>
    </footer>
  </section>;
}
