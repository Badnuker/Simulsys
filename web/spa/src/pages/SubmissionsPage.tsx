import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { problemsApi, type PracticeListItem } from '../api/problems';
import { submissionsApi } from '../api/submissions';
import { useLocale } from '../contexts/LocaleContext';
import type { TranslationKey } from '../i18n';
import type { EvaluationStatus, SubmissionView, Verdict } from '../types/api';
import { reportUrl } from '../components/widgets/EvaluationHistory';
import { ResourceRow } from '../components/common/ResourceRow';
import { SubmissionResultCells } from '../components/widgets/SubmissionResult';
import { formatDateTime, shortId } from '../utils/format';

const STATUS_OPTIONS: readonly EvaluationStatus[] = [
  'Pending',
  'Running',
  'AwaitingReview',
  'Completed',
  'Failed',
  'Canceled',
];

const VERDICT_OPTIONS: readonly Verdict[] = [
  'Accepted',
  'Partial',
  'WrongAnswer',
  'CompileError',
  'TimeLimitExceeded',
  'MemoryLimitExceeded',
  'OutputLimitExceeded',
  'RuntimeError',
  'SystemError',
  'Graded',
  'SelfCheck',
];

export function SubmissionsPage() {
  const { locale, t } = useLocale();
  const [problems, setProblems] = useState<PracticeListItem[]>([]);
  const [submissions, setSubmissions] = useState<SubmissionView[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [problemId, setProblemId] = useState('');
  const [status, setStatus] = useState('');
  const [verdict, setVerdict] = useState('');

  useEffect(() => {
    const controller = new AbortController();
    void problemsApi.listForSolve(controller.signal).then((res) => {
      if (!controller.signal.aborted) setProblems(res.problems);
    }, () => {
      // The catalog is optional: authorized submissions remain accessible by ID.
    });
    return () => controller.abort();
  }, []);

  const problemsById = useMemo(() => {
    const map = new Map<string, PracticeListItem>();
    for (const p of problems) map.set(p.id, p);
    return map;
  }, [problems]);

  const pending = useRef<AbortController | null>(null);
  const loadPage = useCallback(async (after?: string) => {
    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    const { signal } = controller;
    setLoading(!after);
    setLoadingMore(!!after);
    setError(null);
    if (!after) {
      setSubmissions([]);
      setNextCursor(null);
    }
    try {
      const res = await submissionsApi.list({
        view: 'mine',
        problem_id: problemId || undefined,
        status: status || undefined,
        verdict: verdict || undefined,
        after,
        limit: 20,
      }, signal);
      if (signal.aborted) return;
      const page = res.submissions ?? [];
      setSubmissions((prev) => after ? [...prev, ...page] : page);
      setNextCursor(res.next_cursor ?? null);
    } catch (err) {
      if (!signal.aborted) setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      if (!signal.aborted) {
        setLoading(false);
        setLoadingMore(false);
      }
    }
  }, [problemId, status, t, verdict]);

  useEffect(() => {
    void loadPage();
    return () => pending.current?.abort();
  }, [loadPage]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      <div className="page-head">
        <h1 className="page-title">{t('submissions.title')}</h1>

        <button type="button" className="btn btn-sm" onClick={() => void loadPage()}>
          {t('submissions.refresh')}
        </button>
      </div>

      {/* Filters */}
      <div
        className="card card-pad"
        style={{ display: 'flex', gap: '10px', flexWrap: 'wrap', alignItems: 'center' }}
      >
        <select
          className="input"
          style={{ width: 'auto', minWidth: '200px' }}
          aria-label={t('submissions.colProblem')}
          value={problemId}
          onChange={(e) => setProblemId(e.target.value)}
          data-testid="submissions-problem-filter"
        >
          <option value="">{t('submissions.allProblems')}</option>
          {problems.map((p) => (
            <option key={p.id} value={p.id}>
              {p.title}
            </option>
          ))}
        </select>

        <select
          className="input"
          style={{ width: 'auto', minWidth: '150px' }}
          aria-label={t('submissions.colStatus')}
          value={status}
          onChange={(e) => setStatus(e.target.value)}
          data-testid="submissions-status-filter"
        >
          <option value="">{t('submissions.allStatuses')}</option>
          {STATUS_OPTIONS.map((st) => (
            <option key={st} value={st}>
              {t(`statuses.${st}` as TranslationKey)}
            </option>
          ))}
        </select>

        <select
          className="input"
          style={{ width: 'auto', minWidth: '160px' }}
          aria-label={t('submissions.colVerdict')}
          value={verdict}
          onChange={(e) => setVerdict(e.target.value)}
          data-testid="submissions-verdict-filter"
        >
          <option value="">{t('submissions.allVerdicts')}</option>
          {VERDICT_OPTIONS.map((v) => (
            <option key={v} value={v}>
              {t(`verdicts.${v}` as TranslationKey)}
            </option>
          ))}
        </select>
      </div>

      {error && <div className="alert alert-err" role="alert">{error}</div>}

      <section className="card">
        {loading ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : error && !submissions.length ? null : submissions.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('submissions.empty')}
          </div>
        ) : (
          <>
            <div style={{ overflowX: 'auto' }}>
              <table className="tbl" data-testid="submissions-table">
                <thead>
                  <tr>
                    <th>{t('submissions.colSubId')}</th>
                    <th>{t('submissions.colProblem')}</th>
                    <th>{t('submissions.colStatus')}</th>
                    <th>{t('submissions.colVerdict')}</th>
                    <th>{t('submissions.colScore')}</th>
                    <th>{t('submissions.colTime')}</th>
                  </tr>
                </thead>
                <tbody>
                  {submissions.map((sub) => {
                    const problem = problemsById.get(sub.problem_id);
                    const problemHref = `/problems/${sub.problem_id}`;
                    return (
                      <ResourceRow key={sub.id}>
                        <td className="mono" title={sub.id}>
                          <Link to={reportUrl(sub)} data-row-link aria-label={`${t('submissions.viewReport')} · ${shortId(sub.id)}`}>
                            {shortId(sub.id)}
                          </Link>
                        </td>
                        <td>
                          <Link
                            to={problem?.latest_revision_id ? problemHref : `${problemHref}?tab=submissions`}
                            title={sub.problem_id}
                            style={{ color: 'var(--text)', fontWeight: 600, textDecoration: 'none' }}
                          >
                            {problem?.title || shortId(sub.problem_id)}
                          </Link>
                        </td>
                        <SubmissionResultCells submission={sub} />
                        <td className="mono" style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                          {formatDateTime(sub.created_at, locale)}
                        </td>
                      </ResourceRow>
                    );
                  })}
                </tbody>
              </table>
            </div>

            {nextCursor && (
              <div className="card-pad" style={{ textAlign: 'center' }}>
                <button
                  type="button"
                  className="btn btn-sm"
                  data-testid="submissions-load-more"
                  disabled={loadingMore}
                  onClick={() => void loadPage(nextCursor)}
                >
                  {loadingMore ? t('submissions.loadingMore') : t('submissions.loadMore')}
                </button>
              </div>
            )}
          </>
        )}
      </section>
    </div>
  );
}
