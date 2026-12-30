import type {
  AnswerAttachment,
  AnswerPayload,
  CreateSubmissionResponse,
  GetEvaluationResponse,
  GetSubmissionResponse,
  ListSubmissionEvaluationsResponse,
  ListSubmissionsResponse,
  UploadAttachmentResponse,
} from '../types/api';
import { apiClient } from './client';

export interface ListSubmissionsParams {
  view?: 'mine' | 'review';
  problem_id?: string;
  assessment_id?: string;
  status?: string;
  verdict?: string;
  after?: string;
  limit?: number;
}

export interface AttachmentUploadContext {
  memberId?: string;
  otherUploads?: () => (string | undefined)[];
  problemId?: string;
  revisionId?: string;
  onUploading?: (busy: boolean) => void;
  inlineImages?: Record<string, string>;
  assessmentId?: string;
  itemId?: string;
}

export const submissionsApi = {
  createFreePractice: (
    problemId: string,
    payload: AnswerPayload,
    problemRevisionId?: string,
  ) =>
    apiClient.post<CreateSubmissionResponse>(
      `/api/v1/problems/${encodeURIComponent(problemId)}/submissions`,
      {
        problem_revision_id: problemRevisionId || undefined,
        answer_payload: payload,
      },
    ),

  list: (params: ListSubmissionsParams = {}, signal?: AbortSignal) => {
    const qs = new URLSearchParams();
    if (params.view) qs.set('view', params.view);
    if (params.problem_id) qs.set('problem_id', params.problem_id);
    if (params.assessment_id) qs.set('assessment_id', params.assessment_id);
    if (params.status) qs.set('status', params.status);
    if (params.verdict) qs.set('verdict', params.verdict);
    if (params.after) qs.set('after', params.after);
    if (params.limit && params.limit > 0) qs.set('limit', String(params.limit));
    const query = qs.toString();
    return apiClient.get<ListSubmissionsResponse>(
      `/api/v1/submissions${query ? `?${query}` : ''}`,
      { signal },
    );
  },

  get: (submissionId: string, signal?: AbortSignal) =>
    apiClient.get<GetSubmissionResponse>(
      `/api/v1/submissions/${encodeURIComponent(submissionId)}`,
      { signal },
    ),

  listEvaluations: (submissionId: string, signal?: AbortSignal) =>
    apiClient.get<ListSubmissionEvaluationsResponse>(
      `/api/v1/submissions/${encodeURIComponent(submissionId)}/evaluations`,
      { signal },
    ),

  getEvaluation: (evaluationId: string, signal?: AbortSignal) =>
    apiClient.get<GetEvaluationResponse>(
      `/api/v1/evaluations/${encodeURIComponent(evaluationId)}`,
      { signal },
    ),

  uploadAttachment: (file: File, ctx?: AttachmentUploadContext, attached?: AnswerPayload['attachments'], inlineImage = false) => {
    const form = new FormData();
    form.append('file', file, file.name);
    const path =
      ctx?.assessmentId && ctx?.itemId
        ? `/data/v1/assessments/${encodeURIComponent(ctx.assessmentId)}/items/${encodeURIComponent(ctx.itemId)}/uploads/attachments`
        : ctx?.problemId && ctx.revisionId
          ? `/data/v1/problems/${encodeURIComponent(ctx.problemId)}/revisions/${encodeURIComponent(ctx.revisionId)}/uploads/attachments`
          : '/data/v1/uploads/attachments';
    const query = new URLSearchParams();
    if (ctx?.memberId) query.set('member_id', ctx.memberId);
    for (const id of ctx?.otherUploads?.() ?? []) if (id) query.append('other', id);
    if (inlineImage) query.set('inline_image', '1');
    if (ctx?.inlineImages) {
      for (const id of Object.keys(ctx.inlineImages)) query.append('image', id);
    }
    for (const att of attached ?? []) {
      if (att.reference_id) query.append('attached', att.reference_id);
    }
    return apiClient.post<UploadAttachmentResponse>(query.size ? path + '?' + query : path, form);
  },

  getArtifactDownloadUrl: (submissionId: string, sha256: string, memberId?: string) =>
    `/data/v1/submissions/${encodeURIComponent(submissionId)}/artifacts/${encodeURIComponent(sha256)}${memberId ? `?member_id=${encodeURIComponent(memberId)}` : ''}`,

  getAttachmentArchiveUrl: (submissionId: string, files: AnswerAttachment[]) => {
    const query = new URLSearchParams();
    if (files[0]?.member_id) query.set('member_id', files[0].member_id);
    for (const file of files) query.append('ref', file.reference_id ?? '');
    return `/data/v1/submissions/${encodeURIComponent(submissionId)}/attachments.zip?${query}`;
  },

  getEvaluationEventsUrl: (evaluationId: string) =>
    `/api/v1/evaluations/${encodeURIComponent(evaluationId)}/events`,
};
