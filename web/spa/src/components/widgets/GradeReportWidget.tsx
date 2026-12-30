import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { EvaluationHistory, reportUrl } from './EvaluationHistory';
import { points } from './SubmissionResult';
import { ReportDetails, ReportDiagnostics } from './ReportDetails';
import { useLocale } from '../../contexts/LocaleContext';
import type { LiveConnectionMode } from '../../hooks/useEvaluationLiveStream';
import type { TranslationKey } from '../../i18n';
import type {
  EvaluationView,
  GroupRevisionMemberPublicView,
  MemberEvaluationView,
  PluginUIDescriptor,
  SubmissionView,
} from '../../types/api';
import {
  formatDateTime,
  formatNormalizedScore,
  isTerminalEvaluationStatus,
  verdictBadgeClass,
} from '../../utils/format';
import { DiffLogViewerWidget } from './DiffLogViewerWidget';
import { ProblemGroupGradeReport } from './ProblemGroupGradeReport';
import { SubmittedAnswer } from './AnswerMarkdown';

export interface GradeReportWidgetProps {
  evaluation: EvaluationView | null;
  submissionId?: string | null;
  submission?: SubmissionView;
  revisionNumber?: number;
  /** Scope member links when multiple items are expanded on the same marked paper. */
  paperItemId?: string;
  groupMembers?: GroupRevisionMemberPublicView[];
  publicProblemConfig?: Record<string, unknown>;
  problemImages?: string;
  connectionMode?: LiveConnectionMode;
  onRefresh?: () => void;
  onSelectRun?: (id: string) => void;
  /** Optional resolved Plugin UI Descriptor for mounting sandboxed `report_viewer` slot. */
  descriptor?: PluginUIDescriptor | null;
  /** Optional map of member descriptors (keyed by `${plugin_id}@${plugin_version}`) for Problem Group reports. */
  memberDescriptors?: Record<string, PluginUIDescriptor | null>;
  /** Slot mode passed to `report_viewer` ('readonly' for students, 'review' for graders). */
  slotMode?: 'readonly' | 'review';
  /** Optional explicit custom slot override (used in unit tests or custom wrappers). */
  customReportSlot?: ReactNode;
  customReportSlotMode?: 'augment' | 'replace';
  /** Permission-gated per-member actions for Problem Group evaluations. */
  canRejudgeMembers?: boolean;
  canReviewMembers?: boolean;
  onRejudgeMember?: (member: MemberEvaluationView) => void | Promise<void>;
  onReviewMember?: (member: MemberEvaluationView) => void;
}

