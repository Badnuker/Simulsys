import { useEffect, useMemo, useState } from 'react';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import type { AssessmentAttempt, AssessmentItem, EvaluationView, SubmissionView } from '../types/api';
import { assessmentDraftScope, clearAnswerDraft, openAnswerDraft, savedAssessmentDraft, type AssessmentDraftScope, type UnsavedDrafts } from '../utils/answerDraft';
import { fetchDescriptors, inputsReady, loadAnswerHistory, loadAssessmentRevision, preparePendingAnswer, resolveAnswer, restoreReader, type DeadlineAnswer, type PendingAnswer } from './useSolveWorkspace';

interface Entry {
  item: AssessmentItem;
  answer: PendingAnswer;
}

type Receipt = { submission: SubmissionView; evaluation?: EvaluationView };

interface Outcome {
  automatic: boolean;
  submitted: Map<string, Receipt>;
  failures: { ordinal: number; message?: string }[];
}

async function restore(scope: AssessmentDraftScope, drafts: UnsavedDrafts, signal: AbortSignal,
  onInvalid: (answered: number) => void): Promise<PendingAnswer | null> {
  const revision = await loadAssessmentRevision(scope.problemId, scope.assessment, signal);
  if (!revision || signal.aborted) return null;
  const { key, edits, stored } = openAnswerDraft(scope, revision, drafts);
  if (!edits) return null;
  const [controls, history] = await Promise.all([
    fetchDescriptors(revision, signal),
    loadAnswerHistory(scope, revision.id, signal),
  ]);
  const paper = { revision, ...controls };
  if (!inputsReady(paper)) return null;
  const answer = resolveAnswer(paper, edits, history.previous?.answer_payload);
  return preparePendingAnswer(paper, answer, {
    key, stored,
    onSubmitted: () => { if (key && drafts.get(key)?.edits === edits) drafts.delete(key); },
  }, () => onInvalid(answer.progress().answered));
}

