import { useRef, useState, type FormEvent } from 'react';
import { adminApi } from '../../api/admin';
import { ApiError } from '../../api/client';
import { ResourceRow } from '../../components/common/ResourceRow';
import { Dialog, DialogClose, Sheet } from '../../components/ui/Dialog';
import { PersistentError } from '../../components/ui/Feedback';
import { useLocale } from '../../contexts/LocaleContext';
import type { AdminPluginView, UISlotsConfig } from '../../types/api';
import { formatBytes } from '../../utils/format';
import { useAdminActions } from './AdminActions';
import { useAdminQuery } from './useAdminQuery';

function summarizeUISlots(slots: UISlotsConfig | undefined): Array<{ name: string; mode: string; needsWasm: boolean }> {
  if (!slots) {
    return [];
  }
  const out: Array<{ name: string; mode: string; needsWasm: boolean }> = [];
  for (const [name, spec] of Object.entries(slots)) {
    if (spec && typeof spec === 'object' && 'entry' in spec) {
      out.push({
        name,
        mode: spec.mode || 'augment',
        needsWasm: Boolean(spec.needs_wasm),
      });
    }
  }
  return out;
}

type Registration = 'archive' | 'manifest';

export function AdminPluginsPage() {
  const { t } = useLocale();
  const { confirm, notify, feedback } = useAdminActions();
  const { data, loading, error, refresh } = useAdminQuery(adminApi.listPlugins);
  const [registration, setRegistration] = useState<Registration | null>(null);
  const [detail, setDetail] = useState<AdminPluginView | null>(null);
  const refreshButton = useRef<HTMLButtonElement>(null);

  function update(plugin: AdminPluginView, uninstall: boolean) {
    if (loading) return;
    const { plugin_id: pluginId, version, enabled } = plugin;
    const label = uninstall ? t('admin.plugins.uninstallButton')
      : enabled ? t('admin.plugins.disableButton') : t('admin.plugins.enableButton');
    const key = pluginId + '@' + version;
    confirm({
      title: label + ' · ' + key,
      description: uninstall ? t('admin.plugins.uninstallWarning') : t('admin.plugins.toggleWarning'),
      confirmLabel: uninstall ? t('admin.plugins.confirmUninstall') : label,
      returnFocus: uninstall ? refreshButton : undefined,
      async run() {
        if (uninstall) await adminApi.uninstallPlugin(pluginId, version);
        else await adminApi.setPluginEnabled(pluginId, version, !enabled);
        refresh();
        return uninstall ? t('admin.plugins.uninstallSuccess', { pluginId, version })
          : t('admin.plugins.updated', { plugin: key });
      },
    });
  }

  return <section className="card" data-testid="admin-plugins-section" aria-busy={loading}>
    {feedback}
    <div className="card-head">
      <button className="btn btn-xs" ref={refreshButton} onClick={refresh}>{t('admin.plugins.refresh')}</button>
      <div className="admin-controls">
        <button className="btn btn-sm" onClick={() => setRegistration('manifest')}>{t('admin.plugins.jsonFallbackToggle')}</button>
        <button className="btn btn-sm btn-primary" onClick={() => setRegistration('archive')}>{t('admin.plugins.uploadTitle')}</button>
      </div>
    </div>
    {registration && <RegisterPlugin mode={registration} onClose={() => setRegistration(null)} onSuccess={message => {
      setRegistration(null);
      notify(message);
      refresh();
    }} />}
    {detail && <Sheet open title={detail.plugin_id + '@' + detail.version} onClose={() => setDetail(null)}>
      <strong>{t('admin.plugins.jsonManifestLabel')}</strong>
      <pre className="admin-json mono">{JSON.stringify(detail.manifest, null, 2)}</pre>
      <DialogClose className="btn">{t('common.dismiss')}</DialogClose>
    </Sheet>}
    <PersistentError message={error} onRetry={refresh} />
    {loading && !data && <div className="card-pad">{t('common.loading')}</div>}
    {data && (!data.plugins?.length ? <div className="card-pad admin-muted">{t('admin.plugins.empty')}</div> : (
      <div className="admin-scroll">
      <table className="tbl">
        <thead>
          <tr>
            <th>{t('admin.plugins.colPluginVersion')}</th>
            <th>{t('admin.plugins.colMode')}</th>
            <th>{t('admin.plugins.colApiVersion')}</th>
            <th>{t('admin.plugins.colStatus')}</th>
            <th>{t('admin.plugins.colUISlots')}</th>
            <th>{t('admin.plugins.colActions')}</th>
          </tr>
        </thead>
        <tbody>
          {data.plugins.map((pl) => {
            const key = `${pl.plugin_id}@${pl.version}`;
            const slots = summarizeUISlots(pl.manifest?.ui_slots);
            return (
              <ResourceRow key={key}>
                <td>
                  <button className="mono admin-detail" data-row-link onClick={event => {
                    event.currentTarget.focus({ preventScroll: true });
                    setDetail(pl);
                  }}>{key}</button>
                  {pl.manifest?.display_name && <div className="admin-muted">{pl.manifest.display_name}</div>}
                </td>
                <td>
                  <span className="badge mono">{pl.execution_mode}</span>
                </td>
                <td className="mono">{pl.plugin_api_version}</td>
                <td>
                  <span className={`badge ${pl.enabled ? 'badge-ok' : ''}`}>
                    {pl.enabled ? t('common.active') : t('common.inactive')}
                  </span>
                </td>
                <td>
                  {slots.length === 0 ? (
                    <span style={{ color: 'var(--text-soft)', fontSize: '13px' }}>
                      {t('admin.plugins.noSlots')}
                    </span>
                  ) : (
                    <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                      {slots.map((s) => (
                        <span key={s.name} className="badge badge-accent mono">
                          {s.name}:{s.mode}
                          {s.needsWasm ? ` (${t('admin.plugins.wasmBadge')})` : ''}
                        </span>
                      ))}
                    </div>
                  )}
                </td>
                <td>
                  <div className="admin-controls">
                    <button className="btn btn-xs" aria-disabled={loading} onClick={() => update(pl, false)}>
                      {pl.enabled ? t('admin.plugins.disableButton') : t('admin.plugins.enableButton')}
                    </button>
                    <button className="btn btn-xs" aria-disabled={loading} onClick={() => update(pl, true)}>
                      {t('admin.plugins.uninstallButton')}
                    </button>
                  </div>
                </td>
              </ResourceRow>
            );
          })}</tbody>
        </table>
      </div>
    ))}
  </section>;
}

