import type { AssessmentRole, CreateReviewRequest, GlobalRole, ManualGrading, ReviewKind, ReviewScoreItem } from '../types/api';
import { rubricMaximum } from './rubric';
import { validPoints } from './subjectiveAuthoring';

export interface ReviewScoreDraft {
  total: string;
  // Draft-only identity, never inferred from score or copied into the review payload.
  items: Record<string, { score?: string; comment?: string; levelId?: string }>;
}

export interface ReviewScoreResult {
  maximum: number;
  sum: number;
  rate: number | null;
  issues: Map<string, 'ungraded' | 'invalid'>;
  payload: Pick<CreateReviewRequest, 'score' | 'normalized_score' | 'score_item_scores'> | null;
}

function reviewMaximum(grading?: ManualGrading): number {
  if (grading?.mode === 'analytic') return rubricMaximum(grading.rubric ?? []);
  if (grading?.mode === 'holistic') return grading.max_points ?? 0;
  return 1;
}

export function startReviewScore(grading?: ManualGrading, earned?: number | null): ReviewScoreDraft {
  const total = earned == null ? '' : grading?.mode
    ? String(Math.round(earned * reviewMaximum(grading) * 100) / 100) : String(earned);
  return { total, items: {} };
}

export function reviewScore(grading: ManualGrading | undefined, kind: ReviewKind, draft: ReviewScoreDraft): ReviewScoreResult {
  const maximum = reviewMaximum(grading);
  const issues = new Map<string, 'ungraded' | 'invalid'>();
  if (kind === 'initial_review' && grading?.mode === 'analytic') {
    const detail: ReviewScoreItem[] = [];
    let cents = 0;
    for (const item of grading.rubric ?? []) {
      const entry = draft.items[item.id];
      const score = Number(entry?.score);
      if (!entry?.score) {
        issues.set(item.id, 'ungraded');
      } else if (!validPoints(score) || !item.max_points || score > item.max_points) {
        issues.set(item.id, 'invalid');
      } else {
        cents += Math.round(score * 100);
        detail.push({ score_item_id: item.id, score, max_score: item.max_points, comment: entry.comment ?? '' });
      }
    }
    const rate = !issues.size && maximum > 0 ? cents / Math.round(maximum * 100) : null;
    return { maximum, sum: cents / 100, issues, rate,
      payload: rate == null ? null : { normalized_score: rate, score_item_scores: detail } };
  }
  const score = Number(draft.total);
  const valid = draft.total !== '' && maximum > 0 && score >= 0 && score <= maximum && (!grading?.mode || validPoints(score));
  const rate = valid ? score / maximum : null;
  return { maximum, sum: score, issues, rate,
    payload: rate == null ? null : grading?.mode === 'holistic' ? { score } : { normalized_score: rate } };
}

/**
 * `waive_late_penalty` is ONLY visible and usable by
 * `Admin` or an `Assessment Manager` of the target Assessment.
 * Non-manager `Assessment Grader` and `Student` MUST NOT see or submit it.
 */
export function canWaiveLatePenalty(
  globalRole: GlobalRole | undefined,
  assessmentRoles: readonly AssessmentRole[] | undefined,
): boolean {
  if (globalRole === 'admin') {
    return true;
  }
  return Boolean(assessmentRoles?.includes('manager'));
}
