import { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { authoringApi } from '../api/authoring';
import { problemsApi } from '../api/problems';
import { PluginTypeBadge, PluginTypeIcon } from '../components/common/PluginTypeBadge';
import { useLocale } from '../contexts/LocaleContext';
import type { PluginListItem, PluginManifestPayload, ProblemSummary } from '../types/api';
import { formatDateTime } from '../utils/format';
import {
  buildPluginFilterTabs,
  buildQuickCreateCards,
  resolvePluginPresentation,
  type PluginTone,
  type QuickCreatePluginCard,
} from '../utils/pluginPresentation';

function toneIconContainerStyle(tone: PluginTone): React.CSSProperties {
  if (tone === 'ok') {
    return { background: 'var(--ok-bg)', borderColor: 'var(--ok-border)', color: 'var(--ok)' };
  }
  if (tone === 'accent') {
    return {
      background: 'var(--accent-soft)',
      borderColor: 'var(--accent-border)',
      color: 'var(--accent)',
    };
  }
  if (tone === 'warn') {
    return { background: 'var(--warn-bg)', borderColor: 'var(--warn-border)', color: 'var(--warn)' };
  }
  return {
    background: 'var(--purple-bg)',
    borderColor: 'var(--purple-border)',
    color: 'var(--purple)',
  };
}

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
      const maintainable = (probRes.problems ?? []).filter((p) => p.is_maintainer === true);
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

  const manifestByPluginId = useMemo(() => {
    const map = new Map<string, PluginManifestPayload>();
    for (const pl of plugins) {
      if (!map.has(pl.plugin_id)) {
        map.set(pl.plugin_id, pl.manifest);
      }
    }
    return map;
  }, [plugins]);

  const quickCreateCards = useMemo(() => buildQuickCreateCards(plugins, t), [plugins, t]);

  const filterTabs = useMemo(
    () => buildPluginFilterTabs(plugins, problems, t),
    [plugins, problems, t],
  );

  const filteredProblems = useMemo(() => {
    const q = search.trim().toLowerCase();
    return problems.filter((p) => {
      if (typeFilter) {
        if (typeFilter === 'problem_group') {
          if (p.problem_kind !== 'group') return false;
        } else {
          if (p.problem_kind === 'group') return false;
          if (p.plugin_id !== typeFilter) return false;
        }
      }

      if (statusFilter === 'published' && !p.latest_revision) {
        return false;
      }
      if (statusFilter === 'draft' && p.latest_revision) {
        return false;
      }

      if (!q) return true;
      const titleMatch = (p.title || '').toLowerCase().includes(q);
      const slugMatch = (p.slug || '').toLowerCase().includes(q);
      return titleMatch || slugMatch;
    });
  }, [problems, search, statusFilter, typeFilter]);

  async function handleQuickCreate(card: QuickCreatePluginCard) {
    if (creating) return;
    setCreating(true);
    setError(null);
    try {
      const res = await authoringApi.createProblem({
        plugin_id: card.pluginId,
        plugin_version: card.version,
        draft_config: card.createConfig?.(),
        visibility: 'private',
      });
      setShowCreateModal(false);
      navigate(`/authoring/problems/${res.problem.id}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      setCreating(false);
    }
  }

  async function handleQuickCreateGroup() {
    if (creating) return;
    setCreating(true);
    setError(null);
    try {
      const res = await authoringApi.createProblem({
        problem_kind: 'group',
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
    if (
      !window.confirm(
        t(problem.latest_revision_id ? 'authoring.confirmRevertDraft' : 'authoring.confirmDeleteDraft'),
      )
    ) {
      return;
    }
    setError(null);
    try {
      await authoringApi.discardDraft(problem.id, problem.latest_revision_id ?? null);
      await loadData();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  const groupCount = useMemo(
    () => problems.filter((p) => p.problem_kind === 'group').length,
    [problems],
  );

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

      {/* Quick Filter Tabs & Search Toolbar */}
      <div
        className="card card-pad"
        style={{
          display: 'flex',
          flexDirection: 'column',
          gap: '12px',
        }}
      >
        <div
          data-testid="authoring-type-filter-tabs"
          role="tablist"
          aria-label={t('authoring.allTypes')}
          style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}
        >
          <button
            type="button"
            role="tab"
            aria-selected={typeFilter === ''}
            data-testid="authoring-type-tab-all"
            className={`btn btn-sm${typeFilter === '' ? ' btn-primary' : ''}`}
            onClick={() => setTypeFilter('')}
          >
            <span>{t('authoring.allTypes')}</span>
            <span className="mono" style={{ opacity: 0.8, fontSize: '11.5px' }}>
              {problems.length}
            </span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={typeFilter === 'problem_group'}
            data-testid="authoring-type-tab-problem_group"
            className={`btn btn-sm${typeFilter === 'problem_group' ? ' btn-primary' : ''}`}
            onClick={() => setTypeFilter('problem_group')}
          >
            <span>{t('problemGroup.typeBadge')}</span>
            <span className="mono" style={{ opacity: 0.8, fontSize: '11.5px' }}>
              {groupCount}
            </span>
          </button>
          {filterTabs.map((tab) => {
            const active = typeFilter === tab.pluginId;
            return (
              <button
                key={tab.pluginId}
                type="button"
                role="tab"
                aria-selected={active}
                data-testid={`authoring-type-tab-${tab.pluginId}`}
                className={`btn btn-sm${active ? ' btn-primary' : ''}`}
                onClick={() => setTypeFilter(tab.pluginId)}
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

        <div style={{ display: 'flex', gap: '10px', flexWrap: 'wrap', alignItems: 'center' }}>
          <input
            type="search"
            className="input"
            style={{ minWidth: '220px', maxWidth: '340px' }}
            placeholder={t('authoring.searchPlaceholder')}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            data-testid="authoring-problems-search"
          />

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
                  <th style={{ width: '250px' }}>{t('authoring.colCode')}</th>
                  <th>{t('authoring.colTitle')}</th>
                  <th style={{ width: '150px' }}>{t('authoring.colStatus')}</th>
                  <th style={{ width: '160px' }}>{t('authoring.colUpdated')}</th>
                  <th style={{ width: '180px', textAlign: 'right' }}>{t('authoring.colAction')}</th>
                </tr>
              </thead>
              <tbody>
                {filteredProblems.map((p) => {
                  const revNo = p.latest_revision?.revision_no;
                  const presentation = resolvePluginPresentation(
                    p.plugin_id,
                    manifestByPluginId.get(p.plugin_id),
                    t,
                  );
                  return (
                    <tr key={p.id}>
                      <td data-testid={`problem-code-cell-${p.id}`}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                          <span className="mono" style={{ fontWeight: 600 }}>
                            {p.slug || '-'}
                          </span>
                          {p.problem_kind === 'group' ? (
                            <>
                              <span className="badge badge-accent">{t('problemGroup.typeBadge')}</span>
                              <span className="badge" data-testid={`group-summary-${p.id}`}>
                                {t('problemGroup.memberCountSummary', {
                                  count: String(p.group_summary?.member_count ?? 0),
                                })}
                              </span>
                              {(p.group_summary?.plugin_breakdown ?? []).map((b) => (
                                <span key={b.plugin_id} className="badge" style={{ fontSize: '11px' }}>
                                  {b.count}{' '}
                                  {
                                    resolvePluginPresentation(
                                      b.plugin_id,
                                      manifestByPluginId.get(b.plugin_id),
                                      t,
                                    ).label
                                  }
                                </span>
                              ))}
                            </>
                          ) : (
                            <PluginTypeBadge presentation={presentation} compact />
                          )}
                        </div>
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
                          {p.title || t('authoring.subjective.untitled')}
                        </Link>
                      </td>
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
                        </Link>{' '}
                        <button
                          type="button"
                          className="btn btn-xs"
                          onClick={() => void handleDiscardDraft(p)}
                        >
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

      {/* Card-based Quick-Create Dialog (dynamically populated from enabled Plugin Manifests) */}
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
            data-testid="quick-create-modal"
            style={{
              maxWidth: '680px',
              width: '100%',
              maxHeight: '100%',
              overflowY: 'auto',
              display: 'flex',
              flexDirection: 'column',
              gap: '16px',
              boxShadow: 'var(--shadow-md)',
            }}
          >
            <div>
              <h2 style={{ margin: '0 0 6px', fontSize: '18px', fontWeight: 700 }}>
                {t('authoring.quickCreateTitle')}
              </h2>
              <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '13.5px' }}>
                {t('authoring.quickCreateSubtitle')}
              </p>
            </div>

            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fill, minmax(min(260px, 100%), 1fr))',
                gap: '12px',
              }}
            >
              <button
                type="button"
                data-testid="quick-create-problem-group"
                className="card"
                disabled={creating}
                style={{
                  display: 'flex',
                  alignItems: 'flex-start',
                  gap: '12px',
                  padding: '14px 16px',
                  textAlign: 'left',
                  cursor: creating ? 'not-allowed' : 'pointer',
                  border: '1px solid var(--accent)',
                  background: 'var(--surface)',
                  transition: 'border-color 0.15s, background-color 0.15s',
                }}
                onClick={() => void handleQuickCreateGroup()}
              >
                <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', minWidth: 0 }}>
                  <span style={{ fontSize: '14.5px', fontWeight: 700, color: 'var(--text)' }}>
                    {t('problemGroup.typeBadge')}
                  </span>
                  <div style={{ fontSize: '12.5px', color: 'var(--text-muted)', lineHeight: 1.45 }}>
                    {t('problemGroup.createDesc')}
                  </div>
                </div>
              </button>
              {quickCreateCards.map((card) => (
                <button
                  key={card.key}
                  type="button"
                  data-testid={`quick-create-card-${card.key}`}
                  className="card"
                  disabled={creating}
                  style={{
                    display: 'flex',
                    alignItems: 'flex-start',
                    gap: '12px',
                    padding: '14px 16px',
                    textAlign: 'left',
                    cursor: creating ? 'not-allowed' : 'pointer',
                    border: '1px solid var(--border)',
                    background: 'var(--surface)',
                    transition: 'border-color 0.15s, background-color 0.15s',
                  }}
                  onClick={() => void handleQuickCreate(card)}
                >
                  <div
                    style={{
                      width: '36px',
                      height: '36px',
                      borderRadius: 'var(--radius)',
                      border: '1px solid',
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'center',
                      flexShrink: 0,
                      ...toneIconContainerStyle(card.tone),
                    }}
                  >
                    <PluginTypeIcon kind={card.iconKind} size={18} />
                  </div>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', minWidth: 0 }}>
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: '6px',
                        flexWrap: 'wrap',
                      }}
                    >
                      <span style={{ fontSize: '14.5px', fontWeight: 700, color: 'var(--text)' }}>
                        {card.label}
                      </span>
                      {card.isThirdParty && (
                        <span className="badge badge-purple" style={{ fontSize: '11px', padding: '1px 6px' }}>
                          {t('authoring.quickCreateThirdPartyTag')}
                        </span>
                      )}
                    </div>
                    <div style={{ fontSize: '12.5px', color: 'var(--text-muted)', lineHeight: 1.45 }}>
                      {card.description}
                    </div>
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