export function GradeReportWidget({
  evaluation,
  submissionId,
  submission,
  revisionNumber,
  paperItemId,
  groupMembers,
  publicProblemConfig,
  problemImages,
  connectionMode = 'idle',
  onRefresh,
  onSelectRun,
  descriptor,
  memberDescriptors,
  slotMode = 'readonly',
  customReportSlot,
  customReportSlotMode = 'augment',
  canRejudgeMembers = false,
  canReviewMembers = false,
  onRejudgeMember,
  onReviewMember,
}: GradeReportWidgetProps) {
  const { locale, t } = useLocale();
  const [historyOpen, setHistoryOpen] = useState(false);
  if (!evaluation) {
    return (
      <div className="card card-pad" data-testid="widget-grade-report-empty">
        <p style={{ margin: 0, color: 'var(--text-muted)' }}>
          {t('report.noEvaluationSelected')}
        </p>
      </div>
    );
  }

  const effectiveSubmissionId = submissionId || evaluation.submission_id;
  const isRunning = !isTerminalEvaluationStatus(evaluation.status);
  const report = evaluation.report ?? null;
  const verdict = evaluation.verdict ?? report?.verdict ?? null;
  const normalizedScore = evaluation.effective_normalized_score ?? report?.normalized_score ?? null;
  const activeId = evaluation.active_evaluation_id ?? submission?.active_evaluation_id;
  const active = activeId === evaluation.id;
  const showRaw = !report?.score_overridden_by && report?.raw_score != null && report.raw_max_score != null;
  const mixed = verdict === 'SelfCheck' && evaluation.member_evaluations?.some(member => member.earned_points != null);
  const statusLabelKey = `statuses.${evaluation.status}` as TranslationKey;
  const isHiddenByPolicy =
    evaluation.status === 'Completed' &&
    report === null &&
    verdict === null &&
    normalizedScore === null;

  const connectionBadge =
    connectionMode === 'sse'
      ? { cls: 'badge badge-ok', text: t('report.liveStreamConnected') }
      : connectionMode === 'polling'
        ? { cls: 'badge badge-warn', text: t('report.liveStreamPolling') }
        : null;

  const liveProgress = evaluation.live_progress;
  const progressPct =
    liveProgress && liveProgress.total_cases > 0
      ? Math.min(100, Math.round((liveProgress.completed_cases / liveProgress.total_cases) * 100))
      : 0;

  return (
    <div
      data-testid="widget-grade-report"
      style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}
    >
      <section className="card card-pad" style={{ display: 'grid', gap: '12px' }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
          <strong>{t('report.title')}</strong>
          <span className={verdictBadgeClass(verdict, evaluation.status)} data-testid="report-verdict-value">
            {verdict ? t(`verdicts.${verdict}` as TranslationKey) : isHiddenByPolicy ? t('submissions.hiddenValue') : t(statusLabelKey)}
          </span>
          <strong data-testid="report-score-value" className="mono" style={{ fontSize: '20px' }}>
            {verdict === 'SelfCheck' ? (mixed ? t('groupReport.scored') : t('selfCheck.unscored'))
              : formatNormalizedScore(normalizedScore)}
            {showRaw ? ` (${report?.raw_score} / ${report?.raw_max_score})` : ''}
          </strong>
          {evaluation.effective_points != null && <strong>{points(evaluation.effective_points)} {t('problems.pointsUnit')}</strong>}
          <span className="badge mono">#{evaluation.eval_seq}</span>
          {activeId && <span className={active ? 'badge badge-accent' : 'badge'}>{t(active ? 'report.active' : 'report.inactive')}</span>}
          {evaluation.rejudge_in_progress && <span className="badge badge-warn">{t('submissions.rejudgingBadge')}</span>}
          {submission && activeId && !active && (onSelectRun ? (
            <button type="button" className="btn btn-sm" onClick={() => onSelectRun(activeId)}>{t('report.viewActive')}</button>
          ) : <Link className="btn btn-sm" to={reportUrl(submission, activeId)}>{t('report.viewActive')}</Link>)}
          <div style={{ display: 'flex', gap: '6px', marginInlineStart: 'auto' }}>
            {submission && <button type="button" className="btn btn-sm" aria-expanded={historyOpen}
              onClick={() => setHistoryOpen(!historyOpen)}>{t('report.history')}</button>}
            {onRefresh && <button type="button" className="btn btn-sm" onClick={() => { setHistoryOpen(false); onRefresh(); }}>
              {t('report.refreshReport')}
            </button>}
          </div>
        </div>
        {historyOpen && submission && <EvaluationHistory submission={submission} evaluation={evaluation} onSelect={onSelectRun} />}
        {report?.score_overridden_by && <div className="alert alert-warn" data-testid="report-override-notice">{t('report.overrideNotice')}</div>}
        {evaluation.status === 'AwaitingReview' && <div className="alert" data-testid="report-awaiting-review-notice">{t('report.awaitingReviewNotice')}</div>}
        {isHiddenByPolicy && <div className="alert" data-testid="report-hidden-notice">{t('report.hiddenFeedbackNotice')}</div>}
      </section>

      {/* Live Progress card while Pending / Running */}
      {isRunning && (
        <section className="card card-pad" data-testid="report-live-progress">
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: '10px',
              marginBottom: '10px',
              flexWrap: 'wrap',
            }}
          >
            <strong>{t('report.liveProgressTitle')}</strong>
            <span className="mono" style={{ fontSize: '13px', color: 'var(--text-muted)' }}>
              {liveProgress && liveProgress.total_cases > 0
                ? t('report.casesProgress', {
                    completed: liveProgress.completed_cases,
                    total: liveProgress.total_cases,
                  })
                : t('report.waitingWorker')}
            </span>
          </div>

          <div className="progress-track" style={{ marginBottom: '12px' }}>
            <div className="progress-fill" style={{ width: `${progressPct}%` }} />
          </div>

          {liveProgress?.stages && liveProgress.stages.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              {liveProgress.stages.map((st) => (
                <div
                  key={st.stage_id}
                  style={{
                    padding: '10px 12px',
                    borderRadius: 'var(--radius-sm)',
                    border: '1px solid var(--border)',
                    background: 'var(--surface-subtle)',
                  }}
                >
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      marginBottom: '6px',
                    }}
                  >
                    <strong className="mono">{st.stage_id}</strong>
                    <span className="badge mono">
                      {st.completed_cases} / {st.total_cases}
                    </span>
                  </div>
                  {st.units?.map((u) => (
                    <div key={u.unit_id} style={{ marginTop: '6px' }}>
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          fontSize: '12.5px',
                          color: 'var(--text-muted)',
                          marginBottom: '4px',
                        }}
                      >
                        <span className="mono">{u.unit_id}</span>
                        <span className="mono">
                          {u.completed_cases} / {u.total_cases}
                        </span>
                      </div>
                      {u.log_tail && (
                        <DiffLogViewerWidget
                          content={u.log_tail}
                          mode="log"
                          title={u.unit_id}
                          truncated={Boolean(u.log_truncated)}
                          maxHeight={180}
                        />
                      )}
                    </div>
                  ))}
                </div>
              ))}
            </div>
          )}
        </section>
      )}

      {evaluation.member_evaluations?.length ? (
        <ProblemGroupGradeReport
          key={evaluation.id + ':' + active}
          evaluation={evaluation}
          submissionId={effectiveSubmissionId}
          memberEvaluations={evaluation.member_evaluations}
          paperItemId={paperItemId}
          submission={submission}
          groupMembers={groupMembers}
          memberDescriptors={memberDescriptors}
          slotMode={active ? slotMode : 'readonly'}
          canRejudgeMembers={active && canRejudgeMembers}
          canReviewMembers={active && canReviewMembers}
          onRejudgeMember={onRejudgeMember}
          onReviewMember={onReviewMember}
          onRefresh={onRefresh}
        />
      ) : <>
        <ReportDetails key={evaluation.id} evaluation={evaluation} submissionId={effectiveSubmissionId}
          descriptor={descriptor} slotMode={active ? slotMode : 'readonly'} customReportSlot={customReportSlot} customReportSlotMode={customReportSlotMode} />
        {/* Score-only policies may omit every member evaluation. Use only the public paper and submitted answers. */}
        {submission?.answer_payload && (groupMembers?.length ? groupMembers.map((member, index) =>
          member.plugin_id === 'builtin.objective' && <SubmittedAnswer key={member.member_id} submission={submission}
            memberId={member.member_id} memberTitle={`#${index + 1} ${member.title}`} objectiveOnly
            config={member.public_problem_config} problemImages={problemImages} />
        ) : <SubmittedAnswer submission={submission} config={publicProblemConfig} report={report} problemImages={problemImages}
          objectiveOnly={!!paperItemId || !submission.assessment_id} />)}
      </>}

      <section className="card card-pad" style={{ display: 'grid', gap: '8px', overflowWrap: 'anywhere' }}>
        <div style={{ display: 'flex', gap: '12px', alignItems: 'center', flexWrap: 'wrap', color: 'var(--text-muted)', fontSize: '13px' }}>
          <strong>{t('report.evalSeqLabel')} #{evaluation.eval_seq}</strong>
          {revisionNumber != null && <span>{t('solveFocus.revision', { number: revisionNumber })}</span>}
          <span>{t('report.statusLabel')}: <span data-testid="report-status-value">{t(statusLabelKey)}</span></span>
          <span>{t('report.updatedAtLabel')} · {formatDateTime(evaluation.updated_at, locale)}</span>
          {connectionBadge && <span className={connectionBadge.cls} data-testid="report-connection-badge">{connectionBadge.text}</span>}
        </div>
        {(report?.summary || evaluation.summary) && <div style={{ whiteSpace: 'pre-wrap' }}>{report?.summary || evaluation.summary}</div>}
      </section>
      <ReportDiagnostics evaluation={evaluation} />
    </div>
  );
}

