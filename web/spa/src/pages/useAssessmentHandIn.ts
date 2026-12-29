import { useEffect, useMemo, useState } from 'react';
import { assessmentsApi } from '../api/assessments';
import { submissionsApi } from '../api/submissions';
import type { AssessmentAttempt, AssessmentItem } from '../types/api';
import { openAnswerDraft, savedAssessmentDraft } from '../utils/answerDraft';
import { buildGroupSubmissionContent, groupAttachments, mergePreservedGroupAnswers, restoredFiles } from '../utils/groupSolving';
import { isSubjectivePlugin } from '../utils/pluginPresentation';
import { fetchDescriptors, submitAssessmentAnswer, type PendingAnswer } from './useSolveWorkspace';

interface HandInResult {
  attempt: string;
  submitted: string[];
  failures: number[];
}

// Restore only unsent edits, never an item merely because it has submission history.
// A switched item might not have been opened again since the page was reloaded.
async function restore(item: AssessmentItem, attempt: AssessmentAttempt, signal: AbortSignal) {
  const { revision } = await assessmentsApi.getItemRevision(item.assessment_id, item.id, 'solve', signal);
  if (revision.id !== item.problem_revision_id || revision.problem_id !== item.problem_id) return;
  const members = revision.group_members ?? [];
  if (!isSubjectivePlugin(revision.plugin_id) && !members.some(m => isSubjectivePlugin(m.plugin_id))) return;
  const { key, edits } = openAnswerDraft({
    userId: attempt.user_id, problemId: item.problem_id,
    assessment: { assessmentId: item.assessment_id, itemId: item.id, revisionId: revision.id, attemptId: attempt.id },
  }, revision);
  if (!edits) return;
  const [{ memberDescriptors }, history] = await Promise.all([
    members.length ? fetchDescriptors(revision, signal) : { memberDescriptors: {} },
    submissionsApi.list({ assessment_id: item.assessment_id, problem_id: item.problem_id, limit: 50 }, signal),
  ]);
  const previous = history.submissions?.find(s => s.assessment_item_id === item.id &&
    s.assessment_attempt_id === attempt.id && s.user_id === attempt.user_id && s.problem_revision_id === revision.id)?.answer_payload;
  const files = { ...restoredFiles(previous?.attachments), ...edits.group?.files };
  return {
    key, edits, saved: true,
    payload: () => ({
      schema_version: '1',
      content: members.length ? buildGroupSubmissionContent(members,
        mergePreservedGroupAnswers(members, edits.group ?? null, previous?.content, memberDescriptors).answers, memberDescriptors, files)
        : revision.public_problem_config?.answer_mode === 'file' ? {} : edits.content ?? previous?.content ?? { text: '' },
      attachments: members.length ? groupAttachments(members, files) : edits.attachments ?? previous?.attachments ?? [],
    }),
  };
}

export function useAssessmentHandIn(attempt: AssessmentAttempt | null, items: AssessmentItem[]) {
  const [result, setResult] = useState<HandInResult>();
  const [locked, setLocked] = useState<string>();
  const pending = useMemo(() => new Map<string, PendingAnswer | null>(), [attempt?.id]);

  useEffect(() => {
    if (!attempt) return;
    const deadline = Date.parse(attempt.effective_deadline);
    if (!(deadline > Date.now())) return;
    const { id, assessment_id } = attempt;
    const controller = new AbortController();
    const restoring = new Map<string, Promise<PendingAnswer | undefined | 'failed'>>();
    for (const item of items) {
      if (!pending.has(item.id) && savedAssessmentDraft(item, attempt)) {
        restoring.set(item.id, restore(item, attempt, controller.signal).catch(() => 'failed' as const));
      }
    }
    let timer: number;
    async function handIn() {
      const work = items.filter(item => pending.has(item.id) ? pending.get(item.id) : restoring.has(item.id));
      if (!work.length) return;
      setLocked(id);
      const outcome: HandInResult = { attempt: id, submitted: [], failures: [] };
      await Promise.all(work.map(async item => {
        const answer = pending.get(item.id) ?? await restoring.get(item.id);
        if (!answer) return;
        if (answer === 'failed') {
          outcome.failures.push(item.ordinal);
          return;
        }
        try {
          if (await submitAssessmentAnswer(assessment_id, item.id, id, answer, true)) outcome.submitted.push(item.id);
        } catch {
          outcome.failures.push(item.ordinal);
        }
      }));
      setResult(outcome);
    }
    // Send on the final second, independently of countdown renders. The server
    // remains authoritative for the deadline, quota, late policy and attachments.
    function schedule() {
      const delay = deadline - Date.now() - 1000;
      timer = window.setTimeout(delay > 2_147_483_647 ? schedule : handIn, Math.min(delay, 2_147_483_647));
    }
    schedule();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [attempt, items, pending]);
  return { pending, locked: !!attempt && locked === attempt.id, result: result?.attempt === attempt?.id ? result : undefined };
}
