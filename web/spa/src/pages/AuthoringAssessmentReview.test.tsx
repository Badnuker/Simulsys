import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../api/client';
import { AppShell } from '../components/layout/AppShell';
import { AuthProvider } from '../contexts/AuthContext';
import { CountdownProvider } from '../contexts/CountdownContext';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';
import type { AssessmentRole, GlobalRole } from '../types/api';
import { canWaiveLatePenalty } from '../utils/reviewValidation';
import { projectStudentVisible } from '../utils/studentVisibility';
import { AssessmentDetailPage } from './AssessmentDetailPage';
import { deferredResponse } from '../test/deferred-response';
import { ReviewWorkbenchPage } from './ReviewWorkbenchPage';

function jsonResp(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('Authoring validation and projection', () => {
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
        reference_answer_md: { type: 'string' },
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
      reference_answer_md: 'Secret answer',
      rubric: [{ id: 'r1', max_points: 10, secret_note: 'hidden' }],
    };
    const res = projectStudentVisible(schema, data);
    expect(res.projected).toEqual({ rubric: [{ id: 'r1', max_points: 10 }] });
    expect(res.strippedPaths).toEqual(['reference_answer_md', 'rubric[].secret_note']);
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
          items: [{ id: 'item-1', max_points: 25 }],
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
            answer_payload: { schema_version: '1', content: { text: 'My essay' }, attachments: [] },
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
            plugin_id: 'builtin.subjective',
            plugin_version: '1.0.0',
            problem_config: {
              answer_mode: 'online',
              manual_grading: {
                mode: 'analytic', reference_answer_md: 'Reference answer text',
                rubric: [
                  { id: 'r1', label: 'Clarity', max_points: 10 },
                  { id: 'r2', label: 'Accuracy', max_points: 10 },
                ],
              },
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

    const first = await screen.findByRole('spinbutton', { name: /Clarity/ });
    const second = screen.getByRole('spinbutton', { name: /Accuracy/ });
    expect(screen.queryByTestId('waive-late-penalty-control')).not.toBeInTheDocument();
    expect(first).toHaveValue(null);
    fireEvent.change(first, { target: { value: '5' } });
    expect(screen.getByTestId('submit-review-btn')).toBeDisabled();
    fireEvent.change(second, { target: { value: '0.001' } });
    expect(screen.getByTestId('submit-review-btn')).toBeDisabled();
    fireEvent.change(second, { target: { value: '0' } });
    expect(screen.getByText(/6.25 \/ 25/)).toBeVisible();
    expect(screen.getByTestId('submit-review-btn')).toBeEnabled();
    fireEvent.change(first, { target: { value: '' } });
    expect(screen.getByTestId('submit-review-btn')).toBeDisabled();
  });

  it('links to a specific review and keeps the score when a clear is canceled', async () => {
    renderReviewWorkbench({ userId: 'reviewer', globalRole: 'student', assessmentRoles: ['grader'], submissionUserId: 'author' });
    const user = userEvent.setup();
    const row = await screen.findByRole('link', { name: /sub-1/ });
    expect(row).toHaveAttribute('href', '/review?assessmentId=a-1&submissionId=sub-1');
    const score = await screen.findByRole('spinbutton', { name: /Clarity/ });
    await user.type(score, '4');
    const clear = screen.getByRole('button', { name: '清空评分' });
    await user.click(clear);
    expect(await screen.findByRole('alertdialog')).toBeVisible();
    await user.keyboard('{Escape}');
    expect(score).toHaveValue(4);
    await waitFor(() => expect(clear).toHaveFocus());
    await user.click(clear);
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: '清空评分' }));
    expect(score).toHaveValue(null);
  });
  it('shows waive_late_penalty for Assessment Manager', async () => {
    renderReviewWorkbench({
      userId: 'u-mgr',
      globalRole: 'instructor',
      assessmentRoles: ['manager'],
      submissionUserId: 'u-stu',
    });

    const waiver = await screen.findByTestId('waive-late-penalty-control');
    fireEvent.change(screen.getByRole('spinbutton', { name: /Clarity/ }), { target: { value: '5' } });
    fireEvent.change(screen.getByRole('spinbutton', { name: /Accuracy/ }), { target: { value: '0' } });
    fireEvent.click(within(waiver).getByRole('checkbox'));
    fireEvent.click(screen.getByTestId('submit-review-btn'));
    const dialog = screen.getByRole('alertdialog');
    expect(dialog).toHaveTextContent('sub-1');
    expect(dialog).toHaveTextContent(/内部得分.*5 \/ 20/);
    expect(dialog).toHaveTextContent(/换算得分（扣分前）.*6\.25 \/ 25/);
    expect(dialog).toHaveTextContent('豁免本次提交的迟交扣分');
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
    window.localStorage.clear();
  });

  it('still counts every unselected group member after saving an item policy', async () => {
    const user = userEvent.setup();
    const group = { id: 'group', assessment_id: 'exam', problem_id: 'pg', problem_revision_id: 'rg', ordinal: 2, max_points: 30 };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/auth/me') return jsonResp({
        user: { id: 'sam', global_role: 'student' }, principal_type: 'human_session', csrf_token: 'csrf-test',
      });
      if (url === '/api/v1/assessments/exam') return jsonResp({
        assessment: { id: 'exam', title: 'Quiz', starts_at: '2025-01-01T00:00:00Z', ends_at: '2099-01-01T00:00:00Z' },
        my_roles: ['participant', 'manager'],
        items: [
          { id: 'one', assessment_id: 'exam', problem_id: 'p1', problem_revision_id: 'r1', ordinal: 1, max_points: 10 },
          { ...group, member_count: 3 },
        ],
      });
      if (url === '/api/v1/assessments/exam/items/one/revision?view=solve') return jsonResp({
        revision: {
          id: 'r1', problem_id: 'p1', title: 'One', statement_md: 'Choose a value.', plugin_id: 'builtin.objective',
          plugin_version: '1.0.0', public_problem_config: { kind: 'true_false' },
        }
      });
      if (url.startsWith('/api/v1/plugins/builtin.objective/')) return jsonResp({
        plugin_id: 'builtin.objective', requested_version: '1.0.0', resolved_version: '1.0.0',
        ui_schema: { answer_input: { widget: 'form', layout: 'objective_item', workspace_layout: 'inline_sheet' } },
      });
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [] });
      if (url.startsWith('/api/v1/problems')) return jsonResp({ problems: [{ id: 'pg', title: 'Reading quiz' }] });
      if (url === '/api/v1/assessments/exam/items/group' && init?.method === 'PATCH') {
        return jsonResp({ item: { ...group, policy_overrides: { shuffle_items: true } } });
      }
      return jsonResp({}, 404);
    });
    render(<MemoryRouter initialEntries={['/assessments/exam']}><ThemeProvider><LocaleProvider>
      <AuthProvider><CountdownProvider><Routes>
        <Route path="/assessments/:assessmentId" element={<AssessmentDetailPage />} />
      </Routes></CountdownProvider></AuthProvider>
    </LocaleProvider></ThemeProvider></MemoryRouter>);

    expect(await screen.findByTestId('assessment-answer-sheet-progress')).toHaveTextContent('0 / 4');
    await user.click(screen.getByRole('button', { name: '题目与策略' }));
    await user.click(await screen.findByRole('button', { name: 'Reading quiz' }));
    await user.selectOptions(screen.getByRole('combobox', { name: '打乱题组成员顺序' }), 'on');
    await user.click(screen.getByRole('button', { name: '保存题项' }));
    expect(await screen.findByRole('cell', { name: '强制开启' })).toBeVisible();
    await user.click(screen.getByRole('button', { name: '作答区' }));
    expect(await screen.findByTestId('assessment-answer-sheet-progress')).toHaveTextContent('0 / 4');
    expect(screen.getByRole('button', { name: /^#2 / })).toHaveAttribute('aria-expanded', 'false');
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
      if (url === '/api/v1/assessments/a-1/items/item-1/revision?view=solve') {
        return jsonResp({
          revision: {
            id: 'rev-1',
            problem_id: 'p-1',
            revision_no: 1,
            title: 'Q1',
            statement_md: 'Write an answer.',
            plugin_id: 'builtin.subjective',
            plugin_version: '1.0.0',
            public_problem_config: { answer_mode: 'online' },
            created_at: '2026-06-01T08:00:00Z',
          },
        });
      }
      if (url.startsWith('/api/v1/plugins/builtin.subjective/ui-descriptor')) {
        return jsonResp({
          plugin_id: 'builtin.subjective',
          requested_version: '1.0.0',
          resolved_version: '1.0.0',
          display_name: 'Subjective Problem',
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

    // The persistent sheet renders before the active item's answer controls are ready.
    await waitFor(() => expect(screen.getByTestId('assessment-submit-btn')).toBeEnabled());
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

  it('ignores a late item retry and keeps group answers, explicit clears and flags in their own attempt', async () => {
    const user = userEvent.setup();
    let attemptId = 'attempt-one';
    let holdRetry = false;
    const delayed = deferredResponse();
    const firstRevision = {
      id: 'r1', problem_id: 'p1', title: 'First item', statement_md: 'Old item stem',
      plugin_id: 'builtin.objective', plugin_version: '1.0.0',
      problem_config: { kind: 'true_false', points: 5, answer_key: true },
    };
    const groupRevision = {
      id: 'rg', problem_id: 'pg', title: 'Second item', statement_md: '', problem_kind: 'group',
      plugin_id: '', plugin_version: '', group_members: [{
        member_id: 'tf', ordinal: 1, points: 5, child_problem_revision_id: 'child-r1',
        title: 'True or false', statement_md: 'Five is even.', plugin_id: 'builtin.objective', plugin_version: '1.0.0',
        public_problem_config: { kind: 'true_false', points: 5 },
      }],
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/auth/me') return jsonResp({
        user: { id: 'u-stu', global_role: 'student', is_active: true }, principal_type: 'human_session',
      });
      if (url === '/api/v1/assessments/exam') return jsonResp({
        assessment: { id: 'exam', title: 'Exam', starts_at: '2026-01-01T00:00:00Z', ends_at: '2099-01-01T00:00:00Z' },
        items: [
          { id: 'one', assessment_id: 'exam', problem_id: 'p1', problem_revision_id: 'r1', ordinal: 1, max_points: 5 },
          { id: 'two', assessment_id: 'exam', problem_id: 'pg', problem_revision_id: 'rg', ordinal: 2, max_points: 5 },
        ],
        my_roles: ['participant'],
        my_attempt: { id: attemptId, user_id: 'u-stu', assessment_id: 'exam', effective_deadline: '2099-01-01T00:00:00Z' },
      });
      if (url === '/api/v1/assessments/exam/progress') return jsonResp({ attempt_id: attemptId, answered: { two: 1 } });
      if (url === '/api/v1/assessments/exam/items/one/revision?view=solve') {
        return holdRetry ? delayed.response : jsonResp({ revision: firstRevision });
      }
      if (url === '/api/v1/assessments/exam/items/two/revision?view=solve') return jsonResp({ revision: groupRevision });
      if (url.startsWith('/api/v1/plugins/builtin.objective/')) return jsonResp({
        plugin_id: 'builtin.objective', requested_version: '1.0.0', resolved_version: '1.0.0',
        answer_payload_schema: { type: 'object', properties: { boolean_answer: { type: 'boolean' } } },
        ui_schema: { answer_input: { widget: 'form', layout: 'objective_item', workspace_layout: 'inline_sheet' } },
      });
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({
        submissions: [
          {
            user_id: 'u-stu', problem_id: 'pg', problem_revision_id: 'rg', assessment_id: 'exam', assessment_item_id: 'two',
            assessment_attempt_id: 'attempt-two', answer_payload: { content: { tf: { boolean_answer: true } } }
          },
          {
            user_id: 'u-stu', problem_id: 'pg', problem_revision_id: 'rg', assessment_id: 'exam', assessment_item_id: 'two',
            assessment_attempt_id: 'attempt-one', answer_payload: { content: { tf: { boolean_answer: false } } }
          },
        ]
      });
      return jsonResp({}, 404);
    });
    function openExam() {
      return render(<MemoryRouter initialEntries={['/assessments/exam']}><ThemeProvider><LocaleProvider>
        <AuthProvider><CountdownProvider><Routes>
          <Route path="/assessments/:assessmentId" element={<AssessmentDetailPage />} />
        </Routes></CountdownProvider></AuthProvider>
      </LocaleProvider></ThemeProvider></MemoryRouter>);
    }
    const first = openExam();
    expect(await screen.findByTestId('assessment-submit-btn')).toBeDisabled();
    expect(screen.queryByTestId('objective-tf-true')).not.toBeInTheDocument();
    holdRetry = true;
    await user.click(screen.getByTestId('retry-answer'));
    await user.click(screen.getByRole('button', { name: /#2/ }));
    expect(within(await screen.findByTestId('objective-tf-false')).getByRole('radio')).toBeChecked();
    await user.click(screen.getByTestId('flag-member-tf'));
    expect(screen.getByTestId('answer-sheet-btn-tf')).toHaveAccessibleName(/^#2\.1\b/);
    expect(within(screen.getByTestId('group-member-card-tf')).getByText('#2.1')).toBeVisible();
    await user.click(screen.getByRole('button', { name: /#2\.1.*更多操作/ }));
    await user.click(screen.getByRole('menuitem', { name: '清空作答' }));
    const clear = screen.getByRole('alertdialog');
    expect(clear).toHaveAccessibleDescription(/#2\.1/);
    await user.click(within(clear).getByRole('button', { name: '清空作答' }));
    await act(async () => {
      delayed.resolve(jsonResp({ revision: { ...firstRevision, public_problem_config: { kind: 'true_false', points: 5 } } }));
    });
    expect(screen.getByText('Five is even.')).toBeInTheDocument();
    expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('0 / 2');
    first.unmount();
    holdRetry = false;
    const restored = openExam();
    await user.click(await screen.findByRole('button', { name: /#2/ }));
    expect(await screen.findByTestId('answer-sheet-btn-tf')).toHaveAttribute('data-flagged', 'true');
    expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('0 / 2');
    restored.unmount();
    attemptId = 'attempt-two';
    openExam();
    await user.click(await screen.findByRole('button', { name: /#2/ }));
    expect(within(await screen.findByTestId('objective-tf-true')).getByRole('radio')).toBeChecked();
    expect(screen.getByTestId('answer-sheet-btn-tf')).toHaveAttribute('data-flagged', 'false');
  });

  it('carries pre-start edits on both items into the first attempt only, including false and independent flags', async () => {
    const user = userEvent.setup();
    const attempt = { id: 'active', assessment_id: 'exam', user_id: 'sam', effective_deadline: '2099-01-01T00:00:00Z' };
    const native = { plugin_id: 'builtin.objective', plugin_version: '1.0.0', public_problem_config: { kind: 'true_false' } };
    const revisions = [
      { id: 'r1', problem_id: 'p1', title: 'One', statement_md: 'Choose a value.', ...native },
      {
        id: 'r2', problem_id: 'p2', title: 'Two', problem_kind: 'group', statement_md: '', group_members: [{
          member_id: 'm', ordinal: 1, points: 2, title: 'Claim', statement_md: '2 is odd.', ...native,
        }]
      },
    ];
    let started = false;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/auth/me') return jsonResp({ user: { id: 'sam', global_role: 'student' } });
      if (url === '/api/v1/assessments/exam') return jsonResp({
        assessment: { id: 'exam', title: 'Draft exam', starts_at: '2025-01-01T00:00:00Z', ends_at: '2099-01-01T00:00:00Z' },
        items: revisions.map((r, index) => ({
          id: `i${index}`, assessment_id: 'exam', problem_id: r.problem_id,
          problem_revision_id: r.id, ordinal: index + 1, max_points: 2
        })),
        my_roles: ['participant'], my_attempt: started ? attempt : null,
      });
      if (url === '/api/v1/assessments/exam/progress') return jsonResp({ attempt_id: attempt.id, answered: {} });
      if (url === '/api/v1/assessments/exam/attempts') {
        started = true;
        return jsonResp({ attempt }, 201);
      }
      const match = url.match(/\/items\/i(\d)\/revision\?view=solve$/);
      if (match) return jsonResp({ revision: revisions[Number(match[1])] });
      if (url.startsWith('/api/v1/plugins/builtin.objective/')) return jsonResp({
        plugin_id: 'builtin.objective', requested_version: '1.0.0', resolved_version: '1.0.0',
        ui_schema: { answer_input: { widget: 'form', layout: 'objective_item', workspace_layout: 'inline_sheet' } },
      });
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [] });
      return jsonResp({}, 404);
    });
    function mountExam() {
      return render(<MemoryRouter initialEntries={['/assessments/exam']}><ThemeProvider><LocaleProvider>
        <AuthProvider><CountdownProvider><Routes>
          <Route path="/assessments/:assessmentId" element={<AssessmentDetailPage />} />
        </Routes></CountdownProvider></AuthProvider>
      </LocaleProvider></ThemeProvider></MemoryRouter>);
    }
    const first = mountExam();
    await user.click(await screen.findByTestId('objective-tf-true'));
    await user.click(screen.getByRole('button', { name: /#2/ }));
    await user.click(await screen.findByTestId('objective-tf-false'));
    await user.click(screen.getByTestId('flag-member-m'));
    await user.click(screen.getByTestId('start-attempt-btn'));
    await waitFor(() => expect(screen.queryByTestId('start-attempt-btn')).toBeNull());
    expect(within(await screen.findByTestId('objective-tf-false')).getByRole('radio')).toBeChecked();
    expect(screen.getByTestId('flag-member-m')).toHaveAttribute('aria-pressed', 'true');
    await user.click(screen.getByRole('button', { name: '专注模式' }));
    expect(screen.getByRole('timer')).toHaveTextContent(/[0-9]+:[0-9]+:[0-9]+/);
    expect(screen.getByText('Two')).toBeVisible();
    expect(screen.getByTestId('group-submit-btn')).toBeEnabled();
    await user.click(screen.getByRole('button', { name: /#1/ }));
    expect(within(await screen.findByTestId('objective-tf-true')).getByRole('radio')).toBeChecked();
    expect(screen.getByRole('timer')).toBeVisible();
    expect(screen.getByTestId('assessment-submit-btn')).toBeEnabled();
    expect(screen.getByRole('button', { name: '退出专注' })).toBeVisible();
    first.unmount();
    const restored = mountExam();
    expect(within(await screen.findByTestId('objective-tf-true')).getByRole('radio')).toBeChecked();
    restored.unmount();
    attempt.id = 'next';
    mountExam();
    expect(within(await screen.findByTestId('objective-tf-true')).getByRole('radio')).not.toBeChecked();
    await user.click(screen.getByRole('button', { name: /#2/ }));
    expect(within(await screen.findByTestId('objective-tf-false')).getByRole('radio')).not.toBeChecked();
    expect(screen.getByTestId('flag-member-m')).toHaveAttribute('aria-pressed', 'false');
  });

  it('tracks objective answer-sheet count accurately and clears local draft after assessment submit', async () => {
    window.localStorage.clear();
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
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
      if (url === '/api/v1/assessments/a-obj') {
        return jsonResp({
          assessment: {
            id: 'a-obj',
            title: 'Objective Exam',
            description_md: '',
            access_mode: 'public',
            starts_at: '2026-06-01T09:00:00.000Z',
            ends_at: '2026-06-01T12:00:00.000Z',
            closed_at: null,
            late_policy: 'reject',
            cooldown_seconds: 0,
            scoring_aggregation: 'best_score',
            during_assessment: 'full_feedback',
            after_assessment: 'full_feedback',
            created_by: 'u-inst',
            created_at: '2026-06-01T08:00:00.000Z',
          },
          items: [
            {
              id: 'item-obj',
              assessment_id: 'a-obj',
              problem_id: 'p-obj',
              problem_revision_id: 'rev-obj',
              ordinal: 1,
              max_points: 10,
              created_at: '2026-06-01T08:00:00Z',
            },
          ],
          my_roles: ['participant'],
          my_attempt: {
            id: 'att-obj',
            assessment_id: 'a-obj',
            user_id: 'u-stu',
            started_at: '2026-06-01T09:00:00.000Z',
            effective_deadline: '2099-06-01T12:00:00.000Z',
          },
        });
      }
      if (url === '/api/v1/assessments/a-obj/items/item-obj/revision?view=solve') {
        return jsonResp({
          revision: {
            id: 'rev-obj',
            problem_id: 'p-obj',
            revision_no: 1,
            title: 'Objective Exam',
            statement_md: 'What is 2 + 2?',
            plugin_id: 'builtin.objective',
            plugin_version: '1.0.0',
            public_problem_config: {
              kind: 'single_choice',
              points: 10,
              options: [
                { option_id: 'opt_3', content_md: '3' },
                { option_id: 'opt_4', content_md: '4' },
              ],
            },
            created_at: '2026-06-01T08:00:00Z',
          },
        });
      }
      if (url.startsWith('/api/v1/plugins/builtin.objective/ui-descriptor')) {
        return jsonResp({
          plugin_id: 'builtin.objective',
          requested_version: '1.0.0',
          resolved_version: '1.0.0',
          display_name: 'Objective Question',
          execution_mode: 'single_shot',
          answer_payload_schema: {
            type: 'object',
            additionalProperties: false,
            properties: { selected_option_id: { type: 'string' } },
          },
          ui_schema: {
            answer_input: {
              widget: 'form',
              workspace_layout: 'inline_sheet',
              layout: 'objective_item',
            },
          },
        });
      }
      if (url.startsWith('/api/v1/submissions?')) {
        return jsonResp({ submissions: [] });
      }
      if (url === '/api/v1/assessments/a-obj/items/item-obj/submissions' && init?.method === 'POST') {
        return jsonResp(
          {
            submission: {
              id: 'sub-1',
              user_id: 'u-stu',
              problem_id: 'p-obj',
              problem_revision_id: 'rev-obj',
              assessment_id: 'a-obj',
              assessment_item_id: 'item-obj',
              is_late: false,
              late_penalty_ratio: 0,
              active_evaluation_id: 'ev-1',
              rejudge_in_progress: false,
              effective_status: 'Completed',
              effective_verdict: 'Accepted',
              effective_normalized_score: 1,
              has_review_record: false,
              late_waived: false,
              created_at: '2026-06-01T09:05:00Z',
            },
            evaluation: {
              id: 'ev-1',
              submission_id: 'sub-1',
              eval_seq: 1,
              trigger_kind: 'initial',
              status: 'Completed',
              verdict: 'Accepted',
              effective_normalized_score: 1,
              created_at: '2026-06-01T09:05:00Z',
              updated_at: '2026-06-01T09:05:01Z',
            },
          },
          201,
        );
      }
      if (url === '/api/v1/evaluations/ev-1') {
        return jsonResp({
          evaluation: {
            id: 'ev-1',
            submission_id: 'sub-1',
            eval_seq: 1,
            trigger_kind: 'initial',
            status: 'Completed',
            verdict: 'Accepted',
            effective_normalized_score: 1,
            created_at: '2026-06-01T09:05:00Z',
            updated_at: '2026-06-01T09:05:01Z',
          },
        });
      }
      return jsonResp({ error: { code: 'NOT_FOUND', message: url } }, 404);
    });

    render(
      <MemoryRouter initialEntries={['/assessments/a-obj']}>
        <ThemeProvider>
          <LocaleProvider>
            <AuthProvider>
              <CountdownProvider>
                <Routes>
                  <Route path="/assessments/:assessmentId" element={<AssessmentDetailPage />} />
                </Routes>
              </CountdownProvider>
            </AuthProvider>
          </LocaleProvider>
        </ThemeProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('assessment-answer-sheet-progress')).toBeInTheDocument();
    });
    expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('0 / 1');
    expect(screen.getByRole('heading', { name: 'Objective Exam' })).toBeVisible();

    await user.click(screen.getByTestId('objective-option-opt_4'));
    expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('1 / 1');
    expect(screen.getByTestId('local-draft-saved-badge')).toBeVisible();
    await user.click(screen.getByTestId('more-answer'));
    await user.click(screen.getByRole('menuitem', { name: '清空作答' }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '清空作答' }));
    expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('0 / 1');
    expect(within(screen.getByTestId('objective-option-opt_4')).getByRole('radio')).not.toBeChecked();
    await user.click(screen.getByTestId('objective-option-opt_4'));

    await user.click(screen.getByTestId('assessment-submit-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('subpage-report')).toBeInTheDocument();
    });
    await user.click(screen.getByTestId('subtab-solve'));
    expect(screen.queryByTestId('local-draft-saved-badge')).toBeNull();
  });
});
