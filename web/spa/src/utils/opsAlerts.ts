import type { OpsStatusSummary } from '../types/api';

// Home shows individual signals; operations groups them into five diagnostic categories.
export function activeAlerts({ red_flags: flags, blob_gc, storage_free_percent }: OpsStatusSummary) {
  return ([
    { category: 'capacity', label: 'staffHome.unmatched', value: flags.unmatchable_work_units, to: '/admin/ops' },
    { category: 'disk', label: 'staffHome.disk', value: flags.disk_redline_nodes.length, to: '/admin/nodes' },
    { category: 'circuit', label: 'staffHome.circuit', value: flags.open_circuit_plugins.length, to: '/admin/ops' },
    { category: 'availability', label: 'staffHome.sidecar', value: flags.sidecar_unhealthy_nodes.length, to: '/admin/nodes' },
    { category: 'availability', label: 'staffHome.offline', value: flags.offline_active_nodes.length, to: '/admin/nodes' },
    { category: 'storage', label: 'staffHome.gc', value: flags.blob_gc_failing && blob_gc.consecutive_failures, to: '/admin/ops' },
    { category: 'storage', label: 'staffHome.storage', value: flags.panel_storage_low_space && storage_free_percent.toFixed(1) + '%', to: '/admin/ops' },
  ] as const).filter(alert => alert.value);
}
