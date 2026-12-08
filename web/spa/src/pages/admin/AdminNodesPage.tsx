import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { adminApi } from '../../api/admin';
import { CheckIcon, CopyIcon } from '../../components/icons/Icons';
import { useLocale } from '../../contexts/LocaleContext';
import type { EnrollmentTokenResponse, JudgeNodeView } from '../../types/api';
import { formatBytes, formatDateTime } from '../../utils/format';
import { AdminPluginsPage } from './AdminPluginsPage';

interface AdminNodesPageProps {
  initialTab?: 'nodes' | 'plugins';
}

function formatPercent(ratio: number | undefined): string {
  if (ratio === undefined || !Number.isFinite(ratio)) {
    return '-';
  }
  const pct = ratio <= 1 ? ratio * 100 : ratio;
  return `${pct.toFixed(1)}%`;
}

export function AdminNodesPage({ initialTab = 'nodes' }: AdminNodesPageProps) {
  const { locale, t } = useLocale();
  const [activeTab, setActiveTab] = useState<'nodes' | 'plugins'>(initialTab);
  const [nodes, setNodes] = useState<JudgeNodeView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  // Enrollment token state
  const [tokenNote, setTokenNote] = useState('');
  const [issuing, setIssuing] = useState(false);
  const [issuedToken, setIssuedToken] = useState<EnrollmentTokenResponse | null>(null);
  const [copiedToken, setCopiedToken] = useState(false);

  // Row actions state
  const [busyNodeId, setBusyNodeId] = useState<string | null>(null);
  const [confirmRevokeId, setConfirmRevokeId] = useState<string | null>(null);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  const loadNodes = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await adminApi.listNodes();
      setNodes(res.nodes ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    if (activeTab === 'nodes') {
      void loadNodes();
    }
  }, [activeTab, loadNodes]);

  async function handleIssueToken(e: FormEvent) {
    e.preventDefault();
    setIssuing(true);
    setError(null);
    try {
      const res = await adminApi.issueEnrollmentToken(tokenNote.trim(), 900);
      setIssuedToken(res);
      setCopiedToken(false);
      setTokenNote('');
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setIssuing(false);
    }
  }

  async function handleCopyToken() {
    if (!issuedToken?.enrollment_token || !navigator.clipboard?.writeText) {
      return;
    }
    try {
      await navigator.clipboard.writeText(issuedToken.enrollment_token);
      setCopiedToken(true);
      window.setTimeout(() => setCopiedToken(false), 1800);
    } catch {
      // Ignore clipboard failures in restricted environments.
    }
  }

  async function handleToggleDrain(node: JudgeNodeView) {
    setBusyNodeId(node.id);
    setError(null);
    try {
      await adminApi.setNodeDraining(node.id, !node.draining);
      await loadNodes();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusyNodeId(null);
    }
  }

  async function handleRevokeNode(nodeId: string) {
    setBusyNodeId(nodeId);
    setError(null);
    try {
      await adminApi.revokeNode(nodeId);
      setConfirmRevokeId(null);
      await loadNodes();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusyNodeId(null);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }} data-testid="admin-nodes-page">
      <div>
        <h1 style={{ margin: '0 0 4px', fontSize: '20px', fontWeight: 700 }}>
          {t('admin.nodes.title')}
        </h1>
        <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
          {t('admin.nodes.subtitle')}
        </p>
      </div>

      {/* Subtabs for Nodes & Plugins */}
      <div className="va-subtabs" style={{ marginBottom: 0 }}>
        <div className="va-subtab-list" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'nodes'}
            className={`va-subtab${activeTab === 'nodes' ? ' active' : ''}`}
            onClick={() => setActiveTab('nodes')}
            data-testid="admin-tab-nodes"
          >
            {t('admin.nodes.tabNodes')}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'plugins'}
            className={`va-subtab${activeTab === 'plugins' ? ' active' : ''}`}
            onClick={() => setActiveTab('plugins')}
            data-testid="admin-tab-plugins"
          >
            {t('admin.nodes.tabPlugins')}
          </button>
        </div>
      </div>

      {activeTab === 'plugins' ? (
        <AdminPluginsPage />
      ) : (
        <>
          {error && (
            <div className="alert alert-err" role="alert">
              {error}
            </div>
          )}

          {/* Enrollment Token Issuance */}
          <section className="card">
            <div className="card-head">
              <strong>{t('admin.nodes.issueTokenTitle')}</strong>
            </div>
            <form
              className="card-pad"
              onSubmit={handleIssueToken}
              style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}
            >
              <p style={{ margin: 0, fontSize: '13.5px', color: 'var(--text-muted)' }}>
                {t('admin.nodes.issueTokenHint')}
              </p>
              <div style={{ display: 'flex', gap: '10px', flexWrap: 'wrap', alignItems: 'center' }}>
                <label htmlFor="enrollment-note" style={{ fontSize: '13.5px', fontWeight: 600 }}>
                  {t('admin.nodes.tokenNoteLabel')}
                </label>
                <input
                  id="enrollment-note"
                  type="text"
                  className="input"
                  style={{ maxWidth: '340px' }}
                  value={tokenNote}
                  onChange={(e) => setTokenNote(e.target.value)}
                  placeholder={t('admin.nodes.tokenNotePlaceholder')}
                />
                <button type="submit" className="btn btn-sm btn-primary" disabled={issuing}>
                  {issuing ? t('admin.nodes.issuingToken') : t('admin.nodes.issueTokenButton')}
                </button>
              </div>

              {issuedToken && (
                <div className="alert alert-warn" data-testid="enrollment-token-banner">
                  <div style={{ display: 'flex', justifyContent: 'space-between', gap: '10px', alignItems: 'center', flexWrap: 'wrap' }}>
                    <strong>{t('admin.nodes.tokenOneTimeTitle')}</strong>
                    <button
                      type="button"
                      className="btn btn-xs"
                      onClick={() => setIssuedToken(null)}
                    >
                      {t('common.dismiss')}
                    </button>
                  </div>
                  <p style={{ margin: '6px 0', fontSize: '13px' }}>
                    {t('admin.nodes.tokenOneTimeWarning')}
                  </p>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                    <code
                      style={{
                        padding: '6px 10px',
                        borderRadius: 'var(--radius-sm)',
                        background: 'var(--surface)',
                        border: '1px solid var(--border-strong)',
                        color: 'var(--text)',
                        wordBreak: 'break-all',
                      }}
                      data-testid="enrollment-token-value"
                    >
                      {issuedToken.enrollment_token}
                    </code>
                    <button type="button" className="btn btn-xs" onClick={() => void handleCopyToken()}>
                      {copiedToken ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
                      <span>{copiedToken ? t('common.copied') : t('common.copy')}</span>
                    </button>
                    <span style={{ fontSize: '12.5px' }}>
                      {t('admin.nodes.tokenExpiresAt')}: {formatDateTime(issuedToken.expires_at, locale)}
                    </span>
                  </div>
                </div>
              )}
            </form>
          </section>

          {/* Judge Node Governance Table */}
          <section className="card">
            <div className="card-head">
              <strong>{t('admin.nodes.tabNodes')}</strong>
              <button type="button" className="btn btn-xs" onClick={() => void loadNodes()}>
                {t('admin.nodes.refresh')}
              </button>
            </div>
            {loading ? (
              <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
                {t('common.loading')}
              </div>
            ) : nodes.length === 0 ? (
              <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
                {t('admin.nodes.noNodes')}
              </div>
            ) : (
              <div style={{ overflowX: 'auto' }}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{t('admin.nodes.colNode')}</th>
                      <th>{t('admin.nodes.colStatus')}</th>
                      <th>{t('admin.nodes.colPools')}</th>
                      <th>{t('admin.nodes.colTelemetry')}</th>
                      <th>{t('admin.nodes.colSidecar')}</th>
                      <th>{t('admin.nodes.colPlugins')}</th>
                      <th>{t('admin.nodes.colActions')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {nodes.map((node) => {
                      const isRevoked = node.status === 'revoked';
                      const isBusy = busyNodeId === node.id;
                      return (
                        <tr key={node.id}>
                          <td>
                            <div style={{ fontWeight: 600 }}>{node.name}</div>
                            <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                              {node.id}
                            </div>
                          </td>
                          <td>
                            <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                              {isRevoked ? (
                                <span className="badge badge-err">{t('admin.nodes.statusRevoked')}</span>
                              ) : node.online ? (
                                <span className="badge badge-ok">{t('admin.nodes.statusOnline')}</span>
                              ) : (
                                <span className="badge badge-err">{t('admin.nodes.statusOffline')}</span>
                              )}
                              {node.draining && (
                                <span className="badge badge-warn">{t('admin.nodes.statusDraining')}</span>
                              )}
                            </div>
                          </td>
                          <td className="mono" style={{ fontSize: '12.5px' }}>
                            <div>
                              LW: {node.available_credits.lightweight_slots}/{node.total_capacity.lightweight_slots}
                            </div>
                            <div>
                              ISO: {node.available_credits.isolated_single_slots}/{node.total_capacity.isolated_single_slots} (
                              {node.available_credits.isolated_single_memory_mb}/{node.total_capacity.isolated_single_memory_mb} MiB)
                            </div>
                            <div>
                              HVY: {node.available_credits.heavy_parallel_cpu_cores}/{node.total_capacity.heavy_parallel_cpu_cores}c (
                              {node.available_credits.heavy_parallel_memory_mb}/{node.total_capacity.heavy_parallel_memory_mb} MiB)
                            </div>
                          </td>
                          <td className="mono" style={{ fontSize: '12.5px' }}>
                            {node.telemetry ? (
                              <>
                                <div>
                                  CPU {formatPercent(node.telemetry.cpu_utilization)} · MEM{' '}
                                  {formatPercent(node.telemetry.memory_utilization)}
                                </div>
                                <div>
                                  DISK {formatBytes(node.telemetry.free_disk_bytes)} ({node.telemetry.disk_watermark || 'ok'})
                                  {node.telemetry.disk_redline && (
                                    <span className="badge badge-err" style={{ marginLeft: '6px' }}>
                                      {t('admin.nodes.diskRedlineBadge')}
                                    </span>
                                  )}
                                </div>
                              </>
                            ) : (
                              '-'
                            )}
                          </td>
                          <td>
                            {node.telemetry ? (
                              <span
                                className={`badge ${node.telemetry.sidecar_healthy ? 'badge-ok' : 'badge-err'}`}
                              >
                                {node.telemetry.sidecar_healthy
                                  ? t('admin.nodes.sidecarHealthy')
                                  : t('admin.nodes.sidecarUnhealthy')}
                              </span>
                            ) : (
                              <span className="badge">{t('admin.nodes.sidecarUnknown')}</span>
                            )}
                          </td>
                          <td>
                            {node.plugins.length === 0 ? (
                              <span style={{ color: 'var(--text-soft)' }}>{t('common.none')}</span>
                            ) : (
                              <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                                {node.plugins.map((pl) => {
                                  const state = (pl.circuit_state || 'closed').toLowerCase();
                                  const cls =
                                    state === 'open'
                                      ? 'badge badge-err'
                                      : state === 'half_open'
                                        ? 'badge badge-warn'
                                        : 'badge badge-ok';
                                  return (
                                    <span key={`${pl.plugin_id}@${pl.version}`} className={cls}>
                                      <span className="mono">
                                        {pl.plugin_id}@{pl.version}
                                      </span>
                                      <span>
                                        {state === 'open'
                                          ? t('admin.nodes.circuitOpen')
                                          : state === 'half_open'
                                            ? t('admin.nodes.circuitHalfOpen')
                                            : t('admin.nodes.circuitClosed')}
                                      </span>
                                    </span>
                                  );
                                })}
                              </div>
                            )}
                          </td>
                          <td>
                            {isRevoked ? (
                              <span style={{ color: 'var(--text-soft)', fontSize: '12.5px' }}>-</span>
                            ) : (
                              <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                                <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                                  <button
                                    type="button"
                                    className="btn btn-xs"
                                    disabled={isBusy}
                                    onClick={() => void handleToggleDrain(node)}
                                  >
                                    {node.draining
                                      ? t('admin.nodes.disableDrain')
                                      : t('admin.nodes.enableDrain')}
                                  </button>
                                  {confirmRevokeId === node.id ? (
                                    <>
                                      <button
                                        type="button"
                                        className="btn btn-xs btn-danger"
                                        disabled={isBusy}
                                        onClick={() => void handleRevokeNode(node.id)}
                                      >
                                        {t('admin.nodes.confirmRevoke')}
                                      </button>
                                      <button
                                        type="button"
                                        className="btn btn-xs"
                                        disabled={isBusy}
                                        onClick={() => setConfirmRevokeId(null)}
                                      >
                                        {t('common.cancel')}
                                      </button>
                                    </>
                                  ) : (
                                    <button
                                      type="button"
                                      className="btn btn-xs btn-danger"
                                      disabled={isBusy}
                                      onClick={() => setConfirmRevokeId(node.id)}
                                    >
                                      {t('admin.nodes.revokeNode')}
                                    </button>
                                  )}
                                </div>
                                {confirmRevokeId === node.id && (
                                  <span style={{ fontSize: '12px', color: 'var(--err)' }}>
                                    {t('admin.nodes.revokeWarning')}
                                  </span>
                                )}
                              </div>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </>
      )}
    </div>
  );
}
