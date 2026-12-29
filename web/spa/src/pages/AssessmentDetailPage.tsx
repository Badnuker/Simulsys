import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { UnavailablePage } from '../components/layout/UnavailablePage';
import { problemsApi } from '../api/problems';
import { AnswerInputSlot } from '../components/plugin/AnswerInputSlot';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { ResourceRow } from '../components/common/ResourceRow';
import { SubmissionResultCells, updateSubmissionResult } from '../components/widgets/SubmissionResult';
import { AnswerAttachments } from '../components/widgets/AnswerAttachments';
import { SubmittedAnswer } from '../components/widgets/AnswerMarkdown';
import { ProblemGroupSolver } from '../components/widgets/ProblemGroupSolver';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { SolveSplit } from '../components/widgets/SolveSplit';
import { assessmentImageSource, ProblemImageSource } from '../contexts/ProblemImages';
import { useAuth } from '../contexts/AuthContext';
import { useCountdown } from '../contexts/CountdownContext';
import { useLocale } from '../contexts/LocaleContext';
import { useEvaluationLiveStream } from '../hooks/useEvaluationLiveStream';
import type {
  AssessmentAttempt,
  AssessmentDetailResponse,
  AssessmentItem,
  AssessmentItemScore,
  AssessmentMember,
  AssessmentRole,
  AssessmentSummary,
  EvaluationView,
  ProblemSummary,
  RejudgeBatchView,
  SubmissionView,
} from '../types/api';
import {
  formatDateTime,
  formatNormalizedScore,
  shortId,
  verdictBadgeClass,
} from '../utils/format';
import { computeObjectiveAnswerProgress, hasNonEmptyAnswerContent } from '../utils/objectiveProgress';
import { SolveUnavailable, useSolveWorkspace } from './useSolveWorkspace';
import { checkSubjectiveAnswer, type AnswerCheck } from '../utils/subjectiveAnswer';
import { isSubjectivePlugin } from '../utils/pluginPresentation';
import { useAssessmentHandIn } from './useAssessmentHandIn';
import { markNavigationFailed, markNavigationInteractive } from '../utils/latencyDiagnostics';

type DetailTab = 'solve' | 'manage' | 'members' | 'gradebook';
type SolveSubPage = 'solve' | 'report' | 'submissions';

export function AssessmentDetailPage({ managementMode = false }: { managementMode?: boolean }) {
  const { assessmentId = '' } = useParams();
  return <AssessmentDetail key={`${assessmentId}:${managementMode}`} assessmentId={assessmentId} managementMode={managementMode} />;
}

