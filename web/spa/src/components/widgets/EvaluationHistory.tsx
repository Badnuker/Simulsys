import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type { EvaluationView, SubmissionView } from '../../types/api';
import { formatDateTime, formatNormalizedScore } from '../../utils/format';

interface Props {
  submission: SubmissionView;
  evaluation: EvaluationView;
  onSelect?: (id: string) => void;
}

// Mount on demand. Closing or refreshing discards the previously disclosed results.
export function EvaluationHistory({ submission, evaluation, onSelect }: Props) {
  const { locale, t } = useLocale();
  const [runs, setRuns] = useState<EvaluationView[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setFailed(false);
    void submissionsApi.listEvaluations(submission.id, signal).then(({ evaluations }) => {
      if (!signal.aborted) setRuns(evaluations ?? []);
    }, () => {
      if (!signal.aborted) setFailed(true);
    });
    return () => controller.abort();
  }, [submission.id, attempt]);

  if (failed) return <div role="alert" className="alert alert-err">
    {t('common.unknownError')} <button type="button" className="btn btn-xs" onClick={() => setAttempt(n => n + 1)}>{t('common.retry')}</button>
  </div>;
  if (!runs) return <p role="status">{t('common.loading')}</p>;
  if (!runs.length) return <p>{t('report.unavailable')}</p>;
  return <nav aria-label={t('report.history')} style={{ display: 'grid', gap: '6px' }}>
    {runs.map(run => {
      const active = (run.active_evaluation_id ?? submission.active_evaluation_id) === run.id;
      const label = <>
        <strong>#{run.eval_seq}</strong>
        {active && <span className="badge badge-accent">{t('report.active')}</span>}
        {t(`statuses.${run.status}` as TranslationKey)}
        {run.verdict && <span>{t(`verdicts.${run.verdict}` as TranslationKey)}</span>}
        {run.effective_normalized_score != null && <strong>{formatNormalizedScore(run.effective_normalized_score)}</strong>}
        {run.has_review_record && <span className="badge">{t('submissions.reviewedBadge')}</span>}
        <span className="mono">{formatDateTime(run.created_at, locale)}</span>
      </>;
      if (run.id === evaluation.id) return <span key={run.id} className="btn btn-sm" aria-current="page">{label}</span>;
      return onSelect ? <button key={run.id} className="btn btn-sm" type="button" onClick={() => onSelect(run.id)}>{label}</button>
        : <Link key={run.id} className="btn btn-sm" to={reportUrl(submission, run.id)}>{label}</Link>;
    })}
  </nav>;
}

export function assessmentReportUrl(assessmentId: string, submission: SubmissionView) {
  if (submission.assessment_id !== assessmentId || !submission.assessment_item_id || !submission.active_evaluation_id) return null;
  const query = new URLSearchParams({ itemId: submission.assessment_item_id, tab: 'report', submissionId: submission.id });
  return `/assessments/${encodeURIComponent(assessmentId)}?${query}`;
}

export function reportUrl(submission: Pick<SubmissionView, 'id' | 'problem_id' | 'active_evaluation_id'>, evaluationId = submission.active_evaluation_id) {
  const query = new URLSearchParams({ tab: 'report', submissionId: submission.id });
  if (evaluationId) query.set('evaluationId', evaluationId);
  return `/problems/${submission.problem_id}?${query}`;
}
