import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { deferredResponse } from '../test/deferred-response';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';
import type { EvaluationView, PluginUIDescriptor, ProblemSummary, SubmissionView } from '../types/api';
import { ProblemDetailPage } from './ProblemDetailPage';
import { SubmissionsPage } from './SubmissionsPage';
import { ProblemsPage } from './ProblemsPage';

const student = { id: 'u1', global_role: 'student' };
vi.mock('../contexts/AuthContext', () => ({
  useOptionalAuth: () => ({ user: student }),
}));

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

const choiceConfig = {
  kind: 'single_choice', points: 10,
  options: [{ option_id: 'a', content_md: 'Alpha' }, { option_id: 'b', content_md: 'Beta' }],
};
const choiceDescriptor: PluginUIDescriptor = {
  plugin_id: 'builtin.objective', requested_version: '1.0.0', resolved_version: '1.0.1',
  display_name: 'Objective', execution_mode: 'single_shot',
  answer_payload_schema: { type: 'object', properties: { selected_option_id: { type: 'string' } } },
  ui_schema: { answer_input: { widget: 'form', workspace_layout: 'inline_sheet', layout: 'objective_item' } },
};

function essayDetail(revisionId: string) {
  const plugin = { plugin_id: 'builtin.subjective', plugin_version: '1.0.0' };
  const title = `Essay ${revisionId}`;
  return {
    problem: {
      ...plugin, id: 'essay', title, latest_revision_id: revisionId, visibility: 'public',
      latest_revision: {
        ...plugin, id: revisionId, problem_id: 'essay', title, statement_md: 'Explain the result.',
        public_problem_config: { answer_mode: 'mixed', max_attachments: 2 }
      },
      ui_descriptors: [{
        ...plugin, requested_version: '1.0.0', resolved_version: '1.0.0',
        answer_payload_schema: { type: 'object' },
        ui_schema: { answer_input: { widget: 'markdown_editor', attachments_widget: 'attachment_uploader' } }
      }],
    }
  };
}

function renderProblemDetail(initialEntry: string) {
  return render(
    <ThemeProvider>
      <LocaleProvider>
        <MemoryRouter initialEntries={[initialEntry]}>
          <Routes>
            <Route path="/problems/:problemId" element={<ProblemDetailPage />} />
            <Route path="/submissions" element={<SubmissionsPage />} />
          </Routes>
        </MemoryRouter>
      </LocaleProvider>
    </ThemeProvider>,
  );
}

