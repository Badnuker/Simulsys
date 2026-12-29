import { fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState, type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { submissionsApi } from '../../api/submissions';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import type { PluginUIDescriptor } from '../../types/api';
import { AnswerInputSlot, type AnswerInputSlotProps } from './AnswerInputSlot';

const objective: PluginUIDescriptor = {
  plugin_id: 'builtin.objective',
  requested_version: '1.0.0',
  resolved_version: '1.0.0',
  display_name: 'Objective',
  execution_mode: 'single_shot',
  answer_payload_schema: { type: 'object' },
  ui_schema: { answer_input: { widget: 'form', layout: 'objective_item' } },
};

function renderQuestions(questions: ReactNode) {
  return render(
    <ThemeProvider>
      <LocaleProvider>{questions}</LocaleProvider>
    </ThemeProvider>,
  );
}

function Question({
  initialValue = {},
  onEdit,
  ...props
}: Partial<AnswerInputSlotProps> & {
  initialValue?: Record<string, unknown>;
  onEdit?: (value: Record<string, unknown>) => void;
}) {
  const [value, setValue] = useState(initialValue);
  return (
    <AnswerInputSlot
      descriptor={objective}
      showStatement
      value={value}
      onChange={(next) => {
        setValue(next);
        onEdit?.(next);
      }}
      attachments={[]}
      onClear={() => setValue({})}
      {...props}
    />
  );
}

describe('AnswerInputSlot', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('keeps repeated single-choice and true/false questions independent under group headers', async () => {
    const user = userEvent.setup();
    const single = {
      kind: 'single_choice',
      options: [
        { option_id: 'a', content_md: '**Alpha**' },
        { option_id: 'b', content_md: 'Beta' },
      ],
    };
    renderQuestions(
      <>
        <Question embedded statementMd="Select **one**. <script>unsafe()</script>" publicProblemConfig={single} />
        <Question embedded statementMd="Second" publicProblemConfig={single} />
        <Question embedded statementMd="Third" publicProblemConfig={{ kind: 'true_false' }} />
        <Question embedded statementMd="Fourth" publicProblemConfig={{ kind: 'true_false' }} />
        <Question embedded publicProblemConfig={{ ...single, kind: 'multi_choice', partial_credit_mode: 'half_credit' }} />
      </>,
    );

    expect(screen.getByText('one').tagName).toBe('STRONG');
    expect(screen.queryByText('unsafe()')).toBeNull();
    expect(screen.getByText(/漏选得一半分数|Half credit for incomplete/)).toBeVisible();
    expect(screen.queryByTestId('objective-answer-progress')).toBeNull();
    expect(screen.queryByTestId('clear-answer')).toBeNull();

    const [first, second, third, fourth] = screen.getAllByTestId('widget-objective-item').map((el) => within(el));
    await user.click(first.getByTestId('objective-option-a'));
    await user.click(second.getByTestId('objective-option-b'));
    await user.click(third.getByTestId('objective-tf-false'));
    await user.click(fourth.getByTestId('objective-tf-true'));
    expect(first.getByRole('radio', { name: /Alpha/ })).toBeChecked();
    expect(second.getByRole('radio', { name: /Beta/ })).toBeChecked();
    expect(within(third.getByTestId('objective-tf-false')).getByRole('radio')).toBeChecked();
    expect(within(fourth.getByTestId('objective-tf-true')).getByRole('radio')).toBeChecked();
    await user.click(first.getByTestId('objective-option-b'));
    expect(first.getByRole('radio', { name: /Alpha/ })).not.toBeChecked();
    expect(second.getByRole('radio', { name: /Beta/ })).toBeChecked();
  });

  it('mirrors a repeated inline blank only within its question, labels other blanks locally and clears partial progress', async () => {
    const user = userEvent.setup();
    const config = {
      kind: 'fill_blank',
      blanks: [{ blank_id: 'city', label: 'City' }, { blank_id: 'country', label: 'Country' }],
    };
    renderQuestions(
      <>
        <Question statementMd="First {{city}}, again {{city}}." publicProblemConfig={config} />
        <Question statementMd="Second {{city}}." publicProblemConfig={config} />
      </>,
    );
    const [first, second] = screen.getAllByTestId('widget-objective-item').map((el) => within(el));
    const [city, mirror] = first.getAllByRole('textbox', { name: 'City' });
    const otherCity = second.getByRole('textbox', { name: 'City' });
    const country = second.getByRole('textbox', { name: 'Country' });
    expect(new Set([city.id, mirror.id, otherCity.id]).size).toBe(3);
    expect(screen.queryByText(/\{\{city\}\}/)).toBeNull();
    await user.type(city, 'Paris');
    expect(mirror).toHaveValue('Paris');
    expect(otherCity).toHaveValue('');
    expect(first.getByRole('status')).toHaveTextContent('1/2');
    await user.click(second.getByText('Country'));
    expect(country).toHaveFocus();
    await user.type(country, 'Japan');
    await user.type(otherCity, 'Tokyo');
    expect(second.getByRole('status')).toHaveTextContent(/已答|^Answered$/);
    await user.click(screen.getAllByTestId('clear-answer')[0]);
    expect(city).toHaveValue('');
    expect(mirror).toHaveValue('');
    expect(first.getByRole('status')).toHaveTextContent(/未答|Unanswered/);
    expect(country).toHaveValue('Japan');
    expect(otherCity).toHaveValue('Tokyo');
  });

  it('scopes schema labels and radio groups even when field names are identical', async () => {
    const user = userEvent.setup();
    const descriptor: PluginUIDescriptor = {
      ...objective,
      plugin_id: 'plugin.schema',
      ui_schema: { answer_input: { widget: 'form' } },
      answer_payload_schema: {
        properties: { title: { type: 'string', title: 'Title' }, size: { enum: ['S', 'M'] } },
      },
    };
    renderQuestions(<><Question descriptor={descriptor} /><Question descriptor={descriptor} /></>);
    const [first, second] = screen.getAllByTestId('widget-form-schema').map((el) => within(el));
    await user.click(second.getByText('Title'));
    expect(second.getByRole('textbox', { name: 'Title' })).toHaveFocus();
    await user.click(first.getByLabelText('S'));
    await user.click(second.getByLabelText('M'));
    expect(first.getByLabelText('S')).toBeChecked();
    expect(second.getByLabelText('M')).toBeChecked();
  });

  it.each([true, false])('prevents attachment uploads without disabling the response editor (preview: %s)', async (preview) => {
    const user = userEvent.setup();
    const upload = vi.spyOn(submissionsApi, 'uploadAttachment').mockRejectedValue(new Error('Unexpected upload'));
    const onAttachmentsChange = vi.fn();
    renderQuestions(
      <Question
        descriptor={{
          ...objective,
          plugin_id: 'builtin.subjective',
          ui_schema: { answer_input: { widget: 'markdown_editor', attachments_widget: 'attachment_uploader' } },
        }}
        publicProblemConfig={{ answer_mode: 'mixed' }}
        statementMd="Explain your reasoning."
        preview={preview}
        onAttachmentsChange={preview ? onAttachmentsChange : undefined}
      />,
    );
    expect(screen.getByText('Explain your reasoning.')).toBeVisible();
    if (preview) expect(screen.getByText(/试做时不能上传附件|uploads are disabled in preview/)).toBeVisible();
    const input = screen.getByTestId('attachment-file-input');
    expect(input).toBeDisabled();
    fireEvent.change(input, { target: { files: [new File(['x'], 'note.txt')] } });
    expect(upload).not.toHaveBeenCalled();
    expect(onAttachmentsChange).not.toHaveBeenCalled();
    const text = screen.getByTestId('markdown-editor-textarea');
    await user.type(text, 'My response');
    expect(screen.getByTestId('markdown-editor-preview')).toHaveTextContent('My response');
    await user.click(screen.getByTestId('clear-answer'));
    expect(text).toHaveValue('');
    expect(screen.getByTestId('markdown-editor-preview')).not.toHaveTextContent('My response');
  });

  it('clears code and restores the default language without writing the reset back as an edit', async () => {
    const user = userEvent.setup();
    const onEdit = vi.fn();
    const descriptor: PluginUIDescriptor = {
      ...objective,
      plugin_id: 'plugin.oi_coding',
      ui_schema: { answer_input: { widget: 'code_editor', language_field: 'lang', code_field: 'source' } },
    };
    const config = { allowed_languages: ['cpp', 'python3'] };
    renderQuestions(
      <>
        <Question descriptor={descriptor} publicProblemConfig={config} preview />
        <Question descriptor={descriptor} publicProblemConfig={config} preview onEdit={onEdit}
          initialValue={{ lang: 'python3', source: 'print(42)' }} />
      </>,
    );
    const [first, second] = screen.getAllByRole<HTMLSelectElement>('combobox');
    expect(first.id).not.toBe(second.id);
    expect(second.labels?.[0].control).toBe(second);
    const editor = screen.getAllByTestId('codemirror-container')[1];
    expect(editor).toHaveTextContent('print(42)');
    await user.click(screen.getAllByTestId('clear-answer')[1]);
    expect(editor).not.toHaveTextContent('print(42)');
    expect(second).toHaveValue('cpp');
    expect(onEdit).not.toHaveBeenCalled();
    await user.selectOptions(second, 'python3');
    expect(onEdit).toHaveBeenCalledWith({ lang: 'python3' });
  });
});
