import { useMemo, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { PluginListItem, ProblemSummary } from '../../types/api';
import { getQuestionTypeFromPluginId } from '../../utils/codingAuthoring';

export interface GroupLibraryPickerDrawerProps {
  open: boolean;
  problems: ProblemSummary[];
  plugins: PluginListItem[];
  onClose: () => void;
  onAdd: (selected: ProblemSummary[], defaultPoints: number) => void;
}

export function GroupLibraryPickerDrawer({
  open,
  problems,
  plugins,
  onClose,
  onAdd,
}: GroupLibraryPickerDrawerProps) {
  const { t } = useLocale();
  const [search, setSearch] = useState('');
  const [pluginFilter, setPluginFilter] = useState('');
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [defaultPoints, setDefaultPoints] = useState<string>('10');

  // Strictly exclude Problem Groups (no nesting) and unpublished drafts.
  const eligibleAtomicProblems = useMemo(
    () =>
      problems.filter(
        (p) => p.problem_kind !== 'group' && Boolean(p.latest_revision_id),
      ),
    [problems],
  );

  const availablePlugins = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of eligibleAtomicProblems) {
      if (!p.plugin_id) continue;
      if (!map.has(p.plugin_id)) {
        const found = plugins.find((pl) => pl.plugin_id === p.plugin_id);
        map.set(p.plugin_id, found?.manifest?.display_name || p.plugin_id);
      }
    }
    return Array.from(map.entries()).sort((a, b) => a[0].localeCompare(b[0]));
  }, [eligibleAtomicProblems, plugins]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return eligibleAtomicProblems.filter((p) => {
      if (pluginFilter && p.plugin_id !== pluginFilter) return false;
      if (!q) return true;
      return (
        (p.title || '').toLowerCase().includes(q) ||
        (p.slug || '').toLowerCase().includes(q) ||
        p.id.toLowerCase().includes(q)
      );
    });
  }, [eligibleAtomicProblems, pluginFilter, search]);

  if (!open) return null;

  function toggleSelection(id: string) {
    setSelectedIds((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id],
    );
  }

  function formatPluginLabel(pluginId: string): string {
    const qType = getQuestionTypeFromPluginId(pluginId);
    if (qType === 'oi_coding') return t('authoring.typeOiCoding');
    if (qType === 'objective') return t('authoring.typeObjective');
    if (qType === 'short_answer') return t('authoring.typeShortAnswer');
    const found = plugins.find((pl) => pl.plugin_id === pluginId);
    return found?.manifest?.display_name || pluginId;
  }

  function handleConfirm() {
    const parsedPoints = Number(defaultPoints);
    const safePoints = Number.isFinite(parsedPoints) && parsedPoints > 0 ? parsedPoints : 10;
    const chosen = eligibleAtomicProblems.filter((p) => selectedIds.includes(p.id));
    if (chosen.length === 0) return;
    onAdd(chosen, safePoints);
    setSelectedIds([]);
    onClose();
  }

  return (
    <div
      data-testid="group-library-picker-drawer"
      style={{
        position: 'fixed',
        inset: 0,
        background: 'rgba(0,0,0,0.45)',
        display: 'flex',
        justifyContent: 'flex-end',
        zIndex: 1000,
      }}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        className="card"
        style={{
          width: 'min(560px, 96vw)',
          height: '100%',
          borderRadius: 0,
          display: 'flex',
          flexDirection: 'column',
          overflow: 'hidden',
        }}
      >
        <div
          className="card-pad"
          style={{
            borderBottom: '1px solid var(--border)',
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'flex-start',
            gap: '12px',
          }}
        >
          <div>
            <h2 style={{ margin: '0 0 4px', fontSize: '17px', fontWeight: 700 }}>
              {t('problemGroup.pickerTitle')}
            </h2>
            <p style={{ margin: 0, fontSize: '12.5px', color: 'var(--text-muted)' }}>
              {t('problemGroup.pickerSubtitle')}
            </p>
          </div>
          <button type="button" className="btn btn-xs" onClick={onClose}>
            {t('authoring.cancel')}
          </button>
        </div>

        <div
          className="card-pad"
          style={{
            borderBottom: '1px solid var(--border)',
            display: 'flex',
            gap: '8px',
            flexWrap: 'wrap',
            alignItems: 'center',
          }}
        >
          <input
            type="search"
            className="input"
            style={{ flex: '1 1 200px' }}
            placeholder={t('problemGroup.pickerSearchPlaceholder')}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            data-testid="picker-search-input"
          />
          <select
            className="input"
            style={{ width: 'auto', minWidth: '150px' }}
            value={pluginFilter}
            onChange={(e) => setPluginFilter(e.target.value)}
            data-testid="picker-plugin-filter"
          >
            <option value="">{t('authoring.allTypes')}</option>
            {availablePlugins.map(([pid, label]) => (
              <option key={pid} value={pid}>
                {label}
              </option>
            ))}
          </select>
        </div>

        <div style={{ flex: 1, overflowY: 'auto', padding: '12px 16px' }}>
          {filtered.length === 0 ? (
            <div style={{ color: 'var(--text-muted)', fontSize: '13.5px', padding: '20px 0' }}>
              {t('problemGroup.pickerEmpty')}
            </div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
              {filtered.map((p) => {
                const checked = selectedIds.includes(p.id);
                return (
                  <label
                    key={p.id}
                    data-testid={`picker-item-${p.id}`}
                    style={{
                      display: 'flex',
                      alignItems: 'flex-start',
                      gap: '10px',
                      padding: '10px 12px',
                      borderRadius: '8px',
                      border: `1px solid ${checked ? 'var(--accent)' : 'var(--border)'}`,
                      background: checked ? 'var(--bg-muted, rgba(59,130,246,0.06))' : 'var(--bg-card)',
                      cursor: 'pointer',
                    }}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={() => toggleSelection(p.id)}
                      style={{ marginTop: '3px' }}
                    />
                    <div style={{ flex: 1, minWidth: 0 }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                        <span className="mono" style={{ fontWeight: 600, fontSize: '12.5px' }}>
                          {p.slug || '-'}
                        </span>
                        <span style={{ fontWeight: 600, fontSize: '14px' }}>{p.title}</span>
                      </div>
                      <div style={{ display: 'flex', gap: '6px', marginTop: '4px', flexWrap: 'wrap' }}>
                        <span className="badge">{formatPluginLabel(p.plugin_id)}</span>
                        <span className={`badge ${p.visibility === 'public' ? 'badge-ok' : ''}`}>
                          {p.visibility === 'public'
                            ? t('problems.visibilityPublic')
                            : t('problems.visibilityPrivate')}
                        </span>
                        {p.latest_revision && (
                          <span className="badge">
                            v{p.latest_revision.revision_no}
                          </span>
                        )}
                      </div>
                    </div>
                  </label>
                );
              })}
            </div>
          )}
        </div>

        <div
          className="card-pad"
          style={{
            borderTop: '1px solid var(--border)',
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            gap: '12px',
            flexWrap: 'wrap',
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <label style={{ fontSize: '12.5px', color: 'var(--text-muted)' }}>
              {t('problemGroup.defaultPointsLabel')}
            </label>
            <input
              type="number"
              min="0.5"
              step="0.5"
              className="input"
              style={{ width: '80px' }}
              value={defaultPoints}
              onChange={(e) => setDefaultPoints(e.target.value)}
              data-testid="picker-default-points"
            />
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
            <span style={{ fontSize: '13px', color: 'var(--text-muted)' }}>
              {t('problemGroup.pickerSelectedCount', { count: String(selectedIds.length) })}
            </span>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={selectedIds.length === 0}
              onClick={handleConfirm}
              data-testid="picker-confirm-btn"
            >
              {t('problemGroup.pickerAddSelected')}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
