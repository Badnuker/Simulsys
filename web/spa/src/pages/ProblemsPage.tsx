import { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useOutlet } from 'react-router-dom';
import { problemsApi, type PracticeListItem } from '../api/problems';
import { PluginTypeBadge, PluginTypeIcon } from '../components/common/PluginTypeBadge';
import { useLocale } from '../contexts/LocaleContext';
import {
  buildPluginFilterTabs,
  resolvePluginPresentation,
} from '../utils/pluginPresentation';
import type { RecentPractice } from './useSolveWorkspace';
import { markNavigationFailed, markNavigationInteractive } from '../utils/latencyDiagnostics';

export function ProblemsPage() {
  const { t } = useLocale();
  const recent = useRef<RecentPractice | null>(null);
  const detail = useOutlet(recent);
  const browsing = !detail;
  const [problems, setProblems] = useState<PracticeListItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [reload, setReload] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const [pluginFilter, setPluginFilter] = useState('');

  // The last paper is eligible only after a fresh authorized listing confirms its publication.
  // Nothing survives leaving /problems; this cache is never used for assessments.
  useEffect(() => {
    if (!browsing) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]);
    setError(null);
    void problemsApi.listForSolve(signal).then((res) => {
      if (controller.signal.aborted) return;
      const last = recent.current;
      if (last) {
        const revision = last.paper.revision;
        const visible = res.problems.some((item) => item.id === revision.problem_id && item.latest_revision_id === revision.id);
        if (visible) last.confirmedUntil = performance.now() + 30_000;
        else recent.current = null;
      }
      setProblems(res.problems);
      setLoading(false);
    }, (err: unknown) => {
      if (controller.signal.aborted) return;
      recent.current = null;
      setProblems([]);
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      setLoading(false);
    });
    return () => controller.abort();
  }, [browsing, reload, t]);

  const filterTabs = useMemo(
    () => buildPluginFilterTabs([], problems, t),
    [problems, t],
  );

  const listReady = browsing && !loading && !error;
  useEffect(() => {
    if (listReady) markNavigationInteractive();
  }, [listReady]);
  useEffect(() => {
    if (browsing && error) markNavigationFailed();
  }, [browsing, error]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return problems.filter((p) => {
      if (pluginFilter === '__group__') {
        if (p.problem_kind !== 'group') return false;
      } else if (pluginFilter && p.plugin_id !== pluginFilter) {
        return false;
      }
      if (!q) return true;
      return (
        p.title.toLowerCase().includes(q) ||
        (p.slug ?? '').toLowerCase().includes(q) ||
        p.id.toLowerCase().includes(q) ||
        p.plugin_id.toLowerCase().includes(q)
      );
    });
  }, [pluginFilter, problems, search]);

  if (detail) return detail;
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
            {t('problems.title')}
          </h1>
          <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
            {t('problems.subtitle')}
          </p>
        </div>

        <input
          type="search"
          className="input"
          style={{ width: '240px' }}
          placeholder={t('problems.searchPlaceholder')}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          data-testid="problems-search-input"
        />
      </div>

      {(filterTabs.length > 0 || problems.some((p) => p.problem_kind === 'group')) && (
        <div
          data-testid="problems-type-filter-tabs"
          role="tablist"
          aria-label={t('problems.allPlugins')}
          style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}
        >
          <button
            type="button"
            role="tab"
            aria-selected={pluginFilter === ''}
            className={`btn btn-sm${pluginFilter === '' ? ' btn-primary' : ''}`}
            onClick={() => setPluginFilter('')}
          >
            <span>{t('problems.allPlugins')}</span>
            <span className="mono" style={{ opacity: 0.8, fontSize: '11.5px' }}>
              {problems.length}
            </span>
          </button>
          {problems.some((p) => p.problem_kind === 'group') && (
            <button
              type="button"
              role="tab"
              aria-selected={pluginFilter === '__group__'}
              className={`btn btn-sm${pluginFilter === '__group__' ? ' btn-primary' : ''}`}
              onClick={() => setPluginFilter('__group__')}
            >
              <span>{t('problemGroup.typeBadge')}</span>
              <span className="mono" style={{ opacity: 0.8, fontSize: '11.5px' }}>
                {problems.filter((p) => p.problem_kind === 'group').length}
              </span>
            </button>
          )}
          {filterTabs.map((tab) => {
            const active = pluginFilter === tab.pluginId;
            return (
              <button
                key={tab.pluginId}
                type="button"
                role="tab"
                aria-selected={active}
                className={`btn btn-sm${active ? ' btn-primary' : ''}`}
                onClick={() => setPluginFilter(tab.pluginId)}
              >
                <PluginTypeIcon kind={tab.iconKind} size={13} />
                <span>{tab.label}</span>
                <span className="mono" style={{ opacity: 0.8, fontSize: '11.5px' }}>
                  {tab.count}
                </span>
              </button>
            );
          })}
        </div>
      )}

      {error && (
        <div
          className="alert alert-err"
          style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '12px' }}
        >
          <span>{error}</span>
          <button type="button" className="btn btn-xs" onClick={() => { setLoading(true); setReload((n) => n + 1); }}>
            {t('common.retry')}
          </button>
        </div>
      )}

      <section className="card">
        {loading ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : filtered.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('problems.empty')}
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl" data-testid="problems-table">
              <thead>
                <tr>
                  <th>{t('problems.colTitle')}</th>
                  <th>{t('problems.colPlugin')}</th>
                  <th>{t('problems.colVisibility')}</th>
                  <th>{t('problems.colRevision')}</th>
                  <th>{t('problems.colAction')}</th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((p) => {
                  const presentation = resolvePluginPresentation(p.plugin_id, undefined, t);
                  return (
                    <tr key={p.id}>
                      <td>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                          {p.slug && (
                            <span className="mono" style={{ fontSize: '13px', fontWeight: 600, color: 'var(--text-muted)' }}>
                              {p.slug}
                            </span>
                          )}
                          {p.problem_kind === 'group' ? (
                            <span className="badge badge-accent">{t('problemGroup.typeBadge')}</span>
                          ) : (
                            <PluginTypeBadge presentation={presentation} compact />
                          )}
                          <Link
                            to={`/problems/${p.id}`}
                            style={{
                              fontWeight: 600,
                              color: 'var(--text)',
                              textDecoration: 'none',
                            }}
                          >
                            {p.title}
                          </Link>
                        </div>
                      </td>
                      <td>
                        {p.problem_kind === 'group' ? (
                          <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap', alignItems: 'center' }}>
                            <span className="badge badge-accent">{t('problemGroup.typeBadge')}</span>
                            {p.group_summary && (
                              <>
                                <span className="badge" data-testid={`group-summary-${p.id}`}>
                                  {t('problemGroup.memberCountSummary', { count: String(p.group_summary.member_count) })}
                                </span>
                                {(p.group_summary.plugin_breakdown ?? []).map((b) => (
                                  <span
                                    key={b.plugin_id}
                                    className="badge"
                                    style={{ fontSize: '11px' }}
                                    data-testid={`group-breakdown-${p.id}-${b.plugin_id}`}
                                  >
                                    {b.count} {resolvePluginPresentation(b.plugin_id, undefined, t).label}
                                  </span>
                                ))}
                              </>
                            )}
                          </div>
                        ) : (
                          <span className="badge mono">
                            {p.plugin_id}@{p.plugin_version}
                          </span>
                        )}
                      </td>
                      <td>
                        <span className={`badge ${p.visibility === 'public' ? 'badge-ok' : ''}`}>
                          {p.visibility === 'public'
                            ? t('problems.visibilityPublic')
                            : t('problems.visibilityPrivate')}
                        </span>
                      </td>
                      <td className="mono">
                        {p.revision_no ? (
                          <span className="badge mono">rev-{p.revision_no}</span>
                        ) : (
                          <span style={{ color: 'var(--text-soft)', fontSize: '13px' }}>
                            {t('problems.unpublished')}
                          </span>
                        )}
                      </td>
                      <td>
                        <Link to={`/problems/${p.id}`} className="btn btn-xs btn-primary">
                          {t('problems.openProblem')}
                        </Link>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}
