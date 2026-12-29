import { useEffect, useRef, useState } from 'react';
import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { AnswerAttachment, SubmissionView } from '../../types/api';
import { formatBytes } from '../../utils/format';
import { PdfPages } from './PdfPages';

function previewKind(file: Pick<AnswerAttachment, 'name'>) {
  if (/\.(png|jpe?g|gif|bmp|webp|avif)$/i.test(file.name)) return 'image';
  if (/\.pdf$/i.test(file.name)) return 'pdf';
}

export function AnswerAttachments({ submission, memberId }: { submission?: SubmissionView; memberId?: string }) {
  const files = submission?.answer_payload?.attachments?.filter(file => file.member_id === memberId);
  if (!submission || !files?.length) return null;
  return <Gallery key={`${submission.id}:${memberId}`} files={files} submissionId={submission.id} restricted={submission.file_download_restricted} />;
}

function Gallery({ files, submissionId, restricted }: { files: AnswerAttachment[]; submissionId: string; restricted?: boolean }) {
  const { t } = useLocale();
  const [selected, setSelected] = useState<AnswerAttachment>();
  const previews = selected && files.filter(previewKind);
  const index = previews?.findIndex(file => file.reference_id === selected?.reference_id) ?? -1;
  return <section className="answer-files" aria-label={t('widgets.attachmentsTitle')}>
    <div className="attachment-tools">
      <strong>{t('widgets.attachmentsTitle')}</strong>
      {!restricted && files.length > 1 && <a className="btn btn-sm" download="attachments.zip"
        href={submissionsApi.getAttachmentArchiveUrl(submissionId, files)}>{t('attachmentViewer.archive')}</a>}
    </div>
    {restricted && <p>{t('attachmentViewer.restricted')}</p>}
    <ul>
      {files.map(file => {
        const url = submissionsApi.getArtifactDownloadUrl(submissionId, file.sha256, file.member_id);
        const kind = previewKind(file);
        return <li key={file.reference_id}>
          {!restricted && kind && <button type="button" className="attachment-thumbnail"
            aria-label={t('attachmentViewer.preview', { name: file.name })} onClick={() => setSelected(file)}>
            {kind === 'image' ? <img loading="lazy" src={url} alt="" /> : 'PDF'}
          </button>}
          <div>
            {restricted ? file.name : <a href={url} download={file.name}>{file.name}</a>}
            <div className="mono">{file.media_type || 'application/octet-stream'} · {formatBytes(file.size_bytes)}</div>
          </div>
        </li>;
      })}
    </ul>
    {!restricted && previews && index >= 0 && <FileViewer file={previews[index]} index={index} count={previews.length}
      url={submissionsApi.getArtifactDownloadUrl(submissionId, previews[index].sha256, previews[index].member_id)}
      onSelect={i => setSelected(previews[i])} onClose={() => setSelected(undefined)} />}
  </section>;
}

export function LocalAttachmentPreview({ file }: { file: File }) {
  const { t } = useLocale();
  const [url, setUrl] = useState<string>();
  useEffect(() => () => { if (url) URL.revokeObjectURL(url); }, [url]);
  if (!previewKind(file)) return null;
  return <>
    <button type="button" className="btn btn-xs" aria-label={t('attachmentViewer.preview', { name: file.name })}
      onClick={() => setUrl(URL.createObjectURL(file))}>{t('widgets.editorModePreview')}</button>
    {url && <FileViewer file={file} url={url} onClose={() => setUrl(undefined)} />}
  </>;
}

interface ViewerProps {
  file: Pick<AnswerAttachment, 'name' | 'reference_id'>;
  url: string;
  index?: number;
  count?: number;
  onSelect?: (index: number) => void;
  onClose: () => void;
}

function FileViewer({ file, url, index = 0, count = 1, onSelect, onClose }: ViewerProps) {
  const { t } = useLocale();
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const element = dialog.current!;
    element.showModal();
    return () => element.close();
  }, []);
  return <dialog ref={dialog} className="attachment-viewer" aria-label={file.name}
    onClose={event => { if (!event.currentTarget.open) onClose(); }}
    onKeyDown={event => {
      event.stopPropagation();
      if (event.key === 'ArrowLeft' && index > 0) onSelect?.(index - 1);
      if (event.key === 'ArrowRight' && index < count - 1) onSelect?.(index + 1);
    }}>
    <div className="attachment-tools">
      <button className="btn btn-sm" type="button" onClick={() => dialog.current?.close()}>{t('attachmentViewer.close')}</button>
      <strong aria-live="polite">{file.name}</strong>
      <a className="btn btn-sm" href={url} download={file.name}>{t('report.downloadArtifact')}</a>
    </div>
    {onSelect && count > 1 && <div className="attachment-tools">
      <button className="btn btn-sm" type="button" disabled={!index} onClick={() => onSelect(index - 1)}>{t('attachmentViewer.previous')}</button>
      {index + 1} / {count}
      <button className="btn btn-sm" type="button" disabled={index === count - 1} onClick={() => onSelect(index + 1)}>{t('attachmentViewer.next')}</button>
    </div>}
    {previewKind(file) === 'pdf'
      ? <PdfPages key={file.reference_id} url={url} name={file.name} />
      : <ImagePage key={file.reference_id} url={url} name={file.name} />}
  </dialog>;
}

function ImagePage({ url, name }: { url: string; name: string }) {
  const { t } = useLocale();
  const [zoom, setZoom] = useState(1);
  const [angle, setAngle] = useState(0);
  const stage = useRef<HTMLDivElement>(null);
  const image = useRef<HTMLImageElement>(null);
  const [size, setSize] = useState({ width: 0, height: 0 });
  const [failed, setFailed] = useState(false);
  function fit() {
    if (!stage.current || !image.current?.naturalWidth) return;
    const { naturalWidth, naturalHeight } = image.current;
    const scale = Math.min(1, stage.current.clientWidth / naturalWidth, stage.current.clientHeight / naturalHeight);
    setSize({ width: naturalWidth * scale, height: naturalHeight * scale });
  }
  useEffect(() => {
    const observer = new ResizeObserver(fit);
    observer.observe(stage.current!);
    return () => observer.disconnect();
  }, []);
  const width = size.width * zoom;
  const height = size.height * zoom;
  if (failed) return <p role="alert">{t('attachmentViewer.failed')}</p>;
  return <>
    <div className="attachment-tools">
      <button className="btn btn-sm" type="button" disabled={zoom <= 0.5} onClick={() => setZoom(zoom - 0.25)}>{t('attachmentViewer.zoomOut')}</button>
      {zoom * 100}%
      <button className="btn btn-sm" type="button" disabled={zoom >= 4} onClick={() => setZoom(zoom + 0.25)}>{t('attachmentViewer.zoomIn')}</button>
      <button className="btn btn-sm" type="button" onClick={() => setAngle((angle + 90) % 360)}>{t('attachmentViewer.rotate')}</button>
    </div>
    <div ref={stage} className="attachment-stage">
      <div style={{ position: 'relative', overflow: 'hidden', margin: 'auto', width: angle % 180 ? height : width, height: angle % 180 ? width : height }}>
        <img ref={image} src={url} alt={name} onError={() => setFailed(true)} onLoad={fit}
          style={{ position: 'absolute', top: '50%', left: '50%', maxWidth: 'none', width, height,
            transform: `translate(-50%, -50%) rotate(${angle}deg)` }} />
      </div>
    </div>
  </>;
}
