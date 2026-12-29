import { useMemo, useRef, useState } from 'react';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { ReviewScoreFields, ReviewScoreSummary } from '../components/widgets/ReviewScoreFields';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { useLocale } from '../contexts/LocaleContext';
import type { EvaluationView, ManualGrading, MemberEvaluationView, ReviewRecord, SubmissionView } from '../types/api';
import { formatNormalizedScore } from '../utils/format';
import { reviewScore, type ReviewScoreDraft } from '../utils/reviewValidation';
import { useReviewDraft } from './useReviewDraft';

interface Props {
  reviewer: string;
  submission: SubmissionView;
  evaluation: EvaluationView;
  member?: MemberEvaluationView;
  grading?: ManualGrading;
  history: ReviewRecord[];
  points?: number;
  allowWaive: boolean;
  submitting: boolean;
  setSubmitting: (busy: boolean) => void;
  saved: (advance: boolean) => void;
  reload: () => void;
}

export function ReviewForm({ reviewer, submission, evaluation, member, grading, history, points,
  allowWaive, submitting, setSubmitting, saved, reload }: Props) {
  const { t } = useLocale();
  const [error, setError] = useState<string>();
  const pane = useRef<HTMLElement>(null);
  const run = member?.evaluation_id ?? evaluation.id;
  const target = member ?? evaluation;
  const self = reviewer === submission.user_id;
  const { draft, update, discard, conflict, setConflict, restored, unavailable } = useReviewDraft({
    reviewer, submission: submission.id, member: member?.member_id, evaluation: run,
    sequence: member ? member.next_review_seq ?? 0 : history.length,
    kind: target.status === 'AwaitingReview' ? 'initial_review' : 'score_override',
    grading, earned: target.effective_normalized_score,
  });
  const { kind, score, comment, internalNote, waive } = draft;
  const result = useMemo(() => reviewScore(grading, kind, score), [grading, kind, score]);
  const disabled = submitting || self || conflict || (target.status !== 'AwaitingReview' && target.status !== 'Completed');

  function locate() {
    pane.current?.querySelector<HTMLInputElement>('[data-review-issue]')?.focus();
  }

  function fill(value: 'full' | 'zero' | 'clear') {
    const total = value === 'clear' ? '' : value === 'zero' ? '0' : String(result.maximum);
    const items: ReviewScoreDraft['items'] = {};
    if (kind === 'initial_review' && grading?.mode === 'analytic') {
      for (const item of grading.rubric ?? []) {
        items[item.id] = {
          score: value === 'full' ? String(item.max_points) : total,
          comment: score.items[item.id]?.comment,
        };
      }
    }
    update({ score: { total, items } });
  }

  async function submit(advance: boolean) {
    if (disabled) return;
    if (!result.payload) {
      locate();
      return;
    }
    setSubmitting(true);
    setError(undefined);
    try {
      await assessmentsApi.createReview(run, {
        member_id: member?.member_id, expected_review_seq: draft.sequence, kind, ...result.payload,
        comment, internal_note: internalNote, waive_late_penalty: allowWaive && waive,
      });
      discard();
      saved(advance);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) setConflict(true);
      else setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally { setSubmitting(false); }
  }

  return <section className="card subjective-pane" aria-label={t('review.formColTitle')} ref={pane}
    onKeyDown={event => {
      if (event.key !== 'Enter' || !(event.ctrlKey || event.metaKey) || event.nativeEvent.isComposing) return;
      event.preventDefault();
      if (!event.repeat) void submit(false);
    }}>
    <div className="card-head subjective-row">
      <strong>{t(kind === 'initial_review' ? 'review.kindInitial' : 'review.kindOverride')}</strong>
      {member && <span data-testid="review-target-member-banner">{t('groupReport.targetMemberLabel')}: {member.title} · {member.member_id}</span>}
      {restored && !conflict && <span className="badge">{t('review.restored')}</span>}
    </div>
    {self && <div role="alert" data-testid="self-review-blocked" className="alert alert-err">{t('review.selfReviewBlocked')}</div>}
    {unavailable && <div role="alert" className="alert alert-warn">{t('review.draftUnavailable')}</div>}
    {conflict && <div role="alert" className="alert alert-warn">
      {t('review.conflict')}{' '}
      <button type="button" className="btn btn-sm" onClick={() => { discard(); reload(); }}>{t('review.discard')}</button>
    </div>}
    <div className="subjective-scroll">
      <section>
        <strong>{t('review.referenceSolutionTitle')}</strong>
        {grading?.reference_answer_md ? <SafeMarkdown content={grading.reference_answer_md} /> : <p>{t('review.noReferenceSolution')}</p>}
      </section>
      {grading?.grading_notes_md && <section>
        <strong>{t('authoring.subjective.gradingNotes')}</strong>
        <SafeMarkdown content={grading.grading_notes_md} />
      </section>}
      <div className="subjective-row">
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => fill('full')}>{t('review.full')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => fill('zero')}>{t('review.zero')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => fill('clear')}>{t('review.clear')}</button>
      </div>
      <ReviewScoreFields grading={grading} kind={kind} draft={score} result={result} disabled={disabled}
        showSummary={false} onChange={score => update({ score })} />
      <label>{t('review.commentLabel')}
        <textarea className="input" rows={3} disabled={disabled} placeholder={t('review.commentPlaceholder')}
          value={comment} onChange={e => update({ comment: e.target.value })} />
      </label>
      <label>{t('review.internalNoteLabel')} <span className="badge badge-warn">{t('review.internalNoteBadge')}</span>
        <textarea className="input" rows={2} disabled={disabled} placeholder={t('review.internalNotePlaceholder')}
          value={internalNote} onChange={e => update({ internalNote: e.target.value })} />
      </label>
      {allowWaive && <label data-testid="waive-late-penalty-control">
        <input type="checkbox" disabled={disabled} checked={waive} onChange={e => update({ waive: e.target.checked })} />
        {t('review.waiveLatePenaltyLabel')} <small>{t('review.waiveLatePenaltyHint')}</small>
      </label>}
      <strong>{t('review.historyTitle')} ({history.length})</strong>
      {!history.length && t('review.historyEmpty')}
      {history.map(rec => <section key={rec.id} className="card card-pad">
        <strong>#{rec.review_seq} · {t(rec.kind === 'initial_review' ? 'review.kindInitial' : 'review.kindOverride')} · {formatNormalizedScore(rec.normalized_score)}</strong>
        {rec.score_item_scores?.map(line => <div key={line.score_item_id}>
          {grading?.rubric?.find(item => item.id === line.score_item_id)?.label ?? line.score_item_id}: {line.score} / {line.max_score} {line.comment}
        </div>)}
        {rec.comment && <p>{rec.comment}</p>}
        {rec.internal_note && <p>{t('review.internalNoteLabel')}: {rec.internal_note}</p>}
      </section>)}
    </div>
    <footer className="va-pane-foot">
      {error && <div className="alert alert-err" role="alert">{error}</div>}
      <div className="subjective-row" aria-live="polite">
        <ReviewScoreSummary result={result} grading={grading} points={points} disabled={disabled} locate={locate} />
      </div>
      <div className="subjective-row">
        <button type="button" className="btn btn-primary" data-testid="submit-review-btn" aria-keyshortcuts="Control+Enter Meta+Enter"
          disabled={disabled || !result.payload} onClick={() => void submit(false)}>
          {submitting ? t('review.submittingReview') : t('review.submitReview')}
        </button>
        <button type="button" className="btn" disabled={disabled || !result.payload} onClick={() => void submit(true)}>
          {t('review.continue')}
        </button>
        <small>Ctrl / ⌘ + Enter</small>
      </div>
    </footer>
  </section>;
}
