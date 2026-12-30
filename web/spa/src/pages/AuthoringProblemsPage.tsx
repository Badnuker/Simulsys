import { useEffect, useMemo, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import { Link, useNavigate } from 'react-router-dom';
import { ResourceRow } from '../components/common/ResourceRow';
import { useCreateShortcut } from '../components/layout/useCreateShortcut';
import { ConfirmDialog, Dialog, DialogClose } from '../components/ui/Dialog';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { authoringApi } from '../api/authoring';
import { problemsApi } from '../api/problems';
import { PluginTypeBadge, PluginTypeIcon } from '../components/common/PluginTypeBadge';
import { SearchIcon } from '../components/icons/Icons';
import { useLocale } from '../contexts/LocaleContext';
import type { PluginListItem, PluginManifestPayload, ProblemSummary } from '../types/api';
import { formatDateTime } from '../utils/format';
import {
  buildPluginFilterTabs,
  buildQuickCreateCards,
  resolvePluginPresentation,
  type QuickCreatePluginCard,
} from '../utils/pluginPresentation';

function lifecycle(problem: ProblemSummary) {
  if (problem.latest_revision?.archived_at) return 'archived';
  return problem.latest_revision_id ? 'published' : 'draft';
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
  const [busy, setBusy] = useState(false);
  const [discard, setDiscard] = useState<ProblemSummary>();
  const searchInput = useRef<HTMLInputElement>(null);
  const discardFocus = useRef<HTMLElement>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ message: string; id: number }>();

  function openCreate() {
    setActionError(null);
    setShowCreateModal(true);
  }
  useCreateShortcut(!loading && !error, openCreate);

  async function loadData() {
    setLoading(true);
    setError(null);
    try {
      const [probRes, plugRes] = await Promise.all([
        problemsApi.list(),
        authoringApi.listPlugins(true),
      ]);
      const maintainable = (probRes.problems ?? []).filter((p) => p.is_maintainer === true);
      setProblems(maintainable.sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at)));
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

      if (statusFilter && statusFilter !== lifecycle(p)) return false;
      if (!q) return true;
      const titleMatch = (p.title || '').toLowerCase().includes(q);
      const slugMatch = (p.slug || '').toLowerCase().includes(q);
      return titleMatch || slugMatch;
    });
  }, [problems, search, statusFilter, typeFilter]);

  async function handleQuickCreate(card?: QuickCreatePluginCard) {
    setBusy(true);
    setActionError(null);
    try {
      const res = await authoringApi.createProblem({
        ...(card ? {
          plugin_id: card.pluginId,
          plugin_version: card.version,
          draft_config: card.createConfig?.(),
        } : { problem_kind: 'group' }),
        visibility: 'private',
      });
      flushSync(() => setShowCreateModal(false));
      navigate(`/authoring/problems/${res.problem.id}`);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusy(false);
    }
  }

  async function handleDiscardDraft(problem: ProblemSummary) {
    setBusy(true);
    setActionError(null);
    try {
      await authoringApi.discardDraft(problem.id, problem.latest_revision_id ?? null);
      discardFocus.current = searchInput.current;
      setDiscard(undefined);
      setNotice({ message: t(problem.latest_revision_id ? 'authoring.reverted' : 'authoring.deleted'), id: Date.now() });
      await loadData();
    } catch (err) {
      setActionError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusy(false);
    }
  }

  const groupCount = useMemo(
    () => problems.filter((p) => p.problem_kind === 'group').length,
    [problems],
  );

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      {/* Header bar */}
      <div className="page-head">
        <div>
          <h1 className="page-title">
            {t('authoring.listTitle')}
          </h1>
        </div>

        <button
          type="button"
          className="btn btn-primary"
          onClick={openCreate}
          data-testid="authoring-new-problem-btn"
        >
          + {t('authoring.newProblem')}
        </button>
      </div>

      <div className="catalog-toolbar">
        <div
          data-testid="authoring-type-filter-tabs"
          role="tablist"
          aria-label={t('authoring.allTypes')}
          className="catalog-filters"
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
          <label className="catalog-search">
            <SearchIcon />
            <input
              ref={searchInput}
              type="search"
              className="input"
              aria-label={t('authoring.searchPlaceholder')}
              placeholder={t('authoring.searchPlaceholder')}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              data-testid="authoring-problems-search"
            />
          </label>

          <select
            className="input"
            style={{ width: 'auto', minWidth: '140px' }}
            aria-label={t('authoring.colStatus')}
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
            data-testid="authoring-problems-status-filter"
          >
            <option value="">{t('authoring.allStatuses')}</option>
            <option value="draft">{t('authoring.filterDraft')}</option>
            <option value="published">{t('authoring.filterPublished')}</option>
            <option value="archived">{t('authoring.filterArchived')}</option>
          </select>
        </div>
      </div>

      <PersistentError message={error} onRetry={loadData} />
      {notice && <Toast key={notice.id} message={notice.message} />}
      <section className="card">
        {loading ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : error ? null : filteredProblems.length === 0 ? (
          <div className="catalog-empty">
            <SearchIcon size={24} />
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
                  <th style={{ textAlign: 'right' }}>{t('authoring.colAction')}</th>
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
                    <ResourceRow key={p.id}>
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
                          data-row-link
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
                        {lifecycle(p) === 'archived' ? (
                          <span className="badge">{t('authoring.statusArchived', { rev: String(revNo) })}</span>
                        ) : revNo ? (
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
                        <button type="button" className="btn btn-xs"
                          onClick={() => { discardFocus.current = null; setActionError(null); setDiscard(p); }}>
                          {t(p.latest_revision_id ? 'authoring.revertDraft' : 'authoring.deleteDraft')}
                        </button>
                      </td>
                    </ResourceRow>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {discard && <ConfirmDialog open title={discard.title || t('authoring.subjective.untitled')}
        description={t(discard.latest_revision_id ? 'authoring.confirmRevertDraft' : 'authoring.confirmDeleteDraft')}
        confirmLabel={t(discard.latest_revision_id ? 'authoring.revertDraft' : 'authoring.deleteDraft')}
        busy={busy} error={actionError} returnFocus={discardFocus} onConfirm={() => void handleDiscardDraft(discard)}
        onClose={() => setDiscard(undefined)} />}
      <Dialog open={showCreateModal} title={t('authoring.quickCreateTitle')} busy={busy}
        onClose={() => setShowCreateModal(false)}>
        <PersistentError message={actionError} />
        <div data-testid="quick-create-modal" style={{ display: 'grid', gap: 8 }}>
          <button type="button" className="btn" disabled={busy} data-testid="quick-create-problem-group"
            onClick={() => void handleQuickCreate()}>{t('problemGroup.typeBadge')}</button>
          {quickCreateCards.map(card => (
            <button key={card.key} type="button" className="btn" disabled={busy}
              data-testid={`quick-create-card-${card.key}`}
              style={{ height: 'auto', padding: '10px 12px', whiteSpace: 'normal', justifyContent: 'start', textAlign: 'left' }}
              onClick={() => void handleQuickCreate(card)}>
              <PluginTypeIcon kind={card.iconKind} size={16} />
              <span>{card.label} {card.isThirdParty && <>
                <span className="badge">{t('authoring.quickCreateThirdPartyTag')}</span>
                <small style={{ display: 'block', color: 'var(--text-muted)' }}>{card.description}</small>
              </>}</span>
            </button>
          ))}
        </div>
        <div className="ui-actions"><DialogClose type="button" className="btn" disabled={busy}>
          {t('common.cancel')}
        </DialogClose></div>
      </Dialog>
    </div>
  );
}
