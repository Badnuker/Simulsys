import { useCallback, useEffect, useMemo, useState } from 'react';
import { AnswerInputSlot } from '../components/plugin/AnswerInputSlot';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { ApiError } from '../api/client';
import { problemsApi } from '../api/problems';
import { submissionsApi } from '../api/submissions';
import { extractAllowedLanguages } from '../components/widgets/AnswerInputRenderer';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { ProblemGroupSolver } from '../components/widgets/ProblemGroupSolver';
import { hasInlineFillBlanks } from '../components/widgets/FillBlankInlineStem';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { useOptionalAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import { useEvaluationLiveStream } from '../hooks/useEvaluationLiveStream';
import type { TranslationKey } from '../i18n';
import type {
  AnswerAttachment,
  EvaluationView,
  OICodingPublicConfig,
  ObjectivePublicConfig,
  PluginUIDescriptor,
  ProblemSummary,
  ShortAnswerPublicConfig,
  SubmissionView,
} from '../types/api';
import {
  formatDateTime,
  formatNormalizedScore,
  isTerminalEvaluationStatus,
  shortId,
  verdictBadgeClass,
} from '../utils/format';
import {
  validateAgainstJsonSchema,
  type SchemaValidationError,
} from '../utils/jsonSchemaValidator';
import {
  buildFreePracticeDraftKey,
  clearLocalAnswerDraft,
  loadLocalAnswerDraft,
  saveLocalAnswerDraft,
} from '../utils/objectiveDraftStorage';
import { computeObjectiveAnswerProgress, hasNonEmptyAnswerContent, isObjectivePublicConfig } from '../utils/objectiveProgress';
import {
  buildFreePracticeGroupDraftKey,
  buildGroupSubmissionContent,
  clearGroupDraftState,
  descriptorKey,
  loadGroupDraftState,
  mergePreservedGroupAnswers,
  saveGroupDraftState,
} from '../utils/groupSolving';

type StudentSubPage = 'solve' | 'report' | 'submissions';

function parseSubPage(raw: string | null): StudentSubPage {
  if (raw === 'report' || raw === 'submissions') {
    return raw;
  }
  return 'solve';
}

function buildInitialAnswerContent(
  descriptor: PluginUIDescriptor | null,
  publicConfig: Record<string, unknown> | undefined,
): Record<string, unknown> {
  const widget = descriptor?.ui_schema?.answer_input?.widget;
  if (widget === 'code_editor') {
    const langField = descriptor?.ui_schema?.answer_input?.language_field || 'language';
    const codeField = descriptor?.ui_schema?.answer_input?.code_field || 'source_code';
    const allowed = extractAllowedLanguages(descriptor?.ui_schema, publicConfig);
    return {
      [langField]: allowed[0] || '',
      [codeField]: '',
    };
  }
  if (widget === 'markdown_editor') {
    return { text: '' };
  }
  return {};
}

export function ProblemDetailPage() {
  const { problemId = '' } = useParams();
  const [searchParams, setSearchParams] = useSearchParams();
  const user = useOptionalAuth()?.user ?? null;
  const { locale, t } = useLocale();

  const [subPage, setSubPage] = useState<StudentSubPage>(() =>
    parseSubPage(searchParams.get('tab')),
  );
  const [problem, setProblem] = useState<ProblemSummary | null>(null);
  const [descriptor, setDescriptor] = useState<PluginUIDescriptor | null>(null);
  const [memberDescriptors, setMemberDescriptors] = useState<Record<string, PluginUIDescriptor | null>>({});
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [answerContent, setAnswerContent] = useState<Record<string, unknown>>({});
  const [groupAnswers, setGroupAnswers] = useState<Record<string, Record<string, unknown>>>({});
  const [flaggedMembers, setFlaggedMembers] = useState<string[]>([]);
  const [groupDraftSaved, setGroupDraftSaved] = useState(false);
  const [attachments, setAttachments] = useState<AnswerAttachment[]>([]);
  const [validationErrors, setValidationErrors] = useState<SchemaValidationError[]>([]);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const [submissions, setSubmissions] = useState<SubmissionView[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);

  const [selectedSubmissionId, setSelectedSubmissionId] = useState<string | null>(() =>
    searchParams.get('submissionId'),
  );
  const [selectedEvaluationId, setSelectedEvaluationId] = useState<string | null>(() =>
    searchParams.get('evaluationId'),
  );
  const [initialEvaluation, setInitialEvaluation] = useState<EvaluationView | null>(null);

  const syncSubPage = useCallback(
    (next: StudentSubPage, nextSubId?: string | null, nextEvalId?: string | null) => {
      setSubPage(next);
      const params = new URLSearchParams(searchParams);
      params.set('tab', next);
      if (nextSubId !== undefined) {
        if (nextSubId) params.set('submissionId', nextSubId);
        else params.delete('submissionId');
      }
      if (nextEvalId !== undefined) {
        if (nextEvalId) params.set('evaluationId', nextEvalId);
        else params.delete('evaluationId');
      }
      setSearchParams(params, { replace: true });
    },
    [searchParams, setSearchParams],
  );

  // Sync URL query param changes (e.g., navigation from My Submissions).
  useEffect(() => {
    const tabParam = searchParams.get('tab');
    if (tabParam) {
      setSubPage(parseSubPage(tabParam));
    }
    const subParam = searchParams.get('submissionId');
    const evalParam = searchParams.get('evaluationId');
    if (subParam) setSelectedSubmissionId(subParam);
    if (evalParam) setSelectedEvaluationId(evalParam);
  }, [searchParams]);

  // Load problem, plugin UI descriptor, and problem-scoped submission history.
  useEffect(() => {
    if (!problemId) return;
    let active = true;

    async function load() {
      setLoading(true);
      setLoadError(null);
      setValidationErrors([]);
      setSubmitError(null);
      try {
        const probRes = await problemsApi.get(problemId);
        if (!active) return;
        const prob = probRes.problem;
        setProblem(prob);

        const revision = prob.latest_revision;
        const isGroup = revision?.problem_kind === 'group' || prob.problem_kind === 'group';
        const pluginId = revision?.plugin_id || prob.plugin_id;
        const pluginVersion = revision?.plugin_version || prob.plugin_version;
        const pubConfig = (revision?.public_problem_config ?? revision?.problem_config) as
          | Record<string, unknown>
          | undefined;

        const subsPromise = submissionsApi.list({ problem_id: problemId, limit: 20 }).catch(() => ({
          submissions: [],
          next_cursor: null,
        }));

        if (isGroup && revision?.group_members) {
          const uniquePairs = new Map<string, { pluginId: string; pluginVersion: string }>();
          for (const m of revision.group_members) {
            uniquePairs.set(descriptorKey(m.plugin_id, m.plugin_version), {
              pluginId: m.plugin_id,
              pluginVersion: m.plugin_version,
            });
          }
          const [descEntries, subsRes] = await Promise.all([
            Promise.all(
              Array.from(uniquePairs.entries()).map(async ([k, pair]) => {
                const d = await problemsApi
                  .getPluginUIDescriptor(pair.pluginId, pair.pluginVersion)
                  .catch(() => null);
                return [k, d] as const;
              }),
            ),
            subsPromise,
          ]);
          if (!active) return;

          const descMap: Record<string, PluginUIDescriptor | null> = {};
          for (const [k, d] of descEntries) {
            descMap[k] = d;
          }
          setDescriptor(null);
          setMemberDescriptors(descMap);
          const groupDraftKey = buildFreePracticeGroupDraftKey(prob.id, revision.id);
          const localDraft = loadGroupDraftState(groupDraftKey);
          const latestSubContent = subsRes.submissions?.[0]?.answer_payload?.content as
            | Record<string, unknown>
            | undefined;
          const merged = mergePreservedGroupAnswers(
            revision.group_members,
            localDraft,
            latestSubContent,
            descMap,
          );
          setGroupAnswers(merged.answers);
          setFlaggedMembers(merged.flagged);
          setGroupDraftSaved(Boolean(localDraft));
          setAnswerContent({});
          setAttachments([]);
          setSubmissions(subsRes.submissions ?? []);
          setNextCursor(subsRes.next_cursor ?? null);

          const firstSub = subsRes.submissions?.[0];
          if (!searchParams.get('evaluationId') && firstSub?.active_evaluation_id) {
            setSelectedSubmissionId(firstSub.id);
            setSelectedEvaluationId(firstSub.active_evaluation_id);
          }
          return;
        }

        const [descRes, subsRes] = await Promise.all([
          problemsApi.getPluginUIDescriptor(pluginId, pluginVersion).catch(() => null),
          subsPromise,
        ]);
        if (!active) return;

        setDescriptor(descRes);
        setMemberDescriptors({});
        setGroupAnswers({});
        setFlaggedMembers([]);
        setGroupDraftSaved(false);
        const draftKey = revision?.id ? buildFreePracticeDraftKey(prob.id, revision.id) : null;
        const restored =
          draftKey && isObjectivePublicConfig(pubConfig) ? loadLocalAnswerDraft(draftKey) : null;
        setAnswerContent(restored ?? buildInitialAnswerContent(descRes, pubConfig));
        setAttachments([]);
        setSubmissions(subsRes.submissions ?? []);
        setNextCursor(subsRes.next_cursor ?? null);

        // If no evaluation was specified in query params, default to the latest submission's active evaluation.
        const firstSub = subsRes.submissions?.[0];
        if (!searchParams.get('evaluationId') && firstSub?.active_evaluation_id) {
          setSelectedSubmissionId(firstSub.id);
          setSelectedEvaluationId(firstSub.active_evaluation_id);
        }
      } catch (err) {
        if (!active) return;
        if (err instanceof ApiError && (err.status === 404 || err.status === 403)) {
          setLoadError(t('problems.notFound'));
        } else {
          setLoadError(err instanceof Error ? err.message : t('common.unknownError'));
        }
      } finally {
        if (active) setLoading(false);
      }
    }

    void load();
    return () => {
      active = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [problemId]);

  const handleEvaluationUpdate = useCallback((updatedEval: EvaluationView) => {
    setSubmissions((prev) =>
      prev.map((sub) => {
        if (sub.id !== updatedEval.submission_id && sub.active_evaluation_id !== updatedEval.id) {
          return sub;
        }
        return {
          ...sub,
          effective_status: updatedEval.status,
          effective_verdict: updatedEval.verdict ?? sub.effective_verdict,
          effective_normalized_score:
            updatedEval.effective_normalized_score ?? sub.effective_normalized_score,
          rejudge_in_progress: !isTerminalEvaluationStatus(updatedEval.status)
            ? sub.rejudge_in_progress
            : false,
        };
      }),
    );
  }, []);

  const {
    evaluation: liveEvaluation,
    connectionMode,
    refresh: refreshEvaluation,
  } = useEvaluationLiveStream({
    evaluationId: selectedEvaluationId,
    initialEvaluation,
    onUpdate: handleEvaluationUpdate,
  });

  const revision = problem?.latest_revision ?? null;
  const isProblemGroup = revision?.problem_kind === 'group' || problem?.problem_kind === 'group';
  const canManageGroupEval = Boolean(user?.global_role === 'admin' || problem?.is_maintainer);
  const groupMembers = revision?.group_members ?? [];
  const publicProblemConfig = useMemo(
    () =>
      (revision?.public_problem_config ?? revision?.problem_config ?? {}) as Record<
        string,
        unknown
      >,
    [revision],
  );

  const statementMd = revision?.statement_md || problem?.statement_md || '';
  const workspaceLayout =
    descriptor?.ui_schema?.answer_input?.workspace_layout === 'inline_sheet'
      ? 'inline_sheet'
      : 'split';

  const latestSubmission = submissions[0] ?? null;

  async function handleSubmit() {
    if (!problem || !revision || submitting) {
      return;
    }
    setSubmitError(null);

    if (isProblemGroup) {
      setSubmitting(true);
      try {
        const content = buildGroupSubmissionContent(groupMembers, groupAnswers, memberDescriptors);
        const res = await submissionsApi.createFreePractice(
          problem.id,
          {
            schema_version: '1',
            content,
            attachments,
          },
          revision.id,
        );
        setSubmissions((prev) => [res.submission, ...prev]);
        clearGroupDraftState(buildFreePracticeGroupDraftKey(problem.id, revision.id));
        setGroupDraftSaved(false);
        setSelectedSubmissionId(res.submission.id);
        setSelectedEvaluationId(res.evaluation.id);
        setInitialEvaluation(res.evaluation);
        syncSubPage('report', res.submission.id, res.evaluation.id);
      } catch (err) {
        setSubmitError(err instanceof Error ? err.message : t('common.unknownError'));
      } finally {
        setSubmitting(false);
      }
      return;
    }

    // Independent client-side JSON Schema validation before submitting.
    const schemaErrors = validateAgainstJsonSchema(
      descriptor?.answer_payload_schema,
      answerContent,
    );

    // Additional client-side allowed_languages check for code_editor.
    if (descriptor?.ui_schema?.answer_input?.widget === 'code_editor') {
      const langField = descriptor.ui_schema.answer_input.language_field || 'language';
      const allowed = extractAllowedLanguages(descriptor.ui_schema, publicProblemConfig);
      const chosen = typeof answerContent[langField] === 'string' ? answerContent[langField] : '';
      if (allowed.length > 0 && !allowed.includes(chosen)) {
        schemaErrors.push({
          path: `/${langField}`,
          field: langField,
          message: `must be one of: ${allowed.join(', ')}`,
          keyword: 'enum',
        });
      }
    }

    if (schemaErrors.length > 0) {
      setValidationErrors(schemaErrors);
      return;
    }

    setValidationErrors([]);
    setSubmitting(true);
    try {
      const res = await submissionsApi.createFreePractice(
        problem.id,
        {
          schema_version: '1',
          content: answerContent,
          attachments,
        },
        revision.id,
      );

      setSubmissions((prev) => [res.submission, ...prev]);
      if (isObjectivePublicConfig(publicProblemConfig)) {
        clearLocalAnswerDraft(buildFreePracticeDraftKey(problem.id, revision.id));
      }
      setSelectedSubmissionId(res.submission.id);
      setSelectedEvaluationId(res.evaluation.id);
      setInitialEvaluation(res.evaluation);
      syncSubPage('report', res.submission.id, res.evaluation.id);
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleOpenSubmissionReport(sub: SubmissionView) {
    let evalId = sub.active_evaluation_id ?? null;
    if (!evalId) {
      try {
        const res = await submissionsApi.listEvaluations(sub.id);
        evalId = res.evaluations?.[0]?.id ?? null;
      } catch {
        evalId = null;
      }
    }
    setInitialEvaluation(null);
    setSelectedSubmissionId(sub.id);
    setSelectedEvaluationId(evalId);
    syncSubPage('report', sub.id, evalId);
  }

  async function handleLoadMoreSubmissions() {
    if (!nextCursor || loadingMore || !problemId) {
      return;
    }
    setLoadingMore(true);
    try {
      const res = await submissionsApi.list({
        problem_id: problemId,
        after: nextCursor,
        limit: 20,
      });
      setSubmissions((prev) => [...prev, ...(res.submissions ?? [])]);
      setNextCursor(res.next_cursor ?? null);
    } finally {
      setLoadingMore(false);
    }
  }

  if (loading) {
    return (
      <div className="card card-pad" style={{ color: 'var(--text-muted)' }}>
        {t('common.loading')}
      </div>
    );
  }

  if (loadError || !problem) {
    return (
      <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div className="alert alert-err">{loadError || t('problems.notFound')}</div>
        <div>
          <Link to="/problems" className="btn btn-sm">
            {t('problems.backToList')}
          </Link>
        </div>
      </div>
    );
  }

  const canSubmit = Boolean(revision) && !submitting;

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
          <h1 style={{ margin: 0, fontSize: '19px', fontWeight: 700 }}>{problem.title}</h1>
          {problem.slug && (
            <span className="mono" style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
              {problem.slug}
            </span>
          )}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <span className="badge badge-accent mono">
            {revision?.plugin_id || problem.plugin_id}@
            {descriptor?.resolved_version || revision?.plugin_version || problem.plugin_version}
          </span>
          {revision && <span className="badge mono">rev-{revision.revision_no}</span>}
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
            onClick={() => syncSubPage('report')}
          >
            <span>{t('problems.subReport')}</span>
            {(liveEvaluation || latestSubmission) && (
              <span
                className={verdictBadgeClass(
                  liveEvaluation?.verdict ?? latestSubmission?.effective_verdict,
                  liveEvaluation?.status ?? latestSubmission?.effective_status,
                )}
              >
                {formatVerdictOrStatus(
                  liveEvaluation?.verdict ?? latestSubmission?.effective_verdict,
                  liveEvaluation?.status ?? latestSubmission?.effective_status,
                  t,
                )}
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
            <span className="badge mono">{submissions.length}</span>
          </button>
        </div>

        <span style={{ fontSize: '12.5px', color: 'var(--text-soft)', paddingBottom: '6px' }}>
          {t('problems.subTabsHint')}
        </span>
      </div>

      {!revision && (
        <div className="alert alert-warn">{t('problems.noPublishedRevision')}</div>
      )}

      {/* Subpage 1: Solve (Problem Group solver OR Variant A Viewport-Locked Equal-Height split/inline_sheet) */}
      {subPage === 'solve' && (
        isProblemGroup && revision ? (
          <ProblemGroupSolver
            title={problem.title}
            statementMd={statementMd}
            members={groupMembers}
            descriptors={memberDescriptors}
            answersByMember={groupAnswers}
            attachments={attachments}
            flaggedMembers={flaggedMembers}
            onMemberAnswerChange={(memberId, next) => {
              const updated = { ...groupAnswers, [memberId]: next };
              setGroupAnswers(updated);
              saveGroupDraftState(buildFreePracticeGroupDraftKey(problem.id, revision.id), {
                answers: updated,
                flagged: flaggedMembers,
              });
              setGroupDraftSaved(true);
            }}
            onAttachmentsChange={setAttachments}
            onToggleFlag={(memberId) => {
              const nextFlagged = flaggedMembers.includes(memberId)
                ? flaggedMembers.filter((id) => id !== memberId)
                : [...flaggedMembers, memberId];
              setFlaggedMembers(nextFlagged);
              saveGroupDraftState(buildFreePracticeGroupDraftKey(problem.id, revision.id), {
                answers: groupAnswers,
                flagged: nextFlagged,
              });
              setGroupDraftSaved(true);
            }}
            onSubmitGroup={() => void handleSubmit()}
            submitting={submitting}
            readOnly={!canSubmit}
            draftSavedLocally={groupDraftSaved}
            submitError={submitError}
          />
        ) : workspaceLayout === 'inline_sheet' ? (
          <InlineSheetSolveView
            problem={problem}
            statementMd={statementMd}
            descriptor={descriptor}
            publicProblemConfig={publicProblemConfig}
            answerContent={answerContent}
            attachments={attachments}
            validationErrors={validationErrors}
            submitError={submitError}
            submitting={submitting}
            canSubmit={canSubmit}
            latestSubmission={latestSubmission}
            liveEvaluation={liveEvaluation}
            onAnswerChange={(next) => {
              setAnswerContent(next);
              if (revision && isObjectivePublicConfig(publicProblemConfig)) {
                saveLocalAnswerDraft(buildFreePracticeDraftKey(problem.id, revision.id), next);
              }
              if (validationErrors.length > 0) setValidationErrors([]);
            }}
            onAttachmentsChange={setAttachments}
            onSubmit={handleSubmit}
            onOpenReport={() => syncSubPage('report')}
          />
        ) : (
          <SplitSolveView
            problem={problem}
            statementMd={statementMd}
            descriptor={descriptor}
            publicProblemConfig={publicProblemConfig}
            answerContent={answerContent}
            attachments={attachments}
            validationErrors={validationErrors}
            submitError={submitError}
            submitting={submitting}
            canSubmit={canSubmit}
            latestSubmission={latestSubmission}
            liveEvaluation={liveEvaluation}
            onAnswerChange={(next) => {
              setAnswerContent(next);
              if (revision && isObjectivePublicConfig(publicProblemConfig)) {
                saveLocalAnswerDraft(buildFreePracticeDraftKey(problem.id, revision.id), next);
              }
              if (validationErrors.length > 0) setValidationErrors([]);
            }}
            onAttachmentsChange={setAttachments}
            onSubmit={handleSubmit}
            onOpenReport={() => syncSubPage('report')}
          />
        )
      )}

      {/* Subpage 2: Full-Width Grade Report */}
      {subPage === 'report' && (
        <div
          data-testid="subpage-report"
          style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
        >
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: '10px',
              flexWrap: 'wrap',
            }}
          >
            <div style={{ display: 'flex', gap: '8px' }}>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => syncSubPage('solve')}
              >
                {t('problems.backToSolve')}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={!canSubmit}
                onClick={() => void handleSubmit()}
              >
                {submitting ? t('problems.submitting') : t('problems.resubmit')}
              </button>
            </div>
          </div>

          <GradeReportWidget
            evaluation={liveEvaluation}
            submissionId={selectedSubmissionId}
            connectionMode={connectionMode}
            descriptor={descriptor}
            memberDescriptors={memberDescriptors}
            slotMode={canManageGroupEval ? 'review' : 'readonly'}
            canRejudgeMembers={canManageGroupEval}
            canReviewMembers={canManageGroupEval}
            onRefresh={() => void refreshEvaluation()}
          />
        </div>
      )}

      {/* Subpage 3: Problem-Scoped Submission History */}
      {subPage === 'submissions' && (
        <section className="card" data-testid="subpage-submissions">
          <div className="card-head">
            <strong>{t('problems.subSubmissions')}</strong>
            <button type="button" className="btn btn-sm" onClick={() => syncSubPage('solve')}>
              {t('problems.backToSolve')}
            </button>
          </div>
          {submissions.length === 0 ? (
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
                          {formatNormalizedScore(sub.effective_normalized_score)}
                        </td>
                        <td className="mono" style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                          {formatDateTime(sub.created_at, locale)}
                        </td>
                        <td>
                          <button
                            type="button"
                            className="btn btn-xs btn-primary"
                            onClick={() => void handleOpenSubmissionReport(sub)}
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
                    disabled={loadingMore}
                    onClick={() => void handleLoadMoreSubmissions()}
                  >
                    {loadingMore ? t('submissions.loadingMore') : t('submissions.loadMore')}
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
  problem: ProblemSummary;
  statementMd: string;
  descriptor: PluginUIDescriptor | null;
  publicProblemConfig: Record<string, unknown>;
  answerContent: Record<string, unknown>;
  attachments: AnswerAttachment[];
  validationErrors: SchemaValidationError[];
  submitError: string | null;
  submitting: boolean;
  canSubmit: boolean;
  latestSubmission: SubmissionView | null;
  liveEvaluation: EvaluationView | null;
  onAnswerChange: (next: Record<string, unknown>) => void;
  onAttachmentsChange: (next: AnswerAttachment[]) => void;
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

function SplitSolveView({
  problem,
  statementMd,
  descriptor,
  publicProblemConfig,
  answerContent,
  attachments,
  validationErrors,
  submitError,
  submitting,
  canSubmit,
  latestSubmission,
  liveEvaluation,
  onAnswerChange,
  onAttachmentsChange,
  onSubmit,
  onOpenReport,
}: SolveViewProps) {
  const { t } = useLocale();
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
            <strong>{problem.title}</strong>
            {descriptor?.execution_mode && (
              <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {descriptor.execution_mode}
              </div>
            )}
          </div>
          <span className="badge mono">split</span>
        </div>
        <div className="va-pane-body">
          <SafeMarkdown content={statementMd} />
          <PublicConstraintsPanel publicConfig={publicProblemConfig} />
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
          <AnswerInputSlot
            descriptor={descriptor}
            publicProblemConfig={publicProblemConfig}
            value={answerContent}
            attachments={attachments}
            onChange={onAnswerChange}
            onAttachmentsChange={onAttachmentsChange}
            errors={validationErrors}
          />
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
                  {formatNormalizedScore(latestScore)}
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

function InlineSheetSolveView({
  problem,
  statementMd,
  descriptor,
  publicProblemConfig,
  answerContent,
  attachments,
  validationErrors,
  submitError,
  submitting,
  canSubmit,
  latestSubmission,
  liveEvaluation,
  onAnswerChange,
  onAttachmentsChange,
  onSubmit,
  onOpenReport,
}: SolveViewProps) {
  const { t } = useLocale();
  const objectiveCfg = publicProblemConfig as ObjectivePublicConfig;
  const totalPoints = typeof objectiveCfg.points === 'number' ? objectiveCfg.points : 1;
  const progress = computeObjectiveAnswerProgress(publicProblemConfig, answerContent);
  const draftSaved = hasNonEmptyAnswerContent(answerContent);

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
            <strong>{problem.title}</strong>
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
            <span className="badge badge-accent mono">inline_sheet</span>
          </div>
        </div>
        <div className="va-pane-body">
          {statementMd.trim() && !hasInlineFillBlanks(publicProblemConfig, statementMd) && (
            <div
              style={{
                padding: '12px 14px',
                marginBottom: '14px',
                borderRadius: 'var(--radius-sm)',
                border: '1px solid var(--border)',
                background: 'var(--surface-subtle)',
              }}
            >
              <SafeMarkdown content={statementMd} />
            </div>
          )}
          <ValidationErrorBanner errors={validationErrors} />
          {submitError && (
            <div className="alert alert-err" style={{ marginBottom: '12px' }}>
              {submitError}
            </div>
          )}
          <AnswerInputSlot
            descriptor={descriptor}
            publicProblemConfig={publicProblemConfig}
            statementMd={statementMd}
            value={answerContent}
            attachments={attachments}
            onChange={onAnswerChange}
            onAttachmentsChange={onAttachmentsChange}
            errors={validationErrors}
          />
        </div>
      </div>

      {/* Right Narrow Pane: Answer Sheet Grid + Latest Result + Pinned Submit */}
      <div className="card va-pane-locked">
        <div className="card-head">
          <strong>{t('problems.answerSheetTitle')}</strong>
          <span
            className={`badge mono ${
              progress.total > 0 && progress.answered === progress.total ? 'badge-ok' : 'badge-warn'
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
                  const targetId =
                    objectiveCfg.kind === 'fill_blank'
                      ? `objective-blank-${slot.id}`
                      : 'objective-item-answer';
                  document
                    .getElementById(targetId)
                    ?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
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
          <span className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
            JSON Schema
          </span>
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
  const sa = publicConfig as ShortAnswerPublicConfig;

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
  if (typeof sa.min_words === 'number' || typeof sa.max_words === 'number') {
    chips.push({
      label: t('problems.wordLimit'),
      value: `${sa.min_words ?? 0} – ${sa.max_words ?? '∞'}`,
    });
  }
  if (typeof sa.allow_attachments === 'boolean') {
    chips.push({
      label: t('problems.attachmentsAllowed'),
      value: sa.allow_attachments
        ? sa.max_attachments
          ? `${t('common.active')} (<= ${sa.max_attachments})`
          : t('common.active')
        : t('common.none'),
    });
  }

  const hasSubtasks = Array.isArray(oi.subtasks) && oi.subtasks.length > 0;
  const hasRubric = Array.isArray(sa.rubric) && sa.rubric.length > 0;

  if (chips.length === 0 && !hasSubtasks && !hasRubric) {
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

      {hasRubric && sa.rubric && (
        <div>
          <div style={{ fontSize: '12.5px', fontWeight: 600, color: 'var(--text-muted)', marginBottom: '4px' }}>
            {t('problems.rubricTitle')}
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
            {sa.rubric.map((r) => (
              <div
                key={r.id}
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  fontSize: '13px',
                }}
              >
                <span>{r.label}</span>
                <span className="mono">
                  {r.max_points} {t('problems.pointsUnit')}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
