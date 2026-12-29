import type { ManualGrading, SubjectivePublicConfig } from '../types/api';

export interface SubjectiveDraft extends Partial<SubjectivePublicConfig>, Record<string, unknown> {
  auto_title?: boolean;
  show_reference_in_practice?: boolean;
  manual_grading?: ManualGrading;
}

export function validPoints(points: number): boolean {
  return Number.isFinite(points) && points >= 0 && Math.round(points * 100) / 100 === points;
}

export const answerModeLabels = {
  online: 'authoring.subjective.online',
  mixed: 'authoring.subjective.mixed',
} as const;

export function subjectiveIssue(config: SubjectiveDraft, title: string, stem: string) {
  if (!stem.trim()) return 'authoring.subjective.missingStem';
  if (!title.trim()) return 'authoring.subjective.missingTitle';
  if (!config.answer_mode || !config.manual_grading?.mode) return 'authoring.subjective.invalidRules';
  const { mode, max_points } = config.manual_grading;
  if (mode === 'holistic' && (!max_points || !validPoints(max_points))) return 'authoring.subjective.invalidMax';
  return null;
}
