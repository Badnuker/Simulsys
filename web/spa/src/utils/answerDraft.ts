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

export interface StoredDraft {
  key: string;
  raw: string;
}

export type UnsavedDrafts = Map<string, { edits: AnswerDraft; stored: StoredDraft | null }>;

function readDraft(key: string, group: boolean, legacy: boolean) {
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
  return validateDraft(draft) ? { edits: draft, stored: { key, raw } } : null;
}

function draftAddress({ userId, assessment, problemId }: DraftScope, revisionId: string) {
  const resource = assessment ? `assessment:${assessment.assessmentId}:item:${assessment.itemId}` : `problem:${problemId}`;
  return `${resource}:rev:${revisionId}:user:${userId}${assessment ? ':' : ''}`;
}

// Navigation flags by themselves are not a draft to hand in.
export function hasAnswerEdits(edits: AnswerDraft) {
  return !!(edits.content || edits.attachments || edits.group?.files || (edits.group && Object.keys(edits.group.answers).length));
}

export interface AssessmentDraftScope extends DraftScope {
  userId: string;
  assessment: Required<NonNullable<DraftScope['assessment']>>;
}

export function assessmentDraftScope(item: AssessmentItem, attempt: AssessmentAttempt): AssessmentDraftScope {
  return {
    userId: attempt.user_id, problemId: item.problem_id,
    assessment: { assessmentId: item.assessment_id, itemId: item.id, revisionId: item.problem_revision_id, attemptId: attempt.id },
  };
}

export function savedAssessmentDraft(scope: AssessmentDraftScope, drafts: UnsavedDrafts) {
  const base = PREFIX + draftAddress(scope, scope.assessment.revisionId);
  const key = base + scope.assessment.attemptId;
  // Claim failed pre-start writes before any asynchronous restore. The editor
  // and unattended hand-in must both see the same edits, in this attempt only.
  const unbound = drafts.get(base);
  if (unbound) drafts.delete(base);
  const pending = drafts.get(key);
  if (pending) return hasAnswerEdits(pending.edits);
  try {
    const scoped = readDraft(key, false, false);
    if (scoped) return hasAnswerEdits(scoped.edits);
    if (!unbound) {
      const saved = readDraft(base, false, false);
      return saved && hasAnswerEdits(saved.edits);
    }
  } catch {
    // A failed read must not hide in-memory edits.
  }
  if (!unbound) return false;
  drafts.set(key, unbound);
  return hasAnswerEdits(unbound.edits);
}

// Bind an unstarted item's draft exactly once, after the server confirms the item and revision.
// Existing scoped work wins. No attempt ever reads a different attempt's storage.
export function openAnswerDraft({ userId, assessment, problemId }: DraftScope, revision: ProblemRevisionPublic, drafts: UnsavedDrafts) {
  if (!userId) return { key: null, edits: null, stored: null };
  const group = revision.problem_kind === 'group';
  const base = draftAddress({ userId, assessment, problemId }, revision.id);
  const address = base + (assessment?.attemptId ?? '');
  const key = PREFIX + address;
  const pending = drafts.get(key);
  if (pending) return { key, ...pending };
  try {
    const saved = readDraft(key, group, false);
    if (saved) return { key, ...saved };
    // Upgrade existing unsubmitted drafts without confusing third-party content named
    // "attachments" or "content" with the new envelope.
    const old = group ? 'simulsys.group_answer_draft.v1:' : 'simulsys.answer_draft.v1:';
    const sources = [old + address];
    if (assessment?.attemptId) sources.push(PREFIX + base, old + base);
    for (const source of sources) {
      const draft = readDraft(source, group, source.startsWith(old));
      if (!draft) continue;
      // A full storage area can still hold the original. Keep that exact backup
      // until the attempt write or submission succeeds, never claim the new key.
      const stored = saveAnswerDraft(key, draft.edits, draft.stored) ?? draft.stored;
      return { key, edits: draft.edits, stored };
    }
  } catch {
    // An unavailable storage area or malformed local data must not block the paper.
  }
  return { key, edits: null, stored: null };
}

export function saveAnswerDraft(key: string, edits: AnswerDraft, previous: StoredDraft | null): StoredDraft | null {
  try {
    const raw = JSON.stringify(edits);
    window.localStorage.setItem(key, raw);
    if (previous && previous.key !== key) clearAnswerDraft(previous);
    return { key, raw };
  } catch {
    return null;
  }
}

export function clearAnswerDraft({ key, raw }: StoredDraft): void {
  try {
    if (window.localStorage.getItem(key) === raw) window.localStorage.removeItem(key);
  } catch {
    // Storage can be disabled by the browser while an answer is open.
  }
}
