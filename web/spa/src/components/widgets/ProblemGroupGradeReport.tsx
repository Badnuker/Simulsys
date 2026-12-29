import { useContext, useMemo, useState } from 'react';
import { ProblemImageSource } from '../../contexts/ProblemImages';
import { assessmentsApi } from '../../api/assessments';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type {
  EvaluationView,
  GroupRevisionMemberPublicView,
  MemberEvaluationView,
  PluginUIDescriptor,
  ReviewKind,
  SubmissionView,
} from '../../types/api';
import {
  verdictBadgeClass,
} from '../../utils/format';
import { descriptorKey } from '../../utils/groupSolving';
import { reviewScore, startReviewScore } from '../../utils/reviewValidation';
import { ReviewScoreFields } from './ReviewScoreFields';
import { SafeMarkdown } from './SafeMarkdown';
import { AnswerAttachments } from './AnswerAttachments';
import { SubmittedAnswer } from './AnswerMarkdown';
import { SelfCheckComparison } from './SelfCheckComparison';
import { ReviewFeedback } from './ReviewFeedback';
import { PluginSlotFrame } from '../plugin/PluginSlotFrame';
import { extractObjectiveReportMeta, ObjectiveGradeCard } from './ObjectiveGradeCard';

export interface ProblemGroupGradeReportProps {
  evaluation: EvaluationView;
  submissionId: string;
  submission?: SubmissionView;
  groupMembers?: GroupRevisionMemberPublicView[];
  memberEvaluations: MemberEvaluationView[];
  memberDescriptors?: Record<string, PluginUIDescriptor | null>;
  slotMode?: 'readonly' | 'review';
  canRejudgeMembers?: boolean;
  canReviewMembers?: boolean;
  onRejudgeMember?: (member: MemberEvaluationView) => void | Promise<void>;
  onReviewMember?: (member: MemberEvaluationView) => void;
  onRefresh?: () => void;
}

