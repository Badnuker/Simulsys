import { fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import type {
  EvaluationView,
  GroupRevisionMemberPublicView,
  PluginUIDescriptor,
} from '../../types/api';
import {
  buildGroupSubmissionContent,
  descriptorKey,
  mergePreservedGroupAnswers,
} from '../../utils/groupSolving';
import { GradeReportWidget } from './GradeReportWidget';
import { ProblemGroupSolver } from './ProblemGroupSolver';

function renderWithLocale(ui: React.ReactNode) {
  window.localStorage.setItem('simulsys.locale', 'en-US');
  return render(
    <ThemeProvider>
      <LocaleProvider>{ui}</LocaleProvider>
    </ThemeProvider>,
  );
}

const objectiveDescriptor: PluginUIDescriptor = {
  plugin_id: 'builtin.objective',
  requested_version: '1.0.0',
  resolved_version: '1.0.0',
  display_name: 'Objective',
  execution_mode: 'single_shot',
  answer_payload_schema: { type: 'object' },
  ui_schema: {
    answer_input: { widget: 'form', workspace_layout: 'inline_sheet', layout: 'objective_item' },
  },
};

const customSlotDescriptor: PluginUIDescriptor = {
  plugin_id: 'thirdparty.sim_slots',
  requested_version: '1.0.0',
  resolved_version: '1.0.0',
  display_name: 'Custom Sim',
  execution_mode: 'staged_dag',
  answer_payload_schema: { type: 'object' },
  assets_base_url: '/plugin-assets/thirdparty.sim_slots/1.0.0',
  ui_slots: {
    answer_input: { entry: 'answer.html', mode: 'replace' },
    report_viewer: { entry: 'report.html', mode: 'augment' },
  },
};

const pureObjectiveMembers: GroupRevisionMemberPublicView[] = [
  {
    member_id: 'm1',
    ordinal: 1,
    points: 20,
    child_problem_id: 'p1',
    child_problem_revision_id: 'r1',
    child_revision_no: 1,
    title: 'Single Choice Q1',
    statement_md: 'Pick Alpha.',
    plugin_id: 'builtin.objective',
    plugin_version: '1.0.0',
    public_problem_config: {
      kind: 'single_choice',
      points: 20,
      options: [
        { option_id: 'opt_a', content_md: 'Alpha' },
        { option_id: 'opt_b', content_md: 'Beta' },
      ],
    },
  },
  {
    member_id: 'm2',
    ordinal: 2,
    points: 30,
    child_problem_id: 'p2',
    child_problem_revision_id: 'r2',
    child_revision_no: 1,
    title: 'True/False Q2',
    statement_md: 'Earth orbits the Sun.',
    plugin_id: 'builtin.objective',
    plugin_version: '1.0.0',
    public_problem_config: {
      kind: 'true_false',
      points: 30,
    },
  },
];

describe('ProblemGroupSolver', () => {
  it('renders pure-objective stream with sticky Answer Sheet, accurate count, flag uncertain, and unanswered confirmation', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const onFlag = vi.fn();
    const onMemberChange = vi.fn();

    renderWithLocale(
      <ProblemGroupSolver
        title="Pure Objective Quiz"
        statementMd="Answer both questions."
        members={pureObjectiveMembers}
        descriptors={{
          [descriptorKey('builtin.objective', '1.0.0')]: objectiveDescriptor,
        }}
        answersByMember={{
          m1: { selected_option_id: 'opt_a' },
          m2: {},
        }}
        files={{}}
        flaggedMembers={['m2']}
        onMemberAnswerChange={onMemberChange}
        onAttachmentsChange={() => undefined}
        onToggleFlag={onFlag}
        onSubmitGroup={onSubmit}
        submitting={false}
        draftSavedLocally
      />,
    );

    expect(screen.getByTestId('group-solver-pure-objective')).toBeInTheDocument();
    expect(screen.getByText('Pick Alpha.')).toBeVisible();
    expect(screen.getByRole('radio', { name: /Alpha/ })).toBeChecked();
    await user.click(screen.getByRole('button', { name: 'More actions for question 1' }));
    await user.click(screen.getByRole('menuitem', { name: 'Clear answer' }));
    expect(onMemberChange).not.toHaveBeenCalled();
    expect(screen.getByRole('alertdialog')).toHaveAccessibleDescription(/question 1\?/);
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Clear answer' }));
    expect(onMemberChange).toHaveBeenCalledWith('m1', {});
    expect(screen.getByTestId('group-answer-sheet')).toBeInTheDocument();
    expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('1 / 2');
    expect(screen.getByTestId('group-flagged-count')).toHaveTextContent('1 flagged');
    expect(screen.getByTestId('local-draft-saved-badge')).toBeInTheDocument();

    // Toggle flag on m1
    fireEvent.click(screen.getByTestId('flag-member-m1'));
    expect(onFlag).toHaveBeenCalledWith('m1');

    // Clicking Submit Group with m2 unanswered opens confirmation modal listing m2
    fireEvent.click(screen.getByTestId('group-submit-btn'));
    expect(onSubmit).not.toHaveBeenCalled();
    const modal = screen.getByTestId('group-unanswered-confirm-modal');
    expect(modal).toHaveTextContent('True/False Q2');

    // Confirming submits anyway
    fireEvent.click(screen.getByTestId('group-confirm-submit-btn'));
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });

  it('shows both sides of a member sample once when its coding workspace opens', async () => {
    const user = userEvent.setup();
    const member = {
      ...pureObjectiveMembers[0], plugin_id: 'plugin.oi_coding', title: 'Double the values',
      statement_md: '## 样例 #1\n\n### 样例输入 #1\n\n```\n2\n5\n```\n\n### 样例输出 #1\n\n```\n4\n10\n```',
      public_problem_config: { allowed_languages: ['cpp'] },
    };
    renderWithLocale(<ProblemGroupSolver title="Lab" statementMd="" members={[member]}
      descriptors={{ [descriptorKey(member.plugin_id, member.plugin_version)]: {
        ...objectiveDescriptor, plugin_id: member.plugin_id, ui_schema: { answer_input: { widget: 'code_editor' } },
      } }} answersByMember={{ m1: {} }} flaggedMembers={[]} onMemberAnswerChange={vi.fn()} onToggleFlag={vi.fn()} />);
    await user.click(screen.getByTestId('toggle-member-m1'));
    expect(screen.getByLabelText('Sample Input #1').textContent).toBe('2\n5');
    expect(screen.getByLabelText('Sample Output #1').textContent).toBe('4\n10');
    await user.click(screen.getByRole('button', { name: 'Copy Sample Output #1' }));
    expect(await navigator.clipboard.readText()).toBe('4\n10');
  });

  it('renders heterogeneous group with pinned material, nav sidebar, and lazy-mounted sandboxed Plugin UI Slot', () => {
    const heteroMembers: GroupRevisionMemberPublicView[] = [
      pureObjectiveMembers[0],
      {
        member_id: 'm_slot',
        ordinal: 2,
        points: 80,
        child_problem_id: 'p_slot',
        child_problem_revision_id: 'r_slot',
        child_revision_no: 1,
        title: 'Hardware Sim Task',
        statement_md: 'Design the circuit.',
        plugin_id: 'thirdparty.sim_slots',
        plugin_version: '1.0.0',
        public_problem_config: {},
      },
    ];

    const { container } = renderWithLocale(
      <ProblemGroupSolver
        title="Heterogeneous Lab"
        statementMd="Pinned shared lab specification."
        members={heteroMembers}
        descriptors={{
          [descriptorKey('builtin.objective', '1.0.0')]: objectiveDescriptor,
          [descriptorKey('thirdparty.sim_slots', '1.0.0')]: customSlotDescriptor,
        }}
        answersByMember={{ m1: { selected_option_id: 'opt_a' }, m_slot: {} }}
        files={{}}
        flaggedMembers={[]}
        onMemberAnswerChange={() => undefined}
        onAttachmentsChange={() => undefined}
        onToggleFlag={() => undefined}
        onSubmitGroup={() => undefined}
        submitting={false}
      />,
    );

    expect(screen.getByTestId('group-solver-heterogeneous')).toBeInTheDocument();
    expect(screen.getByTestId('group-shared-material')).toHaveTextContent(
      'Pinned shared lab specification.',
    );
    expect(screen.getByTestId('group-member-nav')).toBeInTheDocument();

    // Heavy custom slot is collapsed & lazy-mounted (zero iframe initially!)
    expect(screen.getByTestId('toggle-member-m_slot')).toHaveAttribute('aria-expanded', 'false');
    expect(container.querySelector('iframe')).toBeNull();

    // Expanding mounts sandboxed iframe with strict sandbox="allow-scripts"
    fireEvent.click(screen.getByTestId('toggle-member-m_slot'));
    const iframe = container.querySelector('iframe');
    expect(iframe).not.toBeNull();
    expect(iframe?.getAttribute('sandbox')).toBe('allow-scripts');
  });

  it('keeps partially filled answers for scoring, including after clearing a previously submitted answer', () => {
    const fill = {
      ...pureObjectiveMembers[0],
      title: 'Complete the equation',
      statement_md: '{{a}} + {{b}} = {{c}}',
      public_problem_config: {
        kind: 'fill_blank', blanks: [{ blank_id: 'a' }, { blank_id: 'b' }, { blank_id: 'c' }],
      },
    };
    const members = [fill, pureObjectiveMembers[1]];
    const descriptors = { [descriptorKey('builtin.objective', '1.0.0')]: objectiveDescriptor };
    const saved = { m1: { blank_answers: { a: '2', b: '3', c: '5' } }, m2: { boolean_answer: false } };
    const partial = { blank_answers: { a: '2' } };
    const draft = { answers: { m1: partial }, flagged: ['m1'] };
    const restored = mergePreservedGroupAnswers(members, draft, saved, descriptors);
    expect(buildGroupSubmissionContent(members, restored.answers, descriptors)).toEqual({
      m1: partial, m2: { boolean_answer: false },
    });
    const cleared = mergePreservedGroupAnswers(members, { ...draft, answers: { m1: {} } }, saved, descriptors);
    expect(buildGroupSubmissionContent(members, cleared.answers, descriptors)).toEqual({ m2: saved.m2 });
    expect(cleared.flagged).toEqual(['m1']);

    renderWithLocale(
      <ProblemGroupSolver title="Quiz" statementMd="" members={members} descriptors={descriptors}
        answersByMember={restored.answers} flaggedMembers={restored.flagged} files={{}}
        onMemberAnswerChange={vi.fn()} onToggleFlag={vi.fn()} onAttachmentsChange={vi.fn()}
        submitting={false} onSubmitGroup={vi.fn()} />,
    );
    expect(screen.getByTestId('group-member-progress-m1')).toHaveTextContent('1 / 3');
    expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('1 / 2');
    fireEvent.click(screen.getByTestId('group-submit-btn'));
    const confirm = screen.getByRole('dialog');
    expect(confirm).toHaveTextContent('Complete the equation');
    expect(confirm).toHaveTextContent('1 / 3');
    expect(confirm).not.toHaveTextContent('True/False Q2');
  });

  it('blocks submission of an incomplete projection, not a legacy empty stem, without exposing schema keys', () => {
    const retry = vi.fn();
    const desc = {
      ...objectiveDescriptor, answer_payload_schema: {
        type: 'object', properties: { selected_option_id: { type: 'string' }, boolean_answer: { type: 'boolean' } },
      }
    };
    renderWithLocale(
      <ProblemGroupSolver title="Quiz" statementMd="" parentOrdinal={2} members={[
        { ...pureObjectiveMembers[0], public_problem_config: undefined },
        { ...pureObjectiveMembers[1], statement_md: '' },
      ]} descriptors={{ [descriptorKey('builtin.objective', '1.0.0')]: desc }}
        answersByMember={{ m2: { boolean_answer: false } }} flaggedMembers={[]} files={{}}
        onMemberAnswerChange={vi.fn()} onToggleFlag={vi.fn()} onAttachmentsChange={vi.fn()}
        submitting={false} onSubmitGroup={vi.fn()} onRetryMember={retry} />,
    );
    expect(screen.queryByText(/selected_option_id|boolean_answer/)).toBeNull();
    expect(screen.getByRole('alert')).toHaveTextContent('Question #2.1 failed to load');
    expect(screen.getByTestId('group-submit-btn')).toBeDisabled();
    expect(screen.getByText('True/False Q2')).toBeVisible();
    expect(screen.getByRole('radio', { name: /False/ })).toBeChecked();
    fireEvent.click(screen.getByTestId('retry-member-m1'));
    expect(retry).toHaveBeenCalledWith('m1');
  });

  it('preserves untouched member answers across multi-attempt submissions and omits unanswered members', () => {
    const descMap = {
      [descriptorKey('builtin.objective', '1.0.0')]: objectiveDescriptor,
    };
    const merged = mergePreservedGroupAnswers(
      pureObjectiveMembers,
      { answers: { m2: { boolean_answer: true } }, flagged: ['m1'] },
      { m1: { selected_option_id: 'opt_a' } },
      descMap,
    );
    expect(merged.answers.m1).toEqual({ selected_option_id: 'opt_a' });
    expect(merged.answers.m2).toEqual({ boolean_answer: true });
    expect(merged.flagged).toEqual(['m1']);

    const payload = buildGroupSubmissionContent(
      pureObjectiveMembers,
      { m1: { selected_option_id: 'opt_a' }, m2: {} },
      descMap,
    );
    expect(Object.keys(payload)).toEqual(['m1']);
  });
});

