import { useEffect, useRef } from 'react';
import { useLocale, type LocaleContextValue } from '../../contexts/LocaleContext';
import type { ManualGrading, MemberEvaluationView, ReviewKind } from '../../types/api';
import { formatScaledScore } from '../../utils/format';
import { type ReviewScoreDraft, type ReviewScoreResult } from '../../utils/reviewValidation';
import { orderedLevels } from '../../utils/rubric';
import { validPoints } from '../../utils/subjectiveAuthoring';
import { SafeMarkdown } from './SafeMarkdown';

interface Props {
  grading?: ManualGrading;
  kind: ReviewKind;
  points?: number;
  showSummary?: boolean;
  disabled?: boolean;
  draft: ReviewScoreDraft;
  result: ReviewScoreResult;
  onChange: (draft: ReviewScoreDraft) => void;
}

export function reviewSubmissionDescription(t: LocaleContextValue['t'], { submissionId, member, grading, result, points, waive }:
  Pick<Props, 'grading' | 'result' | 'points'> & { submissionId: string; member?: MemberEvaluationView; waive?: boolean }) {
  const scaled = formatScaledScore(result.rate, points);
  const details = [
    member && `${t('groupReport.targetMemberLabel')}: ${member.title} (${member.member_id})`,
    `${t(grading?.mode ? 'review.internalScore' : 'review.normalizedScoreLabel')}: ${result.sum} / ${result.maximum}`,
    scaled && `${t('review.scaled')}: ${scaled}`,
    waive && t('review.waiveLatePenaltyLabel'),
  ].filter(Boolean).join(' · ');
  return t('review.submitRisk', { id: submissionId, details });
}

export function ReviewGuidance({ grading }: Pick<Props, 'grading'>) {
  const { t } = useLocale();
  return <>
    <section>
      <strong>{t('review.referenceSolutionTitle')}</strong>
      {grading?.reference_answer_md ? <SafeMarkdown content={grading.reference_answer_md} /> : <p>{t('review.noReferenceSolution')}</p>}
    </section>
    {grading?.grading_notes_md && <section>
      <strong>{t('authoring.subjective.gradingNotes')}</strong>
      <SafeMarkdown content={grading.grading_notes_md} />
    </section>}
  </>;
}

export function ReviewScoreFields({ grading, kind, points, disabled, draft, result, onChange, showSummary = true }: Props) {
  const { t } = useLocale();
  const root = useRef<HTMLDivElement>(null);
  const { maximum, issues } = result;
  // A restored draft can outlive an edited level. Keep the mark and comment,
  // but don't let an obsolete selection reappear when the rule changes again.
  useEffect(() => {
    if (grading?.mode !== 'analytic' || kind !== 'initial_review') return;
    let changed: ReviewScoreDraft['items'] | undefined;
    for (const item of grading.rubric ?? []) {
      const entry = draft.items[item.id];
      if (!entry?.levelId) continue;
      const matched = item.levels_enabled && !issues.has(item.id) && item.levels?.some(level =>
        level.id === entry.levelId && level.score === Number(entry.score));
      if (!matched) {
        changed ??= { ...draft.items };
        changed[item.id] = { ...entry, levelId: undefined };
      }
    }
    if (changed) onChange({ ...draft, items: changed });
  }, [grading, kind, draft, issues, onChange]);
  const summary = showSummary && <ReviewScoreSummary result={result} grading={grading} points={points} disabled={disabled}
    locate={() => root.current?.querySelector<HTMLInputElement>('[data-review-issue]')?.focus()} />;
  if (grading?.mode !== 'analytic' || kind === 'score_override') {
    const label = grading?.mode === 'holistic' ? 'authoring.subjective.score'
      : grading?.mode === 'analytic' ? 'review.overrideTotal' : 'review.normalizedScoreLabel';
    return <>
      <label>{t(label)} / {maximum}
        <input className="input mono" type="number" min="0" max={maximum} step="0.01"
          disabled={disabled} data-review-issue={result.payload ? undefined : 'total'}
          value={draft.total} onChange={event => onChange({ ...draft, total: event.target.value })} />
      </label>
      {!!draft.total && !result.payload && <span role="alert">{t(grading?.mode ? 'authoring.subjective.invalidScore' : 'review.rubricItemOutOfRange')}</span>}
      {showSummary && <ScaledScore result={result} points={points} />}
    </>;
  }

  return <div className="rubric-editor" ref={root}>
    <strong>{t('review.rubricSectionTitle')}</strong>
    {grading.rubric?.map((item, index) => {
      const entry = draft.items[item.id];
      const issue = issues.get(item.id);
      function update(change: ReviewScoreDraft['items'][string]) {
        onChange({ ...draft, items: { ...draft.items, [item.id]: { ...entry, ...change } } });
      }
      return <section className="card card-pad rubric-item" key={item.id}>
        {item.grading_notes_md && <SafeMarkdown content={item.grading_notes_md} />}
        <label>{index + 1}. {item.label} / {item.max_points}
          <input type="number" className="input mono" min="0" step="0.01" max={item.max_points ?? undefined}
            data-review-issue={issue} aria-invalid={issue === 'invalid'} disabled={disabled} value={entry?.score ?? ''}
            placeholder={t('review.ungraded')} onChange={event => update({ score: event.target.value, levelId: undefined })} />
        </label>
        {issue === 'invalid' && <span role="alert">{t('authoring.subjective.invalidScore')}</span>}
        {item.levels_enabled && item.levels && orderedLevels(item.levels).map(level => {
          const score = level.score;
          const valid = score != null && validPoints(score) && item.max_points != null && score <= item.max_points;
          const selected = valid && !issue && entry?.levelId === level.id && Number(entry.score) === score;
          return <div key={level.id} className="subjective-row rubric-choice">
            <button type="button" className={`btn btn-sm${selected ? ' btn-primary' : ''}`}
              disabled={disabled || !valid} aria-pressed={selected}
              onClick={() => update({ score: String(score), levelId: level.id })}>
              {level.label} · {score} {t('problems.pointsUnit')}
            </button>
            {level.criteria_md && <SafeMarkdown content={level.criteria_md} />}
          </div>;
        })}
        <input type="text" className="input" disabled={disabled} value={entry?.comment ?? ''}
          aria-label={`${index + 1}. ${item.label}: ${t('review.rubricItemCommentPlaceholder')}`}
          placeholder={t('review.rubricItemCommentPlaceholder')} onChange={event => update({ comment: event.target.value })} />
      </section>;
    })}
    {summary}
  </div>;
}

function ScaledScore({ result, points }: Pick<Props, 'result' | 'points'>) {
  const { t } = useLocale();
  const scaled = formatScaledScore(result.rate, points);
  return scaled == null ? null : <output>{t('review.scaled')}: {scaled}</output>;
}

export function ReviewScoreSummary({ result, grading, points, disabled, locate }:
  Pick<Props, 'result' | 'grading' | 'points' | 'disabled'> & { locate: () => void }) {
  const { t } = useLocale();
  const { sum, maximum, issues, payload } = result;
  const partial = issues.size > 0 && issues.size < (grading?.rubric?.length ?? 0);
  return <>
    <strong>{t('report.scoreLabel')}: {payload || partial ? `${sum} / ${maximum}` : t('review.ungraded')}</strong>
    {!payload && <button type="button" className="btn btn-sm" disabled={disabled} onClick={locate}>
      {t('review.locateItem')} ({issues.size || 1})
    </button>}
    <ScaledScore result={result} points={points} />
  </>;
}
