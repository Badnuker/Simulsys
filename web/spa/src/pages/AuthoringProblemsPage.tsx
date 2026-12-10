import { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { authoringApi } from '../api/authoring';
import { problemsApi } from '../api/problems';
import { useLocale } from '../contexts/LocaleContext';
import type { PluginListItem, ProblemSummary } from '../types/api';
import {
  AUTHORING_QUESTION_TYPE_OPTIONS,
  getQuestionTypeFromPluginId,
} from '../utils/codingAuthoring';
import { formatDateTime } from '../utils/format';

export function AuthoringProblemsPage() {
  const { locale, t } = useLocale();
  const navigate = useNavigate();

  const [problems, setProblems] = useState<ProblemSummary[]>([]);
  const [plugins, setPlugins] = useState<PluginListItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  // Filters
  const [search, setSearch] = useState('');
  const [typeFilter, setTypeFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState('');

  // Quick Create Modal
  const [showCreateModal, setShowCreateModal] = useState(false);
  const [creating, setCreating] = useState(false);

  async function loadData() {
    setLoading(true);
    setError(null);
    try {
      const [probRes, plugRes] = await Promise.all([
        problemsApi.list(),
        authoringApi.listPlugins(true),
      ]);
      const maintainable = (probRes.problems ?? []).filter((p) => p.is_maintainer !== false);
      setProblems(maintainable);
      setPlugins(plugRes.plugins ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    void loadData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const filteredProblems = useMemo(() => {
    const q = search.trim().toLowerCase();
    return problems.filter((p) => {
      // Type filter
      if (typeFilter) {
        const qType = getQuestionTypeFromPluginId(p.plugin_id);
        if (qType !== typeFilter) return false;
      }

      // Status filter
      if (statusFilter === 'published' && !p.latest_revision) {
        return false;
      }
      if (statusFilter === 'draft' && p.latest_revision) {
        return false;
      }

      // Keyword search (title / code / slug)
      if (!q) return true;
      const titleMatch = (p.title || '').toLowerCase().includes(q);
      const slugMatch = (p.slug || '').toLowerCase().includes(q);
      return titleMatch || slugMatch;
    });
  }, [problems, search, statusFilter, typeFilter]);

  async function handleQuickCreate(opt: (typeof AUTHORING_QUESTION_TYPE_OPTIONS)[number]) {
    if (creating) return;
    setCreating(true);
    setError(null);
    try {
      // Match enabled plugin by plugin_id
      const targetPlugin = plugins.find((pl) => pl.plugin_id === opt.pluginId);
      const pluginVersion = targetPlugin?.version ?? '1.0.0';

      const res = await authoringApi.createProblem({
        plugin_id: opt.pluginId,
        plugin_version: pluginVersion,
        visibility: 'private',
      });
      setShowCreateModal(false);
      navigate(`/authoring/problems/${res.problem.id}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      setCreating(false);
    }
  }

  async function handleDiscardDraft(problem: ProblemSummary) {
    if (!window.confirm(t(problem.latest_revision_id ? 'authoring.confirmRevertDraft' : 'authoring.confirmDeleteDraft'))) return;
    setError(null);
    try {
      await authoringApi.discardDraft(problem.id, problem.latest_revision_id ?? null);
      await loadData();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  function renderTypeBadge(pluginId: string) {
    const qType = getQuestionTypeFromPluginId(pluginId);
    if (qType === 'oi_coding') {
      return <span className="badge badge-accent">{t('authoring.typeOiCoding')}</span>;
    }
    if (qType === 'objective') {
      return <span className="badge badge-ok">{t('authoring.typeObjective')}</span>;
    }
    if (qType === 'short_answer') {
      return <span className="badge badge-warn">{t('authoring.typeShortAnswer')}</span>;
    }
    return <span className="badge">{pluginId || t('authoring.typeBadgeOther')}</span>;
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      {/* Header bar */}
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
            {t('authoring.listTitle')}
          </h1>
          <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
            {t('authoring.listSubtitle')}
          </p>
        </div>

        <button
          type="button"
          className="btn btn-primary"
          onClick={() => setShowCreateModal(true)}
          data-testid="authoring-new-problem-btn"
        >
          + {t('authoring.newProblem')}
        </button>
      </div>

      {/* Filter toolbar */}
      <div
        className="card card-pad"
        style={{
          display: 'flex',
          gap: '10px',
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
        }}
      >
        <div style={{ display: 'flex', gap: '10px', flexWrap: 'wrap', flex: 1 }}>
          <input
            type="search"
            className="input"
            style={{ minWidth: '220px', maxWidth: '320px' }}
            placeholder={t('authoring.searchPlaceholder')}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            data-testid="authoring-problems-search"
          />

          <select
            className="input"
            style={{ width: 'auto', minWidth: '150px' }}
            value={typeFilter}
            onChange={(e) => setTypeFilter(e.target.value)}
            data-testid="authoring-problems-type-filter"
          >
            <option value="">{t('authoring.allTypes')}</option>
            {AUTHORING_QUESTION_TYPE_OPTIONS.map((opt) => (
              <option key={opt.id} value={opt.id}>
                {t(opt.labelKey as any)}
              </option>
            ))}
          </select>

          <select
            className="input"
            style={{ width: 'auto', minWidth: '140px' }}
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
            data-testid="authoring-problems-status-filter"
          >
            <option value="">{t('authoring.allStatuses')}</option>
            <option value="draft">{t('authoring.filterDraft')}</option>
            <option value="published">{t('authoring.filterPublished')}</option>
          </select>
        </div>
      </div>

      {error && (
        <div
          className="alert alert-err"
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            gap: '12px',
          }}
        >
          <span>{error}</span>
          <button type="button" className="btn btn-xs" onClick={() => void loadData()}>
            {t('common.retry')}
          </button>
        </div>
      )}

      {/* Main problems table */}
      <section className="card">
        {loading ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : filteredProblems.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('authoring.noProblems')}
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl" data-testid="authoring-problems-table">
              <thead>
                <tr>
                  <th style={{ width: '120px' }}>{t('authoring.colCode')}</th>
                  <th>{t('authoring.colTitle')}</th>
                  <th style={{ width: '180px' }}>{t('authoring.colType')}</th>
                  <th style={{ width: '150px' }}>{t('authoring.colStatus')}</th>
                  <th style={{ width: '160px' }}>{t('authoring.colUpdated')}</th>
                  <th style={{ width: '120px', textAlign: 'right' }}>{t('authoring.colAction')}</th>
                </tr>
              </thead>
              <tbody>
                {filteredProblems.map((p) => {
                  const revNo = p.latest_revision?.revision_no;
                  return (
                    <tr key={p.id}>
                      <td className="mono" style={{ fontWeight: 600 }}>
                        {p.slug || '-'}
                      </td>
                      <td>
                        <Link
                          to={`/authoring/problems/${p.id}`}
                          style={{
                            fontWeight: 600,
                            color: 'var(--text)',
                            textDecoration: 'none',
                          }}
                        >
                          {p.title}
                        </Link>
                      </td>
                      <td>{renderTypeBadge(p.plugin_id)}</td>
                      <td>
                        {revNo ? (
                          <span className="badge badge-ok">
                            {t('authoring.statusPublished', { rev: String(revNo) })}
                          </span>
                        ) : (
                          <span className="badge badge-warn">{t('authoring.statusDraft')}</span>
                        )}
                      </td>
                      <td style={{ fontSize: '12.5px', color: 'var(--text-muted)' }}>
                        {formatDateTime(p.updated_at, locale)}
                      </td>
                      <td style={{ textAlign: 'right' }}>
                        <Link
                          to={`/authoring/problems/${p.id}`}
                          className="btn btn-xs btn-primary"
                        >
                          {t('authoring.openWorkbench')}
                        </Link>
                        {' '}
                        <button type="button" className="btn btn-xs" onClick={() => void handleDiscardDraft(p)}>
                          {t(p.latest_revision_id ? 'authoring.revertDraft' : 'authoring.deleteDraft')}
                        </button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Lightweight Quick-Create Dialog */}
      {showCreateModal && (
        <div
          style={{
            position: 'fixed',
            inset: 0,
            background: 'rgba(0,0,0,0.45)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            zIndex: 1000,
            padding: '16px',
          }}
          onClick={(e) => {
            if (e.target === e.currentTarget && !creating) {
              setShowCreateModal(false);
            }
          }}
        >
          <div
            className="card card-pad"
            style={{
              maxWidth: '520px',
              width: '100%',
              display: 'flex',
              flexDirection: 'column',
              gap: '16px',
              boxShadow: 'var(--shadow-lg)',
            }}
          >
            <div>
              <h2 style={{ margin: '0 0 6px', fontSize: '18px', fontWeight: 700 }}>
                {t('authoring.quickCreateTitle')}
              </h2>
              <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '13px' }}>
                {t('authoring.quickCreateSubtitle')}
              </p>
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              {AUTHORING_QUESTION_TYPE_OPTIONS.map((opt) => (
                <button
                  key={opt.id}
                  type="button"
                  className="card card-pad"
                  disabled={creating}
                  style={{
                    display: 'flex',
                    flexDirection: 'column',
                    alignItems: 'flex-start',
                    gap: '4px',
                    textAlign: 'left',
                    cursor: creating ? 'not-allowed' : 'pointer',
                    border: '1px solid var(--border)',
                    background: 'var(--bg-card)',
                    transition: 'border-color 0.15s, background-color 0.15s',
                  }}
                  onClick={() => void handleQuickCreate(opt)}
                >
                  <div style={{ fontSize: '14px', fontWeight: 600, color: 'var(--text)' }}>
                    {t(opt.labelKey as any)}
                  </div>
                  <div style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                    {t(opt.descKey as any)}
                  </div>
                </button>
              ))}
            </div>

            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
              <button
                type="button"
                className="btn btn-sm"
                disabled={creating}
                onClick={() => setShowCreateModal(false)}
              >
                {t('authoring.cancel')}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
