import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ProblemMaintainer,
  ProblemRevisionAuthor,
  PublishRevisionResponse,
} from '../types/api';
import { apiClient } from './client';

export interface CreateProblemRequest {
  slug?: string | null;
  title: string;
  statement_md: string;
  visibility: 'public' | 'private';
  plugin_id: string;
  plugin_version: string;
  draft_config?: Record<string, unknown> | null;
}

export interface UpdateProblemDraftRequest {
  slug?: string | null;
  title?: string;
  statement_md?: string;
  visibility?: 'public' | 'private';
  plugin_id?: string;
  plugin_version?: string;
  draft_config?: Record<string, unknown>;
  expected_draft_version?: number;
}

export interface DatasetFileUploadInput {
  path: string;
  content: string;
  mode?: '0644' | '0755';
}

export const authoringApi = {
  listPlugins: (enabledOnly = true) =>
    apiClient.get<{ plugins: PluginListItem[] }>(
      `/api/v1/plugins${enabledOnly ? '?enabled=true' : ''}`,
    ),

  getProblem: (problemId: string) =>
    apiClient.get<{ problem: ProblemAuthoringDetail }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}`,
    ),

  createProblem: (body: CreateProblemRequest) =>
    apiClient.post<{ problem: ProblemAuthoringDetail }>('/api/v1/problems', body),

  updateDraft: (problemId: string, body: UpdateProblemDraftRequest) =>
    apiClient.patch<{ problem: ProblemAuthoringDetail }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}`,
      body,
    ),

  listMaintainers: (problemId: string) =>
    apiClient.get<{ maintainers: ProblemMaintainer[] }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/maintainers`,
    ),

  grantMaintainer: (problemId: string, userId: string) =>
    apiClient.post<{ maintainer: ProblemMaintainer }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/maintainers`,
      { user_id: userId },
    ),

  revokeMaintainer: (problemId: string, userId: string) =>
    apiClient.delete<{ status: string }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/maintainers/${encodeURIComponent(userId)}`,
    ),

  getDatasetSummary: (problemId: string, revisionId?: string) => {
    const qs = revisionId ? `?revision_id=${encodeURIComponent(revisionId)}` : '';
    return apiClient.get<DatasetSummaryView>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/dataset/summary${qs}`,
    );
  },

  uploadDatasetArchive: (problemId: string, file: File) => {
    const form = new FormData();
    form.append('file', file, file.name);
    return apiClient.post<{
      dataset_digest: string;
      file_count: number;
      total_bytes: number;
      draft_version: number;
    }>(`/api/v1/problems/${encodeURIComponent(problemId)}/dataset`, form);
  },

  uploadDatasetFiles: (problemId: string, files: DatasetFileUploadInput[]) =>
    apiClient.post<{
      dataset_digest: string;
      file_count: number;
      total_bytes: number;
      draft_version: number;
    }>(`/api/v1/problems/${encodeURIComponent(problemId)}/dataset`, { files }),

  getDatasetDownloadUrl: (problemId: string, revisionId?: string) => {
    const qs = revisionId ? `?revision_id=${encodeURIComponent(revisionId)}` : '';
    return `/api/v1/problems/${encodeURIComponent(problemId)}/dataset${qs}`;
  },

  publishRevision: (problemId: string, defaultScoring?: Record<string, unknown>) =>
    apiClient.post<PublishRevisionResponse>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/publish`,
      defaultScoring ? { default_scoring: defaultScoring } : {},
    ),

  listRevisions: (problemId: string) =>
    apiClient.get<{ revisions: ProblemRevisionAuthor[] }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/revisions`,
    ),

  archiveRevision: (problemId: string, revisionId: string) =>
    apiClient.post<{ revision: ProblemRevisionAuthor }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/revisions/${encodeURIComponent(revisionId)}/archive`,
      {},
    ),

  deleteRevision: (problemId: string, revisionId: string) =>
    apiClient.delete<{ status: string }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/revisions/${encodeURIComponent(revisionId)}`,
    ),
};
