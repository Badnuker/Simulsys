import { useRef } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { ManualGrading, ReviewKind } from '../../types/api';
import { type ReviewScoreDraft, type ReviewScoreResult } from '../../utils/reviewValidation';
import { SafeMarkdown } from './SafeMarkdown';

interface Props {
  grading?: ManualGrading;
  kind: ReviewKind;
  points?: number;
  disabled?: boolean;
  draft: ReviewScoreDraft;
  result: ReviewScoreResult;
  onChange: (draft: ReviewScoreDraft) => void;
}

export function ReviewScoreFields({ grading, kind, points, disabled, draft, result, onChange }: Props) {
  const { t } = useLocale();
  const root = useRef<HTMLDivElement>(null);
  const { maximum, sum, rate, issues } = result;
  const scaled = points != null && rate != null && (
    <output>{t('review.scaled')}: {Number((rate * points).toFixed(2))} / {points}</output>
  );
  if (grading?.mode !== 'analytic' || kind === 'score_override') {
    const label = grading?.mode === 'holistic' ? 'authoring.subjective.score'
      : grading?.mode === 'analytic' ? 'review.overrideTotal' : 'review.normalizedScoreLabel';
    return <>
      <label>{t(label)} / {maximum}
        <input className="input mono" type="number" min="0" max={maximum} step="0.01"
          disabled={disabled} value={draft.total} onChange={event => onChange({ ...draft, total: event.target.value })} />
      </label>
      {!!draft.total && !result.payload && <span role="alert">{t(grading?.mode ? 'authoring.subjective.invalidScore' : 'review.rubricItemOutOfRange')}</span>}
      {scaled}
    </>;
  }

  return <div className="rubric-editor" ref={root}>
    <strong>{t('review.rubricSectionTitle')}</strong>
    {grading.rubric?.map((item, index) => {
      const entry = draft.items[item.id];
      const issue = issues.get(item.id);
      function update(change: { score?: string; comment?: string }) {
        onChange({ ...draft, items: { ...draft.items, [item.id]: { ...entry, ...change } } });
      }
      return <section className="card card-pad rubric-item" key={item.id}>
        {item.grading_notes_md && <SafeMarkdown content={item.grading_notes_md} />}
        <label>{index + 1}. {item.label} / {item.max_points}
          <input type="number" className="input mono" min="0" step="0.01" max={item.max_points ?? undefined}
            aria-invalid={issue === 'invalid'} disabled={disabled} value={entry?.score ?? ''}
            placeholder={t('review.ungraded')} onChange={event => update({ score: event.target.value })} />
        </label>
        {issue === 'invalid' && <span role="alert">{t('authoring.subjective.invalidScore')}</span>}
        <input type="text" className="input" disabled={disabled} value={entry?.comment ?? ''}
          aria-label={`${index + 1}. ${item.label}: ${t('review.rubricItemCommentPlaceholder')}`}
          placeholder={t('review.rubricItemCommentPlaceholder')} onChange={event => update({ comment: event.target.value })} />
      </section>;
    })}
    <strong>{t('review.rubricSumLabel')}: {sum} / {maximum}</strong>
    {issues.size > 0 && <button type="button" className="btn btn-sm" disabled={disabled} onClick={() => {
      const index = grading.rubric?.findIndex(item => issues.has(item.id));
      if (index != null) root.current?.querySelectorAll<HTMLInputElement>('input[type=number]')[index]?.focus();
    }}>{t('review.locateItem')} ({issues.size})</button>}
    {scaled}
  </div>;
}
