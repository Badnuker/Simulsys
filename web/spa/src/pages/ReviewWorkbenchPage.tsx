import { useCallback, useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { submissionsApi } from '../api/submissions';
import { problemsApi } from '../api/problems';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { assessmentImageSource, ProblemImageSource } from '../contexts/ProblemImages';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import type {
  AssessmentItem,
  AssessmentRole,
  AssessmentSummary,
  EvaluationView,
  GroupRevisionMemberPublicView,
  MemberEvaluationView,
  PluginUIDescriptor,
  ReviewKind,
  ReviewRecord,
  SubmissionView,
} from '../types/api';
import { formatBytes, formatDateTime, formatNormalizedScore, shortId, verdictBadgeClass } from '../utils/format';
import { canWaiveLatePenalty, reviewScore, startReviewScore } from '../utils/reviewValidation';
import type { SubjectiveDraft } from '../utils/subjectiveAuthoring';
import { ReviewScoreFields } from '../components/widgets/ReviewScoreFields';
import { checkSubjectiveAnswer } from '../utils/subjectiveAnswer';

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
  const [answerConfig, setAnswerConfig] = useState<SubjectiveDraft>();
  const grading = answerConfig?.manual_grading;
  const referenceAnswer = grading?.reference_answer_md;
  const [items, setItems] = useState<AssessmentItem[]>([]);
  const [kind, setKind] = useState<ReviewKind>('initial_review');
  const [scoreDraft, setScoreDraft] = useState(() => startReviewScore());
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
      setItems(detailRes.items);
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

  function selectGrading(config: SubjectiveDraft | undefined, score?: number | null) {
    const rules = config?.manual_grading;
    setAnswerConfig(config);
    setScoreDraft(startReviewScore(rules, score));
  }

  // The Assessment Item supplies the frozen revision, including private grading rules.
  useEffect(() => {
    if (!selectedSubId || !selectedAssessmentId) {
      setSelectedSub(null);
      setSelectedEval(null);
      setSelectedDescriptor(null);
      setItemGroupMembers([]);
      setSelectedMemberId('');
      setReviewHistory([]);
      setAnswerConfig(undefined);
      return;
    }
    let active = true;
    async function loadSubmissionDetail() {
      setSelectedEval(null);
      setAnswerConfig(undefined);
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
            ? assessmentsApi.getItemRevision(selectedAssessmentId, sub.assessment_item_id, 'review')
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
          selectGrading(memberDef?.problem_config, awaitingMember.effective_normalized_score);
          setKind(
            awaitingMember.status === 'AwaitingReview' ? 'initial_review' : 'score_override',
          );
        } else {
          setSelectedMemberId('');
          setKind(ev?.status === 'AwaitingReview' ? 'initial_review' : 'score_override');

          selectGrading(itemRev?.problem_config, ev?.effective_normalized_score);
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
  const reviewImages = selectedSub?.assessment_item_id
    ? assessmentImageSource(selectedAssessmentId, selectedSub.assessment_item_id, selectedMemberEval?.member_id)
    : undefined;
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
    selectGrading(memberDef?.problem_config, member.effective_normalized_score);
    setKind(member.status === 'AwaitingReview' ? 'initial_review' : 'score_override');
    setComment('');
    setInternalNote('');
  }

  const points = selectedMemberEval?.points ?? items.find(item => item.id === selectedSub?.assessment_item_id)?.max_points;
  const result = useMemo(() => reviewScore(grading, kind, scoreDraft), [grading, kind, scoreDraft]);

  async function handleSubmitReview() {
    if (!selectedEval || isSelfSubmission || !result.payload || submitting) return;
    setSubmitting(true);
    setError(null);
    setNotice(null);
    try {
      await assessmentsApi.createReview(selectedMemberEval?.evaluation_id ?? selectedEval.id, {
        member_id: isGroupSubmission && selectedMemberEval ? selectedMemberEval.member_id : undefined,
        expected_review_seq:
          isGroupSubmission && selectedMemberEval
            ? (selectedMemberEval.next_review_seq ?? 0)
            : undefined,
        kind,
        ...result.payload,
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
      const reviewed = evRes.evaluation.member_evaluations?.find(m => m.member_id === selectedMemberId) ?? evRes.evaluation;
      setKind(reviewed.status === 'AwaitingReview' ? 'initial_review' : 'score_override');
      setScoreDraft(startReviewScore(grading, reviewed.effective_normalized_score));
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
                    if (!isGroupSubmission && answerConfig?.answer_mode === 'file') {
                      const check = checkSubjectiveAnswer(answerConfig, '', !!selectedSub.answer_payload?.attachments?.length);
                      return <span>{t('answerFiles.file')} · {t(`groupSolving.${check.state}`)}{check.issue && ` · ${t(check.issue)}`}</span>;
                    }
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
                      (answerConfig?.answer_mode === 'mixed' || typeof (memberContent as Record<string, unknown>).text === 'string')
                    ) {
                      const text = (memberContent as { text?: string }).text ?? '';
                      const check = checkSubjectiveAnswer(answerConfig, text, !!selectedSub.answer_payload?.attachments?.length);
                      return (
                        <div
                          style={{
                            border: '1px solid var(--border)',
                            borderRadius: 'var(--radius-sm)',
                            padding: '10px 12px',
                          }}
                        >
                          {answerConfig?.answer_mode && <>
                            {answerConfig.answer_instructions_md && <SafeMarkdown content={answerConfig.answer_instructions_md} problemImages={reviewImages} />}
                            <p>{t(`groupSolving.${check.state}`)} · {t('widgets.wordCount')}: {check.words}
                              {check.issue && <strong> · {t(check.issue)}</strong>}
                              {check.fileIssue && <strong> · {t(check.fileIssue)}</strong>}
                            </p>
                          </>}
                          <SafeMarkdown content={text} />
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
                          <li key={att.reference_id ?? att.sha256}>
                            <a className="mono" download={att.name}
                              href={submissionsApi.getArtifactDownloadUrl(selectedSub.id, att.sha256)}>{att.name}</a> ({formatBytes(att.size_bytes)})
                          </li>
                        ))}
                      </ul>
                    </div>
                  )}

                <div>
                  <div style={{ fontWeight: 700, fontSize: '13.5px', marginBottom: '6px' }}>
                    {t('review.referenceSolutionTitle')}
                  </div>
                  {referenceAnswer ? (
                    <div
                      style={{
                        border: '1px solid var(--border)',
                        borderRadius: 'var(--radius-sm)',
                        padding: '10px 12px',
                        background: 'var(--surface-subtle)',
                      }}
                    >
                      <SafeMarkdown content={referenceAnswer} problemImages={reviewImages} />
                    </div>
                  ) : (
                    <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                      {t('review.noReferenceSolution')}
                    </div>
                  )}
                </div>

                {grading?.grading_notes_md && <section>
                  <strong>{t('authoring.subjective.gradingNotes')}</strong>
                  <SafeMarkdown content={grading.grading_notes_md} problemImages={reviewImages} />
                </section>}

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

                <strong>{t(kind === 'initial_review' ? 'review.kindInitial' : 'review.kindOverride')}</strong>
                <ProblemImageSource.Provider value={reviewImages}>
                  <ReviewScoreFields grading={grading} kind={kind} points={points} disabled={isSelfSubmission}
                    draft={scoreDraft} onChange={setScoreDraft} result={result} />
                </ProblemImageSource.Provider>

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
                          {rec.score_item_scores?.map(line => <div key={line.score_item_id}>
                            {grading?.rubric?.find(item => item.id === line.score_item_id)?.label ?? line.score_item_id}: {line.score} / {line.max_score} {line.comment}
                          </div>)}
                          {rec.comment && <div>{rec.comment}</div>}
                          {rec.internal_note && (
                            <div style={{ color: 'var(--text-soft)' }}>
                              {t('review.internalNoteLabel')}: {rec.internal_note}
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
                !result.payload ||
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
