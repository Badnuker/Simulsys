import { useState } from 'react';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { projectStudentVisible } from '../../utils/studentVisibility';
import { ObjectiveProblemWorkbench } from './ObjectiveProblemWorkbench';

const OBJECTIVE_SCHEMA: Record<string, unknown> = {
  type: 'object',
  required: ['kind'],
  properties: {
    kind: { type: 'string', 'x-student-visible': true },
    points: { type: 'number', 'x-student-visible': true },
    options: {
      type: 'array',
      'x-student-visible': true,
      items: {
        type: 'object',
        properties: {
          option_id: { type: 'string', 'x-student-visible': true },
          content_md: { type: 'string', 'x-student-visible': true },
        },
      },
    },
    partial_credit_mode: { type: 'string', 'x-student-visible': true },
    blanks: {
      type: 'array',
      'x-student-visible': true,
      items: {
        type: 'object',
        properties: {
          blank_id: { type: 'string', 'x-student-visible': true },
          label: { type: 'string', 'x-student-visible': true },
          weight: { type: 'number', 'x-student-visible': true },
          case_insensitive: { type: 'boolean', 'x-student-visible': true },
          trim_whitespace: { type: 'boolean', 'x-student-visible': true },
          accepted_answers: { type: 'array', items: { type: 'string' } },
        },
      },
    },
    answer_key: {},
    explanation_md: { type: 'string' },
    show_explanation_in_practice: { type: 'boolean' },
  },
};

function Harness({
  initialConfig,
  initialTitle = 'Untitled Problem',
  initialStatement = '',
  onConfigSpy,
}: {
  initialConfig: Record<string, unknown>;
  initialTitle?: string;
  initialStatement?: string;
  onConfigSpy?: (cfg: Record<string, unknown>) => void;
}) {
  const [title, setTitle] = useState(initialTitle);
  const [slug, setSlug] = useState('');
  const [visibility, setVisibility] = useState<'public' | 'private'>('private');
  const [statementMd, setStatementMd] = useState(initialStatement);
  const [configObj, setConfigObj] = useState<Record<string, unknown>>(initialConfig);

  const studentPreview = projectStudentVisible(OBJECTIVE_SCHEMA, configObj);

  return (
    <LocaleProvider>
      <ObjectiveProblemWorkbench
        title={title}
        slug={slug}
        visibility={visibility}
        statementMd={statementMd}
        configObj={configObj}
        configJsonText={JSON.stringify(configObj, null, 2)}
        studentPreview={studentPreview}
        schemaErrors={[]}
        onTitleChange={setTitle}
        onSlugChange={setSlug}
        onVisibilityChange={setVisibility}
        onStatementChange={setStatementMd}
        onConfigChange={(next) => {
          setConfigObj(next);
          onConfigSpy?.(next);
        }}
      />
    </LocaleProvider>
  );
}

