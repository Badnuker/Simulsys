import type { ManualGrading, SubjectiveRubricItem } from '../types/api';
import { validPoints } from './subjectiveAuthoring';
import type { SubjectiveIssue } from './subjectivePublish';

export function newScoreItem(max_points: number | null = null): SubjectiveRubricItem {
  const id = crypto.getRandomValues(new Uint32Array(4)).join('-');
  return { id, label: '', max_points };
}

export function rubricMaximum(items: SubjectiveRubricItem[]) {
  return items.reduce((sum, item) => sum + Math.round((item.max_points ?? 0) * 100), 0) / 100;
}

export function rubricIssues(grading: ManualGrading): SubjectiveIssue[] {
  const issues: SubjectiveIssue[] = [];
  if (!grading.rubric?.length) {
    issues.push({ tab: 'grading', field: 'add-item', message: 'authoring.subjective.needItem' });
  }
  grading.rubric?.forEach((item, index) => {
    const itemNumber = index + 1;
    if (!item.label?.trim()) {
      issues.push({ tab: 'grading', field: 'item-name-' + index, itemNumber,
        label: 'authoring.subjective.itemName', message: 'authoring.subjective.needName' });
    }
    if (!item.max_points || !validPoints(item.max_points)) {
      issues.push({ tab: 'grading', field: 'item-points-' + index, itemNumber,
        label: 'authoring.subjective.itemMaximum', message: 'authoring.subjective.invalidMax' });
    }
  });
  if (grading.rubric_visibility && grading.rubric_visibility !== 'hidden') {
    issues.push({ tab: 'grading', field: 'rubric_visibility', warning: true, message: 'authoring.subjective.clues' });
  }
  return issues;
}

export const disclosureLabels = {
  hidden: 'authoring.subjective.hiddenItems',
  names: 'authoring.subjective.namesOnly',
  points: 'authoring.subjective.namesAndPoints',
} as const;
