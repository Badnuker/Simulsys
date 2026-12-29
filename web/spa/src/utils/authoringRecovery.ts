import type { DirectCaseData } from './codingAuthoring';
import type { ProblemAuthoringDetail } from '../types/api';

export interface CaseReorderCheckpoint {
  config: Record<string, unknown>;
  directData: DirectCaseData;
  baseline: DirectCaseData;
  // For each surviving row, the original position before the first remap; 0 means newly added.
  origins: number[];
}

export interface AuthoringRecovery {
  version?: number;
  digest?: string | null;
  title: string;
  slug: string;
  visibility: 'public' | 'private';
  statement: string;
  config: Record<string, unknown>;
  jsonText: string;
  jsonError: string | null;
  directData: DirectCaseData;
  baseline: DirectCaseData;
  sources: number[] | null;
  reorder: CaseReorderCheckpoint | null;
}

function sameJsonValue(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (!a || !b || typeof a !== 'object' || typeof b !== 'object') return false;
  if (Array.isArray(a) || Array.isArray(b)) {
    return Array.isArray(a) && Array.isArray(b) && a.length === b.length && a.every((v, i) => sameJsonValue(v, b[i]));
  }
  const aObj = a as Record<string, unknown>;
  const bObj = b as Record<string, unknown>;
  const aKeys = Object.keys(aObj).filter((k) => aObj[k] !== undefined);
  const bKeys = Object.keys(bObj).filter((k) => bObj[k] !== undefined);
  return aKeys.length === bKeys.length && aKeys.every((k) => sameJsonValue(aObj[k], bObj[k]));
}

function draftKey(user: string, problem: string) {
  return `simulsys.authoring-recovery.v1:${user}:${problem}`;
}

function parseBackup(raw: string | null): AuthoringRecovery | null {
  if (raw === null) return null;
  const data: AuthoringRecovery = JSON.parse(raw);
  if (!data || typeof data.title !== 'string' || typeof data.statement !== 'string' ||
    !data.config || typeof data.config !== 'object' || Array.isArray(data.config)) {
    throw new Error('Invalid draft backup');
  }
  return data;
}

export function matchesSavedDraft(detail: ProblemAuthoringDetail, data: AuthoringRecovery) {
  return (
    data.title === detail.title && data.slug === (detail.slug ?? '') && data.visibility === detail.visibility &&
    data.statement === (detail.statement_md ?? '') && !data.jsonError && !data.sources &&
    sameJsonValue(data.config, detail.draft_config ?? {}) &&
    Object.keys(data.directData).every((path) => data.directData[path].input === data.baseline[path]?.input &&
      data.directData[path].output === data.baseline[path]?.output)
  );
}

export function readAuthoringRecovery(user: string, problem: string) {
  const key = draftKey(user, problem);
  let previous = localStorage.getItem(key);
  return {
    data: parseBackup(previous),
    write(data: AuthoringRecovery | null) {
      // Another tab can write a newer backup while this editor is waiting for a save.
      if (localStorage.getItem(key) !== previous) return false;
      const next = data && JSON.stringify(data);
      if (previous === next) return true;
      if (next === null) localStorage.removeItem(key);
      else localStorage.setItem(key, next);
      previous = next;
      return true;
    },
  };
}

export function downloadAuthoringRecovery(data: AuthoringRecovery) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }));
  const link = document.createElement('a');
  link.href = url;
  link.download = 'unsaved-problem-draft.json';
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
