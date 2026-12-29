import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { LiveConnectionMode } from '../../hooks/useEvaluationLiveStream';
import type { TranslationKey } from '../../i18n';
import type {
  CaseRunReport,
  EvaluationView,
  GroupRevisionMemberPublicView,
  MemberEvaluationView,
  PluginUIDescriptor,
  SubmissionView,
} from '../../types/api';
import {
  formatBytes,
  formatDateTime,
  formatNormalizedScore,
  isTerminalEvaluationStatus,
  verdictBadgeClass,
} from '../../utils/format';
import { PluginSlotFrame } from '../plugin/PluginSlotFrame';
import { DiffLogViewerWidget } from './DiffLogViewerWidget';
import { extractObjectiveReportMeta, ObjectiveGradeCard } from './ObjectiveGradeCard';
import { ProblemGroupGradeReport } from './ProblemGroupGradeReport';
import { ReviewFeedback } from './ReviewFeedback';

export interface GradeReportWidgetProps {
  evaluation: EvaluationView | null;
  submissionId?: string | null;
  submission?: SubmissionView;
  groupMembers?: GroupRevisionMemberPublicView[];
  connectionMode?: LiveConnectionMode;
  onRefresh?: () => void;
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
function formatMetrics(metrics?: Record<string, unknown>): string {
  if (!metrics) return '-';
  const parts: string[] = [];
  if (typeof metrics.time_ms === 'number') parts.push(`${metrics.time_ms} ms`);
  if (typeof metrics.memory_kb === 'number') parts.push(`${metrics.memory_kb} KB`);
  if (typeof metrics.exit_code === 'number') parts.push(`exit ${metrics.exit_code}`);
  if (typeof metrics.exit_order === 'string') parts.push(metrics.exit_order);
  for (const [k, v] of Object.entries(metrics)) {
    if (k === 'time_ms' || k === 'memory_kb' || k === 'exit_code' || k === 'exit_order') {
      continue;
    }
    if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') {
      parts.push(`${k}=${String(v)}`);
    }
  }
  return parts.length > 0 ? parts.join(' · ') : '-';
}

