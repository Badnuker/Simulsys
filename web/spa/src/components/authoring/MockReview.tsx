import { useMemo, useRef, useState, type ReactNode } from 'react';
import { ConfirmDialog } from '../ui/Dialog';
import { useLocale } from '../../contexts/LocaleContext';
import type { ManualGrading } from '../../types/api';
import { reviewScore, startReviewScore, type ReviewScoreDraft, type ReviewScoreResult } from '../../utils/reviewValidation';
import { ReviewGuidance, ReviewScoreFields, ReviewScoreSummary } from '../widgets/ReviewScoreFields';

interface MockReviewDraft {
  score: ReviewScoreDraft;
  comment: string;
  // A number, not the previous answer: removing a trial file must release it.
  reviewedRevision: number;
}

export type MockReviews = Partial<Record<NonNullable<ManualGrading['mode']>, MockReviewDraft>>;

interface Props {
  grading: ManualGrading;
  result?: ReviewScoreResult;
  points?: number;
  children: ReactNode;
  revision: number;
  value?: MockReviewDraft;
  onChange: (value: MockReviewDraft) => void;
  onReset: () => void;
}

export function MockReview({ grading, children, revision, value, onChange, onReset, points, result: checked }: Props) {
  const { t } = useLocale();
  const fields = useRef<HTMLDivElement>(null);
  const [reset, setReset] = useState(false);
  const count = grading.mode === 'analytic' ? grading.rubric?.length ?? 0 : 1;
  const draft = value ?? { score: startReviewScore(), comment: '', reviewedRevision: revision };
  const result = useMemo(() => checked ?? reviewScore(grading, 'initial_review', draft.score), [checked, grading, draft.score]);
  return <>
    <div className="subjective-row">
      <small className="subjective-title">{t('authoring.subjective.mockHint')}</small>
      <button type="button" className="btn btn-xs" onClick={() => setReset(true)}>{t('authoring.subjective.resetReview')}</button>
      <ConfirmDialog open={reset} title={t('authoring.subjective.resetReview')}
        description={t('authoring.subjective.confirmResetReview')} confirmLabel={t('authoring.subjective.resetReview')}
        onClose={() => setReset(false)} onConfirm={() => { setReset(false); onReset(); }} />
    </div>
    {draft.reviewedRevision !== revision && <div className="alert alert-warn subjective-row" role="alert">
      {t('authoring.subjective.recheck')}
      <button type="button" className="btn btn-xs" onClick={() => onChange({ ...draft, reviewedRevision: revision })}>
        {t('authoring.subjective.checked')}
      </button>
    </div>}
    {children}
    <ReviewGuidance grading={grading} />
    {count === 0 ? <p>{t('authoring.subjective.needItem')}</p> : <>
      <div className="rubric-editor" ref={fields}>
        <ReviewScoreFields grading={grading} kind="initial_review" draft={draft.score} result={result}
          showSummary={false} onChange={score => onChange({ ...draft, score })} />
      </div>
      <div className="subjective-row" aria-live="polite">
        {grading.mode === 'analytic' && <span>{t('authoring.subjective.coverage', { graded: count - result.issues.size, count })}</span>}
        <ReviewScoreSummary grading={grading} result={result} points={points}
          locate={() => fields.current?.querySelector<HTMLInputElement>('[data-review-issue]')?.focus()} />
      </div>
    </>}
    <label>{t('review.commentLabel')}
      <textarea className="input" rows={3} value={draft.comment}
        onChange={event => onChange({ ...draft, comment: event.target.value })} />
    </label>
  </>;
}
