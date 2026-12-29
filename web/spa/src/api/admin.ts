import type {
  AdminEvaluationWorkUnitsView,
  AdminSettingsResponse,
  BatchImportUsersResponse,
  EnrollmentTokenResponse,
  GlobalRole,
  ListAuditLogsResponse,
  ListNodesResponse,
  ListPluginsResponse,
  ListUsersResponse,
  NodeMutationResponse,
  OpsStatusSummary,
  PluginMutationResponse,
  UninstallPluginResponse,
  UpdateUserResponse,
  UploadPluginPackageResponse,
} from '../types/api';
import { ApiError, apiClient } from './client';

export interface ListUsersParams {
  role?: string;
  is_active?: string;
}

export interface UpdateUserPatch {
  global_role?: GlobalRole;
  is_active?: boolean;
  display_name?: string;
}

export interface AuditLogQueryParams {
  from?: string;
  to?: string;
  action?: string;
  target_type?: string;
  target_id?: string;
  actor_user_id?: string;
  limit?: number;
}

function buildAuditQueryString(
  params: AuditLogQueryParams,
  format?: 'json' | 'ndjson' | 'csv',
): string {
  const qs = new URLSearchParams();
  if (params.from) qs.set('from', params.from);
  if (params.to) qs.set('to', params.to);
  if (params.action) qs.set('action', params.action);
  if (params.target_type) qs.set('target_type', params.target_type);
  if (params.target_id) qs.set('target_id', params.target_id);
  if (params.actor_user_id) qs.set('actor_user_id', params.actor_user_id);
  if (params.limit && params.limit > 0) qs.set('limit', String(params.limit));
  if (format) qs.set('format', format);
  const str = qs.toString();
  return str ? `?${str}` : '';
}

export const adminApi = {
  getOpsStatus: (signal?: AbortSignal) => apiClient.get<OpsStatusSummary>('/api/v1/admin/ops/status', { signal }),

  listNodes: () => apiClient.get<ListNodesResponse>('/api/v1/admin/nodes'),

  issueEnrollmentToken: (note = '', ttlSeconds = 900) =>
    apiClient.post<EnrollmentTokenResponse>('/api/v1/admin/nodes/enrollment-tokens', {
      note,
      ttl_seconds: ttlSeconds,
    }),

  setNodeDraining: (nodeId: string, draining: boolean) =>
    apiClient.post<NodeMutationResponse>(`/api/v1/admin/nodes/${encodeURIComponent(nodeId)}/drain`, {
      draining,
    }),

  revokeNode: (nodeId: string) =>
    apiClient.post<NodeMutationResponse>(`/api/v1/admin/nodes/${encodeURIComponent(nodeId)}/revoke`),

  listPlugins: (onlyEnabled = false) =>
    apiClient.get<ListPluginsResponse>(`/api/v1/plugins${onlyEnabled ? '?enabled=true' : ''}`),

  uploadPluginPackage: (file: File, enabled = true) => {
    const form = new FormData();
    form.append('package', file, file.name);
    form.append('enabled', String(enabled));
    return apiClient.post<UploadPluginPackageResponse>('/api/v1/admin/plugins/packages', form);
  },

  registerPluginManifest: (manifest: Record<string, unknown>, enabled = true) =>
    apiClient.post<PluginMutationResponse>('/api/v1/admin/plugins', {
      manifest,
      enabled,
    }),

  setPluginEnabled: (pluginId: string, version: string, enabled: boolean) =>
    apiClient.patch<PluginMutationResponse>(
      `/api/v1/admin/plugins/${encodeURIComponent(pluginId)}/${encodeURIComponent(version)}`,
      { enabled },
    ),

  uninstallPlugin: (pluginId: string, version: string) =>
    apiClient.delete<UninstallPluginResponse>(
      `/api/v1/admin/plugins/${encodeURIComponent(pluginId)}/${encodeURIComponent(version)}`,
    ),

  getSettings: () => apiClient.get<AdminSettingsResponse>('/api/v1/admin/settings'),

  updateSettings: (selfRegistrationEnabled: boolean) =>
    apiClient.patch<AdminSettingsResponse>('/api/v1/admin/settings', {
      self_registration_enabled: selfRegistrationEnabled,
    }),

  listUsers: (params: ListUsersParams = {}) => {
    const qs = new URLSearchParams();
    if (params.role) qs.set('role', params.role);
    if (params.is_active) qs.set('is_active', params.is_active);
    const query = qs.toString();
    return apiClient.get<ListUsersResponse>(`/api/v1/admin/users${query ? `?${query}` : ''}`);
  },

  updateUser: (userId: string, patch: UpdateUserPatch) =>
    apiClient.patch<UpdateUserResponse>(`/api/v1/admin/users/${encodeURIComponent(userId)}`, patch),

  importUsersCSV: (csvText: string) =>
    apiClient.post<BatchImportUsersResponse>(
      '/api/v1/admin/users/import',
      new Blob([csvText], { type: 'text/csv; charset=utf-8' }),
      { headers: { 'Content-Type': 'text/csv; charset=utf-8' } },
    ),

  importUsersJSON: (payload: unknown) =>
    apiClient.post<BatchImportUsersResponse>('/api/v1/admin/users/import', payload),

  listAuditLogs: (params: AuditLogQueryParams = {}) =>
    apiClient.get<ListAuditLogsResponse>(`/api/v1/admin/audit-logs${buildAuditQueryString(params)}`),

  getAuditExportUrl: (params: AuditLogQueryParams, format: 'json' | 'ndjson' | 'csv') =>
    `/api/v1/admin/audit-logs${buildAuditQueryString(params, format)}`,

  exportAuditLogs: async (
    params: AuditLogQueryParams,
    format: 'json' | 'ndjson' | 'csv',
  ): Promise<{ blob: Blob; filename: string }> => {
    const url = `/api/v1/admin/audit-logs${buildAuditQueryString(params, format)}`;
    const response = await fetch(url, { method: 'GET', credentials: 'include' });
    if (!response.ok) {
      let code = 'HTTP_ERROR';
      let message = response.statusText || `HTTP ${response.status}`;
      try {
        const errBody = await response.json();
        if (errBody?.error?.code) code = errBody.error.code;
        if (errBody?.error?.message) message = errBody.error.message;
      } catch {
        // Keep fallback HTTP error text.
      }
      throw new ApiError(response.status, code, message);
    }
    const blob = await response.blob();
    return { blob, filename: `audit-logs.${format}` };
  },

  getEvaluationWorkUnits: (evaluationId: string) =>
    apiClient.get<AdminEvaluationWorkUnitsView>(
      `/api/v1/admin/evaluations/${encodeURIComponent(evaluationId)}/work-units`,
    ),

  fetchDiagnosticOverflowContent: async (downloadUrl: string): Promise<string> => {
    const response = await fetch(downloadUrl, { method: 'GET', credentials: 'include' });
    if (!response.ok) {
      throw new ApiError(response.status, 'HTTP_ERROR', response.statusText || `HTTP ${response.status}`);
    }
    return response.text();
  },
};
