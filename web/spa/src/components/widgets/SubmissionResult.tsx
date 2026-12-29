import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type { EvaluationView, MemberEvaluationView, SubmissionView } from '../../types/api';
import { formatNormalizedScore, verdictBadgeClass } from '../../utils/format';

export function groupPoints(members: MemberEvaluationView[]) {
  let maximum = 0, earned = 0, self_check = 0, pending = 0;
  for (const member of members) {
    if (member.verdict === 'SelfCheck') {
      self_check += member.points;
    } else if (member.status === 'Completed' && member.earned_points != null) {
      maximum += member.points;
      earned += member.earned_points;
    } else if (member.status === 'Pending' || member.status === 'Running' || member.status === 'AwaitingReview') {
      pending += member.points;
    }
  }
  return { maximum, earned, self_check, pending };
}

// Never project a past run onto the current submission when browsing rejudges.
export function updateSubmissionResult(sub: SubmissionView, run: EvaluationView): SubmissionView {
  if (sub.id !== run.submission_id || (run.active_evaluation_id ?? sub.active_evaluation_id) !== run.id) return sub;
  const portion = run.verdict === 'SelfCheck' && run.member_evaluations && groupPoints(run.member_evaluations);
  return {
    ...sub,
    effective_status: run.status,
    effective_verdict: run.verdict,
    effective_normalized_score: run.effective_normalized_score,
    scored_portion: portion && portion.maximum > 0 ? portion : undefined,
    active_evaluation_id: run.id,
    rejudge_in_progress: !!run.rejudge_in_progress,
    effective_points: run.effective_points,
    has_review_record: !!run.has_review_record,
  };
}

export function points(value: number) {
  return Number(value.toFixed(2));
}

type Score = Pick<SubmissionView, 'effective_verdict' | 'effective_normalized_score' | 'effective_points' | 'scored_portion'>;

export function SubmissionScore({ submission, maximum, compact }: { submission: Score; maximum?: number; compact?: boolean }) {
  const { t } = useLocale();
  const portion = submission.scored_portion;
  if (portion) return <>
    <div>{t('groupReport.scored')} {points(portion.earned)} / {points(portion.maximum)} {t('problems.pointsUnit')}</div>
    <small>{t('groupReport.selfCheck')} {points(portion.self_check)} {t('problems.pointsUnit')}</small>
  </>;
  if (submission.effective_verdict === 'SelfCheck') return t('selfCheck.unscored');
  const earned = submission.effective_points;
  if (compact && earned != null && maximum != null) return `${points(earned)} / ${points(maximum)}`;
  return <>
    <span className="mono">{formatNormalizedScore(submission.effective_normalized_score)}</span>
    {!compact && earned != null && <div>{points(earned)}{maximum != null && ' / ' + maximum} {t('problems.pointsUnit')}</div>}
  </>;
}

export function SubmissionResultCells({ submission: sub, maximum }: { submission: SubmissionView; maximum?: number }) {
  const { t } = useLocale();
  const hidden = !sub.effective_verdict && sub.effective_status === 'Completed';
  return <>
    <td>
      <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
        <span className="badge">{t(`statuses.${sub.effective_status}` as TranslationKey)}</span>
        {sub.rejudge_in_progress && <span className="badge badge-warn">{t('submissions.rejudgingBadge')}</span>}
        {sub.is_late && <span className="badge badge-warn">{t('submissions.lateBadge')}</span>}
        {sub.has_review_record && <span className="badge badge-purple">{t('submissions.reviewedBadge')}</span>}
      </div>
    </td>
    <td>
      {sub.effective_verdict ? (
        <span className={verdictBadgeClass(sub.effective_verdict, sub.effective_status)}>
          {t(`verdicts.${sub.effective_verdict}` as TranslationKey)}
        </span>
      ) : hidden ? t('submissions.hiddenValue') : '—'}
    </td>
    <td>{hidden ? t('submissions.hiddenValue') : <SubmissionScore submission={sub} maximum={maximum} />}</td>
  </>;
}
