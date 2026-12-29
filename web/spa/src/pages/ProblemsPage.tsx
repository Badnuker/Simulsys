import { useEffect, useRef, useState } from 'react';
import { Link, useOutlet } from 'react-router-dom';
import { problemsApi, type PracticePage, type PracticeProblem, type PracticeStatus } from '../api/problems';
import { PluginTypeIcon } from '../components/common/PluginTypeBadge';
import { ResourceRow } from '../components/common/ResourceRow';
import { SearchIcon } from '../components/icons/Icons';
import { useOptionalAuth } from '../contexts/AuthContext';
import { useLocale, type LocaleContextValue } from '../contexts/LocaleContext';
import { verdictBadgeClass } from '../utils/format';
import { markNavigationFailed, markNavigationInteractive } from '../utils/latencyDiagnostics';
import { resolvePluginPresentation } from '../utils/pluginPresentation';
import type { RecentPractice } from './useSolveWorkspace';

const initialFilters = { q: '', type: '', status: '', offset: 0, limit: 25 };
const statuses: PracticeStatus[] = [
  'Unsubmitted', 'Previous', 'Accepted', 'Partial', 'WrongAnswer', 'SelfCheck', 'Mixed',
  'Pending', 'Running', 'AwaitingReview', 'Graded', 'Failed', 'Canceled', 'CompileError',
  'TimeLimitExceeded', 'MemoryLimitExceeded', 'OutputLimitExceeded', 'RuntimeError',
];

function statusLabel(status: PracticeStatus, t: LocaleContextValue['t']) {
  switch (status) {
    case 'Unsubmitted': return t('practice.Unsubmitted');
    case 'Previous': return t('practice.Previous');
    case 'Mixed': return t('practice.Mixed');
    case 'Pending': case 'Running': case 'AwaitingReview': case 'Failed': case 'Canceled':
      return t(`statuses.${status}`);
    default: return t(`verdicts.${status}`);
  }
}

function problemType(id: string, name: string | undefined, t: LocaleContextValue['t']) {
  const presentation = resolvePluginPresentation(id, { display_name: name || t('authoring.typeBadgeOther') }, t);
  return id === 'group' ? { ...presentation, label: t('problemGroup.typeBadge') } : presentation;
}

function score(earned?: number, maximum?: number) {
  if (earned == null || maximum == null) return '—';
  return `${Number(earned.toFixed(2))} / ${Number(maximum.toFixed(2))}`;
}

function PracticeRow({ problem: p, types }: { problem: PracticeProblem; types: PracticePage['types'] }) {
  const { t } = useLocale();
  const type = problemType(p.problem_kind === 'group' ? 'group' : p.plugin_id, types[p.plugin_id], t);
  const summary = p.group_summary;
  return (
    <ResourceRow>
      <td>
        <div className="practice-title">
          <span className="mono catalog-meta">{p.slug}</span>
          <Link data-row-link to={`/problems/${p.id}`}>{p.title}</Link>
        </div>
        {summary && (
          <div className="catalog-meta practice-members">
            <span data-testid={`group-summary-${p.id}`}>{t('problemGroup.memberCountSummary', { count: summary.member_count })}</span>
            {summary.plugin_breakdown.map((b) => (
              <span key={b.plugin_id} data-testid={`group-breakdown-${p.id}-${b.plugin_id}`}>
                {b.count} {problemType(b.plugin_id, b.display_name, t).label}
              </span>
            ))}
          </div>
        )}
      </td>
      <td><span className="practice-type"><PluginTypeIcon kind={type.iconKind} />{type.label}</span></td>
      <td>
        <span className={verdictBadgeClass(p.status, p.status)}>{statusLabel(p.status, t)}</span>
        {p.self_check_points ? (
          <div className="catalog-meta">{t('groupReport.selfCheck')} {Number(p.self_check_points.toFixed(2))} {t('problems.pointsUnit')}</div>
        ) : p.attempts > 0 && <div className="catalog-meta">{t('practice.attempts', { count: p.attempts })}</div>}
      </td>
      <td className="practice-score">
        {score(p.latest, p.maximum)}
        {summary && p.latest != null && ['Running', 'AwaitingReview', 'Failed', 'Canceled'].includes(p.status) && (
          <div className="catalog-meta">{t('groupReport.scored')}</div>
        )}
      </td>
      <td className="practice-score">{score(p.best, p.best_maximum)}</td>
    </ResourceRow>
  );
}

export function ProblemsPage() {
  return <PracticeBrowser key={useOptionalAuth()?.user?.id} />;
}

