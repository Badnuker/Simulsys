import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { assessmentImageSource, ProblemImageSource } from '../contexts/ProblemImages';
import { GradeReportWidget, type GradeReportWidgetProps } from '../components/widgets/GradeReportWidget';
import { points } from '../components/widgets/SubmissionResult';
import { fetchDescriptors } from './useSolveWorkspace';
import type { ScoringAggregation } from '../types/api';

import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { submissionsApi } from '../api/submissions';
import { useLocale } from '../contexts/LocaleContext';
import { ResourceRow } from '../components/common/ResourceRow';
import { PersistentError } from '../components/ui/Feedback';
import { assessmentReportUrl } from '../components/widgets/EvaluationHistory';
import { SubmissionResultCells } from '../components/widgets/SubmissionResult';
import type { AssessmentAttempt, AssessmentItem, SubmissionView } from '../types/api';
import { formatDateTime, shortId } from '../utils/format';

// Missing keys mean no submission; a zero still represents a submitted answer.
export function useAssessmentProgress(attempt: AssessmentAttempt | null, onAccessDenied: () => void, outcome?: { submitted: Map<string, unknown> }) {
  const [retry, setRetry] = useState(0);
  const submitted = outcome?.submitted.size ? outcome : undefined;
  const request = useMemo(() => attempt && { assessmentId: attempt.assessment_id, attemptId: attempt.id },
    [attempt?.assessment_id, attempt?.user_id, attempt?.id, retry, submitted]);
  const [result, setResult] = useState<{ request: typeof request; answered?: Record<string, number> }>();
  useEffect(() => {
    if (!request) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]);
    void assessmentsApi.progress(request.assessmentId, signal).then(({ attempt_id, answered }) => {
      if (!controller.signal.aborted) setResult({ request, answered: attempt_id === request.attemptId ? answered : undefined });
    }).catch(error => {
      if (controller.signal.aborted) return;
      if (error instanceof ApiError && error.status === 403) onAccessDenied();
      else setResult({ request });
    });
    return () => controller.abort();
  }, [request, onAccessDenied]);
  const current = result?.request === request ? result : undefined;
  return { answered: current?.answered, failed: !!current && !current.answered, retry: () => setRetry(n => n + 1) };
}

export function useAssessmentRecords(assessmentId: string, userId: string | undefined, enabled: boolean,
  page: string, outcome?: { submitted: Map<string, unknown> }) {
  const submitted = outcome?.submitted.size ? outcome : undefined;
  const [retry, setRetry] = useState(0);
  const request = useMemo(() => enabled && userId ? { assessmentId, userId } : null,
    [assessmentId, userId, enabled, retry, page, submitted]);
  const [result, setResult] = useState<{ request: typeof request; rows?: SubmissionView[] }>();
  useEffect(() => {
    if (!request) return;
    const { assessmentId, userId } = request;
    const controller = new AbortController();
    async function load() {
      const all: SubmissionView[] = [];
      let after: string | undefined;
      do {
        const page = await submissionsApi.list({ view: 'mine', assessment_id: assessmentId, after, limit: 50 }, controller.signal);
        if (controller.signal.aborted) return;
        for (const row of page.submissions ?? []) {
          if (row.user_id === userId && row.assessment_id === assessmentId) all.push(row);
        }
        after = page.next_cursor ?? undefined;
      } while (after);
      setResult({ request, rows: all });
    }
    void load().catch(() => { if (!controller.signal.aborted) setResult({ request }); });
    return () => controller.abort();
  }, [request]);
  const current = result?.request === request ? result : undefined;
  return { rows: current?.rows, failed: !!current && !current.rows, retry: () => setRetry(n => n + 1) };
}

interface Props {
  items: AssessmentItem[];
  history: boolean;
  aggregation: ScoringAggregation;
  rows?: SubmissionView[];
  failed: boolean;
  retry: () => void;
}

