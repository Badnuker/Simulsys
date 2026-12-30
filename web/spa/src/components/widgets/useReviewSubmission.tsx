import { useState } from 'react';
import { assessmentsApi } from '../../api/assessments';
import { ApiError } from '../../api/client';
import { useLocale } from '../../contexts/LocaleContext';
import type { ManualGrading, MemberEvaluationView, ReviewKind } from '../../types/api';
import type { ReviewScoreResult } from '../../utils/reviewValidation';
import { ConfirmDialog } from '../ui/Dialog';
import { PersistentError } from '../ui/Feedback';
import { reviewSubmissionDescription } from './ReviewScoreFields';

interface Options {
  submissionId: string;
  evaluationId: string;
  member?: MemberEvaluationView;
  grading?: ManualGrading;
  points?: number;
  sequence: number;
  kind: ReviewKind;
  result: ReviewScoreResult;
  comment: string;
  internalNote: string;
  waive?: boolean;
  disabled: boolean;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  onSaved: (advance: boolean) => void;
  onInvalid?: () => void;
  onRevoked?: () => void;
  onConflict?: () => void;
}

export function useReviewSubmission({ submissionId, evaluationId, member, grading, points, sequence, kind,
  result, comment, internalNote, waive = false, disabled, busy, setBusy, onSaved, onInvalid, onRevoked, onConflict }: Options) {
  const { t } = useLocale();
  const [pending, setPending] = useState<'submit' | 'advance'>();
  const [error, setError] = useState<string | null>(null);

  function submit(advance = false) {
    if (disabled || pending) return;
    if (!result.payload) return onInvalid?.();
    if (kind === 'score_override' || waive) {
      setError(null);
      setPending(advance ? 'advance' : 'submit');
    } else void save(advance);
  }

  async function save(advance: boolean) {
    if (disabled || !result.payload) return;
    setBusy(true);
    setError(null);
    try {
      await assessmentsApi.createReview(evaluationId, {
        member_id: member?.member_id, expected_review_seq: sequence, kind, ...result.payload,
        comment, internal_note: internalNote, waive_late_penalty: waive,
      });
      setPending(undefined);
      onSaved(advance);
    } catch (err) {
      if (err instanceof ApiError && [403, 404].includes(err.status) && onRevoked) onRevoked();
      else if (err instanceof ApiError && err.status === 409 && onConflict) {
        setPending(undefined);
        onConflict();
      } else setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally { setBusy(false); }
  }

  const feedback = pending ? <ConfirmDialog open busy={busy} error={error}
    title={t(kind === 'score_override' ? 'review.kindOverride' : 'review.submitReview')}
    description={reviewSubmissionDescription(t, { submissionId, member, grading, result, points, waive })}
    confirmLabel={t(pending === 'advance' ? 'review.continue' : 'review.submitReview')}
    onConfirm={() => void save(pending === 'advance')} onClose={() => { setPending(undefined); setError(null); }} />
    : <PersistentError message={error} />;
  return { submit, confirming: !!pending, feedback };
}