// The browser may resolve the fragment before the authenticated report has loaded.
function revealLinkedMember(section: HTMLElement | null) {
  if (section && window.location.hash === '#' + section.id) section.scrollIntoView();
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
  submission,
  groupMembers,
  memberEvaluations,
  memberDescriptors = {},
  slotMode = 'readonly',
  canRejudgeMembers = false,
  canReviewMembers = false,
  onRejudgeMember,
  onReviewMember,
  onRefresh,
}: ProblemGroupGradeReportProps) {
  const { t } = useLocale();
  const [mountedSlots, setMountedSlots] = useState<Record<string, boolean>>({});
  const [rejudgingMemberId, setRejudgingMemberId] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  // Built-in inline modal state for per-member manual review / score override
  const [reviewingMember, setReviewingMember] = useState<MemberEvaluationView | null>(null);
  const [reviewKind, setReviewKind] = useState<ReviewKind>('score_override');
  const [scoreDraft, setScoreDraft] = useState(() => startReviewScore());
  const grading = reviewingMember?.manual_grading;
  const groupImages = useContext(ProblemImageSource);
  const configs = useMemo(() => new Map(groupMembers?.map(member => [member.member_id, member.public_problem_config])), [groupMembers]);
  const result = useMemo(() => reviewScore(grading, reviewKind, scoreDraft), [grading, reviewKind, scoreDraft]);
  const [reviewComment, setReviewComment] = useState('');
  const [reviewInternalNote, setReviewInternalNote] = useState('');
  const [reviewSubmitting, setReviewSubmitting] = useState(false);

  async function handleRejudgeClick(member: MemberEvaluationView) {
    setActionError(null);
    setActionNotice(null);
    if (onRejudgeMember) {
      await onRejudgeMember(member);
      return;
    }
    setRejudgingMemberId(member.member_id);
    try {
      await assessmentsApi.rejudgeSubmission(submissionId, { member_id: member.member_id });
      setActionNotice(t('groupReport.memberRejudgeQueued'));
      onRefresh?.();
    } catch (err) {
      setActionError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setRejudgingMemberId(null);
    }
  }

  function handleOpenReviewModal(member: MemberEvaluationView) {
    setActionError(null);
    setActionNotice(null);
    if (onReviewMember) {
      onReviewMember(member);
      return;
    }
    setReviewingMember(member);
    setReviewKind(member.status === 'AwaitingReview' ? 'initial_review' : 'score_override');
    setScoreDraft(startReviewScore(member.manual_grading, member.effective_normalized_score));
    setReviewComment('');
    setReviewInternalNote('');
  }

  async function handleSubmitMemberReview() {
    if (!reviewingMember || reviewSubmitting || !result.payload) return;
    setReviewSubmitting(true);
    setActionError(null);
    setActionNotice(null);
    try {
      await assessmentsApi.createReview(reviewingMember.evaluation_id, {
        member_id: reviewingMember.member_id,
        expected_review_seq: reviewingMember.next_review_seq ?? 0,
        kind: reviewKind,
        ...result.payload,
        comment: reviewComment,
        internal_note: reviewInternalNote,
        waive_late_penalty: false,
      });
      setReviewingMember(null);
      setActionNotice(t('review.reviewSubmitted'));
      onRefresh?.();
    } catch (err) {
      setActionError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setReviewSubmitting(false);
    }
  }

  const pureObjective = useMemo(
    () => isPureObjectiveReport(memberEvaluations),
    [memberEvaluations],
  );

  let scored = 0;
  let earned = 0;
  let selfCheck = 0;
  let pending = 0;
  for (const member of memberEvaluations) {
    if (member.verdict === 'SelfCheck') {
      selfCheck += member.points;
    } else if (member.status === 'Completed' && member.earned_points != null) {
      scored += member.points;
      earned += member.earned_points;
    } else if (member.status === 'Pending' || member.status === 'Running' || member.status === 'AwaitingReview') {
      pending += member.points;
    }
  }

  function points(value: number) {
    return Number(value.toFixed(2));
  }

  function formatMemberPillStatus(m: MemberEvaluationView): string {
    if (m.earned_points != null && m.status === 'Completed') {
      return `${points(m.earned_points)}/${m.points}`;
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
          {scored > 0 && (
            <span className="badge badge-accent mono" data-testid="group-report-total-points">
              {selfCheck > 0 ? `${t('groupReport.automatic')} ` : evaluation.status !== 'Completed' && `${t('groupReport.scored')} `}
              {points(earned)} / {points(scored)} {t('problems.pointsUnit')}
            </span>
          )}
          {selfCheck > 0 && scored > 0 && (
            <span>{t('groupReport.selfCheck')} {points(selfCheck)} {t('problems.pointsUnit')}</span>
          )}
          {pending > 0 && (
            <span>{t('groupReport.pending')} {points(pending)} {t('problems.pointsUnit')}</span>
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

      {actionError && (
        <div className="alert alert-err" role="alert">
          {actionError}
        </div>
      )}
      {actionNotice && <div className="alert alert-ok">{actionNotice}</div>}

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
            ref={revealLinkedMember}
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
                {m.eval_seq != null && m.eval_seq > 1 && (
                  <span className="badge mono">#{m.eval_seq}</span>
                )}
                {m.latest_review_id && (
                  <span className="badge badge-accent">{t('submissions.reviewedBadge')}</span>
                )}
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                {m.earned_points != null && (
                  <span className="mono" style={{ fontSize: '13px', fontWeight: 600 }}>
                    {points(m.earned_points)} / {m.points} {t('problems.pointsUnit')}
                  </span>
                )}
                {canRejudgeMembers && (
                  <button
                    type="button"
                    className="btn btn-xs"
                    data-testid={`rejudge-member-btn-${m.member_id}`}
                    disabled={rejudgingMemberId === m.member_id}
                    onClick={() => void handleRejudgeClick(m)}
                  >
                    {rejudgingMemberId === m.member_id
                      ? t('groupReport.rejudgingMember')
                      : t('groupReport.rejudgeMemberBtn')}
                  </button>
                )}
                {canReviewMembers && m.verdict !== 'SelfCheck' &&
                  (m.status === 'AwaitingReview' || m.status === 'Completed') && (
                    <button
                      type="button"
                      className="btn btn-xs btn-primary"
                      data-testid={`review-member-btn-${m.member_id}`}
                      onClick={() => handleOpenReviewModal(m)}
                    >
                      {t('groupReport.reviewMemberBtn')}
                    </button>
                  )}
              </div>
            </div>

            <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
              {submission && !m.report?.self_check && <>
                <SubmittedAnswer submission={submission} memberId={m.member_id} config={configs.get(m.member_id)}
                  problemImages={`/data/v1/evaluations/${m.evaluation_id}/problem-images`} />
                <AnswerAttachments submission={submission} memberId={m.member_id} />
              </>}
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
              ) : m.report?.self_check && submission ? (
                <SelfCheckComparison submission={submission} memberId={m.member_id} evaluationId={m.evaluation_id} report={m.report} />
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
                  {m.report && <ReviewFeedback report={m.report} evaluationId={m.evaluation_id} />}
                  {m.report?.score_items && m.report.score_items.length > 0 && (
                    <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                      {m.report.score_items.map((si) => (
                        <span key={si.id} className="badge mono">
                          {si.label || si.id}: {si.score ?? '–'}/{si.max_score} {si.comment}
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

      {/* Inline Manual Review / Override Modal */}
      {reviewingMember && (
        <div
          role="dialog"
          aria-modal="true"
          data-testid="member-manual-review-modal"
          style={{
            position: 'fixed',
            inset: 0,
            background: 'rgba(15, 23, 42, 0.45)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            zIndex: 1000,
            padding: '16px',
          }}
        >
          <div
            className="card card-pad"
            style={{ width: '100%', maxWidth: '460px', maxHeight: '90vh', overflow: 'auto', display: 'flex', flexDirection: 'column', gap: '12px' }}
          >
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <strong>{t('groupReport.memberReviewModalTitle')}</strong>
              <span className="badge mono">{reviewingMember.member_id}</span>
            </div>
            <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
              {reviewingMember.title} ({reviewingMember.points} {t('problems.pointsUnit')})
            </div>
            <strong>{t(reviewKind === 'initial_review' ? 'review.kindInitial' : 'review.kindOverride')}</strong>
            <ProblemImageSource.Provider value={groupImages && `${groupImages}?member_id=${encodeURIComponent(reviewingMember.member_id)}`}>
              {grading?.reference_answer_md && <SafeMarkdown content={grading.reference_answer_md} />}
              {grading?.grading_notes_md && <SafeMarkdown content={grading.grading_notes_md} />}
              <ReviewScoreFields grading={grading} kind={reviewKind} points={reviewingMember.points}
                draft={scoreDraft} onChange={setScoreDraft} result={result} />
            </ProblemImageSource.Provider>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('review.commentLabel')}
              </div>
              <textarea
                className="input"
                rows={2}
                placeholder={t('review.commentPlaceholder')}
                value={reviewComment}
                onChange={(e) => setReviewComment(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('review.internalNoteLabel')}
              </div>
              <textarea
                className="input"
                rows={2}
                placeholder={t('review.internalNotePlaceholder')}
                value={reviewInternalNote}
                onChange={(e) => setReviewInternalNote(e.target.value)}
              />
            </label>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setReviewingMember(null)}
              >
                {t('common.cancel')}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                data-testid="member-review-submit-btn"
                disabled={reviewSubmitting || !result.payload}
                onClick={() => void handleSubmitMemberReview()}
              >
                {reviewSubmitting ? t('review.submittingReview') : t('review.submitReview')}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
