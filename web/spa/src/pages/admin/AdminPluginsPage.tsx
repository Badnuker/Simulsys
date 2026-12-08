import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { adminApi } from '../../api/admin';
import { ApiError } from '../../api/client';
import { useLocale } from '../../contexts/LocaleContext';
import type { AdminPluginView, UISlotsConfig } from '../../types/api';
import { formatBytes } from '../../utils/format';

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

export function AdminPluginsPage() {
  const { t } = useLocale();
  const [plugins, setPlugins] = useState<AdminPluginView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [successMsg, setSuccessMsg] = useState<string | null>(null);

  // Archive upload state
  const [selectedFile, setSelectedFile] = useState<File | null>(null);
  const [uploadEnabled, setUploadEnabled] = useState(true);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<string | null>(null);

  // JSON manifest fallback state
  const [showJsonFallback, setShowJsonFallback] = useState(false);
  const [manifestJson, setManifestJson] = useState('');
  const [jsonEnabled, setJsonEnabled] = useState(true);
  const [registeringJson, setRegisteringJson] = useState(false);
  const [jsonError, setJsonError] = useState<string | null>(null);

  // Row action state
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [confirmUninstallKey, setConfirmUninstallKey] = useState<string | null>(null);

  const loadPlugins = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await adminApi.listPlugins(false);
      setPlugins(res.plugins ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadPlugins();
  }, [loadPlugins]);

  async function handleUploadPackage(e: FormEvent) {
    e.preventDefault();
    if (!selectedFile) {
      return;
    }
    setUploading(true);
    setUploadError(null);
    setSuccessMsg(null);
    try {
      const res = await adminApi.uploadPluginPackage(selectedFile, uploadEnabled);
      setSuccessMsg(
        t('admin.plugins.uploadSuccess', {
          pluginId: res.plugin.plugin_id,
          version: res.plugin.version,
          count: res.asset_count,
          size: formatBytes(res.total_asset_bytes),
        }),
      );
      setSelectedFile(null);
      await loadPlugins();
    } catch (err) {
      if (err instanceof ApiError) {
        setUploadError(`${t('admin.plugins.uploadSecurityErrorPrefix')}[${err.code}] ${err.message}`);
      } else {
        setUploadError(
          `${t('admin.plugins.uploadSecurityErrorPrefix')}${err instanceof Error ? err.message : t('common.unknownError')}`,
        );
      }
    } finally {
      setUploading(false);
    }
  }

  async function handleRegisterJson(e: FormEvent) {
    e.preventDefault();
    setJsonError(null);
    setSuccessMsg(null);
    let parsed: Record<string, unknown>;
    try {
      parsed = JSON.parse(manifestJson) as Record<string, unknown>;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new Error('not object');
      }
    } catch {
      setJsonError(t('admin.plugins.jsonParseError'));
      return;
    }
    setRegisteringJson(true);
    try {
      const res = await adminApi.registerPluginManifest(parsed, jsonEnabled);
      setSuccessMsg(
        t('admin.plugins.uploadSuccess', {
          pluginId: res.plugin.plugin_id,
          version: res.plugin.version,
          count: 0,
          size: '0 B',
        }),
      );
      setManifestJson('');
      await loadPlugins();
    } catch (err) {
      setJsonError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setRegisteringJson(false);
    }
  }

  async function handleToggleEnabled(plugin: AdminPluginView) {
    const key = `${plugin.plugin_id}@${plugin.version}`;
    setBusyKey(key);
    setError(null);
    setSuccessMsg(null);
    try {
      await adminApi.setPluginEnabled(plugin.plugin_id, plugin.version, !plugin.enabled);
      await loadPlugins();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusyKey(null);
    }
  }

  async function handleUninstall(plugin: AdminPluginView) {
    const key = `${plugin.plugin_id}@${plugin.version}`;
    setBusyKey(key);
    setError(null);
    setSuccessMsg(null);
    try {
      await adminApi.uninstallPlugin(plugin.plugin_id, plugin.version);
      setConfirmUninstallKey(null);
      setSuccessMsg(
        t('admin.plugins.uninstallSuccess', {
          pluginId: plugin.plugin_id,
          version: plugin.version,
        }),
      );
      await loadPlugins();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusyKey(null);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }} data-testid="admin-plugins-section">
      {successMsg && (
        <div className="alert alert-ok" role="status">
          {successMsg}
        </div>
      )}
      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}

      {/* Upload Plugin Package (.tar.gz / .zip) */}
      <section className="card">
        <div className="card-head">
          <strong>{t('admin.plugins.uploadTitle')}</strong>
          <button
            type="button"
            className="btn btn-xs"
            onClick={() => setShowJsonFallback((prev) => !prev)}
          >
            {t('admin.plugins.jsonFallbackToggle')}
          </button>
        </div>
        <form className="card-pad" onSubmit={handleUploadPackage} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <p style={{ margin: 0, fontSize: '13.5px', color: 'var(--text-muted)' }}>
            {t('admin.plugins.uploadHint')}
          </p>
          {uploadError && (
            <div className="alert alert-err" role="alert" data-testid="plugin-upload-error">
              {uploadError}
            </div>
          )}
          <div style={{ display: 'flex', alignItems: 'center', gap: '12px', flexWrap: 'wrap' }}>
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', fontSize: '13.5px' }}>
              <span>{t('admin.plugins.chooseFile')}</span>
              <input
                type="file"
                accept=".tar.gz,.tgz,.zip"
                onChange={(e) => setSelectedFile(e.target.files?.[0] ?? null)}
                data-testid="plugin-package-input"
              />
            </label>
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13.5px' }}>
              <input
                type="checkbox"
                checked={uploadEnabled}
                onChange={(e) => setUploadEnabled(e.target.checked)}
              />
              <span>{t('admin.plugins.enableAfterUpload')}</span>
            </label>
            <button
              type="submit"
              className="btn btn-sm btn-primary"
              disabled={!selectedFile || uploading}
            >
              {uploading ? t('admin.plugins.uploading') : t('admin.plugins.uploadButton')}
            </button>
          </div>
        </form>

        {showJsonFallback && (
          <form
            onSubmit={handleRegisterJson}
            style={{
              padding: '16px 20px',
              borderTop: '1px solid var(--border)',
              background: 'var(--surface-subtle)',
              display: 'flex',
              flexDirection: 'column',
              gap: '10px',
            }}
          >
            <label htmlFor="plugin-manifest-json" style={{ fontSize: '13.5px', fontWeight: 600 }}>
              {t('admin.plugins.jsonManifestLabel')}
            </label>
            {jsonError && (
              <div className="alert alert-err" role="alert">
                {jsonError}
              </div>
            )}
            <textarea
              id="plugin-manifest-json"
              className="input mono"
              rows={6}
              value={manifestJson}
              onChange={(e) => setManifestJson(e.target.value)}
              placeholder={t('admin.plugins.jsonManifestPlaceholder')}
            />
            <div style={{ display: 'flex', alignItems: 'center', gap: '12px', flexWrap: 'wrap' }}>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13.5px' }}>
                <input
                  type="checkbox"
                  checked={jsonEnabled}
                  onChange={(e) => setJsonEnabled(e.target.checked)}
                />
                <span>{t('admin.plugins.enableAfterUpload')}</span>
              </label>
              <button
                type="submit"
                className="btn btn-sm btn-primary"
                disabled={!manifestJson.trim() || registeringJson}
              >
                {registeringJson
                  ? t('admin.plugins.registeringJson')
                  : t('admin.plugins.registerJsonButton')}
              </button>
            </div>
          </form>
        )}
      </section>

      {/* Registered Plugins Table */}
      <section className="card">
        <div className="card-head">
          <strong>{t('admin.plugins.listTitle')}</strong>
          <button type="button" className="btn btn-xs" onClick={() => void loadPlugins()}>
            {t('admin.plugins.refresh')}
          </button>
        </div>
        {loading ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : plugins.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
            {t('admin.plugins.empty')}
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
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
                {plugins.map((pl) => {
                  const key = `${pl.plugin_id}@${pl.version}`;
                  const slots = summarizeUISlots(pl.manifest?.ui_slots);
                  const isBusy = busyKey === key;
                  return (
                    <tr key={key}>
                      <td>
                        <div className="mono" style={{ fontWeight: 600 }}>
                          {pl.plugin_id}@{pl.version}
                        </div>
                        {pl.manifest?.display_name && (
                          <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                            {pl.manifest.display_name}
                          </div>
                        )}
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
                        <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap', alignItems: 'center' }}>
                          <button
                            type="button"
                            className="btn btn-xs"
                            disabled={isBusy}
                            onClick={() => void handleToggleEnabled(pl)}
                          >
                            {pl.enabled
                              ? t('admin.plugins.disableButton')
                              : t('admin.plugins.enableButton')}
                          </button>
                          {confirmUninstallKey === key ? (
                            <>
                              <button
                                type="button"
                                className="btn btn-xs btn-danger"
                                disabled={isBusy}
                                onClick={() => void handleUninstall(pl)}
                              >
                                {t('admin.plugins.confirmUninstall')}
                              </button>
                              <button
                                type="button"
                                className="btn btn-xs"
                                disabled={isBusy}
                                onClick={() => setConfirmUninstallKey(null)}
                              >
                                {t('common.cancel')}
                              </button>
                            </>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-xs btn-danger"
                              disabled={isBusy}
                              onClick={() => setConfirmUninstallKey(key)}
                            >
                              {t('admin.plugins.uninstallButton')}
                            </button>
                          )}
                        </div>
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
