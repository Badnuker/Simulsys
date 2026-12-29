import { useMemo, useRef, useState } from 'react';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { ReviewGuidance, ReviewScoreFields, ReviewScoreSummary } from '../components/widgets/ReviewScoreFields';
import { useLocale } from '../contexts/LocaleContext';
import type { EvaluationView, ManualGrading, MemberEvaluationView, ReviewRecord, SubmissionView } from '../types/api';
import { formatNormalizedScore } from '../utils/format';
import { reviewScore, type ReviewScoreDraft } from '../utils/reviewValidation';
import { useReviewDraft } from './useReviewDraft';
import { ConfirmDialog, useUnsavedChanges } from '../components/ui/Dialog';
import { PersistentError, Toast } from '../components/ui/Feedback';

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
  onRevoked: () => void;
}

export function ReviewForm({ reviewer, submission, evaluation, member, grading, history, points,
  allowWaive, submitting, setSubmitting, saved, reload, onRevoked }: Props) {
  const { t } = useLocale();
  const [error, setError] = useState<string>();
  const pane = useRef<HTMLElement>(null);
  const run = member?.evaluation_id ?? evaluation.id;
  const target = member ?? evaluation;
  const self = reviewer === submission.user_id;
  const [confirm, setConfirm] = useState<'clear' | 'discard' | 'submit' | 'advance'>();
  const [savedDraft, setSavedDraft] = useState(0);
  const { draft, update, discard, conflict, setConflict, restored, unavailable, unsaved, save } = useReviewDraft({
    reviewer, submission: submission.id, member: member?.member_id, evaluation: run,
    sequence: member ? member.next_review_seq ?? 0 : history.length,
    kind: target.status === 'AwaitingReview' ? 'initial_review' : 'score_override',
    grading, earned: target.effective_normalized_score,
  });
  useUnsavedChanges(unsaved || submitting, undefined, submitting);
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

  async function submit(advance: boolean, confirmed = false) {
    if (disabled) return;
    if (!result.payload) {
      locate();
      return;
    }
    if (!confirmed && (kind === 'score_override' || (allowWaive && waive))) {
      setError(undefined);
      setConfirm(advance ? 'advance' : 'submit');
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
      if (err instanceof ApiError && [403, 404].includes(err.status)) onRevoked();
      else if (err instanceof ApiError && err.status === 409) {
        setConfirm(undefined);
        setConflict(true);
      }
      else setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally { setSubmitting(false); }
  }

  return <section className="card subjective-pane" aria-label={t('review.formColTitle')} ref={pane}
    onKeyDown={event => {
      if (confirm || event.defaultPrevented || !(event.ctrlKey || event.metaKey) || event.nativeEvent.isComposing) return;
      if (event.key.toLowerCase() === 's') {
        event.preventDefault();
        if (!event.repeat && !disabled && save()) setSavedDraft(n => n + 1);
        return;
      }
      if (event.key !== 'Enter') return;
      event.preventDefault();
      if (!event.repeat) void submit(false);
    }}>
    {savedDraft > 0 && <Toast key={savedDraft} message={t('review.localSaved')} />}
    {confirm && <ConfirmDialog open busy={submitting} onClose={() => { setConfirm(undefined); setError(undefined); }}
      title={t(confirm === 'clear' ? 'review.clear' : confirm === 'discard' ? 'review.discard' : kind === 'score_override' ? 'review.kindOverride' : 'review.submitReview')}
      description={confirm === 'clear' ? t('review.clearRisk') : confirm === 'discard' ? t('review.discardRisk') :
        t('review.submitRisk', { score: result.sum, total: result.maximum }) + (allowWaive && waive ? ' · ' + t('review.waiveLatePenaltyLabel') : '')}
      confirmLabel={t(confirm === 'clear' ? 'review.clear' : confirm === 'discard' ? 'account.discard' : confirm === 'advance' ? 'review.continue' : 'review.submitReview')}
      error={confirm === 'submit' || confirm === 'advance' ? error : undefined}
      onConfirm={() => {
        if (confirm === 'clear') { fill('clear'); setConfirm(undefined); }
        else if (confirm === 'discard') { discard(); reload(); }
        else void submit(confirm === 'advance', true);
      }} />}
    <div className="card-head subjective-row">
      <strong>{t(kind === 'initial_review' ? 'review.kindInitial' : 'review.kindOverride')}</strong>
      {member && <span data-testid="review-target-member-banner">{t('groupReport.targetMemberLabel')}: {member.title} · {member.member_id}</span>}
      {restored && !conflict && <span className="badge">{t('review.restored')}</span>}
    </div>
    {self && <div role="alert" data-testid="self-review-blocked" className="alert alert-err">{t('review.selfReviewBlocked')}</div>}
    {unavailable && <div role="alert" className="alert alert-warn">{t('review.draftUnavailable')}</div>}
    {conflict && <div role="alert" className="alert alert-warn">
      {t('review.conflict')}{' '}
      <button type="button" className="btn btn-sm" onClick={() => setConfirm('discard')}>{t('review.discard')}</button>
    </div>}
    <div className="subjective-scroll">
      <ReviewGuidance grading={grading} />
      <div className="subjective-row">
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => fill('full')}>{t('review.full')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => fill('zero')}>{t('review.zero')}</button>
        <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => setConfirm('clear')}>{t('review.clear')}</button>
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
      {!confirm && <PersistentError message={error ?? null} />}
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
