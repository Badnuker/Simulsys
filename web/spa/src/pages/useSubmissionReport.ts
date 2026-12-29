import { useEffect, useMemo, useState } from 'react';
import { ApiError } from '../api/client';
import { problemsApi } from '../api/problems';
import { submissionsApi } from '../api/submissions';
import type { CreateSubmissionResponse, EvaluationView, SubmissionView } from '../types/api';
import { fetchDescriptors, type SolveWorkspace } from './useSolveWorkspace';

interface ReportRequest {
  problemId: string;
  submissionId: string | null;
  evaluationId: string | null;
  submission?: SubmissionView;
  assessment?: { assessmentId: string; itemId: string; revisionId: string };
}

// A link can address a previous rejudge, or a submission outside the first page of history.
// Bind both IDs before opening a stream or giving a report viewer access to artifacts.
async function loadReport(request: ReportRequest, signal: AbortSignal) {
  const { problemId, submissionId, evaluationId } = request;
  let evaluation: EvaluationView | undefined;
  if (!submissionId && evaluationId) {
    evaluation = (await submissionsApi.getEvaluation(evaluationId, signal)).evaluation;
  }
  const id = submissionId ?? evaluation?.submission_id;
  if (!id) return null;
  const submission = request.submission ?? (await submissionsApi.get(id, signal)).submission;
  if (submission.id !== id || submission.problem_id !== problemId) return null;
  const scope = request.assessment;
  if (scope && (submission.assessment_id !== scope.assessmentId || submission.assessment_item_id !== scope.itemId ||
    submission.problem_revision_id !== scope.revisionId || !submission.active_evaluation_id)) return null;

  let selectedId = evaluationId ?? submission.active_evaluation_id;
  if (!selectedId) {
    const { evaluations } = await submissionsApi.listEvaluations(id, signal);
    selectedId = evaluations?.[0]?.id;
  }
  if (!selectedId) return null;
  evaluation ??= (await submissionsApi.getEvaluation(selectedId, signal)).evaluation;
  if (evaluation.id !== selectedId || evaluation.submission_id !== id) return null;
  return { submission, evaluation };
}

type ReportPaper = Pick<SolveWorkspace, 'revision' | 'descriptor' | 'memberDescriptors'>;

function useReportPaper(problemId: string, revisionId: string | undefined, workspace: SolveWorkspace | null) {
  const [paper, setPaper] = useState<ReportPaper | null>(null);
  const current = workspace?.revision.id === revisionId ? workspace : null;
  const pin = current ? null : revisionId;
  useEffect(() => {
    if (!pin) return;
    const controller = new AbortController();
    const { signal } = controller;
    async function load(revisionId: string) {
      // Archived/private revisions may not be readable even when the report is. The
      // standard report needs neither the paper nor a plugin descriptor to work.
      const data = await problemsApi.getRevision(problemId, revisionId, 'solve', signal).catch(() => null);
      const revision = data?.revision;
      if (signal.aborted || revision?.id !== revisionId || revision.problem_id !== problemId) return;
      setPaper({ revision, descriptor: null, memberDescriptors: {} });
      const controls = await fetchDescriptors(revision, signal);
      if (!signal.aborted) setPaper({ revision, ...controls });
    }
    void load(pin);
    return () => controller.abort();
  }, [problemId, pin]);
  return current ?? (paper?.revision.id === pin ? paper : null);
}

interface ReportLookup {
  request: ReportRequest;
  report: CreateSubmissionResponse | null;
  error?: 'report.unavailable' | 'common.unknownError';
}

export function useSubmissionReport(
  problemId: string,
  submissionId: string | null,
  evaluationId: string | null,
  opened: { submission: SubmissionView; evaluation?: EvaluationView } | null,
  workspace: SolveWorkspace | null,
  assessment?: ReportRequest['assessment'],
) {
  const [lookup, setLookup] = useState<ReportLookup | null>(null);
  const request = useMemo(() => submissionId || evaluationId ? {
    problemId, submissionId, evaluationId, assessment,
    submission: opened?.submission.id === submissionId ? opened.submission : undefined,
  } : null, [problemId, submissionId, evaluationId, opened, assessment]);
  const initial = opened?.evaluation;
  const justSubmitted = initial && initial.id === evaluationId && initial.submission_id === submissionId
    ? initial : null;
  const resolved = lookup?.request === request ? lookup : null;

  useEffect(() => {
    if (!request || justSubmitted || resolved) return;
    const controller = new AbortController();
    const { signal } = controller;
    void loadReport(request, signal).then((report) => {
      if (!signal.aborted) setLookup({ request, report, error: report ? undefined : 'report.unavailable' });
    }, (err: unknown) => {
      if (!signal.aborted) setLookup({
        request, report: null,
        error: err instanceof ApiError && (err.status === 403 || err.status === 404)
          ? 'report.unavailable' : 'common.unknownError',
      });
    });
    return () => controller.abort();
  }, [request, justSubmitted, resolved]);

  const report = justSubmitted && request?.submission
    ? { submission: request.submission, evaluation: justSubmitted } : resolved?.report;
  const paper = useReportPaper(problemId, assessment ? undefined : report?.submission.problem_revision_id, workspace);
  return {
    report, paper,
    loading: !!request && !report && !resolved,
    error: resolved?.error,
    retry: () => setLookup(null),
  };
}
