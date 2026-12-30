import type { SubmissionView, Verdict } from '../types/api';
import { apiClient } from './client';

export interface PendingAssessment {
  id: string;
  title: string;
  deadline: string;
  started: boolean;
  duration_seconds: number | null;
}

export interface Feedback extends Pick<SubmissionView, 'id' | 'problem_id' | 'created_at' | 'effective_points'
  | 'effective_normalized_score' | 'scored_portion' | 'has_review_record' | 'rejudge_in_progress'> {
  title: string;
  effective_verdict: Verdict;
  max_points?: number;
}

interface RecentPractice {
  id: string;
  title: string;
  slug: string;
}

interface MaintainedProblem {
  id: string;
  title: string;
  slug: string | null;
  updated_at: string;
}

interface ManagedAssessment {
  id: string;
  title: string;
  recent_at: string;
}

interface TeachingAssessment {
  id: string;
  title: string;
  manage: boolean;
  pending: number;
}

export const homeApi = {
  management: async (signal: AbortSignal) =>
    (await apiClient.get<{ assessments: ManagedAssessment[] }>('/api/v1/home/management', { signal })).assessments,
  maintenance: async (signal: AbortSignal) =>
    (await apiClient.get<{ problems: MaintainedProblem[] }>('/api/v1/home/maintenance', { signal })).problems,
  teaching: async (signal: AbortSignal) =>
    (await apiClient.get<{ assessments: TeachingAssessment[] }>('/api/v1/home/teaching', { signal })).assessments,
  assessments: async (signal: AbortSignal) =>
    (await apiClient.get<{ assessments: PendingAssessment[] }>('/api/v1/home/assessments', { signal })).assessments,
  feedback: async (signal: AbortSignal) =>
    (await apiClient.get<{ feedback: Feedback[] }>('/api/v1/home/feedback', { signal })).feedback,
  practice: async (signal: AbortSignal) =>
    (await apiClient.get<{ problems: RecentPractice[] }>('/api/v1/home/practice', { signal })).problems,
};
