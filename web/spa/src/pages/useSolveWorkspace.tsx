import { useEffect, useMemo, useRef, useState, type RefObject } from 'react';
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
import { clearAnswerDraft, hasAnswerEdits, openAnswerDraft, saveAnswerDraft, type AnswerDraft, type DraftScope } from '../utils/answerDraft';
import { isAnswerReady } from '../utils/answerReadiness';
import { solveStatement } from '../utils/solveStatement';
import { buildGroupSubmissionContent, buildInitialMemberAnswer, descriptorKey, groupAttachments, mergePreservedGroupAnswers, restoredFiles, submissionContent } from '../utils/groupSolving';
import { validateAgainstJsonSchema, type SchemaValidationError } from '../utils/jsonSchemaValidator';
import { notePaperSource } from '../utils/latencyDiagnostics';
import { isSubjectivePlugin } from '../utils/pluginPresentation';
import { checkSubjectiveAnswer } from '../utils/subjectiveAnswer';

export interface PendingAnswer {
  key: string | null;
  edits: AnswerDraft;
  saved: boolean;
  onSubmitted?: () => void;
  payload: () => AnswerPayload;
}

export type DeadlineAnswer = () => Promise<PendingAnswer | 'failed'>;

// Manual and scheduled submissions share an attempt-scoped lock. Never erase a
// newer edit or resubmit a saved answer another tab has already handed in.
export async function submitAssessmentAnswer(assessmentId: string, itemId: string, attemptId: string | undefined,
  pending: PendingAnswer, scheduled = false): Promise<CreateSubmissionResponse | undefined> {
  const { key, edits, saved } = pending;
  async function send() {
    const stored = key && saved ? JSON.stringify(edits) : null;
    if (scheduled && key && stored && localStorage.getItem(key) !== stored) return;
    const result = await assessmentsApi.createSubmission(assessmentId, itemId, pending.payload(), attemptId);
    if (key && stored) clearAnswerDraft(key, stored);
    pending.onSubmitted?.();
    return result;
  }
  return key && navigator.locks ? navigator.locks.request(key, send) : send();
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
  historyRequest?: Promise<AnswerHistory | null>;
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
  const params = { problem_id: problemId, assessment_id: assessment?.assessmentId, limit: assessment ? 50 : 20 };
  const history = await submissionsApi.list(params, signal);
  const rows = history.submissions ?? [];
  const submissions = assessment ? rows.filter(s => s.assessment_item_id === assessment.itemId) : rows;
  // The list can include other users, items, revisions and attempts. A busy sibling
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

async function fetchSnapshot({ problemId, assessment }: SolveTarget, signal: AbortSignal) {
  if (assessment) {
    const { revision } = await assessmentsApi.getItemRevision(assessment.assessmentId, assessment.itemId, 'solve', signal);
    if (revision?.problem_id !== problemId || revision.id !== assessment.revisionId) return null;
    return { problem: null, revision, controls: null };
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

// Only edits belong in storage. Resolve the same inherited answers, explicit
// clears and template defaults for the editor and for unattended hand-in.
export function resolveAnswer(
  { revision, descriptor, memberDescriptors }: Omit<Paper, 'problem'>,
  draft: AnswerDraft, previous?: AnswerPayload, inheritedFiles = restoredFiles(previous?.attachments),
) {
  const members = revision.group_members ?? [];
  const group = revision.problem_kind === 'group'
    ? mergePreservedGroupAnswers(members, draft.group ?? null, previous?.content, memberDescriptors) : null;
  const initial = group ? {} : buildInitialMemberAnswer(revision, descriptor);
  const content = draft.content ?? previous?.content ?? initial;
  const attachments = draft.attachments ?? previous?.attachments ?? noAttachments;
  const files = draft.group?.files ? { ...inheritedFiles, ...draft.group.files } : inheritedFiles;
  const payload = (): AnswerPayload => ({
    schema_version: '1',
    content: group ? buildGroupSubmissionContent(members, group.answers, memberDescriptors, files) : submissionContent(revision, content),
    attachments: group ? groupAttachments(members, files) : attachments,
  });
  return { initial, content, group, files, attachments, payload };
}

function inputsReady({ revision, descriptor, memberDescriptors }: Paper) {
  if (revision.problem_kind !== 'group') {
    return isAnswerReady(revision.plugin_id, descriptor, revision.public_problem_config, revision.statement_md);
  }
  // The report tab can resubmit directly, without going through the group solver.
  return !!revision.group_members?.length && revision.group_members.every((member) =>
    isAnswerReady(member.plugin_id, memberDescriptors[descriptorKey(member.plugin_id, member.plugin_version)],
      member.public_problem_config, member.statement_md),
  );
}

function validateAnswer(inputs: SolveInputs, content: Record<string, unknown>) {
  const { descriptor, revision } = inputs;
  const errors = validateAgainstJsonSchema(descriptor?.answer_payload_schema, content);
  const spec = descriptor?.ui_schema?.answer_input;
  if (spec?.widget === 'code_editor') {
    const field = spec.language_field || 'language';
    const allowed = extractAllowedLanguages(descriptor?.ui_schema, revision.public_problem_config);
    const chosen = content[field];
    if (allowed.length && (typeof chosen !== 'string' || !allowed.includes(chosen))) {
      errors.push({ field, path: `/${field}`, message: `must be one of: ${allowed.join(', ')}`, keyword: 'enum' });
    }
  }
  return errors;
}

// A target is stable until the user, problem, assessment item or attempt changes. Only an
// initial load reads drafts/history. A retry replaces inputs, never the user's live work.
export function useSolveWorkspace(target: SolveTarget | null, readOnly = false) {
  const { t } = useLocale();
  // A cached paper can be replaced without changing the route. Keep the synchronous edit
  // snapshot bound to that publication; plugin content and files can change in one event.
  const active = useRef<{ revisionId: string; key: string | null; edits: AnswerDraft; saved: AnswerDraft | null } | null>(null);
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
  const unsaved = useRef<Map<string, { edits: AnswerDraft; saved: AnswerDraft | null }> | null>(null);
  useUnsavedChanges(saveState === 'failed' || !!unsaved.current?.size);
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
    setInputs(loaded => loaded && { ...loaded, previous: history?.previous, historyRequest: undefined,
      historyStatus: history ? 'ready' : 'failed' });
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
    function show(paper: Paper, cached = false, historyRequest?: SolveInputs['historyRequest']) {
      notePaperSource(cached);
      if (active.current?.revisionId !== paper.revision.id) {
        const { key, edits } = openAnswerDraft(current, paper.revision);
        const pendingDraft = key ? unsaved.current?.get(key) : undefined;
        active.current = { revisionId: paper.revision.id, key, edits: pendingDraft?.edits ?? edits ?? {},
          saved: pendingDraft ? pendingDraft.saved : edits };
        setDraft(active.current.edits);
        setSaveState(pendingDraft ? 'failed' : edits ? 'saved' : 'none');
      }
      setInputs({ target: current, signal, ...paper, historyStatus: 'pending', historyRequest });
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
      const historySignal = historyController
        ? AbortSignal.any([historyController.signal, AbortSignal.timeout(15_000)]) : readSignal;
      const historyRequest = loadAnswerHistory(current, revision.id, historySignal).catch(() => null);
      const controls = snapshot.controls ?? await fetchDescriptors(revision, readSignal);
      if (signal.aborted) return;
      const paper = { revision, problem, ...controls };
      show(paper, false, historyRequest);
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
  const { initial, content, group, files, attachments } = answer;
  const locked = readOnly || submitting;
  // Pre-start edits are local only. The server binds uploads and submissions to an existing attempt.
  const canSend = !assessment || !!assessment.attemptId;
  const canSubmit = canSend && ready && !locked && !uploading && inputs.historyStatus !== 'pending';
  const { signal } = inputs;
  function currentPaper() {
    return !signal.aborted && active.current?.revisionId === revision.id ? active.current : null;
  }

  function retryHistory() {
    if (!target || inputs?.historyStatus !== 'failed' || !currentPaper()) return;
    const readSignal = assessment?.attemptId ? AbortSignal.timeout(15_000) : AbortSignal.any([signal, AbortSignal.timeout(15_000)]);
    const historyRequest = loadAnswerHistory(target, revision.id, readSignal).catch(() => null);
    setInputs(current => current && { ...current, historyStatus: 'pending', historyRequest });
    void restoreHistory(historyRequest, signal);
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
    if (saveAnswerDraft(session.key, session.edits)) {
      session.saved = session.edits;
      unsaved.current?.delete(session.key);
      setSaveState('saved');
    } else {
      (unsaved.current ??= new Map()).set(session.key, { edits: session.edits, saved: session.saved });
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
  const pendingAnswer: PendingAnswer = {
    key: key ?? null, edits: draft, saved: saveState === 'saved',
    onSubmitted: () => {
      const failed = key && unsaved.current?.get(key);
      if (!failed || failed.edits !== draft) return;
      // Remove only the older persisted copy that this edit replaced, not another tab's work.
      if (failed.saved) clearAnswerDraft(key, JSON.stringify(failed.saved));
      unsaved.current?.delete(key);
      if (active.current?.edits === draft) setSaveState('none');
    },
    payload: answer.payload,
  };

  const prepareDeadlineAnswer: DeadlineAnswer = async () => {
    if (inputs.historyStatus === 'ready') return pendingAnswer;
    const history = await inputs.historyRequest;
    if (!history) return 'failed';
    return { ...pendingAnswer, payload: resolveAnswer(inputs, draft, history.previous?.answer_payload).payload };
  };

  async function submit(onSuccess: (response: CreateSubmissionResponse) => void, onInvalid?: () => void) {
    if (!canSubmit || !inputs || !currentPaper()) return;
    setSubmitError(null);
    if (!assessment && group) {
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
    if (!isGroup) {
      const errors = validateAnswer(inputs, content);
      if (!assessment && isSubjectivePlugin(revision.plugin_id)) {
        const { issue } = checkSubjectiveAnswer(revision.public_problem_config, content.text, !!attachments.length, content.inline_images);
        if (issue) errors.push({ field: 'text', path: '/text', message: t(issue), keyword: 'completeness' });
      }
      setValidationErrors(errors);
      if (errors.length) {
        onInvalid?.();
        return;
      }
    }
    setSubmitting(true);
    try {
      const result = assessment
        ? await submitAssessmentAnswer(assessment.assessmentId, assessment.itemId, assessment.attemptId, pendingAnswer)
        : await submissionsApi.createFreePractice(problemId, pendingAnswer.payload(), revision.id);
      const session = currentPaper();
      if (!session || !result || session.edits !== pendingAnswer.edits) return;
      if (!assessment && session.key) clearAnswerDraft(session.key);
      const submitted = { ...result.submission, answer_payload: result.submission.answer_payload ?? pendingAnswer.payload() };
      session.edits = group ? { group: { answers: {}, flagged: group.flagged } } : {};
      setDraft(session.edits);
      session.saved = null;
      if (!assessment && session.key) unsaved.current?.delete(session.key);
      setSaveState('none');
      setSubmissions((prev) => [submitted, ...prev]);
      setInputs((loaded) => loaded && { ...loaded, previous: submitted, historyStatus: 'ready' });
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
    deadlineAnswer: assessment && !submitting && hasAnswerEdits(draft) &&
      (isSubjectivePlugin(revision.plugin_id) || members.some(member => isSubjectivePlugin(member.plugin_id)))
      ? prepareDeadlineAnswer : null,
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
  deadlineAnswer: DeadlineAnswer | null;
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

export function SolveUnavailable({ workspace, submitTestId }: { workspace: SolveWorkspace; submitTestId: string }) {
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
      <button type="button" className="btn btn-primary" data-testid={submitTestId} disabled>
        {t('problems.submitAnswer')}
      </button>
    </div>
  );
}
