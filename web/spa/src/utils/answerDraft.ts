import type { ValidateFunction } from 'ajv';
import type { AnswerAttachment, AssessmentAttempt, AssessmentItem, ProblemRevisionPublic } from '../types/api';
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
    definitions: { files: {
      type: 'array', items: {
        type: 'object', required: ['name', 'sha256', 'size_bytes'],
        properties: { name: { type: 'string' }, sha256: { type: 'string' }, size_bytes: { type: 'integer', minimum: 0 } },
      },
    } },
    properties: {
      content: { type: 'object' },
      group: {
        type: 'object', required: ['answers', 'flagged'],
        properties: {
          files: { type: 'object', additionalProperties: { $ref: '#/definitions/files' } },
          answers: { type: 'object', additionalProperties: { type: 'object' } },
          flagged: { type: 'array', items: { type: 'string' } },
        },
      },
      attachments: { $ref: '#/definitions/files' },
    },
  });
  return validateDraft(draft) ? draft : null;
}

function draftAddress({ userId, assessment, problemId }: DraftScope, revisionId: string) {
  const resource = assessment ? `assessment:${assessment.assessmentId}:item:${assessment.itemId}` : `problem:${problemId}`;
  return `${resource}:rev:${revisionId}:user:${userId}${assessment ? ':' : ''}`;
}

// Navigation flags by themselves are not a draft to hand in.
export function hasAnswerEdits(edits: AnswerDraft) {
  return !!(edits.content || edits.attachments || edits.group?.files || (edits.group && Object.keys(edits.group.answers).length));
}

export function savedAssessmentDraft(item: AssessmentItem, attempt: AssessmentAttempt) {
  const base = draftAddress({ userId: attempt.user_id, problemId: item.problem_id,
    assessment: { assessmentId: item.assessment_id, itemId: item.id, revisionId: item.problem_revision_id },
  }, item.problem_revision_id);
  try {
    const edits = readDraft(PREFIX + base + attempt.id, false, false) ?? readDraft(PREFIX + base, false, false);
    return edits && hasAnswerEdits(edits);
  } catch {
    // The open workspace still has its in-memory edits if storage is unavailable.
  }
}

// Bind an unstarted item's draft exactly once, after the server confirms the item and revision.
// Existing scoped work wins. No attempt ever reads a different attempt's storage.
export function openAnswerDraft({ userId, assessment, problemId }: DraftScope, revision: ProblemRevisionPublic) {
  if (!userId) return { key: null, edits: null };
  const group = revision.problem_kind === 'group';
  const base = draftAddress({ userId, assessment, problemId }, revision.id);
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

export function clearAnswerDraft(key: string, expected?: string): void {
  try {
    if (expected !== undefined && window.localStorage.getItem(key) !== expected) return;
    window.localStorage.removeItem(key);
  } catch {
    // Storage can be disabled by the browser while an answer is open.
  }
}
