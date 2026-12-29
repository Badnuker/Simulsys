import { useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { ApiError } from '../../api/client';
import { submissionsApi, type AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { AnswerAttachment } from '../../types/api';

interface Options {
  editor: RefObject<HTMLTextAreaElement | null>;
  text: string;
  context?: AttachmentUploadContext;
  attachments?: AnswerAttachment[];
  onChange: (text: string, images?: Record<string, string>) => void;
}

export function useInlineImageUpload({ editor, text, context, attachments, onChange }: Options) {
  const { t } = useLocale();
  const [error, setError] = useState<string>();
  const [uploading, setUploading] = useState(false);
  const pending = useRef<(() => void) | null>(null);
  const latest = useRef({ text, onChange, images: context?.inlineImages });
  useLayoutEffect(() => {
    latest.current = { text, onChange, images: context?.inlineImages };
  });
  useLayoutEffect(() => {
    setError(undefined);
    return () => pending.current?.();
  }, [attachments, context?.assessmentId, context?.itemId, context?.problemId, context?.revisionId]);

  async function insert(files: FileList) {
    if (!context || pending.current || !files.length) return;
    setError(undefined);
    if (Array.from(files).some(file => !/^image\/(png|jpeg|gif)$/.test(file.type))) {
      setError(t('answerControl.imageFailed'));
      return;
    }
    const position = editor.current?.selectionStart ?? text.length;
    function finish() {
      if (pending.current !== finish) return;
      pending.current = null;
      context?.onUploading?.(false);
      setUploading(false);
    }
    pending.current = finish;
    context.onUploading?.(true);
    setUploading(true);
    try {
      let markup = '';
      const receipts: Record<string, string> = {};
      for (const file of Array.from(files)) {
        const uploaded = await submissionsApi.uploadAttachment(file,
          { ...context, inlineImages: { ...latest.current.images, ...receipts } }, attachments, true);
        if (pending.current !== finish) return;
        if (!uploaded.reference_id) throw new Error(t('answerControl.imageFailed'));
        receipts[uploaded.reference_id] = uploaded.sha256;
        markup += `![${t('answerControl.image')}](answer-image:${uploaded.reference_id})`;
      }
      // A slow upload must not overwrite edits made after pasting.
      const current = latest.current;
      const at = current.text === text ? position : editor.current?.selectionStart ?? current.text.length;
      current.onChange(current.text.slice(0, at) + markup + current.text.slice(at), { ...current.images, ...receipts });
    } catch (err) {
      if (pending.current === finish) setError(t(err instanceof ApiError && err.status === 413 ? 'answerControl.imageLimit'
        : err instanceof ApiError && (err.status === 403 || err.status === 409) ? 'answerFiles.denied' : 'answerControl.imageFailed'));
    } finally { finish(); }
  }
  return { error, uploading, insert, cancel: () => pending.current?.() };
}
