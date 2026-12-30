import { extractAllowedLanguages } from '../components/widgets/AnswerInputRenderer';
import type {
  AnswerAttachment,
  GroupRevisionMemberPublicView,
  PluginUIDescriptor,
} from '../types/api';
import { computeObjectiveAnswerProgress } from './objectiveProgress';
import { isObjectivePlugin, isSubjectivePlugin } from './pluginPresentation';
import { checkSubjectiveAnswer, type AnswerCheck } from './subjectiveAnswer';

export interface GroupDraftState {
  answers: Record<string, Record<string, unknown>>;
  flagged: string[];
  files?: Record<string, AnswerAttachment[]>;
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
    return { text: member.public_problem_config?.answer_template_md ?? '' };
  }
  return {};
}

export function memberAnswerProgress(
  member: Pick<GroupRevisionMemberPublicView, 'plugin_id' | 'public_problem_config'>,
  answer: Record<string, unknown> | undefined,
  descriptor: PluginUIDescriptor | null | undefined,
  hasFiles = false,
): { answered: number; total: number; text?: AnswerCheck } {
  if (isSubjectivePlugin(member.plugin_id)) {
    const text = checkSubjectiveAnswer(member.public_problem_config, answer?.text, hasFiles, answer?.inline_images);
    return { answered: text.state === 'pending' ? 0 : 1, total: 1, text };
  }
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

export function submissionContent(
  question: Pick<GroupRevisionMemberPublicView, 'plugin_id' | 'public_problem_config'>,
  answer: Record<string, unknown>,
) {
  return isSubjectivePlugin(question.plugin_id) && question.public_problem_config?.answer_mode === 'file' ? {} : answer;
}

export function buildGroupSubmissionContent(
  members: GroupRevisionMemberPublicView[],
  answersByMember: Record<string, Record<string, unknown>>,
  descriptors: Record<string, PluginUIDescriptor | null>,
  files?: GroupDraftState['files'],
): Record<string, Record<string, unknown>> {
  const out: Record<string, Record<string, unknown>> = {};
  for (const m of members) {
    const desc = descriptors[descriptorKey(m.plugin_id, m.plugin_version)];
    const ans = answersByMember[m.member_id];
    // A partially filled member is still gradable. Omit only genuinely empty answers.
    if (files?.[m.member_id]?.length || (ans && memberAnswerProgress(m, ans, desc).answered > 0)) {
      out[m.member_id] = submissionContent(m, ans);
    }
  }
  return out;
}

export function restoredFiles(previous?: AnswerAttachment[]) {
  const files: Record<string, AnswerAttachment[]> = Object.create(null);
  for (const file of previous ?? []) {
    if (file.member_id) (files[file.member_id] ??= []).push(file);
  }
  return files;
}

export function groupAttachments(members: GroupRevisionMemberPublicView[], files: NonNullable<GroupDraftState['files']>) {
  return members.flatMap(({ member_id }) => files[member_id]?.map(file => ({ ...file, member_id })) ?? []);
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

