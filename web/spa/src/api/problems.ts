import type {
  GetProblemResponse,
  ListProblemsResponse,
  PluginUIDescriptor,
  ProblemRevisionPublic,
} from '../types/api';
import { apiClient } from './client';

export const problemsApi = {
  list: () => apiClient.get<ListProblemsResponse>('/api/v1/problems'),

  get: (problemId: string) =>
    apiClient.get<GetProblemResponse>(`/api/v1/problems/${encodeURIComponent(problemId)}`),

  getRevision: (problemId: string, revisionId: string) =>
    apiClient.get<{ revision: ProblemRevisionPublic }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/revisions/${encodeURIComponent(revisionId)}`,
    ),

  getPluginUIDescriptor: (pluginId: string, version: string) =>
    apiClient.get<PluginUIDescriptor>(
      `/api/v1/plugins/${encodeURIComponent(pluginId)}/ui-descriptor?version=${encodeURIComponent(version)}`,
    ),
};