function PracticeBrowser() {
  const { t } = useLocale();
  const recent = useRef<RecentPractice | null>(null);
  const detail = useOutlet(recent);
  const browsing = !detail;
  const [filters, setFilters] = useState(initialFilters);
  const [search, setSearch] = useState('');
  const [page, setPage] = useState<PracticePage>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string>();
  const [reload, setReload] = useState(0);

  useEffect(() => {
    const q = search.trim();
    if (q === filters.q) return;
    const timer = setTimeout(() => setFilters((old) => ({ ...old, q, offset: 0 })), 200);
    return () => clearTimeout(timer);
  }, [search, filters.q]);

  // Keep a previously loaded page navigable while revalidating on return from practice.
  useEffect(() => {
    if (!browsing) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]);
    setLoading(true);
    setError(undefined);
    void problemsApi.practice(filters, signal).then((res) => {
      if (controller.signal.aborted) return;
      const last = recent.current;
      if (last) {
        const revision = last.paper.revision;
        const visible = res.problems.some((item) => item.id === revision.problem_id && item.latest_revision_id === revision.id);
        if (visible) last.confirmedUntil = performance.now() + 30_000;
        else recent.current = null;
      }
      if (filters.offset && filters.offset >= res.total) {
        setFilters({ ...filters, offset: 0 });
        return;
      }
      setPage(res);
      setLoading(false);
    }, (err: unknown) => {
      if (controller.signal.aborted) return;
      recent.current = null;
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      setLoading(false);
      markNavigationFailed();
    });
    return () => controller.abort();
  }, [browsing, filters, reload, t]);

  useEffect(() => {
    if (browsing && !loading && page && !error) markNavigationInteractive();
  }, [browsing, loading, page, error]);

  if (detail) return detail;
  const { limit, offset } = filters;
  const filtered = Boolean(filters.q || filters.type || filters.status);
  return (
    <div className="practice-browser">
      <header>
        <h1 className="page-title">{t('problems.title')}</h1>
      </header>
      <div className="catalog-toolbar">
        <div className="practice-tools">
          <label className="catalog-search">
            <SearchIcon />
            <input type="search" className="input" aria-label={t('problems.searchPlaceholder')}
              placeholder={t('problems.searchPlaceholder')} data-testid="problems-search-input"
              value={search} onChange={(e) => setSearch(e.target.value)} />
          </label>
          <select className="input" aria-label={t('practice.type')} value={filters.type}
            onChange={(e) => setFilters({ ...filters, type: e.target.value, offset: 0 })}>
            <option value="">{t('practice.allTypes')}</option>
            {page && Object.entries(page.types).map(([id, name]) => (
              <option key={id} value={id}>{problemType(id, name, t).label}</option>
            ))}
          </select>
          <select className="input" aria-label={t('practice.progress')} value={filters.status}
            onChange={(e) => setFilters({ ...filters, status: e.target.value, offset: 0 })}>
            <option value="">{t('practice.allProgress')}</option>
            {statuses.map((status) => <option key={status} value={status}>{statusLabel(status, t)}</option>)}
          </select>
          {filtered && (
            <button type="button" className="btn btn-sm" onClick={() => { setFilters(initialFilters); setSearch(''); }}>
              {t('practice.reset')}
            </button>
          )}
        </div>
        <span role="status" className="catalog-meta">
          {loading ? t('common.loading') : !error && page && t('practice.total', { total: page.total })}
        </span>
      </div>
      {error ? (
        <div role="alert" className="alert alert-err catalog-toolbar">
          <span>{error}</span>
          <button type="button" className="btn btn-sm" onClick={() => setReload((n) => n + 1)}>{t('common.retry')}</button>
        </div>
      ) : page && (
        <section className="card" aria-busy={loading}>
          {page.problems.length === 0 ? (
            <div className="catalog-empty">
              <SearchIcon size={24} />
              {t(filtered ? 'practice.noResults' : 'problems.empty')}
            </div>
          ) : (
            <div className="practice-table-wrap">
              <table className="tbl catalog-table" data-testid="problems-table">
                <thead>
                  <tr>
                    <th scope="col">{t('problems.colTitle')}</th>
                    <th scope="col">{t('practice.type')}</th>
                    <th scope="col">{t('practice.status')}</th>
                    <th scope="col" className="practice-score">{t('practice.latest')}</th>
                    <th scope="col" className="practice-score">{t('practice.best')}</th>
                  </tr>
                </thead>
                <tbody>{page.problems.map((p) => <PracticeRow key={p.id} problem={p} types={page.types} />)}</tbody>
              </table>
            </div>
          )}
          {(page.total > limit || offset > 0) && (
            <footer className="practice-tools card-pad">
              <button type="button" className="btn btn-sm" disabled={loading || !offset}
                onClick={() => setFilters({ ...filters, offset: offset - limit })}>{t('practice.previous')}</button>
              <span>{t('practice.page', { page: 1 + offset / limit, pages: Math.ceil(page.total / limit) })}</span>
              <button type="button" className="btn btn-sm" disabled={loading || offset + limit >= page.total}
                onClick={() => setFilters({ ...filters, offset: offset + limit })}>{t('practice.next')}</button>
            </footer>
          )}
        </section>
      )}
    </div>
  );
}
