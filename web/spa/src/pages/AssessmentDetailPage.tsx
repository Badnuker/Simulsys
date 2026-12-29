import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { UnavailablePage } from '../components/layout/UnavailablePage';
import { ResourceCrumb } from '../components/layout/ResourceCrumb';
import { AssessmentManagement } from './AssessmentManagement';
import { AnswerInputSlot } from '../components/plugin/AnswerInputSlot';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { assessmentReportUrl } from '../components/widgets/EvaluationHistory';
import { useSubmissionReport } from './useSubmissionReport';
import { ResourceRow } from '../components/common/ResourceRow';
import { SubmissionResultCells, updateSubmissionResult } from '../components/widgets/SubmissionResult';
import { AnswerAttachments } from '../components/widgets/AnswerAttachments';
import { SubmittedAnswer } from '../components/widgets/AnswerMarkdown';
import { ProblemGroupSolver } from '../components/widgets/ProblemGroupSolver';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { SolveSplit } from '../components/widgets/SolveSplit';
import { SolveActions } from './SolveActions';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { solveStatement } from '../utils/solveStatement';
import { SolveFocus, useSolveFocus } from '../components/widgets/SolveFocus';
import { SolveConstraints } from '../components/widgets/SolveConstraints';
import { ConfirmDialog, Dialog, DialogClose } from '../components/ui/Dialog';
import { assessmentImageSource, ProblemImageSource } from '../contexts/ProblemImages';
import { useAuth } from '../contexts/AuthContext';
import { useCountdown } from '../contexts/CountdownContext';
import { useLocale } from '../contexts/LocaleContext';
import { useEvaluationLiveStream } from '../hooks/useEvaluationLiveStream';
import type {
  AssessmentAttempt,
  AssessmentDetailResponse,
  AssessmentItem,
  AssessmentRole,
  AssessmentSummary,
  EvaluationView,
  SubmissionView,
} from '../types/api';
import {
  formatDateTime,
  shortId,
} from '../utils/format';
import { computeObjectiveAnswerProgress } from '../utils/objectiveProgress';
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
    formatted: countdown,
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
  const [localTab, setLocalTab] = useState<DetailTab>(managementMode ? 'manage' : 'solve');

  // Solve state
  const [params, setParams] = useSearchParams();
  const [pickedItemId, setPickedItemId] = useState('');
  const linkedItem = params.get('itemId');
  const selectedItemId = linkedItem ?? pickedItemId;
  const linkedReport = params.get('tab') === 'report';
  const tab = linkedReport ? 'solve' : localTab;
  const [localPage, setLocalPage] = useState<SolveSubPage>('solve');
  const solveSubPage = linkedReport ? 'report' : localPage;
  const solving = tab === 'solve' && solveSubPage === 'solve';
  const focus = useSolveFocus(solving);
  const [opened, setOpened] = useState<{ submission: SubmissionView; evaluation?: EvaluationView } | null>(null);
  const [confirmClose, setConfirmClose] = useState(false);
  const [closing, setClosing] = useState(false);
  const [closeError, setCloseError] = useState<string>();

  const isManager = user?.global_role === 'admin' || myRoles.includes('manager');
  const isGrader = isManager || myRoles.includes('grader');

  const onRevoked = useCallback(() => setAssessment(null), []);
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
      setItems(res.items ?? []);
      setWorkload(res.review_workload);
      setMyRoles(res.my_roles ?? []);
      setMyAttempt(managementMode ? null : res.my_attempt ?? null);
      setPickedItemId((id) => res.items?.some((item) => item.id === id) ? id : res.items?.[0]?.id ?? '');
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

  // Close command navigation before painting a timed workspace, including a resumed attempt.
  useLayoutEffect(() => {
    if (myAttempt && assessment) {
      setActiveCountdown({
        timed: tab === 'solve' && assessment.duration_seconds != null,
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
  }, [myAttempt, assessment, tab, setActiveCountdown, clearCountdown]);

  const isClosed = Boolean(assessment?.closed_at);
  const handIn = useAssessmentHandIn(!isClosed && myAttempt?.assessment_id === assessmentId && myAttempt.user_id === user?.id ? myAttempt : null, items);
  const isReadOnly = isClosed || handIn.locked || (Boolean(myAttempt) && countdownExpired);
  const [warning, setWarning] = useState<{ item: string; issue: NonNullable<AnswerCheck['issue']>; fileIssue?: AnswerCheck['fileIssue'] }>();

  const selected = assessment && items.find((item) => item.id === selectedItemId && item.assessment_id === assessmentId);
  const problemId = selected?.problem_id;
  const revisionId = selected?.problem_revision_id;
  const target = useMemo(() => tab === 'solve' && problemId && revisionId && user?.id ? {
    problemId,
    userId: user.id,
    assessment: { assessmentId, itemId: selectedItemId, revisionId, attemptId: myAttempt?.id },
  } : null, [tab, assessmentId, selectedItemId, problemId, revisionId, myAttempt?.id, user?.id]);
  const { workspace, loadError: itemError, reload, submissions: itemSubmissions, setSubmissions: setItemSubmissions } = useSolveWorkspace(target, isReadOnly);
  const showingReport = tab === 'solve' && solveSubPage === 'report' && !!target && (!linkedReport || !!linkedItem);
  const localReport = opened?.submission.assessment_item_id === selectedItemId ? opened : null;
  const submissionId = linkedReport ? params.get('submissionId') : localReport?.submission.id;
  const evaluationId = linkedReport ? params.get('evaluationId') : localReport?.evaluation?.id;
  const selection = useSubmissionReport(problemId ?? '', showingReport ? submissionId ?? null : null,
    showingReport && submissionId ? evaluationId ?? null : null,
    !linkedReport && localReport?.evaluation ? localReport : null, workspace, target?.assessment);
  const reportSubmission = selection.report?.submission;
  const activeEvalId = selection.report?.evaluation.id ?? null;
  const { evaluation: liveEval, refresh: refreshEval, error: streamError } = useEvaluationLiveStream({
    evaluationId: activeEvalId,
    initialEvaluation: selection.report?.evaluation,
    onUpdate: (run) => setItemSubmissions((rows) => rows.map((sub) => updateSubmissionResult(sub, run))),
  });
  const reportError = selection.error ?? streamError;

  function setSolveSubPage(page: SolveSubPage, nextTab: DetailTab = 'solve') {
    if (linkedReport && (page !== 'report' || nextTab !== 'solve')) {
      setParams({ itemId: selectedItemId }, { replace: true });
    }
    if (reportSubmission && page !== 'report') setOpened({ submission: reportSubmission });
    setLocalTab(nextTab);
    setLocalPage(page);
  }

  function selectRun(id: string) {
    if (!reportSubmission) return;
    setParams({ itemId: selectedItemId, tab: 'report', submissionId: reportSubmission.id, evaluationId: id }, { replace: true });
  }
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
      setOpened({ submission, evaluation });
      setSolveSubPage('report');
    });
  }

  async function handleCloseAssessment() {
    setClosing(true);
    setCloseError(undefined);
    try {
      await assessmentsApi.close(assessmentId);
      setConfirmClose(false);
      await loadAssessment();
    } catch (err) {
      if (err instanceof ApiError && [403, 404].includes(err.status)) setAssessment(null);
      else setCloseError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setClosing(false);
    }
  }

  if (loading) {
    return <div className="card card-pad">{t('common.loading')}</div>;
  }

  if (!assessment || (linkedItem !== null && !selected) || (linkedReport && (!linkedItem || !submissionId))) {
    return <UnavailablePage retry={error ? loadAssessment : undefined} />;
  }

  return (
    <div className="solve-page" data-solve-focus={focus.focused || undefined}>
      <ResourceCrumb label={assessment.title} />
      <div className="solve-heading">
        <h1>{assessment.title}</h1>
        <span className="catalog-meta">
          {myAttempt ? t('assessments.attemptStarted') + ': ' + formatDateTime(myAttempt.effective_deadline, locale)
            : formatDateTime(assessment.starts_at, locale) + ' – ' + formatDateTime(assessment.ends_at, locale)}
        </span>
        {focus.focused && myAttempt && (
          <span role="timer" aria-label={t('topbar.countdownTitle')}
            className={countdownExpired ? 'badge mono countdown-expired' : 'badge mono countdown-active'}>
            {countdownExpired ? t('assessments.countdownExpiredShort') : countdown}
          </span>
        )}
        {solving && <SolveFocus {...focus} />}
        {solving && workspace && <SolveActions workspace={workspace} assessment onSubmit={() => handleSubmit()} />}
        <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
          {!managementMode && tab === 'solve' && user?.global_role === 'student' && !myAttempt && !isClosed && (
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
          {isManager && tab !== 'solve' && !isClosed && (
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => { setCloseError(undefined); setConfirmClose(true); }}
            >
              {t('assessments.closeAssessment')}
            </button>
          )}
        </div>
      </div>

      {warning?.item === selectedItemId && workspace?.canSubmit && (
        <Dialog open onClose={() => setWarning(undefined)} title={t('groupSolving.unansweredTitle')}>
          <p>{[t(warning.issue), warning.fileIssue && t(warning.fileIssue)].filter(Boolean).join(' · ')}</p>
          <p>{t('answerControl.handInConsequence')}</p>
          <div className="ui-actions">
            <DialogClose type="button" className="btn btn-sm">{t('groupSolving.continueEditing')}</DialogClose>
            <button type="button" className="btn btn-sm btn-primary" onClick={() => handleSubmit(true)}>{t('answerControl.submitAnyway')}</button>
          </div>
        </Dialog>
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
      {notice && <Toast message={notice} />}
      {confirmClose && <ConfirmDialog open title={t('assessments.closeAssessment')}
        description={t('assessments.closeRisk', { title: assessment.title })}
        confirmLabel={t('assessments.closeAssessment')} busy={closing} error={closeError}
        onConfirm={handleCloseAssessment} onClose={() => setConfirmClose(false)} />}

      {/* Role Tabs */}
      {isManager && <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
        {managementMode ? <Link className="btn btn-sm" to={'/assessments/' + assessment.id}>{t('assessments.tabSolve')}</Link> : <button
          type="button"
          className={`btn btn-sm${tab === 'solve' ? ' btn-primary' : ''}`}
          onClick={() => setSolveSubPage('solve')}
        >
          {t('assessments.tabSolve')}
        </button>}
        {(['manage', 'members', 'gradebook'] as const).map(value => (
          <button key={value} type="button" aria-pressed={tab === value}
            className={`btn btn-sm${tab === value ? ' btn-primary' : ''}`} onClick={() => setSolveSubPage('solve', value)}>
            {t(value === 'manage' ? 'assessments.tabManage' : value === 'members' ? 'assessments.tabMembers' : 'assessments.tabGradebook')}
          </button>
        ))}
      </div>}

      {/* Tab 1: Solve */}
      {tab === 'solve' && (
        <div className="solve-flow">
          {items.length === 0 ? (
            <div className="card card-pad" style={{ color: 'var(--text-soft)' }}>
              {t('assessments.itemsEmpty')}
            </div>
          ) : (
            <>
              <div className="solve-items">
                {solving && workspace && workspace.revision.title.trim() !== assessment.title.trim() && (
                  <h2 className="solve-item-title">{workspace.revision.title}</h2>
                )}
                {items.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    aria-current={selectedItemId === item.id ? 'step' : undefined}
                    className={`btn btn-sm${selectedItemId === item.id ? ' btn-primary' : ''}`}
                    onClick={() => {
                      if (item.id === selectedItemId) return;
                      setPickedItemId(item.id);
                      if (linkedItem !== null) setParams({ itemId: item.id }, { replace: true });
                      setLocalTab('solve');
                      setLocalPage('solve');
                      setOpened(null);
                    }}
                  >
                    #{item.ordinal} ({item.max_points} {t('problems.pointsUnit')})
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
                </div>
              )}

              {workspace && (() => {
                const { revision: itemRevision, descriptor, memberDescriptors, answerProps, canSubmit } = workspace;
                const objectiveProgress = workspace.inline && workspace.ready
                  ? computeObjectiveAnswerProgress(itemRevision.public_problem_config, answerProps.value) : null;
                return (
                  <>
                    <div className="va-subtabs">
                      <div className="va-subtab-list">
                      <button
                        type="button"
                        data-testid="subtab-solve"
                        aria-pressed={solveSubPage === 'solve'}
                        className={`va-subtab${solveSubPage === 'solve' ? ' active' : ''}`}
                        onClick={() => setSolveSubPage('solve')}
                      >
                        {t('problems.subSolve')}
                      </button>
                      <button
                        type="button"
                        data-testid="subtab-report"
                        aria-pressed={solveSubPage === 'report'}
                        className={`va-subtab${solveSubPage === 'report' ? ' active' : ''}`}
                        onClick={() => setSolveSubPage('report')}
                      >
                        {t('problems.subReport')}
                      </button>
                      <button
                        type="button"
                        data-testid="subtab-submissions"
                        aria-pressed={solveSubPage === 'submissions'}
                        className={`va-subtab${solveSubPage === 'submissions' ? ' active' : ''}`}
                        onClick={() => setSolveSubPage('submissions')}
                      >
                        {t('problems.subSubmissions')} ({workspace.historyStatus === 'ready' ? itemSubmissions.length : '…'})
                      </button>
                      </div>
                    </div>

                    {workspace.historyStatus === 'pending' && <span role="status">{t('solvePage.restoring')}</span>}
                    {workspace.historyStatus === 'failed' && (
                      <PersistentError message={t('solvePage.historyFailed')} onRetry={workspace.retryHistory} />
                    )}
                    {solveSubPage === 'solve' && (
                      <ProblemImageSource.Provider value={assessmentImageSource(assessmentId, selectedItemId)}>
                        {itemRevision.problem_kind === 'group' ? (
                          <ProblemGroupSolver
                            {...workspace.groupProps}
                            onSubmitGroup={canSubmit ? handleSubmit : undefined}
                          />
                        ) : !workspace.ready ? (
                          <SolveUnavailable workspace={workspace} submitTestId="assessment-submit-btn" />
                        ) : objectiveProgress ? (
                          <div className="va-grid-sheet" data-testid="solve-layout-inline-sheet">
                            <section className="card va-pane-locked">
                              <div className="card-head">
                                <strong>{t('solveFocus.statement')}</strong>
                              </div>
                              <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                                <AnswerInputSlot {...answerProps} />
                              </div>
                            </section>

                            <aside className="card va-pane-locked">
                              <div className="card-head">
                                <strong>{t('problems.answerSheetTitle')}</strong>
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
                            </aside>
                          </div>
                        ) : (
                          <SolveSplit
                            heading={<strong>{t('solveFocus.statement')}</strong>}
                            statement={<>
                              <SolveConstraints config={itemRevision.public_problem_config} />
                              <SafeMarkdown content={solveStatement(itemRevision.title, itemRevision.statement_md)} />
                            </>}
                            actions={null}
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
                            {t(reportError)} <button type="button" className="btn btn-sm" onClick={selection.error ? selection.retry : () => void refreshEval()}>{t('common.retry')}</button>
                          </div>
                        ) : reportSubmission && liveEval && liveEval.id === activeEvalId && liveEval.submission_id === reportSubmission.id ? (
                          <div className="card card-pad">
                            <ProblemImageSource.Provider value={assessmentImageSource(assessmentId, selectedItemId)}>
                              <GradeReportWidget
                                key={liveEval.id}
                                onSelectRun={selectRun}
                                evaluation={liveEval}
                                submissionId={reportSubmission.id}
                                submission={reportSubmission}
                                groupMembers={itemRevision.group_members}
                                descriptor={descriptor}
                                memberDescriptors={memberDescriptors}
                                slotMode={isGrader ? 'review' : 'readonly'}
                                canRejudgeMembers={isManager}
                                canReviewMembers={isManager || (isGrader && reportSubmission.user_id !== user?.id)}
                                onRefresh={() => void refreshEval()}
                              />
                              <SubmittedAnswer submission={reportSubmission} config={itemRevision.public_problem_config} />
                              <AnswerAttachments submission={reportSubmission} />
                            </ProblemImageSource.Provider>
                          </div>
                        ) : (
                          <div className="card card-pad" style={{ color: 'var(--text-soft)' }}>
                            {selection.loading || activeEvalId ? t('common.loading') : t('submissions.empty')}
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
                                {itemSubmissions.map(sub => {
                                  const report = assessmentReportUrl(assessmentId, sub);
                                  return <ResourceRow key={sub.id} active={!!report}>
                                    <td className="mono" title={sub.id}>
                                      {report ? <Link to={report} data-row-link aria-label={t('submissions.viewReport') + ' ' + shortId(sub.id)}>
                                        {shortId(sub.id)}
                                      </Link> : shortId(sub.id)}
                                    </td>
                                    <SubmissionResultCells submission={sub} maximum={selected?.max_points} />
                                    <td className="mono">{formatDateTime(sub.created_at, locale)}</td>
                                  </ResourceRow>;
                                })}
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
          {tab === 'manage' && <button className="btn btn-sm" type="button" onClick={() => setLocalTab('members')}>
            {t('assessments.assignReviewers')}
          </button>}
        </section>
      )}

      {isManager && tab !== 'solve' && <AssessmentManagement key={tab} tab={tab} assessment={assessment}
        items={items} setAssessment={setAssessment} setItems={setItems} refresh={loadAssessment}
        onRevoked={onRevoked} notify={setNotice} />}
    </div>
  );
}
