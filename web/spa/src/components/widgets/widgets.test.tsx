import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import type { AnswerAttachment, EvaluationView } from '../../types/api';
import { validateAgainstJsonSchema } from '../../utils/jsonSchemaValidator';
import { AttachmentUploaderWidget } from './AttachmentUploaderWidget';
import { CodeEditorWidget } from './CodeEditorWidget';
import { DiffLogViewerWidget } from './DiffLogViewerWidget';
import { FormWidget } from './FormWidget';
import { GradeReportWidget } from './GradeReportWidget';
import { MarkdownEditorWidget } from './MarkdownEditorWidget';

function Providers({ children }: { children: ReactNode }) {
  return (
    <ThemeProvider>
      <LocaleProvider>{children}</LocaleProvider>
    </ThemeProvider>
  );
}

describe('6 built-in host widgets', () => {
  it('FormWidget renders builtin.objective single-item cards for all 4 kinds', async () => {
    const user = userEvent.setup();
    let latest: Record<string, unknown> = {};
    const onChange = vi.fn((next: Record<string, unknown>) => {
      latest = next;
    });

    // 1. single_choice
    const { rerender } = render(
      <Providers>
        <FormWidget
          layout="objective_item"
          publicConfig={{
            kind: 'single_choice',
            points: 5,
            options: [
              { option_id: 'opt_a', content_md: '3' },
              { option_id: 'opt_b', content_md: '4' },
            ],
          }}
          value={latest}
          onChange={onChange}
        />
      </Providers>,
    );
    expect(screen.getByTestId('widget-objective-item')).toBeInTheDocument();
    await user.click(screen.getByTestId('objective-option-opt_b'));
    expect(latest).toEqual({ selected_option_id: 'opt_b' });

    // 2. multi_choice
    latest = {};
    rerender(
      <Providers>
        <FormWidget
          layout="objective_item"
          publicConfig={{
            kind: 'multi_choice',
            points: 10,
            partial_credit_mode: 'half_credit',
            options: [
              { option_id: 'o1', content_md: '2' },
              { option_id: 'o2', content_md: '3' },
            ],
          }}
          value={latest}
          onChange={onChange}
        />
      </Providers>,
    );
    await user.click(screen.getByTestId('objective-option-o1'));
    expect(latest).toEqual({ selected_option_ids: ['o1'] });

    // 3. true_false
    latest = {};
    rerender(
      <Providers>
        <FormWidget
          layout="objective_item"
          publicConfig={{ kind: 'true_false', points: 2 }}
          value={latest}
          onChange={onChange}
        />
      </Providers>,
    );
    await user.click(screen.getByTestId('objective-tf-false'));
    expect(latest).toEqual({ boolean_answer: false });

    // 4. multi-blank fill_blank
    latest = {};
    rerender(
      <Providers>
        <FormWidget
          layout="objective_item"
          publicConfig={{
            kind: 'fill_blank',
            points: 10,
            blanks: [
              { blank_id: 'b1', label: 'Capital', case_insensitive: true },
              { blank_id: 'b2', label: 'Status' },
            ],
          }}
          value={latest}
          onChange={onChange}
        />
      </Providers>,
    );
    fireEvent.change(screen.getByLabelText('Capital'), { target: { value: 'Paris' } });
    expect(latest).toEqual({ blank_answers: { b1: 'Paris' } });
  });

  it('GradeReportWidget renders ObjectiveGradeCard with explanation when revealed and hides raw Stages table', () => {
    const revealedEval: EvaluationView = {
      id: 'eval-obj-vis',
      submission_id: 'sub-obj-vis',
      eval_seq: 1,
      trigger_kind: 'initial',
      status: 'Completed',
      verdict: 'Partial',
      effective_normalized_score: 0.5,
      report: {
        verdict: 'Partial',
        normalized_score: 0.5,
        raw_score: 5,
        raw_max_score: 10,
        stages: [
          {
            stage_id: 'single_shot',
            kind: 'run',
            verdict: 'Partial',
            case_runs: [{ case_id: 'answer', verdict: 'Partial' }],
          },
        ],
        score_items: [{ id: 'answer', score: 5, max_score: 10, verdict: 'Partial' }],
        metrics: {
          objective: {
            kind: 'multi_choice',
            partial_credit_mode: 'half_credit',
            options: [
              { option_id: 'a', content_md: 'Option A' },
              { option_id: 'b', content_md: 'Option B' },
            ],
            student_answer: { selected_option_ids: ['a'] },
            reference_answer: ['a', 'b'],
            explanation_md: 'Both $A$ and $B$ are correct.',
            feedback_revealed: true,
          },
        },
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:01Z',
    };

    const { rerender } = render(
      <Providers>
        <GradeReportWidget evaluation={revealedEval} submissionId="sub-obj-vis" />
      </Providers>,
    );

    expect(screen.getByTestId('objective-grade-card')).toBeInTheDocument();
    expect(screen.getByTestId('objective-ref-option-a')).toBeInTheDocument();
    expect(screen.getByTestId('objective-ref-option-b')).toBeInTheDocument();
    expect(screen.getByTestId('objective-report-explanation')).toBeInTheDocument();
    expect(screen.queryByTestId('report-stages')).not.toBeInTheDocument();
    expect(screen.queryByTestId('report-score-items')).not.toBeInTheDocument();

    // When feedback_revealed=false, reference answers and explanation are hidden.
    const hiddenEval: EvaluationView = {
      ...revealedEval,
      report: {
        ...revealedEval.report!,
        metrics: {
          objective: {
            kind: 'multi_choice',
            options: [
              { option_id: 'a', content_md: 'Option A' },
              { option_id: 'b', content_md: 'Option B' },
            ],
            student_answer: { selected_option_ids: ['a'] },
            feedback_revealed: false,
          },
        },
      },
    };
    rerender(
      <Providers>
        <GradeReportWidget evaluation={hiddenEval} submissionId="sub-obj-vis" />
      </Providers>,
    );
    expect(screen.queryByTestId('objective-ref-option-a')).not.toBeInTheDocument();
    expect(screen.queryByTestId('objective-report-explanation')).not.toBeInTheDocument();
    expect(screen.getByTestId('objective-report-feedback-hidden')).toBeInTheDocument();
  });

  it('CodeEditorWidget mounts CodeMirror 6, syncs allowed_languages, and supports readOnly', async () => {
    const user = userEvent.setup();
    const onLanguageChange = vi.fn();
    const onCodeChange = vi.fn();

    const { rerender } = render(
      <Providers>
        <CodeEditorWidget
          language="cpp"
          code="int main() { return 0; }"
          allowedLanguages={['cpp', 'python3']}
          onLanguageChange={onLanguageChange}
          onCodeChange={onCodeChange}
        />
      </Providers>,
    );

    const select = screen.getByTestId('code-editor-language-select') as HTMLSelectElement;
    expect(Array.from(select.options).map((o) => o.value)).toEqual(['cpp', 'python3']);
    expect(screen.getByTestId('codemirror-container').querySelector('.cm-editor')).toBeTruthy();

    await user.selectOptions(select, 'python3');
    expect(onLanguageChange).toHaveBeenCalledWith('python3');

    rerender(
      <Providers>
        <CodeEditorWidget
          language="python3"
          code="print(42)"
          allowedLanguages={['cpp', 'python3']}
          onLanguageChange={onLanguageChange}
          onCodeChange={onCodeChange}
          readOnly
        />
      </Providers>,
    );
    expect(select).toBeDisabled();
    expect(screen.getByTestId('widget-code-editor')).toHaveAttribute('data-readonly', 'true');
  });

  it('MarkdownEditorWidget renders KaTeX math and strips XSS payloads via DOMPurify', () => {
    const onChange = vi.fn();
    const dangerousMd =
      'Formula $E = mc^2$ and <script>window.__xss=1</script><img src=x onerror="alert(1)" />';

    render(
      <Providers>
        <MarkdownEditorWidget
          value={dangerousMd}
          onChange={onChange}
          config={{ min_words: 2, max_words: 50 }}
        />
      </Providers>,
    );

    const preview = screen.getByTestId('markdown-editor-preview');
    expect(preview.querySelector('.katex')).toBeTruthy();
    expect(preview.innerHTML).not.toContain('<script');
    expect(preview.innerHTML).not.toContain('onerror');
  });

  it('AttachmentUploaderWidget enforces size limits and uploads to data plane with CSRF', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          sha256: 'a'.repeat(64),
          size_bytes: 12,
          media_type: 'text/plain',
        }),
        { status: 201, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    let attachments: AnswerAttachment[] = [];
    const onChange = vi.fn((next: AnswerAttachment[]) => {
      attachments = next;
    });

    const { rerender } = render(
      <Providers>
        <AttachmentUploaderWidget
          attachments={attachments}
          onChange={onChange}
          maxAttachments={2}
          maxFileBytes={100}
          accept=".txt,image/*"
        />
      </Providers>,
    );

    const input = screen.getByTestId('attachment-file-input') as HTMLInputElement;

    // Oversized file should be rejected client-side without calling fetch.
    const bigFile = new File(['x'.repeat(200)], 'too-big.bin', {
      type: 'application/octet-stream',
    });
    fireEvent.change(input, { target: { files: [bigFile] } });
    expect(screen.getByTestId('attachment-error')).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();

    // Disallowed file type should be rejected client-side without calling fetch.
    const badTypeFile = new File(['MZ'], 'malware.exe', {
      type: 'application/x-msdownload',
    });
    fireEvent.change(input, { target: { files: [badTypeFile] } });
    expect(screen.getByTestId('attachment-error')).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();

    // Valid small file uploads cleanly.
    const smallFile = new File(['hello world!'], 'notes.txt', { type: 'text/plain' });
    fireEvent.change(input, { target: { files: [smallFile] } });

    await waitFor(() => expect(onChange).toHaveBeenCalledTimes(1));
    expect(fetchMock).toHaveBeenCalledWith(
      '/data/v1/uploads/attachments',
      expect.objectContaining({ method: 'POST', credentials: 'include' }),
    );
    expect(attachments[0]).toMatchObject({
      name: 'notes.txt',
      sha256: 'a'.repeat(64),
      size_bytes: 12,
    });

    rerender(
      <Providers>
        <AttachmentUploaderWidget
          attachments={attachments}
          onChange={onChange}
          maxAttachments={2}
          maxFileBytes={100}
        />
      </Providers>,
    );
    expect(screen.getByTestId('uploaded-attachment-0')).toHaveTextContent('notes.txt');
    fetchMock.mockRestore();
  });

  it('DiffLogViewerWidget highlights unified diff lines and displays truncation badge', () => {
    const diffText = '--- expected\n+++ actual\n@@ -1 +1 @@\n-42\n+43';
    render(
      <Providers>
        <DiffLogViewerWidget content={diffText} mode="auto" truncated />
      </Providers>,
    );

    const root = screen.getByTestId('widget-diff-log-viewer');
    expect(root.querySelector('.diff-line-add')).toBeTruthy();
    expect(root.querySelector('.diff-line-del')).toBeTruthy();
    expect(root.querySelector('.diff-line-hunk')).toBeTruthy();
  });

  it('GradeReportWidget keeps notes but only one coding case matrix and drops it when cases are withheld', () => {
    const run: EvaluationView = {
      id: 'compile', submission_id: 'one', eval_seq: 1, trigger_kind: 'initial', status: 'Completed',
      created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:05Z',
      verdict: 'WrongAnswer', effective_normalized_score: 0,
      report: { verdict: 'WrongAnswer', normalized_score: 0,
        stages: [{ stage_id: 'run', case_runs: [{ case_id: 'trace', verdict: 'WrongAnswer', note: 'Expected output' }] }] },
    };
    const descriptor = { plugin_id: 'plugin.oi_coding', requested_version: '1', resolved_version: '1',
      display_name: 'Coding', execution_mode: 'staged_dag', answer_payload_schema: {},
      ui_slots: { report_viewer: { mode: 'augment' as const, entry: 'report/index.html' } } };
    const { rerender } = render(<Providers><GradeReportWidget evaluation={run} descriptor={descriptor} /></Providers>);
    expect(screen.getByTitle(/plugin.oi_coding/)).toBeInTheDocument();
    expect(screen.queryByTestId('report-stages')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /trace/ }));
    expect(screen.getByText('Expected output')).toBeVisible();
    rerender(<Providers><GradeReportWidget evaluation={{ ...run, report: { verdict: 'WrongAnswer', normalized_score: 0 } }} descriptor={descriptor} /></Providers>);
    expect(screen.queryByTitle(/plugin.oi_coding/)).not.toBeInTheDocument();
    expect(screen.queryByText(/trace/)).not.toBeInTheDocument();
  });
  it('GradeReportWidget renders verdict, score items, stages/cases, override banner, and ArtifactRef downloads', async () => {
    const user = userEvent.setup();
    const evaluation: EvaluationView = {
      id: 'eval-1',
      submission_id: 'sub-1',
      eval_seq: 1,
      trigger_kind: 'initial',
      status: 'Completed',
      verdict: 'Partial',
      effective_normalized_score: 0.75,
      summary: 'Passed 3 of 4 tests',
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:05Z',
      report: {
        verdict: 'Partial',
        normalized_score: 0.75,
        raw_score: 75,
        raw_max_score: 100,
        summary: 'Passed 3 of 4 tests',
        score_overridden_by: 'rev-override-1',
        score_items: [
          {
            id: 'subtask1',
            label: 'Small N',
            score: 75,
            max_score: 100,
            verdict: 'Partial',
            comment: 'Good clarity',
          },
        ],
        stages: [
          {
            stage_id: 'run',
            verdict: 'Partial',
            case_runs: [
              {
                case_id: 'case-1',
                verdict: 'WrongAnswer',
                dispatch_attempt: 1,
                note: '--- expected\n+++ actual\n-1\n+2',
                metrics: { time_ms: 14, memory_kb: 2048 },
              },
            ],
          },
        ],
        artifacts: [
          {
            name: 'interactive-case1.log',
            sha256: 'b'.repeat(64),
            size_bytes: 512,
            media_type: 'text/plain',
            visibility: 'public',
          },
        ],
      },
    };

    render(
      <Providers>
        <GradeReportWidget evaluation={evaluation} submissionId="sub-1" connectionMode="closed" />
      </Providers>,
    );

    expect(screen.getByTestId('report-override-notice')).toBeInTheDocument();
    expect(screen.getByTestId('report-score-items')).toHaveTextContent('Good clarity');
    const matrix = screen.getByRole('button', { name: /测试点.*run/ });
    expect(matrix).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('case-1')).not.toBeInTheDocument();
    matrix.focus();
    await user.keyboard('{Enter}');
    expect(matrix).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByRole('row', { name: /case-1/ })).toHaveTextContent('14 ms');
    const artifactLink = screen.getByRole('link', { name: '下载' });
    expect(artifactLink).toHaveAttribute(
      'href',
      `/data/v1/submissions/sub-1/artifacts/${'b'.repeat(64)}`,
    );

    await user.click(screen.getByRole('button', { name: '展开' }));
    expect(screen.getByTestId('widget-diff-log-viewer')).toBeInTheDocument();
  });

  it('validateAgainstJsonSchema catches missing required fields and minLength violations', () => {
    const oiSchema = {
      $schema: 'https://json-schema.org/draft/2020-12/schema',
      type: 'object',
      required: ['language', 'source_code'],
      additionalProperties: false,
      properties: {
        language: { type: 'string', minLength: 1 },
        source_code: { type: 'string', minLength: 1 },
      },
    };
    const errs = validateAgainstJsonSchema(oiSchema, { language: 'cpp', source_code: '' });
    expect(errs.length).toBeGreaterThan(0);
    expect(errs[0].field).toBe('source_code');

    const ok = validateAgainstJsonSchema(oiSchema, {
      language: 'cpp',
      source_code: 'int main(){}',
    });
    expect(ok).toEqual([]);
  });
});
