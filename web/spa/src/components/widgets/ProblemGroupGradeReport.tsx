import { useContext, useMemo, useState } from 'react';
import { ProblemImageSource } from '../../contexts/ProblemImages';
import { assessmentsApi } from '../../api/assessments';
import { ConfirmDialog, Dialog, DialogClose } from '../ui/Dialog';
import { Toast } from '../ui/Feedback';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type {
  EvaluationView,
  GroupRevisionMemberPublicView,
  MemberEvaluationView,
  PluginUIDescriptor,
  SubmissionView,
} from '../../types/api';
import {
  verdictBadgeClass,
} from '../../utils/format';
import { descriptorKey } from '../../utils/groupSolving';
import { reviewScore, startReviewScore } from '../../utils/reviewValidation';
import { ReviewGuidance, ReviewScoreFields } from './ReviewScoreFields';
import { useReviewSubmission } from './useReviewSubmission';
import { AnswerAttachments } from './AnswerAttachments';
import { SubmittedAnswer } from './AnswerMarkdown';
import { SelfCheckComparison } from './SelfCheckComparison';
import { ReportDetails, ReportDiagnostics } from './ReportDetails';
import { groupPoints, points } from './SubmissionResult';
import { extractObjectiveReportMeta } from './ObjectiveGradeCard';

export interface ProblemGroupGradeReportProps {
  evaluation: EvaluationView;
  submissionId: string;
  paperItemId?: string;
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
  paperItemId,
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
  const [rejudgeTarget, setRejudgeTarget] = useState<MemberEvaluationView>();
  const [rejudging, setRejudging] = useState(false);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const [reviewingMember, setReviewingMember] = useState<MemberEvaluationView>();
  const configs = useMemo(() => new Map(groupMembers?.map(member => [member.member_id, member.public_problem_config])), [groupMembers]);
  const memberAnchor = paperItemId ? `paper-${paperItemId}-group-report-member-` : 'group-report-member-';

  async function confirmRejudge() {
    if (!canRejudgeMembers || !rejudgeTarget || rejudging) return;
    setActionError(null);
    setRejudging(true);
    try {
      if (onRejudgeMember) await onRejudgeMember(rejudgeTarget);
      else {
        await assessmentsApi.rejudgeSubmission(submissionId, { member_id: rejudgeTarget.member_id });
        setActionNotice(t('groupReport.memberRejudgeQueued'));
        onRefresh?.();
      }
      setRejudgeTarget(undefined);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setRejudging(false);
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
  }

  const pureObjective = useMemo(
    () => isPureObjectiveReport(memberEvaluations),
    [memberEvaluations],
  );

  const { maximum: scored, earned, self_check: selfCheck, pending } = groupPoints(memberEvaluations);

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
              href={`#${memberAnchor}${m.member_id}`}
              data-testid={`group-member-pill-${m.member_id}`}
              className={verdictBadgeClass(m.verdict ?? null, m.status)}
              style={{ textDecoration: 'none' }}
            >
              #{idx + 1} {m.title}: {formatMemberPillStatus(m)}
            </a>
          ))}
        </div>
      </section>

      {canRejudgeMembers && rejudgeTarget && <ConfirmDialog open busy={rejudging} error={actionError}
        title={t('groupReport.rejudgeMemberBtn')} confirmLabel={t('groupReport.rejudgeMemberBtn')}
        description={t('groupReport.rejudgeMemberRisk', {
          submission: submissionId, run: evaluation.eval_seq, member: rejudgeTarget.title, ordinal: rejudgeTarget.ordinal,
        })}
        onConfirm={confirmRejudge} onClose={() => { setRejudgeTarget(undefined); setActionError(null); }} />}
      {actionNotice && <Toast message={actionNotice} />}

      {/* Per-member report cards */}
      {memberEvaluations.map((m, idx) => {
        const desc = memberDescriptors[descriptorKey(m.plugin_id, m.plugin_version)] ?? null;
        const isRedacted =
          m.status === 'Completed' &&
          m.report == null &&
          m.verdict == null &&
          m.effective_normalized_score == null;

        return (
          <section
            key={m.member_id}
            id={memberAnchor + m.member_id}
            ref={revealLinkedMember}
            data-testid={`group-member-report-${m.member_id}`}
            className="card"
          >
            <div className="card-head">
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <span className="badge mono">#{idx + 1}</span>
                <strong>{m.title}</strong>
                {desc?.display_name && <span className="badge">{desc.display_name}</span>}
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
                    disabled={rejudging}
                    onClick={() => { setActionError(null); setActionNotice(null); setRejudgeTarget(m); }}
                  >
                    {rejudging && rejudgeTarget === m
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
              ) : null}
              {!m.report?.self_check && <>
                <ReportDetails key={m.evaluation_id} evaluation={m} submissionId={submissionId}
                  parentId={evaluation.id} descriptor={desc} slotMode={slotMode} />
                {submission && <>
                  <SubmittedAnswer submission={submission} memberId={m.member_id} report={m.report} config={configs.get(m.member_id)}
                    problemImages={`/data/v1/evaluations/${m.evaluation_id}/problem-images`} />
                  <AnswerAttachments submission={submission} memberId={m.member_id} />
                </>}
              </>}
              {(m.report?.summary || m.summary) && <div style={{ whiteSpace: 'pre-wrap', color: 'var(--text-muted)' }}>
                {m.report?.summary || m.summary}
              </div>}
              <ReportDiagnostics evaluation={m} />
            </div>
          </section>
        );
      })}

      {canReviewMembers && reviewingMember && <MemberReviewDialog member={reviewingMember} submissionId={submissionId}
        onClose={() => setReviewingMember(undefined)} onSaved={() => {
          setReviewingMember(undefined);
          setActionNotice(t('review.reviewSubmitted'));
          onRefresh?.();
        }} />}
    </div>
  );
}