export function useAssessmentHandIn(attempt: AssessmentAttempt | null, items: AssessmentItem[], onAccessDenied: () => void) {
  const [drafts] = useState<UnsavedDrafts>(() => new Map());
  const [result, setResult] = useState<Outcome>();
  const [confirm, setConfirm] = useState<{ entries: Entry[]; outcome: Outcome }>();
  const [busy, setBusy] = useState(false);
  const [locked, setLocked] = useState(false);
  const session = useMemo(() => ({
    pending: new Map<string, DeadlineAnswer>(),
    uncertain: new Set<string>(),
    // Null is an unreadable draft, not a valid (possibly incomplete) answer.
    progress: new Map<string, number | null>(),
    active: false,
    preparing: false,
    sending: false,
    expired: false,
  }), [attempt?.id]);
  const [, refresh] = useState(0);

  function checkAccess(error: unknown) {
    if (session.active && error instanceof ApiError && error.status === 403) {
      session.active = false;
      setLocked(true);
      onAccessDenied();
    }
  }

  async function sendOne({ item, answer }: Entry, outcome: Outcome) {
    if (!attempt || !session.active) return;
    const scope = assessmentDraftScope(item, attempt);
    const { key, stored } = answer;
    async function accepted() {
      const { previous } = await loadAnswerHistory(scope, item.problem_revision_id, AbortSignal.timeout(15_000));
      return previous?.answer_payload && answer.matches(previous.answer_payload) ? { submission: previous } : undefined;
    }
    // A lost response can hide a committed POST. Reconcile inside the same
    // cross-tab lock both immediately and before any subsequent retry.
    async function submit(): Promise<Receipt | undefined> {
      let receipt: Receipt | undefined;
      if (session.uncertain.has(item.id)) receipt = await accepted();
      if (!session.active || (stored && localStorage.getItem(stored.key) !== stored.raw)) return;
      if (!receipt) {
        try {
          const { assessmentId, itemId, attemptId } = scope.assessment;
          receipt = await assessmentsApi.createSubmission(assessmentId, itemId, answer.payload(), attemptId);
        } catch (error) {
          if (error instanceof ApiError && error.status < 500 && error.status !== 408) throw error;
          session.uncertain.add(item.id);
          receipt = await accepted();
          if (!receipt) throw error;
        }
      }
      session.uncertain.delete(item.id);
      if (stored) clearAnswerDraft(stored);
      answer.onSubmitted?.({ ...receipt.submission, answer_payload: receipt.submission.answer_payload ?? answer.payload() });
      return receipt;
    }
    try {
      const response = await (key && navigator.locks ? navigator.locks.request(key, submit) : submit());
      if (!response) {
        outcome.failures.push({ ordinal: item.ordinal });
        return;
      }
      session.pending.delete(item.id);
      outcome.submitted.set(item.id, response);
    } catch (error) {
      checkAccess(error);
      outcome.failures.push({ ordinal: item.ordinal, message: error instanceof Error ? error.message : undefined });
    }
  }

  function finish(outcome: Outcome) {
    session.sending = false;
    if (!session.active) return;
    setBusy(false);
    setResult(outcome);
  }

  async function send(entries: Entry[], outcome: Outcome) {
    if (!session.active || session.sending || session.expired) return;
    session.sending = true;
    setBusy(true);
    setConfirm(undefined);
    await Promise.all(entries.map(entry => sendOne(entry, outcome)));
    finish(outcome);
  }

  async function prepare(automatic: boolean) {
    if (!attempt || !session.active || session.sending || (!automatic && (session.preparing || session.expired))) return;
    // Expiry can overtake manual preparation or an open confirmation, but never
    // a batch that's already sending. No ready POST waits for a sibling's GET.
    if (automatic) session.sending = true;
    else session.preparing = true;
    setBusy(true);
    setResult(undefined);
    const outcome: Outcome = { automatic, submitted: new Map(), failures: [] };
    const answers = await Promise.all(items.map(async item => {
      const read = session.pending.get(item.id);
      if (!read) return;
      const answer = await read().catch(error => { checkAccess(error); return null; });
      if (!session.active || (!automatic && session.expired)) return;
      if (!answer) {
        outcome.failures.push({ ordinal: item.ordinal });
        return;
      }
      session.progress.set(item.id, answer.progress.answered);
      if (!answer.changed) {
        session.pending.delete(item.id);
        return;
      }
      if (!automatic) return { item, answer };
      await sendOne({ item, answer }, outcome);
    }));
    if (automatic) return finish(outcome);
    session.preparing = false;
    if (!session.active || session.expired) return;
    const entries = answers.filter(entry => entry !== undefined);
    if (!entries.length) return finish(outcome);
    if (entries.length > 1 || entries.some(e => e.answer.progress.gaps.length)) {
      setConfirm({ entries, outcome });
      setBusy(false);
      return;
    }
    await send(entries, outcome);
  }

  function retryProgress() {
    for (const [id, count] of session.progress) {
      if (count !== null) continue;
      session.progress.delete(id);
      void session.pending.get(id)?.();
    }
    refresh(n => n + 1);
  }

  useEffect(() => {
    setConfirm(undefined);
    setResult(undefined);
    setLocked(session.expired);
    setBusy(session.preparing || session.sending);
    if (!attempt) return;
    session.active = true;
    const controller = new AbortController();
    const restores = new Map<string, DeadlineAnswer>();
    for (const item of items) {
      const scope = assessmentDraftScope(item, attempt);
      if (session.pending.has(item.id) || !savedAssessmentDraft(scope, drafts)) continue;
      const read: DeadlineAnswer = restoreReader(async () => {
        const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]);
        let invalidProgress: number | null = null;
        const answer = await restore(scope, drafts, signal, count => { invalidProgress = count; })
          .catch(error => { if (!controller.signal.aborted) checkAccess(error); return null; });
        if (!controller.signal.aborted && session.pending.get(item.id) === read) {
          session.progress.set(item.id, answer?.progress.answered ?? invalidProgress);
          if (answer && !answer.changed) session.pending.delete(item.id);
          refresh(n => n + 1);
        }
        return answer;
      });
      session.pending.set(item.id, read);
      restores.set(item.id, read);
      void read();
    }
    const deadline = Date.parse(attempt.effective_deadline);
    let timer: number;
    function schedule() {
      const delay = deadline - Date.now() - 1000;
      timer = window.setTimeout(() => {
        if (delay > 2_147_483_647) return schedule();
        session.expired = true;
        setLocked(true);
        setConfirm(undefined);
        if (session.pending.size || session.preparing) void prepare(true);
      }, Math.min(delay, 2_147_483_647));
    }
    if (deadline > Date.now() && !session.expired) schedule();
    return () => {
      session.active = false;
      controller.abort();
      for (const [id, read] of restores) {
        if (session.pending.get(id) === read) session.pending.delete(id);
      }
      window.clearTimeout(timer);
    };
  }, [attempt, items, session]);

  return {
    drafts, pending: session.pending, progress: session.progress, retryProgress, locked, busy, result, confirm: confirm?.entries, prepare,
    send: () => confirm && send(confirm.entries, confirm.outcome), cancel: () => setConfirm(undefined),
  };
}
