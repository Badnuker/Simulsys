import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { problemsApi } from '../api/problems';
import { useLocale } from '../contexts/LocaleContext';
import type { ProblemSummary } from '../types/api';

export function ProblemsPage() {
  const { t } = useLocale();
  const [problems, setProblems] = useState<ProblemSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const [pluginFilter, setPluginFilter] = useState('');

  async function loadProblems() {
    setLoading(true);
    setError(null);
    try {
      const res = await problemsApi.list();
      setProblems(res.problems ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    void loadProblems();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const pluginOptions = useMemo(() => {
    const set = new Set<string>();
    for (const p of problems) {
      if (p.plugin_id) set.add(p.plugin_id);
    }
    return Array.from(set).sort();
  }, [problems]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return problems.filter((p) => {
      if (pluginFilter && p.plugin_id !== pluginFilter) {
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

        <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
          <input
            type="search"
            className="input"
            style={{ width: '240px' }}
            placeholder={t('problems.searchPlaceholder')}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            data-testid="problems-search-input"
          />
          <select
            className="input mono"
            style={{ width: 'auto', minWidth: '170px' }}
            value={pluginFilter}
            onChange={(e) => setPluginFilter(e.target.value)}
            data-testid="problems-plugin-filter"
          >
            <option value="">{t('problems.allPlugins')}</option>
            {pluginOptions.map((pid) => (
              <option key={pid} value={pid}>
                {pid}
              </option>
            ))}
          </select>
        </div>
      </div>

      {error && (
        <div className="alert alert-err" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '12px' }}>
          <span>{error}</span>
          <button type="button" className="btn btn-xs" onClick={() => void loadProblems()}>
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
                {filtered.map((p) => (
                  <tr key={p.id}>
                    <td>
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
                      {p.slug && (
                        <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                          {p.slug}
                        </div>
                      )}
                    </td>
                    <td>
                      <span className="badge badge-accent mono">
                        {p.plugin_id}@{p.plugin_version}
                      </span>
                    </td>
                    <td>
                      <span className={`badge ${p.visibility === 'public' ? 'badge-ok' : ''}`}>
                        {p.visibility === 'public'
                          ? t('problems.visibilityPublic')
                          : t('problems.visibilityPrivate')}
                      </span>
                    </td>
                    <td className="mono">
                      {p.latest_revision ? (
                        <span className="badge mono">rev-{p.latest_revision.revision_no}</span>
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
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}
