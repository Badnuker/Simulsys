import { useEffect, useRef, useState } from 'react';
import type { PDFDocumentProxy, PDFDocumentLoadingTask, RenderTask } from 'pdfjs-dist';
import workerUrl from 'pdfjs-dist/build/pdf.worker.min.mjs?url';
import { useLocale } from '../../contexts/LocaleContext';

// Render pixels only: no embedded viewer, links, forms, attachments or scripting layer.
export function PdfPages({ url, name }: { url: string; name: string }) {
  const { t } = useLocale();
  const [pdf, setPdf] = useState<PDFDocumentProxy>();
  const [page, setPage] = useState(1);
  const [failed, setFailed] = useState(false);
  const [ready, setReady] = useState(false);
  const canvas = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    let active = true;
    let task: PDFDocumentLoadingTask | undefined;
    async function open() {
      // PDF.js initializes DOMMatrix on import; non-browser hosts lack that API.
      const { getDocument, GlobalWorkerOptions } = await import('pdfjs-dist');
      if (!active) return;
      GlobalWorkerOptions.workerSrc = workerUrl;
      task = getDocument({ url, useWasm: false, enableXfa: false, maxImageSize: 32_000_000 });
      const document = await task.promise;
      if (active) setPdf(document);
    }
    void open().catch(() => { if (active) setFailed(true); });
    return () => {
      active = false;
      void task?.destroy();
    };
  }, [url]);

  useEffect(() => {
    if (!pdf) return;
    let active = true;
    let task: RenderTask | undefined;
    async function paint(document: PDFDocumentProxy) {
      const sheet = await document.getPage(page);
      if (!active) return;
      const { width, height } = sheet.getViewport({ scale: 1 });
      const viewport = sheet.getViewport({ scale: 2400 / Math.max(width, height) });
      const target = canvas.current!;
      target.width = viewport.width;
      target.height = viewport.height;
      task = sheet.render({ canvas: target, viewport });
      await task.promise;
      if (active) setReady(true);
    }
    void paint(pdf).catch(() => { if (active) setFailed(true); });
    return () => { active = false; task?.cancel(); };
  }, [pdf, page]);

  if (failed) return <p role="alert">{t('attachmentViewer.failed')}</p>;
  const counter = `${page} / ${pdf?.numPages}`;
  function select(next: number) {
    setReady(false);
    setPage(next);
  }
  return <>
    {pdf && <div className="attachment-tools">
      <button type="button" className="btn btn-sm" disabled={page === 1} onClick={() => select(page - 1)}>{t('attachmentViewer.previousPage')}</button>
      {counter}
      <button type="button" className="btn btn-sm" disabled={page === pdf.numPages} onClick={() => select(page + 1)}>{t('attachmentViewer.nextPage')}</button>
    </div>}
    <div className="attachment-stage" key={page}>
      {!ready && <span role="status">{t('common.loading')}</span>}
      <canvas ref={canvas} hidden={!ready} role="img" aria-label={`${name} · ${counter}`} />
    </div>
  </>;
}
