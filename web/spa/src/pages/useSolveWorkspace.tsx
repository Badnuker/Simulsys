import { useEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { flushSync } from 'react-dom';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { problemsApi } from '../api/problems';
import { submissionsApi } from '../api/submissions';
import type { AnswerInputSlotProps } from '../components/plugin/AnswerInputSlot';
import { extractAllowedLanguages } from '../components/widgets/AnswerInputRenderer';
import type { ProblemGroupSolverProps } from '../components/widgets/ProblemGroupSolver';
import { useLocale } from '../contexts/LocaleContext';
import { useUnsavedChanges } from '../components/ui/Dialog';
import type {
  AnswerPayload,
  AnswerAttachment,
  CreateSubmissionResponse,
  PluginUIDescriptor,
  ProblemRevisionPublic,
  ProblemSummary,
  SubmissionView,
} from '../types/api';
import { clearAnswerDraft, hasAnswerEdits, openAnswerDraft, saveAnswerDraft, type AnswerDraft, type DraftScope, type StoredDraft, type UnsavedDrafts } from '../utils/answerDraft';
import { isAnswerReady } from '../utils/answerReadiness';
import { solveStatement } from '../utils/solveStatement';
import { buildGroupSubmissionContent, buildInitialMemberAnswer, descriptorKey, groupAttachments, memberAnswerProgress, mergePreservedGroupAnswers, restoredFiles, submissionContent } from '../utils/groupSolving';
import { validateAgainstJsonSchema, type SchemaValidationError } from '../utils/jsonSchemaValidator';
import { notePaperSource } from '../utils/latencyDiagnostics';
import { isObjectivePlugin, isSubjectivePlugin } from '../utils/pluginPresentation';
import { checkSubjectiveAnswer, type AnswerCheck } from '../utils/subjectiveAnswer';

interface AnswerProgress {
  answered: number;
  gaps: { member?: number; text?: AnswerCheck; partial: boolean }[];
}

export interface PendingAnswer {
  key: string | null;
  stored: StoredDraft | null;
  changed: boolean;
  onSubmitted?: (submission: SubmissionView) => void;
  payload: () => AnswerPayload;
  matches: (previous: AnswerPayload) => boolean;
  progress: AnswerProgress;
}

export type DeadlineAnswer = () => Promise<PendingAnswer | null>;

// Keep in-flight work across item switches, but never pin a failed read to a
// draft. The next hand-in can retry without replaying any successful POST.
export function restoreReader<T>(load: () => Promise<T | null>) {
  let request: Promise<T | null> | undefined;
  return () => request ??= load().catch(() => null).then(value => {
    if (value === null) request = undefined;
    return value;
  });
}

const noAttachments: AnswerAttachment[] = [];

interface SolveTarget extends DraftScope {
  recent?: RefObject<RecentPractice | null> | null;
}

interface AnswerHistory {
  submissions: SubmissionView[];
  previous?: SubmissionView;
  nextCursor: string | null;
}

interface SolveInputs {
  target: SolveTarget;
  signal: AbortSignal;
  historyStatus: 'pending' | 'ready' | 'failed';
  readHistory?: () => Promise<AnswerHistory | null>;
  revision: ProblemRevisionPublic;
  problem: ProblemSummary | null;
  descriptor: PluginUIDescriptor | null;
  memberDescriptors: Record<string, PluginUIDescriptor | null>;
  previous?: SubmissionView;
}

type Paper = Pick<SolveInputs, 'revision' | 'problem' | 'descriptor' | 'memberDescriptors'>;

export interface RecentPractice {
  userId: string;
  paper: Paper;
  confirmedUntil: number;
}

export async function loadAnswerHistory({ problemId, assessment, userId }: DraftScope, revisionId: string, signal: AbortSignal): Promise<AnswerHistory> {
  const params = { view: 'mine', problem_id: problemId, assessment_id: assessment?.assessmentId, limit: assessment ? 50 : 20 } as const;
  const history = await submissionsApi.list(params, signal);
  const rows = history.submissions ?? [];
  const submissions = assessment ? rows.filter(s => s.assessment_item_id === assessment.itemId) : rows;
  // The list can include other items, revisions and attempts. A busy sibling
  // can also push the last answer for this item beyond the first page.
  const matches = (s: SubmissionView) => userId && s.user_id === userId && s.problem_id === problemId &&
    s.problem_revision_id === revisionId && (s.assessment_id ?? undefined) === assessment?.assessmentId &&
    (s.assessment_item_id ?? undefined) === assessment?.itemId &&
    (s.assessment_attempt_id ?? undefined) === assessment?.attemptId;
  let previous = submissions.find(matches);
  let after = history.next_cursor;
  while (assessment?.attemptId && !previous && after) {
    const page = await submissionsApi.list({ ...params, after }, signal);
    previous = page.submissions?.find(matches);
    after = page.next_cursor;
  }
  return { submissions, previous, nextCursor: history.next_cursor ?? null };
}

export async function loadAssessmentRevision(problemId: string, assessment: NonNullable<DraftScope['assessment']>, signal: AbortSignal) {
  const { revision } = await assessmentsApi.getItemRevision(assessment.assessmentId, assessment.itemId, 'solve', signal);
  return revision?.problem_id === problemId && revision.id === assessment.revisionId ? revision : null;
}

async function fetchSnapshot({ problemId, assessment }: SolveTarget, signal: AbortSignal) {
  if (assessment) {
    const revision = await loadAssessmentRevision(problemId, assessment, signal);
    return revision && { problem: null, revision, controls: null };
  }
  const { problem } = await problemsApi.getForSolve(problemId, signal);
  const revision = problem.latest_revision;
  if (problem.id !== problemId || revision?.problem_id !== problemId || revision.id !== problem.latest_revision_id) {
    return null;
  }
  const memberDescriptors: Paper['memberDescriptors'] = {};
  let descriptor: PluginUIDescriptor | null = null;
  for (const ui of problem.ui_descriptors) {
    if (revision.problem_kind === 'group') {
      memberDescriptors[descriptorKey(ui.plugin_id, ui.requested_version)] = ui;
    } else if (ui.plugin_id === revision.plugin_id && ui.requested_version === revision.plugin_version) {
      descriptor = ui;
    }
  }
  return { problem, revision, controls: { descriptor, memberDescriptors } };
}

type PluginRef = Pick<ProblemRevisionPublic, 'plugin_id' | 'plugin_version'>;

async function fetchDescriptor({ plugin_id, plugin_version }: PluginRef, signal: AbortSignal) {
  if (!plugin_id || !plugin_version) return null;
  const result = await problemsApi.getPluginUIDescriptor(plugin_id, plugin_version, signal).catch(() => null);
  // The server may resolve a compatible newer version; the requested version must match the pin.
  return result?.plugin_id === plugin_id && result.requested_version === plugin_version ? result : null;
}

export async function fetchDescriptors(revision: ProblemRevisionPublic, signal: AbortSignal) {
  const memberDescriptors: SolveInputs['memberDescriptors'] = {};
  if (revision.problem_kind !== 'group') {
    return { descriptor: await fetchDescriptor(revision, signal), memberDescriptors };
  }
  const requests = new Map<string, Promise<PluginUIDescriptor | null>>();
  for (const member of revision.group_members ?? []) {
    const key = descriptorKey(member.plugin_id, member.plugin_version);
    if (!requests.has(key)) requests.set(key, fetchDescriptor(member, signal));
  }
  await Promise.all(Array.from(requests, async ([key, request]) => {
    memberDescriptors[key] = await request;
  }));
  return { descriptor: null, memberDescriptors };
}

// PostgreSQL can reorder object keys. Only built-in multiple selections
// are sets; other plugins may assign meaning to array order.
function sameJson(left: unknown, right: unknown, question?: Pick<ProblemRevisionPublic, 'plugin_id' | 'public_problem_config'>): boolean {
  if (left === right) return true;
  if (!left || !right || typeof left !== 'object' || typeof right !== 'object') return false;
  if (Array.isArray(left)) return Array.isArray(right) && left.length === right.length && left.every((v, i) => sameJson(v, right[i]));
  if (Array.isArray(right)) return false;
  const a = left as Record<string, unknown>;
  const b = right as Record<string, unknown>;
  for (const key of Object.keys(a)) {
    const x = a[key];
    const y = b[key];
    if (key === 'selected_option_ids' && isObjectivePlugin(question?.plugin_id) && question?.public_problem_config?.kind === 'multi_choice' &&
      Array.isArray(x) && Array.isArray(y)) {
      if (x.length !== y.length || !x.every(id => y.includes(id)) || !y.every(id => x.includes(id))) return false;
    } else if (!sameJson(x, y)) return false;
  }
  for (const key of Object.keys(b)) if (b[key] !== undefined && !Object.hasOwn(a, key)) return false;
  return true;
}

function sameAnswer(revision: ProblemRevisionPublic, answer: AnswerPayload, previous: AnswerPayload) {
  if (revision.problem_kind === 'group') {
    for (const member of revision.group_members ?? []) {
      if (!sameJson(answer.content[member.member_id], previous.content[member.member_id], member)) return false;
    }
  } else if (!sameJson(answer.content, previous.content, revision)) return false;
  const files = answer.attachments ?? noAttachments;
  const prior = previous.attachments ?? noAttachments;
  // A new upload reference for the same named file is not a new answer.
  return files.length === prior.length && files.every((file, i) => {
    const other = prior[i];
    return file.member_id === other.member_id && file.sha256 === other.sha256 && file.name === other.name &&
      file.size_bytes === other.size_bytes && file.label === other.label;
  });
}

interface ResolvedAnswer extends Pick<PendingAnswer, 'payload' | 'matches'> {
  group: { answers: Record<string, Record<string, unknown>> } | null;
  changed: () => boolean;
  progress: () => AnswerProgress;
}

// Only edits belong in storage. Resolve the same inherited answers, explicit
// clears and template defaults for the editor and for unattended hand-in.
export function resolveAnswer(
  paper: Omit<Paper, 'problem'>,
  draft: AnswerDraft, previous?: AnswerPayload, inheritedFiles = restoredFiles(previous?.attachments),
) {
  const { revision, descriptor, memberDescriptors } = paper;
  const members = revision.group_members ?? [];
  const group = revision.problem_kind === 'group'
    ? mergePreservedGroupAnswers(members, draft.group ?? null, previous?.content, memberDescriptors) : null;
  const initial = group ? {} : buildInitialMemberAnswer(revision, descriptor);
  const content = draft.content ?? previous?.content ?? initial;
  const attachments = draft.attachments ?? previous?.attachments ?? noAttachments;
  const files = draft.group?.files ? { ...inheritedFiles, ...draft.group.files } : inheritedFiles;
  let snapshot: AnswerPayload | undefined;
  const payload = (): AnswerPayload => snapshot ??= {
    schema_version: '1',
    content: group ? buildGroupSubmissionContent(members, group.answers, memberDescriptors, files) : submissionContent(revision, content),
    attachments: group ? groupAttachments(members, files) : attachments,
  };
  const matches = (prior: AnswerPayload) => sameAnswer(revision, payload(), prior);
  // Empty members (including untouched templates) are omitted from a group payload.
  let dirty: boolean | undefined;
  const changed = () => dirty ??= hasAnswerEdits(draft) && !matches(previous ?? {
    schema_version: '1', content: group ? initial : submissionContent(revision, initial),
  });
  let measured: AnswerProgress | undefined;
  const progress = () => measured ??= answerProgress(paper, { content, group, files, attachments });
  return { initial, content, group, files, attachments, payload, changed, matches, progress };
}

function answerProgress(paper: Omit<Paper, 'problem'>, answer: {
  group: { answers: Record<string, Record<string, unknown>> } | null;
  files: Record<string, AnswerAttachment[]>;
  content: Record<string, unknown>;
  attachments: AnswerAttachment[];
}): AnswerProgress {
  const { revision, descriptor, memberDescriptors } = paper;
  const rows = answer.group ? (revision.group_members ?? []).map(member => {
    const id = member.member_id;
    return memberAnswerProgress(member, answer.group?.answers[id],
      memberDescriptors[descriptorKey(member.plugin_id, member.plugin_version)], !!answer.files[id]?.length);
  }) : [memberAnswerProgress(revision, answer.content, descriptor, !!answer.attachments.length)];
  const gaps = rows.flatMap((row, index) => row.total > 0 && row.answered === row.total && !row.text?.issue ? [] : [{
    member: answer.group ? index + 1 : undefined, text: row.text, partial: row.answered > 0,
  }]);
  return { answered: rows.length - gaps.length, gaps };
}

export function inputsReady({ revision, descriptor, memberDescriptors }: Omit<Paper, 'problem'>) {
  if (revision.problem_kind !== 'group') {
    return isAnswerReady(revision.plugin_id, descriptor, revision.public_problem_config, revision.statement_md);
  }
  // The report tab can resubmit directly, without going through the group solver.
  return !!revision.group_members?.length && revision.group_members.every((member) =>
    isAnswerReady(member.plugin_id, memberDescriptors[descriptorKey(member.plugin_id, member.plugin_version)],
      member.public_problem_config, member.statement_md),
  );
}

function validateContent(revision: Pick<ProblemRevisionPublic, 'public_problem_config'>, descriptor: PluginUIDescriptor | null, content: Record<string, unknown>) {
  const errors = validateAgainstJsonSchema(descriptor?.answer_payload_schema, content);
  const spec = descriptor?.ui_schema?.answer_input;
  if (spec?.widget === 'code_editor') {
    const source = spec.code_field || 'source_code';
    const code = content[source];
    if ((typeof code !== 'string' || !code.trim()) && !errors.some(error => error.field === source)) {
      errors.push({ field: source, path: `/${source}`, message: 'must not be blank', keyword: 'minLength' });
    }
    const field = spec.language_field || 'language';
    const allowed = extractAllowedLanguages(descriptor?.ui_schema, revision.public_problem_config);
    const chosen = content[field];
    if (allowed.length && (typeof chosen !== 'string' || !allowed.includes(chosen))) {
      errors.push({ field, path: `/${field}`, message: `must be one of: ${allowed.join(', ')}`, keyword: 'enum' });
    }
  }
  return errors;
}

function validateAnswer({ revision, descriptor, memberDescriptors }: Omit<Paper, 'problem'>, answer: ResolvedAnswer) {
  if (!answer.group) return validateContent(revision, descriptor, answer.payload().content);
  const { content } = answer.payload();
  for (const member of revision.group_members ?? []) {
    const id = member.member_id;
    if (!Object.hasOwn(content, id)) continue;
    const control = memberDescriptors[descriptorKey(member.plugin_id, member.plugin_version)];
    const errors = validateContent(member, control, submissionContent(member, answer.group.answers[id]));
    if (errors.length) return errors.map(error => ({ ...error, path: `/${id}${error.path}` }));
  }
  return [];
}

export function preparePendingAnswer(
  paper: Omit<Paper, 'problem'>, answer: ResolvedAnswer,
  draft: Pick<PendingAnswer, 'key' | 'stored' | 'onSubmitted'>,
  onInvalid?: (errors: SchemaValidationError[]) => void,
): PendingAnswer | null {
  const changed = answer.changed();
  if (changed) {
    const errors = validateAnswer(paper, answer);
    if (errors.length) {
      onInvalid?.(errors);
      return null;
    }
  }
  return { ...draft, changed, payload: answer.payload, matches: answer.matches, progress: answer.progress() };
}

// A target is stable until the user, problem, assessment item or attempt changes. Only an
// initial load reads drafts/history. A retry replaces inputs, never the user's live work.
export function useSolveWorkspace(target: SolveTarget | null, readOnly = false, drafts?: UnsavedDrafts) {
  const { t } = useLocale();
  // A cached paper can be replaced without changing the route. Keep the synchronous edit
  // snapshot bound to that publication; plugin content and files can change in one event.
  const active = useRef<{ revisionId: string; key: string | null; edits: AnswerDraft; stored: StoredDraft | null } | null>(null);
  const pending = useRef(new Set<string>());
  const [inputs, setInputs] = useState<SolveInputs | null>(null);
  const [failure, setFailure] = useState<{ target: SolveTarget; cause?: unknown } | null>(null);
  const [reloadCount, setReloadCount] = useState(0);
  const [retrying, setRetrying] = useState(false);
  const [retryFailed, setRetryFailed] = useState(false);
  const [submissions, setSubmissions] = useState<SubmissionView[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [draft, setDraft] = useState<AnswerDraft>({});
  const [saveState, setSaveState] = useState<'none' | 'saved' | 'failed'>('none');
  // A failed write must not lose an item's answer when switching questions in this attempt.
  const [unsaved] = useState<UnsavedDrafts>(() => drafts ?? new Map());
  useUnsavedChanges(saveState === 'failed' || unsaved.size > 0);
  const [resetKey, setResetKey] = useState(0);
  const [validationErrors, setValidationErrors] = useState<SchemaValidationError[]>([]);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [uploading, setUploading] = useState(0);

  async function restoreHistory(request: Promise<AnswerHistory | null>, signal: AbortSignal) {
    const history = await request;
    if (signal.aborted) return;
    setSubmissions(history?.submissions ?? []);
    setNextCursor(history?.nextCursor ?? null);
    setInputs(loaded => loaded && {
      ...loaded, previous: history?.previous, readHistory: history ? undefined : loaded.readHistory,
      historyStatus: history ? 'ready' : 'failed'
    });
  }

  useEffect(() => {
    if (!target) return;
    const current = target;
    setUploading(0);
    const controller = new AbortController();
    const signal = controller.signal;
    setFailure(null);
    setSubmissions([]);
    setNextCursor(null);
    setInputs(null);
    setRetrying(false);
    setRetryFailed(false);
    setSubmitting(false);
    setSubmitError(null);
    setValidationErrors([]);
    const historyController = current.assessment?.attemptId ? new AbortController() : null;
    function show(paper: Paper, cached = false, readHistory?: SolveInputs['readHistory']) {
      notePaperSource(cached);
      if (active.current?.revisionId !== paper.revision.id) {
        const { key, edits, stored } = openAnswerDraft(current, paper.revision, unsaved);
        active.current = { revisionId: paper.revision.id, key, edits: edits ?? {}, stored };
        setDraft(active.current.edits);
        setSaveState((key && unsaved.has(key)) || (stored && stored.key !== key) ? 'failed' : edits ? 'saved' : 'none');
      }
      setInputs({ target: current, signal, ...paper, historyStatus: 'pending', readHistory });
    }

    async function load() {
      const { userId, problemId, recent } = current;
      const last = recent?.current;
      const cached = last && last.userId === userId && last.paper.revision.problem_id === problemId &&
        last.confirmedUntil > performance.now() ? last.paper : null;
      if (last) last.confirmedUntil = 0;
      if (cached) show(cached, true);

      // Recheck access, current revision and enabled UI versions on every entry. The
      // paper may already be editable, but submission waits for this read and history.
      const readSignal = AbortSignal.any([signal, AbortSignal.timeout(15_000)]);
      const snapshot = await fetchSnapshot(current, readSignal);
      if (signal.aborted) return;
      if (recent) recent.current = null;
      if (!snapshot || (snapshot.revision.problem_kind === 'group' && !snapshot.revision.group_members?.length)) {
        active.current = null;
        setInputs(null);
        setFailure({ target: current });
        return;
      }
      const { revision, problem } = snapshot;
      const readHistory = restoreReader(() => loadAnswerHistory(current, revision.id,
        AbortSignal.any([historyController?.signal ?? signal, AbortSignal.timeout(15_000)])));
      const historyRequest = readHistory();
      const controls = snapshot.controls ?? await fetchDescriptors(revision, readSignal);
      if (signal.aborted) return;
      const paper = { revision, problem, ...controls };
      show(paper, false, readHistory);
      if (recent && userId && inputsReady(paper)) recent.current = { userId, paper, confirmedUntil: 0 };

      // History is not needed to display or edit the paper. Finish restoring untouched
      // answers before permitting submission, without replacing a concurrent member retry.
      await restoreHistory(historyRequest, signal);
    }
    void load().catch((cause: unknown) => {
      if (!signal.aborted) {
        if (current.recent) current.recent.current = null;
        active.current = null;
        setInputs(null);
        setFailure({ target: current, cause });
      }
    });
    return () => {
      controller.abort();
      // A switched item's deadline answer still owns this bounded read.
      if (!active.current || !hasAnswerEdits(active.current.edits)) historyController?.abort();
      active.current = null;
      pending.current.clear();
    };
  }, [target, reloadCount]);

  const ready = useMemo(() => inputs !== null && inputsReady(inputs), [inputs]);
  const inheritedFiles = useMemo(() => restoredFiles(inputs?.previous?.answer_payload?.attachments), [inputs?.previous]);
  const answer = useMemo(() => inputs && resolveAnswer(inputs, draft, inputs.previous?.answer_payload, inheritedFiles),
    [inputs, draft, inheritedFiles]);
  // Without history an apparent initial value can still be an explicit clear.
  const changed = !!target?.assessment && !!answer && (inputs?.historyStatus !== 'ready' || !ready ? hasAnswerEdits(draft) : answer.changed());
  useEffect(() => {
    // The last successful write may still contain B when a revert to the
    // submitted A fails to save. Don't resurrect B on reload or item switch.
    const session = active.current;
    if (!target?.assessment || !session?.key || session.edits !== draft || inputs?.historyStatus !== 'ready' ||
      changed || !hasAnswerEdits(draft)) return;
    const flagged = draft.group?.flagged.length;
    if (flagged && saveState !== 'failed') return;
    if (session.stored) clearAnswerDraft(session.stored);
    session.stored = null;
    if (!flagged) {
      unsaved.delete(session.key);
      setSaveState('none');
    }
  }, [target, inputs, changed, draft, saveState]);
  const history = { submissions, setSubmissions, nextCursor, setNextCursor };
  const reload = () => setReloadCount((n) => n + 1);
  if (!target || !inputs || !answer || inputs.target !== target) {
    const failed = failure?.target === target;
    const err = failure?.cause;
    const code = err instanceof ApiError ? err.code : null;
    const message = code === 'NO_PUBLISHED_REVISION' ? t('problems.noPublishedRevision')
      : !target?.assessment && err instanceof ApiError && (err.status === 403 || err.status === 404)
        ? t('problems.notFound')
        : err instanceof Error ? err.message : t('solvePage.unavailable');
    return { ...history, workspace: null, loadError: failed ? { code, message } : null, reload };
  }

  const { revision, problem, descriptor, memberDescriptors, previous } = inputs;
  const { assessment, problemId } = target;
  const isGroup = revision.problem_kind === 'group';
  const members = revision.group_members ?? [];
  const inline = descriptor?.ui_schema?.answer_input?.workspace_layout === 'inline_sheet';
  const { initial, content, group, files, attachments, payload } = answer;
  const locked = readOnly || submitting;
  // Pre-start edits are local only. The server binds uploads and submissions to an existing attempt.
  const canSend = !assessment || !!assessment.attemptId;
  const canSubmit = canSend && ready && !locked && !uploading && inputs.historyStatus !== 'pending';
  const { signal } = inputs;
  function currentPaper() {
    return !signal.aborted && active.current?.revisionId === revision.id ? active.current : null;
  }

  function retryHistory() {
    if (!inputs?.readHistory || inputs.historyStatus !== 'failed' || !currentPaper()) return;
    setInputs(current => current && { ...current, historyStatus: 'pending' });
    void restoreHistory(inputs.readHistory(), signal);
  }

  async function retry(memberId?: string) {
    const member = memberId ? members.find((m) => m.member_id === memberId) : null;
    const key = memberId ?? '';
    if (!target || !currentPaper() || pending.current.has(key) || (isGroup && !member)) return;
    pending.current.add(key);
    setRetrying(true);
    setRetryFailed(false);
    try {
      const pin = member ?? revision;
      const readSignal = AbortSignal.any([signal, AbortSignal.timeout(15_000)]);
      const [fresh, assessmentUI] = await Promise.all([
        fetchSnapshot(target, readSignal),
        target.assessment ? fetchDescriptor(pin, readSignal) : null,
      ]);
      if (!currentPaper()) return;
      const desc = fresh?.controls
        ? member ? fresh.controls.memberDescriptors[descriptorKey(pin.plugin_id, pin.plugin_version)] : fresh.controls.descriptor
        : assessmentUI;
      const next = fresh?.revision;
      const child = member && next?.group_members?.find((m) => m.member_id === memberId);
      const question = member ? child : next;
      if (!next || next.id !== revision.id || next.problem_kind !== revision.problem_kind ||
        (member && child?.child_problem_revision_id !== member.child_problem_revision_id) ||
        !question || question.plugin_id !== pin.plugin_id || question.plugin_version !== pin.plugin_version ||
        !isAnswerReady(question.plugin_id, desc, question.public_problem_config, question.statement_md)) {
        setRetryFailed(true);
        return;
      }
      setInputs((current) => {
        if (!current || current.target !== target) return current;
        if (!child) return { ...current, revision: next, descriptor: desc };
        const updated = current.revision.group_members?.map((m) => m.member_id === memberId ? child : m);
        return {
          ...current,
          revision: { ...current.revision, group_members: updated },
          memberDescriptors: { ...current.memberDescriptors, [descriptorKey(child.plugin_id, child.plugin_version)]: desc },
        };
      });
    } catch {
      if (currentPaper()) setRetryFailed(true);
    } finally {
      if (!signal.aborted) {
        pending.current.delete(key);
        setRetrying(pending.current.size > 0);
      }
    }
  }

  function saveDraft() {
    const session = currentPaper();
    if (!session?.key) return;
    const stored = saveAnswerDraft(session.key, session.edits, session.stored);
    if (stored) {
      session.stored = stored;
      unsaved.delete(session.key);
      setSaveState('saved');
    } else {
      unsaved.set(session.key, { edits: session.edits, stored: session.stored });
      setSaveState('failed');
    }
  }

  function edit(patch: AnswerDraft) {
    const session = currentPaper();
    if (!session || locked) return;
    session.edits = { ...session.edits, ...patch };
    setDraft(session.edits);
    saveDraft();
    if (validationErrors.length) setValidationErrors([]);
  }

  const key = active.current?.key;
  const stored = active.current?.stored ?? null;

  const prepareAnswer: DeadlineAnswer = async () => {
    // Switching items cancels the old editor's uploads, not its saved text.
    if (uploading && currentPaper()) return null;
    let paper = inputs;
    if (!ready) {
      const retrySignal = AbortSignal.timeout(15_000);
      const snapshot = await fetchSnapshot(inputs.target, retrySignal);
      if (!snapshot) return null;
      paper = { ...inputs, revision: snapshot.revision, ...await fetchDescriptors(snapshot.revision, retrySignal) };
      if (!inputsReady(paper)) return null;
    }
    let restored = answer;
    if (inputs.historyStatus !== 'ready') {
      const request = inputs.readHistory?.();
      if (!request) return null;
      if (inputs.historyStatus === 'failed' && currentPaper()) void restoreHistory(request, signal);
      const history = await request;
      if (!history) return null;
      restored = resolveAnswer(paper, draft, history.previous?.answer_payload);
    } else if (!ready) restored = resolveAnswer(paper, draft, previous?.answer_payload);
    return preparePendingAnswer(paper, restored, {
      key: key ?? null, stored,
      onSubmitted: submission => {
        if (key && unsaved.get(key)?.edits === draft) unsaved.delete(key);
        const session = currentPaper();
        if (session && session.edits === draft) acceptSubmission(session, submission);
      },
    }, errors => { if (currentPaper()) setValidationErrors(errors); });
  };

  function acceptSubmission(session: NonNullable<typeof active.current>, submission: SubmissionView) {
    const submitted = { ...submission, answer_payload: submission.answer_payload ?? payload() };
    session.edits = group ? { group: { answers: {}, flagged: group.flagged } } : {};
    setDraft(session.edits);
    session.stored = null;
    setSaveState('none');
    setSubmissions(prev => [submitted, ...prev]);
    setInputs(loaded => loaded && { ...loaded, previous: submitted, historyStatus: 'ready' });
  }

  async function submit(onSuccess: (response: CreateSubmissionResponse) => void, onInvalid?: () => void) {
    if (assessment || !canSubmit || !inputs || !answer || !currentPaper()) return;
    setSubmitError(null);
    if (group) {
      for (const member of members) {
        if (!isSubjectivePlugin(member.plugin_id)) continue;
        const answer = group.answers[member.member_id];
        const { issue } = checkSubjectiveAnswer(member.public_problem_config, answer?.text, !!files[member.member_id]?.length, answer?.inline_images);
        if (issue) {
          const field = issue === 'answerFiles.missing' ? 'attachments' : 'text';
          setValidationErrors([{ field, path: `/${member.member_id}/${field}`, message: t(issue), keyword: 'completeness' }]);
          onInvalid?.();
          return;
        }
      }
    }
    const errors = validateAnswer(inputs, answer);
    if (!isGroup && isSubjectivePlugin(revision.plugin_id)) {
      const { issue } = checkSubjectiveAnswer(revision.public_problem_config, content.text, !!attachments.length, content.inline_images);
      if (issue) errors.push({ field: 'text', path: '/text', message: t(issue), keyword: 'completeness' });
    }
    setValidationErrors(errors);
    if (errors.length) {
      onInvalid?.();
      return;
    }
    setSubmitting(true);
    try {
      const result = await submissionsApi.createFreePractice(problemId, payload(), revision.id);
      const session = currentPaper();
      if (!session || session.edits !== draft) return;
      if (session.stored) clearAnswerDraft(session.stored);
      if (session.key) unsaved.delete(session.key);
      // The success callback can navigate immediately. Release the failed-write guard first.
      if (saveState === 'failed') flushSync(() => acceptSubmission(session, result.submission));
      else acceptSubmission(session, result.submission);
      onSuccess(result);
    } catch (err) {
      if (currentPaper()) setSubmitError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      if (currentPaper()) setSubmitting(false);
    }
  }

  const shared = {
    attachments,
    onAttachmentsChange: !canSend ? undefined : (next: typeof attachments) => {
      // Ignore uploads that began before a clear or a subsequent attachment edit.
      if (currentPaper()?.edits.attachments === draft.attachments) edit({ attachments: next });
    },
    uploadContext: !canSend ? undefined : {
      ...(assessment ? { assessmentId: assessment.assessmentId, itemId: assessment.itemId }
        : { problemId, revisionId: revision.id }),
      onUploading: (busy: boolean) => { if (!signal.aborted) setUploading(n => n + (busy ? 1 : -1)); },
    },
    readOnly: locked,
  };
  const workspace: SolveWorkspace = {
    revision, problem, descriptor, memberDescriptors, previous, inline, ready, canSubmit, saveState, saveDraft,
    historyStatus: inputs.historyStatus, retryHistory, signal,
    submit, submitError, submitting, validationErrors, retry, retrying, retryFailed,
    startAgain: () => edit({ content: initial, attachments: [] }),
    clear: () => {
      edit({ content: isSubjectivePlugin(revision.plugin_id) ? { text: '' } : initial, attachments: [] });
      setResetKey(key => key + 1);
    },
    pendingAnswer: changed ? prepareAnswer : null,
    progress: assessment ? answer.progress() : { answered: 0, gaps: [] },
    answerProps: {
      ...shared,
      descriptor,
      publicProblemConfig: revision.public_problem_config,
      statementMd: inline ? solveStatement(revision.title, revision.statement_md) : undefined,
      showStatement: inline,
      value: content,
      onChange: (next) => edit({ content: next }),
      resetKey,
      errors: validationErrors,
    },
    groupProps: {
      readOnly: locked,
      uploadContext: shared.uploadContext,
      files,
      onAttachmentsChange: !canSend ? undefined : (id, next) => {
        const edits = currentPaper()?.edits.group;
        if (edits?.files?.[id] !== draft.group?.files?.[id]) return;
        edit({ group: { answers: {}, flagged: [], ...edits, files: { ...edits?.files, [id]: next } } });
      },
      title: revision.title,
      statementMd: solveStatement(revision.title, revision.statement_md),
      members,
      descriptors: memberDescriptors,
      answersByMember: group?.answers ?? {},
      flaggedMembers: group?.flagged ?? [],
      practice: !assessment,
      invalidAnswer: validationErrors[0],
      onMemberAnswerChange: (id, next) => {
        const edits = currentPaper()?.edits.group;
        edit({ group: { ...edits, answers: { ...edits?.answers, [id]: next }, flagged: edits?.flagged ?? [] } });
      },
      onToggleFlag: (id) => {
        const edits = currentPaper()?.edits.group;
        const flags = edits?.flagged ?? [];
        edit({
          group: {
            ...edits,
            answers: edits?.answers ?? {},
            flagged: flags.includes(id) ? flags.filter((x) => x !== id) : [...flags, id],
          }
        });
      },
      onRetryMember: retry,
      submitting,
      draftSavedLocally: saveState === 'saved',
      submitError: retryFailed ? t('solvePage.retryFailed') : submitError,
    },
  };
  return { ...history, workspace, loadError: null, reload };
}

export interface SolveWorkspace extends Omit<SolveInputs, 'target'> {
  pendingAnswer: DeadlineAnswer | null;
  progress: PendingAnswer['progress'];
  inline: boolean;
  ready: boolean;
  canSubmit: boolean;
  saveState: 'none' | 'saved' | 'failed';
  saveDraft: () => void;
  retryHistory: () => void;
  startAgain: () => void;
  clear: () => void;
  submit: (onSuccess: (response: CreateSubmissionResponse) => void, onInvalid?: () => void) => Promise<void>;
  submitError: string | null;
  submitting: boolean;
  validationErrors: SchemaValidationError[];
  retry: (memberId?: string) => Promise<void>;
  retrying: boolean;
  retryFailed: boolean;
  answerProps: AnswerInputSlotProps;
  groupProps: Omit<ProblemGroupSolverProps, 'onSubmitGroup'>;
}

export function SolveUnavailable({ workspace, submitTestId }: { workspace: SolveWorkspace; submitTestId?: string }) {
  const { t } = useLocale();
  return (
    <div className="card card-pad">
      <div className="alert alert-err" role="alert">
        {t(workspace.retryFailed ? 'solvePage.retryFailed' : 'solvePage.unavailable')}{' '}
        <button type="button" className="btn btn-sm" data-testid="retry-answer" disabled={workspace.retrying}
          onClick={() => void workspace.retry()}>
          {t(workspace.retrying ? 'common.loading' : 'common.retry')}
        </button>
      </div>
      {submitTestId && <button type="button" className="btn btn-primary" data-testid={submitTestId} disabled>
        {t('problems.submitAnswer')}
      </button>}
    </div>
  );
}
