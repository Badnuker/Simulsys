import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { Link, useOutletContext, useParams, useSearchParams } from 'react-router-dom';
import { submissionsApi } from '../api/submissions';
import { AnswerInputSlot } from '../components/plugin/AnswerInputSlot';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { ProblemGroupSolver } from '../components/widgets/ProblemGroupSolver';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { SelfCheckComparison } from '../components/widgets/SelfCheckComparison';
import { AnswerAttachments } from '../components/widgets/AnswerAttachments';
import { SubmittedAnswer } from '../components/widgets/AnswerMarkdown';
import { ProblemImageSource, problemImageSource } from '../contexts/ProblemImages';
import { useOptionalAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import { useEvaluationLiveStream } from '../hooks/useEvaluationLiveStream';
import type { TranslationKey } from '../i18n';
import type {
  EvaluationView,
  OICodingPublicConfig,
  ObjectivePublicConfig,
  SubjectivePublicConfig,
  SubmissionView,
  User,
} from '../types/api';
import {
  formatDateTime,
  formatNormalizedScore,
  isTerminalEvaluationStatus,
  shortId,
  verdictBadgeClass,
} from '../utils/format';
import type { SchemaValidationError } from '../utils/jsonSchemaValidator';
import { computeObjectiveAnswerProgress, hasNonEmptyAnswerContent } from '../utils/objectiveProgress';
import { markNavigationFailed, markNavigationInteractive } from '../utils/latencyDiagnostics';
import { SolveUnavailable, useSolveWorkspace, type RecentPractice, type SolveWorkspace } from './useSolveWorkspace';
import { useSubmissionReport } from './useSubmissionReport';

type StudentSubPage = 'solve' | 'report' | 'submissions';

function parseSubPage(raw: string | null): StudentSubPage {
  if (raw === 'report' || raw === 'submissions') {
    return raw;
  }
  return 'solve';
}

export function ProblemDetailPage() {
  const { problemId = '' } = useParams();
  const user = useOptionalAuth()?.user ?? null;
  return <ProblemDetail key={`${problemId}:${user?.id}`} problemId={problemId} user={user} />;
}

function ProblemDetail({ problemId, user }: { problemId: string; user: User | null }) {
  const [searchParams, setSearchParams] = useSearchParams();
  const { locale, t } = useLocale();
  const subPage = parseSubPage(searchParams.get('tab'));
  const recent = useOutletContext<RefObject<RecentPractice | null> | null>();
  const target = useMemo(() => ({ problemId, userId: user?.id, recent }), [problemId, user?.id, recent]);
  const { workspace, loadError, reload, submissions, setSubmissions, nextCursor, setNextCursor } = useSolveWorkspace(target);

  // A normal solve already restores the first history page. If practice isn't available,
  // only the history/report tabs need a separate, submission-authorized read.
  const [archiveStatus, setArchiveStatus] = useState<'pending' | 'ready' | 'failed'>('pending');
  const [after, setAfter] = useState<string | null>(null);
  const [pageFailed, setPageFailed] = useState(false);
  const loadFirst = !!loadError && subPage !== 'solve' && archiveStatus === 'pending';
  const historyStatus = workspace?.historyStatus ?? archiveStatus;
  useEffect(() => {
    if (!loadFirst && !after) return;
    const controller = new AbortController();
    const { signal } = controller;
    setPageFailed(false);
    void submissionsApi.list({ problem_id: problemId, after: after ?? undefined, limit: 20 }, signal)
      .then((res) => {
        if (signal.aborted) return;
        const rows = res.submissions ?? [];
        setSubmissions((prev) => after ? [...prev, ...rows] : rows);
        setNextCursor(res.next_cursor ?? null);
        if (!after) setArchiveStatus('ready');
      }, () => {
        if (signal.aborted) return;
        if (after) setPageFailed(true);
        else setArchiveStatus('failed');
      }).finally(() => {
        if (!signal.aborted) setAfter(null);
      });
    return () => controller.abort();
  }, [problemId, after, loadFirst, setSubmissions, setNextCursor]);

  const [opened, setOpened] = useState<{ submission: SubmissionView; evaluation?: EvaluationView } | null>(null);
  function syncSubPage(next: StudentSubPage, submission?: SubmissionView | null, evaluation?: EvaluationView) {
    if (next === subPage && submission === undefined) return;
    const params = new URLSearchParams(searchParams);
    params.set('tab', next);
    if (submission !== undefined) {
      const evaluationId = evaluation?.id ?? submission?.active_evaluation_id;
      if (submission) params.set('submissionId', submission.id);
      else params.delete('submissionId');
      if (evaluationId) params.set('evaluationId', evaluationId);
      else params.delete('evaluationId');
    }
    setOpened(submission ? { submission, evaluation } : null);
    setSearchParams(params, { replace: true });
  }

  const latestSubmission = submissions.find((sub) => sub.user_id === user?.id && !sub.assessment_id &&
    sub.problem_id === problemId && (loadError || sub.problem_revision_id === workspace?.revision.id)) ?? null;
  const evaluationId = subPage === 'report' ? searchParams.get('evaluationId') : null;
  const submissionId = subPage === 'report'
    ? searchParams.get('submissionId') ?? (evaluationId ? null : latestSubmission?.id ?? null) : null;
  const selection = useSubmissionReport(problemId, submissionId, evaluationId, opened, workspace);
  const report = selection.report;
  const handleEvaluationUpdate = useCallback((updatedEval: EvaluationView) => {
    setSubmissions((prev) => prev.map((sub) => {
      // Reading a prior evaluation must not overwrite the active rejudge's result.
      if (sub.id !== updatedEval.submission_id || sub.active_evaluation_id !== updatedEval.id) return sub;
      return {
        ...sub,
        effective_status: updatedEval.status,
        effective_verdict: updatedEval.verdict,
        effective_normalized_score: updatedEval.effective_normalized_score,
        rejudge_in_progress: sub.rejudge_in_progress && !isTerminalEvaluationStatus(updatedEval.status),
      };
    }));
  }, [setSubmissions]);

  const tracking = subPage !== 'report' && latestSubmission && !isTerminalEvaluationStatus(latestSubmission.effective_status)
    ? latestSubmission : null;
  const streamId = report?.evaluation.id ?? tracking?.active_evaluation_id ?? null;
  const stream = useEvaluationLiveStream({
    evaluationId: streamId,
    initialEvaluation: report?.evaluation,
    onUpdate: handleEvaluationUpdate,
  });
  const liveEvaluation = stream.evaluation?.id === streamId &&
    stream.evaluation.submission_id === (report?.submission ?? tracking)?.id
    ? stream.evaluation : report?.evaluation ?? null;
  const solveInteractive = subPage === 'solve' && !!workspace &&
    (workspace.revision.problem_kind === 'group' || workspace.ready);
  useEffect(() => {
    if (solveInteractive) markNavigationInteractive();
  }, [solveInteractive]);
  useEffect(() => {
    if (loadError) markNavigationFailed();
  }, [loadError]);

  if (subPage === 'solve' && !workspace && !loadError) {
    return (
      <div className="card card-pad" style={{ color: 'var(--text-muted)' }}>
        {t('common.loading')}
      </div>
    );
  }

  const problem = workspace?.problem;
  if (subPage === 'solve' && (!workspace || !problem)) {
    return (
      <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div role="alert" className={loadError?.code === 'NO_PUBLISHED_REVISION' ? 'alert alert-warn' : 'alert alert-err'}>
          {loadError?.message ?? t('problems.notFound')}
        </div>
        <div style={{ display: 'flex', gap: '8px' }}>
          <button type="button" className="btn btn-sm" onClick={reload}>{t('common.retry')}</button>
          {loadError?.code === 'NO_PUBLISHED_REVISION' && (
            <button type="button" className="btn btn-sm" onClick={() => syncSubPage('submissions')}>
              {t('problems.subSubmissions')}
            </button>
          )}
          <Link to="/problems" className="btn btn-sm">
            {t('problems.backToList')}
          </Link>
        </div>
      </div>
    );
  }

  const hasSelection = !!(submissionId || evaluationId);
  const paper = hasSelection ? selection.paper : workspace;
  const revision = paper?.revision;
  const canManageGroupEval = user?.global_role === 'admin' || (!report?.submission.assessment_id && !!problem?.is_maintainer);
  const canResubmit = workspace && (!hasSelection || (report && !report.submission.assessment_id &&
    report.submission.user_id === user?.id && report.submission.problem_revision_id === workspace.revision.id));
  const selfCheck = liveEvaluation?.report?.self_check;
  const badgeSubmission = hasSelection ? null : latestSubmission;
  const badgeVerdict = liveEvaluation?.verdict ?? badgeSubmission?.effective_verdict;
  const badgeStatus = liveEvaluation?.status ?? badgeSubmission?.effective_status;
  const SolveView = workspace?.inline ? InlineSheetSolveView : SplitSolveView;
  async function handleSubmit() {
    await workspace?.submit(({ submission, evaluation }) => syncSubPage('report', submission, evaluation),
      () => syncSubPage('solve', null));
  }

  return (
    <div data-testid="problem-detail-page" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
      {/* Problem Header Bar */}
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
          <Link to="/problems" className="btn btn-xs">
            {t('problems.backToList')}
          </Link>
          <h1 style={{ margin: 0, fontSize: '19px', fontWeight: 700 }}>
            {revision?.title ?? t(subPage === 'report' ? 'problems.subReport' : 'problems.subSubmissions')}
          </h1>
          {paper === workspace && problem?.slug && (
            <span className="mono" style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
              {problem.slug}
            </span>
          )}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          {revision?.plugin_id && (
            <span className="badge badge-accent mono">
              {revision.plugin_id}@{paper?.descriptor?.resolved_version ?? revision.plugin_version}
            </span>
          )}
          {revision && <span className="badge mono">rev-{revision.revision_no}</span>}
          {report && <span className="badge mono" title={report.submission.id}>
            {t('submissions.colSubId')}: {shortId(report.submission.id)}
          </span>}
        </div>
      </div>

      {/* Unified Three-Subpage Navigation Bar */}
      <div className="va-subtabs">
        <div className="va-subtab-list" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={subPage === 'solve'}
            data-testid="subtab-solve"
            disabled={!!loadError}
            className={`va-subtab${subPage === 'solve' ? ' active' : ''}`}
            onClick={() => syncSubPage('solve')}
          >
            {t('problems.subSolve')}
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={subPage === 'report'}
            data-testid="subtab-report"
            className={`va-subtab${subPage === 'report' ? ' active' : ''}`}
            onClick={() => syncSubPage('report', searchParams.has('submissionId') || searchParams.has('evaluationId')
              ? undefined : latestSubmission)}
          >
            <span>{t('problems.subReport')}</span>
            {badgeStatus && (
              <span className={verdictBadgeClass(badgeVerdict, badgeStatus)}>
                {formatVerdictOrStatus(badgeVerdict, badgeStatus, t)}
              </span>
            )}
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={subPage === 'submissions'}
            data-testid="subtab-submissions"
            className={`va-subtab${subPage === 'submissions' ? ' active' : ''}`}
            onClick={() => syncSubPage('submissions')}
          >
            <span>{t('problems.subSubmissions')}</span>
            <span className="badge mono">{historyStatus === 'ready' ? submissions.length : '…'}</span>
          </button>
        </div>

        <span style={{ fontSize: '12.5px', color: 'var(--text-soft)', paddingBottom: '6px' }}>
          {subPage === 'solve' && (historyStatus === 'pending' ? t('solvePage.restoring') : t('problems.subTabsHint'))}
        </span>
      </div>

      {subPage === 'solve' && historyStatus === 'failed' && <div className="alert alert-warn" role="alert">{t('solvePage.historyFailed')}</div>}
      {subPage === 'solve' && workspace && revision && (
        <ProblemImageSource.Provider value={problemImageSource(revision.problem_id, revision.id)}>
        {revision.problem_kind === 'group' ? (
          <ProblemGroupSolver key={revision.id} {...workspace.groupProps} onSubmitGroup={workspace.canSubmit ? handleSubmit : undefined} />
        ) : !workspace.ready ? (
          <SolveUnavailable workspace={workspace} submitTestId="submit-answer-button" />
        ) : (
          <SolveView
            key={revision.id}
            workspace={workspace}
            latestSubmission={latestSubmission}
            liveEvaluation={liveEvaluation}
            onSubmit={handleSubmit}
            onOpenReport={() => syncSubPage('report', latestSubmission)}
          />
        )}
        </ProblemImageSource.Provider>
      )}

      {/* Subpage 2: Full-Width Grade Report */}
      {subPage === 'report' && (
        <div
          data-testid="subpage-report"
          style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
        >
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
            {workspace && (
              <button type="button" className="btn btn-sm" onClick={() => syncSubPage('solve')}>
                {t('problems.backToSolve')}
              </button>
            )}
            {workspace && selfCheck && report?.submission.user_id === user?.id && (
              <button type="button" className="btn btn-sm btn-primary" disabled={!workspace.canSubmit}
                onClick={() => {
                  if (workspace.draftSaved && !window.confirm(t('selfCheck.replaceDraft'))) return;
                  workspace.startAgain();
                  syncSubPage('solve', null);
                }}>{t('selfCheck.again')}</button>
            )}
            {workspace && canResubmit && !selfCheck && (
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={!workspace.canSubmit}
                onClick={() => void handleSubmit()}
              >
                {workspace.submitting ? t('problems.submitting') : t('problems.resubmit')}
              </button>
            )}
            <Link to="/submissions" className="btn btn-sm">{t('submissions.title')}</Link>
          </div>

          {selection.error ? (
            <div role="alert" className="alert alert-err">
              {t(selection.error)} <button type="button" className="btn btn-sm" onClick={selection.retry}>{t('common.retry')}</button>
            </div>
          ) : selection.loading || (!hasSelection && historyStatus === 'pending') ? (
            <div className="card card-pad">{t('common.loading')}</div>
          ) : (
            <GradeReportWidget
              key={liveEvaluation?.id}
              evaluation={liveEvaluation}
              submissionId={report?.submission.id}
              submission={report?.submission}
              groupMembers={selection.paper?.revision.group_members}
              connectionMode={stream.connectionMode}
              descriptor={selection.paper?.descriptor}
              memberDescriptors={selection.paper?.memberDescriptors}
              slotMode={canManageGroupEval ? 'review' : 'readonly'}
              canRejudgeMembers={canManageGroupEval}
              canReviewMembers={canManageGroupEval}
              onRefresh={() => void stream.refresh()}
            />
          )}
          {report && (liveEvaluation?.report?.self_check
            ? <SelfCheckComparison submission={report.submission} report={liveEvaluation.report} evaluationId={liveEvaluation.id} />
            : <>
              {report.submission.assessment_id && liveEvaluation && <SubmittedAnswer submission={report.submission}
                config={revision?.public_problem_config} problemImages={`/data/v1/evaluations/${liveEvaluation.id}/problem-images`} />}
              <AnswerAttachments submission={report.submission} />
            </>)}
        </div>
      )}

      {/* Subpage 3: Problem-Scoped Submission History */}
      {subPage === 'submissions' && (
        <section className="card" data-testid="subpage-submissions">
          <div className="card-head">
            <strong>{t('problems.subSubmissions')}</strong>
            {workspace && (
              <button type="button" className="btn btn-sm" onClick={() => syncSubPage('solve')}>
                {t('problems.backToSolve')}
              </button>
            )}
          </div>
          {historyStatus === 'failed' || pageFailed ? (
            <div role="alert" className="alert alert-err">
              {t('common.unknownError')}
              {!workspace && !pageFailed && (
                <button type="button" className="btn btn-sm" onClick={() => setArchiveStatus('pending')}>{t('common.retry')}</button>
              )}
            </div>
          ) : null}
          {historyStatus === 'pending' ? <div className="card-pad">{t('common.loading')}</div> : historyStatus === 'failed' ? null : submissions.length === 0 ? (
            <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
              {t('submissions.empty')}
            </div>
          ) : (
            <>
              <div style={{ overflowX: 'auto' }}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{t('submissions.colSubId')}</th>
                      <th>{t('submissions.colStatus')}</th>
                      <th>{t('submissions.colVerdict')}</th>
                      <th>{t('submissions.colScore')}</th>
                      <th>{t('submissions.colTime')}</th>
                      <th>{t('submissions.colAction')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {submissions.map((sub) => (
                      <tr key={sub.id}>
                        <td className="mono" title={sub.id}>{shortId(sub.id)}</td>
                        <td>
                          <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                            <span className="badge">
                              {t(`statuses.${sub.effective_status}` as TranslationKey)}
                            </span>
                            {sub.rejudge_in_progress && (
                              <span className="badge badge-warn">
                                {t('submissions.rejudgingBadge')}
                              </span>
                            )}
                          </div>
                        </td>
                        <td>
                          {sub.effective_verdict ? (
                            <span className={verdictBadgeClass(sub.effective_verdict, sub.effective_status)}>
                              {t(`verdicts.${sub.effective_verdict}` as TranslationKey)}
                            </span>
                          ) : (
                            <span style={{ color: 'var(--text-soft)' }}>-</span>
                          )}
                        </td>
                        <td className="mono">
                          {sub.effective_verdict === 'SelfCheck' ? t('selfCheck.unscored') : formatNormalizedScore(sub.effective_normalized_score)}
                        </td>
                        <td className="mono" style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                          {formatDateTime(sub.created_at, locale)}
                        </td>
                        <td>
                          <button
                            type="button"
                            className="btn btn-xs btn-primary"
                            onClick={() => syncSubPage('report', sub)}
                          >
                            {t('submissions.viewReport')}
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {nextCursor && (
                <div className="card-pad" style={{ textAlign: 'center' }}>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={!!after}
                    onClick={() => setAfter(nextCursor)}
                  >
                    {after ? t('submissions.loadingMore') : t('submissions.loadMore')}
                  </button>
                </div>
              )}
            </>
          )}
        </section>
      )}
    </div>
  );
}

function formatVerdictOrStatus(
  verdict: string | null | undefined,
  status: string | null | undefined,
  t: (key: TranslationKey) => string,
): string {
  if (verdict) {
    return t(`verdicts.${verdict}` as TranslationKey);
  }
  if (status) {
    return t(`statuses.${status}` as TranslationKey);
  }
  return '-';
}

interface SolveViewProps {
  workspace: SolveWorkspace;
  latestSubmission: SubmissionView | null;
  liveEvaluation: EvaluationView | null;
  onSubmit: () => Promise<void>;
  onOpenReport: () => void;
}

function ValidationErrorBanner({ errors }: { errors: SchemaValidationError[] }) {
  const { t } = useLocale();
  if (errors.length === 0) return null;
  return (
    <div className="alert alert-err" data-testid="client-schema-errors" style={{ marginBottom: '12px' }}>
      <strong style={{ display: 'block', marginBottom: '6px' }}>
        {t('problems.validationFailedTitle')}
      </strong>
      <ul style={{ margin: 0, paddingLeft: '18px' }}>
        {errors.map((err, idx) => (
          <li key={`${err.path}-${idx}`} className="mono" style={{ fontSize: '13px' }}>
            {err.field}: {err.message}
          </li>
        ))}
      </ul>
    </div>
  );
}

function SplitSolveView({ workspace, latestSubmission, liveEvaluation, onSubmit, onOpenReport }: SolveViewProps) {
  const { t } = useLocale();
  const { revision, descriptor, answerProps, validationErrors, submitError, submitting, canSubmit } = workspace;
  const latestVerdict = liveEvaluation?.verdict ?? latestSubmission?.effective_verdict;
  const latestStatus = liveEvaluation?.status ?? latestSubmission?.effective_status;
  const latestScore =
    liveEvaluation?.effective_normalized_score ?? latestSubmission?.effective_normalized_score;

  return (
    <div className="va-grid-2" data-testid="solve-layout-split">
      {/* Left Pane: Statement + Public Constraints */}
      <div className="card va-pane-locked">
        <div className="card-head">
          <div>
            <strong>{revision.title}</strong>
            {descriptor?.execution_mode && (
              <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {descriptor.execution_mode}
              </div>
            )}
          </div>
        </div>
        <div className="va-pane-body">
          <SafeMarkdown content={revision.statement_md} />
          <PublicConstraintsPanel publicConfig={revision.public_problem_config ?? {}} />
        </div>
      </div>

      {/* Right Pane: Answer Editor + Sticky Footer */}
      <div className="card va-pane-locked">
        <div className="card-head">
          <strong>{t('problems.answerAreaTitle')}</strong>
          <button type="button" className="btn btn-xs" onClick={onOpenReport}>
            {t('problems.viewLatestReport')}
          </button>
        </div>
        <div className="va-pane-body">
          <ValidationErrorBanner errors={validationErrors} />
          {submitError && (
            <div className="alert alert-err" style={{ marginBottom: '12px' }}>
              {submitError}
            </div>
          )}
          <AnswerInputSlot {...answerProps} />
        </div>
        <div className="va-pane-foot">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
            <span style={{ fontSize: '13px', color: 'var(--text-muted)' }}>
              {t('problems.latestResult')}:
            </span>
            {latestStatus ? (
              <>
                <span className={verdictBadgeClass(latestVerdict, latestStatus)}>
                  {formatVerdictOrStatus(latestVerdict, latestStatus, t)}
                </span>
                <span className="mono" style={{ fontSize: '13px' }}>
                  {latestVerdict === 'SelfCheck' ? t('selfCheck.unscored') : formatNormalizedScore(latestScore)}
                </span>
              </>
            ) : (
              <span style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                {t('problems.noSubmissionYet')}
              </span>
            )}
          </div>
          <button
            type="button"
            className="btn btn-primary"
            data-testid="submit-answer-button"
            disabled={!canSubmit}
            onClick={() => void onSubmit()}
          >
            {submitting ? t('problems.submitting') : t('problems.submitAnswer')}
          </button>
        </div>
      </div>
    </div>
  );
}

function InlineSheetSolveView({ workspace, latestSubmission, liveEvaluation, onSubmit, onOpenReport }: SolveViewProps) {
  const { t } = useLocale();
  const pane = useRef<HTMLDivElement>(null);
  const { revision, answerProps, validationErrors, submitError, submitting, canSubmit } = workspace;
  const objectiveCfg = (revision.public_problem_config ?? {}) as ObjectivePublicConfig;
  const totalPoints = typeof objectiveCfg.points === 'number' ? objectiveCfg.points : 1;
  const progress = computeObjectiveAnswerProgress(revision.public_problem_config, answerProps.value);
  const draftSaved = workspace.draftSaved && hasNonEmptyAnswerContent(answerProps.value);

  const latestVerdict = liveEvaluation?.verdict ?? latestSubmission?.effective_verdict;
  const latestStatus = liveEvaluation?.status ?? latestSubmission?.effective_status;
  const latestScore =
    liveEvaluation?.effective_normalized_score ?? latestSubmission?.effective_normalized_score;

  return (
    <div className="va-grid-sheet" data-testid="solve-layout-inline-sheet">
      {/* Left Wide Pane: Statement + Objective Answer Card */}
      <div className="card va-pane-locked">
        <div className="card-head">
          <div>
            <strong>{revision.title}</strong>
            <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
              {totalPoints} {t('problems.pointsUnit')}
            </div>
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
            {draftSaved && (
              <span className="badge" data-testid="local-draft-saved-badge">
                {t('problems.draftSavedLocally')}
              </span>
            )}
          </div>
        </div>
        <div className="va-pane-body" ref={pane}>
          <ValidationErrorBanner errors={validationErrors} />
          {submitError && (
            <div className="alert alert-err" style={{ marginBottom: '12px' }}>
              {submitError}
            </div>
          )}
          <AnswerInputSlot {...answerProps} />
        </div>
      </div>

      {/* Right Narrow Pane: Answer Sheet Grid + Latest Result + Pinned Submit */}
      <div className="card va-pane-locked">
        <div className="card-head">
          <strong>{t('problems.answerSheetTitle')}</strong>
          <span
            className={`badge mono ${progress.total > 0 && progress.answered === progress.total ? 'badge-ok' : 'badge-warn'
              }`}
            data-testid="answer-sheet-progress"
          >
            {progress.answered} / {progress.total}
          </span>
        </div>
        <div className="va-pane-body">
          <div style={{ fontSize: '13px', color: 'var(--text-muted)', marginBottom: '12px' }}>
            {t('problems.answerSheetHint')}
          </div>

          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(3, 1fr)',
              gap: '8px',
              marginBottom: '16px',
            }}
          >
            {progress.slots.map((slot) => (
              <button
                key={slot.id}
                type="button"
                onClick={() => {
                  const target = objectiveCfg.kind === 'fill_blank' ? `objective-blank-${slot.id}` : 'widget-objective-item';
                  pane.current?.querySelectorAll<HTMLElement>('[data-testid]').forEach((element) => {
                    if (element.dataset.testid === target) {
                      element.scrollIntoView?.({ behavior: 'smooth', block: 'nearest' });
                    }
                  });
                }}
                style={{
                  padding: '9px 6px',
                  borderRadius: 'var(--radius-sm)',
                  border: `1px solid ${slot.filled ? 'var(--ok-border)' : 'var(--border)'}`,
                  background: slot.filled ? 'var(--ok-bg)' : 'var(--surface-subtle)',
                  color: 'var(--text)',
                  cursor: 'pointer',
                  textAlign: 'center',
                }}
              >
                <div className="mono" style={{ fontWeight: 700, fontSize: '13.5px' }}>
                  {slot.label}
                </div>
                <div style={{ fontSize: '11.5px', color: 'var(--text-muted)' }}>
                  {slot.filled ? t('problems.answered') : t('problems.unanswered')}
                </div>
              </button>
            ))}
          </div>

          <div
            className="card card-pad"
            style={{ background: 'var(--surface-subtle)', padding: '12px 14px' }}
          >
            <div style={{ fontSize: '13px', fontWeight: 700, marginBottom: '8px' }}>
              {t('problems.latestEvalResult')}
            </div>
            {latestStatus ? (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <span style={{ fontSize: '13px', color: 'var(--text-muted)' }}>
                    {t('report.verdictLabel')}
                  </span>
                  <span className={verdictBadgeClass(latestVerdict, latestStatus)}>
                    {formatVerdictOrStatus(latestVerdict, latestStatus, t)}
                  </span>
                </div>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <span style={{ fontSize: '13px', color: 'var(--text-muted)' }}>
                    {t('report.scoreLabel')}
                  </span>
                  <strong className="mono">{formatNormalizedScore(latestScore)}</strong>
                </div>
                <button
                  type="button"
                  className="btn btn-sm"
                  style={{ width: '100%' }}
                  onClick={onOpenReport}
                >
                  {t('problems.viewFullReport')}
                </button>
              </div>
            ) : (
              <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                {t('problems.noSubmissionYet')}
              </div>
            )}
          </div>
        </div>
        <div className="va-pane-foot">
          <button
            type="button"
            className="btn btn-primary"
            data-testid="submit-answer-button"
            disabled={!canSubmit}
            onClick={() => void onSubmit()}
          >
            {submitting ? t('problems.submitting') : t('problems.submitAnswer')}
          </button>
        </div>
      </div>
    </div>
  );
}

function PublicConstraintsPanel({ publicConfig }: { publicConfig: Record<string, unknown> }) {
  const { t } = useLocale();
  const oi = publicConfig as OICodingPublicConfig;
  const subjective: Partial<SubjectivePublicConfig> = publicConfig;

  const chips: Array<{ label: string; value: string }> = [];
  if (oi.judge_mode) chips.push({ label: t('problems.judgeMode'), value: oi.judge_mode });
  if (typeof oi.time_limit_ms === 'number')
    chips.push({ label: t('problems.timeLimit'), value: `${oi.time_limit_ms} ms` });
  if (typeof oi.memory_limit_mb === 'number')
    chips.push({ label: t('problems.memoryLimit'), value: `${oi.memory_limit_mb} MB` });
  if (typeof oi.output_limit_kb === 'number')
    chips.push({ label: t('problems.outputLimit'), value: `${oi.output_limit_kb} KB` });
  if (oi.io_mode) {
    const ioDetail =
      oi.io_mode === 'file' && oi.input_filename && oi.output_filename
        ? `${oi.io_mode} (${oi.input_filename} / ${oi.output_filename})`
        : oi.io_mode;
    chips.push({ label: t('problems.ioMode'), value: ioDetail });
  }
  if (typeof subjective.min_words === 'number' || typeof subjective.max_words === 'number') {
    chips.push({
      label: t('problems.wordLimit'),
      value: `${subjective.min_words ?? 0} – ${subjective.max_words ?? '∞'}`,
    });
  }
  if (subjective.answer_mode) {
    chips.push({
      label: t('problems.attachmentsAllowed'),
      value: subjective.answer_mode !== 'online'
        ? subjective.max_attachments
          ? `${t('common.active')} (<= ${subjective.max_attachments})`
          : t('common.active')
        : t('common.none'),
    });
  }

  const hasSubtasks = Array.isArray(oi.subtasks) && oi.subtasks.length > 0;
  if (chips.length === 0 && !hasSubtasks) {
    return null;
  }

  return (
    <div
      data-testid="public-constraints-panel"
      style={{
        marginTop: '16px',
        padding: '12px 14px',
        borderRadius: 'var(--radius-sm)',
        border: '1px solid var(--border)',
        background: 'var(--surface-subtle)',
        display: 'flex',
        flexDirection: 'column',
        gap: '10px',
      }}
    >
      <strong style={{ fontSize: '13.5px' }}>{t('problems.publicConstraintsTitle')}</strong>

      {chips.length > 0 && (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
          {chips.map((c) => (
            <span key={c.label} className="badge mono">
              {c.label}: {c.value}
            </span>
          ))}
        </div>
      )}

      {hasSubtasks && oi.subtasks && (
        <div>
          <div style={{ fontSize: '12.5px', fontWeight: 600, color: 'var(--text-muted)', marginBottom: '4px' }}>
            {t('problems.subtasksTitle')}
          </div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
            {oi.subtasks.map((st) => (
              <span key={st.id} className="badge mono">
                {st.label || st.id}: {st.points} {t('problems.pointsUnit')}
              </span>
            ))}
          </div>
        </div>
      )}

    </div>
  );
}
