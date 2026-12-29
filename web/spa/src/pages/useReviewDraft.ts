import { useRef, useState } from 'react';
import type { ManualGrading, ReviewKind } from '../types/api';
import { startReviewScore, type ReviewScoreDraft } from '../utils/reviewValidation';

interface ReviewDraft {
  kind: ReviewKind;
  sequence: number;
  score: ReviewScoreDraft;
  comment: string;
  internalNote: string;
  waive: boolean;
}

interface Target {
  reviewer: string;
  submission: string;
  member?: string;
  evaluation: string;
  sequence: number;
  kind: ReviewKind;
  grading?: ManualGrading;
  earned?: number | null;
}

function load(target: Target) {
  const prefix = `simulsys.review_draft:${target.reviewer}:${target.submission}:${encodeURIComponent(target.member ?? '')}:`;
  const current = prefix + target.evaluation;
  const empty: ReviewDraft = {
    kind: target.kind, sequence: target.sequence,
    score: startReviewScore(target.grading, target.kind === 'score_override' ? target.earned : null),
    comment: '', internalNote: '', waive: false,
  };
  try {
    // Keep a superseded draft readable, but never apply it to a new evaluation.
    let key = current;
    let raw = localStorage.getItem(current);
    if (raw === null) {
      for (let i = 0; i < localStorage.length; i++) {
        const other = localStorage.key(i);
        if (other?.startsWith(prefix)) {
          key = other;
          raw = localStorage.getItem(key);
          break;
        }
      }
    }
    const draft: ReviewDraft = raw === null ? empty : JSON.parse(raw);
    if (!draft?.score?.items || typeof draft.score.total !== 'string' || typeof draft.comment !== 'string' ||
      typeof draft.internalNote !== 'string' || typeof draft.waive !== 'boolean') throw new Error('Invalid review draft');
    const conflict = key !== current || draft.sequence !== target.sequence || draft.kind !== target.kind;
    return { key, raw, draft, conflict, unavailable: false };
  } catch {
    return { key: current, raw: null, draft: empty, conflict: false, unavailable: true };
  }
}

// Mounted once per review target. Persist synchronously with the edit so a
// refresh, navigation or late response cannot copy it onto another submission.
export function useReviewDraft(target: Target) {
  const [initial] = useState(() => load(target));
  const [draft, setDraft] = useState(initial.draft);
  const [conflict, setConflict] = useState(initial.conflict);
  const [unavailable, setUnavailable] = useState(initial.unavailable);
  const saved = useRef(initial.raw);
  const [unsaved, setUnsaved] = useState(false);

  function update(change: Partial<ReviewDraft>) {
    if (conflict) return;
    const next = { ...draft, ...change };
    setDraft(next);
    setUnsaved(true);
    persist(next);
  }

  function persist(next: ReviewDraft) {
    if (conflict) return false;
    try {
      if (localStorage.getItem(initial.key) !== saved.current) {
        setConflict(true);
        return false;
      }
      const raw = JSON.stringify(next);
      if (saved.current !== raw) localStorage.setItem(initial.key, raw);
      saved.current = raw;
      setUnavailable(false);
      setUnsaved(false);
      return true;
    } catch {
      setUnavailable(true);
      return false;
    }
  }

  function discard() {
    try {
      if (saved.current !== null && localStorage.getItem(initial.key) === saved.current) {
        localStorage.removeItem(initial.key);
      }
    } catch { setUnavailable(true); }
  }

  return { draft, update, discard, conflict, setConflict, unavailable, unsaved, save: () => persist(draft), restored: initial.raw !== null };
}
