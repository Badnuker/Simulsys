import type {
  AnswerPayload,
  AssessmentAccessMode,
  AssessmentAttempt,
  AssessmentDetailResponse,
  AssessmentItem,
  AssessmentItemRevisionResponse,
  AssessmentItemScore,
  AssessmentMember,
  AssessmentRole,
  AssessmentSummary,
  CreateReviewRequest,
  CreateSubmissionResponse,
  EvaluationView,
  LatePolicy,
  ListAssessmentsResponse,
  ListSubmissionsResponse,
  RejudgeBatchRequest,
  RejudgeBatchView,
  RejudgeRequest,
  ReviewRecord,
  ScoringAggregation,
  VisibilityPolicy,
} from '../types/api';
import { apiClient } from './client';

export interface CreateAssessmentRequest {
  title: string;
  description_md: string;
  access_mode: AssessmentAccessMode;
  invite_code?: string;
  starts_at: string;
  ends_at: string;
  duration_seconds?: number | null;
  late_policy: LatePolicy;
  late_deadline?: string | null;
  late_penalty_config?: Record<string, unknown>;
  max_submissions?: number | null;
  cooldown_seconds: number;
  scoring_aggregation: ScoringAggregation;
  during_assessment: VisibilityPolicy;
  after_assessment: VisibilityPolicy;
  shuffle_items?: boolean;
  shuffle_options?: boolean;
}

export interface AddAssessmentItemRequest {
  problem_id: string;
  problem_revision_id?: string | null;
  ordinal?: number;
  max_points: number;
  policy_overrides?: Record<string, unknown>;
}

export interface AssessmentCollaboration {
  manage: boolean;
  review: boolean;
}

export const assessmentsApi = {
  collaboration: (signal: AbortSignal) =>
    apiClient.get<AssessmentCollaboration>('/api/v1/assessments/collaboration', { signal }),

  list: (params: { after?: string; limit?: number; view?: keyof AssessmentCollaboration } = {}) => {
    const qs = new URLSearchParams();
    if (params.view) qs.set('view', params.view);
    if (params.after) qs.set('after', params.after);
    if (params.limit && params.limit > 0) qs.set('limit', String(params.limit));
    const q = qs.toString();
    return apiClient.get<ListAssessmentsResponse>(`/api/v1/assessments${q ? `?${q}` : ''}`);
  },

  create: (body: CreateAssessmentRequest) =>
    apiClient.post<{ assessment: AssessmentSummary }>('/api/v1/assessments', body),

  get: (assessmentId: string) =>
    apiClient.get<AssessmentDetailResponse>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}`,
    ),

  update: (
    assessmentId: string,
    body: { shuffle_items?: boolean; shuffle_options?: boolean },
  ) =>
    apiClient.patch<{ assessment: AssessmentSummary }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}`,
      body,
    ),

  close: (assessmentId: string) =>
    apiClient.post<void>(`/api/v1/assessments/${encodeURIComponent(assessmentId)}/close`, {}),

  listMembers: (assessmentId: string) =>
    apiClient.get<{ members: AssessmentMember[] }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/members`,
    ),

  grantMember: (assessmentId: string, userId: string, role: AssessmentRole) =>
    apiClient.post<{ member: AssessmentMember }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/members`,
      { user_id: userId, role },
    ),

  revokeMember: (assessmentId: string, userId: string, role: AssessmentRole) =>
    apiClient.delete<void>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/members/${encodeURIComponent(userId)}?role=${encodeURIComponent(role)}`,
    ),

  addItem: (assessmentId: string, body: AddAssessmentItemRequest) =>
    apiClient.post<{ item: AssessmentItem }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/items`,
      body,
    ),

  updateItem: (
    assessmentId: string,
    itemId: string,
    body: { policy_overrides: Record<string, unknown> },
  ) =>
    apiClient.patch<{ item: AssessmentItem }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/items/${encodeURIComponent(itemId)}`,
      body,
    ),

  getItemRevision: (assessmentId: string, itemId: string, view: 'solve' | 'review', signal?: AbortSignal) =>
    apiClient.get<AssessmentItemRevisionResponse>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/items/${encodeURIComponent(itemId)}/revision${view === 'solve' ? '?view=solve' : ''}`,
      { signal },
    ),

  join: (assessmentId: string, inviteCode = '') =>
    apiClient.post<{ joined: boolean }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/join`,
      { invite_code: inviteCode },
    ),

  progress: (assessmentId: string, signal: AbortSignal) =>
    apiClient.get<{ attempt_id: string; answered: Record<string, number> }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/progress`, { signal },
    ),

  startAttempt: (assessmentId: string) =>
    apiClient.post<{ attempt: AssessmentAttempt }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/attempts`,
      {},
    ),

  createSubmission: (
    assessmentId: string,
    itemId: string,
    payload: AnswerPayload,
    attemptId?: string,
  ) =>
    apiClient.post<CreateSubmissionResponse>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/items/${encodeURIComponent(itemId)}/submissions`,
      {
        answer_payload: payload,
        assessment_attempt_id: attemptId || undefined,
      },
    ),

  listSubmissions: (assessmentId: string, after?: string) => {
    const qs = after ? `?after=${encodeURIComponent(after)}` : '';
    return apiClient.get<ListSubmissionsResponse>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/submissions${qs}`,
    );
  },

  getGradebook: (assessmentId: string) =>
    apiClient.get<{ scores: AssessmentItemScore[] }>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/gradebook`,
    ),

  rebuildGradebook: (assessmentId: string) =>
    apiClient.post<void>(
      `/api/v1/assessments/${encodeURIComponent(assessmentId)}/gradebook/rebuild`,
      {},
    ),

  listReviews: (evaluationId: string, memberId?: string) => {
    const qs = memberId ? `?member_id=${encodeURIComponent(memberId)}` : '';
    return apiClient.get<{ reviews: ReviewRecord[] }>(
      `/api/v1/evaluations/${encodeURIComponent(evaluationId)}/reviews${qs}`,
    );
  },

  createReview: (evaluationId: string, body: CreateReviewRequest) =>
    apiClient.post<{ review: ReviewRecord }>(
      `/api/v1/evaluations/${encodeURIComponent(evaluationId)}/reviews`,
      body,
    ),

  rejudgeSubmission: (submissionId: string, body: RejudgeRequest) =>
    apiClient.post<{ evaluation: EvaluationView }>(
      `/api/v1/submissions/${encodeURIComponent(submissionId)}/rejudge`,
      body,
    ),

  createRejudgeBatch: (body: RejudgeBatchRequest) =>
    apiClient.post<{ batch: RejudgeBatchView }>('/api/v1/rejudge-batches', body),

  getRejudgeBatch: (batchId: string) =>
    apiClient.get<{ batch: RejudgeBatchView }>(
      `/api/v1/rejudge-batches/${encodeURIComponent(batchId)}`,
    ),
};
