import type { ValidateFunction } from 'ajv';
import type { AnswerAttachment, ProblemRevisionPublic } from '../types/api';
import type { GroupDraftState } from './groupSolving';
import { createAjv } from './jsonSchemaValidator';

export interface DraftScope {
  problemId: string;
  userId?: string;
  assessment?: { assessmentId: string; itemId: string; revisionId: string; attemptId?: string };
}

// Absent fields inherit from the last submission. Empty content and [] are explicit clears.
// In particular, a flagged member need not have an entry in group.answers.
export interface AnswerDraft {
  content?: Record<string, unknown>;
  group?: GroupDraftState;
  attachments?: AnswerAttachment[];
}

const PREFIX = 'simulsys.answer_draft.v2:';

let validateDraft: ValidateFunction<AnswerDraft> | undefined;

function readDraft(key: string, group: boolean, legacy: boolean): AnswerDraft | null {
  const raw = window.localStorage.getItem(key);
  if (!raw) return null;
  const data: unknown = JSON.parse(raw);
  const draft = legacy ? (group ? { group: data } : { content: data }) : data;
  validateDraft ??= createAjv().compile<AnswerDraft>({
    type: 'object',
    properties: {
      content: { type: 'object' },
      group: {
        type: 'object', required: ['answers', 'flagged'],
        properties: {
          answers: { type: 'object', additionalProperties: { type: 'object' } },
          flagged: { type: 'array', items: { type: 'string' } },
        },
      },
      attachments: {
        type: 'array', items: {
          type: 'object', required: ['name', 'sha256', 'size_bytes'],
          properties: { name: { type: 'string' }, sha256: { type: 'string' }, size_bytes: { type: 'integer', minimum: 0 } },
        },
      },
    },
  });
  return validateDraft(draft) ? draft : null;
}

// Bind an unstarted item's draft exactly once, after the server confirms the item and revision.
// Existing scoped work wins. No attempt ever reads a different attempt's storage.
export function openAnswerDraft({ userId, assessment, problemId }: DraftScope, revision: ProblemRevisionPublic) {
  if (!userId) return { key: null, edits: null };
  const group = revision.problem_kind === 'group';
  const resource = assessment ? `assessment:${assessment.assessmentId}:item:${assessment.itemId}` : `problem:${problemId}`;
  const base = `${resource}:rev:${revision.id}:user:${userId}${assessment ? ':' : ''}`;
  const address = base + (assessment?.attemptId ?? '');
  const key = PREFIX + address;
  try {
    const saved = readDraft(key, group, false);
    if (saved) return { key, edits: saved };
    // Upgrade existing unsubmitted drafts without confusing third-party content named
    // "attachments" or "content" with the new envelope.
    const old = group ? 'simulsys.group_answer_draft.v1:' : 'simulsys.answer_draft.v1:';
    const sources = [old + address];
    if (assessment?.attemptId) sources.push(PREFIX + base, old + base);
    for (const source of sources) {
      const edits = readDraft(source, group, source.startsWith(old));
      if (!edits) continue;
      if (saveAnswerDraft(key, edits)) clearAnswerDraft(source);
      return { key, edits };
    }
  } catch {
    // An unavailable storage area or malformed local data must not block the paper.
  }
  return { key, edits: null };
}

export function saveAnswerDraft(key: string, edits: AnswerDraft): boolean {
  try {
    window.localStorage.setItem(key, JSON.stringify(edits));
    return true;
  } catch {
    return false;
  }
}

export function clearAnswerDraft(key: string): void {
  try {
    window.localStorage.removeItem(key);
  } catch {
    // Storage can be disabled by the browser while an answer is open.
  }
}
