import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../api/client';
import { AppShell } from '../components/layout/AppShell';
import { AuthProvider } from '../contexts/AuthContext';
import { CountdownProvider } from '../contexts/CountdownContext';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';
import type { AssessmentRole, GlobalRole } from '../types/api';
import { canWaiveLatePenalty, validateRubricConsistency } from '../utils/reviewValidation';
import { projectStudentVisible } from '../utils/studentVisibility';
import { AssessmentDetailPage } from './AssessmentDetailPage';
import { ReviewWorkbenchPage } from './ReviewWorkbenchPage';

function jsonResp(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Ticket 05 pure validation & projection helpers', () => {
  it('validates Rubric score_item_scores sum against normalized_score', () => {
    const rubric = [
      { id: 'r1', label: 'Clarity', max_points: 10 },
      { id: 'r2', label: 'Proof', max_points: 10 },
    ];
    const mismatched = validateRubricConsistency(
      rubric,
      [
        { score_item_id: 'r1', score: 8, max_score: 10 },
        { score_item_id: 'r2', score: 7, max_score: 10 },
      ],
      0.9,
    );
    expect(mismatched.valid).toBe(false);
    expect(mismatched.mismatch).toBe(true);
    expect(mismatched.sum).toBe(15);
    expect(mismatched.maxTotal).toBe(20);
    expect(mismatched.expectedNormalized).toBeCloseTo(0.75);

    const matched = validateRubricConsistency(
      rubric,
      [
        { score_item_id: 'r1', score: 8, max_score: 10 },
        { score_item_id: 'r2', score: 7, max_score: 10 },
      ],
      0.75,
    );
    expect(matched.valid).toBe(true);
    expect(matched.mismatch).toBe(false);
  });

  it('enforces waive_late_penalty role boundary (Admin or Assessment Manager only)', () => {
    expect(canWaiveLatePenalty('admin', [])).toBe(true);
    expect(canWaiveLatePenalty('instructor', ['manager'])).toBe(true);
    expect(canWaiveLatePenalty('instructor', ['grader'])).toBe(false);
    expect(canWaiveLatePenalty('student', ['grader'])).toBe(false);
    expect(canWaiveLatePenalty('student', ['participant'])).toBe(false);
  });

  it('projects x-student-visible fields and reports stripped sensitive paths', () => {
    const schema = {
      type: 'object',
      properties: {
        reference_solution: { type: 'string' },
        rubric: {
          type: 'array',
          'x-student-visible': true,
          items: {
            type: 'object',
            properties: {
              id: { type: 'string', 'x-student-visible': true },
              max_points: { type: 'number', 'x-student-visible': true },
              secret_note: { type: 'string' },
            },
          },
        },
      },
    };
    const data = {
      reference_solution: 'Secret answer',
      rubric: [{ id: 'r1', max_points: 10, secret_note: 'hidden' }],
    };
    const res = projectStudentVisible(schema, data);
    expect(res.projected).toEqual({ rubric: [{ id: 'r1', max_points: 10 }] });
    expect(res.strippedPaths).toEqual(['reference_solution', 'rubric[].secret_note']);
  });
});

