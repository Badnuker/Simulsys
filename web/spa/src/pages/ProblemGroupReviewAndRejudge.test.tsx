import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { assessmentsApi } from '../api/assessments';
import { submissionsApi } from '../api/submissions';
import { ProblemGroupGradeReport } from '../components/widgets/ProblemGroupGradeReport';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { LocaleProvider } from '../contexts/LocaleContext';
import type { EvaluationView, MemberEvaluationView, User } from '../types/api';
import { ReviewForm } from './ReviewForm';
import { ReviewWorkbenchPage } from './ReviewWorkbenchPage';

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    user: GRADER_USER,
    loading: false,
    login: vi.fn(),
    register: vi.fn(),
    logout: vi.fn(),
    refresh: vi.fn(),
  }),
}));

vi.mock('../api/assessments', () => ({
  assessmentsApi: {
    list: vi.fn(),
    get: vi.fn(),
    getItemRevision: vi.fn(),
    listReviews: vi.fn(),
    createReview: vi.fn(),
    rejudgeSubmission: vi.fn(),
  },
}));

vi.mock('../api/submissions', () => ({
  submissionsApi: {
    list: vi.fn(),
    get: vi.fn(),
    getEvaluation: vi.fn(),
    getArtifactDownloadUrl: (subId: string, sha: string) => `/data/v1/submissions/${subId}/artifacts/${sha}`,
  },
}));

vi.mock('../api/problems', () => ({
  problemsApi: {
    getPluginUIDescriptor: vi.fn().mockRejectedValue(new Error('not needed')),
  },
}));

const GRADER_USER: User = {
  id: 'u-grader',
  username: 'grader_ta',
  email: 'ta@example.test',
  display_name: 'TA Grader',
  global_role: 'student',
  is_active: true,
};

const MEMBER_EVALS: MemberEvaluationView[] = [
  {
    member_id: 'm_obj',
    ordinal: 1,
    points: 40,
    child_problem_id: 'p-obj',
    child_problem_revision_id: 'r-obj',
    title: 'Objective Part',
    plugin_id: 'builtin.objective',
    plugin_version: '1.0.0',
    evaluation_id: 'ev-m-obj',
    eval_seq: 1,
    status: 'Completed',
    verdict: 'Accepted',
    auto_normalized_score: 1,
    effective_normalized_score: 1,
    earned_points: 40,
    next_review_seq: 0,
    summary: 'All correct',
    updated_at: '2026-01-02T00:00:00Z',
  },
  {
    member_id: 'm_sa',
    ordinal: 2,
    points: 60,
    child_problem_id: 'p-sa',
    manual_grading: {
      mode: 'analytic',
      rubric: [
        { id: 'a', label: 'Clarity', max_points: 4, levels_enabled: true, levels: [
          { id: 'partial', label: 'Some ambiguity', score: 2.5, criteria_md: 'Private reasoning' },
          { id: 'none', label: 'No explanation', score: 0 },
        ] },
        { id: 'b', label: 'Correctness', max_points: 6 },
      ],
    },
    child_problem_revision_id: 'r-sa',
    title: 'Essay Part',
    plugin_id: 'builtin.subjective',
    plugin_version: '1.0.0',
    evaluation_id: 'ev-m-sa',
    eval_seq: 1,
    status: 'AwaitingReview',
    verdict: null,
    auto_normalized_score: null,
    effective_normalized_score: null,
    next_review_seq: 0,
    summary: 'Preflight passed, awaiting human review',
    updated_at: '2026-01-02T00:00:00Z',
  },
];

const GROUP_EVAL: EvaluationView = {
  id: 'ev-parent',
  submission_id: 'sub-group-1',
  active_evaluation_id: 'ev-parent',
  eval_seq: 1,
  trigger_kind: 'initial',
  status: 'AwaitingReview',
  verdict: null,
  auto_normalized_score: null,
  effective_normalized_score: null,
  summary: '1/2 members awaiting review',
  member_evaluations: MEMBER_EVALS,
  created_at: '2026-01-02T00:00:00Z',
  updated_at: '2026-01-02T00:00:00Z',
};

function renderWithAuth(ui: React.ReactElement) {
  return render(
    <LocaleProvider>
      <MemoryRouter initialEntries={['/review?assessmentId=assess-1']}>
        <Routes>
          <Route path="/review" element={ui} />
        </Routes>
      </MemoryRouter>
    </LocaleProvider>,
  );
}