describe('Student 3-subpage workflow across all 3 active plugin ui_schemas', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    student.id = 'u1';
    window.localStorage.clear();
  });

  it('distinguishes an unpublished problem from a missing one without loading authoring fields', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResp({ error: { code: 'NO_PUBLISHED_REVISION', message: 'not published' } }, 404),
    );
    renderProblemDetail('/problems/draft');
    expect(await screen.findByRole('alert')).toHaveTextContent('尚未发布可用版本');
    expect(screen.queryByTestId('submit-answer-button')).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalledWith('/api/v1/problems/draft', expect.anything());
  });

  it('requires projected inputs, retries only the pinned plugin, and preserves a clear over the last own practice answer', async () => {
    const user = userEvent.setup();
    let phase = 'unprojected';
    const submission = {
      user_id: 'u1', problem_id: 'quiz', problem_revision_id: 'r1',
      answer_payload: { content: { selected_option_id: 'a' } },
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/problems/quiz?view=solve') {
        return jsonResp({
          problem: {
            id: 'quiz', title: 'Draft title', statement_md: 'Draft stem', is_maintainer: true,
            ui_descriptors: [phase === 'wrong-plugin' ? { ...choiceDescriptor, requested_version: '2.0.0' } : choiceDescriptor],
            plugin_id: 'builtin.subjective', latest_revision_id: 'r1',
            latest_revision: {
              id: 'r1', problem_id: 'quiz', revision_no: 1, title: '', statement_md: '',
              plugin_id: 'builtin.objective', plugin_version: '1.0.0',
              public_problem_config: phase === 'unprojected' ? undefined : choiceConfig,
              problem_config: { ...choiceConfig, answer_key: 'b', explanation_md: 'Private explanation' },
            },
          }
        });
      }
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({
        submissions: [
          { ...submission, user_id: 'other' },
          { ...submission, problem_revision_id: 'r0' },
          { ...submission, assessment_id: 'exam' },
          { ...submission, answer_payload: { content: { selected_option_id: 'b' } } },
        ]
      });
      return jsonResp({}, 404);
    });
    const first = renderProblemDetail('/problems/quiz');
    expect(await screen.findByTestId('submit-answer-button')).toBeDisabled();
    expect(screen.queryByText('Alpha')).not.toBeInTheDocument();
    expect(screen.queryByText('selected_option_id')).not.toBeInTheDocument();
    // A retry must not rehydrate a draft changed in another tab over the open answer.
    window.localStorage.setItem('simulsys.answer_draft.v1:problem:quiz:rev:r1:user:u1', JSON.stringify(submission.answer_payload.content));
    phase = 'wrong-plugin';
    await user.click(screen.getByTestId('retry-answer'));
    expect(await screen.findByText(/已保留你的作答/)).toBeInTheDocument();
    expect(screen.getByTestId('submit-answer-button')).toBeDisabled();
    phase = 'ready';
    await user.click(screen.getByTestId('retry-answer'));
    const beta = await screen.findByTestId('objective-option-b');
    expect(within(beta).getByRole('radio')).toBeChecked();
    expect(screen.queryByText(/Draft title|Draft stem|Private explanation/)).not.toBeInTheDocument();
    expect(screen.queryByTestId('local-draft-saved-badge')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('more-answer'));
    await user.click(screen.getByRole('menuitem', { name: '清空作答' }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '清空作答' }));
    expect(screen.getByTestId('answer-sheet-progress')).toHaveTextContent('0 / 1');
    first.unmount();
    renderProblemDetail('/problems/quiz');
    expect(within(await screen.findByTestId('objective-option-b')).getByRole('radio')).not.toBeChecked();
    expect(screen.getByTestId('answer-sheet-progress')).toHaveTextContent('0 / 1');
  });

  it('cancels stale reads and restores only untouched answers if history arrives while editing', async () => {
    const user = userEvent.setup();
    const pending: Array<ReturnType<typeof deferredResponse>> = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/problems/set?view=solve') return jsonResp({
        problem: {
          id: 'set', latest_revision_id: 'r1', ui_descriptors: [choiceDescriptor], latest_revision: {
            id: 'r1', problem_id: 'set', revision_no: 1, title: 'A quiz', statement_md: '', problem_kind: 'group',
            group_members: ['first', 'second'].map((id) => ({
              member_id: id, title: id, statement_md: 'Choose one', points: 1, plugin_id: 'builtin.objective',
              plugin_version: '1.0.0', public_problem_config: choiceConfig,
            })),
          },
        }
      });
      if (url.startsWith('/api/v1/submissions?')) {
        const held = deferredResponse({ signal: init?.signal ?? undefined });
        pending.push(held);
        return held.response;
      }
      return jsonResp({}, 404);
    });
    const original = renderProblemDetail('/problems/set');
    await screen.findByTestId('group-member-card-first');
    original.unmount();
    await pending[0].waitForCancellation();
    expect(pending[0].cancelled).toBe(true);
    renderProblemDetail('/problems/set');
    const first = within(await screen.findByTestId('group-member-card-first'));
    const second = within(screen.getByTestId('group-member-card-second'));
    await user.click(first.getByRole('radio', { name: /Alpha/ }));
    await user.click(screen.getByTestId('flag-member-second'));
    expect(screen.getByTestId('group-submit-btn')).toBeDisabled();
    await waitFor(() => expect(pending).toHaveLength(2));
    pending[1].json({
      submissions: [{
        id: 's', user_id: 'u1', problem_id: 'set', problem_revision_id: 'r1',
        answer_payload: { content: { first: { selected_option_id: 'b' }, second: { selected_option_id: 'b' } } },
      }]
    });
    await waitFor(() => expect(second.getByRole('radio', { name: /Beta/ })).toBeChecked());
    expect(first.getByRole('radio', { name: /Alpha/ })).toBeChecked();
    expect(screen.getByTestId('flag-member-second')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('group-submit-btn')).toBeEnabled();
  });

  it('does not persist defaults as clears when only a flag changes while history is offline', async () => {
    const user = userEvent.setup();
    let offline = true;
    const revision = {
      id: 'set-r1', problem_id: 'set', title: 'Set', problem_kind: 'group', statement_md: '',
      group_members: ['a', 'b'].map((id) => ({
        member_id: id, title: id, statement_md: `Pick ${id}`,
        points: 2, plugin_id: 'builtin.objective', plugin_version: '1.0.0', public_problem_config: choiceConfig
      })),
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      if (String(input) === '/api/v1/problems/set?view=solve') return jsonResp({
        problem: {
          id: 'set', latest_revision_id: revision.id, latest_revision: revision, ui_descriptors: [choiceDescriptor],
        }
      });
      if (String(input).startsWith('/api/v1/submissions?')) return offline ? jsonResp({}, 503) : jsonResp({
        submissions: [{
          id: 'prior', problem_id: 'set', problem_revision_id: revision.id, user_id: 'u1',
          answer_payload: { content: { a: { selected_option_id: 'a' }, b: { selected_option_id: 'b' } } },
        }]
      });
      return jsonResp({}, 404);
    });
    const first = renderProblemDetail('/problems/set');
    const failure = await screen.findByRole('alert');
    await user.click(screen.getByTestId('flag-member-a'));
    offline = false;
    await user.click(within(failure).getByRole('button', { name: '重试' }));
    await waitFor(() => expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('2 / 2'));
    expect(screen.getByTestId('flag-member-a')).toHaveAttribute('aria-pressed', 'true');
    first.unmount();
    const restored = renderProblemDetail('/problems/set');
    expect(await screen.findByTestId('group-answer-sheet-progress')).toHaveTextContent('2 / 2');
    expect(screen.getByTestId('flag-member-a')).toHaveAttribute('aria-pressed', 'true');
    await user.click(screen.getByTestId('more-member-a'));
    await user.click(screen.getByRole('menuitem', { name: '清空作答' }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '清空作答' }));
    restored.unmount();
    renderProblemDetail('/problems/set');
    expect(await screen.findByTestId('group-answer-sheet-progress')).toHaveTextContent('1 / 2');
    expect(within(screen.getByTestId('group-member-card-b')).getByRole('radio', { name: /Beta/ })).toBeChecked();
    expect(screen.getByTestId('flag-member-a')).toHaveAttribute('aria-pressed', 'true');
  });

  it('recovers a failed member without replacing a different child version, answers, flags or uploads', async () => {
    const user = userEvent.setup();
    let phase = 'offline';
    const submitted = vi.fn();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/problems/set?view=solve') {
        return jsonResp({
          problem: {
            id: 'set', title: 'Not the published title', statement_md: 'Not the published passage',
            latest_revision_id: 'set-r1', is_maintainer: true,
            ui_descriptors: [{
              plugin_id: 'builtin.subjective', requested_version: '1.0.0', resolved_version: '1.0.0',
              answer_payload_schema: { type: 'object', properties: { text: { type: 'string' } } },
              ui_schema: { answer_input: { widget: 'markdown_editor', attachments_widget: 'attachment_uploader' } },
            }, ...(phase === 'offline' ? [] : [choiceDescriptor])],
            latest_revision: {
              id: 'set-r1', problem_id: 'set', revision_no: 1, problem_kind: 'group',
              title: 'Published set', statement_md: '', plugin_id: '', plugin_version: '',
              group_members: [
                {
                  member_id: 'text', child_problem_revision_id: 'short-r1', title: 'Explanation', ordinal: 1, points: 5,
                  statement_md: 'Explain the reasoning.', plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
                  public_problem_config: { answer_mode: 'mixed', max_attachments: 2 }
                },
                {
                  member_id: 'pick', child_problem_revision_id: phase === 'changed' ? 'choice-r2' : 'choice-r1',
                  title: 'Choice', ordinal: 2, points: 10, plugin_id: 'builtin.objective', plugin_version: '1.0.0',
                  statement_md: phase === 'offline' ? undefined : 'Which letter comes first?', public_problem_config: choiceConfig
                },
              ],
            },
          }
        });
      }
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [] });
      if (url === '/data/v1/uploads/attachment-limits') return jsonResp({ count: 5, file_bytes: 1024, total_bytes: 1024 });
      if (url === '/data/v1/problems/set/revisions/set-r1/uploads/attachments?member_id=text') return jsonResp({ reference_id: 'receipt', sha256: 'abc', size_bytes: 5 });
      if (url === '/api/v1/problems/set/submissions' && init?.method === 'POST') {
        submitted(JSON.parse(String(init.body)));
        return jsonResp({ error: { code: 'CONFLICT', message: 'Submission rejected' } }, 409);
      }
      return jsonResp({}, 404);
    });
    renderProblemDetail('/problems/set');
    expect(await screen.findByRole('heading', { name: 'Published set' })).toBeInTheDocument();
    expect(screen.queryByText(/Not the published/)).not.toBeInTheDocument();
    expect(screen.getByTestId('group-submit-btn')).toBeDisabled();
    fireEvent.change(screen.getByTestId('markdown-editor-textarea'), { target: { value: 'My reasoning' } });
    await user.click(screen.getByTestId('flag-member-text'));
    const flagged = screen.getByTestId('flag-member-text').textContent;
    await waitFor(() => expect(screen.getByTestId('attachment-file-input')).toBeEnabled());
    fireEvent.change(screen.getByTestId('attachment-file-input'), {
      target: { files: [new File(['notes'], 'notes.txt', { type: 'text/plain' })] },
    });
    expect(await screen.findByTestId('uploaded-attachment-0')).toHaveTextContent('notes.txt');
    phase = 'changed';
    await user.click(screen.getByTestId('retry-member-pick'));
    expect(await screen.findByText(/已保留你的作答/)).toBeInTheDocument();
    expect(screen.getByTestId('group-submit-btn')).toBeDisabled();
    phase = 'ready';
    await user.click(screen.getByTestId('retry-member-pick'));
    expect(await screen.findByText('Which letter comes first?')).toBeInTheDocument();
    expect(screen.getByTestId('markdown-editor-textarea')).toHaveValue('My reasoning');
    expect(screen.getByTestId('flag-member-text').textContent).toBe(flagged);
    expect(screen.getByTestId('uploaded-attachment-0')).toHaveTextContent('notes.txt');
    await user.click(screen.getByTestId('objective-option-a'));
    expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('2 / 2');
    await user.click(screen.getByTestId('group-submit-btn'));
    expect(submitted).toHaveBeenCalledWith({
      problem_revision_id: 'set-r1',
      answer_payload: {
        schema_version: '1', content: { text: { text: 'My reasoning' }, pick: { selected_option_id: 'a' } },
        attachments: [expect.objectContaining({ name: 'notes.txt', member_id: 'text', reference_id: 'receipt' })],
      },
    });
    expect(await screen.findByText('Submission rejected')).toBeInTheDocument();
    expect(screen.getByTestId('markdown-editor-textarea')).toHaveValue('My reasoning');
  });

  it('renders builtin.objective in inline_sheet layout, persists local draft, clears on submit, and shows visual grading card', async () => {
    const user = userEvent.setup();
    const prob: ProblemSummary = {
      id: 'prob-obj',
      title: 'Quiz 1',
      statement_md: 'Fill in both blanks carefully.',
      visibility: 'public',
      plugin_id: 'builtin.objective',
      plugin_version: '1.0.0',
      latest_revision_id: 'rev-1',
      latest_revision: {
        id: 'rev-1',
        problem_id: 'prob-obj',
        revision_no: 1,
        title: 'Quiz 1',
        statement_md: 'Fill in both blanks carefully.',
        plugin_id: 'builtin.objective',
        plugin_version: '1.0.0',
        public_problem_config: {
          kind: 'fill_blank',
          points: 20,
          blanks: [
            { blank_id: 'b1', label: 'Blank 1', case_insensitive: true },
            { blank_id: 'b2', label: 'Blank 2' },
          ],
        },
        created_at: '2026-01-01T00:00:00Z',
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    };

    const desc: PluginUIDescriptor = {
      plugin_id: 'builtin.objective',
      requested_version: '1.0.0',
      resolved_version: '1.0.0',
      display_name: 'Objective Question',
      execution_mode: 'single_shot',
      answer_payload_schema: {
        $schema: 'https://json-schema.org/draft/2020-12/schema',
        type: 'object',
        additionalProperties: false,
        properties: {
          selected_option_id: { type: 'string' },
          selected_option_ids: { type: 'array', items: { type: 'string' } },
          boolean_answer: { type: 'boolean' },
          blank_answers: { type: 'object', additionalProperties: { type: 'string' } },
        },
      },
      ui_schema: {
        answer_input: {
          widget: 'form',
          workspace_layout: 'inline_sheet',
          layout: 'objective_item',
        },
      },
    };

    const createdEval: EvaluationView = {
      id: 'eval-obj-1',
      submission_id: 'sub-obj-1',
      eval_seq: 1,
      trigger_kind: 'initial',
      status: 'Completed',
      verdict: 'Accepted',
      effective_normalized_score: 1,
      report: {
        verdict: 'Accepted',
        normalized_score: 1,
        raw_score: 20,
        raw_max_score: 20,
        metrics: {
          objective: {
            kind: 'fill_blank',
            blanks: [
              {
                blank_id: 'b1',
                label: 'Blank 1',
                student_answer: 'Paris',
                verdict: 'Accepted',
                score: 10,
                max_score: 10,
                accepted_answers: ['Paris'],
              },
              {
                blank_id: 'b2',
                label: 'Blank 2',
                student_answer: 'Go',
                verdict: 'Accepted',
                score: 10,
                max_score: 10,
                accepted_answers: ['Go'],
              },
            ],
            student_answer: { blank_answers: { b1: 'Paris', b2: 'Go' } },
            explanation_md: 'Paris and Go are correct.',
            feedback_revealed: true,
          },
        },
      },
      created_at: '2026-01-01T00:01:00Z',
      updated_at: '2026-01-01T00:01:02Z',
    };
    const createdSub: SubmissionView = {
      id: 'sub-obj-1',
      user_id: 'u1',
      problem_id: 'prob-obj',
      problem_revision_id: 'rev-1',
      is_late: false,
      late_penalty_ratio: 0,
      active_evaluation_id: 'eval-obj-1',
      rejudge_in_progress: false,
      effective_status: 'Completed',
      effective_verdict: 'Accepted',
      effective_normalized_score: 1,
      has_review_record: false,
      late_waived: false,
      created_at: '2026-01-01T00:01:00Z',
    };

    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/problems/prob-obj?view=solve') return jsonResp({ problem: { ...prob, ui_descriptors: [desc] } });
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [], next_cursor: null });
      if (url === '/api/v1/problems/prob-obj/submissions' && init?.method === 'POST') {
        return jsonResp({ submission: createdSub, evaluation: createdEval }, 201);
      }
      if (url === '/api/v1/evaluations/eval-obj-1') return jsonResp({ evaluation: createdEval });
      return jsonResp({}, 404);
    });

    const firstRender = renderProblemDetail('/problems/prob-obj');

    await waitFor(() => {
      expect(screen.getByTestId('solve-layout-inline-sheet')).toBeInTheDocument();
    });
    expect(screen.getByTestId('answer-sheet-progress')).toHaveTextContent('0 / 2');
    const secondBlank = screen.getByTestId('objective-blank-b2');
    secondBlank.scrollIntoView = vi.fn();
    await user.click(screen.getByRole('button', { name: /Blank 2/ }));
    expect(secondBlank.scrollIntoView).toHaveBeenCalledOnce();

    fireEvent.change(screen.getByLabelText('Blank 1'), { target: { value: 'Paris' } });
    expect(screen.getByTestId('answer-sheet-progress')).toHaveTextContent('1 / 2');
    expect(screen.getByTestId('local-draft-saved-badge')).toBeInTheDocument();

    // Unmount and remount to verify local draft recovery!
    firstRender.unmount();
    const resumed = renderProblemDetail('/problems/prob-obj');
    await waitFor(() => {
      expect(screen.getByTestId('solve-layout-inline-sheet')).toBeInTheDocument();
    });
    expect(screen.getByLabelText('Blank 1')).toHaveValue('Paris');
    expect(screen.getByTestId('answer-sheet-progress')).toHaveTextContent('1 / 2');

    fireEvent.change(screen.getByLabelText('Blank 2'), { target: { value: 'Go' } });
    expect(screen.getByTestId('answer-sheet-progress')).toHaveTextContent('2 / 2');

    await user.click(screen.getByTestId('submit-answer-button'));

    await waitFor(() => {
      expect(screen.getByTestId('subpage-report')).toBeInTheDocument();
    });
    expect(screen.getByTestId('report-score-value')).toHaveTextContent('100% (20 / 20)');
    expect(screen.getByTestId('objective-grade-card')).toBeInTheDocument();
    expect(screen.getByTestId('objective-report-explanation')).toBeInTheDocument();
    expect(screen.queryByTestId('report-stages')).not.toBeInTheDocument();
    // A fresh visit with no available submission history must not recover the submitted draft.
    resumed.unmount();
    renderProblemDetail('/problems/prob-obj');
    await waitFor(() => expect(screen.getByTestId('submit-answer-button')).toBeEnabled());
    expect(screen.getByLabelText('Blank 1')).toHaveValue('');
    expect(screen.getByLabelText('Blank 2')).toHaveValue('');
    expect(screen.queryByTestId('local-draft-saved-badge')).toBeNull();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/problems/prob-obj/submissions',
      expect.objectContaining({ method: 'POST' }),
    );
  });

  function serveCodingProblem(samples = '') {
    const prob: ProblemSummary = {
      id: 'prob-oi',
      title: 'A + B Problem',
      statement_md: 'Compute $a + b$.',
      visibility: 'public',
      plugin_id: 'plugin.oi_coding',
      plugin_version: '1.0.0',
      latest_revision_id: 'rev-oi',
      latest_revision: {
        id: 'rev-oi',
        problem_id: 'prob-oi',
        revision_no: 2,
        title: 'A + B Problem',
        statement_md: '# A + B Problem\n\nCompute $a + b$.' + samples,
        plugin_id: 'plugin.oi_coding',
        plugin_version: '1.0.0',
        public_problem_config: {
          judge_mode: 'standard',
          allowed_languages: ['cpp', 'python3'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
        },
        created_at: '2026-01-01T00:00:00Z',
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    };

    const desc: PluginUIDescriptor = {
      plugin_id: 'plugin.oi_coding',
      requested_version: '1.0.0',
      resolved_version: '1.0.0',
      display_name: 'OI Coding',
      execution_mode: 'staged_dag',
      answer_payload_schema: {
        $schema: 'https://json-schema.org/draft/2020-12/schema',
        type: 'object',
        required: ['language', 'source_code'],
        additionalProperties: false,
        properties: {
          language: { type: 'string', minLength: 1 },
          source_code: { type: 'string', minLength: 1 },
        },
      },
      ui_schema: {
        answer_input: {
          widget: 'code_editor',
          workspace_layout: 'split',
          language_field: 'language',
          code_field: 'source_code',
          allowed_languages_from: 'public_problem_config.allowed_languages',
        },
      },
    };

    const postSpy = vi.fn();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/problems/prob-oi?view=solve') return jsonResp({ problem: { ...prob, ui_descriptors: [desc] } });
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [], next_cursor: null });
      if (init?.method === 'POST') {
        postSpy(url);
        return jsonResp({}, 201);
      }
      return jsonResp({}, 404);
    });

    return postSpy;
  }

  it('copies only labelled public pairs, preserving whitespace, literal code and links across samples', async () => {
    const user = userEvent.setup();
    const input = ' 2\n1 2\n\n3 4  \n';
    const output = '3\n7';
    serveCodingProblem([
      '', '', '[Details][limits]', '', '## Sample #1', '', '### Sample Input #1', '```text', input, '```',
      '### Sample Output #1', '```', output, '```', '', '### Explanation #1', 'Two sums.', '',
      '## 输入样例 2', '~~~~', '<b>literal</b>\n```', '~~~~', '## 输出样例 2', '```', '0', '```', '',
      '[limits]: /limits', '', '## Sample Input #3', '```', 'Unpaired', '```',
    ].join('\n'));
    renderProblemDetail('/problems/prob-oi');
    const copyInput = await screen.findByRole('button', { name: '复制样例输入 #1' });
    expect(screen.getAllByRole('button', { name: /复制样例/ })).toHaveLength(4);
    expect(screen.getByRole('link', { name: 'Details' })).toHaveAttribute('href', '/limits');
    expect(screen.getByText('Two sums.')).toBeVisible();
    expect(screen.getByText('Unpaired')).toBeVisible();
    expect(screen.getByLabelText('样例输入 #1').textContent).toBe(input);
    expect(screen.getByLabelText('样例输出 #1').textContent).toBe(output);
    expect(screen.getByLabelText('样例输入 #2').textContent).toBe('<b>literal</b>\n```');
    await user.click(copyInput);
    expect(await navigator.clipboard.readText()).toBe(input);
    expect(copyInput).toHaveTextContent('已复制');
    const copyOutput = screen.getByRole('button', { name: '复制样例输出 #1' });
    vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValueOnce(new Error('Clipboard denied'));
    await user.click(copyOutput);
    expect(screen.getByRole('alert')).toHaveTextContent(/手动复制/);
    expect(copyOutput).not.toHaveTextContent('已复制');
    await user.click(copyOutput);
    expect(await navigator.clipboard.readText()).toBe(output);
    expect(screen.queryByRole('alert')).toBeNull();
    expect(copyOutput).toHaveTextContent('已复制');
  });

  it('keeps a single coding title, limits and the live editor in focus mode; editor Escape stays local', async () => {
    const user = userEvent.setup();
    serveCodingProblem();
    renderProblemDetail('/problems/prob-oi');
    const source = await screen.findByRole('textbox');
    await user.selectOptions(screen.getByRole('combobox', { name: '编程语言' }), 'python3');
    await user.click(screen.getByRole('button', { name: '专注模式' }));
    expect(screen.getByText('A + B Problem')).toBeVisible();
    expect(screen.getByText(/256 MB/)).toBeVisible();
    expect(screen.queryByText(/plugin\.oi_coding|staged_dag|rev-2/)).toBeNull();
    expect(screen.getByRole('textbox')).toBe(source);
    expect(screen.getByRole('combobox', { name: '编程语言' })).toHaveValue('python3');
    source.focus();
    await user.keyboard('{Escape}');
    screen.getByRole('button', { name: '退出专注' }).focus();
    await user.keyboard('{Escape}');
    expect(screen.getByRole('button', { name: '专注模式' })).toBeVisible();
    expect(screen.getByTestId('submit-answer-button')).toBeEnabled();
  });

  it('retries a failed local coding draft save without discarding the answer or implying it was submitted', async () => {
    const user = userEvent.setup();
    const submit = serveCodingProblem();
    const session = renderProblemDetail('/problems/prob-oi');
    const language = await screen.findByRole('combobox', { name: '编程语言' });
    const storage = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Quota exceeded'); });
    await user.selectOptions(language, 'python3');
    expect(screen.queryByTestId('local-draft-saved-badge')).toBeNull();
    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent('本地草稿保存失败');
    await user.click(screen.getByRole('button', { name: '专注模式' }));
    expect(language).toHaveValue('python3');
    storage.mockRestore();
    await user.click(within(alert).getByRole('button', { name: '重试' }));
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByTestId('local-draft-saved-badge')).toBeVisible();
    session.unmount();
    renderProblemDetail('/problems/prob-oi');
    expect(await screen.findByRole('combobox', { name: '编程语言' })).toHaveValue('python3');
    expect(submit).not.toHaveBeenCalled();
  });
  it('lets a student resize and reset the statement without losing their coding answer', async () => {
    const user = userEvent.setup();
    serveCodingProblem();
    renderProblemDetail('/problems/prob-oi');
    const handle = await screen.findByRole('separator', { name: /题面宽度/ });
    const initial = Number(handle.getAttribute('aria-valuenow'));
    const source = screen.getByRole('textbox');
    expect(source).toHaveAccessibleName('源代码');
    const language = screen.getByRole('combobox', { name: '编程语言' });
    await user.selectOptions(language, 'python3');
    handle.focus();
    await user.keyboard('{ArrowRight}');
    expect(Number(handle.getAttribute('aria-valuenow'))).toBeGreaterThan(initial);
    await user.keyboard('{Home}');
    expect(handle.getAttribute('aria-valuenow')).toBe(handle.getAttribute('aria-valuemin'));
    await user.keyboard('{End}');
    expect(handle.getAttribute('aria-valuenow')).toBe(handle.getAttribute('aria-valuemax'));
    expect(handle).toHaveFocus();
    await user.click(screen.getByRole('button', { name: '重置分栏' }));
    expect(handle).toHaveAttribute('aria-valuenow', String(initial));
    expect(language).toHaveValue('python3');
    await user.keyboard('{Tab}');
    expect(handle).toHaveFocus();
  });

  it('stacks an undersized solve area and restores the saved split when space returns', async () => {
    let resize: (width: number) => void;
    vi.stubGlobal('ResizeObserver', class {
      notify: (entries: { contentRect: { width: number } }[]) => void;
      constructor(notify: (entries: { contentRect: { width: number } }[]) => void) { this.notify = notify; }
      observe(element: HTMLElement) {
        if (element.dataset.testid === 'solve-layout-split') resize = width => this.notify([{ contentRect: { width } }]);
      }
      unobserve() {}
      disconnect() {}
    });
    try {
      serveCodingProblem();
      renderProblemDetail('/problems/prob-oi');
      const handle = await screen.findByRole('separator', { name: /题面宽度/ });
      const editor = screen.getByRole('textbox');
      act(() => resize(1400));
      fireEvent.keyDown(handle, { key: 'Home' });
      const saved = handle.getAttribute('aria-valuenow');
      act(() => resize(860));
      expect(860 * Number(handle.getAttribute('aria-valuenow')) / 100).toBeGreaterThanOrEqual(360);
      expect(860 * (1 - Number(handle.getAttribute('aria-valuemax')) / 100) - 20).toBeGreaterThanOrEqual(420);
      act(() => resize(768));
      expect(screen.queryByRole('separator', { name: /题面宽度/ })).toBeNull();
      expect(screen.queryByRole('button', { name: '重置分栏' })).toBeNull();
      act(() => resize(1400));
      expect(screen.getByRole('separator', { name: /题面宽度/ })).toHaveAttribute('aria-valuenow', saved);
      expect(screen.getByRole('textbox')).toBe(editor);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('remembers split and code wrapping for this student only on a shared desktop', async () => {
    const user = userEvent.setup();
    serveCodingProblem();
    const session = renderProblemDetail('/problems/prob-oi');
    const handle = await screen.findByRole('separator', { name: /题面宽度/ });
    const original = handle.getAttribute('aria-valuenow');
    handle.focus();
    await user.keyboard('{ArrowLeft}');
    const adjusted = handle.getAttribute('aria-valuenow');
    expect(adjusted).not.toBe(original);
    await user.click(screen.getByRole('checkbox', { name: '自动换行' }));
    session.unmount();

    student.id = 'u2';
    const other = renderProblemDetail('/problems/prob-oi');
    expect((await screen.findByRole('separator', { name: /题面宽度/ })).getAttribute('aria-valuenow')).toBe(original);
    expect(screen.getByRole('checkbox', { name: '自动换行' })).not.toBeChecked();
    other.unmount();

    student.id = 'u1';
    renderProblemDetail('/problems/prob-oi');
    expect((await screen.findByRole('separator', { name: /题面宽度/ })).getAttribute('aria-valuenow')).toBe(adjusted);
    expect(screen.getByRole('checkbox', { name: '自动换行' })).toBeChecked();
  });
  it('renders plugin.oi_coding in split layout and blocks empty source_code via client JSON Schema validation', async () => {
    const user = userEvent.setup();
    const postSpy = serveCodingProblem();
    window.localStorage.setItem('simulsys.answer_draft.v1:problem:prob-oi:rev:rev-oi:user:u1',
      JSON.stringify({ language: 'cpp', source_code: 'int main() {}' }));
    const editor = renderProblemDetail('/problems/prob-oi');

    await waitFor(() => {
      expect(screen.getByTestId('solve-layout-split')).toBeInTheDocument();
    });
    expect(screen.getByTestId('public-constraints-panel')).toHaveTextContent('1000 ms');
    const langSelect = screen.getByTestId('code-editor-language-select') as HTMLSelectElement;
    expect(Array.from(langSelect.options).map((o) => o.value)).toEqual(['cpp', 'python3']);

    await user.selectOptions(langSelect, 'python3');
    await user.click(screen.getByRole('button', { name: '专注模式' }));
    const more = screen.getByRole('button', { name: '更多操作' });
    await user.click(more);
    await user.click(screen.getByRole('menuitem', { name: '清空作答' }));
    expect(screen.getByRole('alertdialog')).toBeVisible();
    await user.keyboard('{Escape}');
    await waitFor(() => expect(more).toHaveFocus());
    expect(screen.getByRole('button', { name: '退出专注' })).toBeVisible();
    expect(langSelect).toHaveValue('python3');
    expect(screen.getByTestId('codemirror-container')).toHaveTextContent('int main() {}');
    await user.click(more);
    await user.click(screen.getByRole('menuitem', { name: '清空作答' }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '清空作答' }));
    expect(langSelect).toHaveValue('cpp');
    expect(screen.getByTestId('codemirror-container')).not.toHaveTextContent('int main() {}');
    editor.unmount();
    renderProblemDetail('/problems/prob-oi');
    await waitFor(() => expect(screen.getByTestId('submit-answer-button')).toBeEnabled());
    expect(screen.getByTestId('code-editor-language-select')).toHaveValue('cpp');
    expect(screen.getByTestId('codemirror-container')).not.toHaveTextContent('int main() {}');

    // Submitting with empty source_code must be blocked client-side by JSON Schema validation!
    await user.click(screen.getByTestId('submit-answer-button'));
    expect(screen.getByTestId('client-schema-errors')).toHaveTextContent('source_code');
    expect(postSpy).not.toHaveBeenCalled();
  });

  it('renders builtin.subjective in split layout with Markdown editor and attachment uploader', async () => {
    const prob: ProblemSummary = {
      id: 'prob-sa',
      title: 'Essay Question',
      statement_md: 'Explain CAP theorem.',
      visibility: 'public',
      plugin_id: 'builtin.subjective',
      plugin_version: '1.0.0',
      latest_revision_id: 'rev-sa',
      latest_revision: {
        id: 'rev-sa',
        problem_id: 'prob-sa',
        revision_no: 1,
        title: 'Essay Question',
        statement_md: 'Explain CAP theorem.',
        plugin_id: 'builtin.subjective',
        plugin_version: '1.0.0',
        public_problem_config: {
          min_words: 10,
          max_words: 500,
          answer_mode: 'mixed',
          max_attachments: 3,
        },
        created_at: '2026-01-01T00:00:00Z',
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    };

    const desc: PluginUIDescriptor = {
      plugin_id: 'builtin.subjective',
      requested_version: '1.0.0',
      resolved_version: '1.0.0',
      display_name: 'Subjective Problem',
      execution_mode: 'single_shot',
      answer_payload_schema: {
        $schema: 'https://json-schema.org/draft/2020-12/schema',
        type: 'object',
        required: ['text'],
        additionalProperties: false,
        properties: { text: { type: 'string' } },
      },
      ui_schema: {
        answer_input: {
          widget: 'markdown_editor',
          workspace_layout: 'split',
          attachments_widget: 'attachment_uploader',
        },
      },
    };

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/problems/prob-sa?view=solve') return jsonResp({ problem: { ...prob, ui_descriptors: [desc] } });
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [], next_cursor: null });
      return jsonResp({}, 404);
    });

    renderProblemDetail('/problems/prob-sa');

    await waitFor(() => {
      expect(screen.getByTestId('solve-layout-split')).toBeInTheDocument();
    });
    expect(screen.getByTestId('widget-markdown-editor')).toBeInTheDocument();
    expect(screen.getByTestId('widget-attachment-uploader')).toBeInTheDocument();
  });

  it.each([false, true])('preserves a plugin’s file description when answer_mode is file (group: %s)', async group => {
    const user = userEvent.setup();
    const submitted = vi.fn();
    const plugin = { plugin_id: 'example.portfolio', plugin_version: '1.0.0' };
    const question = { ...plugin, title: 'Portfolio', statement_md: 'Describe your work.', public_problem_config: { answer_mode: 'file' } };
    const revision = { id: 'rev', problem_id: 'portfolio', ...question, ...(group ? {
      problem_kind: 'group', group_members: [{ ...question, member_id: 'project', ordinal: 1, points: 5 }],
    } : {}) };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url === '/api/v1/problems/portfolio?view=solve') return jsonResp({ problem: {
        id: 'portfolio', latest_revision_id: 'rev', latest_revision: revision, ui_descriptors: [{
          ...plugin, requested_version: '1.0.0', resolved_version: '1.0.0', ui_schema: { answer_input: { widget: 'form' } },
          answer_payload_schema: { type: 'object', required: ['description'], properties: { description: { type: 'string' } } },
        }],
      } });
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [] });
      if (url === '/api/v1/problems/portfolio/submissions') {
        submitted(JSON.parse(String(init?.body)).answer_payload.content);
        return jsonResp({ error: { message: 'Review your answer' } }, 409);
      }
      return jsonResp({}, 404);
    });
    renderProblemDetail('/problems/portfolio');
    await user.type(await screen.findByRole('textbox'), 'Prototype');
    await user.click(screen.getByTestId(group ? 'group-submit-btn' : 'submit-answer-button'));
    const answer = { description: 'Prototype' };
    expect(submitted).toHaveBeenCalledWith(group ? { project: answer } : answer);
  });

  it('remembers removed attachments and explicit answer clears without losing inherited text', async () => {
    const user = userEvent.setup();
    const previous = {
      id: 'sub-1', problem_id: 'essay', problem_revision_id: 'r1', user_id: 'u1',
      answer_payload: { content: { text: 'Prior response' }, attachments: [{ name: 'proof.txt', sha256: 'a'.repeat(64), size_bytes: 5 }] },
    };
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input);
      if (url === '/api/v1/problems/essay?view=solve') return jsonResp(essayDetail('r1'));
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [previous] });
      if (url === '/data/v1/uploads/attachment-limits') return jsonResp({ count: 5, file_bytes: 1024, total_bytes: 1024 });
      if (url === '/data/v1/problems/essay/revisions/r1/uploads/attachments') return jsonResp({ sha256: 'b'.repeat(64), size_bytes: 5 });
      return jsonResp({}, 404);
    });
    const first = renderProblemDetail('/problems/essay');
    const attachment = await screen.findByTestId('uploaded-attachment-0');
    expect(attachment).toHaveTextContent('proof.txt');
    await user.click(within(attachment).getByRole('button'));
    first.unmount();
    const second = renderProblemDetail('/problems/essay');
    await waitFor(() => expect(screen.getByTestId('markdown-editor-textarea')).toHaveValue('Prior response'));
    expect(screen.queryByTestId('uploaded-attachment-0')).toBeNull();
    await waitFor(() => expect(screen.getByTestId('attachment-file-input')).toBeEnabled());
    await user.upload(screen.getByTestId('attachment-file-input'), new File(['hello'], 'new.txt'));
    expect(await screen.findByTestId('uploaded-attachment-0')).toHaveTextContent('new.txt');
    second.unmount();
    const third = renderProblemDetail('/problems/essay');
    expect(await screen.findByTestId('uploaded-attachment-0')).toHaveTextContent('new.txt');
    await user.click(screen.getByTestId('more-answer'));
    await user.click(screen.getByRole('menuitem', { name: '清空作答' }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '清空作答' }));
    expect(screen.queryByTestId('uploaded-attachment-0')).toBeNull();
    third.unmount();
    renderProblemDetail('/problems/essay');
    await waitFor(() => expect(screen.getByTestId('submit-answer-button')).toBeEnabled());
    expect(screen.getByTestId('markdown-editor-textarea')).toHaveValue('');
    expect(screen.queryByTestId('uploaded-attachment-0')).toBeNull();
  });

  it('keeps a late upload from the cached revision out of the replacement submission', async () => {
    const user = userEvent.setup();
    let revalidate = false;
    const current = deferredResponse();
    const uploaded = deferredResponse();
    const submitted = vi.fn();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = String(input);
      if (url.startsWith('/api/v1/problems?view=solve&practice=1')) return jsonResp({
        types: { 'builtin.subjective': 'Essay' }, total: 1,
        problems: [{ ...essayDetail('r1').problem, status: 'Unsubmitted', attempts: 0 }],
      });
      if (url === '/api/v1/problems/essay?view=solve') return revalidate ? current.response : jsonResp(essayDetail('r1'));
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [] });
      if (url === '/data/v1/uploads/attachment-limits') return jsonResp({ count: 5, file_bytes: 1024, total_bytes: 1024 });
      if (url === '/data/v1/problems/essay/revisions/r1/uploads/attachments') return uploaded.response;
      if (url === '/api/v1/problems/essay/submissions') {
        submitted(JSON.parse(String(init?.body)));
        return jsonResp({ error: { message: 'Rejected' } }, 409);
      }
      return jsonResp({}, 404);
    });
    render(<ThemeProvider><LocaleProvider><MemoryRouter initialEntries={['/problems/essay']}>
      <Routes><Route path="/problems" element={<ProblemsPage />}>
        <Route path=":problemId" element={<ProblemDetailPage />} />
      </Route></Routes>
    </MemoryRouter></LocaleProvider></ThemeProvider>);
    await user.click(await screen.findByRole('link', { name: /返回题库|Back to/ }));
    revalidate = true;
    await user.click(await screen.findByRole('link', { name: 'Essay r1' }));
    const input = await screen.findByTestId('attachment-file-input');
    await waitFor(() => expect(input).toBeEnabled());
    await user.upload(input, new File(['old'], 'old.txt'));
    expect(input).toBeDisabled();
    current.resolve(jsonResp(essayDetail('r2')));
    await screen.findByRole('heading', { name: 'Essay r2' });
    await act(async () => { uploaded.resolve(jsonResp({ sha256: 'a'.repeat(64), size_bytes: 3 })); });
    expect(screen.queryByTestId('uploaded-attachment-0')).toBeNull();
    await user.type(screen.getByTestId('markdown-editor-textarea'), 'New response');
    await user.click(screen.getByTestId('submit-answer-button'));
    expect(submitted).toHaveBeenCalledWith(expect.objectContaining({
      problem_revision_id: 'r2', answer_payload: expect.objectContaining({ content: { text: 'New response' }, attachments: [] }),
    }));
  });

  it('SubmissionsPage loads cursor-paginated submissions and applies filters', async () => {
    const user = userEvent.setup();
    const page1: SubmissionView = {
      id: '11111111-1111-1111-1111-111111111111',
      user_id: 'u1',
      problem_id: 'prob-1',
      problem_revision_id: 'rev-1',
      is_late: false,
      late_penalty_ratio: 0,
      active_evaluation_id: 'eval-1',
      rejudge_in_progress: false,
      effective_status: 'Completed',
      effective_verdict: 'Accepted',
      effective_normalized_score: 1,
      has_review_record: false,
      late_waived: false,
      created_at: '2026-01-01T00:00:00Z',
    };
    const page2: SubmissionView = {
      ...page1,
      id: '22222222-2222-2222-2222-222222222222',
      active_evaluation_id: 'eval-2',
      effective_verdict: 'WrongAnswer',
      effective_normalized_score: 0,
    };

    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/problems?view=solve') {
        return jsonResp({
          problems: [
            {
              id: 'prob-1',
              title: 'Two Sum',
              latest_revision_id: 'rev-1',
              visibility: 'public',
              plugin_id: 'plugin.oi_coding',
              plugin_version: '1.0.0',
            },
          ],
        });
      }
      if (url.includes('after=11111111-1111-1111-1111-111111111111')) {
        return jsonResp({ submissions: [page2], next_cursor: null });
      }
      if (url.startsWith('/api/v1/submissions')) {
        return jsonResp({
          submissions: [page1],
          next_cursor: '11111111-1111-1111-1111-111111111111',
        });
      }
      return jsonResp({}, 404);
    });

    renderProblemDetail('/submissions');

    await waitFor(() => {
      expect(screen.getByTestId('submissions-table')).toHaveTextContent('11111111');
      expect(screen.getByTestId('submissions-table')).toHaveTextContent('Two Sum');
    });
    await user.click(screen.getByTestId('submissions-load-more'));
    await waitFor(() => {
      expect(screen.getByTestId('submissions-table')).toHaveTextContent('22222222');
    });
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('after=11111111-1111-1111-1111-111111111111'),
      expect.anything(),
    );
  });
});