describe('ReviewWorkbenchPage (Rubric sum, waive_late_penalty visibility, self-review block)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    clearCsrfToken();
  });

  function renderReviewWorkbench(opts: {
    userId: string;
    globalRole: GlobalRole;
    assessmentRoles: AssessmentRole[];
    submissionUserId: string;
  }) {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') {
        return jsonResp({
          user: {
            id: opts.userId,
            username: 'reviewer',
            email: 'reviewer@simulsys.local',
            display_name: 'Reviewer',
            global_role: opts.globalRole,
            is_active: true,
          },
          principal_type: 'human_session',
          csrf_token: 'csrf-test',
        });
      }
      if (url.startsWith('/api/v1/assessments?')) {
        return jsonResp({
          assessments: [
            {
              id: 'a-1',
              title: 'Midterm',
              description_md: '',
              access_mode: 'roster_only',
              starts_at: '2026-01-01T00:00:00Z',
              ends_at: '2026-12-31T00:00:00Z',
              late_policy: 'reject',
              cooldown_seconds: 0,
              scoring_aggregation: 'best_score',
              during_assessment: 'none',
              after_assessment: 'full_feedback',
              created_by: 'u-admin',
              created_at: '2026-01-01T00:00:00Z',
              my_roles: opts.assessmentRoles,
            },
          ],
          next_cursor: null,
        });
      }
      if (url === '/api/v1/assessments/a-1') {
        return jsonResp({
          assessment: { id: 'a-1', title: 'Midterm' },
          items: [],
          my_roles: opts.assessmentRoles,
          my_attempt: null,
        });
      }
      if (url.startsWith('/api/v1/submissions?')) {
        return jsonResp({
          submissions: [
            {
              id: 'sub-1',
              user_id: opts.submissionUserId,
              problem_id: 'p-1',
              problem_revision_id: 'rev-1',
              assessment_id: 'a-1',
              assessment_item_id: 'item-1',
              is_late: true,
              late_penalty_ratio: 0.2,
              active_evaluation_id: 'ev-1',
              rejudge_in_progress: false,
              effective_status: 'AwaitingReview',
              has_review_record: false,
              late_waived: false,
              created_at: '2026-05-01T10:00:00Z',
            },
          ],
          next_cursor: null,
        });
      }
      if (url === '/api/v1/submissions/sub-1') {
        return jsonResp({
          submission: {
            id: 'sub-1',
            user_id: opts.submissionUserId,
            problem_id: 'p-1',
            problem_revision_id: 'rev-1',
            assessment_id: 'a-1',
            assessment_item_id: 'item-1',
            answer_payload: { schema_version: '1', content: { text: 'My short answer' }, attachments: [] },
            is_late: true,
            late_penalty_ratio: 0.2,
            active_evaluation_id: 'ev-1',
            rejudge_in_progress: false,
            effective_status: 'AwaitingReview',
            has_review_record: false,
            late_waived: false,
            created_at: '2026-05-01T10:00:00Z',
          },
        });
      }
      if (url === '/api/v1/evaluations/ev-1') {
        return jsonResp({
          evaluation: {
            id: 'ev-1',
            submission_id: 'sub-1',
            eval_seq: 1,
            trigger_kind: 'initial',
            status: 'AwaitingReview',
            created_at: '2026-05-01T10:00:00Z',
            updated_at: '2026-05-01T10:00:00Z',
          },
        });
      }
      if (url === '/api/v1/evaluations/ev-1/reviews') {
        return jsonResp({ reviews: [] });
      }
      if (url === '/api/v1/assessments/a-1/items/item-1/revision') {
        return jsonResp({
          revision: {
            id: 'rev-1',
            problem_id: 'p-1',
            revision_no: 1,
            title: 'Essay Q1',
            statement_md: 'Explain CAP theorem.',
            plugin_id: 'builtin.short_answer',
            plugin_version: '1.0.0',
            problem_config: {
              reference_solution: 'Reference answer text',
              rubric: [
                { id: 'r1', label: 'Clarity', max_points: 10 },
                { id: 'r2', label: 'Accuracy', max_points: 10 },
              ],
            },
            created_at: '2026-05-01T00:00:00Z',
          },
        });
      }
      return jsonResp({ error: { code: 'NOT_FOUND', message: url } }, 404);
    });

    render(
      <MemoryRouter initialEntries={['/review?assessmentId=a-1']}>
        <ThemeProvider>
          <LocaleProvider>
            <AuthProvider>
              <CountdownProvider>
                <ReviewWorkbenchPage />
              </CountdownProvider>
            </AuthProvider>
          </LocaleProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );
  }

  it('hides waive_late_penalty for non-manager Assessment Grader and validates Rubric sum live', async () => {
    renderReviewWorkbench({
      userId: 'u-ta',
      globalRole: 'student',
      assessmentRoles: ['grader'],
      submissionUserId: 'u-stu',
    });

    await waitFor(() => {
      expect(screen.getByLabelText('rubric-score-r1')).toBeInTheDocument();
    });

    // Non-manager Assessment Grader MUST NOT see waive_late_penalty.
    expect(screen.queryByTestId('waive-late-penalty-control')).not.toBeInTheDocument();

    // Change r1 from 10 to 5 (sum = 15/20 = 0.75) while normalized_score remains 1 -> mismatch blocks submit.
    fireEvent.change(screen.getByLabelText('rubric-score-r1'), { target: { value: '5' } });
    expect(screen.getByTestId('rubric-mismatch-error')).toBeInTheDocument();
    expect(screen.getByTestId('submit-review-btn')).toBeDisabled();

    // Update normalized_score to 0.75 -> mismatch clears and submit is enabled.
    fireEvent.change(screen.getByTestId('review-normalized-score-input'), {
      target: { value: '0.75' },
    });
    expect(screen.queryByTestId('rubric-mismatch-error')).not.toBeInTheDocument();
    expect(screen.getByTestId('submit-review-btn')).not.toBeDisabled();
  });

  it('shows waive_late_penalty for Assessment Manager', async () => {
    renderReviewWorkbench({
      userId: 'u-mgr',
      globalRole: 'instructor',
      assessmentRoles: ['manager'],
      submissionUserId: 'u-stu',
    });

    await waitFor(() => {
      expect(screen.getByTestId('waive-late-penalty-control')).toBeInTheDocument();
    });
  });

  it('hard-blocks self-review when grader views their own submission', async () => {
    renderReviewWorkbench({
      userId: 'u-ta',
      globalRole: 'student',
      assessmentRoles: ['grader'],
      submissionUserId: 'u-ta',
    });

    await waitFor(() => {
      expect(screen.getByTestId('self-review-blocked')).toBeInTheDocument();
    });
    expect(screen.getByTestId('submit-review-btn')).toBeDisabled();
  });
});