function MemberReviewDialog({ member, submissionId, onClose, onSaved }: {
  member: MemberEvaluationView; submissionId: string; onClose: () => void; onSaved: () => void;
}) {
  const { t } = useLocale();
  const groupImages = useContext(ProblemImageSource);
  const grading = member.manual_grading;
  const kind = member.status === 'AwaitingReview' ? 'initial_review' : 'score_override';
  const [initial] = useState(() => startReviewScore(grading, kind === 'score_override' ? member.effective_normalized_score : null));
  const [score, setScore] = useState(initial);
  const [comment, setComment] = useState('');
  const [internalNote, setInternalNote] = useState('');
  const [busy, setBusy] = useState(false);
  const dirty = !!comment || !!internalNote || score.total !== initial.total ||
    (score.items !== initial.items && Object.values(score.items).some(item => item.score || item.comment));
  const result = useMemo(() => reviewScore(grading, kind, score), [grading, kind, score]);

  const { submit, feedback } = useReviewSubmission({
    submissionId, evaluationId: member.evaluation_id, member, grading, points: member.points,
    sequence: member.next_review_seq ?? 0, kind, result, comment, internalNote, disabled: busy, busy, setBusy, onSaved,
  });

  return <Dialog open title={t('groupReport.memberReviewModalTitle')} onClose={onClose} dirty={dirty} busy={busy}>
    <div data-testid="member-manual-review-modal" style={{ display: 'grid', gap: '12px' }}>
      <strong>{t(kind === 'initial_review' ? 'review.kindInitial' : 'review.kindOverride')}</strong>
      <div>{t('groupReport.targetMemberLabel')}: {member.title} · {member.member_id} ({member.points} {t('problems.pointsUnit')})</div>
      <ProblemImageSource.Provider value={groupImages && `${groupImages}?member_id=${encodeURIComponent(member.member_id)}`}>
        <ReviewGuidance grading={grading} />
        <ReviewScoreFields grading={grading} kind={kind} points={member.points} disabled={busy}
          draft={score} onChange={setScore} result={result} />
      </ProblemImageSource.Provider>
      <label>{t('review.commentLabel')}
        <textarea className="input" rows={2} disabled={busy} placeholder={t('review.commentPlaceholder')}
          value={comment} onChange={event => setComment(event.target.value)} />
      </label>
      <label>{t('review.internalNoteLabel')} <span className="badge badge-warn">{t('review.internalNoteBadge')}</span>
        <textarea className="input" rows={2} disabled={busy} placeholder={t('review.internalNotePlaceholder')}
          value={internalNote} onChange={event => setInternalNote(event.target.value)} />
      </label>
      {feedback}
      <div className="ui-actions">
        <DialogClose type="button" className="btn" disabled={busy}>{t('common.cancel')}</DialogClose>
        <button type="button" className="btn btn-primary" data-testid="member-review-submit-btn"
          disabled={busy || !result.payload} onClick={() => void submit()}>
          {busy ? t('review.submittingReview') : t('review.submitReview')}
        </button>
      </div>
    </div>
  </Dialog>;
}
