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
  file: 'answerFiles.file',
  mixed: 'authoring.subjective.mixed',
} as const;
