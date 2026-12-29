import type {
  GetProblemResponse,
  ListProblemsResponse,
  PluginUIDescriptor,
  ProblemRevisionPublic,
  ProblemSummary,
} from '../types/api';
import { apiClient } from './client';

export type PracticeListItem = Pick<ProblemSummary,
  'id' | 'slug' | 'title' | 'visibility' | 'problem_kind' | 'plugin_id' | 'plugin_version' | 'group_summary' | 'latest_revision_id'
> & { revision_no?: number };

export const problemsApi = {
  list: () => apiClient.get<ListProblemsResponse>('/api/v1/problems'),

  listForSolve: (signal: AbortSignal) =>
    apiClient.get<{ problems: PracticeListItem[] }>('/api/v1/problems?view=solve', { signal }),

  get: (problemId: string) =>
    apiClient.get<GetProblemResponse>(`/api/v1/problems/${encodeURIComponent(problemId)}`),

  getForSolve: (problemId: string, signal: AbortSignal) =>
    apiClient.get<{ problem: ProblemSummary & { ui_descriptors: PluginUIDescriptor[] } }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}?view=solve`, { signal },
    ),

  getRevision: (problemId: string, revisionId: string, view?: 'solve', signal?: AbortSignal) =>
    apiClient.get<{ revision: ProblemRevisionPublic }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/revisions/${encodeURIComponent(revisionId)}${view === 'solve' ? '?view=solve' : ''}`,
      { signal },
    ),

  getPluginUIDescriptor: (pluginId: string, version: string, signal?: AbortSignal) =>
    apiClient.get<PluginUIDescriptor>(
      `/api/v1/plugins/${encodeURIComponent(pluginId)}/ui-descriptor?version=${encodeURIComponent(version)}`,
      { signal },
    ),
};
