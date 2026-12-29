import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { adminApi } from '../../api/admin';
import { PersistentError } from '../../components/ui/Feedback';
import { useLocale } from '../../contexts/LocaleContext';
import type { OpsStatusSummary } from '../../types/api';
import { formatBytes, formatDateTime } from '../../utils/format';
import { NodeTable } from './NodeTable';
import { useAdminQuery } from './useAdminQuery';
import './admin.css';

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

async function snapshot() {
  const [ops, { nodes }] = await Promise.all([adminApi.getOpsStatus(), adminApi.listNodes()]);
  return { ops, nodes: nodes ?? [], updated: new Date().toISOString() };
}

export function AdminOpsPage() {
  const { locale, t } = useLocale();
  const [paused, setPaused] = useState(false);
  const { data, loading, error, refresh } = useAdminQuery(snapshot, { retainSnapshot: true });
  useEffect(() => {
    if (paused || loading) return;
    const timer = window.setTimeout(refresh, POLL_INTERVAL_MS);
    return () => window.clearTimeout(timer);
  }, [paused, loading, refresh]);

  return <div className="admin-page" data-testid="admin-ops-page">
    <div className="admin-toolbar">
      <h1 className="page-title">{t('admin.ops.title')}</h1>
      <div className="admin-controls">
        <span className={paused ? 'badge badge-warn' : 'badge'} data-testid="ops-polling-status">
          {paused ? t('admin.ops.pollingPaused') : t('admin.ops.pollingActive')}
        </span>
        {data && <span className="admin-muted">{t('admin.ops.lastUpdated')}: {formatDateTime(data.updated, locale)}</span>}
        <button className="btn btn-xs" data-testid="ops-pause-toggle" onClick={() => setPaused(prev => !prev)}>
          {paused ? t('admin.ops.resumeAuto') : t('admin.ops.pauseAuto')}
        </button>
        <button className="btn btn-xs" data-testid="ops-manual-refresh" onClick={refresh} disabled={loading}>
          {t('admin.ops.manualRefresh')}
        </button>
      </div>
    </div>
    <PersistentError message={error && data ? t('admin.ops.stale') + ' ' + error : error} onRetry={loading ? undefined : refresh} />
    {loading && !data && <div className="card card-pad">{t('common.loading')}</div>}
    {data && <>
      <Alerts ops={data.ops} stale={!!error} />
      <Summary ops={data.ops} />
      <section className="card">
        <div className="card-head">
          <strong>{t('admin.ops.nodesOverviewTitle')}</strong>
          <Link to="/admin/nodes" className="btn btn-xs">{t('admin.ops.manageNodesLink')}</Link>
        </div>
        <NodeTable nodes={data.nodes} />
      </section>
    </>}
  </div>;
}

function Alerts({ ops, stale }: { ops: OpsStatusSummary; stale: boolean }) {
  const { t } = useLocale();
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
  if (!activeFlagCount) return stale ? null : (
    <div className="alert alert-ok" data-testid="ops-healthy-banner">{t('admin.ops.healthyBanner')}</div>
  );
  const title = t('admin.ops.redFlagCountTitle', { count: activeFlagCount });
  return (
    <section className="admin-red-flag-stack" aria-label={title}>
      <strong>{title}</strong>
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
  );
}

function Summary({ ops }: { ops: OpsStatusSummary }) {
  const { t } = useLocale();
  const { available_credits: avail, total_capacity: total } = ops;
  const pools = [
    { id: 'lightweight', label: t('admin.ops.classLightweight'), available: avail.lightweight_slots,
      capacity: total.lightweight_slots, unit: t('admin.ops.slotsUnit') },
    { id: 'isolated_single', label: t('admin.ops.classIsolatedSingle'), available: avail.isolated_single_slots,
      capacity: total.isolated_single_slots, unit: t('admin.ops.slotsUnit'),
      memory: avail.isolated_single_memory_mb + ' / ' + total.isolated_single_memory_mb },
    { id: 'heavy_parallel', label: t('admin.ops.classHeavyParallel'), available: avail.heavy_parallel_cpu_cores,
      capacity: total.heavy_parallel_cpu_cores, unit: t('admin.ops.coresUnit'),
      memory: avail.heavy_parallel_memory_mb + ' / ' + total.heavy_parallel_memory_mb },
  ];
  return <>
    <dl className="card admin-kpi-grid">
      <div><dt>{t('admin.ops.kpiOnlineNodes')}</dt><dd>{ops.online_nodes}</dd></div>
      <div><dt>{t('admin.ops.kpiDrainingNodes')}</dt><dd>{ops.draining_nodes}</dd></div>
      <div><dt>{t('admin.ops.kpiOfflineNodes')}</dt><dd>{ops.offline_nodes}</dd></div>
      <div><dt>{t('admin.ops.kpiRevokedNodes')}</dt><dd>{ops.revoked_nodes}</dd></div>
      <div><dt>{t('admin.ops.kpiPanelStorage')}</dt>
        <dd>{formatBytes(ops.storage_free_bytes)} <small>{ops.storage_free_percent.toFixed(1)}%</small></dd>
      </div>
      <div><dt>{t('admin.ops.kpiBlobGC')}</dt>
        <dd>{ops.blob_gc.last_outcome === 'never' ? t('admin.ops.gcNever') : ops.blob_gc.last_outcome || '–'}{' '}
          {ops.blob_gc.consecutive_failures > 0 && <small>{t('admin.ops.gcConsecutiveFailures', { count: ops.blob_gc.consecutive_failures })}</small>}
        </dd>
      </div>
    </dl>
    <section className="card">
      <div className="card-head"><strong>{t('admin.ops.queuesTitle')}</strong></div>
      <div className="admin-scroll">
        <table className="tbl">
          <thead><tr>
            <th>{t('admin.ops.pool')}</th>
            <th>{t('admin.ops.queueDepth')}</th>
            <th>{t('admin.ops.oldestWait')}</th>
            <th>{t('admin.ops.availableCredits')} / {t('admin.ops.totalCapacity')}</th>
            <th>{t('admin.ops.memory')}</th>
          </tr></thead>
          <tbody>{pools.map(pool => {
            const queue = ops.queues?.[pool.id];
            return <tr key={pool.id} data-testid={'queue-card-' + pool.id}>
              <td>{pool.label} <span className="mono admin-muted">{pool.id}</span></td>
              <td>{queue?.depth ?? 0}</td>
              <td>{formatDurationSeconds(queue?.oldest_wait_seconds ?? 0)}</td>
              <td>{pool.available} / {pool.capacity} {pool.unit}</td>
              <td>{pool.memory ? pool.memory + ' ' + t('admin.ops.mbUnit') : '–'}</td>
            </tr>;
          })}</tbody>
        </table>
      </div>
    </section>
  </>;
}
