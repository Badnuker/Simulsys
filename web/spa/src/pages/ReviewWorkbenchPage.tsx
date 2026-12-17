import { useCallback, useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { submissionsApi } from '../api/submissions';
import { problemsApi } from '../api/problems';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import type {
  AssessmentRole,
  AssessmentSummary,
  EvaluationView,
  GroupRevisionMemberPublicView,
  MemberEvaluationView,
  PluginUIDescriptor,
  ReviewKind,
  ReviewRecord,
  ReviewScoreItem,
  ShortAnswerRubricItem,
  SubmissionView,
} from '../types/api';
import { formatBytes, formatDateTime, formatNormalizedScore, shortId, verdictBadgeClass } from '../utils/format';
import { canWaiveLatePenalty, validateRubricConsistency } from '../utils/reviewValidation';

export function ReviewWorkbenchPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useAuth();
  const { locale, t } = useLocale();

  const [assessments, setAssessments] = useState<AssessmentSummary[]>([]);
  const [selectedAssessmentId, setSelectedAssessmentId] = useState(
    () => searchParams.get('assessmentId') || '',
  );
  const [myRoles, setMyRoles] = useState<AssessmentRole[]>([]);
  const [queueFilter, setQueueFilter] = useState<'AwaitingReview' | 'all'>('AwaitingReview');
  const [queue, setQueue] = useState<SubmissionView[]>([]);
  const [loadingQueue, setLoadingQueue] = useState(false);

  const [selectedSubId, setSelectedSubId] = useState<string>('');
  const [selectedSub, setSelectedSub] = useState<SubmissionView | null>(null);
  const [selectedEval, setSelectedEval] = useState<EvaluationView | null>(null);
  const [selectedDescriptor, setSelectedDescriptor] = useState<PluginUIDescriptor | null>(null);
  const [itemGroupMembers, setItemGroupMembers] = useState<GroupRevisionMemberPublicView[]>([]);
  const [selectedMemberId, setSelectedMemberId] = useState<string>('');
  const [reviewHistory, setReviewHistory] = useState<ReviewRecord[]>([]);
  const [referenceSolution, setReferenceSolution] = useState<string | null>(null);
  const [rubric, setRubric] = useState<ShortAnswerRubricItem[]>([]);

  // Host-owned Review Record form state
  const [kind, setKind] = useState<ReviewKind>('initial_review');
  const [rubricScores, setRubricScores] = useState<Record<string, { score: string; comment: string }>>({});
  const [normalizedScoreText, setNormalizedScoreText] = useState('1.00');
  const [comment, setComment] = useState('');
  const [internalNote, setInternalNote] = useState('');
  const [waiveLatePenalty, setWaiveLatePenalty] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // Load reviewable assessments.
  useEffect(() => {
    let active = true;
    async function loadAssessments() {
      try {
        const res = await assessmentsApi.list({ limit: 50 });
        if (!active) return;
        const list = (res.assessments ?? []).filter(
          (a) =>
            user?.global_role === 'admin' ||
            a.my_roles?.includes('manager') ||
            a.my_roles?.includes('grader'),
        );
        setAssessments(list);
        if (!selectedAssessmentId && list.length > 0) {
          setSelectedAssessmentId(list[0].id);
        }
      } catch (err) {
        if (!active) return;
        setError(err instanceof Error ? err.message : t('common.unknownError'));
      }
    }
    void loadAssessments();
    return () => {
      active = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user?.global_role]);

  // Load assessment roles & submission queue.
  const loadQueue = useCallback(async () => {
    if (!selectedAssessmentId) {
      setQueue([]);
      return;
    }
    setLoadingQueue(true);
    setError(null);
    try {
      const [detailRes, subsRes] = await Promise.all([
        assessmentsApi.get(selectedAssessmentId),
        submissionsApi.list({
          assessment_id: selectedAssessmentId,
          status: queueFilter === 'AwaitingReview' ? 'AwaitingReview' : undefined,
          limit: 50,
        }),
      ]);
      setMyRoles(detailRes.my_roles ?? []);
      const list = subsRes.submissions ?? [];
      setQueue(list);
      if (list.length > 0 && !list.some((s) => s.id === selectedSubId)) {
        setSelectedSubId(list[0].id);
      } else if (list.length === 0) {
        setSelectedSubId('');
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoadingQueue(false);
    }
  }, [selectedAssessmentId, queueFilter, selectedSubId, t]);

  useEffect(() => {
    void loadQueue();
  }, [loadQueue]);

  // Load selected submission, active evaluation, review history, and reference_solution / rubric.
  useEffect(() => {
    if (!selectedSubId || !selectedAssessmentId) {
      setSelectedSub(null);
      setSelectedEval(null);
      setSelectedDescriptor(null);
      setItemGroupMembers([]);
      setSelectedMemberId('');
      setReviewHistory([]);
      setReferenceSolution(null);
      setRubric([]);
      return;
    }
    let active = true;
    async function loadSubmissionDetail() {
      setError(null);
      setNotice(null);
      try {
        const subRes = await submissionsApi.get(selectedSubId);
        if (!active) return;
        const sub = subRes.submission;
        setSelectedSub(sub);

        const evalId = sub.active_evaluation_id;
        const [evRes, revHistRes, itemRevRes] = await Promise.all([
          evalId ? submissionsApi.getEvaluation(evalId) : Promise.resolve(null),
          evalId ? assessmentsApi.listReviews(evalId).catch(() => ({ reviews: [] })) : Promise.resolve({ reviews: [] }),
          sub.assessment_item_id
            ? assessmentsApi
              .getItemRevision(selectedAssessmentId, sub.assessment_item_id)
              .catch(() => null)
            : Promise.resolve(null),
        ]);
        if (!active) return;

        const ev = evRes?.evaluation ?? null;
        setSelectedEval(ev);
        const itemRev = itemRevRes?.revision;
        const groupMeta = itemRev?.group_members ?? [];
        setItemGroupMembers(groupMeta);
        if (itemRev?.plugin_id && itemRev?.plugin_version) {
          problemsApi
            .getPluginUIDescriptor(itemRev.plugin_id, itemRev.plugin_version)
            .then((desc) => {
              if (active) setSelectedDescriptor(desc);
            })
            .catch(() => {
              if (active) setSelectedDescriptor(null);
            });
        } else {
          setSelectedDescriptor(null);
        }
        setReviewHistory(revHistRes.reviews ?? []);

        const memberEvals = ev?.member_evaluations ?? [];
        if (memberEvals.length > 0) {
          const awaitingMember =
            memberEvals.find((m) => m.status === 'AwaitingReview') ?? memberEvals[0];
          setSelectedMemberId(awaitingMember.member_id);
          const memberDef = groupMeta.find((gm) => gm.member_id === awaitingMember.member_id);
          const memberCfg = (memberDef?.problem_config ??
            memberDef?.public_problem_config ??
          {}) as Record<string, unknown>;
          setReferenceSolution(
            typeof memberCfg.reference_solution === 'string'
              ? memberCfg.reference_solution
              : null,
          );
          const parsedRubric = Array.isArray(memberCfg.rubric)
            ? (memberCfg.rubric as ShortAnswerRubricItem[])
            : [];
          setRubric(parsedRubric);
          const initScores: Record<string, { score: string; comment: string }> = {};
          for (const r of parsedRubric) {
            initScores[r.id] = { score: String(r.max_points), comment: '' };
          }
          setRubricScores(initScores);
          setKind(
            awaitingMember.status === 'AwaitingReview' ? 'initial_review' : 'score_override',
          );
          setNormalizedScoreText(
            awaitingMember.effective_normalized_score != null
              ? awaitingMember.effective_normalized_score.toFixed(4).replace(/\.?0+$/, '')
              : '1',
          );
        } else {
          setSelectedMemberId('');
          setKind(ev?.status === 'AwaitingReview' ? 'initial_review' : 'score_override');

          const cfg = (itemRevRes?.revision?.problem_config ??
            itemRevRes?.revision?.public_problem_config ??
          {}) as Record<string, unknown>;
          setReferenceSolution(
            typeof cfg.reference_solution === 'string' ? cfg.reference_solution : null,
          );
          const parsedRubric = Array.isArray(cfg.rubric)
            ? (cfg.rubric as ShortAnswerRubricItem[])
            : [];
          setRubric(parsedRubric);

          const initScores: Record<string, { score: string; comment: string }> = {};
          for (const r of parsedRubric) {
            initScores[r.id] = { score: String(r.max_points), comment: '' };
          }
          setRubricScores(initScores);
          setNormalizedScoreText(
            ev?.effective_normalized_score != null
              ? ev.effective_normalized_score.toFixed(4).replace(/\.?0+$/, '')
              : '1',
          );
        }
        setComment('');
        setInternalNote('');
        setWaiveLatePenalty(false);
      } catch (err) {
        if (!active) return;
        setError(err instanceof Error ? err.message : t('common.unknownError'));
      }
    }
    void loadSubmissionDetail();
    return () => {
      active = false;
    };
  }, [selectedSubId, selectedAssessmentId, t]);

  const isSelfSubmission = Boolean(user && selectedSub && user.id === selectedSub.user_id);
  const allowWaiveLate = canWaiveLatePenalty(user?.global_role, myRoles);
  const memberEvaluations = selectedEval?.member_evaluations ?? [];
  const isGroupSubmission = memberEvaluations.length > 0;
  const selectedMemberEval: MemberEvaluationView | null = useMemo(
    () =>
      isGroupSubmission
        ? (memberEvaluations.find((m) => m.member_id === selectedMemberId) ??
          memberEvaluations[0] ??
          null)
        : null,
    [isGroupSubmission, memberEvaluations, selectedMemberId],
  );
  const visibleReviewHistory = useMemo(
    () =>
      isGroupSubmission && selectedMemberEval
        ? reviewHistory.filter((r) => r.member_id === selectedMemberEval.member_id)
        : reviewHistory,
    [isGroupSubmission, selectedMemberEval, reviewHistory],
  );

  function handleSelectGroupMember(member: MemberEvaluationView) {
    setSelectedMemberId(member.member_id);
    setError(null);
    setNotice(null);
    const memberDef = itemGroupMembers.find((gm) => gm.member_id === member.member_id);
    const memberCfg = (memberDef?.problem_config ??
      memberDef?.public_problem_config ??
    {}) as Record<string, unknown>;
    setReferenceSolution(
      typeof memberCfg.reference_solution === 'string' ? memberCfg.reference_solution : null,
    );
    const parsedRubric = Array.isArray(memberCfg.rubric)
      ? (memberCfg.rubric as ShortAnswerRubricItem[])
      : [];
    setRubric(parsedRubric);
    const initScores: Record<string, { score: string; comment: string }> = {};
    for (const r of parsedRubric) {
      initScores[r.id] = { score: String(r.max_points), comment: '' };
    }
    setRubricScores(initScores);
    setKind(member.status === 'AwaitingReview' ? 'initial_review' : 'score_override');
    setNormalizedScoreText(
      member.effective_normalized_score != null
        ? member.effective_normalized_score.toFixed(4).replace(/\.?0+$/, '')
        : '1',
    );
    setComment('');
    setInternalNote('');
  }

  const builtScoreItems: ReviewScoreItem[] = useMemo(
    () =>
      rubric.map((r) => ({
        score_item_id: r.id,
        score: Number(rubricScores[r.id]?.score ?? ''),
        max_score: r.max_points,
        comment: rubricScores[r.id]?.comment || '',
      })),
    [rubric, rubricScores],
  );

  const parsedNormalizedScore = Number(normalizedScoreText);
  const rubricValidation = useMemo(
    () => validateRubricConsistency(rubric, builtScoreItems, parsedNormalizedScore),
    [rubric, builtScoreItems, parsedNormalizedScore],
  );

  function handleSyncNormalizedFromRubric() {
    if (rubricValidation.expectedNormalized !== null) {
      setNormalizedScoreText(
        rubricValidation.expectedNormalized.toFixed(6).replace(/\.?0+$/, ''),
      );
    }
  }

  async function handleSubmitReview() {
    if (!selectedEval || isSelfSubmission || !rubricValidation.valid || submitting) return;
    setSubmitting(true);
    setError(null);
    setNotice(null);
    try {
      await assessmentsApi.createReview(selectedEval.id, {
        member_id: isGroupSubmission && selectedMemberEval ? selectedMemberEval.member_id : undefined,
        expected_review_seq:
          isGroupSubmission && selectedMemberEval
            ? (selectedMemberEval.next_review_seq ?? 0)
            : undefined,
        kind,
        normalized_score: parsedNormalizedScore,
        score_item_scores: rubric.length > 0 ? builtScoreItems : undefined,
        comment,
        internal_note: internalNote,
        waive_late_penalty: allowWaiveLate ? waiveLatePenalty : false,
      });
      setNotice(t('review.reviewSubmitted'));
      const [evRes, revRes] = await Promise.all([
        submissionsApi.getEvaluation(selectedEval.id),
        assessmentsApi.listReviews(selectedEval.id),
      ]);
      setSelectedEval(evRes.evaluation);
      setReviewHistory(revRes.reviews ?? []);
      if (evRes.evaluation.member_evaluations && evRes.evaluation.member_evaluations.length > 0) {
        const updatedMember = evRes.evaluation.member_evaluations.find(
          (m) => m.member_id === selectedMemberId,
        );
        if (updatedMember) {
          setKind(updatedMember.status === 'AwaitingReview' ? 'initial_review' : 'score_override');
        }
      }
      await loadQueue();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
      {/* Top Filter Bar */}
      <div
        className="card card-pad"
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
          padding: '14px 18px',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
          <h1 style={{ margin: 0, fontSize: '18px', fontWeight: 700 }}>{t('review.title')}</h1>
          <select
            className="input"
            aria-label={t('review.selectAssessment')}
            style={{ width: 'auto', minWidth: '240px' }}
            value={selectedAssessmentId}
            onChange={(e) => {
              const id = e.target.value;
              setSelectedAssessmentId(id);
              const next = new URLSearchParams(searchParams);
              if (id) next.set('assessmentId', id);
              else next.delete('assessmentId');
              setSearchParams(next, { replace: true });
            }}
          >
            {assessments.length === 0 && <option value="">{t('review.noAssessments')}</option>}
            {assessments.map((a) => (
              <option key={a.id} value={a.id}>
                {a.title}
              </option>
            ))}
          </select>
        </div>

        <div style={{ display: 'flex', gap: '6px' }}>
          <button
            type="button"
            className={`btn btn-sm${queueFilter === 'AwaitingReview' ? ' btn-primary' : ''}`}
            onClick={() => setQueueFilter('AwaitingReview')}
          >
            {t('review.filterAwaiting')}
          </button>
          <button
            type="button"
            className={`btn btn-sm${queueFilter === 'all' ? ' btn-primary' : ''}`}
            onClick={() => setQueueFilter('all')}
          >
            {t('review.filterAll')}
          </button>
        </div>
      </div>

      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {/* 3-Column Equal-Height Review Workbench */}
      <div className="va-grid-3" data-testid="review-workbench-3col">
        {/* Column 1: Review Queue */}
        <section className="card va-pane-locked">
          <div className="card-head">
            <strong>{t('review.queueColTitle')}</strong>
            <span className="badge mono">{queue.length}</span>
          </div>
          <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
            {loadingQueue ? (
              <div>{t('common.loading')}</div>
            ) : queue.length === 0 ? (
              <div style={{ color: 'var(--text-soft)', fontSize: '13.5px' }}>
                {t('review.queueEmpty')}
              </div>
            ) : (
              queue.map((sub) => {
                const active = sub.id === selectedSubId;
                return (
                  <button
                    key={sub.id}
                    type="button"
                    onClick={() => setSelectedSubId(sub.id)}
                    style={{
                      textAlign: 'left',
                      padding: '10px 12px',
                      borderRadius: 'var(--radius-sm)',
                      border: `1px solid ${active ? 'var(--accent)' : 'var(--border)'}`,
                      background: active ? 'var(--accent-soft)' : 'var(--surface)',
                      cursor: 'pointer',
                      display: 'flex',
                      flexDirection: 'column',
                      gap: '4px',
                    }}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                      <span className="mono" title={sub.id} style={{ fontWeight: 600, fontSize: '13px' }}>
                        {shortId(sub.id)}
                      </span>
                      <span className="badge">{sub.effective_status}</span>
                    </div>
                    <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                      {formatDateTime(sub.created_at, locale)}
                    </div>
                    <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                      {sub.is_late && <span className="badge badge-warn">{t('submissions.lateBadge')}</span>}
                      {sub.has_review_record && (
                        <span className="badge badge-ok">{t('submissions.reviewedBadge')}</span>
                      )}
                      {user?.id === sub.user_id && (
                        <span className="badge badge-err">self</span>
                      )}
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </section>

        {/* Column 2: Student Answer, Attachments, Preflight Grade Report, Reference Solution */}
        <section className="card va-pane-locked">
          <div className="card-head">
            <strong>{t('review.answerColTitle')}</strong>
            {selectedSub && <span className="badge mono" title={selectedSub.id}>{shortId(selectedSub.id)}</span>}
          </div>
          <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            {!selectedSub ? (
              <div style={{ color: 'var(--text-soft)' }}>{t('review.selectSubmissionPrompt')}</div>
            ) : (
              <>
                {isGroupSubmission && selectedMemberEval && (
                  <div data-testid="review-group-member-tabs">
                    <div style={{ fontWeight: 700, fontSize: '13.5px', marginBottom: '6px' }}>
                      {t('groupReport.selectGroupMemberTitle')}
                    </div>
                    <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                      {memberEvaluations.map((m, idx) => {
                        const isActive = m.member_id === selectedMemberEval.member_id;
                        return (
                          <button
                            key={m.member_id}
                            type="button"
                            data-testid={`review-member-tab-${m.member_id}`}
                            className={`btn btn-sm${isActive ? ' btn-primary' : ''}`}
                            onClick={() => handleSelectGroupMember(m)}
                            style={{ display: 'flex', alignItems: 'center', gap: '6px' }}
                          >
                            <span>
                              #{idx + 1} {m.title}
                            </span>
                            <span className={verdictBadgeClass(m.verdict ?? null, m.status)}>
                              {m.status}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  </div>
                )}

                <div>
                  <div style={{ fontWeight: 700, fontSize: '13.5px', marginBottom: '6px' }}>
                    {t('review.studentAnswerTitle')}
                  </div>
                  {(() => {
                    const rawContent = selectedSub.answer_payload?.content;
                    const memberContent =
                      isGroupSubmission &&
                        selectedMemberEval &&
                        rawContent &&
                        typeof rawContent === 'object'
                        ? (rawContent as Record<string, unknown>)[selectedMemberEval.member_id]
                        : rawContent;
                    if (isGroupSubmission && memberContent === undefined) {
                      return (
                        <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                          {t('groupReport.memberUnanswered')}
                        </div>
                      );
                    }
                    if (
                      memberContent &&
                      typeof memberContent === 'object' &&
                      typeof (memberContent as Record<string, unknown>).text === 'string'
                    ) {
                      return (
                        <div
                          style={{
                            border: '1px solid var(--border)',
                            borderRadius: 'var(--radius-sm)',
                            padding: '10px 12px',
                          }}
                        >
                          <SafeMarkdown
                            content={(memberContent as Record<string, unknown>).text as string}
                          />
                        </div>
                      );
                    }
                    return (
                      <pre className="diff-log-box" style={{ padding: '10px', margin: 0 }}>
                        {JSON.stringify(memberContent ?? {}, null, 2)}
                      </pre>
                    );
                  })()}
                </div>

                {selectedSub.answer_payload?.attachments &&
                  selectedSub.answer_payload.attachments.length > 0 && (
                    <div>
                      <div style={{ fontWeight: 700, fontSize: '13.5px', marginBottom: '6px' }}>
                        {t('review.studentAttachmentsTitle')}
                      </div>
                      <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '13px' }}>
                        {selectedSub.answer_payload.attachments.map((att) => (
                          <li key={att.sha256}>
                            <span className="mono">{att.name}</span> ({formatBytes(att.size_bytes)})
                          </li>
                        ))}
                      </ul>
                    </div>
                  )}

                <div>
                  <div style={{ fontWeight: 700, fontSize: '13.5px', marginBottom: '6px' }}>
                    {t('review.referenceSolutionTitle')}
                  </div>
                  {referenceSolution ? (
                    <div
                      style={{
                        border: '1px solid var(--border)',
                        borderRadius: 'var(--radius-sm)',
                        padding: '10px 12px',
                        background: 'var(--surface-subtle)',
                      }}
                    >
                      <SafeMarkdown content={referenceSolution} />
                    </div>
                  ) : (
                    <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                      {t('review.noReferenceSolution')}
                    </div>
                  )}
                </div>

                {isGroupSubmission && selectedMemberEval && (
                  <div
                    data-testid="review-member-auto-reference"
                    style={{
                      border: '1px solid var(--border)',
                      borderRadius: 'var(--radius-sm)',
                      padding: '10px 12px',
                      display: 'flex',
                      flexDirection: 'column',
                      gap: '6px',
                    }}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                      <strong style={{ fontSize: '13.5px' }}>
                        {t('groupReport.memberAutoResultTitle')}
                      </strong>
                      <span className="mono" style={{ fontSize: '12.5px' }}>
                        {formatNormalizedScore(selectedMemberEval.effective_normalized_score ?? null)}{' '}
                        ({selectedMemberEval.points} pts)
                      </span>
                    </div>
                    {(selectedMemberEval.report?.summary || selectedMemberEval.summary) && (
                      <div style={{ fontSize: '13px', whiteSpace: 'pre-wrap' }}>
                        {selectedMemberEval.report?.summary || selectedMemberEval.summary}
                      </div>
                    )}
                    {selectedMemberEval.report?.score_items &&
                      selectedMemberEval.report.score_items.length > 0 && (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}>
                          {selectedMemberEval.report.score_items.map((si) => (
                            <span key={si.id} className="badge mono">
                              {si.label || si.id}: {si.score ?? '-'}/{si.max_score}
                            </span>
                          ))}
                        </div>
                      )}
                  </div>
                )}

                {selectedEval && (
                  <div>
                    <div style={{ fontWeight: 700, fontSize: '13.5px', marginBottom: '6px' }}>
                      {t('review.preflightReportTitle')}
                    </div>
                    <GradeReportWidget
                      evaluation={selectedEval}
                      submissionId={selectedSub.id}
                      descriptor={selectedDescriptor}
                      slotMode="review"
                    />
                  </div>
                )}
              </>
            )}
          </div>
        </section>

        {/* Column 3: Host-Owned Review Record Form */}
        <section className="card va-pane-locked">
          <div className="card-head">
            <strong>{t('review.formColTitle')}</strong>
            <span className="badge badge-accent">{t('review.hostOwnedBadge')}</span>
          </div>
          <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            {!selectedSub || !selectedEval ? (
              <div style={{ color: 'var(--text-soft)' }}>{t('review.selectSubmissionPrompt')}</div>
            ) : (
              <>
                {isGroupSubmission && selectedMemberEval && (
                  <div
                    className="alert"
                    data-testid="review-target-member-banner"
                    style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}
                  >
                    <span>
                      <strong>{t('groupReport.targetMemberLabel')}:</strong>{' '}
                      {selectedMemberEval.title}
                    </span>
                    <span className="badge mono">{selectedMemberEval.member_id}</span>
                  </div>
                )}

                {isSelfSubmission && (
                  <div className="alert alert-err" data-testid="self-review-blocked" role="alert">
                    {t('review.selfReviewBlocked')}
                  </div>
                )}

                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('review.kindLabel')}
                  </div>
                  <select
                    className="input"
                    value={kind}
                    disabled={isSelfSubmission}
                    onChange={(e) => setKind(e.target.value as ReviewKind)}
                  >
                    <option value="initial_review">{t('review.kindInitial')}</option>
                    <option value="score_override">{t('review.kindOverride')}</option>
                  </select>
                </label>

                {/* Rubric Item Scores */}
                {rubric.length > 0 && (
                  <div
                    style={{
                      border: '1px solid var(--border)',
                      borderRadius: 'var(--radius-sm)',
                      padding: '10px',
                      display: 'flex',
                      flexDirection: 'column',
                      gap: '10px',
                    }}
                  >
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        alignItems: 'center',
                      }}
                    >
                      <strong style={{ fontSize: '13.5px' }}>{t('review.rubricSectionTitle')}</strong>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={isSelfSubmission}
                        onClick={handleSyncNormalizedFromRubric}
                      >
                        {t('review.rubricSyncBtn')}
                      </button>
                    </div>

                    {rubric.map((r) => {
                      const entry = rubricScores[r.id] ?? { score: '', comment: '' };
                      const itemErr = rubricValidation.itemErrors[r.id];
                      return (
                        <div
                          key={r.id}
                          style={{
                            display: 'flex',
                            flexDirection: 'column',
                            gap: '4px',
                            paddingBottom: '8px',
                            borderBottom: '1px solid var(--border)',
                          }}
                        >
                          <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: '13px' }}>
                            <span>
                              <strong>{r.label}</strong> <code className="mono">({r.id})</code>
                            </span>
                            <span className="mono">max {r.max_points}</span>
                          </div>
                          <div style={{ display: 'flex', gap: '8px' }}>
                            <input
                              type="number"
                              step="0.5"
                              min="0"
                              max={r.max_points}
                              aria-label={`rubric-score-${r.id}`}
                              className="input mono"
                              style={{ width: '96px' }}
                              disabled={isSelfSubmission}
                              value={entry.score}
                              onChange={(e) =>
                                setRubricScores((prev) => ({
                                  ...prev,
                                  [r.id]: { ...entry, score: e.target.value },
                                }))
                              }
                            />
                            <input
                              className="input"
                              placeholder={t('review.rubricItemCommentPlaceholder')}
                              disabled={isSelfSubmission}
                              value={entry.comment}
                              onChange={(e) =>
                                setRubricScores((prev) => ({
                                  ...prev,
                                  [r.id]: { ...entry, comment: e.target.value },
                                }))
                              }
                            />
                          </div>
                          {itemErr && (
                            <div style={{ fontSize: '12px', color: 'var(--err)' }}>
                              {t('review.rubricItemOutOfRange')}
                            </div>
                          )}
                        </div>
                      );
                    })}

                    <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                      {t('review.rubricSumLabel')}:{' '}
                      <strong className="mono">
                        {rubricValidation.sum} / {rubricValidation.maxTotal}
                      </strong>
                      {rubricValidation.expectedNormalized !== null && (
                        <>
                          {' '}
                          · {t('review.rubricExpectedLabel')}:{' '}
                          <strong className="mono">
                            {rubricValidation.expectedNormalized.toFixed(4)}
                          </strong>
                        </>
                      )}
                    </div>

                    {rubricValidation.mismatch && (
                      <div className="alert alert-err" data-testid="rubric-mismatch-error" role="alert">
                        {t('review.rubricMismatchError')}
                      </div>
                    )}
                  </div>
                )}

                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('review.normalizedScoreLabel')} (0.0 – 1.0)
                  </div>
                  <input
                    type="number"
                    step="0.01"
                    min="0"
                    max="1"
                    data-testid="review-normalized-score-input"
                    className="input mono"
                    disabled={isSelfSubmission}
                    value={normalizedScoreText}
                    onChange={(e) => setNormalizedScoreText(e.target.value)}
                  />
                </label>

                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('review.commentLabel')}
                  </div>
                  <textarea
                    className="input"
                    rows={3}
                    disabled={isSelfSubmission}
                    placeholder={t('review.commentPlaceholder')}
                    value={comment}
                    onChange={(e) => setComment(e.target.value)}
                  />
                </label>

                <label>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      fontSize: '12.5px',
                      fontWeight: 600,
                      marginBottom: '4px',
                    }}
                  >
                    <span>{t('review.internalNoteLabel')}</span>
                    <span className="badge badge-warn">{t('review.internalNoteBadge')}</span>
                  </div>
                  <textarea
                    className="input"
                    rows={2}
                    disabled={isSelfSubmission}
                    placeholder={t('review.internalNotePlaceholder')}
                    value={internalNote}
                    onChange={(e) => setInternalNote(e.target.value)}
                  />
                </label>

                {/* Manager / Admin ONLY: waive_late_penalty */}
                {allowWaiveLate && (
                  <label
                    data-testid="waive-late-penalty-control"
                    style={{
                      display: 'flex',
                      alignItems: 'flex-start',
                      gap: '8px',
                      padding: '8px 10px',
                      border: '1px solid var(--border)',
                      borderRadius: 'var(--radius-sm)',
                      fontSize: '13px',
                    }}
                  >
                    <input
                      type="checkbox"
                      disabled={isSelfSubmission}
                      checked={waiveLatePenalty}
                      onChange={(e) => setWaiveLatePenalty(e.target.checked)}
                    />
                    <div>
                      <div style={{ fontWeight: 600 }}>{t('review.waiveLatePenaltyLabel')}</div>
                      <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                        {t('review.waiveLatePenaltyHint')}
                      </div>
                    </div>
                  </label>
                )}

                {/* Review History */}
                <div style={{ borderTop: '1px solid var(--border)', paddingTop: '10px' }}>
                  <div style={{ fontWeight: 700, fontSize: '13px', marginBottom: '6px' }}>
                    {t('review.historyTitle')} ({visibleReviewHistory.length})
                  </div>
                  {visibleReviewHistory.length === 0 ? (
                    <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                      {t('review.historyEmpty')}
                    </div>
                  ) : (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                      {visibleReviewHistory.map((rec) => (
                        <div
                          key={rec.id}
                          style={{
                            fontSize: '12.5px',
                            padding: '8px',
                            border: '1px solid var(--border)',
                            borderRadius: 'var(--radius-sm)',
                          }}
                        >
                          <div style={{ display: 'flex', justifyContent: 'space-between' }}>
                            <strong className="mono">
                              #{rec.review_seq} · {rec.kind}
                            </strong>
                            <span className="mono">{formatNormalizedScore(rec.normalized_score)}</span>
                          </div>
                          {rec.comment && <div>{rec.comment}</div>}
                          {rec.internal_note && (
                            <div style={{ color: 'var(--text-soft)' }}>
                              [internal] {rec.internal_note}
                            </div>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </>
            )}
          </div>
          <div className="va-pane-footer">
            <button
              type="button"
              className="btn btn-primary"
              data-testid="submit-review-btn"
              style={{ width: '100%' }}
              disabled={
                !selectedSub ||
                !selectedEval ||
                isSelfSubmission ||
                !rubricValidation.valid ||
                submitting
              }
              onClick={() => void handleSubmitReview()}
            >
              {submitting ? t('review.submittingReview') : t('review.submitReview')}
            </button>
          </div>
        </section>
      </div>
    </div>
  );
}
