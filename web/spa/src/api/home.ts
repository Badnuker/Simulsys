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

export const homeApi = {
  assessments: async (signal: AbortSignal) =>
    (await apiClient.get<{ assessments: PendingAssessment[] }>('/api/v1/home/assessments', { signal })).assessments,
  feedback: async (signal: AbortSignal) =>
    (await apiClient.get<{ feedback: Feedback[] }>('/api/v1/home/feedback', { signal })).feedback,
  practice: async (signal: AbortSignal) =>
    (await apiClient.get<{ problems: RecentPractice[] }>('/api/v1/home/practice', { signal })).problems,
};