describe('AssessmentDetailPage countdown expiry auto-switches to readonly', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    clearCsrfToken();
  });

  it('locks solving UI to readonly automatically when topbar countdown reaches zero', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const baseNow = new Date('2026-06-01T10:00:00.000Z');
    vi.setSystemTime(baseNow);
    const deadlineISO = new Date(baseNow.getTime() + 2000).toISOString();

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') {
        return jsonResp({
          user: {
            id: 'u-stu',
            username: 'student1',
            email: 's1@simulsys.local',
            display_name: 'Student One',
            global_role: 'student',
            is_active: true,
          },
          principal_type: 'human_session',
          csrf_token: 'csrf-test',
        });
      }
      if (url === '/api/v1/assessments/a-1') {
        return jsonResp({
          assessment: {
            id: 'a-1',
            title: 'Timed Quiz',
            description_md: '',
            access_mode: 'public',
            starts_at: '2026-06-01T09:00:00.000Z',
            ends_at: '2026-06-01T12:00:00.000Z',
            closed_at: null,
            duration_seconds: 120,
            late_policy: 'reject',
            cooldown_seconds: 0,
            scoring_aggregation: 'best_score',
            during_assessment: 'score_and_verdict_only',
            after_assessment: 'full_feedback',
            created_by: 'u-inst',
            created_at: '2026-06-01T08:00:00.000Z',
          },
          items: [
            {
              id: 'item-1',
              assessment_id: 'a-1',
              problem_id: 'p-1',
              problem_revision_id: 'rev-1',
              ordinal: 1,
              max_points: 100,
              created_at: '2026-06-01T08:00:00Z',
            },
          ],
          my_roles: ['participant'],
          my_attempt: {
            id: 'att-1',
            assessment_id: 'a-1',
            user_id: 'u-stu',
            started_at: baseNow.toISOString(),
            effective_deadline: deadlineISO,
          },
        });
      }
      if (url === '/api/v1/assessments/a-1/items/item-1/revision') {
        return jsonResp({
          revision: {
            id: 'rev-1',
            problem_id: 'p-1',
            revision_no: 1,
            title: 'Q1',
            statement_md: 'Write an answer.',
            plugin_id: 'builtin.short_answer',
            plugin_version: '1.0.0',
            public_problem_config: { allow_attachments: false },
            created_at: '2026-06-01T08:00:00Z',
          },
        });
      }
      if (url.startsWith('/api/v1/plugins/builtin.short_answer/ui-descriptor')) {
        return jsonResp({
          plugin_id: 'builtin.short_answer',
          requested_version: '1.0.0',
          resolved_version: '1.0.0',
          display_name: 'Short Answer',
          execution_mode: 'single_shot',
          answer_payload_schema: {
            type: 'object',
            required: ['text'],
            properties: { text: { type: 'string' } },
          },
          ui_schema: {
            answer_input: { widget: 'markdown_editor', workspace_layout: 'split' },
          },
        });
      }
      return jsonResp({ error: { code: 'NOT_FOUND', message: url } }, 404);
    });

    render(
      <MemoryRouter initialEntries={['/assessments/a-1']}>
        <ThemeProvider>
          <LocaleProvider>
            <AuthProvider>
              <CountdownProvider>
                <AppShell>
                  <Routes>
                    <Route path="/assessments/:assessmentId" element={<AssessmentDetailPage />} />
                  </Routes>
                </AppShell>
              </CountdownProvider>
            </AuthProvider>
          </LocaleProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('assessment-submit-btn')).toBeInTheDocument();
    });

    // Before expiry: submit is enabled and topbar countdown shows active timer.
    expect(screen.getByTestId('assessment-submit-btn')).not.toBeDisabled();
    expect(screen.queryByTestId('countdown-expired-banner')).not.toBeInTheDocument();

    // Advance time past effective_deadline -> topbar expires and UI switches to readonly automatically.
    await act(async () => {
      vi.advanceTimersByTime(3000);
    });

    await waitFor(() => {
      expect(screen.getByTestId('countdown-expired-banner')).toBeInTheDocument();
    });
    expect(screen.getByTestId('assessment-submit-btn')).toBeDisabled();
    expect(screen.getByTestId('topbar-countdown-slot').className).toContain('countdown-expired');
  });
});
