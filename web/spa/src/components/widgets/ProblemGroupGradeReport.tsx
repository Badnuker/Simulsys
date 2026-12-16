import { useMemo, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type {
  EvaluationView,
  MemberEvaluationView,
  PluginUIDescriptor,
} from '../../types/api';
import {
  formatNormalizedScore,
  verdictBadgeClass,
} from '../../utils/format';
import { descriptorKey } from '../../utils/groupSolving';
import { PluginSlotFrame } from '../plugin/PluginSlotFrame';
import { extractObjectiveReportMeta, ObjectiveGradeCard } from './ObjectiveGradeCard';

export interface ProblemGroupGradeReportProps {
  evaluation: EvaluationView;
  submissionId: string;
  memberEvaluations: MemberEvaluationView[];
  memberDescriptors?: Record<string, PluginUIDescriptor | null>;
  slotMode?: 'readonly' | 'review';
}

function isPureObjectiveReport(members: MemberEvaluationView[]): boolean {
  if (members.length === 0) return false;
  let sawAnyObjective = false;
  for (const m of members) {
    const objMeta = extractObjectiveReportMeta(m.report?.metrics);
    if (objMeta) {
      sawAnyObjective = true;
      continue;
    }
    if (m.summary === 'Unanswered' || m.report === null || m.report === undefined) {
      continue;
    }
    return false;
  }
  return sawAnyObjective;
}

export function ProblemGroupGradeReport({
  evaluation,
  submissionId,
  memberEvaluations,
  memberDescriptors = {},
  slotMode = 'readonly',
}: ProblemGroupGradeReportProps) {
  const { t } = useLocale();
  const [mountedSlots, setMountedSlots] = useState<Record<string, boolean>>({});

  const pureObjective = useMemo(
    () => isPureObjectiveReport(memberEvaluations),
    [memberEvaluations],
  );

  const totalMaxPoints = useMemo(
    () => memberEvaluations.reduce((acc, m) => acc + (m.points || 0), 0),
    [memberEvaluations],
  );
  const totalEarnedPoints = useMemo(() => {
    let any = false;
    let sum = 0;
    for (const m of memberEvaluations) {
      if (m.earned_points != null) {
        any = true;
        sum += m.earned_points;
      }
    }
    return any ? sum : null;
  }, [memberEvaluations]);

  function formatMemberPillStatus(m: MemberEvaluationView): string {
    if (m.earned_points != null && m.status === 'Completed') {
      const earnedStr = Number.isInteger(m.earned_points)
        ? String(m.earned_points)
        : m.earned_points.toFixed(1);
      return `${earnedStr}/${m.points}`;
    }
    if (m.verdict) {
      return t(`verdicts.${m.verdict}` as TranslationKey);
    }
    return t(`statuses.${m.status}` as TranslationKey);
  }

  return (
    <div
      data-testid={pureObjective ? 'group-report-pure-objective' : 'group-report-heterogeneous'}
      style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
    >
      {/* Aggregate points & per-member live status pills banner */}
      <section className="card card-pad" data-testid="group-member-status-pills">
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: '10px',
            flexWrap: 'wrap',
            marginBottom: '10px',
          }}
        >
          <strong>{t('groupReport.memberOverviewTitle')}</strong>
          {totalEarnedPoints != null && (
            <span className="badge badge-accent mono" data-testid="group-report-total-points">
              {Number.isInteger(totalEarnedPoints)
                ? totalEarnedPoints
                : totalEarnedPoints.toFixed(1)}{' '}
              / {totalMaxPoints} pts
            </span>
          )}
        </div>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
          {memberEvaluations.map((m, idx) => (
            <a
              key={m.member_id}
              href={`#group-report-member-${m.member_id}`}
              data-testid={`group-member-pill-${m.member_id}`}
              className={verdictBadgeClass(m.verdict ?? null, m.status)}
              style={{ textDecoration: 'none' }}
            >
              #{idx + 1} {m.title}: {formatMemberPillStatus(m)}
            </a>
          ))}
        </div>
      </section>

      {/* Per-member report cards */}
      {memberEvaluations.map((m, idx) => {
        const desc = memberDescriptors[descriptorKey(m.plugin_id, m.plugin_version)] ?? null;
        const objMeta = extractObjectiveReportMeta(m.report?.metrics);
        const customReportSlot = desc?.ui_slots?.report_viewer;
        const slotLoaded = Boolean(mountedSlots[m.member_id]);
        const isRedacted =
          m.status === 'Completed' &&
          m.report == null &&
          m.verdict == null &&
          m.effective_normalized_score == null;

        return (
          <section
            key={m.member_id}
            id={`group-report-member-${m.member_id}`}
            data-testid={`group-member-report-${m.member_id}`}
            className="card"
          >
            <div className="card-head">
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <span className="badge mono">#{idx + 1}</span>
                <strong>{m.title}</strong>
                <span className="badge mono">{desc?.display_name || m.plugin_id}</span>
                <span className={verdictBadgeClass(m.verdict ?? null, m.status)}>
                  {m.verdict
                    ? t(`verdicts.${m.verdict}` as TranslationKey)
                    : t(`statuses.${m.status}` as TranslationKey)}
                </span>
              </div>
              <span className="mono" style={{ fontSize: '13px', fontWeight: 600 }}>
                {m.earned_points != null
                  ? `${Number.isInteger(m.earned_points) ? m.earned_points : m.earned_points.toFixed(1)} / ${m.points} pts`
                  : `${formatNormalizedScore(m.effective_normalized_score ?? null)} (${m.points} pts)`}
              </span>
            </div>

            <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
              {isRedacted ? (
                <div className="alert" data-testid={`group-member-redacted-${m.member_id}`}>
                  {t('report.hiddenFeedbackNotice')}
                </div>
              ) : m.status === 'Pending' || m.status === 'Running' ? (
                <div className="alert" data-testid={`group-member-running-${m.member_id}`}>
                  {m.live_progress && m.live_progress.total_cases > 0
                    ? t('report.casesProgress', {
                        completed: m.live_progress.completed_cases,
                        total: m.live_progress.total_cases,
                      })
                    : t('report.waitingWorker')}
                </div>
              ) : m.status === 'AwaitingReview' ? (
                <div className="alert" data-testid={`group-member-awaiting-review-${m.member_id}`}>
                  {t('report.awaitingReviewNotice')}
                </div>
              ) : objMeta && m.report ? (
                <ObjectiveGradeCard
                  meta={objMeta}
                  verdict={m.verdict ?? m.report.verdict ?? null}
                  rawScore={m.earned_points ?? m.report.raw_score}
                  rawMaxScore={m.points}
                />
              ) : customReportSlot && desc?.assets_base_url && m.report ? (
                slotLoaded ? (
                  <PluginSlotFrame
                    slot="report_viewer"
                    pluginId={desc.plugin_id}
                    resolvedVersion={desc.resolved_version}
                    slotSpec={customReportSlot}
                    assetsBaseUrl={desc.assets_base_url}
                    mode={slotMode}
                    reportMode={customReportSlot.mode ?? 'augment'}
                    submissionId={submissionId}
                    artifacts={m.report.artifacts ?? []}
                    payload={{
                      evaluation_id: m.evaluation_id,
                      parent_evaluation_id: evaluation.id,
                      submission_id: submissionId,
                      member_id: m.member_id,
                      status: m.status,
                      verdict: m.report.verdict ?? m.verdict ?? null,
                      normalized_score:
                        m.report.normalized_score ?? m.effective_normalized_score ?? null,
                      report: m.report,
                    }}
                  />
                ) : (
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '10px', flexWrap: 'wrap' }}>
                    <span style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                      {m.report.summary || m.summary || t('groupReport.lazyReportHint')}
                    </span>
                    <button
                      type="button"
                      className="btn btn-xs"
                      data-testid={`load-member-report-slot-${m.member_id}`}
                      onClick={() =>
                        setMountedSlots((prev) => ({ ...prev, [m.member_id]: true }))
                      }
                    >
                      {t('groupReport.loadCustomReport')}
                    </button>
                  </div>
                )
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                  {(m.report?.summary || m.summary) && (
                    <div style={{ fontSize: '13.5px', whiteSpace: 'pre-wrap' }}>
                      {m.report?.summary || m.summary}
                    </div>
                  )}
                  {m.report?.score_items && m.report.score_items.length > 0 && (
                    <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                      {m.report.score_items.map((si) => (
                        <span key={si.id} className="badge mono">
                          {si.label || si.id}: {si.score}/{si.max_score}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </div>
          </section>
        );
      })}
    </div>
  );
}
