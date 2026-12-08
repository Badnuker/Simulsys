import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { adminApi } from '../../api/admin';
import { useLocale } from '../../contexts/LocaleContext';
import type { JudgeNodeView, OpsStatusSummary } from '../../types/api';
import { formatBytes, formatDateTime } from '../../utils/format';

const POLL_INTERVAL_MS = 5000;

function formatDurationSeconds(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) {
    return '0s';
  }
  if (seconds < 60) {
    return `${seconds.toFixed(1)}s`;
  }
  const mins = Math.floor(seconds / 60);
  const rem = Math.round(seconds % 60);
  return `${mins}m ${rem}s`;
}

function formatPercent(ratio: number | undefined): string {
  if (ratio === undefined || !Number.isFinite(ratio)) {
    return '-';
  }
  const pct = ratio <= 1 ? ratio * 100 : ratio;
  return `${pct.toFixed(1)}%`;
}

export function AdminOpsPage() {
  const { locale, t } = useLocale();
  const [ops, setOps] = useState<OpsStatusSummary | null>(null);
  const [nodes, setNodes] = useState<JudgeNodeView[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [paused, setPaused] = useState(false);
  const [lastUpdatedAt, setLastUpdatedAt] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const fetchSnapshot = useCallback(
    async (isManual = false) => {
      if (isManual) {
        setRefreshing(true);
      }
      try {
        const [opsRes, nodesRes] = await Promise.all([
          adminApi.getOpsStatus(),
          adminApi.listNodes(),
        ]);
        setOps(opsRes);
        setNodes(nodesRes.nodes ?? []);
        setLastUpdatedAt(new Date().toISOString());
        setError(null);
      } catch (err) {
        setError(err instanceof Error ? err.message : t('common.unknownError'));
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [t],
  );

  useEffect(() => {
    void fetchSnapshot(false);
  }, [fetchSnapshot]);

  useEffect(() => {
    if (paused) {
      return;
    }
    const timer = window.setInterval(() => {
      void fetchSnapshot(false);
    }, POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [fetchSnapshot, paused]);

  const rf = ops?.red_flags;
  const flagUnmatchable = (rf?.unmatchable_work_units ?? 0) > 0;
  const flagDiskRedline = (rf?.disk_redline_nodes?.length ?? 0) > 0;
  const flagOpenCircuit = (rf?.open_circuit_plugins?.length ?? 0) > 0;
  const flagSidecarOrOffline =
    (rf?.sidecar_unhealthy_nodes?.length ?? 0) > 0 || (rf?.offline_active_nodes?.length ?? 0) > 0;
  const flagStorageOrGC = Boolean(rf?.blob_gc_failing || rf?.panel_storage_low_space);

  const activeFlagCount = [
    flagUnmatchable,
    flagDiskRedline,
    flagOpenCircuit,
    flagSidecarOrOffline,
    flagStorageOrGC,
  ].filter(Boolean).length;

  const lightweightQ = ops?.queues?.lightweight ?? { depth: 0, oldest_wait_seconds: 0 };
  const isolatedQ = ops?.queues?.isolated_single ?? { depth: 0, oldest_wait_seconds: 0 };
  const heavyQ = ops?.queues?.heavy_parallel ?? { depth: 0, oldest_wait_seconds: 0 };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }} data-testid="admin-ops-page">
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
            {t('admin.ops.title')}
          </h1>
          <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
            {t('admin.ops.subtitle')}
          </p>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <span
            className={`badge ${paused ? 'badge-warn' : 'badge-ok'}`}
            data-testid="ops-polling-status"
          >
            {paused ? t('admin.ops.pollingPaused') : t('admin.ops.pollingActive')}
          </span>
          {lastUpdatedAt && (
            <span className="badge mono" style={{ fontWeight: 500 }}>
              {t('admin.ops.lastUpdated')}: {formatDateTime(lastUpdatedAt, locale)}
            </span>
          )}
          <button
            type="button"
            className="btn btn-sm"
            data-testid="ops-pause-toggle"
            onClick={() => setPaused((prev) => !prev)}
          >
            {paused ? t('admin.ops.resumeAuto') : t('admin.ops.pauseAuto')}
          </button>
          <button
            type="button"
            className="btn btn-sm btn-primary"
            data-testid="ops-manual-refresh"
            onClick={() => void fetchSnapshot(true)}
            disabled={refreshing}
          >
            {t('admin.ops.manualRefresh')}
          </button>
        </div>
      </div>

      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}

      {loading && !ops ? (
        <div className="card card-pad" style={{ color: 'var(--text-muted)' }}>
          {t('common.loading')}
        </div>
      ) : (
        ops && (
          <>
            {/* 5 ADR-0010 Red Flag Alert Banners */}
            {activeFlagCount === 0 ? (
              <div className="alert alert-ok" data-testid="ops-healthy-banner">
                {t('admin.ops.healthyBanner')}
              </div>
            ) : (
              <section className="admin-red-flag-stack" aria-label="Red flag alerts">
                <div style={{ fontWeight: 700, fontSize: '14px', color: 'var(--err)' }}>
                  {t('admin.ops.redFlagCountTitle', { count: activeFlagCount })}
                </div>

                {flagUnmatchable && (
                  <div
                    className="admin-red-flag-banner"
                    role="alert"
                    data-testid="red-flag-unmatchable"
                  >
                    <div>
                      <div style={{ fontWeight: 700 }}>
                        [RF-1] {t('admin.ops.redFlagUnmatchableTitle')}
                      </div>
                      <div style={{ marginTop: '2px' }}>
                        {t('admin.ops.redFlagUnmatchableDetail', {
                          count: rf?.unmatchable_work_units ?? 0,
                        })}
                      </div>
                    </div>
                  </div>
                )}

                {flagDiskRedline && (
                  <div
                    className="admin-red-flag-banner"
                    role="alert"
                    data-testid="red-flag-disk-redline"
                  >
                    <div>
                      <div style={{ fontWeight: 700 }}>
                        [RF-2] {t('admin.ops.redFlagDiskTitle')}
                      </div>
                      <div style={{ marginTop: '2px' }}>
                        {t('admin.ops.redFlagDiskDetail', {
                          nodes: (rf?.disk_redline_nodes ?? []).join(', '),
                        })}
                      </div>
                    </div>
                  </div>
                )}

                {flagOpenCircuit && (
                  <div
                    className="admin-red-flag-banner"
                    role="alert"
                    data-testid="red-flag-open-circuit"
                  >
                    <div>
                      <div style={{ fontWeight: 700 }}>
                        [RF-3] {t('admin.ops.redFlagCircuitTitle')}
                      </div>
                      <div style={{ marginTop: '2px' }}>
                        {t('admin.ops.redFlagCircuitDetail', {
                          plugins: (rf?.open_circuit_plugins ?? []).join(', '),
                        })}
                      </div>
                    </div>
                  </div>
                )}

                {flagSidecarOrOffline && (
                  <div
                    className="admin-red-flag-banner"
                    role="alert"
                    data-testid="red-flag-sidecar-or-offline"
                  >
                    <div>
                      <div style={{ fontWeight: 700 }}>
                        [RF-4] {t('admin.ops.redFlagSidecarOfflineTitle')}
                      </div>
                      <div style={{ marginTop: '2px', display: 'flex', flexDirection: 'column', gap: '2px' }}>
                        {(rf?.sidecar_unhealthy_nodes?.length ?? 0) > 0 && (
                          <span>
                            {t('admin.ops.redFlagSidecarDetail', {
                              nodes: (rf?.sidecar_unhealthy_nodes ?? []).join(', '),
                            })}
                          </span>
                        )}
                        {(rf?.offline_active_nodes?.length ?? 0) > 0 && (
                          <span>
                            {t('admin.ops.redFlagOfflineDetail', {
                              nodes: (rf?.offline_active_nodes ?? []).join(', '),
                            })}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>
                )}

                {flagStorageOrGC && (
                  <div
                    className="admin-red-flag-banner"
                    role="alert"
                    data-testid="red-flag-storage-or-gc"
                  >
                    <div>
                      <div style={{ fontWeight: 700 }}>
                        [RF-5] {t('admin.ops.redFlagStorageGCTitle')}
                      </div>
                      <div style={{ marginTop: '2px', display: 'flex', flexDirection: 'column', gap: '2px' }}>
                        {rf?.blob_gc_failing && (
                          <span>
                            {t('admin.ops.redFlagGCFailDetail', {
                              count: ops.blob_gc.consecutive_failures,
                              outcome: ops.blob_gc.last_outcome || 'failed',
                            })}
                          </span>
                        )}
                        {rf?.panel_storage_low_space && (
                          <span>
                            {t('admin.ops.redFlagStorageLowDetail', {
                              free: formatBytes(ops.storage_free_bytes),
                              percent: ops.storage_free_percent.toFixed(1),
                            })}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>
                )}
              </section>
            )}

            {/* Cluster Summary KPIs */}
            <section className="admin-kpi-grid">
              <div className="card card-pad">
                <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                  {t('admin.ops.kpiOnlineNodes')}
                </div>
                <div className="mono" style={{ fontSize: '24px', fontWeight: 700, color: 'var(--ok)' }}>
                  {ops.online_nodes}
                </div>
              </div>
              <div className="card card-pad">
                <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                  {t('admin.ops.kpiDrainingNodes')}
                </div>
                <div className="mono" style={{ fontSize: '24px', fontWeight: 700, color: 'var(--warn)' }}>
                  {ops.draining_nodes}
                </div>
              </div>
              <div className="card card-pad">
                <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                  {t('admin.ops.kpiOfflineNodes')}
                </div>
                <div
                  className="mono"
                  style={{
                    fontSize: '24px',
                    fontWeight: 700,
                    color: ops.offline_nodes > 0 ? 'var(--err)' : 'var(--text)',
                  }}
                >
                  {ops.offline_nodes}
                </div>
              </div>
              <div className="card card-pad">
                <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                  {t('admin.ops.kpiRevokedNodes')}
                </div>
                <div className="mono" style={{ fontSize: '24px', fontWeight: 700 }}>
                  {ops.revoked_nodes}
                </div>
              </div>
              <div className="card card-pad">
                <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                  {t('admin.ops.kpiPanelStorage')}
                </div>
                <div className="mono" style={{ fontSize: '18px', fontWeight: 700, marginTop: '4px' }}>
                  {formatBytes(ops.storage_free_bytes)}
                </div>
                <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                  {ops.storage_free_percent.toFixed(1)}%
                </div>
              </div>
              <div className="card card-pad">
                <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                  {t('admin.ops.kpiBlobGC')}
                </div>
                <div className="mono" style={{ fontSize: '16px', fontWeight: 700, marginTop: '4px' }}>
                  {ops.blob_gc.last_outcome || 'never'}
                </div>
                <div style={{ fontSize: '12px', color: ops.blob_gc.consecutive_failures >= 2 ? 'var(--err)' : 'var(--text-soft)' }}>
                  {t('admin.ops.gcConsecutiveFailures', { count: ops.blob_gc.consecutive_failures })}
                </div>
              </div>
            </section>

            {/* 3 Execution Class Cards */}
            <section>
              <h2 style={{ margin: '0 0 10px', fontSize: '16px', fontWeight: 700 }}>
                {t('admin.ops.queuesTitle')}
              </h2>
              <div className="admin-queue-grid">
                <div className="card card-pad" data-testid="queue-card-lightweight">
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '10px' }}>
                    <strong>{t('admin.ops.classLightweight')}</strong>
                    <span className="badge mono">lightweight</span>
                  </div>
                  <div className="admin-meta-grid">
                    <div>
                      <div style={{ color: 'var(--text-soft)' }}>{t('admin.ops.queueDepth')}</div>
                      <div className="mono" style={{ fontSize: '20px', fontWeight: 700 }}>
                        {lightweightQ.depth}
                      </div>
                    </div>
                    <div>
                      <div style={{ color: 'var(--text-soft)' }}>{t('admin.ops.oldestWait')}</div>
                      <div className="mono" style={{ fontSize: '20px', fontWeight: 700 }}>
                        {formatDurationSeconds(lightweightQ.oldest_wait_seconds)}
                      </div>
                    </div>
                  </div>
                  <div style={{ marginTop: '10px', paddingTop: '10px', borderTop: '1px solid var(--border)', fontSize: '13px' }}>
                    {t('admin.ops.availableCredits')} / {t('admin.ops.totalCapacity')}:{' '}
                    <strong className="mono">
                      {ops.available_credits.lightweight_slots} / {ops.total_capacity.lightweight_slots}{' '}
                      {t('admin.ops.slotsUnit')}
                    </strong>
                  </div>
                </div>

                <div className="card card-pad" data-testid="queue-card-isolated_single">
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '10px' }}>
                    <strong>{t('admin.ops.classIsolatedSingle')}</strong>
                    <span className="badge mono">isolated_single</span>
                  </div>
                  <div className="admin-meta-grid">
                    <div>
                      <div style={{ color: 'var(--text-soft)' }}>{t('admin.ops.queueDepth')}</div>
                      <div className="mono" style={{ fontSize: '20px', fontWeight: 700 }}>
                        {isolatedQ.depth}
                      </div>
                    </div>
                    <div>
                      <div style={{ color: 'var(--text-soft)' }}>{t('admin.ops.oldestWait')}</div>
                      <div className="mono" style={{ fontSize: '20px', fontWeight: 700 }}>
                        {formatDurationSeconds(isolatedQ.oldest_wait_seconds)}
                      </div>
                    </div>
                  </div>
                  <div style={{ marginTop: '10px', paddingTop: '10px', borderTop: '1px solid var(--border)', fontSize: '13px' }}>
                    <div>
                      {t('admin.ops.availableCredits')} / {t('admin.ops.totalCapacity')}:{' '}
                      <strong className="mono">
                        {ops.available_credits.isolated_single_slots} / {ops.total_capacity.isolated_single_slots}{' '}
                        {t('admin.ops.slotsUnit')}
                      </strong>
                    </div>
                    <div className="mono" style={{ color: 'var(--text-soft)', fontSize: '12px' }}>
                      {ops.available_credits.isolated_single_memory_mb} / {ops.total_capacity.isolated_single_memory_mb}{' '}
                      {t('admin.ops.mbUnit')}
                    </div>
                  </div>
                </div>

                <div className="card card-pad" data-testid="queue-card-heavy_parallel">
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '10px' }}>
                    <strong>{t('admin.ops.classHeavyParallel')}</strong>
                    <span className="badge mono">heavy_parallel</span>
                  </div>
                  <div className="admin-meta-grid">
                    <div>
                      <div style={{ color: 'var(--text-soft)' }}>{t('admin.ops.queueDepth')}</div>
                      <div className="mono" style={{ fontSize: '20px', fontWeight: 700 }}>
                        {heavyQ.depth}
                      </div>
                    </div>
                    <div>
                      <div style={{ color: 'var(--text-soft)' }}>{t('admin.ops.oldestWait')}</div>
                      <div className="mono" style={{ fontSize: '20px', fontWeight: 700 }}>
                        {formatDurationSeconds(heavyQ.oldest_wait_seconds)}
                      </div>
                    </div>
                  </div>
                  <div style={{ marginTop: '10px', paddingTop: '10px', borderTop: '1px solid var(--border)', fontSize: '13px' }}>
                    <div>
                      {t('admin.ops.availableCredits')} / {t('admin.ops.totalCapacity')}:{' '}
                      <strong className="mono">
                        {ops.available_credits.heavy_parallel_cpu_cores} / {ops.total_capacity.heavy_parallel_cpu_cores}{' '}
                        {t('admin.ops.coresUnit')}
                      </strong>
                    </div>
                    <div className="mono" style={{ color: 'var(--text-soft)', fontSize: '12px' }}>
                      {ops.available_credits.heavy_parallel_memory_mb} / {ops.total_capacity.heavy_parallel_memory_mb}{' '}
                      {t('admin.ops.mbUnit')}
                    </div>
                  </div>
                </div>
              </div>
            </section>

            {/* Live Judge Nodes Overview Table */}
            <section className="card">
              <div className="card-head">
                <strong>{t('admin.ops.nodesOverviewTitle')}</strong>
                <Link to="/admin/nodes" className="btn btn-xs">
                  {t('admin.ops.manageNodesLink')}
                </Link>
              </div>
              {nodes.length === 0 ? (
                <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
                  {t('admin.ops.noNodes')}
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
                      </tr>
                    </thead>
                    <tbody>
                      {nodes.map((node) => (
                        <tr key={node.id}>
                          <td>
                            <div style={{ fontWeight: 600 }}>{node.name}</div>
                            <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                              {node.id}
                            </div>
                          </td>
                          <td>
                            <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                              {node.status === 'revoked' ? (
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
                              ISO: {node.available_credits.isolated_single_slots}/{node.total_capacity.isolated_single_slots}
                            </div>
                            <div>
                              HVY: {node.available_credits.heavy_parallel_cpu_cores}/{node.total_capacity.heavy_parallel_cpu_cores}c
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
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          </>
        )
      )}
    </div>
  );
}
