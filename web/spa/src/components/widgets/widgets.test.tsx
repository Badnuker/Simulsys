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
  it('FormWidget renders builtin.objective item_cards (single_choice, multi_choice, fill_blank)', async () => {
    const user = userEvent.setup();
    let latest: Record<string, unknown> = {};
    const onChange = vi.fn((next: Record<string, unknown>) => {
      latest = next;
    });

    const publicConfig = {
      items: [
        {
          item_id: 'q1',
          kind: 'single_choice',
          prompt: 'Select $2+2$',
          options: ['3', '4', '5'],
          points: 10,
        },
        {
          item_id: 'q2',
          kind: 'multi_choice',
          prompt: 'Select primes',
          options: ['2', '3', '4'],
          points: 15,
        },
        {
          item_id: 'q3',
          kind: 'fill_blank',
          prompt: 'HTTP status for Forbidden',
          points: 5,
        },
      ],
    };

    const { rerender } = render(
      <Providers>
        <FormWidget
          layout="item_cards"
          publicConfig={publicConfig}
          value={latest}
          onChange={onChange}
        />
      </Providers>,
    );

    expect(screen.getByTestId('widget-form-item-cards')).toBeInTheDocument();
    await user.click(screen.getByRole('radio', { name: '4' }));
    expect(latest).toEqual({ q1: '4' });

    rerender(
      <Providers>
        <FormWidget
          layout="item_cards"
          publicConfig={publicConfig}
          value={latest}
          onChange={onChange}
        />
      </Providers>,
    );
    await user.click(screen.getByRole('checkbox', { name: '2' }));
    expect(latest).toEqual({ q1: '4', q2: ['2'] });

    rerender(
      <Providers>
        <FormWidget
          layout="item_cards"
          publicConfig={publicConfig}
          value={latest}
          onChange={onChange}
        />
      </Providers>,
    );
    fireEvent.change(screen.getByLabelText('q3'), { target: { value: '403' } });
    expect(latest).toEqual({ q1: '4', q2: ['2'], q3: '403' });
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
          minWords={2}
          maxWords={50}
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
    expect(screen.getByTestId('report-stages')).toHaveTextContent('14 ms');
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