function AssessmentDetail({ assessmentId, managementMode }: { assessmentId: string; managementMode: boolean }) {
  const { user } = useAuth();
  const { locale, t } = useLocale();
  const {
    expired: countdownExpired,
    setActiveCountdown,
    clearCountdown,
  } = useCountdown();

  const [assessment, setAssessment] = useState<AssessmentSummary | null>(null);
  const [items, setItems] = useState<AssessmentItem[]>([]);
  const [workload, setWorkload] = useState<AssessmentDetailResponse['review_workload']>();
  const [myRoles, setMyRoles] = useState<AssessmentRole[]>([]);
  const [myAttempt, setMyAttempt] = useState<AssessmentAttempt | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [tab, setTab] = useState<DetailTab>(managementMode ? 'manage' : 'solve');

  // Solve state
  const [selectedItemId, setSelectedItemId] = useState<string>('');
  const [solveSubPage, setSolveSubPage] = useState<SolveSubPage>('solve');
  const [activeSubId, setActiveSubId] = useState<string | null>(null);
  const [activeEvalId, setActiveEvalId] = useState<string | null>(null);
  const [initialEval, setInitialEval] = useState<EvaluationView | null>(null);
  // Manager state
  const [availableProblems, setAvailableProblems] = useState<ProblemSummary[]>([]);
  const [newItemProblemId, setNewItemProblemId] = useState('');
  const [newItemMaxPoints, setNewItemMaxPoints] = useState('100');
  const [newItemOrdinal, setNewItemOrdinal] = useState('');
  const [newItemOverrides, setNewItemOverrides] = useState('{}');
  const [newItemShuffleItemsOverride, setNewItemShuffleItemsOverride] = useState<'inherit' | 'on' | 'off'>('inherit');
  const [newItemShuffleOptionsOverride, setNewItemShuffleOptionsOverride] = useState<'inherit' | 'on' | 'off'>('inherit');
  const [editShuffleItems, setEditShuffleItems] = useState(false);
  const [editShuffleOptions, setEditShuffleOptions] = useState(false);
  const [savingShuffle, setSavingShuffle] = useState(false);
  const [members, setMembers] = useState<AssessmentMember[]>([]);
  const [grantUserId, setGrantUserId] = useState('');
  const [grantRole, setGrantRole] = useState<AssessmentRole>('participant');
  const [scores, setScores] = useState<AssessmentItemScore[]>([]);
  const [submissions, setSubmissions] = useState<SubmissionView[]>([]);
  const [forceOverride, setForceOverride] = useState(false);
  const [rejudgeReason, setRejudgeReason] = useState('');
  const [lastBatch, setLastBatch] = useState<RejudgeBatchView | null>(null);

  const isManager = user?.global_role === 'admin' || myRoles.includes('manager');
  const isGrader = isManager || myRoles.includes('grader');

  const assessmentRequest = useRef(0);
  const loadAssessment = useCallback(async () => {
    if (!assessmentId) return;
    const request = ++assessmentRequest.current;
    setLoading(true);
    setError(null);
    try {
      const res = await assessmentsApi.get(assessmentId);
      if (request !== assessmentRequest.current) return;
      if (managementMode && user?.global_role !== 'admin' && !res.my_roles?.includes('manager')) {
        setAssessment(null);
        return;
      }
      setAssessment(res.assessment);
      setEditShuffleItems(Boolean(res.assessment.shuffle_items));
      setEditShuffleOptions(Boolean(res.assessment.shuffle_options));
      setItems(res.items ?? []);
      setWorkload(res.review_workload);
      setMyRoles(res.my_roles ?? []);
      setMyAttempt(res.my_attempt ?? null);
      setSelectedItemId((id) => res.items?.some((item) => item.id === id) ? id : res.items?.[0]?.id ?? '');
    } catch (err) {
      if (request !== assessmentRequest.current) return;
      setAssessment(null);
      if (!(err instanceof ApiError && [400, 403, 404].includes(err.status))) {
        setError(t('common.unknownError'));
      }
    } finally {
      if (request === assessmentRequest.current) setLoading(false);
    }
  }, [assessmentId, managementMode, t, user?.global_role]);

  useEffect(() => {
    void loadAssessment();
    return () => { assessmentRequest.current++; };
  }, [loadAssessment]);

  // Synchronize topbar monochrome countdown clock with the student's active attempt.
  useEffect(() => {
    if (myAttempt && assessment) {
      setActiveCountdown({
        assessmentId: assessment.id,
        assessmentTitle: assessment.title,
        effectiveDeadline: myAttempt.effective_deadline,
      });
    } else {
      clearCountdown();
    }
    return () => {
      clearCountdown();
    };
  }, [myAttempt, assessment, setActiveCountdown, clearCountdown]);

  // Load manager datasets when switching to manager tabs.
  useEffect(() => {
    if (!assessment || !isManager || tab === 'solve') return;
    let active = true;
    async function loadTab() {
      if (tab === 'manage') {
        const result = await problemsApi.list();
        if (!active) return;
        const list = (result.problems ?? []).filter(p => p.latest_revision_id);
        setAvailableProblems(list);
        setNewItemProblemId(id => id || list[0]?.id || '');
      } else if (tab === 'members') {
        const result = await assessmentsApi.listMembers(assessmentId);
        if (active) setMembers(result.members ?? []);
      } else {
        const [gb, subs] = await Promise.all([
          assessmentsApi.getGradebook(assessmentId),
          assessmentsApi.listSubmissions(assessmentId),
        ]);
        if (!active) return;
        setScores(gb.scores ?? []);
        setSubmissions(subs.submissions ?? []);
      }
    }
    void loadTab().catch(err => {
      if (!active) return;
      if (err instanceof ApiError && [403, 404].includes(err.status)) {
        setAssessment(null);
        setError(null);
      } else setError(t('common.unknownError'));
    });
    return () => { active = false; };
  }, [assessment, assessmentId, isManager, tab, t]);

  const isClosed = Boolean(assessment?.closed_at);
  const handIn = useAssessmentHandIn(!isClosed && myAttempt?.assessment_id === assessmentId && myAttempt.user_id === user?.id ? myAttempt : null, items);
  const isReadOnly = isClosed || handIn.locked || (Boolean(myAttempt) && countdownExpired);
  const [warning, setWarning] = useState<{ item: string; issue: NonNullable<AnswerCheck['issue']>; fileIssue?: AnswerCheck['fileIssue'] }>();

  const selected = assessment && items.find((item) => item.id === selectedItemId && item.assessment_id === assessmentId);
  const problemId = selected?.problem_id;
  const revisionId = selected?.problem_revision_id;
  const target = useMemo(() => problemId && revisionId && user?.id ? {
    problemId,
    userId: user.id,
    assessment: { assessmentId, itemId: selectedItemId, revisionId, attemptId: myAttempt?.id },
  } : null, [assessmentId, selectedItemId, problemId, revisionId, myAttempt?.id, user?.id]);
  const { workspace, loadError: itemError, reload, submissions: itemSubmissions, setSubmissions: setItemSubmissions } = useSolveWorkspace(target, isReadOnly);
  const { evaluation: liveEval, refresh: refreshEval, error: reportError } = useEvaluationLiveStream({
    evaluationId: solveSubPage === 'report' ? activeEvalId : null,
    initialEvaluation: initialEval,
    onUpdate: (run) => setItemSubmissions((rows) => rows.map((sub) => updateSubmissionResult(sub, run))),
  });
  useLayoutEffect(() => {
    if (myAttempt && workspace) handIn.pending.set(selectedItemId, workspace.deadlineAnswer);
  }, [handIn.pending, selectedItemId, myAttempt, workspace]);
  useEffect(() => {
    if (handIn.result?.submitted.includes(selectedItemId)) reload();
  }, [handIn.result]);
  const visibleError = error ?? (workspace?.revision.problem_kind === 'group' ? null : workspace?.submitError);
  const solveInteractive = !loading && tab === 'solve' && solveSubPage === 'solve' && !!workspace &&
    (workspace.revision.problem_kind === 'group' || workspace.ready);
  useEffect(() => {
    if (solveInteractive) markNavigationInteractive();
  }, [solveInteractive]);
  useEffect(() => {
    if (error || (itemError && itemError.code !== 'ATTEMPT_REQUIRED')) markNavigationFailed();
  }, [error, itemError]);

  async function handleStartAttempt() {
    if (!assessmentId) return;
    setError(null);
    setNotice(null);
    try {
      const res = await assessmentsApi.startAttempt(assessmentId);
      setMyAttempt(res.attempt);
      setNotice(
        `${t('assessments.attemptStarted')}: ${formatDateTime(res.attempt.effective_deadline, locale)}`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  function handleSubmit(confirmed = false) {
    if (!workspace?.canSubmit) return;
    const { revision, answerProps } = workspace;
    if (!confirmed && isSubjectivePlugin(revision.plugin_id)) {
      const { issue, fileIssue } = checkSubjectiveAnswer(revision.public_problem_config, answerProps.value.text, !!answerProps.attachments?.length, answerProps.value.inline_images);
      if (issue) {
        setWarning({ item: selectedItemId, issue, fileIssue });
        return;
      }
    }
    setWarning(undefined);
    setError(null);
    void workspace.submit(({ submission, evaluation }) => {
      setActiveSubId(submission.id);
      setActiveEvalId(evaluation.id);
      setInitialEval(evaluation);
      setSolveSubPage('report');
    });
  }

  async function handleCloseAssessment() {
    if (!assessmentId) return;
    setError(null);
    try {
      await assessmentsApi.close(assessmentId);
      await loadAssessment();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleSaveShufflePolicy() {
    if (!assessmentId || savingShuffle) return;
    setSavingShuffle(true);
    setError(null);
    setNotice(null);
    try {
      const res = await assessmentsApi.update(assessmentId, {
        shuffle_items: editShuffleItems,
        shuffle_options: editShuffleOptions,
      });
      setAssessment(res.assessment);
      setNotice(t('assessments.shufflePolicySaved'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSavingShuffle(false);
    }
  }

  async function handleUpdateItemShuffleOverride(
    item: AssessmentItem,
    field: 'shuffle_items' | 'shuffle_options',
    value: 'inherit' | 'on' | 'off',
  ) {
    if (!assessmentId) return;
    setError(null);
    try {
      const nextOverrides: Record<string, unknown> = { ...(item.policy_overrides ?? {}) };
      if (value === 'inherit') {
        delete nextOverrides[field];
      } else {
        nextOverrides[field] = value === 'on';
      }
      const res = await assessmentsApi.updateItem(assessmentId, item.id, {
        policy_overrides: nextOverrides,
      });
      setItems((prev) => prev.map((it) => (it.id === item.id ? res.item : it)));
      setNotice(t('assessments.shufflePolicySaved'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleAddItem() {
    if (!assessmentId || !newItemProblemId) return;
    setError(null);
    try {
      const overrides = newItemOverrides.trim()
        ? (JSON.parse(newItemOverrides) as Record<string, unknown>)
        : {};
      if (newItemShuffleItemsOverride !== 'inherit') {
        overrides.shuffle_items = newItemShuffleItemsOverride === 'on';
      }
      if (newItemShuffleOptionsOverride !== 'inherit') {
        overrides.shuffle_options = newItemShuffleOptionsOverride === 'on';
      }
      await assessmentsApi.addItem(assessmentId, {
        problem_id: newItemProblemId,
        max_points: Number(newItemMaxPoints) || 100,
        ordinal: newItemOrdinal.trim() ? Number(newItemOrdinal) : 0,
        policy_overrides: overrides,
      });
      await loadAssessment();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleGrantMember() {
    if (!assessmentId || !grantUserId.trim()) return;
    setError(null);
    try {
      await assessmentsApi.grantMember(assessmentId, grantUserId.trim(), grantRole);
      if (grantRole !== 'participant') await loadAssessment();
      setGrantUserId('');
      const res = await assessmentsApi.listMembers(assessmentId);
      setMembers(res.members ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleRevokeMember(userId: string, role: AssessmentRole) {
    if (!assessmentId) return;
    setError(null);
    try {
      await assessmentsApi.revokeMember(assessmentId, userId, role);
      if (role !== 'participant') await loadAssessment();
      const res = await assessmentsApi.listMembers(assessmentId);
      setMembers(res.members ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleRebuildGradebook() {
    if (!assessmentId) return;
    setError(null);
    setNotice(null);
    try {
      await assessmentsApi.rebuildGradebook(assessmentId);
      const gb = await assessmentsApi.getGradebook(assessmentId);
      setScores(gb.scores ?? []);
      setNotice(t('assessments.gradebookRebuilt'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleBatchRejudge() {
    if (!assessmentId) return;
    if (forceOverride && !rejudgeReason.trim()) {
      setError(t('assessments.rejudgeReasonRequired'));
      return;
    }
    setError(null);
    setNotice(null);
    try {
      const res = await assessmentsApi.createRejudgeBatch({
        assessment_id: assessmentId,
        force_override_reviewed: forceOverride,
        reason: rejudgeReason.trim() || undefined,
      });
      setLastBatch(res.batch);
      setNotice(`${t('assessments.batchRejudgeCreated')} (${shortId(res.batch.id)})`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleSingleRejudge(submissionId: string) {
    if (forceOverride && !rejudgeReason.trim()) {
      setError(t('assessments.rejudgeReasonRequired'));
      return;
    }
    setError(null);
    setNotice(null);
    try {
      await assessmentsApi.rejudgeSubmission(submissionId, {
        force_override_reviewed: forceOverride,
        reason: rejudgeReason.trim() || undefined,
      });
      setNotice(t('assessments.singleRejudgeCreated'));
      const subs = await assessmentsApi.listSubmissions(assessmentId);
      setSubmissions(subs.submissions ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  if (loading) {
    return <div className="card card-pad">{t('common.loading')}</div>;
  }

  if (!assessment) {
    return <UnavailablePage retry={error ? loadAssessment : undefined} />;
  }

  return (
    <div className="solve-page" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
      {/* Header & Tabs */}
      <div
        className="card card-pad"
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
        }}
      >
        <div>
          <h1 style={{ margin: 0, fontSize: '20px', fontWeight: 700 }}>{assessment.title}</h1>
          <div style={{ fontSize: '13px', color: 'var(--text-soft)', marginTop: '4px' }}>
            {formatDateTime(assessment.starts_at, locale)} — {formatDateTime(assessment.ends_at, locale)}
          </div>
        </div>

        <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
          {user?.global_role === 'student' && !myAttempt && !isClosed && (
            <button
              type="button"
              className="btn btn-sm btn-primary"
              data-testid="start-attempt-btn"
              onClick={() => void handleStartAttempt()}
            >
              {t('assessments.startAttempt')}
            </button>
          )}
          {isGrader && (
            <Link className="btn btn-sm" to={`/review?assessmentId=${assessment.id}`}>
              {t('assessments.openReviewWorkbench')}
            </Link>
          )}
          {isManager && !isClosed && (
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void handleCloseAssessment()}
            >
              {t('assessments.closeAssessment')}
            </button>
          )}
        </div>
      </div>

      {warning?.item === selectedItemId && workspace?.canSubmit && (
        <div className="group-dialog" role="dialog" aria-modal="true" aria-labelledby="confirm-hand-in"
          onKeyDown={event => { if (event.key === 'Escape') setWarning(undefined); }}>
          <div className="card card-pad">
            <h2 id="confirm-hand-in">{t('groupSolving.unansweredTitle')}</h2>
            <p>{workspace.revision.title} — {t(warning.issue)}{warning.fileIssue && ` · ${t(warning.fileIssue)}`}</p>
            <p>{t('answerControl.handInConsequence')}</p>
            <div className="group-actions">
              <button type="button" autoFocus className="btn btn-sm" onClick={() => setWarning(undefined)}>{t('groupSolving.continueEditing')}</button>
              <button type="button" className="btn btn-sm btn-primary" onClick={() => handleSubmit(true)}>{t('answerControl.submitAnyway')}</button>
            </div>
          </div>
        </div>
      )}
      {!!handIn.result?.submitted.length && <div className="alert alert-ok" role="status">{t('assessments.autoSubmitted', { count: handIn.result.submitted.length })}</div>}
      {!!handIn.result?.failures.length && <div className="alert alert-err" role="alert">{t('assessments.autoFailed', { items: handIn.result.failures.join(', ') })}</div>}
      {/* Expiry / Closed Readonly Banners */}
      {isClosed && (
        <div className="alert alert-warn" data-testid="assessment-closed-banner">
          {t('assessments.assessmentClosedBanner')}
        </div>
      )}
      {!isClosed && myAttempt && countdownExpired && (
        <div className="alert alert-err" data-testid="countdown-expired-banner" role="alert">
          {t('assessments.countdownExpiredBanner')}
        </div>
      )}

      {visibleError && (
        <div className="alert alert-err" role="alert">
          {visibleError}
        </div>
      )}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {/* Role Tabs */}
      <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
        <button
          type="button"
          className={`btn btn-sm${tab === 'solve' ? ' btn-primary' : ''}`}
          onClick={() => setTab('solve')}
        >
          {t('assessments.tabSolve')}
        </button>
        {isManager && (
          <>
            <button
              type="button"
              className={`btn btn-sm${tab === 'manage' ? ' btn-primary' : ''}`}
              onClick={() => setTab('manage')}
            >
              {t('assessments.tabManage')}
            </button>
            <button
              type="button"
              className={`btn btn-sm${tab === 'members' ? ' btn-primary' : ''}`}
              onClick={() => setTab('members')}
            >
              {t('assessments.tabMembers')}
            </button>
            <button
              type="button"
              className={`btn btn-sm${tab === 'gradebook' ? ' btn-primary' : ''}`}
              onClick={() => setTab('gradebook')}
            >
              {t('assessments.tabGradebook')}
            </button>
          </>
        )}
      </div>

      {/* Tab 1: Solve */}
      {tab === 'solve' && (
        <div className="solve-flow" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          {items.length === 0 ? (
            <div className="card card-pad" style={{ color: 'var(--text-soft)' }}>
              {t('assessments.itemsEmpty')}
            </div>
          ) : (
            <>
              <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                {items.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    className={`btn btn-sm${selectedItemId === item.id ? ' btn-primary' : ''}`}
                    onClick={() => {
                      if (item.id === selectedItemId) return;
                      setSelectedItemId(item.id);
                      setSolveSubPage('solve');
                      setActiveSubId(null);
                      setActiveEvalId(null);
                      setInitialEval(null);
                    }}
                  >
                    #{item.ordinal} ({item.max_points} pts)
                  </button>
                ))}
              </div>

              {target && !workspace && !itemError && <div className="card card-pad">{t('common.loading')}</div>}
              {itemError && itemError.code !== 'ATTEMPT_REQUIRED' && (
                <div role="alert" className="alert alert-err">
                  {itemError.message}{' '}
                  <button type="button" className="btn btn-sm" onClick={reload}>{t('common.retry')}</button>
                </div>
              )}
              {itemError?.code === 'ATTEMPT_REQUIRED' && (
                <div
                  className="card card-pad"
                  data-testid="attempt-required-prompt"
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: '12px',
                    flexWrap: 'wrap',
                  }}
                >
                  <span style={{ fontSize: '14px', color: 'var(--text-muted)' }}>
                    {t('assessments.attemptRequiredToViewShuffled')}
                  </span>
                  {user?.global_role === 'student' && !myAttempt && !isClosed && (
                    <button
                      type="button"
                      className="btn btn-sm btn-primary"
                      onClick={() => void handleStartAttempt()}
                    >
                      {t('assessments.startAttempt')}
                    </button>
                  )}
                </div>
              )}

              {workspace && (() => {
                const { revision: itemRevision, descriptor, memberDescriptors, answerProps, canSubmit, submitting } = workspace;
                const objectiveProgress = workspace.inline && workspace.ready
                  ? computeObjectiveAnswerProgress(itemRevision.public_problem_config, answerProps.value) : null;
                const draftSaved = workspace.draftSaved && hasNonEmptyAnswerContent(answerProps.value);
                const reportSubmission = solveSubPage === 'report' ? itemSubmissions.find(s => s.id === activeSubId) ?? submissions.find(s => s.id === activeSubId) : undefined;
                return (
                  <>
                    <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                      <button
                        type="button"
                        data-testid="subtab-solve"
                        className={`btn btn-sm${solveSubPage === 'solve' ? ' btn-primary' : ''}`}
                        onClick={() => setSolveSubPage('solve')}
                      >
                        {t('problems.subSolve')}
                      </button>
                      <button
                        type="button"
                        data-testid="subtab-report"
                        className={`btn btn-sm${solveSubPage === 'report' ? ' btn-primary' : ''}`}
                        onClick={() => { setInitialEval(null); setSolveSubPage('report'); }}
                      >
                        {t('problems.subReport')}
                      </button>
                      <button
                        type="button"
                        data-testid="subtab-submissions"
                        className={`btn btn-sm${solveSubPage === 'submissions' ? ' btn-primary' : ''}`}
                        onClick={() => setSolveSubPage('submissions')}
                      >
                        {t('problems.subSubmissions')} ({workspace.historyStatus === 'ready' ? itemSubmissions.length : '…'})
                      </button>
                    </div>

                    {workspace.historyStatus === 'pending' && <span role="status">{t('solvePage.restoring')}</span>}
                    {workspace.historyStatus === 'failed' && <div className="alert alert-warn" role="alert">{t('solvePage.historyFailed')}</div>}
                    {solveSubPage === 'solve' && (
                      <ProblemImageSource.Provider value={assessmentImageSource(assessmentId, selectedItemId)}>
                        {itemRevision.problem_kind === 'group' ? (
                          <ProblemGroupSolver
                            {...workspace.groupProps}
                            onSubmitGroup={canSubmit ? handleSubmit : undefined}
                            footerMeta={
                              myAttempt
                                ? `${t('assessments.attemptStarted')}: ${formatDateTime(myAttempt.effective_deadline, locale)}`
                                : undefined
                            }
                          />
                        ) : !workspace.ready ? (
                          <SolveUnavailable workspace={workspace} submitTestId="assessment-submit-btn" />
                        ) : objectiveProgress ? (
                          <div className="va-grid-sheet" data-testid="solve-layout-inline-sheet">
                            <section className="card va-pane-locked">
                              <div className="card-head">
                                <strong>{itemRevision.title}</strong>
                                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                                  {draftSaved && (
                                    <span className="badge" data-testid="local-draft-saved-badge">
                                      {t('problems.draftSavedLocally')}
                                    </span>
                                  )}
                                  <span className="badge mono">{itemRevision.plugin_id}</span>
                                </div>
                              </div>
                              <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                                <AnswerInputSlot {...answerProps} />
                              </div>
                            </section>

                            <aside className="card va-pane-locked">
                              <div className="card-head">
                                <strong>{t('problems.answerSheetTitle')}</strong>
                                {isReadOnly && <span className="badge badge-err mono">readonly</span>}
                              </div>
                              <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                                <div
                                  className="mono"
                                  data-testid="assessment-answer-sheet-progress"
                                  style={{ fontSize: '13px', color: 'var(--text-soft)' }}
                                >
                                  {objectiveProgress.answered} / {objectiveProgress.total}
                                </div>
                                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                                  {objectiveProgress.slots.map((slot) => (
                                    <span
                                      key={slot.id}
                                      className={`badge mono${slot.filled ? ' badge-ok' : ''}`}
                                    >
                                      {slot.label}
                                    </span>
                                  ))}
                                </div>
                              </div>
                              <div className="va-pane-foot">
                                <span className="mono" style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                                  {myAttempt
                                    ? `${t('assessments.attemptStarted')}: ${formatDateTime(myAttempt.effective_deadline, locale)}`
                                    : ''}
                                </span>
                                <button
                                  type="button"
                                  className="btn btn-primary"
                                  data-testid="assessment-submit-btn"
                                  disabled={!canSubmit}
                                  onClick={() => void handleSubmit()}
                                >
                                  {submitting ? t('problems.submitting') : t('problems.submitAnswer')}
                                </button>
                              </div>
                            </aside>
                          </div>
                        ) : (
                          <SolveSplit
                            heading={<>
                              <strong>{itemRevision.title}</strong>
                              <span className="badge mono">{itemRevision.plugin_id}</span>
                            </>}
                            statement={<SafeMarkdown content={itemRevision.statement_md} />}
                            actions={isReadOnly && <span className="badge badge-err mono">readonly</span>}
                            footer={
                              <>
                                <span className="mono" style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                                  {myAttempt
                                    ? `${t('assessments.attemptStarted')}: ${formatDateTime(myAttempt.effective_deadline, locale)}`
                                    : ''}
                                </span>
                                <button
                                  type="button"
                                  className="btn btn-primary"
                                  data-testid="assessment-submit-btn"
                                  disabled={!canSubmit}
                                  onClick={() => void handleSubmit()}
                                >
                                  {submitting ? t('problems.submitting') : t('problems.submitAnswer')}
                                </button>
                              </>
                            }
                          >
                            <AnswerInputSlot {...answerProps} />
                          </SolveSplit>
                        )}
                      </ProblemImageSource.Provider>
                    )}

                    {solveSubPage === 'report' && (
                      <div data-testid="subpage-report" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                        <div>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => setSolveSubPage('solve')}
                          >
                            {t('problems.backToSolve')}
                          </button>
                        </div>
                        {reportError ? (
                          <div role="alert" className="alert alert-err">
                            {t(reportError)} <button type="button" className="btn btn-sm" onClick={() => void refreshEval()}>{t('common.retry')}</button>
                          </div>
                        ) : liveEval && liveEval.id === activeEvalId && liveEval.submission_id === activeSubId ? (
                          <div className="card card-pad">
                            <ProblemImageSource.Provider value={assessmentImageSource(assessmentId, selectedItemId)}>
                              <GradeReportWidget
                                key={liveEval.id}
                                onSelectRun={(id) => { setInitialEval(null); setActiveEvalId(id); }}
                                evaluation={liveEval}
                                submissionId={activeSubId}
                                submission={reportSubmission}
                                groupMembers={itemRevision.group_members}
                                descriptor={descriptor}
                                memberDescriptors={memberDescriptors}
                                slotMode={isGrader ? 'review' : 'readonly'}
                                canRejudgeMembers={isManager}
                                canReviewMembers={isManager || (isGrader && !!reportSubmission && reportSubmission.user_id !== user?.id)}
                                onRefresh={() => void refreshEval()}
                              />
                              <SubmittedAnswer submission={reportSubmission} config={itemRevision.public_problem_config} />
                              <AnswerAttachments submission={reportSubmission} />
                            </ProblemImageSource.Provider>
                          </div>
                        ) : (
                          <div className="card card-pad" style={{ color: 'var(--text-soft)' }}>
                            {activeEvalId ? t('common.loading') : t('submissions.empty')}
                          </div>
                        )}
                      </div>
                    )}

                    {solveSubPage === 'submissions' && (
                      <section className="card" data-testid="subpage-submissions">
                        <div className="card-head">
                          <strong>{t('problems.subSubmissions')}</strong>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => setSolveSubPage('solve')}
                          >
                            {t('problems.backToSolve')}
                          </button>
                        </div>
                        {workspace.historyStatus === 'pending' ? <div className="card-pad">{t('common.loading')}</div> : itemSubmissions.length === 0 ? (
                          <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
                            {t('submissions.empty')}
                          </div>
                        ) : (
                          <div style={{ overflowX: 'auto' }}>
                            <table className="tbl">
                              <thead>
                                <tr>
                                  <th>{t('submissions.colSubId')}</th>
                                  <th>{t('submissions.colStatus')}</th>
                                  <th>{t('submissions.colVerdict')}</th>
                                  <th>{t('submissions.colScore')}</th>
                                  <th>{t('submissions.colTime')}</th>
                                </tr>
                              </thead>
                              <tbody>
                                {itemSubmissions.map((sub) => (
                                  <ResourceRow key={sub.id} active={Boolean(sub.active_evaluation_id)}>
                                    <td className="mono" title={sub.id}>
                                      {sub.active_evaluation_id ? (
                                        <button
                                          type="button"
                                          data-row-link aria-label={t('submissions.viewReport')}
                                          onClick={() => {
                                            setActiveSubId(sub.id);
                                            setActiveEvalId(sub.active_evaluation_id ?? null);
                                            setInitialEval(null);
                                            setSolveSubPage('report');
                                          }}
                                        >
                                          {shortId(sub.id)}
                                        </button>
                                      ) : shortId(sub.id)}
                                    </td>
                                    <SubmissionResultCells submission={sub} maximum={selected?.max_points} />
                                    <td className="mono">{formatDateTime(sub.created_at, locale)}</td>
                                  </ResourceRow>
                                ))}
                              </tbody>
                            </table>
                          </div>
                        )}
                      </section>
                    )}
                  </>
                );
              })()}
            </>
          )}
        </div>
      )}

      {isManager && workload && (tab === 'manage' || tab === 'members') && (
        <section className={`alert ${workload.reviewers ? '' : 'alert-warn'}`}>
          <strong>{t('assessments.reviewWorkload', { ...workload, points: Number(workload.points.toFixed(2)) })}</strong>
          <div>{t(workload.reviewers ? 'assessments.reviewStaffed' : 'assessments.reviewUnstaffed')}</div>
          {tab === 'manage' && <button className="btn btn-sm" type="button" onClick={() => setTab('members')}>
            {t('assessments.assignReviewers')}
          </button>}
        </section>
      )}

      {/* Tab 2: Manage Items */}
      {tab === 'manage' && isManager && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }} data-testid="assessment-shuffle-policy-card">
            <div style={{ fontWeight: 700 }}>{t('assessments.shufflePolicyTitle')}</div>
            <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
              {t('assessments.shufflePolicyHint')}
            </div>
            <div style={{ display: 'flex', gap: '16px', flexWrap: 'wrap', alignItems: 'center' }}>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px', cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={editShuffleItems}
                  onChange={(e) => setEditShuffleItems(e.target.checked)}
                  data-testid="manage-shuffle-items-toggle"
                />
                <span>{t('assessments.shuffleItemsLabel')}</span>
              </label>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px', cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={editShuffleOptions}
                  onChange={(e) => setEditShuffleOptions(e.target.checked)}
                  data-testid="manage-shuffle-options-toggle"
                />
                <span>{t('assessments.shuffleOptionsLabel')}</span>
              </label>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={savingShuffle}
                onClick={() => void handleSaveShufflePolicy()}
                data-testid="manage-save-shuffle-btn"
              >
                {t('assessments.saveShufflePolicy')}
              </button>
            </div>
          </div>

          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            <div style={{ fontWeight: 700 }}>{t('assessments.addItemTitle')}</div>
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))',
                gap: '10px',
              }}
            >
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('assessments.addItemProblem')}
                </div>
                <select
                  className="input"
                  value={newItemProblemId}
                  onChange={(e) => setNewItemProblemId(e.target.value)}
                >
                  {availableProblems.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.title} ({p.visibility})
                    </option>
                  ))}
                </select>
              </label>
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('assessments.addItemMaxPoints')}
                </div>
                <input
                  type="number"
                  min="1"
                  className="input mono"
                  value={newItemMaxPoints}
                  onChange={(e) => setNewItemMaxPoints(e.target.value)}
                />
              </label>
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('assessments.addItemOrdinal')}
                </div>
                <input
                  type="number"
                  min="0"
                  className="input mono"
                  value={newItemOrdinal}
                  onChange={(e) => setNewItemOrdinal(e.target.value)}
                />
              </label>
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('assessments.shuffleItemsLabel')}
                </div>
                <select
                  className="input"
                  value={newItemShuffleItemsOverride}
                  onChange={(e) => setNewItemShuffleItemsOverride(e.target.value as 'inherit' | 'on' | 'off')}
                  data-testid="add-item-shuffle-items-select"
                >
                  <option value="inherit">{t('assessments.overrideInherit')}</option>
                  <option value="on">{t('assessments.overrideEnabled')}</option>
                  <option value="off">{t('assessments.overrideDisabled')}</option>
                </select>
              </label>
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('assessments.shuffleOptionsLabel')}
                </div>
                <select
                  className="input"
                  value={newItemShuffleOptionsOverride}
                  onChange={(e) => setNewItemShuffleOptionsOverride(e.target.value as 'inherit' | 'on' | 'off')}
                  data-testid="add-item-shuffle-options-select"
                >
                  <option value="inherit">{t('assessments.overrideInherit')}</option>
                  <option value="on">{t('assessments.overrideEnabled')}</option>
                  <option value="off">{t('assessments.overrideDisabled')}</option>
                </select>
              </label>
            </div>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.addItemOverrides')}
              </div>
              <textarea
                className="input mono"
                rows={2}
                value={newItemOverrides}
                onChange={(e) => setNewItemOverrides(e.target.value)}
              />
            </label>
            <div>
              <button type="button" className="btn btn-sm btn-primary" onClick={() => void handleAddItem()}>
                {t('assessments.addItemSubmit')}
              </button>
            </div>

            <table className="tbl">
              <thead>
                <tr>
                  <th>#</th>
                  <th>problem_id</th>
                  <th>problem_revision_id</th>
                  <th>{t('assessments.addItemMaxPoints')}</th>
                  <th>{t('assessments.colShuffleOverride')}</th>
                </tr>
              </thead>
              <tbody>
                {items.map((it) => {
                  const ov = (it.policy_overrides ?? {}) as Record<string, unknown>;
                  const itemsVal: 'inherit' | 'on' | 'off' =
                    typeof ov.shuffle_items === 'boolean' ? (ov.shuffle_items ? 'on' : 'off') : 'inherit';
                  const optsVal: 'inherit' | 'on' | 'off' =
                    typeof ov.shuffle_options === 'boolean' ? (ov.shuffle_options ? 'on' : 'off') : 'inherit';
                  return (
                    <tr key={it.id}>
                      <td className="mono">{it.ordinal}</td>
                      <td className="mono">{it.problem_id}</td>
                      <td className="mono">{it.problem_revision_id}</td>
                      <td className="mono">{it.max_points}</td>
                      <td>
                        <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                          <select
                            className="input"
                            style={{ width: 'auto', padding: '2px 6px', fontSize: '12px' }}
                            aria-label={t('assessments.shuffleItemsLabel')}
                            value={itemsVal}
                            onChange={(e) =>
                              void handleUpdateItemShuffleOverride(
                                it,
                                'shuffle_items',
                                e.target.value as 'inherit' | 'on' | 'off',
                              )
                            }
                          >
                            <option value="inherit">{t('assessments.overrideInherit')}</option>
                            <option value="on">{t('assessments.overrideEnabled')}</option>
                            <option value="off">{t('assessments.overrideDisabled')}</option>
                          </select>
                          <select
                            className="input"
                            style={{ width: 'auto', padding: '2px 6px', fontSize: '12px' }}
                            aria-label={t('assessments.shuffleOptionsLabel')}
                            value={optsVal}
                            onChange={(e) =>
                              void handleUpdateItemShuffleOverride(
                                it,
                                'shuffle_options',
                                e.target.value as 'inherit' | 'on' | 'off',
                              )
                            }
                          >
                            <option value="inherit">{t('assessments.overrideInherit')}</option>
                            <option value="on">{t('assessments.overrideEnabled')}</option>
                            <option value="off">{t('assessments.overrideDisabled')}</option>
                          </select>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* Tab 3: Members & Roles */}
      {tab === 'members' && isManager && (
        <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div style={{ fontWeight: 700 }}>{t('assessments.grantMemberTitle')}</div>
          <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', maxWidth: '620px' }}>
            <input
              className="input mono"
              style={{ flex: 1, minWidth: '220px' }}
              placeholder={t('assessments.memberUserId')}
              value={grantUserId}
              onChange={(e) => setGrantUserId(e.target.value)}
            />
            <select
              className="input"
              style={{ width: 'auto' }}
              value={grantRole}
              onChange={(e) => setGrantRole(e.target.value as AssessmentRole)}
            >
              <option value="participant">{t('assessments.roleParticipant')}</option>
              <option value="grader">{t('assessments.roleGrader')}</option>
              <option value="manager">{t('assessments.roleManager')}</option>
            </select>
            <button type="button" className="btn btn-sm btn-primary" onClick={() => void handleGrantMember()}>
              {t('assessments.grantBtn')}
            </button>
          </div>

          {members.length === 0 ? (
            <div style={{ color: 'var(--text-soft)' }}>{t('assessments.membersEmpty')}</div>
          ) : (
            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('assessments.memberUserId')}</th>
                  <th>{t('assessments.memberRole')}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {members.map((m) => (
                  <tr key={`${m.user_id}-${m.role}`}>
                    <td className="mono">{m.user_id}</td>
                    <td>
                      <span className="badge badge-accent">{m.role}</span>
                    </td>
                    <td>
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => void handleRevokeMember(m.user_id, m.role)}
                      >
                        {t('assessments.revokeBtn')}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      )}

      {/* Tab 4: Gradebook & Rejudge */}
      {tab === 'gradebook' && isManager && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <strong>{t('assessments.gradebookTitle')}</strong>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void handleRebuildGradebook()}
              >
                {t('assessments.rebuildGradebook')}
              </button>
            </div>
            {scores.length === 0 ? (
              <div style={{ color: 'var(--text-soft)' }}>{t('assessments.gradebookEmpty')}</div>
            ) : (
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{t('assessments.colUser')}</th>
                    <th>{t('assessments.colItem')}</th>
                    <th>{t('assessments.colEffectivePoints')}</th>
                    <th>{t('submissions.colVerdict')}</th>
                    <th>{t('assessments.colSubmissionCount')}</th>
                  </tr>
                </thead>
                <tbody>
                  {scores.map((s) => (
                    <tr key={`${s.user_id}-${s.assessment_item_id}`}>
                      <td className="mono">{s.user_id}</td>
                      <td className="mono" title={s.assessment_item_id}>{shortId(s.assessment_item_id)}</td>
                      <td className="mono">{s.effective_points?.toFixed(2) ?? '—'}</td>
                      <td>
                        {s.effective_verdict ? (
                          <span className={`badge ${verdictBadgeClass(s.effective_verdict)}`}>
                            {s.effective_verdict}
                          </span>
                        ) : (
                          '—'
                        )}
                      </td>
                      <td className="mono">{s.submission_count}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>

          {/* Rejudge Controls (Single, Batch, Force Override with Required Reason) */}
          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
            <strong>{t('assessments.rejudgeSectionTitle')}</strong>
            <label style={{ display: 'flex', alignItems: 'center', gap: '8px', fontSize: '13.5px' }}>
              <input
                type="checkbox"
                checked={forceOverride}
                onChange={(e) => setForceOverride(e.target.checked)}
              />
              <span>{t('assessments.forceOverrideLabel')}</span>
            </label>
            {forceOverride && (
              <div className="alert alert-warn">{t('assessments.forceOverrideWarning')}</div>
            )}
            <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
              <input
                className="input"
                style={{ flex: 1, minWidth: '240px' }}
                placeholder={t('assessments.rejudgeReasonPlaceholder')}
                value={rejudgeReason}
                onChange={(e) => setRejudgeReason(e.target.value)}
              />
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() => void handleBatchRejudge()}
              >
                {t('assessments.batchRejudgeSubmit')}
              </button>
            </div>
            {lastBatch && (
              <div className="alert" style={{ fontSize: '13px' }}>
                <code className="mono">{lastBatch.id}</code> · {lastBatch.status} · enqueued:{' '}
                {lastBatch.enqueued_count}, skipped: {lastBatch.skipped_count}
              </div>
            )}

            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('submissions.colSubId')}</th>
                  <th>{t('assessments.colUser')}</th>
                  <th>{t('submissions.colStatus')}</th>
                  <th>{t('submissions.colScore')}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {submissions.map((sub) => (
                  <tr key={sub.id}>
                    <td className="mono" title={sub.id}>{shortId(sub.id)}</td>
                    <td className="mono" title={sub.user_id}>{shortId(sub.user_id)}</td>
                    <td>
                      <span className="badge">{sub.effective_status}</span>{' '}
                      {sub.has_review_record && (
                        <span className="badge badge-accent">{t('submissions.reviewedBadge')}</span>
                      )}
                    </td>
                    <td className="mono">
                      {formatNormalizedScore(sub.effective_normalized_score)}
                    </td>
                    <td style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                      {sub.active_evaluation_id && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => {
                            setActiveSubId(sub.id);
                            setActiveEvalId(sub.active_evaluation_id ?? null);
                            setInitialEval(null);
                            if (sub.assessment_item_id) {
                              setSelectedItemId(sub.assessment_item_id);
                            }
                            setTab('solve');
                            setSolveSubPage('report');
                          }}
                        >
                          {t('submissions.viewReport')}
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => void handleSingleRejudge(sub.id)}
                      >
                        {t('assessments.singleRejudgeBtn')}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
