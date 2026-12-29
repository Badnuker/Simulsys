import type { ManualGrading, ScoringLevel, SubjectiveRubricItem } from '../types/api';
import { validPoints } from './subjectiveAuthoring';
import type { SubjectiveIssue } from './subjectivePublish';

function rubricId() {
  return crypto.getRandomValues(new Uint32Array(4)).join('-');
}

export function newScoreItem(max_points: number | null = null, label = ''): SubjectiveRubricItem {
  return { id: rubricId(), label, max_points };
}

export function newLevel(label = '', score: number | null = null): ScoringLevel {
  return { id: rubricId(), label, score };
}

export function copyLevel(level: ScoringLevel, score = level.score): ScoringLevel {
  return { ...level, id: rubricId(), score };
}

// Scale in whole hundredths; ties round up even for decimal maxima such as 3.01.
export function scaleLevelScore(score: number, from: number, to: number) {
  const source = BigInt(Math.round(from * 100));
  const product = BigInt(Math.round(score * 100)) * BigInt(Math.round(to * 100));
  return Number((product + source / 2n) / source) / 100;
}

export function descendingScore(a: ScoringLevel, b: ScoringLevel) {
  return (b.score ?? -Infinity) - (a.score ?? -Infinity);
}

// Imported drafts may not be in score order. Keep the authored order for ties.
export function orderedLevels(levels: ScoringLevel[]) {
  for (let i = 1; i < levels.length; i++) {
    if (descendingScore(levels[i - 1], levels[i]) > 0) return levels.slice().sort(descendingScore);
  }
  return levels;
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
    if (!item.levels_enabled) return;
    if (!item.levels?.length) {
      issues.push({ tab: 'grading', field: `add-level-${index}`, itemNumber,
        label: 'authoring.subjective.itemName', message: 'authoring.subjective.needLevel' });
      return;
    }
    const names = new Set<string>();
    orderedLevels(item.levels).forEach((level, row) => {
      const name = level.label?.trim();
      if (!name || names.has(name)) {
        issues.push({ tab: 'grading', field: `level-name-${index}-${row}`, itemNumber,
          label: 'authoring.subjective.levelName', message: 'authoring.subjective.uniqueLevel' });
      }
      names.add(name);
      if (level.score == null || !validPoints(level.score) || (item.max_points != null && level.score > item.max_points)) {
        issues.push({ tab: 'grading', field: `level-score-${index}-${row}`, itemNumber,
          label: 'authoring.subjective.levelScore', message: 'authoring.subjective.invalidScore' });
      }
    });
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
