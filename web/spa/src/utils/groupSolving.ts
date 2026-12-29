import { extractAllowedLanguages } from '../components/widgets/AnswerInputRenderer';
import type {
  GroupRevisionMemberPublicView,
  PluginUIDescriptor,
} from '../types/api';
import { computeObjectiveAnswerProgress } from './objectiveProgress';
import { isObjectivePlugin } from './pluginPresentation';

export interface GroupDraftState {
  answers: Record<string, Record<string, unknown>>;
  flagged: string[];
}

export function descriptorKey(pluginId: string, pluginVersion: string): string {
  return `${pluginId}@${pluginVersion}`;
}

export function isPureObjectiveGroup(
  members: GroupRevisionMemberPublicView[] | undefined | null,
): boolean {
  if (!members || members.length === 0) return false;
  return members.every((m) => isObjectivePlugin(m.plugin_id));
}

export function isHeavyOrCustomSlotMember(
  member: GroupRevisionMemberPublicView,
  descriptor: PluginUIDescriptor | null | undefined,
): boolean {
  if (descriptor?.ui_slots?.answer_input) {
    return true;
  }
  const widget = descriptor?.ui_schema?.answer_input?.widget;
  if (widget === 'code_editor') {
    return true;
  }
  if (isObjectivePlugin(member.plugin_id)) return false;
  return widget !== 'form' && widget !== 'markdown_editor' && Boolean(widget);
}

export function buildInitialMemberAnswer(
  member: Pick<GroupRevisionMemberPublicView, 'public_problem_config'>,
  descriptor: PluginUIDescriptor | null | undefined,
): Record<string, unknown> {
  const widget = descriptor?.ui_schema?.answer_input?.widget;
  if (widget === 'code_editor') {
    const langField = descriptor?.ui_schema?.answer_input?.language_field || 'language';
    const codeField = descriptor?.ui_schema?.answer_input?.code_field || 'source_code';
    const allowed = extractAllowedLanguages(descriptor?.ui_schema, member.public_problem_config);
    return {
      [langField]: allowed[0] || '',
      [codeField]: '',
    };
  }
  if (widget === 'markdown_editor') {
    return { text: '' };
  }
  return {};
}

export function memberAnswerProgress(
  member: GroupRevisionMemberPublicView,
  answer: Record<string, unknown> | undefined,
  descriptor: PluginUIDescriptor | null | undefined,
): { answered: number; total: number } {
  if (isObjectivePlugin(member.plugin_id)) {
    return computeObjectiveAnswerProgress(member.public_problem_config, answer);
  }
  const input = descriptor?.ui_schema?.answer_input;
  if (input?.widget === 'code_editor' || input?.widget === 'markdown_editor') {
    const text = answer?.[input.widget === 'code_editor' ? input.code_field || 'source_code' : 'text'];
    return { answered: typeof text === 'string' && text.trim() ? 1 : 0, total: 1 };
  }
  const filled = answer && Object.values(answer).some((v) => {
    if (typeof v === 'string') return v.trim().length > 0;
    if (typeof v === 'object') return v !== null && Object.keys(v).length > 0;
    return v !== undefined;
  });
  return { answered: filled ? 1 : 0, total: 1 };
}

export function buildGroupSubmissionContent(
  members: GroupRevisionMemberPublicView[],
  answersByMember: Record<string, Record<string, unknown>>,
  descriptors: Record<string, PluginUIDescriptor | null>,
): Record<string, Record<string, unknown>> {
  const out: Record<string, Record<string, unknown>> = {};
  for (const m of members) {
    const desc = descriptors[descriptorKey(m.plugin_id, m.plugin_version)];
    const ans = answersByMember[m.member_id];
    // A partially filled member is still gradable. Omit only genuinely empty answers.
    if (ans && memberAnswerProgress(m, ans, desc).answered > 0) {
      out[m.member_id] = ans;
    }
  }
  return out;
}

export function mergePreservedGroupAnswers(
  members: GroupRevisionMemberPublicView[],
  localDraft: GroupDraftState | null,
  latestSubmissionContent: Record<string, unknown> | undefined | null,
  descriptors: Record<string, PluginUIDescriptor | null>,
): GroupDraftState {
  const answers: Record<string, Record<string, unknown>> = {};
  for (const m of members) {
    const desc = descriptors[descriptorKey(m.plugin_id, m.plugin_version)];
    const fromPrevSub =
      latestSubmissionContent &&
        typeof latestSubmissionContent[m.member_id] === 'object' &&
        latestSubmissionContent[m.member_id] !== null &&
        !Array.isArray(latestSubmissionContent[m.member_id])
        ? (latestSubmissionContent[m.member_id] as Record<string, unknown>)
        : null;
    const fromDraft =
      localDraft?.answers?.[m.member_id] &&
        typeof localDraft.answers[m.member_id] === 'object' &&
        !Array.isArray(localDraft.answers[m.member_id])
        ? localDraft.answers[m.member_id]
        : null;
    // Each saved member is a complete replacement, including an explicit clear ({}).
    answers[m.member_id] = fromDraft ?? fromPrevSub ?? buildInitialMemberAnswer(m, desc);
  }
  const validIds = new Set(members.map((m) => m.member_id));
  const flagged = (localDraft?.flagged ?? []).filter((id) => validIds.has(id));
  return { answers, flagged };
}

const GROUP_DRAFT_STORAGE_PREFIX = 'simulsys.group_answer_draft.v1:';

export function buildFreePracticeGroupDraftKey(problemId: string, revisionId: string): string {
  return `${GROUP_DRAFT_STORAGE_PREFIX}problem:${problemId}:rev:${revisionId}`;
}

export function buildAssessmentGroupDraftKey(
  assessmentId: string,
  itemId: string,
  revisionId: string,
): string {
  return `${GROUP_DRAFT_STORAGE_PREFIX}assessment:${assessmentId}:item:${itemId}:rev:${revisionId}`;
}

export function loadGroupDraftState(storageKey: string): GroupDraftState | null {
  try {
    const raw = window.localStorage.getItem(storageKey);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
    const obj = parsed as Record<string, unknown>;
    const answers =
      obj.answers && typeof obj.answers === 'object' && !Array.isArray(obj.answers)
        ? (obj.answers as Record<string, Record<string, unknown>>)
        : {};
    const flagged = Array.isArray(obj.flagged)
      ? obj.flagged.filter((x): x is string => typeof x === 'string')
      : [];
    return { answers, flagged };
  } catch {
    return null;
  }
}

export function saveGroupDraftState(storageKey: string, state: GroupDraftState): void {
  try {
    const hasAny =
      Object.keys(state.answers).length > 0 || state.flagged.length > 0;
    if (!hasAny) {
      window.localStorage.removeItem(storageKey);
      return;
    }
    window.localStorage.setItem(storageKey, JSON.stringify(state));
  } catch {
    // Ignore storage quota or restricted storage errors.
  }
}

export function clearGroupDraftState(storageKey: string): void {
  try {
    window.localStorage.removeItem(storageKey);
  } catch {
    // Ignore storage errors.
  }
}
