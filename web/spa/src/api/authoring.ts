import type {
  DatasetSummaryFile,
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ProblemKind,
  ProblemMaintainer,
  ProblemRevisionAuthor,
  PublishRevisionResponse,
} from '../types/api';
import { apiClient } from './client';

export interface CreateProblemRequest {
  slug?: string | null;
  title?: string;
  statement_md?: string;
  visibility: 'public' | 'private';
  problem_kind?: ProblemKind;
  plugin_id?: string;
  plugin_version?: string;
  draft_config?: Record<string, unknown> | null;
}

export interface GroupMemberMutationItem {
  member_id?: string;
  source_problem_id: string;
  pinned_source_revision_id?: string | null;
  points: number;
}

export interface ReplaceGroupMembersRequest {
  expected_draft_version?: number;
  members: GroupMemberMutationItem[];
}

export interface CreateInlineGroupMemberItem {
  member_id?: string;
  title: string;
  statement_md: string;
  plugin_id: string;
  plugin_version: string;
  draft_config?: Record<string, unknown>;
  points: number;
}

export interface CreateInlineGroupMembersRequest {
  expected_draft_version?: number;
  items: CreateInlineGroupMemberItem[];
}

export interface CreateInlineGroupMembersResponse {
  problem: ProblemAuthoringDetail;
  created_member_ids: string[];
}

export interface PromoteGroupMemberRequest {
  expected_draft_version?: number;
  visibility?: 'public' | 'private';
  slug?: string | null;
  title?: string;
}

export interface PromoteGroupMemberResponse {
  problem: ProblemAuthoringDetail;
  promoted_problem: ProblemAuthoringDetail;
}

export interface SyncGroupMembersRequest {
  expected_draft_version?: number;
  member_ids?: string[];
}

export interface SyncGroupMembersResponse {
  problem: ProblemAuthoringDetail;
  synced_count: number;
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
  dataset_files?: DatasetFileUploadInput[];
  dataset_case_sources?: number[];
}

export interface DatasetFileUploadInput {
  path: string;
  content?: string;
  content_base64?: string;
  mode?: '0644' | '0755';
}

interface DatasetUploadResponse extends Omit<DatasetSummaryView, 'files'> {
  draft_version: number;
  draft_config?: Record<string, unknown>;
  manifest: {
    entries: Array<Omit<DatasetSummaryFile, 'size_bytes'> & { size: number }>;
  };
}

function toDatasetUploadResult({ draft_version, draft_config, manifest, ...summary }: DatasetUploadResponse) {
  const dataset: DatasetSummaryView = {
    ...summary,
    files: manifest.entries.map(({ size, ...file }) => ({ ...file, size_bytes: size })),
  };
  return { draftVersion: draft_version, draftConfig: draft_config, dataset };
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
    apiClient.patch<{ problem: ProblemAuthoringDetail & { draft_version: number } }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}`,
      body,
    ),

  discardDraft: (problemId: string, latestRevisionId: string | null) =>
    apiClient.post<{ deleted: boolean }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/draft/discard`,
      { latest_revision_id: latestRevisionId },
    ),

  replaceGroupMembers: (problemId: string, body: ReplaceGroupMembersRequest) =>
    apiClient.put<{ problem: ProblemAuthoringDetail }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/group/members`,
      body,
    ),

  appendGroupMembers: (problemId: string, body: ReplaceGroupMembersRequest) =>
    apiClient.post<{ problem: ProblemAuthoringDetail }>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/group/members`,
      body,
    ),

  createInlineGroupMembers: (problemId: string, body: CreateInlineGroupMembersRequest) =>
    apiClient.post<CreateInlineGroupMembersResponse>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/group/inline-members`,
      body,
    ),

  promoteGroupMember: (
    problemId: string,
    memberId: string,
    body: PromoteGroupMemberRequest = {},
  ) =>
    apiClient.post<PromoteGroupMemberResponse>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/group/members/${encodeURIComponent(memberId)}/promote`,
      body,
    ),

  syncGroupMembers: (problemId: string, body: SyncGroupMembersRequest = {}) =>
    apiClient.post<SyncGroupMembersResponse>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/group/members/sync`,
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

  uploadDatasetArchive: (problemId: string, file: File, expectedVersion?: number) => {
    const form = new FormData();
    form.append('file', file, file.name);
    const query = expectedVersion === undefined ? '' : `?expected_draft_version=${expectedVersion}`;
    return apiClient
      .post<DatasetUploadResponse>(`/api/v1/problems/${encodeURIComponent(problemId)}/dataset${query}`, form)
      .then(toDatasetUploadResult);
  },

  uploadDatasetFiles: (problemId: string, files: DatasetFileUploadInput[]) =>
    apiClient
      .post<DatasetUploadResponse>(`/api/v1/problems/${encodeURIComponent(problemId)}/dataset`, { files })
      .then(toDatasetUploadResult),

  readDatasetFile: (problemId: string, path: string, datasetDigest?: string) => {
    const query = new URLSearchParams({ path });
    if (datasetDigest) query.set('dataset_digest', datasetDigest);
    return apiClient.get<{ content_base64: string }>(`/api/v1/problems/${encodeURIComponent(problemId)}/dataset/file?${query}`);
  },

  getDatasetDownloadUrl: (problemId: string, revisionId?: string) => {
    const qs = revisionId ? `?revision_id=${encodeURIComponent(revisionId)}` : '';
    return `/api/v1/problems/${encodeURIComponent(problemId)}/dataset${qs}`;
  },

  publishRevision: (problemId: string, expectedDraftVersion: number, expectedInlineVersions?: Record<string, number>) =>
    apiClient.post<PublishRevisionResponse>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/publish`,
      { expected_draft_version: expectedDraftVersion, expected_inline_versions: expectedInlineVersions },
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