describe('ObjectiveProblemWorkbench', () => {
  afterEach(() => {
    cleanup();
  });

  it('auto-derives title from statement_md until manually customized, and edits single-choice options without breaking option_id', async () => {
    const user = userEvent.setup();
    let latestConfig: Record<string, unknown> = {};

    render(
      <Harness
        initialConfig={{
          kind: 'single_choice',
          points: 2,
          options: [
            { option_id: 'opt_a', content_md: '' },
            { option_id: 'opt_b', content_md: '' },
            { option_id: 'opt_c', content_md: '' },
            { option_id: 'opt_d', content_md: '' },
          ],
          answer_key: 'opt_a',
          explanation_md: '',
          show_explanation_in_practice: false,
        }}
        onConfigSpy={(c) => {
          latestConfig = c;
        }}
      />,
    );

    // Stem typing auto-derives title from default "Untitled Problem"
    const stemInput = screen.getByTestId('objective-stem-input');
    await user.type(stemInput, 'What is **2 + 2**?');
    expect(screen.getByTestId('objective-title-input')).toHaveValue('What is 2 + 2?');

    // Manually customizing title stops auto-overwrite
    const titleInput = screen.getByTestId('objective-title-input');
    await user.clear(titleInput);
    await user.type(titleInput, 'Custom Math Title');
    await user.type(stemInput, ' Extra text');
    expect(titleInput).toHaveValue('Custom Math Title');

    // Select option B as correct answer, then edit option B text
    await user.click(screen.getByTestId('objective-answer-toggle-opt_b'));
    expect(latestConfig.answer_key).toBe('opt_b');

    const optBInput = screen.getByTestId('objective-option-input-opt_b');
    await user.type(optBInput, 'Four');
    expect(latestConfig.answer_key).toBe('opt_b');
    expect(latestConfig.options).toEqual(
      expect.arrayContaining([{ option_id: 'opt_b', content_md: 'Four' }]),
    );

    // Pressing Enter inside an option appends a new option (opt_e)
    await user.type(optBInput, '{Enter}');
    expect(screen.getByTestId('objective-option-input-opt_e')).toBeInTheDocument();
  });

  it('switches across all 4 kinds, configures multi-choice partial credit, true/false, and fill-blank tag chips', async () => {
    const user = userEvent.setup();
    let latestConfig: Record<string, unknown> = {};

    render(
      <Harness
        initialConfig={{
          kind: 'single_choice',
          points: 4,
          options: [
            { option_id: 'opt_a', content_md: 'Alpha' },
            { option_id: 'opt_b', content_md: 'Beta' },
          ],
          answer_key: 'opt_a',
          explanation_md: 'Keep this explanation',
          show_explanation_in_practice: true,
        }}
        onConfigSpy={(c) => {
          latestConfig = c;
        }}
      />,
    );

    // Switch to multi_choice: preserves options and explanation, converts answer_key to array
    await user.click(screen.getByTestId('objective-kind-multi_choice'));
    expect(latestConfig).toMatchObject({
      kind: 'multi_choice',
      answer_key: ['opt_a'],
      explanation_md: 'Keep this explanation',
    });
    await user.click(screen.getByTestId('objective-partial-half_credit'));
    expect(latestConfig.partial_credit_mode).toBe('half_credit');

    // Switch to true_false and pick False card
    await user.click(screen.getByTestId('objective-kind-true_false'));
    await user.click(screen.getByTestId('objective-tf-card-false'));
    expect(latestConfig.answer_key).toBe(false);

    // Switch to fill_blank: no orphan blank_1 before inserting into stem
    await user.click(screen.getByTestId('objective-kind-fill_blank'));
    expect(screen.getByTestId('objective-blanks-empty')).toBeInTheDocument();
    expect(latestConfig.blanks).toEqual([]);

    // Insert a blank: creates blank_1 in both stem and blanks list, and renders inline input in preview
    await user.click(screen.getByTestId('objective-insert-blank-btn'));
    expect(screen.getByTestId('objective-stem-input')).toHaveValue('{{blank_1}}');
    expect(screen.getByTestId('fill-blank-inline-stem')).toBeInTheDocument();
    expect(screen.getByTestId('objective-blank-blank_1')).toBeInTheDocument();

    const chipInput = screen.getByTestId('objective-blank-chip-input-blank_1');
    await user.type(chipInput, 'Paris{Enter}');
    await user.type(chipInput, 'paris{Enter}');
    expect(latestConfig.blanks).toEqual([
      expect.objectContaining({
        blank_id: 'blank_1',
        accepted_answers: ['Paris', 'paris'],
      }),
    ]);
  });

  it('renders live preview in Solving View and Graded View with explanation', async () => {
    const user = userEvent.setup();

    render(
      <Harness
        initialStatement="Which planet is red?"
        initialConfig={{
          kind: 'single_choice',
          points: 2,
          options: [
            { option_id: 'opt_a', content_md: 'Earth' },
            { option_id: 'opt_b', content_md: 'Mars' },
          ],
          answer_key: 'opt_b',
          explanation_md: 'Iron oxide gives Mars its reddish color.',
          show_explanation_in_practice: true,
        }}
      />,
    );

    // Solving View allows interactive trial selection
    expect(screen.getByTestId('widget-objective-item')).toBeInTheDocument();
    await user.click(screen.getByTestId('objective-option-opt_b'));

    // Switch preview to Graded View
    await user.click(screen.getByTestId('objective-preview-mode-graded'));
    expect(screen.getByTestId('objective-grade-card')).toBeInTheDocument();
    expect(screen.getByTestId('objective-grade-score')).toHaveTextContent('2 / 2');
    expect(screen.getByTestId('objective-report-explanation')).toHaveTextContent(
      'Iron oxide gives Mars its reddish color.',
    );
  });

  it('retains trial selections through reorder and regrading, but clears them and explains when content changes', async () => {
    const user = userEvent.setup();
    render(
      <Harness
        initialStatement="Which option is **first**?"
        initialConfig={{
          kind: 'single_choice',
          points: 2,
          options: [
            { option_id: 'a', content_md: 'Alpha' },
            { option_id: 'b', content_md: 'Beta' },
          ],
          answer_key: 'b',
        }}
      />,
    );
    const preview = within(screen.getByTestId('objective-live-preview'));
    expect(preview.getByText('first').tagName).toBe('STRONG');
    await user.click(preview.getByTestId('objective-option-a'));
    const optionA = screen.getByTestId('objective-option-row-a');
    fireEvent.dragStart(optionA);
    fireEvent.drop(screen.getByTestId('objective-option-row-b'));
    expect(preview.getByRole('radio', { name: /Alpha/ })).toBeChecked();
    await user.click(preview.getByTestId('objective-preview-mode-graded'));
    expect(preview.getByTestId('objective-grade-score')).toHaveTextContent('0 / 2');
    await user.click(screen.getByTestId('objective-answer-toggle-a'));
    fireEvent.change(screen.getByTestId('objective-points-input'), { target: { value: '5' } });
    expect(preview.getByTestId('objective-grade-score')).toHaveTextContent('5 / 5');
    await user.type(screen.getByTestId('objective-option-input-b'), ' changed');
    expect(preview.getByTestId('objective-preview-reset')).toBeVisible();
    expect(preview.getByRole('radio', { name: /Alpha/ })).not.toBeChecked();
    await user.click(preview.getByTestId('objective-option-a'));
    expect(preview.queryByTestId('objective-preview-reset')).toBeNull();
    await user.click(preview.getByTestId('clear-answer'));
    expect(preview.getByRole('radio', { name: /Alpha/ })).not.toBeChecked();
    await user.click(preview.getByTestId('objective-option-a'));
    await user.type(screen.getByTestId('objective-stem-input'), ' More');
    expect(preview.getByTestId('objective-preview-reset')).toBeVisible();
    expect(preview.getByRole('radio', { name: /Alpha/ })).not.toBeChecked();
  });

  it('does not fabricate defaults when mounted with blank {} config', () => {
    const changes: Record<string, unknown>[] = [];
    render(
      <Harness
        initialConfig={{}}
        onConfigSpy={(c) => changes.push(c)}
      />,
    );

    expect(changes).toHaveLength(0);
    expect(screen.getByTestId('objective-blank-config-prompt')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '题目属性' }));
    expect(screen.getByRole('form', { name: '题目属性' })).toContainElement(screen.getByTestId('objective-debug-json'));
    expect(screen.getByTestId('objective-debug-json')).toHaveTextContent('{}');
  });
});
