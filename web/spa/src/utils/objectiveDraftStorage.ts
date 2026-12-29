import { hasNonEmptyAnswerContent } from './objectiveProgress';

const DRAFT_STORAGE_PREFIX = 'simulsys.answer_draft.v1:';

export function buildFreePracticeDraftKey(problemId: string, revisionId: string): string {
  return `${DRAFT_STORAGE_PREFIX}problem:${problemId}:rev:${revisionId}`;
}

export function buildAssessmentDraftKey(
  assessmentId: string,
  itemId: string,
  revisionId: string,
): string {
  return `${DRAFT_STORAGE_PREFIX}assessment:${assessmentId}:item:${itemId}:rev:${revisionId}`;
}

export function loadLocalAnswerDraft(storageKey: string): Record<string, unknown> | null {
  try {
    const raw = window.localStorage.getItem(storageKey);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null;
    }
    return parsed as Record<string, unknown>;
  } catch {
    return null;
  }
}

export function saveLocalAnswerDraft(storageKey: string, content: Record<string, unknown>): void {
  try {
    if (!hasNonEmptyAnswerContent(content)) {
      window.localStorage.removeItem(storageKey);
      return;
    }
    window.localStorage.setItem(storageKey, JSON.stringify(content));
  } catch {
    // Ignore storage quota or restricted storage errors.
  }
}

export function clearLocalAnswerDraft(storageKey: string): void {
  try {
    window.localStorage.removeItem(storageKey);
  } catch {
    // Ignore storage errors.
  }
}