describe('ProblemGroupGradeReport via GradeReportWidget', () => {
  it('renders heterogeneous aggregate banner, per-member status pills, ObjectiveGradeCard, and lazy custom report_viewer slot', () => {
    const evalView: EvaluationView = {
      id: 'eval-parent',
      submission_id: 'sub-1',
      eval_seq: 1,
      trigger_kind: 'initial',
      status: 'Running',
      verdict: null,
      auto_normalized_score: null,
      effective_normalized_score: null,
      summary: '1/3 members evaluated',
      created_at: '2026-06-01T10:00:00Z',
      updated_at: '2026-06-01T10:00:01Z',
      member_evaluations: [
        {
          member_id: 'm1',
          ordinal: 1,
          points: 20,
          child_problem_id: 'p1',
          child_problem_revision_id: 'r1',
          title: 'Single Choice Q1',
          plugin_id: 'builtin.objective',
          plugin_version: '1.0.0',
          evaluation_id: 'eval-m1',
          status: 'Completed',
          verdict: 'Accepted',
          auto_normalized_score: 1,
          effective_normalized_score: 1,
          earned_points: 20,
          updated_at: '2026-06-01T10:00:01Z',
          report: {
            verdict: 'Accepted',
            normalized_score: 1,
            raw_score: 20,
            raw_max_score: 20,
            metrics: {
              objective: {
                kind: 'single_choice',
                options: [
                  { option_id: 'opt_a', content_md: 'Alpha' },
                  { option_id: 'opt_b', content_md: 'Beta' },
                ],
                student_answer: { selected_option_id: 'opt_a' },
                reference_answer: 'opt_a',
                explanation_md: 'Alpha is correct.',
                feedback_revealed: true,
              },
            },
          },
        },
        {
          member_id: 'm_slot',
          ordinal: 2,
          points: 50,
          child_problem_id: 'p_slot',
          child_problem_revision_id: 'r_slot',
          title: 'Hardware Sim Task',
          plugin_id: 'thirdparty.sim_slots',
          plugin_version: '1.0.0',
          evaluation_id: 'eval-m2',
          status: 'Completed',
          verdict: 'Accepted',
          auto_normalized_score: 1,
          effective_normalized_score: 1,
          earned_points: 50,
          updated_at: '2026-06-01T10:00:01Z',
          report: {
            verdict: 'Accepted',
            normalized_score: 1,
            summary: 'Waveform verified.',
            stages: [{ stage_id: 'timing', case_runs: [{ case_id: 'latency', verdict: 'Accepted' }] }],
            artifacts: [{ sha256: 'a'.repeat(64), name: 'wave.vcd', size_bytes: 64 }],
          },
        },
        {
          member_id: 'm_sa',
          ordinal: 3,
          points: 30,
          child_problem_id: 'p_sa',
          child_problem_revision_id: 'r_sa',
          title: 'Essay Q3',
          plugin_id: 'builtin.subjective',
          plugin_version: '1.0.0',
          evaluation_id: 'eval-m3',
          status: 'AwaitingReview',
          verdict: null,
          updated_at: '2026-06-01T10:00:01Z',
        },
      ],
    };

    const { container } = renderWithLocale(
      <GradeReportWidget
        evaluation={evalView}
        submissionId="sub-1"
        memberDescriptors={{
          [descriptorKey('builtin.objective', '1.0.0')]: objectiveDescriptor,
          [descriptorKey('thirdparty.sim_slots', '1.0.0')]: customSlotDescriptor,
        }}
      />,
    );

    expect(screen.getByTestId('group-report-heterogeneous')).toBeInTheDocument();
    expect(screen.getByTestId('group-member-pill-m1')).toHaveTextContent('20/20');
    expect(screen.getByTestId('group-member-pill-m_sa')).toBeInTheDocument();
    expect(screen.getByTestId('objective-grade-card')).toBeInTheDocument();
    expect(screen.getByTestId('group-member-awaiting-review-m_sa')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /timing/ }));
    expect(screen.getByRole('row', { name: /latency/ })).toHaveTextContent('Accepted');
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute(
      'href', `/data/v1/submissions/sub-1/artifacts/${'a'.repeat(64)}?member_id=m_slot`,
    );

    // Custom report_viewer slot is lazy-mounted on demand with strict sandbox="allow-scripts"
    expect(container.querySelector('iframe')).toBeNull();
    fireEvent.click(screen.getByTestId('load-member-report-slot-m_slot'));
    const iframe = container.querySelector('iframe');
    expect(iframe).not.toBeNull();
    expect(iframe?.getAttribute('sandbox')).toBe('allow-scripts');
  });

  it('uses the submitted choice only for members without their own objective grade card', () => {
    const run: EvaluationView = {
      id: 'parent', submission_id: 'sub', eval_seq: 1, trigger_kind: 'initial', status: 'Completed',
      created_at: '2026-06-01T10:00:00Z', updated_at: '2026-06-01T10:00:01Z',
      member_evaluations: pureObjectiveMembers.map(member => ({ ...member, status: 'Completed',
        updated_at: '2026-06-01T10:00:01Z', evaluation_id: `run-${member.member_id}`,
        report: member.member_id === 'm1' ? null : { verdict: null, normalized_score: null, metrics: {
          objective: { kind: 'true_false', student_answer: { boolean_answer: false } },
        } },
      })),
    };
    renderWithLocale(<GradeReportWidget evaluation={run} groupMembers={pureObjectiveMembers} submission={{
      id: 'sub', user_id: 'user', problem_id: 'group', problem_revision_id: 'rev', is_late: false,
      late_penalty_ratio: 0, rejudge_in_progress: false, effective_status: 'Completed', has_review_record: false,
      late_waived: false, created_at: run.created_at, answer_payload: { schema_version: '1', content: {
        m1: { selected_option_id: 'opt_b' }, m2: { boolean_answer: false },
      } },
    }} />);
    const first = screen.getByTestId('group-member-report-m1');
    expect(first).toHaveTextContent('Beta');
    expect(first).not.toHaveTextContent('Alpha');
    const second = within(screen.getByTestId('group-member-report-m2'));
    expect(second.getByTestId('objective-grade-card')).toBeVisible();
    expect(second.queryByRole('region', { name: 'My answer' })).toBeNull();
  });

  it('renders full ObjectiveGradeCard for unanswered objective members with synthesized metrics', () => {
    const evalView: EvaluationView = {
      id: 'eval-unans',
      submission_id: 'sub-unans',
      eval_seq: 1,
      trigger_kind: 'initial',
      status: 'Completed',
      verdict: 'WrongAnswer',
      auto_normalized_score: 0,
      effective_normalized_score: 0,
      summary: '0/10',
      created_at: '2026-06-01T10:00:00Z',
      updated_at: '2026-06-01T10:00:01Z',
      member_evaluations: [
        {
          member_id: 'm1',
          ordinal: 1,
          points: 10,
          child_problem_id: 'p1',
          child_problem_revision_id: 'r1',
          title: 'Skipped Single Choice',
          plugin_id: 'builtin.objective',
          plugin_version: '1.0.0',
          evaluation_id: 'eval-m1',
          status: 'Completed',
          verdict: 'WrongAnswer',
          auto_normalized_score: 0,
          effective_normalized_score: 0,
          earned_points: 0,
          summary: 'Unanswered',
          updated_at: '2026-06-01T10:00:01Z',
          report: {
            verdict: 'WrongAnswer',
            normalized_score: 0,
            raw_score: 0,
            raw_max_score: 10,
            summary: 'Unanswered',
            metrics: {
              objective: {
                kind: 'single_choice',
                unanswered: true,
                options: [
                  { option_id: 'opt_a', content_md: 'Alpha' },
                  { option_id: 'opt_b', content_md: 'Beta' },
                ],
                student_answer: { selected_option_id: null },
                reference_answer: 'opt_b',
                explanation_md: 'Beta is correct.',
                feedback_revealed: true,
              },
            },
          },
        },
      ],
    };

    renderWithLocale(
      <GradeReportWidget
        evaluation={evalView}
        submissionId="sub-unans"
        memberDescriptors={{
          [descriptorKey('builtin.objective', '1.0.0')]: objectiveDescriptor,
        }}
      />,
    );

    expect(screen.getByTestId('group-report-pure-objective')).toBeInTheDocument();
    expect(screen.getByTestId('objective-grade-card')).toBeInTheDocument();
    expect(screen.getByTestId('objective-report-option-opt_a')).toBeInTheDocument();
    expect(screen.getByTestId('objective-ref-option-opt_b')).toBeInTheDocument();
    expect(screen.getByTestId('objective-report-explanation')).toHaveTextContent('Beta is correct.');
  });
});
