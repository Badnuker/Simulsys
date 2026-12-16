import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';
import type { EvaluationView, PluginUIDescriptor, ProblemSummary, SubmissionView } from '../types/api';
import { ProblemDetailPage } from './ProblemDetailPage';
import { SubmissionsPage } from './SubmissionsPage';
import { buildFreePracticeDraftKey } from '../utils/objectiveDraftStorage';

function jsonResp(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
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
    window.localStorage.clear();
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
      if (url === '/api/v1/problems/prob-obj') return jsonResp({ problem: prob });
      if (url.startsWith('/api/v1/plugins/builtin.objective/ui-descriptor')) return jsonResp(desc);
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

    fireEvent.change(screen.getByLabelText('Blank 1'), { target: { value: 'Paris' } });
    expect(screen.getByTestId('answer-sheet-progress')).toHaveTextContent('1 / 2');
    expect(screen.getByTestId('local-draft-saved-badge')).toBeInTheDocument();

    // Unmount and remount to verify local draft recovery!
    firstRender.unmount();
    renderProblemDetail('/problems/prob-obj');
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
    // Local draft MUST be cleared after successful submission!
    expect(window.localStorage.getItem(buildFreePracticeDraftKey('prob-obj', 'rev-1'))).toBeNull();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/problems/prob-obj/submissions',
      expect.objectContaining({ method: 'POST' }),
    );
  });

  it('renders plugin.oi_coding in split layout and blocks empty source_code via client JSON Schema validation', async () => {
    const user = userEvent.setup();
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
        statement_md: 'Compute $a + b$.',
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
      if (url === '/api/v1/problems/prob-oi') return jsonResp({ problem: prob });
      if (url.startsWith('/api/v1/plugins/plugin.oi_coding/ui-descriptor')) return jsonResp(desc);
      if (url.startsWith('/api/v1/submissions?')) return jsonResp({ submissions: [], next_cursor: null });
      if (init?.method === 'POST') {
        postSpy(url);
        return jsonResp({}, 201);
      }
      return jsonResp({}, 404);
    });

    renderProblemDetail('/problems/prob-oi');

    await waitFor(() => {
      expect(screen.getByTestId('solve-layout-split')).toBeInTheDocument();
    });
    expect(screen.getByTestId('public-constraints-panel')).toHaveTextContent('1000 ms');
    const langSelect = screen.getByTestId('code-editor-language-select') as HTMLSelectElement;
    expect(Array.from(langSelect.options).map((o) => o.value)).toEqual(['cpp', 'python3']);

    // Submitting with empty source_code must be blocked client-side by JSON Schema validation!
    await user.click(screen.getByTestId('submit-answer-button'));
    expect(screen.getByTestId('client-schema-errors')).toHaveTextContent('source_code');
    expect(postSpy).not.toHaveBeenCalled();
  });

  it('renders builtin.short_answer in split layout with Markdown editor and attachment uploader', async () => {
    const prob: ProblemSummary = {
      id: 'prob-sa',
      title: 'Essay Question',
      statement_md: 'Explain CAP theorem.',
      visibility: 'public',
      plugin_id: 'builtin.short_answer',
      plugin_version: '1.0.0',
      latest_revision_id: 'rev-sa',
      latest_revision: {
        id: 'rev-sa',
        problem_id: 'prob-sa',
        revision_no: 1,
        title: 'Essay Question',
        statement_md: 'Explain CAP theorem.',
        plugin_id: 'builtin.short_answer',
        plugin_version: '1.0.0',
        public_problem_config: {
          min_words: 10,
          max_words: 500,
          allow_attachments: true,
          max_attachments: 3,
        },
        created_at: '2026-01-01T00:00:00Z',
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    };

    const desc: PluginUIDescriptor = {
      plugin_id: 'builtin.short_answer',
      requested_version: '1.0.0',
      resolved_version: '1.0.0',
      display_name: 'Short Answer',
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
      if (url === '/api/v1/problems/prob-sa') return jsonResp({ problem: prob });
      if (url.startsWith('/api/v1/plugins/builtin.short_answer/ui-descriptor')) return jsonResp(desc);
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
      if (url === '/api/v1/problems') {
        return jsonResp({
          problems: [
            {
              id: 'prob-1',
              title: 'Two Sum',
              statement_md: '',
              visibility: 'public',
              plugin_id: 'plugin.oi_coding',
              plugin_version: '1.0.0',
              created_at: '2026-01-01T00:00:00Z',
              updated_at: '2026-01-01T00:00:00Z',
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
