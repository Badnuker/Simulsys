import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react';
import { apiClient } from '../../api/client';
import { ConfirmDialog } from '../ui/Dialog';
import { useLocale } from '../../contexts/LocaleContext';
import { imageURL, ProblemImageSource, problemImageSource } from '../../contexts/ProblemImages';
import { problemPictures } from '../../utils/safeMarkdown';
import type { SubjectiveDraft } from '../../utils/subjectiveAuthoring';

interface Picture { label: string; private: boolean }
const Library = createContext<ReadonlyMap<string, Picture>>(new Map());
const PrivateHistory = createContext<ReadonlySet<string>>(new Set());
export const PrivateImages = createContext(false);

export function DraftImages({ id, statement, config, children }: {
  id: string;
  statement: string;
  config: SubjectiveDraft;
  children: ReactNode;
}) {
  // Keep the teacher-only origin after a cut removes the final draft reference.
  const privateHistory = useMemo(() => new Set<string>(), [id]);
  const pictures = useMemo(() => {
    const library = new Map<string, Picture>();
    function include(value: unknown, restricted: boolean) {
      if (typeof value !== 'string' || !value.includes('problem-image:')) return;
      for (const [digest, label] of problemPictures(value)) {
        if (!restricted || !library.has(digest)) library.set(digest, { label, private: restricted });
      }
    }
    const rules = config.manual_grading;
    include(rules?.reference_answer_md, true);
    include(rules?.grading_notes_md, true);
    for (const item of rules?.rubric ?? []) {
      if ('grading_notes_md' in item) include(item.grading_notes_md, true);
      for (const level of item.levels ?? []) include(level.criteria_md, true);
    }
    include(statement, false);
    include(config.answer_instructions_md, false);
    include(config.answer_template_md, false);
    return library;
  }, [statement, config]);
  useEffect(() => {
    for (const [digest, picture] of pictures) {
      if (picture.private) privateHistory.add(digest);
    }
  }, [pictures, privateHistory]);
  return (
    <ProblemImageSource.Provider value={problemImageSource(id)}>
      <PrivateHistory.Provider value={privateHistory}>
        <Library.Provider value={pictures}>{children}</Library.Provider>
      </PrivateHistory.Provider>
    </ProblemImageSource.Provider>
  );
}

function imageMarkdown(label: string, digest: string) {
  return `![${label.replace(/[\\[\]\r\n]/g, '')}](problem-image:${digest})`;
}

export function useDraftImages(input: RefObject<HTMLTextAreaElement | null>, value: string, onChange: (next: string) => void) {
  const { t } = useLocale();
  const library = useContext(Library);
  const privateHistory = useContext(PrivateHistory);
  const source = useContext(ProblemImageSource);
  const restricted = useContext(PrivateImages);
  const file = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState<string>();
  const [error, setError] = useState(false);
  const active = useRef<AbortController | null>(null);
  const latestChange = useRef(onChange);
  latestChange.current = onChange;

  // An upload belongs to one draft and one edit. Never overwrite newer input
  // or a cleared field with a completion captured before that edit.
  useEffect(() => {
    setBusy(false);
    setPending(undefined);
    return () => active.current?.abort();
  }, [source, value]);

  function change(next: string) {
    if (!restricted && privateHistory.size && next.includes('problem-image:')) {
      for (const digest of problemPictures(next).keys()) {
        if (!privateHistory.has(digest) || library.get(digest)?.private === false) continue;
        setPending(next);
        return;
      }
    }
    latestChange.current(next);
  }

  function insert(text: string) {
    const field = input.current;
    if (!field) return;
    field.focus();
    if (!document.execCommand?.('insertText', false, text)) {
      const start = field.selectionStart;
      change(field.value.slice(0, start) + text + field.value.slice(field.selectionEnd));
    }
    setOpen(false);
  }

  async function upload(files: FileList) {
    if (!source || busy || !files.length) return;
    const controller = new AbortController();
    active.current = controller;
    setError(false);
    setBusy(true);
    try {
      const markdown = [];
      for (const image of Array.from(files)) {
        const { sha256 } = await apiClient.post<{ sha256: string }>(source, image, { signal: controller.signal });
        if (controller.signal.aborted) return;
        markdown.push(imageMarkdown(image.name, sha256));
      }
      insert(markdown.join('\n'));
    } catch {
      if (!controller.signal.aborted) setError(true);
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  return {
    change, upload,
    disclosure: pending !== undefined && <ConfirmDialog open title={t('authoring.images.share')}
      description={t('authoring.images.disclose')} confirmLabel={t('authoring.images.share')}
      returnFocus={input} onClose={() => setPending(undefined)} onConfirm={() => {
        setPending(undefined);
        latestChange.current(pending);
      }} />,
    tools: source && <>
      <input type="file" ref={file} hidden multiple accept="image/png,image/jpeg,image/gif" onChange={event => {
        if (event.target.files) void upload(event.target.files);
        event.target.value = '';
      }} />
      <button type="button" className="btn btn-xs" disabled={busy} onClick={() => file.current?.click()}>
        {busy ? t('common.loading') : t('authoring.images.insert')}
      </button>
      {library.size > 0 && <button type="button" className="btn btn-xs" aria-expanded={open} onClick={() => setOpen(!open)}>
        {t('authoring.images.reuse')}
      </button>}
      {open && Array.from(library, ([digest, picture]) => (
        <button type="button" key={digest} className="btn btn-xs" onClick={() => insert(imageMarkdown(picture.label, digest))}>
          <img src={imageURL(source, digest)} width="40" height="40" alt="" style={{ objectFit: 'contain' }} />
          {picture.label || t('authoring.images.insert')} {picture.private && t('authoring.images.private')}
        </button>
      ))}
    </>,
    error: error && <div className="alert alert-err" role="alert">{t('authoring.images.failed')}</div>,
  };
}
