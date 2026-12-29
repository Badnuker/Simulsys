import { useState, type ReactNode } from 'react';
import { ResourceRow } from '../../components/common/ResourceRow';
import { DialogClose, Sheet } from '../../components/ui/Dialog';
import { useLocale } from '../../contexts/LocaleContext';
import type { JudgeNodeView } from '../../types/api';
import { formatBytes, formatDateTime } from '../../utils/format';

function formatPercent(ratio: number | undefined): string {
  if (ratio === undefined || !Number.isFinite(ratio)) {
    return '-';
  }
  const pct = ratio <= 1 ? ratio * 100 : ratio;
  return `${pct.toFixed(1)}%`;
}

export function NodeTable({ nodes, actions }: {
  nodes: JudgeNodeView[];
  actions?: (node: JudgeNodeView) => ReactNode;
}) {
  const { t, locale } = useLocale();
  const [selected, setSelected] = useState<string | null>(null);
  const detail = selected ? nodes.find(node => node.id === selected) : null;
  if (!nodes.length) return <div className="card-pad admin-muted">{t('admin.nodes.noNodes')}</div>;
  return <div className="admin-scroll">
    <table className="tbl">
      <thead><tr>
        <th>{t('admin.nodes.colNode')}</th>
        <th>{t('admin.nodes.colStatus')}</th>
        <th>{t('admin.nodes.colPools')}</th>
        <th>{t('admin.nodes.colTelemetry')}</th>
        <th>{t('admin.nodes.colPlugins')}</th>
        {actions && <th>{t('admin.nodes.colActions')}</th>}
      </tr></thead>
      <tbody>{nodes.map(node => {
        const { available_credits: avail, total_capacity: total, telemetry } = node;
        const revoked = node.status === 'revoked';
        return <ResourceRow key={node.id}>
          <td>
            <button className="admin-detail" data-row-link onClick={event => {
              event.currentTarget.focus({ preventScroll: true });
              setSelected(node.id);
            }}>{node.name}</button>
            <div className="mono admin-muted">{node.id}</div>
          </td>
          <td>
            <span className={revoked || !node.online ? 'badge badge-err' : 'badge badge-ok'}>
              {revoked ? t('admin.nodes.statusRevoked') : node.online ? t('admin.nodes.statusOnline') : t('admin.nodes.statusOffline')}
            </span>
            {node.draining && <span className="badge badge-warn">{t('admin.nodes.statusDraining')}</span>}
          </td>
          <td className="mono">
            <div>LW: {avail.lightweight_slots}/{total.lightweight_slots}</div>
            <div>ISO: {avail.isolated_single_slots}/{total.isolated_single_slots}</div>
            <div>HVY: {avail.heavy_parallel_cpu_cores}/{total.heavy_parallel_cpu_cores}c</div>
          </td>
          <td className="mono">
            {telemetry && <>
              <div>CPU {formatPercent(telemetry.cpu_utilization)} · MEM {formatPercent(telemetry.memory_utilization)}</div>
              <div>DISK {formatBytes(telemetry.free_disk_bytes)} ({telemetry.disk_watermark || '–'})</div>
              {telemetry.disk_redline && <span className="badge badge-err">{t('admin.nodes.diskRedlineBadge')}</span>}
            </>}
            <span className={!telemetry ? 'badge' : telemetry.sidecar_healthy ? 'badge badge-ok' : 'badge badge-err'}>
              go-judge {!telemetry ? t('admin.nodes.sidecarUnknown') : telemetry.sidecar_healthy
                ? t('admin.nodes.sidecarHealthy') : t('admin.nodes.sidecarUnhealthy')}
            </span>
          </td>
          <td>
            {!node.plugins?.length ? t('common.none') : node.plugins.map(pl => {
              const state = pl.circuit_state?.toLowerCase();
              const key = pl.plugin_id + '@' + pl.version;
              return <div key={key} className="mono">{key}{' '}
                <span className={state === 'open' ? 'badge badge-err' : state === 'half_open' ? 'badge badge-warn' : 'badge'}>
                  {state === 'open' ? t('admin.nodes.circuitOpen') : state === 'half_open'
                    ? t('admin.nodes.circuitHalfOpen') : t('admin.nodes.circuitClosed')}
                </span>
              </div>;
            })}
          </td>
          {actions && <td>{revoked ? '–' : actions(node)}</td>}
        </ResourceRow>;
      })}</tbody>
    </table>
    {detail && <Sheet open title={detail.name} description={detail.id} onClose={() => setSelected(null)}>
      <div>{t('admin.nodes.lastHeartbeat')}: {formatDateTime(detail.last_heartbeat_at, locale)}</div>
      <div>{t('admin.nodes.leases')}: {detail.active_lease_count}</div>
      <div>{t('admin.nodes.capabilities')}: {detail.capabilities?.join(', ') || t('common.none')}</div>
      <strong>{t('admin.nodes.colPools')}</strong>
      <div className="mono">
        <div>ISO: {detail.available_credits.isolated_single_memory_mb}/{detail.total_capacity.isolated_single_memory_mb} MiB</div>
        <div>HVY: {detail.available_credits.heavy_parallel_memory_mb}/{detail.total_capacity.heavy_parallel_memory_mb} MiB</div>
      </div>
      {detail.plugins?.map(pl => <div key={pl.plugin_id + '@' + pl.version} className="mono">
        <strong>{pl.plugin_id}@{pl.version}</strong> · {pl.plugin_api_version} · {pl.execution_mode}
        {pl.last_error_code && <div className="badge badge-err">{pl.last_error_code}</div>}
      </div>)}
      <DialogClose className="btn">{t('common.dismiss')}</DialogClose>
    </Sheet>}
  </div>;
}