describe('Problem Group Review Workbench & Per-Member Report Actions', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.setItem('simulsys.locale', 'en-US');
  });

  afterEach(() => {
    cleanup();
  });

  it('auto-selects awaiting group member in ReviewWorkbenchPage and submits member_id + expected_review_seq + rubric', async () => {
    vi.mocked(assessmentsApi.list).mockResolvedValue({
      assessments: [
        {
          id: 'assess-1',
          title: 'Midterm Group Exam',
          description_md: '',
          access_mode: 'invite_code',
          starts_at: '2026-01-01T00:00:00Z',
          ends_at: '2026-12-31T00:00:00Z',
          late_policy: 'reject',
          cooldown_seconds: 0,
          scoring_aggregation: 'best_score',
          during_assessment: 'full_feedback',
          after_assessment: 'full_feedback',
          my_roles: ['grader'],
          created_by: 'u-inst',
          created_at: '2026-01-01T00:00:00Z',
        },
      ],
    });
    vi.mocked(assessmentsApi.get).mockResolvedValue({
      assessment: {
        id: 'assess-1',
        title: 'Midterm Group Exam',
        description_md: '',
        access_mode: 'invite_code',
        starts_at: '2026-01-01T00:00:00Z',
        ends_at: '2026-12-31T00:00:00Z',
        late_policy: 'reject',
        cooldown_seconds: 0,
        scoring_aggregation: 'best_score',
        during_assessment: 'full_feedback',
        after_assessment: 'full_feedback',
        created_by: 'u-inst',
        created_at: '2026-01-01T00:00:00Z',
      },
      items: [],
      my_roles: ['grader'],
    });
    vi.mocked(submissionsApi.list).mockResolvedValue({
      submissions: [
        {
          id: 'sub-group-1',
          user_id: 'u-stu',
          problem_id: 'prob-group',
          problem_revision_id: 'rev-group',
          assessment_id: 'assess-1',
          assessment_item_id: 'item-1',
          is_late: false,
          late_penalty_ratio: 0,
          active_evaluation_id: 'ev-parent',
          rejudge_in_progress: false,
          effective_status: 'AwaitingReview',
          effective_normalized_score: null,
          has_review_record: false,
          late_waived: false,
          created_at: '2026-01-02T00:00:00Z',
        },
      ],
    });
    vi.mocked(submissionsApi.get).mockResolvedValue({
      submission: {
        id: 'sub-group-1',
        user_id: 'u-stu',
        problem_id: 'prob-group',
        problem_revision_id: 'rev-group',
        assessment_id: 'assess-1',
        assessment_item_id: 'item-1',
        answer_payload: {
          schema_version: '1',
          content: {
            m_obj: { selected_option_id: 'opt_a' },
            m_sa: { text: 'My detailed essay proof.' },
          },
          attachments: [{ member_id: 'm_sa', reference_id: 'fig', name: 'diagram.pdf', sha256: 'abc', size_bytes: 100 }],
        },
        is_late: false,
        late_penalty_ratio: 0,
        active_evaluation_id: 'ev-parent',
        rejudge_in_progress: false,
        effective_status: 'AwaitingReview',
        effective_normalized_score: null,
        has_review_record: false,
        late_waived: false,
        created_at: '2026-01-02T00:00:00Z',
      },
    });
    vi.mocked(submissionsApi.getEvaluation).mockResolvedValue({ evaluation: GROUP_EVAL });
    vi.mocked(assessmentsApi.listReviews).mockResolvedValue({ reviews: [] });
    vi.mocked(assessmentsApi.getItemRevision).mockResolvedValue({
      revision: {
        id: 'rev-group',
        problem_id: 'prob-group',
        revision_no: 1,
        title: 'Mixed Exam Group',
        statement_md: '# Mixed Exam Group\n\nShared instructions',
        problem_kind: 'group',
        plugin_id: '',
        plugin_version: '',
        group_members: [
          {
            member_id: 'm_obj',
            ordinal: 1,
            points: 40,
            child_problem_id: 'p-obj',
            child_problem_revision_id: 'r-obj',
            child_revision_no: 1,
            title: 'Objective Part',
            statement_md: 'Pick A',
            plugin_id: 'builtin.objective',
            plugin_version: '1.0.0',
            public_problem_config: { kind: 'single_choice', options: [{ option_id: 'opt_a', content_md: 'First choice' }] },
          },
          {
            member_id: 'm_sa',
            ordinal: 2,
            points: 60,
            child_problem_id: 'p-sa',
            child_problem_revision_id: 'r-sa',
            child_revision_no: 1,
            title: 'Essay Part',
            statement_md: 'Explain clearly',
            plugin_id: 'builtin.subjective',
            plugin_version: '1.0.0',
            problem_config: {
              answer_mode: 'mixed',
              manual_grading: {
                mode: 'analytic', reference_answer_md: 'Key derivation steps',
                rubric: [
                  { id: 'a', label: 'Clarity', max_points: 4 },
                  { id: 'b', label: 'Correctness', max_points: 6 },
                ],
              },
            },
          },
        ],
        created_at: '2026-01-01T00:00:00Z',
      },
    });
    vi.mocked(assessmentsApi.createReview).mockResolvedValue({
      review: {
        id: 'rev-rec-1',
        evaluation_id: 'ev-m-sa',
        member_id: 'm_sa',
        review_seq: 1,
        kind: 'initial_review',
        reviewer_id: 'u-grader',
        normalized_score: 0.7,
        comment: 'Well explained',
        waive_late_penalty: false,
        self_review: false,
        created_at: '2026-01-02T01:00:00Z',
      },
    });

    renderWithAuth(<ReviewWorkbenchPage />);

    // Auto-selects the awaiting member m_sa and renders its answer, reference solution, and Rubric.
    await waitFor(() => {
      expect(screen.getByTestId('review-group-member-tabs')).toBeTruthy();
      expect(screen.getByTestId('review-target-member-banner').textContent).toContain('m_sa');
    });
    const answer = within(screen.getByRole('region', { name: 'Student answer' }));
    expect(answer.getByText('My detailed essay proof.')).toBeVisible();
    expect(answer.getByRole('link', { name: 'diagram.pdf' })).toBeVisible();
    expect(screen.getByText('Key derivation steps')).toBeVisible();
    expect(answer.queryByText('Explain clearly')).not.toBeInTheDocument();
    fireEvent.click(answer.getByText('Question and requirements'));
    expect(await answer.findByText('Explain clearly')).toBeVisible();
    expect(answer.getByText('Shared instructions')).toBeVisible();
    expect(answer.getByText('Mixed Exam Group')).toBeVisible();
    fireEvent.click(answer.getByTestId('review-member-tab-m_obj'));
    expect(await answer.findByText('First choice')).toBeVisible();
    expect(answer.queryByText('diagram.pdf')).not.toBeInTheDocument();
    expect(answer.queryByText('My detailed essay proof.')).not.toBeInTheDocument();
    expect(answer.queryByText('Pick A')).not.toBeInTheDocument();
    fireEvent.click(answer.getByText('Automated evaluation'));
    expect(await answer.findByText('All correct')).toBeVisible();
    fireEvent.click(answer.getByTestId('review-member-tab-m_sa'));
    expect(await answer.findByText('My detailed essay proof.')).toBeVisible();
    expect(answer.queryByText('All correct')).not.toBeInTheDocument();

    // Enter Rubric scores 3/4 + 4/6 = 7/10 = 0.7
    fireEvent.change(screen.getByRole('spinbutton', { name: /Clarity/ }), { target: { value: '3' } });
    fireEvent.change(screen.getByRole('spinbutton', { name: /Correctness/ }), { target: { value: '4' } });
    expect(screen.getByText(/42 \/ 60/)).toBeVisible();

    fireEvent.click(screen.getByTestId('submit-review-btn'));

    await waitFor(() => {
      expect(assessmentsApi.createReview).toHaveBeenCalledWith('ev-m-sa', {
        member_id: 'm_sa',
        expected_review_seq: 0,
        kind: 'initial_review',
        normalized_score: 0.7,
        score_item_scores: [
          { score_item_id: 'a', score: 3, max_score: 4, comment: '' },
          { score_item_id: 'b', score: 4, max_score: 6, comment: '' },
        ],
        comment: '',
        internal_note: '',
        waive_late_penalty: false,
      });
    });
  });

  it('identifies the submission, member and both score scales before a group override', () => {
    const member: MemberEvaluationView = { ...MEMBER_EVALS[1], status: 'Completed', effective_normalized_score: 0.9 };
    renderWithAuth(<ReviewForm reviewer="grader" submission={{
      id: 'sub-group-1', user_id: 'student', problem_id: 'pg', problem_revision_id: 'rg',
      is_late: false, late_penalty_ratio: 0, rejudge_in_progress: false, effective_status: 'Completed',
      has_review_record: true, late_waived: false, created_at: GROUP_EVAL.created_at,
    }} evaluation={GROUP_EVAL} member={member} grading={member.manual_grading} points={member.points}
      history={[]} allowWaive={false} submitting={false} setSubmitting={vi.fn()} saved={vi.fn()} reload={vi.fn()} onRevoked={vi.fn()} />);

    const score = screen.getByRole('spinbutton');
    fireEvent.change(score, { target: { value: '7' } });
    fireEvent.click(screen.getByTestId('submit-review-btn'));
    const dialog = screen.getByRole('alertdialog', { name: 'Score Override' });
    expect(dialog).toHaveTextContent('sub-group-1');
    expect(dialog).toHaveTextContent('Essay Part');
    expect(dialog).toHaveTextContent('m_sa');
    expect(dialog).toHaveTextContent(/Internal score.*7 \/ 10/);
    expect(dialog).toHaveTextContent(/Scaled score \(before penalties\).*42 \/ 60/);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(score).toHaveValue(7);
    expect(assessmentsApi.createReview).not.toHaveBeenCalled();
  });

  it('confirms an active report override with both score scales and preserves edits on cancellation or failed save', async () => {
    const member: MemberEvaluationView = { ...MEMBER_EVALS[1], status: 'Completed', effective_normalized_score: 0.9, next_review_seq: 1 };
    const refresh = vi.fn();
    vi.mocked(assessmentsApi.createReview).mockRejectedValueOnce(new Error('Review failed'));
    renderWithAuth(<GradeReportWidget evaluation={{ ...GROUP_EVAL, status: 'Completed', member_evaluations: [member] }}
      slotMode="review" canReviewMembers onRefresh={refresh} />);
    fireEvent.click(screen.getByTestId('review-member-btn-m_sa'));
    const score = screen.getByRole('spinbutton');
    fireEvent.change(score, { target: { value: '7' } });
    fireEvent.click(screen.getByTestId('member-review-submit-btn'));
    const dialog = screen.getByRole('alertdialog', { name: 'Score Override' });
    expect(dialog).toHaveTextContent('sub-group-1');
    expect(dialog).toHaveTextContent('Essay Part');
    expect(dialog).toHaveTextContent('m_sa');
    expect(dialog).toHaveTextContent(/Internal score.*7 \/ 10/);
    expect(dialog).toHaveTextContent(/Scaled score \(before penalties\).*42 \/ 60/);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(score).toHaveValue(7);
    expect(assessmentsApi.createReview).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('member-review-submit-btn'));
    const confirmation = within(screen.getByRole('alertdialog'));
    fireEvent.click(confirmation.getByRole('button', { name: 'Submit Review Record' }));
    expect(await confirmation.findByText('Review failed')).toBeVisible();
    expect(assessmentsApi.createReview).toHaveBeenCalledWith('ev-m-sa', expect.objectContaining({
      member_id: 'm_sa', expected_review_seq: 1, kind: 'score_override', normalized_score: 0.7,
    }));
    expect(refresh).not.toHaveBeenCalled();
    fireEvent.click(confirmation.getByRole('button', { name: 'Cancel' }));
    expect(score).toHaveValue(7);
  });

  it('guards an unfinished report review on cancel, Escape and page unload, including comments without marks', () => {
    renderWithAuth(<GradeReportWidget evaluation={GROUP_EVAL} slotMode="review" canReviewMembers />);
    fireEvent.click(screen.getByTestId('review-member-btn-m_sa'));
    const note = screen.getByRole('textbox', { name: /Internal Note/ });
    fireEvent.change(note, { target: { value: 'check the proof' } });
    expect(window.dispatchEvent(new Event('beforeunload', { cancelable: true }))).toBe(false);
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Cancel' }));
    expect(note).toHaveValue('check the proof');
    fireEvent.keyDown(document, { key: 'Escape' });
    fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Discard changes' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(window.dispatchEvent(new Event('beforeunload', { cancelable: true }))).toBe(true);
    expect(assessmentsApi.createReview).not.toHaveBeenCalled();
  });

  it('shows historical group results without offering writes to the active evaluation', () => {
    renderWithAuth(<GradeReportWidget evaluation={{ ...GROUP_EVAL, active_evaluation_id: 'newer' }}
      slotMode="review" canReviewMembers canRejudgeMembers />);
    expect(screen.getByText('All correct')).toBeVisible();
    expect(screen.queryByTestId('review-member-btn-m_sa')).not.toBeInTheDocument();
    expect(screen.queryByTestId('rejudge-member-btn-m_obj')).not.toBeInTheDocument();
  });

  it('gates Rejudge This Member and Manual Review buttons by permission and dispatches targeted member calls', async () => {
    const onRefresh = vi.fn();
    vi.mocked(assessmentsApi.rejudgeSubmission).mockResolvedValue({ evaluation: GROUP_EVAL });
    vi.mocked(assessmentsApi.createReview).mockResolvedValue({
      review: {
        id: 'rev-rec-2',
        evaluation_id: 'ev-m-sa',
        member_id: 'm_sa',
        review_seq: 1,
        kind: 'initial_review',
        reviewer_id: 'u-grader',
        normalized_score: 0.85,
        comment: '',
        waive_late_penalty: false,
        self_review: false,
        created_at: '2026-01-02T01:00:00Z',
      },
    });

    // 1. Student view: action buttons must NOT render.
    const { rerender } = render(
      <LocaleProvider>
        <ProblemGroupGradeReport
          evaluation={GROUP_EVAL}
          submissionId="sub-group-1"
          memberEvaluations={MEMBER_EVALS}
          canRejudgeMembers={false}
          canReviewMembers={false}
        />
      </LocaleProvider>,
    );
    expect(screen.queryByTestId('rejudge-member-btn-m_obj')).toBeNull();
    expect(screen.queryByTestId('review-member-btn-m_sa')).toBeNull();

    // 2. Staff view: both actions render and target the exact member_id.
    rerender(
      <LocaleProvider>
        <ProblemGroupGradeReport
          evaluation={GROUP_EVAL}
          submissionId="sub-group-1"
          memberEvaluations={MEMBER_EVALS}
          canRejudgeMembers={true}
          canReviewMembers={true}
          onRefresh={onRefresh}
        />
      </LocaleProvider>,
    );

    fireEvent.click(screen.getByTestId('rejudge-member-btn-m_obj'));
    const confirm = within(screen.getByRole('alertdialog'));
    expect(confirm.getByText(/Objective Part/)).toHaveTextContent('sub-group-1');
    fireEvent.click(confirm.getByRole('button', { name: /取消|Cancel/ }));
    expect(assessmentsApi.rejudgeSubmission).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('rejudge-member-btn-m_obj'));
    fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: /仅重测此题|Rejudge This Member/ }));
    await waitFor(() => {
      expect(assessmentsApi.rejudgeSubmission).toHaveBeenCalledWith('sub-group-1', {
        member_id: 'm_obj',
      });
    });
    expect(onRefresh).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId('review-member-btn-m_sa'));
    expect(screen.getByTestId('member-manual-review-modal')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /No explanation/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('spinbutton', { name: /Clarity/ })).toHaveValue(0);
    fireEvent.click(screen.getByRole('button', { name: /Some ambiguity/ }));
    expect(screen.getByRole('spinbutton', { name: /Clarity/ })).toHaveValue(2.5);
    expect(screen.getByTestId('member-review-submit-btn')).toBeDisabled();
    fireEvent.change(screen.getByRole('spinbutton', { name: /Correctness/ }), { target: { value: '6' } });
    fireEvent.click(screen.getByTestId('member-review-submit-btn'));

    await waitFor(() => {
      expect(assessmentsApi.createReview).toHaveBeenCalledWith('ev-m-sa', {
        member_id: 'm_sa',
        expected_review_seq: 0,
        kind: 'initial_review',
        normalized_score: 0.85,
        score_item_scores: [
          { score_item_id: 'a', score: 2.5, max_score: 4, comment: '' },
          { score_item_id: 'b', score: 6, max_score: 6, comment: '' },
        ],
        comment: '',
        internal_note: '',
        waive_late_penalty: false,
      });
    });
    expect(onRefresh).toHaveBeenCalledTimes(2);
  });
});
