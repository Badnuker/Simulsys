import { useCallback, useEffect, useMemo, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { problemsApi } from '../api/problems';
import { submissionsApi } from '../api/submissions';
import { AnswerInputSlot } from '../components/plugin/AnswerInputSlot';
import { extractAllowedLanguages } from '../components/widgets/AnswerInputRenderer';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { ProblemGroupSolver } from '../components/widgets/ProblemGroupSolver';
import { hasInlineFillBlanks } from '../components/widgets/FillBlankInlineStem';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { useAuth } from '../contexts/AuthContext';
import { useCountdown } from '../contexts/CountdownContext';
import { useLocale } from '../contexts/LocaleContext';
import { useEvaluationLiveStream } from '../hooks/useEvaluationLiveStream';
import type {
  AnswerAttachment,
  AssessmentAttempt,
  AssessmentItem,
  AssessmentItemScore,
  AssessmentMember,
  AssessmentRole,
  AssessmentSummary,
  EvaluationView,
  PluginUIDescriptor,
  ProblemRevisionPublic,
  ProblemSummary,
  RejudgeBatchView,
  SubmissionView,
} from '../types/api';
import {
  formatDateTime,
  formatNormalizedScore,
  shortId,
  verdictBadgeClass,
} from '../utils/format';
import {
  validateAgainstJsonSchema,
  type SchemaValidationError,
} from '../utils/jsonSchemaValidator';
import {
  buildAssessmentDraftKey,
  clearLocalAnswerDraft,
  loadLocalAnswerDraft,
  saveLocalAnswerDraft,
} from '../utils/objectiveDraftStorage';
import { computeObjectiveAnswerProgress, hasNonEmptyAnswerContent, isObjectivePublicConfig } from '../utils/objectiveProgress';
import {
  buildAssessmentGroupDraftKey,
  buildGroupSubmissionContent,
  clearGroupDraftState,
  descriptorKey,
  loadGroupDraftState,
  mergePreservedGroupAnswers,
  saveGroupDraftState,
} from '../utils/groupSolving';

type DetailTab = 'solve' | 'manage' | 'members' | 'gradebook';
type SolveSubPage = 'solve' | 'report' | 'submissions';

function buildInitialAnswer(
  descriptor: PluginUIDescriptor | null,
  publicConfig: Record<string, unknown> | undefined,
): Record<string, unknown> {
  const widget = descriptor?.ui_schema?.answer_input?.widget;
  if (widget === 'code_editor') {
    const langField = descriptor?.ui_schema?.answer_input?.language_field || 'language';
    const codeField = descriptor?.ui_schema?.answer_input?.code_field || 'source_code';
    const allowed = extractAllowedLanguages(descriptor?.ui_schema, publicConfig);
    return { [langField]: allowed[0] || '', [codeField]: '' };
  }
  if (widget === 'markdown_editor') {
    return { text: '' };
  }
  return {};
}

export function AssessmentDetailPage() {
  const { assessmentId = '' } = useParams();
  const { user } = useAuth();
  const { locale, t } = useLocale();
  const {
    expired: countdownExpired,
    setActiveCountdown,
    clearCountdown,
  } = useCountdown();

  const [assessment, setAssessment] = useState<AssessmentSummary | null>(null);
  const [items, setItems] = useState<AssessmentItem[]>([]);
  const [myRoles, setMyRoles] = useState<AssessmentRole[]>([]);
  const [myAttempt, setMyAttempt] = useState<AssessmentAttempt | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [tab, setTab] = useState<DetailTab>('solve');

  // Solve state
  const [selectedItemId, setSelectedItemId] = useState<string>('');
  const [solveSubPage, setSolveSubPage] = useState<SolveSubPage>('solve');
  const [itemRevision, setItemRevision] = useState<ProblemRevisionPublic | null>(null);
  const [attemptRequiredForItem, setAttemptRequiredForItem] = useState(false);
  const [descriptor, setDescriptor] = useState<PluginUIDescriptor | null>(null);
  const [memberDescriptors, setMemberDescriptors] = useState<Record<string, PluginUIDescriptor | null>>({});
  const [groupAnswers, setGroupAnswers] = useState<Record<string, Record<string, unknown>>>({});
  const [flaggedMembers, setFlaggedMembers] = useState<string[]>([]);
  const [groupDraftSaved, setGroupDraftSaved] = useState(false);
  const [answerContent, setAnswerContent] = useState<Record<string, unknown>>({});
  const [attachments, setAttachments] = useState<AnswerAttachment[]>([]);
  const [validationErrors, setValidationErrors] = useState<SchemaValidationError[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [activeSubId, setActiveSubId] = useState<string | null>(null);
  const [activeEvalId, setActiveEvalId] = useState<string | null>(null);
  const [initialEval, setInitialEval] = useState<EvaluationView | null>(null);
  const [itemSubmissions, setItemSubmissions] = useState<SubmissionView[]>([]);
  // Manager state
  const [availableProblems, setAvailableProblems] = useState<ProblemSummary[]>([]);
  const [newItemProblemId, setNewItemProblemId] = useState('');
  const [newItemMaxPoints, setNewItemMaxPoints] = useState('100');
  const [newItemOrdinal, setNewItemOrdinal] = useState('');
  const [newItemOverrides, setNewItemOverrides] = useState('{}');
  const [newItemShuffleItemsOverride, setNewItemShuffleItemsOverride] = useState<'inherit' | 'on' | 'off'>('inherit');
  const [newItemShuffleOptionsOverride, setNewItemShuffleOptionsOverride] = useState<'inherit' | 'on' | 'off'>('inherit');
  const [editShuffleItems, setEditShuffleItems] = useState(false);
  const [editShuffleOptions, setEditShuffleOptions] = useState(false);
  const [savingShuffle, setSavingShuffle] = useState(false);
  const [members, setMembers] = useState<AssessmentMember[]>([]);
  const [grantUserId, setGrantUserId] = useState('');
  const [grantRole, setGrantRole] = useState<AssessmentRole>('participant');
  const [scores, setScores] = useState<AssessmentItemScore[]>([]);
  const [submissions, setSubmissions] = useState<SubmissionView[]>([]);
  const [forceOverride, setForceOverride] = useState(false);
  const [rejudgeReason, setRejudgeReason] = useState('');
  const [lastBatch, setLastBatch] = useState<RejudgeBatchView | null>(null);

  const isManager = user?.global_role === 'admin' || myRoles.includes('manager');
  const isGrader = isManager || myRoles.includes('grader');

  const loadAssessment = useCallback(async () => {
    if (!assessmentId) return;
    setLoading(true);
    setError(null);
    try {
      const res = await assessmentsApi.get(assessmentId);
      setAssessment(res.assessment);
      setEditShuffleItems(Boolean(res.assessment.shuffle_items));
      setEditShuffleOptions(Boolean(res.assessment.shuffle_options));
      setItems(res.items ?? []);
      setMyRoles(res.my_roles ?? []);
      setMyAttempt(res.my_attempt ?? null);
      if ((res.items ?? []).length > 0 && !selectedItemId) {
        setSelectedItemId(res.items[0].id);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [assessmentId, selectedItemId, t]);

  useEffect(() => {
    void loadAssessment();
  }, [loadAssessment]);

  // Synchronize topbar monochrome countdown clock with the student's active attempt.
  useEffect(() => {
    if (myAttempt && assessment) {
      setActiveCountdown({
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
  }, [myAttempt, assessment, setActiveCountdown, clearCountdown]);

  // Load selected item's pinned revision + plugin UI descriptor.
  useEffect(() => {
    if (!assessmentId || !selectedItemId) {
      setItemRevision(null);
      setDescriptor(null);
      setAttemptRequiredForItem(false);
      return;
    }
    let active = true;
    async function loadItem() {
      try {
        setAttemptRequiredForItem(false);
        const revRes = await assessmentsApi.getItemRevision(assessmentId, selectedItemId);
        if (!active) return;
        const rev = revRes.revision;
        setItemRevision(rev);
        const isGroup = rev.problem_kind === 'group' && Array.isArray(rev.group_members);
        const subsRes = await submissionsApi
          .list({ assessment_id: assessmentId, limit: 50 })
          .catch(() => ({ submissions: [] }));
        if (!active) return;
        const filteredSubs = (subsRes.submissions ?? []).filter(
          (s) => s.assessment_item_id === selectedItemId,
        );
        setItemSubmissions(filteredSubs);

        if (isGroup && rev.group_members) {
          const uniquePairs = new Map<string, { pluginId: string; pluginVersion: string }>();
          for (const m of rev.group_members) {
            uniquePairs.set(descriptorKey(m.plugin_id, m.plugin_version), {
              pluginId: m.plugin_id,
              pluginVersion: m.plugin_version,
            });
          }
          const descEntries = await Promise.all(
            Array.from(uniquePairs.entries()).map(async ([k, pair]) => {
              const d = await problemsApi
                .getPluginUIDescriptor(pair.pluginId, pair.pluginVersion)
                .catch(() => null);
              return [k, d] as const;
            }),
          );
          if (!active) return;
          const descMap: Record<string, PluginUIDescriptor | null> = {};
          for (const [k, d] of descEntries) {
            descMap[k] = d;
          }
          setDescriptor(null);
          setMemberDescriptors(descMap);
          const groupDraftKey = buildAssessmentGroupDraftKey(assessmentId, selectedItemId, rev.id);
          const localDraft = loadGroupDraftState(groupDraftKey);
          const latestSubContent = filteredSubs[0]?.answer_payload?.content as
            | Record<string, unknown>
            | undefined;
          const merged = mergePreservedGroupAnswers(
            rev.group_members,
            localDraft,
            latestSubContent,
            descMap,
          );
          setGroupAnswers(merged.answers);
          setFlaggedMembers(merged.flagged);
          setGroupDraftSaved(Boolean(localDraft));
          setAnswerContent({});
          setAttachments([]);
          setValidationErrors([]);
          setSolveSubPage('solve');
          return;
        }

        const desc = await problemsApi
          .getPluginUIDescriptor(rev.plugin_id, rev.plugin_version)
          .catch(() => null);
        if (!active) return;
        setDescriptor(desc);
        setMemberDescriptors({});
        setGroupAnswers({});
        setFlaggedMembers([]);
        setGroupDraftSaved(false);
        const pubCfg = (rev.public_problem_config ?? rev.problem_config) as
          | Record<string, unknown>
          | undefined;
        const draftKey = buildAssessmentDraftKey(assessmentId, selectedItemId, rev.id);
        const restored = isObjectivePublicConfig(pubCfg) ? loadLocalAnswerDraft(draftKey) : null;
        setAnswerContent(restored ?? buildInitialAnswer(desc, pubCfg));
        setAttachments([]);
        setValidationErrors([]);
        setSolveSubPage('solve');
      } catch (err) {
        if (!active) return;
        if (err instanceof ApiError && err.code === 'ATTEMPT_REQUIRED') {
          setItemRevision(null);
          setDescriptor(null);
          setAttemptRequiredForItem(true);
          setError(null);
          return;
        }
        setError(err instanceof Error ? err.message : t('common.unknownError'));
      }
    }
    void loadItem();
    return () => {
      active = false;
    };
  }, [assessmentId, selectedItemId, myAttempt?.id, t]);

  // Load manager datasets when switching to manager tabs.
  useEffect(() => {
    if (!assessmentId || !isManager) return;
    if (tab === 'manage') {
      void problemsApi.list().then((r) => {
        const list = (r.problems ?? []).filter((p) => p.latest_revision_id);
        setAvailableProblems(list);
        if (list.length > 0 && !newItemProblemId) {
          setNewItemProblemId(list[0].id);
        }
      });
    } else if (tab === 'members') {
      void assessmentsApi.listMembers(assessmentId).then((r) => setMembers(r.members ?? []));
    } else if (tab === 'gradebook') {
      void Promise.all([
        assessmentsApi.getGradebook(assessmentId),
        assessmentsApi.listSubmissions(assessmentId),
      ]).then(([gb, subs]) => {
        setScores(gb.scores ?? []);
        setSubmissions(subs.submissions ?? []);
      });
    }
  }, [assessmentId, isManager, tab, newItemProblemId]);

  const { evaluation: liveEval, refresh: refreshEval } = useEvaluationLiveStream({
    evaluationId: activeEvalId,
    initialEvaluation: initialEval,
  });

  const isClosed = Boolean(assessment?.closed_at);
  const isReadOnly = isClosed || (Boolean(myAttempt) && countdownExpired);

  const publicConfig = useMemo(
    () =>
      ((itemRevision?.public_problem_config ?? itemRevision?.problem_config ?? {}) as Record<
        string,
        unknown
      >),
    [itemRevision],
  );

  async function handleStartAttempt() {
    if (!assessmentId) return;
    setError(null);
    setNotice(null);
    try {
      const res = await assessmentsApi.startAttempt(assessmentId);
      setMyAttempt(res.attempt);
      setNotice(
        `${t('assessments.attemptStarted')}: ${formatDateTime(res.attempt.effective_deadline, locale)}`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleSubmit() {
    if (!assessmentId || !selectedItemId || isReadOnly || submitting) return;
    setError(null);
    const isGroupItem = itemRevision?.problem_kind === 'group';
    if (isGroupItem && itemRevision) {
      setSubmitting(true);
      try {
        const content = buildGroupSubmissionContent(
          itemRevision.group_members ?? [],
          groupAnswers,
          memberDescriptors,
        );
        const res = await assessmentsApi.createSubmission(
          assessmentId,
          selectedItemId,
          {
            schema_version: '1',
            content,
            attachments,
          },
          myAttempt?.id,
        );
        clearGroupDraftState(buildAssessmentGroupDraftKey(assessmentId, selectedItemId, itemRevision.id));
        setGroupDraftSaved(false);
        setActiveSubId(res.submission.id);
        setActiveEvalId(res.evaluation.id);
        setInitialEval(res.evaluation);
        setSolveSubPage('report');
        submissionsApi
          .list({ assessment_id: assessmentId, limit: 50 })
          .then((r) =>
            setItemSubmissions(
              (r.submissions ?? []).filter((s) => s.assessment_item_id === selectedItemId),
            ),
          )
          .catch(() => undefined);
      } catch (err) {
        setError(err instanceof Error ? err.message : t('common.unknownError'));
      } finally {
        setSubmitting(false);
      }
      return;
    }
    const schemaErrors = validateAgainstJsonSchema(
      descriptor?.answer_payload_schema,
      answerContent,
    );
    if (schemaErrors.length > 0) {
      setValidationErrors(schemaErrors);
      return;
    }
    setValidationErrors([]);
    setSubmitting(true);
    try {
      const res = await assessmentsApi.createSubmission(
        assessmentId,
        selectedItemId,
        {
          schema_version: '1',
          content: answerContent,
          attachments,
        },
        myAttempt?.id,
      );
      if (itemRevision && isObjectivePublicConfig(publicConfig)) {
        clearLocalAnswerDraft(buildAssessmentDraftKey(assessmentId, selectedItemId, itemRevision.id));
      }
      setActiveSubId(res.submission.id);
      setActiveEvalId(res.evaluation.id);
      setInitialEval(res.evaluation);
      setSolveSubPage('report');
      submissionsApi
        .list({ assessment_id: assessmentId, limit: 50 })
        .then((r) =>
          setItemSubmissions(
            (r.submissions ?? []).filter((s) => s.assessment_item_id === selectedItemId),
          ),
        )
        .catch(() => undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleCloseAssessment() {
    if (!assessmentId) return;
    setError(null);
    try {
      await assessmentsApi.close(assessmentId);
      await loadAssessment();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleSaveShufflePolicy() {
    if (!assessmentId || savingShuffle) return;
    setSavingShuffle(true);
    setError(null);
    setNotice(null);
    try {
      const res = await assessmentsApi.update(assessmentId, {
        shuffle_items: editShuffleItems,
        shuffle_options: editShuffleOptions,
      });
      setAssessment(res.assessment);
      setNotice(t('assessments.shufflePolicySaved'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSavingShuffle(false);
    }
  }

  async function handleUpdateItemShuffleOverride(
    item: AssessmentItem,
    field: 'shuffle_items' | 'shuffle_options',
    value: 'inherit' | 'on' | 'off',
  ) {
    if (!assessmentId) return;
    setError(null);
    try {
      const nextOverrides: Record<string, unknown> = { ...(item.policy_overrides ?? {}) };
      if (value === 'inherit') {
        delete nextOverrides[field];
      } else {
        nextOverrides[field] = value === 'on';
      }
      const res = await assessmentsApi.updateItem(assessmentId, item.id, {
        policy_overrides: nextOverrides,
      });
      setItems((prev) => prev.map((it) => (it.id === item.id ? res.item : it)));
      setNotice(t('assessments.shufflePolicySaved'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleAddItem() {
    if (!assessmentId || !newItemProblemId) return;
    setError(null);
    try {
      const overrides = newItemOverrides.trim()
        ? (JSON.parse(newItemOverrides) as Record<string, unknown>)
        : {};
      if (newItemShuffleItemsOverride !== 'inherit') {
        overrides.shuffle_items = newItemShuffleItemsOverride === 'on';
      }
      if (newItemShuffleOptionsOverride !== 'inherit') {
        overrides.shuffle_options = newItemShuffleOptionsOverride === 'on';
      }
      await assessmentsApi.addItem(assessmentId, {
        problem_id: newItemProblemId,
        max_points: Number(newItemMaxPoints) || 100,
        ordinal: newItemOrdinal.trim() ? Number(newItemOrdinal) : 0,
        policy_overrides: overrides,
      });
      await loadAssessment();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleGrantMember() {
    if (!assessmentId || !grantUserId.trim()) return;
    setError(null);
    try {
      await assessmentsApi.grantMember(assessmentId, grantUserId.trim(), grantRole);
      setGrantUserId('');
      const res = await assessmentsApi.listMembers(assessmentId);
      setMembers(res.members ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleRevokeMember(userId: string, role: AssessmentRole) {
    if (!assessmentId) return;
    setError(null);
    try {
      await assessmentsApi.revokeMember(assessmentId, userId, role);
      const res = await assessmentsApi.listMembers(assessmentId);
      setMembers(res.members ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleRebuildGradebook() {
    if (!assessmentId) return;
    setError(null);
    setNotice(null);
    try {
      await assessmentsApi.rebuildGradebook(assessmentId);
      const gb = await assessmentsApi.getGradebook(assessmentId);
      setScores(gb.scores ?? []);
      setNotice(t('assessments.gradebookRebuilt'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleBatchRejudge() {
    if (!assessmentId) return;
    if (forceOverride && !rejudgeReason.trim()) {
      setError(t('assessments.rejudgeReasonRequired'));
      return;
    }
    setError(null);
    setNotice(null);
    try {
      const res = await assessmentsApi.createRejudgeBatch({
        assessment_id: assessmentId,
        force_override_reviewed: forceOverride,
        reason: rejudgeReason.trim() || undefined,
      });
      setLastBatch(res.batch);
      setNotice(`${t('assessments.batchRejudgeCreated')} (${shortId(res.batch.id)})`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleSingleRejudge(submissionId: string) {
    if (forceOverride && !rejudgeReason.trim()) {
      setError(t('assessments.rejudgeReasonRequired'));
      return;
    }
    setError(null);
    setNotice(null);
    try {
      await assessmentsApi.rejudgeSubmission(submissionId, {
        force_override_reviewed: forceOverride,
        reason: rejudgeReason.trim() || undefined,
      });
      setNotice(t('assessments.singleRejudgeCreated'));
      const subs = await assessmentsApi.listSubmissions(assessmentId);
      setSubmissions(subs.submissions ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  if (loading) {
    return <div className="card card-pad">{t('common.loading')}</div>;
  }

  if (!assessment) {
    return <div className="alert alert-err">{error || t('common.unknownError')}</div>;
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
      {/* Header & Tabs */}
      <div
        className="card card-pad"
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
        }}
      >
        <div>
          <h1 style={{ margin: 0, fontSize: '20px', fontWeight: 700 }}>{assessment.title}</h1>
          <div style={{ fontSize: '13px', color: 'var(--text-soft)', marginTop: '4px' }}>
            {formatDateTime(assessment.starts_at, locale)} — {formatDateTime(assessment.ends_at, locale)}
          </div>
        </div>

        <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
          {user?.global_role === 'student' && !myAttempt && !isClosed && (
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
          {isManager && !isClosed && (
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void handleCloseAssessment()}
            >
              {t('assessments.closeAssessment')}
            </button>
          )}
        </div>
      </div>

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

      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {/* Role Tabs */}
      <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
        <button
          type="button"
          className={`btn btn-sm${tab === 'solve' ? ' btn-primary' : ''}`}
          onClick={() => setTab('solve')}
        >
          {t('assessments.tabSolve')}
        </button>
        {isManager && (
          <>
            <button
              type="button"
              className={`btn btn-sm${tab === 'manage' ? ' btn-primary' : ''}`}
              onClick={() => setTab('manage')}
            >
              {t('assessments.tabManage')}
            </button>
            <button
              type="button"
              className={`btn btn-sm${tab === 'members' ? ' btn-primary' : ''}`}
              onClick={() => setTab('members')}
            >
              {t('assessments.tabMembers')}
            </button>
            <button
              type="button"
              className={`btn btn-sm${tab === 'gradebook' ? ' btn-primary' : ''}`}
              onClick={() => setTab('gradebook')}
            >
              {t('assessments.tabGradebook')}
            </button>
          </>
        )}
      </div>

      {/* Tab 1: Solve */}
      {tab === 'solve' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          {items.length === 0 ? (
            <div className="card card-pad" style={{ color: 'var(--text-soft)' }}>
              {t('assessments.itemsEmpty')}
            </div>
          ) : (
            <>
              <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                {items.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    className={`btn btn-sm${selectedItemId === item.id ? ' btn-primary' : ''}`}
                    onClick={() => setSelectedItemId(item.id)}
                  >
                    #{item.ordinal} ({item.max_points} pts)
                  </button>
                ))}
              </div>

              {attemptRequiredForItem && !itemRevision && (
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
                  {user?.global_role === 'student' && !myAttempt && !isClosed && (
                    <button
                      type="button"
                      className="btn btn-sm btn-primary"
                      onClick={() => void handleStartAttempt()}
                    >
                      {t('assessments.startAttempt')}
                    </button>
                  )}
                </div>
              )}

              {itemRevision && (() => {
                const workspaceLayout =
                  descriptor?.ui_schema?.answer_input?.workspace_layout ?? 'split';
                const objectiveProgress = computeObjectiveAnswerProgress(publicConfig, answerContent);
                const draftSaved =
                  isObjectivePublicConfig(publicConfig) && hasNonEmptyAnswerContent(answerContent);
                const handleAnswerChange = (next: Record<string, unknown>) => {
                  setAnswerContent(next);
                  if (isObjectivePublicConfig(publicConfig)) {
                    saveLocalAnswerDraft(
                      buildAssessmentDraftKey(assessmentId, selectedItemId, itemRevision.id),
                      next,
                    );
                  }
                };
                return (
                  <>
                    <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                      <button
                        type="button"
                        data-testid="subtab-solve"
                        className={`btn btn-sm${solveSubPage === 'solve' ? ' btn-primary' : ''}`}
                        onClick={() => setSolveSubPage('solve')}
                      >
                        {t('problems.subSolve')}
                      </button>
                      <button
                        type="button"
                        data-testid="subtab-report"
                        className={`btn btn-sm${solveSubPage === 'report' ? ' btn-primary' : ''}`}
                        onClick={() => setSolveSubPage('report')}
                      >
                        {t('problems.subReport')}
                      </button>
                      <button
                        type="button"
                        data-testid="subtab-submissions"
                        className={`btn btn-sm${solveSubPage === 'submissions' ? ' btn-primary' : ''}`}
                        onClick={() => setSolveSubPage('submissions')}
                      >
                        {t('problems.subSubmissions')} ({itemSubmissions.length})
                      </button>
                    </div>

                    {solveSubPage === 'solve' && (
                      itemRevision.problem_kind === 'group' ? (
                        <ProblemGroupSolver
                          title={itemRevision.title}
                          statementMd={itemRevision.statement_md}
                          members={itemRevision.group_members ?? []}
                          descriptors={memberDescriptors}
                          answersByMember={groupAnswers}
                          attachments={attachments}
                          flaggedMembers={flaggedMembers}
                          onMemberAnswerChange={(memberId, next) => {
                            const updated = { ...groupAnswers, [memberId]: next };
                            setGroupAnswers(updated);
                            saveGroupDraftState(
                              buildAssessmentGroupDraftKey(assessmentId, selectedItemId, itemRevision.id),
                              { answers: updated, flagged: flaggedMembers },
                            );
                            setGroupDraftSaved(true);
                          }}
                          onAttachmentsChange={setAttachments}
                          onToggleFlag={(memberId) => {
                            const nextFlagged = flaggedMembers.includes(memberId)
                              ? flaggedMembers.filter((id) => id !== memberId)
                              : [...flaggedMembers, memberId];
                            setFlaggedMembers(nextFlagged);
                            saveGroupDraftState(
                              buildAssessmentGroupDraftKey(assessmentId, selectedItemId, itemRevision.id),
                              { answers: groupAnswers, flagged: nextFlagged },
                            );
                            setGroupDraftSaved(true);
                          }}
                          onSubmitGroup={() => void handleSubmit()}
                          submitting={submitting}
                          readOnly={isReadOnly}
                          draftSavedLocally={groupDraftSaved}
                          submitError={error}
                          uploadContext={{ assessmentId, itemId: selectedItemId }}
                          footerMeta={
                            myAttempt
                              ? `${t('assessments.attemptStarted')}: ${formatDateTime(myAttempt.effective_deadline, locale)}`
                              : undefined
                          }
                        />
                      ) : workspaceLayout === 'inline_sheet' ? (
                        <div className="va-grid-sheet" data-testid="solve-layout-inline-sheet">
                          <section className="card va-pane-locked">
                            <div className="card-head">
                              <strong>{itemRevision.title}</strong>
                              <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                                {draftSaved && (
                                  <span className="badge" data-testid="local-draft-saved-badge">
                                    {t('problems.draftSavedLocally')}
                                  </span>
                                )}
                                <span className="badge mono">{itemRevision.plugin_id}</span>
                              </div>
                            </div>
                            <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                              {!hasInlineFillBlanks(publicConfig, itemRevision.statement_md) && (
                                <SafeMarkdown content={itemRevision.statement_md} />
                              )}
                              <AnswerInputSlot
                                descriptor={descriptor}
                                publicProblemConfig={publicConfig}
                                statementMd={itemRevision.statement_md}
                                value={answerContent}
                                attachments={attachments}
                                onChange={handleAnswerChange}
                                onAttachmentsChange={setAttachments}
                                errors={validationErrors}
                                readOnly={isReadOnly}
                                uploadContext={{ assessmentId, itemId: selectedItemId }}
                              />
                            </div>
                          </section>

                          <aside className="card va-pane-locked">
                            <div className="card-head">
                              <strong>{t('problems.answerSheetTitle')}</strong>
                              {isReadOnly && <span className="badge badge-err mono">readonly</span>}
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
                            <div className="va-pane-footer">
                              <span className="mono" style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                                {myAttempt
                                  ? `${t('assessments.attemptStarted')}: ${formatDateTime(myAttempt.effective_deadline, locale)}`
                                  : ''}
                              </span>
                              <button
                                type="button"
                                className="btn btn-primary"
                                data-testid="assessment-submit-btn"
                                disabled={isReadOnly || submitting}
                                onClick={() => void handleSubmit()}
                              >
                                {submitting ? t('problems.submitting') : t('problems.submitAnswer')}
                              </button>
                            </div>
                          </aside>
                        </div>
                      ) : (
                        <div className="va-grid-2" data-testid="solve-layout-split">
                          <section className="card va-pane-locked">
                            <div className="card-head">
                              <strong>{itemRevision.title}</strong>
                              <span className="badge mono">{itemRevision.plugin_id}</span>
                            </div>
                            <div className="va-pane-body">
                              <SafeMarkdown content={itemRevision.statement_md} />
                            </div>
                          </section>

                          <section className="card va-pane-locked">
                            <div className="card-head">
                              <strong>{t('problems.answerAreaTitle')}</strong>
                              {isReadOnly && <span className="badge badge-err mono">readonly</span>}
                            </div>
                            <div className="va-pane-body">
                              <AnswerInputSlot
                                descriptor={descriptor}
                                publicProblemConfig={publicConfig}
                                value={answerContent}
                                attachments={attachments}
                                onChange={setAnswerContent}
                                onAttachmentsChange={setAttachments}
                                errors={validationErrors}
                                readOnly={isReadOnly}
                                uploadContext={{ assessmentId, itemId: selectedItemId }}
                              />
                            </div>
                            <div className="va-pane-footer">
                              <span className="mono" style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                                {myAttempt
                                  ? `${t('assessments.attemptStarted')}: ${formatDateTime(myAttempt.effective_deadline, locale)}`
                                  : ''}
                              </span>
                              <button
                                type="button"
                                className="btn btn-primary"
                                data-testid="assessment-submit-btn"
                                disabled={isReadOnly || submitting}
                                onClick={() => void handleSubmit()}
                              >
                                {submitting ? t('problems.submitting') : t('problems.submitAnswer')}
                              </button>
                            </div>
                          </section>
                        </div>
                      )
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
                        {liveEval && activeSubId ? (
                          <div className="card card-pad">
                            <GradeReportWidget
                              evaluation={liveEval}
                              submissionId={activeSubId}
                              descriptor={descriptor}
                              memberDescriptors={memberDescriptors}
                              slotMode={isGrader ? 'review' : 'readonly'}
                              canRejudgeMembers={isManager}
                              canReviewMembers={isGrader}
                              onRefresh={() => void refreshEval()}
                            />
                          </div>
                        ) : (
                          <div className="card card-pad" style={{ color: 'var(--text-soft)' }}>
                            {t('submissions.empty')}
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
                        {itemSubmissions.length === 0 ? (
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
                                  <th>{t('submissions.colAction')}</th>
                                </tr>
                              </thead>
                              <tbody>
                                {itemSubmissions.map((sub) => (
                                  <tr key={sub.id}>
                                    <td className="mono" title={sub.id}>{shortId(sub.id)}</td>
                                    <td>{sub.effective_status ?? '-'}</td>
                                    <td>
                                      <span className={verdictBadgeClass(sub.effective_verdict, sub.effective_status)}>
                                        {sub.effective_verdict ?? '-'}
                                      </span>
                                    </td>
                                    <td className="mono">{formatNormalizedScore(sub.effective_normalized_score)}</td>
                                    <td className="mono">{formatDateTime(sub.created_at, locale)}</td>
                                    <td>
                                      {sub.active_evaluation_id && (
                                        <button
                                          type="button"
                                          className="btn btn-sm"
                                          onClick={() => {
                                            setActiveSubId(sub.id);
                                            setActiveEvalId(sub.active_evaluation_id ?? null);
                                            setInitialEval(null);
                                            setSolveSubPage('report');
                                          }}
                                        >
                                          {t('submissions.viewReport')}
                                        </button>
                                      )}
                                    </td>
                                  </tr>
                                ))}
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

      {/* Tab 2: Manage Items */}
      {tab === 'manage' && isManager && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }} data-testid="assessment-shuffle-policy-card">
            <div style={{ fontWeight: 700 }}>{t('assessments.shufflePolicyTitle')}</div>
            <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
              {t('assessments.shufflePolicyHint')}
            </div>
            <div style={{ display: 'flex', gap: '16px', flexWrap: 'wrap', alignItems: 'center' }}>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px', cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={editShuffleItems}
                  onChange={(e) => setEditShuffleItems(e.target.checked)}
                  data-testid="manage-shuffle-items-toggle"
                />
                <span>{t('assessments.shuffleItemsLabel')}</span>
              </label>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px', cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={editShuffleOptions}
                  onChange={(e) => setEditShuffleOptions(e.target.checked)}
                  data-testid="manage-shuffle-options-toggle"
                />
                <span>{t('assessments.shuffleOptionsLabel')}</span>
              </label>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={savingShuffle}
                onClick={() => void handleSaveShufflePolicy()}
                data-testid="manage-save-shuffle-btn"
              >
                {t('assessments.saveShufflePolicy')}
              </button>
            </div>
          </div>

          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          <div style={{ fontWeight: 700 }}>{t('assessments.addItemTitle')}</div>
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))',
              gap: '10px',
            }}
          >
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.addItemProblem')}
              </div>
              <select
                className="input"
                value={newItemProblemId}
                onChange={(e) => setNewItemProblemId(e.target.value)}
              >
                {availableProblems.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.title} ({p.visibility})
                  </option>
                ))}
              </select>
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.addItemMaxPoints')}
              </div>
              <input
                type="number"
                min="1"
                className="input mono"
                value={newItemMaxPoints}
                onChange={(e) => setNewItemMaxPoints(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.addItemOrdinal')}
              </div>
              <input
                type="number"
                min="0"
                className="input mono"
                value={newItemOrdinal}
                onChange={(e) => setNewItemOrdinal(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.shuffleItemsLabel')}
              </div>
              <select
                className="input"
                value={newItemShuffleItemsOverride}
                onChange={(e) => setNewItemShuffleItemsOverride(e.target.value as 'inherit' | 'on' | 'off')}
                data-testid="add-item-shuffle-items-select"
              >
                <option value="inherit">{t('assessments.overrideInherit')}</option>
                <option value="on">{t('assessments.overrideEnabled')}</option>
                <option value="off">{t('assessments.overrideDisabled')}</option>
              </select>
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.shuffleOptionsLabel')}
              </div>
              <select
                className="input"
                value={newItemShuffleOptionsOverride}
                onChange={(e) => setNewItemShuffleOptionsOverride(e.target.value as 'inherit' | 'on' | 'off')}
                data-testid="add-item-shuffle-options-select"
              >
                <option value="inherit">{t('assessments.overrideInherit')}</option>
                <option value="on">{t('assessments.overrideEnabled')}</option>
                <option value="off">{t('assessments.overrideDisabled')}</option>
              </select>
            </label>
          </div>
          <label>
            <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
              {t('assessments.addItemOverrides')}
            </div>
            <textarea
              className="input mono"
              rows={2}
              value={newItemOverrides}
              onChange={(e) => setNewItemOverrides(e.target.value)}
            />
          </label>
          <div>
            <button type="button" className="btn btn-sm btn-primary" onClick={() => void handleAddItem()}>
              {t('assessments.addItemSubmit')}
            </button>
          </div>

          <table className="tbl">
            <thead>
              <tr>
                <th>#</th>
                <th>problem_id</th>
                <th>problem_revision_id</th>
                <th>{t('assessments.addItemMaxPoints')}</th>
                <th>{t('assessments.colShuffleOverride')}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((it) => {
                const ov = (it.policy_overrides ?? {}) as Record<string, unknown>;
                const itemsVal: 'inherit' | 'on' | 'off' =
                  typeof ov.shuffle_items === 'boolean' ? (ov.shuffle_items ? 'on' : 'off') : 'inherit';
                const optsVal: 'inherit' | 'on' | 'off' =
                  typeof ov.shuffle_options === 'boolean' ? (ov.shuffle_options ? 'on' : 'off') : 'inherit';
                return (
                  <tr key={it.id}>
                    <td className="mono">{it.ordinal}</td>
                    <td className="mono">{it.problem_id}</td>
                    <td className="mono">{it.problem_revision_id}</td>
                    <td className="mono">{it.max_points}</td>
                    <td>
                      <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                        <select
                          className="input"
                          style={{ width: 'auto', padding: '2px 6px', fontSize: '12px' }}
                          aria-label={t('assessments.shuffleItemsLabel')}
                          value={itemsVal}
                          onChange={(e) =>
                            void handleUpdateItemShuffleOverride(
                              it,
                              'shuffle_items',
                              e.target.value as 'inherit' | 'on' | 'off',
                            )
                          }
                        >
                          <option value="inherit">{t('assessments.overrideInherit')}</option>
                          <option value="on">{t('assessments.overrideEnabled')}</option>
                          <option value="off">{t('assessments.overrideDisabled')}</option>
                        </select>
                        <select
                          className="input"
                          style={{ width: 'auto', padding: '2px 6px', fontSize: '12px' }}
                          aria-label={t('assessments.shuffleOptionsLabel')}
                          value={optsVal}
                          onChange={(e) =>
                            void handleUpdateItemShuffleOverride(
                              it,
                              'shuffle_options',
                              e.target.value as 'inherit' | 'on' | 'off',
                            )
                          }
                        >
                          <option value="inherit">{t('assessments.overrideInherit')}</option>
                          <option value="on">{t('assessments.overrideEnabled')}</option>
                          <option value="off">{t('assessments.overrideDisabled')}</option>
                        </select>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          </div>
        </div>
      )}

      {/* Tab 3: Members & Roles */}
      {tab === 'members' && isManager && (
        <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div style={{ fontWeight: 700 }}>{t('assessments.grantMemberTitle')}</div>
          <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', maxWidth: '620px' }}>
            <input
              className="input mono"
              style={{ flex: 1, minWidth: '220px' }}
              placeholder={t('assessments.memberUserId')}
              value={grantUserId}
              onChange={(e) => setGrantUserId(e.target.value)}
            />
            <select
              className="input"
              style={{ width: 'auto' }}
              value={grantRole}
              onChange={(e) => setGrantRole(e.target.value as AssessmentRole)}
            >
              <option value="participant">{t('assessments.roleParticipant')}</option>
              <option value="grader">{t('assessments.roleGrader')}</option>
              <option value="manager">{t('assessments.roleManager')}</option>
            </select>
            <button type="button" className="btn btn-sm btn-primary" onClick={() => void handleGrantMember()}>
              {t('assessments.grantBtn')}
            </button>
          </div>

          {members.length === 0 ? (
            <div style={{ color: 'var(--text-soft)' }}>{t('assessments.membersEmpty')}</div>
          ) : (
            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('assessments.memberUserId')}</th>
                  <th>{t('assessments.memberRole')}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {members.map((m) => (
                  <tr key={`${m.user_id}-${m.role}`}>
                    <td className="mono">{m.user_id}</td>
                    <td>
                      <span className="badge badge-accent">{m.role}</span>
                    </td>
                    <td>
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => void handleRevokeMember(m.user_id, m.role)}
                      >
                        {t('assessments.revokeBtn')}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      )}

      {/* Tab 4: Gradebook & Rejudge */}
      {tab === 'gradebook' && isManager && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <strong>{t('assessments.gradebookTitle')}</strong>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void handleRebuildGradebook()}
              >
                {t('assessments.rebuildGradebook')}
              </button>
            </div>
            {scores.length === 0 ? (
              <div style={{ color: 'var(--text-soft)' }}>{t('assessments.gradebookEmpty')}</div>
            ) : (
              <table className="tbl">
                <thead>
                  <tr>
                    <th>{t('assessments.colUser')}</th>
                    <th>{t('assessments.colItem')}</th>
                    <th>{t('assessments.colEffectivePoints')}</th>
                    <th>{t('submissions.colVerdict')}</th>
                    <th>{t('assessments.colSubmissionCount')}</th>
                  </tr>
                </thead>
                <tbody>
                  {scores.map((s) => (
                    <tr key={`${s.user_id}-${s.assessment_item_id}`}>
                      <td className="mono">{s.user_id}</td>
                      <td className="mono" title={s.assessment_item_id}>{shortId(s.assessment_item_id)}</td>
                      <td className="mono">{s.effective_points.toFixed(2)}</td>
                      <td>
                        {s.effective_verdict ? (
                          <span className={`badge ${verdictBadgeClass(s.effective_verdict)}`}>
                            {s.effective_verdict}
                          </span>
                        ) : (
                          '—'
                        )}
                      </td>
                      <td className="mono">{s.submission_count}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>

          {/* Rejudge Controls (Single, Batch, Force Override with Required Reason) */}
          <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
            <strong>{t('assessments.rejudgeSectionTitle')}</strong>
            <label style={{ display: 'flex', alignItems: 'center', gap: '8px', fontSize: '13.5px' }}>
              <input
                type="checkbox"
                checked={forceOverride}
                onChange={(e) => setForceOverride(e.target.checked)}
              />
              <span>{t('assessments.forceOverrideLabel')}</span>
            </label>
            {forceOverride && (
              <div className="alert alert-warn">{t('assessments.forceOverrideWarning')}</div>
            )}
            <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
              <input
                className="input"
                style={{ flex: 1, minWidth: '240px' }}
                placeholder={t('assessments.rejudgeReasonPlaceholder')}
                value={rejudgeReason}
                onChange={(e) => setRejudgeReason(e.target.value)}
              />
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() => void handleBatchRejudge()}
              >
                {t('assessments.batchRejudgeSubmit')}
              </button>
            </div>
            {lastBatch && (
              <div className="alert" style={{ fontSize: '13px' }}>
                <code className="mono">{lastBatch.id}</code> · {lastBatch.status} · enqueued:{' '}
                {lastBatch.enqueued_count}, skipped: {lastBatch.skipped_count}
              </div>
            )}

            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('submissions.colSubId')}</th>
                  <th>{t('assessments.colUser')}</th>
                  <th>{t('submissions.colStatus')}</th>
                  <th>{t('submissions.colScore')}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {submissions.map((sub) => (
                  <tr key={sub.id}>
                    <td className="mono" title={sub.id}>{shortId(sub.id)}</td>
                    <td className="mono" title={sub.user_id}>{shortId(sub.user_id)}</td>
                    <td>
                      <span className="badge">{sub.effective_status}</span>{' '}
                      {sub.has_review_record && (
                        <span className="badge badge-accent">{t('submissions.reviewedBadge')}</span>
                      )}
                    </td>
                    <td className="mono">
                      {formatNormalizedScore(sub.effective_normalized_score)}
                    </td>
                    <td style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                      {sub.active_evaluation_id && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => {
                            setActiveSubId(sub.id);
                            setActiveEvalId(sub.active_evaluation_id ?? null);
                            setInitialEval(null);
                            if (sub.assessment_item_id) {
                              setSelectedItemId(sub.assessment_item_id);
                            }
                            setTab('solve');
                            setSolveSubPage('report');
                          }}
                        >
                          {t('submissions.viewReport')}
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => void handleSingleRejudge(sub.id)}
                      >
                        {t('assessments.singleRejudgeBtn')}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