export function AssessmentResults({ items, history, aggregation, rows, failed, retry }: Props) {
  const [filter, setFilter] = useState('');
  // Keep the expanded questions, not the selected submissions, across a gradebook refresh.
  const [expanded, setExpanded] = useState(() => new Set<string>());
  const { locale, t } = useLocale();
  if (failed) return <PersistentError message={t('common.unknownError')} onRetry={retry} />;
  if (!rows) return <p role="status">{t('common.loading')}</p>;
  if (!history) return <MarkedPaper items={items} rows={rows} aggregation={aggregation} retry={retry}
    expanded={expanded} onToggle={(id, open) => setExpanded(previous => {
      if (previous.has(id) === open) return previous;
      const next = new Set(previous);
      if (open) next.add(id);
      else next.delete(id);
      return next;
    })} />;
  const byId = new Map(items.map(item => [item.id, item]));
  const records = rows.filter(sub => !filter || sub.assessment_item_id === filter);
  return <section className="card" data-testid="subpage-submissions">
    <div className="card-head">
      <select className="input" style={{ width: 'auto' }} aria-label={t('assessments.colItem')} value={filter} onChange={event => setFilter(event.target.value)}>
        <option value="">{t('paper.all')}</option>
        {items.map(item => <option key={item.id} value={item.id}>#{item.ordinal}</option>)}
      </select>
      <button type="button" className="btn btn-sm" onClick={retry}>{t('paper.refresh')}</button></div>
    {!records.length ? <div className="card-pad">{t('submissions.empty')}</div> : <div style={{ overflowX: 'auto' }}>
      <table className="tbl"><thead><tr>
        <th>{t('assessments.colItem')}</th><th>{t('submissions.colSubId')}</th>
        <th>{t('submissions.colStatus')}</th><th>{t('submissions.colVerdict')}</th>
        <th>{t('submissions.colScore')}</th><th>{t('submissions.colTime')}</th>
      </tr></thead><tbody>
          {records.map(sub => {
            const item = byId.get(sub.assessment_item_id ?? '');
            if (!item) return null;
            const url = assessmentReportUrl(item.assessment_id, sub);
            return <ResourceRow key={sub.id} active={!!url}>
              <td>#{item.ordinal}</td><td className="mono" title={sub.id}>
                {url ? <Link to={url} data-row-link aria-label={`${t('submissions.viewReport')} #${item.ordinal} · ${shortId(sub.id)}`}>
                  {shortId(sub.id)}
                </Link> : shortId(sub.id)}
              </td>
              <SubmissionResultCells submission={sub} maximum={item.max_points} />
              <td className="mono">{formatDateTime(sub.created_at, locale)}</td>
            </ResourceRow>;
          })}
        </tbody></table>
    </div>}
  </section>;
}

interface PaperProps extends Required<Pick<Props, 'items' | 'rows' | 'aggregation' | 'retry'>> {
  expanded: Set<string>;
  onToggle: (id: string, open: boolean) => void;
}

function MarkedPaper({ items, rows, aggregation, retry, expanded, onToggle }: PaperProps) {
  const { t } = useLocale();
  const [changed, setChanged] = useState(false);
  if (changed) return <PersistentError message={t('paper.changed')} onRetry={retry} />;
  const chosen = new Map<string, SubmissionView>();
  const recent = new Map<string, SubmissionView>();
  for (const row of rows) {
    const id = row.assessment_item_id;
    if (!id) continue;
    if (!recent.has(id)) recent.set(id, row);
    if (row.gradebook_points != null) chosen.set(id, row);
  }
  const earned = items.reduce((sum, item) => sum + (chosen.get(item.id)?.gradebook_points ?? 0), 0);
  const maximum = items.reduce((sum, item) => sum + item.max_points, 0);
  const partial = items.some(item => recent.has(item.id) && !chosen.has(item.id));
  return <section className="marked-paper" data-testid="assessment-summary">
    <header className="card card-pad">
      <div><strong>{t(partial ? 'paper.visible' : 'paper.total')}</strong>
        <div className="paper-score"><b>{chosen.size ? points(earned) : '—'}</b> / {points(maximum)}</div>
      </div>
      <div>{t('paper.graded', { count: chosen.size, total: items.length })}</div>
      <button type="button" className="btn btn-sm" onClick={retry}>{t('paper.refresh')}</button>
    </header>
    {items.map(item => {
      const sub = chosen.get(item.id);
      const last = recent.get(item.id);
      const best = (item.policy_overrides?.scoring_aggregation ?? aggregation) === 'best_score';
      const status = !last ? t('paper.notSent') : last.effective_status === 'Completed' ? t('submissions.hiddenValue') : t(`statuses.${last.effective_status}`);
      return <section className="card" key={item.id}>
        <div className="card-head">
          <strong>#{item.ordinal}　{item.member_count ? t('paper.group') : t('assessments.colItem')}</strong>
          <span className="badge">{t(best ? 'paper.best' : 'paper.last')}</span>
          <strong className="paper-item-score">{sub ? points(sub.gradebook_points!) : status} / {points(item.max_points)}</strong>
        </div>
        {sub?.active_evaluation_id && <details className="paper-detail" open={expanded.has(item.id)}
          onToggle={event => onToggle(item.id, event.currentTarget.open)}>
          <summary>{t('paper.details')}</summary>
          {expanded.has(item.id) && <MarkedAnswer key={sub.id + sub.active_evaluation_id} item={item} sub={sub}
            retry={retry} setChanged={setChanged} />}
        </details>}
      </section>;
    })}
  </section>;
}

function MarkedAnswer({ item, sub, retry, setChanged }: {
  item: AssessmentItem; sub: SubmissionView; retry: () => void; setChanged: (changed: boolean) => void;
}) {
  const { t } = useLocale();
  const [detail, setDetail] = useState<GradeReportWidgetProps & { title: string }>();
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!sub.active_evaluation_id) return;
    const controller = new AbortController();
    const signal = controller.signal;
    void Promise.all([
      assessmentsApi.getItemRevision(item.assessment_id, item.id, 'solve', signal),
      submissionsApi.getEvaluation(sub.active_evaluation_id, signal),
      submissionsApi.get(sub.id, signal),
    ]).then(async ([{ revision }, { evaluation }, { submission }]) => {
      if (signal.aborted) return;
      if (submission.id !== sub.id || submission.active_evaluation_id !== evaluation.id || evaluation.id !== sub.active_evaluation_id ||
        evaluation.submission_id !== sub.id || (evaluation.active_evaluation_id && evaluation.active_evaluation_id !== evaluation.id) ||
        revision.id !== item.problem_revision_id ||
        submission.gradebook_points !== sub.gradebook_points || evaluation.effective_points !== submission.effective_points) {
        setChanged(true);
        return;
      }
      const descriptors = await fetchDescriptors(revision, signal);
      if (!signal.aborted) setDetail({ ...descriptors, submission, evaluation, groupMembers: revision.group_members,
        publicProblemConfig: revision.public_problem_config, title: revision.title });
    }).catch(() => { if (!signal.aborted) setFailed(true) });
    return () => controller.abort();
  }, [item, sub, setChanged]);
  if (failed) return <PersistentError message={t('common.unknownError')} onRetry={retry} />;
  if (!detail) return <span role="status">{t('common.loading')}</span>;
  return <ProblemImageSource.Provider value={assessmentImageSource(item.assessment_id, item.id)}>
    <h3>{detail.title}</h3>
    <GradeReportWidget {...detail} submissionId={sub.id} paperItemId={item.id} />
  </ProblemImageSource.Provider>;
}
