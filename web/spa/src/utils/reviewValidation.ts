import type { AssessmentRole, GlobalRole, ReviewScoreItem, ShortAnswerRubricItem } from '../types/api';

export interface RubricValidationResult {
  valid: boolean;
  sum: number;
  maxTotal: number;
  expectedNormalized: number | null;
  diff: number;
  itemErrors: Record<string, 'out_of_range' | 'invalid'>;
  mismatch: boolean;
}

const TOLERANCE = 1e-6;

/**
 * Validates that per-item Rubric scores are within [0, max_points] and that their
 * normalized sum (sum / maxTotal) matches the Review Record's `normalized_score`.
 */
export function validateRubricConsistency(
  rubric: ShortAnswerRubricItem[],
  items: ReviewScoreItem[],
  normalizedScore: number,
): RubricValidationResult {
  const itemErrors: Record<string, 'out_of_range' | 'invalid'> = {};
  if (rubric.length === 0) {
    const scoreValid = Number.isFinite(normalizedScore) && normalizedScore >= 0 && normalizedScore <= 1;
    return {
      valid: scoreValid,
      sum: 0,
      maxTotal: 0,
      expectedNormalized: null,
      diff: 0,
      itemErrors,
      mismatch: false,
    };
  }

  const byId = new Map(items.map((item) => [item.score_item_id, item]));
  let sum = 0;
  let maxTotal = 0;

  for (const r of rubric) {
    maxTotal += r.max_points;
    const entry = byId.get(r.id);
    if (!entry || !Number.isFinite(entry.score)) {
      itemErrors[r.id] = 'invalid';
      continue;
    }
    if (entry.score < 0 || entry.score > r.max_points) {
      itemErrors[r.id] = 'out_of_range';
      continue;
    }
    sum += entry.score;
  }

  const expectedNormalized = maxTotal > 0 ? sum / maxTotal : null;
  const hasItemErrors = Object.keys(itemErrors).length > 0;
  const scoreInRange =
    Number.isFinite(normalizedScore) && normalizedScore >= 0 && normalizedScore <= 1;
  const diff =
    expectedNormalized !== null && Number.isFinite(normalizedScore)
      ? Math.abs(expectedNormalized - normalizedScore)
      : 1;
  const mismatch = !hasItemErrors && expectedNormalized !== null && diff > TOLERANCE;

  return {
    valid: !hasItemErrors && scoreInRange && !mismatch,
    sum,
    maxTotal,
    expectedNormalized,
    diff,
    itemErrors,
    mismatch,
  };
}

/**
 * Ticket 05 / FP-6 rule: `waive_late_penalty` is ONLY visible and usable by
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
