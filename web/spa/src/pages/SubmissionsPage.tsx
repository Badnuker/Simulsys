import { useCallback, useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { problemsApi, type PracticeListItem } from '../api/problems';
import { submissionsApi } from '../api/submissions';
import { useLocale } from '../contexts/LocaleContext';
import type { TranslationKey } from '../i18n';
import type { EvaluationStatus, SubmissionView, Verdict } from '../types/api';
import { formatDateTime, formatNormalizedScore, shortId, verdictBadgeClass } from '../utils/format';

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

  const loadFirstPage = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await submissionsApi.list({
        problem_id: problemId || undefined,
        status: status || undefined,
        verdict: verdict || undefined,
        limit: 20,
      });
      setSubmissions(res.submissions ?? []);
      setNextCursor(res.next_cursor ?? null);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [problemId, status, t, verdict]);

  useEffect(() => {
    void loadFirstPage();
  }, [loadFirstPage]);

  async function handleLoadMore() {
    if (!nextCursor || loadingMore) return;
    setLoadingMore(true);
    try {
      const res = await submissionsApi.list({
        problem_id: problemId || undefined,
        status: status || undefined,
        verdict: verdict || undefined,
        after: nextCursor,
        limit: 20,
      });
      setSubmissions((prev) => [...prev, ...(res.submissions ?? [])]);
      setNextCursor(res.next_cursor ?? null);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoadingMore(false);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      <div
        style={{
          display: 'flex',
          alignItems: 'flex-end',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
        }}
      >
        <div>
          <h1 style={{ margin: '0 0 4px', fontSize: '20px', fontWeight: 700 }}>
            {t('submissions.title')}
          </h1>
          <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
            {t('submissions.subtitle')}
          </p>
        </div>

        <button type="button" className="btn btn-sm" onClick={() => void loadFirstPage()}>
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

      {error && <div className="alert alert-err">{error}</div>}

      <section className="card">
        {loading ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : submissions.length === 0 ? (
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
                    <th>{t('submissions.colAction')}</th>
                  </tr>
                </thead>
                <tbody>
                  {submissions.map((sub) => {
                    const reportQuery = new URLSearchParams({
                      tab: 'report',
                      submissionId: sub.id,
                    });
                    if (sub.active_evaluation_id) {
                      reportQuery.set('evaluationId', sub.active_evaluation_id);
                    }
                    const problem = problemsById.get(sub.problem_id);
                    const problemHref = `/problems/${sub.problem_id}`;
                    const reportHref = `${problemHref}?${reportQuery.toString()}`;
                    return (
                      <tr key={sub.id}>
                        <td className="mono" title={sub.id}>{shortId(sub.id)}</td>
                        <td>
                          <Link
                            to={problem?.latest_revision_id ? problemHref : `${problemHref}?tab=submissions`}
                            title={sub.problem_id}
                            style={{ color: 'var(--text)', fontWeight: 600, textDecoration: 'none' }}
                          >
                            {problem?.title || shortId(sub.problem_id)}
                          </Link>
                        </td>
                        <td>
                          <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                            <span className="badge">
                              {t(`statuses.${sub.effective_status}` as TranslationKey)}
                            </span>
                            {sub.rejudge_in_progress && (
                              <span className="badge badge-warn">
                                {t('submissions.rejudgingBadge')}
                              </span>
                            )}
                            {sub.is_late && (
                              <span className="badge badge-warn">{t('submissions.lateBadge')}</span>
                            )}
                            {sub.has_review_record && (
                              <span className="badge badge-purple">
                                {t('submissions.reviewedBadge')}
                              </span>
                            )}
                          </div>
                        </td>
                        <td>
                          {sub.effective_verdict ? (
                            <span
                              className={verdictBadgeClass(
                                sub.effective_verdict,
                                sub.effective_status,
                              )}
                            >
                              {t(`verdicts.${sub.effective_verdict}` as TranslationKey)}
                            </span>
                          ) : (
                            <span style={{ color: 'var(--text-soft)', fontSize: '13px' }}>
                              {sub.effective_status === 'Completed'
                                ? t('submissions.hiddenValue')
                                : '-'}
                            </span>
                          )}
                        </td>
                        <td className="mono">
                          {sub.effective_verdict === 'SelfCheck' ? t('selfCheck.unscored') : formatNormalizedScore(sub.effective_normalized_score)}
                        </td>
                        <td className="mono" style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                          {formatDateTime(sub.created_at, locale)}
                        </td>
                        <td>
                          <Link to={reportHref} className="btn btn-xs btn-primary">
                            {t('submissions.viewReport')}
                          </Link>
                        </td>
                      </tr>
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
                  onClick={() => void handleLoadMore()}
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
