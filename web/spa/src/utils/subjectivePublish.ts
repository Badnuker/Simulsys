import type { TranslationKey } from '../i18n';
import { rubricIssues } from './rubric';
import { allowsFiles, extensionPattern, fileFields, requirementLabels, type AttachmentLimits } from './answerFiles';
import { validPoints, type SubjectiveDraft } from './subjectiveAuthoring';

export interface SubjectiveIssue {
  tab: 'content' | 'answer' | 'grading';
  field: string;
  label?: TranslationKey;
  itemNumber?: number;
  message: TranslationKey;
  warning?: boolean;
}

export function subjectiveIssues(config: SubjectiveDraft, title: string, stem: string, visibility: 'public' | 'private', platform?: AttachmentLimits | null) {
  const issues: SubjectiveIssue[] = [];
  if (!title.trim()) issues.push({ tab: 'content', field: 'title', label: 'authoring.fieldTitle', message: 'authoring.subjective.missingTitle' });
  if (!stem.trim()) issues.push({ tab: 'content', field: 'stem', label: 'authoring.subjective.stem', message: 'authoring.subjective.missingStem' });
  if (!config.answer_mode) issues.push({ tab: 'answer', field: 'answer_mode', label: 'authoring.subjective.mode', message: 'authoring.subjective.invalidRules' });
  if (config.answer_mode === 'online' || config.answer_mode === 'mixed') {
    const { min_words: min, max_words: max } = config;
    const invalidMin = min != null && (!Number.isSafeInteger(min) || min <= 0);
    if (invalidMin) {
      issues.push({ tab: 'answer', field: 'min_words', label: 'authoring.subjective.minimumWords', message: 'authoring.subjective.invalidBounds' });
    }
    if (max != null && (!Number.isSafeInteger(max) || max <= 0 || (!invalidMin && min != null && min > max))) {
      issues.push({ tab: 'answer', field: 'max_words', label: 'authoring.subjective.maximumWords', message: 'authoring.subjective.invalidBounds' });
    }
  }
  if (allowsFiles(config)) {
    if (config.answer_mode === 'mixed' && config.mixed_requirement != null && !Object.hasOwn(requirementLabels, config.mixed_requirement)) {
      issues.push({ tab: 'answer', field: 'mixed_requirement', label: 'answerFiles.required', message: 'authoring.subjective.invalidRules' });
    }
    if (config.allowed_extensions?.some(ext => !extensionPattern.test(ext))) {
      issues.push({ tab: 'answer', field: 'allowed_extensions', label: 'answerFiles.custom', message: 'answerFiles.invalidExtension' });
    }
    for (const [field, label, limit, unit] of fileFields) {
      const value = config[field];
      if (value == null) continue;
      if (!Number.isInteger(value) || value <= 0) {
        issues.push({ tab: 'answer', field, label, message: 'answerFiles.invalidLimit' });
      } else if (platform && value * unit > platform[limit]) {
        issues.push({ tab: 'answer', field, label, message: 'answerFiles.platformExceeded' });
      }
    }
  }
  const grading = config.manual_grading;
  if (grading?.mode === 'analytic') issues.push(...rubricIssues(grading));
  if (!grading?.mode) issues.push({ tab: 'grading', field: 'grading_mode', label: 'authoring.subjective.grading', message: 'authoring.subjective.invalidRules' });
  if (grading?.mode === 'holistic' && (!grading.max_points || !validPoints(grading.max_points))) {
    issues.push({ tab: 'grading', field: 'max_points', label: 'authoring.subjective.maximum', message: 'authoring.subjective.invalidMax' });
  }
  if ((visibility === 'public' || config.show_reference_in_practice) && !grading?.reference_answer_md?.trim()) {
    issues.push({ tab: 'grading', field: 'reference', message: 'authoring.subjective.noPracticeReference', warning: true });
  }
  return issues;
}