function RegisterPlugin({ mode, onClose, onSuccess }: {
  mode: Registration;
  onClose: () => void;
  onSuccess: (message: string) => void;
}) {
  const { t } = useLocale();
  const archive = mode === 'archive';
  const [file, setFile] = useState<File | null>(null);
  const [text, setText] = useState('');
  const [enabled, setEnabled] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function submit(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      if (file) {
        const result = await adminApi.uploadPluginPackage(file, enabled);
        onSuccess(t('admin.plugins.uploadSuccess', {
          pluginId: result.plugin.plugin_id, version: result.plugin.version,
          count: result.asset_count, size: formatBytes(result.total_asset_bytes),
        }));
      } else {
        const manifest = JSON.parse(text);
        if (!manifest || typeof manifest !== 'object' || Array.isArray(manifest)) {
          setError(t('admin.plugins.jsonParseError'));
          return;
        }
        const { plugin } = await adminApi.registerPluginManifest(manifest, enabled);
        onSuccess(t('admin.plugins.registered', { plugin: plugin.plugin_id + '@' + plugin.version }));
      }
    } catch (err) {
      const message = err instanceof ApiError ? '[' + err.code + '] ' + err.message
        : err instanceof SyntaxError ? t('admin.plugins.jsonParseError')
        : err instanceof Error ? err.message : t('common.unknownError');
      setError(archive ? t('admin.plugins.uploadSecurityErrorPrefix') + message : message);
    } finally {
      setBusy(false);
    }
  }

  const title = archive ? t('admin.plugins.uploadTitle') : t('admin.plugins.registerJsonButton');
  return <Dialog open title={title} dirty={!!file || !!text || !enabled} busy={busy} onClose={onClose}>
    <form className="admin-form" onSubmit={submit}>
      {archive ? <label>{t('admin.plugins.chooseFile')} · {t('admin.plugins.uploadHint')}
        <input type="file" accept=".tar.gz,.tgz,.zip" data-testid="plugin-package-input" disabled={busy}
          aria-describedby={error ? 'registration-error' : undefined}
          onChange={e => { setFile(e.target.files?.[0] ?? null); setError(null); }} />
      </label> : <label>{t('admin.plugins.jsonManifestLabel')}
        <textarea className="input mono" value={text} rows={10} disabled={busy} spellCheck={false}
          aria-describedby={error ? 'registration-error' : undefined}
          placeholder={t('admin.plugins.jsonManifestPlaceholder')}
          onChange={e => { setText(e.target.value); setError(null); }} />
      </label>}
      <label>
        <input type="checkbox" checked={enabled} disabled={busy} onChange={e => setEnabled(e.target.checked)} />
        {t('admin.plugins.enableAfterUpload')}
      </label>
      <PersistentError id="registration-error" message={error} />
      <div className="ui-actions">
        <DialogClose className="btn" disabled={busy}>{t('common.cancel')}</DialogClose>
        <button type="submit" className="btn btn-primary" disabled={busy || (archive ? !file : !text.trim())}>
          {archive ? busy ? t('admin.plugins.uploading') : t('admin.plugins.uploadButton')
            : busy ? t('admin.plugins.registeringJson') : t('admin.plugins.registerJsonButton')}
        </button>
      </div>
    </form>
  </Dialog>;
}
