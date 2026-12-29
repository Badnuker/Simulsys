import { useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { ApiError } from '../../api/client';
import { submissionsApi, type AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { AnswerAttachment } from '../../types/api';
import type { AttachmentLimits } from '../../utils/answerFiles';

export interface TrialInput {
  files: File[];
  invalid: boolean;
  edited: boolean;
  platform?: AttachmentLimits | null;
  images?: ReadonlyMap<string, File>;
  change: (text: string, images: ReadonlyMap<string, File>) => void;
}

async function validImage(file: File) {
  // File.type is a hint, not proof. Verify format and decode the actual bytes.
  const header = new Uint8Array(await file.slice(0, 4).arrayBuffer());
  const signature = new DataView(header.buffer).getUint32(0);
  if (signature !== 0x89504e47 && signature !== 0x47494638 && signature >>> 8 !== 0xffd8ff) return false;
  const bitmap = await createImageBitmap(file);
  const valid = bitmap.width * bitmap.height <= 40_000_000;
  bitmap.close();
  return valid;
}

interface Options {
  editor: RefObject<HTMLTextAreaElement | null>;
  text: string;
  context?: AttachmentUploadContext;
  trial?: TrialInput;
  attachments?: AnswerAttachment[];
  onChange: (text: string, images?: Record<string, string>) => void;
}

export function useInlineImageUpload({ editor, text, context, trial, attachments, onChange }: Options) {
  const { t } = useLocale();
  const [error, setError] = useState<string>();
  const [uploading, setUploading] = useState(false);
  const pending = useRef<(() => void) | null>(null);
  const latest = useRef({ text, onChange, images: context?.inlineImages, trial });
  useLayoutEffect(() => {
    latest.current = { text, onChange, images: context?.inlineImages, trial };
  });
  useLayoutEffect(() => {
    setError(undefined);
    return () => pending.current?.();
  }, [attachments, context?.assessmentId, context?.itemId, context?.memberId, context?.problemId, context?.revisionId,
    trial?.edited, trial?.files, trial?.images, trial?.platform?.file_bytes, trial?.platform?.total_bytes]);

  async function insert(files: FileList) {
    if ((!context && !trial) || pending.current || !files.length) return;
    setError(undefined);
    const batch = Array.from(files);
    if (batch.some(file => !/^image\/(png|jpeg|gif)$/.test(file.type))) {
      setError(t('answerControl.imageFailed'));
      return;
    }
    const position = editor.current?.selectionStart ?? text.length;
    function insertMarkup(markup: string) {
      const current = latest.current.text;
      const at = current === text ? position : editor.current?.selectionStart ?? current.length;
      return current.slice(0, at) + markup + current.slice(at);
    }
    function finish() {
      if (pending.current !== finish) return;
      pending.current = null;
      context?.onUploading?.(false);
      setUploading(false);
    }
    pending.current = finish;
    context?.onUploading?.(true);
    setUploading(true);
    try {
      let markup = '';
      if (trial) {
        const { platform } = trial;
        if (!platform) {
          setError(t(platform === null ? 'answerFiles.unavailable' : 'common.loading'));
          return;
        }
        let total = trial.files.reduce((bytes, file) => bytes + file.size, 0);
        const images = new Map(trial.images);
        for (const image of images.values()) total += image.size;
        for (const file of batch) {
          total += file.size;
          if (file.size > platform.file_bytes || total > platform.total_bytes) {
            setError(t('answerControl.imageLimit'));
            return;
          }
          const valid = await validImage(file);
          if (pending.current !== finish) return;
          if (!valid) { setError(t('answerControl.imageFailed')); return; }
          const id = Array.from(crypto.getRandomValues(new Uint8Array(18)), b => b.toString(16).padStart(2, '0')).join('');
          images.set(id, file);
          markup += `![${t('answerControl.image')}](answer-image:${id})`;
        }
        latest.current.trial?.change(insertMarkup(markup), images);
        return;
      }
      if (!context) return;
      const receipts: Record<string, string> = {};
      for (const file of batch) {
        const uploaded = await submissionsApi.uploadAttachment(file,
          { ...context, inlineImages: { ...latest.current.images, ...receipts } }, attachments, true);
        if (pending.current !== finish) return;
        if (!uploaded.reference_id) throw new Error(t('answerControl.imageFailed'));
        receipts[uploaded.reference_id] = uploaded.sha256;
        markup += `![${t('answerControl.image')}](answer-image:${uploaded.reference_id})`;
      }
      // A slow upload must not overwrite edits made after pasting.
      latest.current.onChange(insertMarkup(markup), { ...latest.current.images, ...receipts });
    } catch (err) {
      if (pending.current === finish) setError(t(err instanceof ApiError && err.status === 413 ? (context?.memberId ? 'groupSolving.quota' : 'answerControl.imageLimit')
        : err instanceof ApiError && (err.status === 403 || err.status === 409) ? 'answerFiles.denied' : 'answerControl.imageFailed'));
    } finally { finish(); }
  }
  return { error, uploading, insert, cancel: () => pending.current?.() };
}
