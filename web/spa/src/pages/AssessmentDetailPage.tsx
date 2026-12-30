import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { UnavailablePage } from '../components/layout/UnavailablePage';
import { ResourceCrumb } from '../components/layout/ResourceCrumb';
import { AssessmentManagement } from './AssessmentManagement';
import { AnswerInputSlot } from '../components/plugin/AnswerInputSlot';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { useSubmissionReport } from './useSubmissionReport';
import { AssessmentResults, useAssessmentProgress, useAssessmentRecords } from './AssessmentResults';
import { AnswerAttachments } from '../components/widgets/AnswerAttachments';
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
} from '../utils/format';
import { SolveUnavailable, useSolveWorkspace } from './useSolveWorkspace';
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
  const [attempt, setMyAttempt] = useState<AssessmentAttempt | null>(null);
  const canParticipate = user?.global_role === 'student' &&
    (assessment?.access_mode === 'public' || myRoles.includes('participant'));
  const previewOnly = managementMode || !canParticipate;
  const myAttempt = !previewOnly && attempt?.assessment_id === assessmentId && attempt.user_id === user?.id ? attempt : null;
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
  const [starting, setStarting] = useState(false);
  const onAccessDenied = useCallback(() => {
    setMyAttempt(null);
    setMyRoles(roles => roles.filter(role => role !== 'participant'));
    void loadAssessment();
  }, [loadAssessment]);
  const handIn = useAssessmentHandIn(isClosed ? null : myAttempt, items, onAccessDenied);
  const isReadOnly = previewOnly || isClosed || handIn.locked || (Boolean(myAttempt) && countdownExpired);

  const selected = assessment && items.find((item) => item.id === selectedItemId && item.assessment_id === assessmentId);
  const problemId = selected?.problem_id;
  const revisionId = selected?.problem_revision_id;
  const target = useMemo(() => tab === 'solve' && problemId && revisionId && user?.id ? {
    problemId,
    userId: user.id,
    assessment: { assessmentId, itemId: selectedItemId, revisionId, attemptId: myAttempt?.id },
  } : null, [tab, assessmentId, selectedItemId, problemId, revisionId, myAttempt?.id, user?.id]);
  const { workspace, loadError: itemError, reload } = useSolveWorkspace(target, isReadOnly || handIn.busy, handIn.drafts);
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
  const [sheetHost, setSheetHost] = useState<HTMLDivElement | null>(null);
  const [collapsed, setCollapsed] = useState(false);
  const showingRecords = solveSubPage === 'submissions' || (solveSubPage === 'report' && !submissionId);
  const records = useAssessmentRecords(assessmentId, user?.id, tab === 'solve' && showingRecords, solveSubPage, handIn.result);
  const sheet = useAssessmentProgress(tab === 'solve' && !showingRecords && items.length > 1 ? myAttempt : null, onAccessDenied, handIn.result);
  const draftFailed = items.some(item => !(item === selected && workspace) && handIn.progress.get(item.id) === null);
  function retryProgress() {
    if (sheet.failed) sheet.retry();
    if (draftFailed) handIn.retryProgress();
  }
  const index = items.findIndex(item => item.id === selectedItemId);
  const isGroup = workspace?.revision.problem_kind === 'group';
  const handInResult = handIn.result;
  useLayoutEffect(() => {
    if (!workspace || !selectedItemId) return;
    if (workspace.pendingAnswer) handIn.pending.set(selectedItemId, workspace.pendingAnswer);
    else handIn.pending.delete(selectedItemId);
    if (workspace.historyStatus === 'ready' || workspace.pendingAnswer) {
      handIn.progress.set(selectedItemId, workspace.progress.answered);
    }
  }, [handIn.pending, handIn.progress, selectedItemId, workspace]);
  useEffect(() => {
    if (!handInResult?.submitted.size) return;
    if (handInResult.automatic || handInResult.failures.length) return;
    const one = handInResult.submitted.size === 1 && handInResult.submitted.get(selectedItemId);
    setOpened(one || null);
    setSolveSubPage('report');
  }, [handInResult]);

  function selectItem(item: AssessmentItem) {
    if (handIn.busy) return;
    setCollapsed(false);
    setPickedItemId(item.id);
    if (linkedItem !== null) setParams({ itemId: item.id }, { replace: true });
    setLocalTab('solve');
    setLocalPage('solve');
    setOpened(null);
    document.scrollingElement?.scrollTo({ top: 0 });
  }
  function size(item: AssessmentItem) {
    return item.member_count || (item === selected && workspace?.revision.group_members?.length) || 1;
  }
  function answered(item: AssessmentItem) {
    if (item === selected && workspace && (!myAttempt || workspace.historyStatus === 'ready' || workspace.pendingAnswer)) {
      return workspace.progress.answered;
    }
    const local = handIn.progress.get(item.id);
    if (local !== undefined || handIn.pending.has(item.id)) return local ?? undefined;
    if (!myAttempt) return 0;
    if (sheet.answered) return sheet.answered[item.id] ?? 0;
  }
  const total = items.reduce((sum, item) => sum + size(item), 0);
  let done: number | undefined = 0;
  for (const item of items) {
    const count = answered(item);
    if (count === undefined) {
      done = undefined;
      break;
    }
    done += count;
  }
  const dirty = new Set(items.filter(item => item === selected && workspace ? workspace.pendingAnswer : handIn.pending.has(item.id)));
  const otherPending = [...dirty].some(item => item !== selected);
  const batch = handIn.confirm;
  const hasGaps = batch?.some(entry => entry.answer.progress.gaps.length);
  const visibleError = error;
  const solveInteractive = !loading && tab === 'solve' && solveSubPage === 'solve' && !!workspace &&
    (workspace.revision.problem_kind === 'group' || workspace.ready);
  useEffect(() => {
    if (solveInteractive) markNavigationInteractive();
  }, [solveInteractive]);
  useEffect(() => {
    if (error || (itemError && itemError.code !== 'ATTEMPT_REQUIRED')) markNavigationFailed();
  }, [error, itemError]);

  async function handleStartAttempt() {
    if (!assessmentId || starting || previewOnly || myAttempt) return;
    setStarting(true);
    setError(null);
    setNotice(null);
    try {
      const res = await assessmentsApi.startAttempt(assessmentId);
      setMyAttempt(res.attempt);
    } catch (err) {
      if (err instanceof ApiError && err.status === 403) onAccessDenied();
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setStarting(false);
    }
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
        <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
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

      {batch && !isReadOnly && (
        <Dialog open onClose={handIn.cancel} title={t(hasGaps ? 'groupSolving.unansweredTitle' : 'paper.confirm', { count: batch.length })}>
          <div data-testid="group-unanswered-confirm-modal">
            <p>{t('paper.included', { items: batch.map(({ item }) => '#' + item.ordinal).join(', ') })}</p>
            {hasGaps && <ul className="exam-gaps">{batch.flatMap(({ item, answer }) => answer.progress.gaps.map(({ member, text, partial }) => (
              <li key={item.id + ':' + member}>
                #{item.ordinal}{member && '.' + member} · {t(partial ? 'groupSolving.partial' : 'groupSolving.pending')}
                {text?.issue && ' · ' + t(text.issue)}{text?.fileIssue && ' · ' + t(text.fileIssue)}
              </li>
            )))}</ul>}
            {batch.some(entry => entry.answer.progress.gaps.some(gap => gap.text)) && <p>{t('answerControl.handInConsequence')}</p>}
            <div className="ui-actions">
              <DialogClose type="button" className="btn btn-sm">{t('groupSolving.continueEditing')}</DialogClose>
              <button type="button" className="btn btn-primary" data-testid="group-confirm-submit-btn" onClick={() => void handIn.send()}>
                {t(hasGaps ? (isGroup && batch.length === 1 ? 'groupSolving.confirmSubmitAnyway' : 'answerControl.submitAnyway') : 'paper.submit')}
              </button>
            </div>
          </div>
        </Dialog>
      )}
      {handInResult && handInResult.submitted.size > 0 && (handInResult.automatic || handInResult.failures.length > 0) && (
        <div className="alert" role="status">{t(handInResult.automatic ? 'assessments.autoSubmitted' : 'paper.complete', { count: handInResult.submitted.size })}</div>
      )}
      {!!handInResult?.failures.length && <div className="alert alert-err" role="alert">
        {t(handInResult.automatic ? 'assessments.autoFailed' : 'paper.failed', { items: handInResult.failures.map(f => f.ordinal).join(', ') })}
        {' '}{[...new Set(handInResult.failures.map(f => f.message).filter(Boolean))].join(' · ')}
      </div>}
      {handInResult && !handInResult.submitted.size && !handInResult.failures.length && !dirty.size && <p role="status">{t('paper.none')}</p>}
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
        {managementMode ? <Link className="btn btn-sm" to={'/assessments/' + assessment.id}>{t(canParticipate ? 'assessments.tabSolve' : 'paper.preview')}</Link> : <button
          type="button"
          className={`btn btn-sm${tab === 'solve' ? ' btn-primary' : ''}`}
          onClick={() => setSolveSubPage('solve')}
        >
          {t(previewOnly ? 'paper.preview' : 'assessments.tabSolve')}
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
              <div className="va-subtabs">
                {previewOnly && solving ? (!isManager && <strong className="va-subtab active">{t('paper.preview')}</strong>) :
                  <nav className="va-subtab-list" aria-label={assessment.title}>
                    {(['solve', 'report', 'submissions'] as const).map(page => (
                      <button type="button" key={page} data-testid={'subtab-' + page} aria-pressed={solveSubPage === page}
                        className={'va-subtab' + (solveSubPage === page ? ' active' : '')} disabled={handIn.busy}
                        onClick={() => {
                          if (page === 'report') {
                            setOpened(null);
                            if (linkedReport) setParams({ itemId: selectedItemId }, { replace: true });
                          }
                          setSolveSubPage(page);
                        }}>
                        {t(page === 'solve' ? 'problems.subSolve' : page === 'report' ? 'problems.subReport' : 'problems.subSubmissions')}
                      </button>
                    ))}
                  </nav>}
                {solving && workspace && !previewOnly && <div className="exam-actions"><SolveActions workspace={workspace} /></div>}
              </div>
              {showingRecords ? (
                <AssessmentResults key={assessmentId} items={items} aggregation={assessment.scoring_aggregation} history={solveSubPage === 'submissions'} {...records} />
              ) : <div className="exam-layout">
                <div className="exam-main">
                  {selected && <header className="exam-question">
                    <span>{t('paper.position', { index: selected.ordinal, points: selected.max_points })}</span>
                    {workspace && workspace.revision.title.trim() !== assessment.title.trim() && <h2>{workspace.revision.title}</h2>}
                  </header>}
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
                    const { revision: itemRevision, descriptor, memberDescriptors, answerProps } = workspace;
                    if (solving) return <ProblemImageSource.Provider value={assessmentImageSource(assessmentId, selectedItemId)}>
                      {workspace.historyStatus === 'pending' && <span role="status">{t('solvePage.restoring')}</span>}
                      {workspace.historyStatus === 'failed' && <PersistentError message={t('solvePage.historyFailed')} onRetry={workspace.retryHistory} />}
                      {isGroup ? <ProblemGroupSolver key={selectedItemId} {...workspace.groupProps} sheetHost={sheetHost} parentOrdinal={selected?.ordinal} />
                        : !workspace.ready ? <SolveUnavailable workspace={workspace} />
                          : workspace.inline ? (
                            <section className="card card-pad exam-inline" data-testid="solve-layout-inline-sheet">
                              <AnswerInputSlot {...answerProps} publicProblemConfig={itemRevision.plugin_id === 'builtin.objective'
                                ? { ...answerProps.publicProblemConfig, points: undefined } : answerProps.publicProblemConfig} />
                            </section>
                          ) : <SolveSplit
                            heading={<strong>{t('solveFocus.statement')}</strong>}
                            statement={<>
                              <SolveConstraints config={itemRevision.public_problem_config} />
                              <SafeMarkdown content={solveStatement(itemRevision.title, itemRevision.statement_md)} />
                            </>}
                            actions={null}
                          >
                            <AnswerInputSlot {...answerProps} />
                          </SolveSplit>}
                    </ProblemImageSource.Provider>;
                    return (
                      <div data-testid="subpage-report" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                        <div>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => setSolveSubPage('solve')}
                          >
                            {t('problems.backToSolve')}
                          </button>
                          <button type="button" className="btn btn-sm" onClick={() => {
                            setOpened(null);
                            setLocalPage('report');
                            if (linkedReport) setParams({ itemId: selectedItemId }, { replace: true });
                          }}>{t('paper.back')}</button>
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
                                publicProblemConfig={itemRevision.public_problem_config}
                                descriptor={descriptor}
                                memberDescriptors={memberDescriptors}
                                slotMode={isGrader ? 'review' : 'readonly'}
                                canRejudgeMembers={isManager}
                                canReviewMembers={isManager || (isGrader && reportSubmission.user_id !== user?.id)}
                                onRefresh={() => void refreshEval()}
                              />
                              <AnswerAttachments submission={reportSubmission} />
                            </ProblemImageSource.Provider>
                          </div>
                        ) : (
                          <div className="card card-pad" style={{ color: 'var(--text-soft)' }}>
                            {selection.loading || activeEvalId ? t('common.loading') : t('submissions.empty')}
                          </div>
                        )}
                      </div>
                    );
                  })()}
                  {solving && items.length > 1 && <div className="exam-turn">
                    <button className="btn" type="button" disabled={index <= 0 || handIn.busy} onClick={() => selectItem(items[index - 1])}>
                      <span aria-hidden="true">‹</span>{t('paper.prev')}
                    </button>
                    <button className="btn" type="button" disabled={index >= items.length - 1 || handIn.busy} onClick={() => selectItem(items[index + 1])}>
                      {t('paper.next')}<span aria-hidden="true">›</span>
                    </button>
                  </div>}
                </div>
                <aside className="card exam-sheet" aria-label={t(previewOnly ? 'paper.navigation' : 'problems.answerSheetTitle')}>
                  <div className="exam-index">
                    <div className="exam-count"><strong>{t(previewOnly ? 'paper.navigation' : 'problems.answerSheetTitle')}</strong>
                      {!previewOnly && <span data-testid="assessment-answer-sheet-progress">{t('paper.count', { done: done ?? '—', total })}</span>}
                    </div>
                    {!previewOnly && <progress max={total} value={done} aria-label={t('problems.answered')} />}
                    {(sheet.failed || draftFailed) && <PersistentError message={t('paper.progressFailed')} onRetry={retryProgress} />}
                    <div className="exam-numbers">
                      {items.map(item => {
                        const current = item === selected;
                        const group = !!item.member_count || (current && isGroup);
                        const open = current && solving && !collapsed;
                        const count = answered(item);
                        const filled = count === undefined ? undefined : count === size(item);
                        const submitted = sheet.answered?.[item.id] !== undefined || handInResult?.submitted.has(item.id) ||
                          (current && workspace?.previous?.assessment_attempt_id === myAttempt?.id && !!myAttempt);
                        const label = '#' + item.ordinal + ' (' + item.max_points + ' ' + t('problems.pointsUnit') + ') · ' +
                          t(filled === undefined ? 'paper.unknown' : filled ? 'problems.answered' : 'problems.unanswered') +
                          (dirty.has(item) ? ' · ' + t('paper.pending') : submitted ? ' · ' + t('paper.done') : '');
                        return <div key={item.id} className={group ? 'exam-branch' : 'exam-leaf'}>
                          <button type="button" disabled={handIn.busy} title={label} aria-label={label}
                            aria-current={current ? 'step' : undefined} aria-expanded={group ? open : undefined}
                            data-filled={filled} onClick={() => group && current && solving ? setCollapsed(!collapsed) : selectItem(item)}>
                            {group && <span aria-hidden="true">{open ? '▾' : '▸'}</span>}{item.ordinal}
                            {filled === undefined && <span aria-hidden="true">?</span>}
                            {group && <span className="exam-branch-name">{t('paper.group')}</span>}
                          </button>
                          {group && current && solving && <div hidden={collapsed} ref={setSheetHost} className="exam-members" />}
                        </div>;
                      })}
                    </div>
                  </div>
                  {solving && previewOnly && <div className="exam-submit exam-preview">{t('paper.studentOnly')}</div>}
                  {solving && !previewOnly && !myAttempt && !isClosed && <div className="exam-submit">
                    <button type="button" className="btn btn-primary" data-testid="start-attempt-btn"
                      disabled={starting} onClick={() => void handleStartAttempt()}>
                      {t(assessment.duration_seconds ? 'assessments.startAttempt' : 'paper.begin')}
                    </button>
                  </div>}
                  {solving && !previewOnly && myAttempt && <div className="exam-submit">
                    <button type="button" data-testid={isGroup ? 'group-submit-btn' : 'assessment-submit-btn'} className="btn btn-primary"
                      disabled={isReadOnly || handIn.busy || (!workspace?.canSubmit && !otherPending)} onClick={() => void handIn.prepare(false)}>
                      {t(handIn.busy ? 'problems.submitting' : 'paper.submit')}
                    </button>
                  </div>}
                </aside>
              </div>}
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