export function GradeReportWidget({
  evaluation,
  submissionId,
  submission,
  groupMembers,
  connectionMode = 'idle',
  onRefresh,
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
  const [expandedCases, setExpandedCases] = useState<Record<string, boolean>>({});
  const [reportSlotFallback, setReportSlotFallback] = useState(false);

  const reportSlotSpec = descriptor?.ui_slots?.report_viewer;
  const reportSlotKey = `${descriptor?.plugin_id ?? ''}@${descriptor?.resolved_version ?? ''}:${evaluation?.id ?? ''}`;

  useEffect(() => {
    setReportSlotFallback(false);
  }, [reportSlotKey]);

  const reportSlotPayload = useMemo(() => {
    if (!evaluation?.report) return null;
    return {
      evaluation_id: evaluation.id,
      submission_id: submissionId || evaluation.submission_id,
      status: evaluation.status,
      verdict: evaluation.report.verdict ?? evaluation.verdict ?? null,
      normalized_score:
        evaluation.report.normalized_score ?? evaluation.effective_normalized_score ?? null,
      report: evaluation.report,
    };
  }, [evaluation, submissionId]);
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
  const objectiveMeta = extractObjectiveReportMeta(report?.metrics);
  const verdict = report?.verdict ?? evaluation.verdict ?? null;
  const normalizedScore =
    report?.normalized_score ?? evaluation.effective_normalized_score ?? null;

  const statusLabelKey = `statuses.${evaluation.status}` as TranslationKey;
  const verdictLabel = verdict
    ? t(`verdicts.${verdict}` as TranslationKey)
    : evaluation.status === 'AwaitingReview'
      ? t('verdicts.AwaitingReview')
      : '-';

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
        : connectionMode === 'closed'
          ? { cls: 'badge', text: t('report.liveStreamClosed') }
          : null;

  function toggleCase(key: string) {
    setExpandedCases((prev) => ({ ...prev, [key]: !prev[key] }));
  }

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
      {/* Top summary header card */}
      <section className="card">
        <div className="card-head">
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
            <strong style={{ fontSize: '16px' }}>{t('report.title')}</strong>
            <span className={verdictBadgeClass(verdict, evaluation.status)} data-testid="report-verdict-badge">
              {verdict ? verdictLabel : t(statusLabelKey)}
            </span>
            <span className="badge mono">
              {t('report.evalSeqLabel')} #{evaluation.eval_seq}
            </span>
            {connectionBadge && (
              <span className={connectionBadge.cls} data-testid="report-connection-badge">
                {connectionBadge.text}
              </span>
            )}
          </div>
          {onRefresh && (
            <button type="button" className="btn btn-xs" onClick={onRefresh}>
              {t('report.refreshReport')}
            </button>
          )}
        </div>

        <div className="card-pad">
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(160px, 1fr))',
              gap: '12px',
            }}
          >
            <div>
              <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {t('report.statusLabel')}
              </div>
              <div style={{ fontWeight: 700 }} data-testid="report-status-value">
                {t(statusLabelKey)}
              </div>
            </div>
            <div>
              <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {t('report.verdictLabel')}
              </div>
              <div style={{ fontWeight: 700 }} data-testid="report-verdict-value">
                {verdict ? verdictLabel : '-'}
              </div>
            </div>
            <div>
              <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {t('report.scoreLabel')}
              </div>
              <div className="mono" style={{ fontWeight: 700 }} data-testid="report-score-value">
                {verdict === 'SelfCheck' ? t('selfCheck.unscored') : formatNormalizedScore(normalizedScore)}
                {report?.raw_score != null && report?.raw_max_score != null
                  ? ` (${report.raw_score} / ${report.raw_max_score})`
                  : ''}
              </div>
            </div>
            <div>
              <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {t('report.updatedAtLabel')}
              </div>
              <div className="mono" style={{ fontSize: '13px' }}>
                {formatDateTime(evaluation.updated_at, locale)}
              </div>
            </div>
          </div>

          {report?.score_overridden_by && (
            <div className="alert alert-warn" style={{ marginTop: '12px' }} data-testid="report-override-notice">
              {t('report.overrideNotice')}
            </div>
          )}

          {evaluation.status === 'AwaitingReview' && (
            <div className="alert" style={{ marginTop: '12px' }} data-testid="report-awaiting-review-notice">
              {t('report.awaitingReviewNotice')}
            </div>
          )}

          {isHiddenByPolicy && (
            <div className="alert" style={{ marginTop: '12px' }} data-testid="report-hidden-notice">
              {t('report.hiddenFeedbackNotice')}
            </div>
          )}

          {report && !report.self_check && <ReviewFeedback report={report} evaluationId={evaluation.id} />}
          {(report?.summary || evaluation.summary) && (
            <div
              style={{
                marginTop: '12px',
                padding: '10px 12px',
                borderRadius: 'var(--radius-sm)',
                background: 'var(--surface-subtle)',
                border: '1px solid var(--border)',
              }}
            >
              <div style={{ fontSize: '12px', fontWeight: 700, color: 'var(--text-soft)', marginBottom: '4px' }}>
                {t('report.summaryTitle')}
              </div>
              <div style={{ whiteSpace: 'pre-wrap' }}>{report?.summary || evaluation.summary}</div>
            </div>
          )}
        </div>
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

      {/* Sandboxed Plugin UI Slot (`report_viewer`) or explicit custom slot */}
      {customReportSlot ? (
        <div>{customReportSlot}</div>
      ) : (
        descriptor &&
        reportSlotSpec &&
        reportSlotPayload && (
          <PluginSlotFrame
            slot="report_viewer"
            pluginId={descriptor.plugin_id}
            resolvedVersion={descriptor.resolved_version}
            slotSpec={reportSlotSpec}
            assetsBaseUrl={descriptor.assets_base_url}
            mode={slotMode}
            reportMode={reportSlotSpec.mode ?? 'augment'}
            payload={reportSlotPayload}
            submissionId={effectiveSubmissionId}
            artifacts={report?.artifacts ?? []}
            onFallbackChange={setReportSlotFallback}
          />
        )
      )}

      {/* Standard host report body (rendered unless actively replaced by a healthy custom slot) */}
      {!(
        (customReportSlot && customReportSlotMode === 'replace') ||
        (descriptor &&
          reportSlotSpec &&
          reportSlotPayload &&
          reportSlotSpec.mode === 'replace' &&
          !reportSlotFallback)
      ) && (
        <>
          {/* Diagnostic Summary when Failed */}
          {evaluation.status === 'Failed' && evaluation.diagnostic_summary && (
            <section className="card card-pad" data-testid="report-diagnostic-summary">
              <strong style={{ display: 'block', marginBottom: '8px', color: 'var(--err)' }}>
                {t('report.diagnosticTitle')}
              </strong>
              <DiffLogViewerWidget
                content={JSON.stringify(evaluation.diagnostic_summary, null, 2)}
                mode="log"
                title={t('report.diagnosticTitle')}
                maxHeight={220}
              />
            </section>
          )}

          {/* Problem Group Member Evaluations Report */}
          {evaluation.member_evaluations && evaluation.member_evaluations.length > 0 && (
            <ProblemGroupGradeReport
              evaluation={evaluation}
              submissionId={effectiveSubmissionId}
              memberEvaluations={evaluation.member_evaluations}
              submission={submission}
              groupMembers={groupMembers}
              memberDescriptors={memberDescriptors}
              slotMode={slotMode}
              canRejudgeMembers={canRejudgeMembers}
              canReviewMembers={canReviewMembers}
              onRejudgeMember={onRejudgeMember}
              onReviewMember={onReviewMember}
              onRefresh={onRefresh}
            />
          )}

          {/* Visual Objective Grading Card (replaces raw Score Items / Stages tables by default) */}
          {objectiveMeta ? (
            <ObjectiveGradeCard
              meta={objectiveMeta}
              verdict={verdict}
              rawScore={report?.raw_score}
              rawMaxScore={report?.raw_max_score}
            />
          ) : (
            <>
              {/* Score Items Breakdown */}
              {report?.score_items && report.score_items.length > 0 && (
            <section className="card" data-testid="report-score-items">
              <div className="card-head">
                <strong>{t('report.scoreItemsTitle')}</strong>
                <span className="badge mono">{report.score_items.length}</span>
              </div>
              <div style={{ overflowX: 'auto' }}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{t('report.colItemId')}</th>
                      <th>{t('report.colItemLabel')}</th>
                      <th>{t('report.colItemScore')}</th>
                      <th>{t('report.colItemVerdict')}</th>
                      <th>{t('report.colItemComment')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {report.score_items.map((item) => (
                      <tr key={item.id}>
                        <td className="mono">{item.id}</td>
                        <td>{item.label || '-'}</td>
                        <td className="mono">
                          {item.score != null ? item.score : '-'} / {item.max_score}
                        </td>
                        <td>
                          {item.verdict ? (
                            <span className={verdictBadgeClass(item.verdict)}>
                              {t(`verdicts.${item.verdict}` as TranslationKey)}
                            </span>
                          ) : (
                            '-'
                          )}
                        </td>
                        <td style={{ whiteSpace: 'pre-wrap' }}>{item.comment || '-'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}

          {/* Stages & Case Runs */}
          {report?.stages && report.stages.length > 0 && (
            <section className="card" data-testid="report-stages">
              <div className="card-head">
                <strong>{t('report.stagesTitle')}</strong>
                <span className="badge mono">{report.stages.length}</span>
              </div>
              <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                {report.stages.map((stage) => (
                  <div
                    key={stage.stage_id}
                    style={{
                      border: '1px solid var(--border)',
                      borderRadius: 'var(--radius-sm)',
                      overflow: 'hidden',
                    }}
                  >
                    <div
                      style={{
                        padding: '9px 12px',
                        background: 'var(--surface-subtle)',
                        borderBottom: '1px solid var(--border)',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: '8px',
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                        <strong className="mono">{stage.stage_id}</strong>
                        {stage.kind && <span className="badge mono">{stage.kind}</span>}
                      </div>
                      {stage.verdict && (
                        <span className={verdictBadgeClass(stage.verdict)}>
                          {t(`verdicts.${stage.verdict}` as TranslationKey)}
                        </span>
                      )}
                    </div>

                    {stage.case_runs && stage.case_runs.length > 0 && (
                      <div style={{ overflowX: 'auto' }}>
                        <table className="tbl">
                          <thead>
                            <tr>
                              <th>{t('report.colCaseId')}</th>
                              <th>{t('report.colCaseVerdict')}</th>
                              <th>{t('report.colCaseMetrics')}</th>
                              <th>{t('report.colCaseAttempt')}</th>
                              <th>{t('report.colCaseNote')}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {stage.case_runs.map((cr: CaseRunReport) => {
                              const rowKey = `${stage.stage_id}::${cr.case_id}`;
                              const isOpen = Boolean(expandedCases[rowKey]);
                              return (
                                <CaseRunRow
                                  key={rowKey}
                                  caseRun={cr}
                                  isOpen={isOpen}
                                  onToggle={() => toggleCase(rowKey)}
                                />
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </section>
          )}
            </>
          )}
        </>
      )}

      {/* Artifacts Download List — ALWAYS preserved by host even when custom slot runs */}
      {report?.artifacts && report.artifacts.length > 0 && (
        <section className="card" data-testid="report-artifacts">
          <div className="card-head">
            <strong>{t('report.artifactsTitle')}</strong>
            <span className="badge mono">{report.artifacts.length}</span>
          </div>
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('report.colArtifactName')}</th>
                  <th>{t('report.colArtifactType')}</th>
                  <th>{t('report.colArtifactSize')}</th>
                  <th>{t('report.colArtifactVisibility')}</th>
                  <th>{t('problems.colAction')}</th>
                </tr>
              </thead>
              <tbody>
                {report.artifacts.map((art, idx) => (
                  <tr key={`${art.sha256}-${idx}`}>
                    <td>
                      <div className="mono" style={{ fontWeight: 600 }}>
                        {art.name}
                      </div>
                      {art.label && (
                        <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                          {art.label}
                        </div>
                      )}
                    </td>
                    <td className="mono">{art.media_type || 'application/octet-stream'}</td>
                    <td className="mono">{formatBytes(art.size_bytes)}</td>
                    <td>
                      <span className="badge mono">{art.visibility || 'public'}</span>
                    </td>
                    <td>
                      <a
                        className="btn btn-xs btn-primary"
                        href={submissionsApi.getArtifactDownloadUrl(
                          effectiveSubmissionId,
                          art.sha256,
                        )}
                        download={art.name}
                      >
                        {t('report.downloadArtifact')}
                      </a>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </div>
  );
}

function CaseRunRow({
  caseRun,
  isOpen,
  onToggle,
}: {
  caseRun: CaseRunReport;
  isOpen: boolean;
  onToggle: () => void;
}) {
  const { t } = useLocale();
  const hasNote = Boolean(caseRun.note && caseRun.note.trim());

  return (
    <>
      <tr>
        <td className="mono">{caseRun.case_id}</td>
        <td>
          <span className={verdictBadgeClass(caseRun.verdict)}>
            {t(`verdicts.${caseRun.verdict}` as TranslationKey)}
          </span>
        </td>
        <td className="mono" style={{ fontSize: '12.5px' }}>
          {formatMetrics(caseRun.metrics)}
        </td>
        <td className="mono">{caseRun.dispatch_attempt ? `#${caseRun.dispatch_attempt}` : '-'}</td>
        <td>
          {hasNote ? (
            <button type="button" className="btn btn-xs" onClick={onToggle}>
              {isOpen ? t('report.hideDetail') : t('report.toggleDetail')}
            </button>
          ) : (
            '-'
          )}
        </td>
      </tr>
      {hasNote && isOpen && (
        <tr>
          <td colSpan={5} style={{ background: 'var(--surface-subtle)' }}>
            <DiffLogViewerWidget
              content={caseRun.note || ''}
              title={caseRun.case_id}
              mode="auto"
              maxHeight={240}
            />
          </td>
        </tr>
      )}
    </>
  );
}
