import { useRef, useState } from 'react';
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
  unpairedFiles: string[] | null;
  onTriggerArchiveUpload: () => void;
  onUploadQuickFile: (path: string, content: string) => Promise<boolean>;
  onDatasetChanged: (version: number, summary: DatasetSummaryView) => void;
  onAutoPairFromDataset: () => void;
}

export function CodingTestdataTab({ problemId, dataset, uploading, referencedFiles, unpairedFiles, onTriggerArchiveUpload, onUploadQuickFile, onDatasetChanged, onAutoPairFromDataset }: CodingTestdataTabProps) {
  const { t } = useLocale();
  const [directory, setDirectory] = useState('');
  const [selected, setSelected] = useState<string[]>([]);
  const [showQuickFile, setShowQuickFile] = useState(false);
  const [editing, setEditing] = useState<{ path: string; content: string; mode: '0644' | '0755' } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const uploadRef = useRef<HTMLInputElement>(null);
  const files = dataset?.files ?? [];
  const filesByPath = new Map(files.map((file) => [file.path, file]));
  const prefix = directory ? `${directory}/` : '';
  const children = new Map<string, { path: string; folder: boolean; size?: number }>();
  for (const path of [...(dataset?.directories ?? []), ...files.map((f) => f.path)]) {
    if (!path.startsWith(prefix)) continue;
    const rest = path.slice(prefix.length);
    if (!rest) continue;
    const slash = rest.indexOf('/');
    const name = slash < 0 ? rest : rest.slice(0, slash);
    const child = prefix + name;
    const file = filesByPath.get(child);
    children.set(child, { path: child, folder: slash >= 0 || !file, size: file?.size_bytes });
  }
  const entries = [...children.values()].sort((a, b) => Number(b.folder) - Number(a.folder) || a.path.localeCompare(b.path));
  const run = async (operation: () => Promise<{ draftVersion: number }>) => {
    setBusy(true); setError('');
    try { const result = await operation(); const summary = await authoringApi.getDatasetSummary(problemId); onDatasetChanged(result.draftVersion, summary); setSelected([]); }
    catch (err) { setError(err instanceof Error ? err.message : t('common.unknownError')); }
    finally { setBusy(false); }
  };
  const change = (changes: Parameters<typeof authoringApi.changeDataset>[1]) => run(() => authoringApi.changeDataset(problemId, changes));
  const remove = (paths: string[]) => { if (paths.length && window.confirm(t('authoring.workspaceDeleteConfirm'))) void change({ delete: paths }); };
  const rename = (path: string) => {
    const name = window.prompt(t('authoring.workspaceRenamePrompt'), path.slice(prefix.length));
    if (name && window.confirm(t('authoring.workspaceRenameConfirm'))) void change({ moves: [{ from: path, to: prefix + name }] });
  };
  const createDirectory = () => { const name = window.prompt(t('authoring.workspaceFolderPrompt')); if (name) void change({ create_directories: [prefix + name] }); };
  const openFile = async (path: string) => {
    setBusy(true); setError('');
    try {
      const { content_base64 } = await authoringApi.readDatasetFile(problemId, path);
      const bytes = Uint8Array.from(atob(content_base64), (c) => c.charCodeAt(0));
      const content = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
      if (content.includes('\0')) throw new Error(t('authoring.workspaceBinary'));
      setEditing({ path, content, mode: files.find((file) => file.path === path)?.mode === '0755' ? '0755' : '0644' });
    } catch (err) { setError(err instanceof Error ? err.message : t('common.unknownError')); }
    finally { setBusy(false); }
  };
  const upload = (items: FileList | File[]) => {
    const selectedFiles = Array.from(items);
    if (!selectedFiles.length) return;
    void run(async () => {
      const input = await Promise.all(selectedFiles.map(async (file) => {
        const bytes = new Uint8Array(await file.arrayBuffer());
        let binary = '';
        for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
        return { path: prefix + file.name, content_base64: btoa(binary) };
      }));
      return authoringApi.uploadDatasetFiles(problemId, input);
    });
  };
  const disabled = uploading || busy;
  return <section className="card">
    <div className="card-head">
      <strong>{t('authoring.datasetColTitle')} ({files.length})</strong>
      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={onTriggerArchiveUpload}>{t('authoring.datasetUploadArchive')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => setShowQuickFile(true)}>{t('authoring.datasetUploadText')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={createDirectory}>{t('authoring.workspaceNewFolder')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => uploadRef.current?.click()}>{t('authoring.workspaceUpload')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled || !selected.length} onClick={() => remove(selected)}>{t('authoring.workspaceDeleteSelected')}</button>
        <button type="button" className="btn btn-sm btn-primary" disabled={!files.length} onClick={onAutoPairFromDataset}>{t('authoring.coding.autoPairBtn')}</button>
        {dataset?.dataset_digest && <a className="btn btn-sm" href={authoringApi.getDatasetDownloadUrl(problemId)} title={t('authoring.datasetDownloadAuditHint')}>{t('authoring.datasetDownloadRaw')}</a>}
      </div>
    </div>
    <div className="card-pad" onDragOver={(e) => e.preventDefault()} onDrop={(e) => { e.preventDefault(); if (!disabled) upload(e.dataTransfer.files); }}>
      <input ref={uploadRef} type="file" multiple hidden onChange={(e) => { if (e.target.files) upload(e.target.files); e.target.value = ''; }} />
      <nav aria-label={t('authoring.workspaceBreadcrumb')}>
        <button type="button" className="btn btn-sm" onClick={() => { setDirectory(''); setSelected([]); }}>{t('authoring.workspaceRoot')}</button>
        {directory.split('/').filter(Boolean).map((part, i, parts) => <button type="button" className="btn btn-sm" key={parts.slice(0, i + 1).join('/')} onClick={() => { setDirectory(parts.slice(0, i + 1).join('/')); setSelected([]); }}>{part}</button>)}
      </nav>
      <p>{t('authoring.workspaceDropHint')}</p>
      {unpairedFiles && unpairedFiles.length > 0 && <div className="alert alert-warn" role="alert">
        {t('authoring.coding.unpairedFilesHint')}
        <ul>{unpairedFiles.map((path) => <li key={path}><code>{path}</code></li>)}</ul>
      </div>}
      {error && <div role="alert" className="alert">{error}</div>}
      {showQuickFile && <QuickAddDatasetFileForm uploading={disabled} onCancel={() => setShowQuickFile(false)} onSubmit={(path, content) => onUploadQuickFile(prefix + path, content)} variant="elevated" />}
      {editing && <div className="card-pad"><strong>{editing.path}</strong><textarea className="input mono" rows={10} value={editing.content} onChange={(e) => setEditing({ ...editing, content: e.target.value })} /><button type="button" className="btn btn-sm" onClick={() => setEditing(null)}>{t('authoring.cancel')}</button><button type="button" className="btn btn-sm" disabled={disabled} onClick={() => { const current = editing; void run(async () => { const result = await authoringApi.uploadDatasetFiles(problemId, [{ path: current.path, content: current.content, mode: current.mode }]); setEditing(null); return result; }); }}>{t('authoring.saveDraft')}</button></div>}
      <table className="tbl"><thead><tr><th>{t('authoring.datasetPath')}</th><th>{t('authoring.coding.fileRoleCol')}</th><th>{t('authoring.coding.fileBindingCol')}</th><th>{t('authoring.datasetSize')}</th><th>{t('authoring.colAction')}</th></tr></thead><tbody>
        {entries.map((entry) => {
          const role = classifyDatasetFile(entry.path);
          const roleLabel = role === 'input' ? t('authoring.coding.fileRoleInput') : role === 'output' ? t('authoring.coding.fileRoleOutput') : role === 'source' ? t('authoring.coding.fileRoleSource') : role === 'header' ? t('authoring.coding.fileRoleHeader') : t('authoring.coding.fileRoleOther');
          return <tr key={entry.path} style={unpairedFiles?.some((path) => path === entry.path || (entry.folder && path.startsWith(`${entry.path}/`))) ? { background: 'var(--warning-soft, #fff3cd)' } : undefined}>
            <td><input type="checkbox" aria-label={entry.path} checked={selected.includes(entry.path)} onChange={(e) => setSelected(e.target.checked ? [...selected, entry.path] : selected.filter((p) => p !== entry.path))} /> <button type="button" className="btn btn-sm" onClick={() => entry.folder ? (setDirectory(entry.path), setSelected([])) : void openFile(entry.path)}>{entry.folder ? `${entry.path.slice(prefix.length)}/` : entry.path.slice(prefix.length)}</button></td>
            <td>{entry.folder ? '' : roleLabel}</td>
            <td>{entry.folder ? '' : referencedFiles.has(entry.path) ? t('authoring.coding.fileBound') : t('authoring.coding.fileUnbound')}</td>
            <td>{entry.size === undefined ? '' : formatBytes(entry.size)}</td>
            <td><button type="button" className="btn btn-sm" disabled={disabled} onClick={() => rename(entry.path)}>{t('authoring.workspaceRename')}</button><button type="button" className="btn btn-sm" disabled={disabled} onClick={() => remove([entry.path])}>{t('authoring.workspaceDelete')}</button></td>
          </tr>;
        })}
      </tbody></table>
      {!entries.length && <div className="alert">{t('authoring.datasetEmpty')}</div>}
    </div>
  </section>;
}
