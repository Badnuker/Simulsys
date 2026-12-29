import type {
  EvaluationStatus,
  GetProblemResponse,
  GroupPluginCount,
  ListProblemsResponse,
  PluginUIDescriptor,
  ProblemRevisionPublic,
  ProblemSummary,
  Verdict,
} from '../types/api';
import { apiClient } from './client';

export type PracticeListItem = Pick<ProblemSummary,
  'id' | 'slug' | 'title' | 'visibility' | 'problem_kind' | 'plugin_id' | 'plugin_version' | 'group_summary' | 'latest_revision_id'
> & { revision_no?: number };

export type PracticeStatus = 'Unsubmitted' | 'Previous' | 'Mixed' | Exclude<EvaluationStatus, 'Completed'> | Exclude<Verdict, 'SystemError' | 'Skipped'>;

export interface PracticeProblem extends Pick<ProblemSummary, 'id' | 'slug' | 'title' | 'problem_kind' | 'plugin_id' | 'latest_revision_id'> {
  status: PracticeStatus;
  attempts: number;
  latest?: number;
  maximum?: number;
  best?: number;
  best_maximum?: number;
  self_check_points?: number;
  group_summary?: {
    member_count: number;
    plugin_breakdown: (GroupPluginCount & { display_name?: string })[];
  } | null;
}

export interface PracticePage {
  problems: PracticeProblem[];
  types: Record<string, string>;
  total: number;
}

export const problemsApi = {
  list: () => apiClient.get<ListProblemsResponse>('/api/v1/problems'),

  practice: (params: { q: string; type: string; status: string; limit: number; offset: number }, signal: AbortSignal) => {
    const query = new URLSearchParams({ view: 'solve', practice: '1', limit: String(params.limit) });
    if (params.q) query.set('q', params.q);
    if (params.type) query.set('type', params.type);
    if (params.status) query.set('status', params.status);
    if (params.offset) query.set('offset', String(params.offset));
    return apiClient.get<PracticePage>('/api/v1/problems?' + query, { signal });
  },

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
