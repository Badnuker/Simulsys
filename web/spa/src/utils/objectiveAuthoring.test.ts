import { describe, expect, it } from 'vitest';
import {
  deriveDefaultTitleFromMarkdown,
  extractBlankIdsFromMarkdown,
  nextBlankId,
  nextOptionId,
  objectiveAnswerIdentity,
  readObjectiveConfig,
  removeBlankPlaceholderFromMarkdown,
  reorderArray,
  serializeObjectiveConfig,
  simulateObjectiveGrade,
  switchObjectiveKind,
  syncBlanksWithStatement,
  type ObjectiveKindCache,
} from './objectiveAuthoring';

describe('objectiveAuthoring', () => {
  it('preserves empty {} without fabricating missing required defaults on read -> serialize', () => {
    const parsed = readObjectiveConfig({});
    expect(parsed.kind).toBeUndefined();
    expect(parsed.options).toBeUndefined();
    expect(parsed.answer_key).toBeUndefined();
    expect(serializeObjectiveConfig(parsed)).toEqual({});
  });

  it('round-trips full config and preserves unknown fields losslessly', () => {
    const raw = {
      kind: 'multi_choice',
      points: 4,
      partial_credit_mode: 'half_credit',
      options: [
        { option_id: 'opt_a', content_md: 'Alpha $x^2$' },
        { option_id: 'opt_b', content_md: 'Beta' },
      ],
      answer_key: ['opt_a', 'opt_b'],
      explanation_md: 'Because both hold.',
      show_explanation_in_practice: true,
      custom_future_field: { kept: 1 },
    };
    const parsed = readObjectiveConfig(raw);
    expect(serializeObjectiveConfig(parsed)).toEqual(raw);
  });

  it('preserves invalid values on known keys across read -> edit -> serialize when untouched', () => {
    const raw: Record<string, unknown> = {
      kind: 'essay_future_kind',
      points: Number.NaN,
      partial_credit_mode: 'unknown_mode',
      answer_key: { unexpected: 42 },
      explanation_md: 'Original explanation',
    };

    const parsed = readObjectiveConfig(raw);
    expect(parsed.kind).toBeUndefined();
    expect(parsed.points).toBeUndefined();
    expect(parsed.partial_credit_mode).toBeUndefined();
    expect(parsed.answer_key).toBeUndefined();

    // Edit an unrelated field (explanation_md) and serialize back
    const edited = { ...parsed, explanation_md: 'Updated explanation' };
    const serialized = serializeObjectiveConfig(edited);
    expect(serialized.kind).toBe('essay_future_kind');
    expect(Number.isNaN(serialized.points)).toBe(true);
    expect(serialized.partial_credit_mode).toBe('unknown_mode');
    expect(serialized.answer_key).toEqual({ unexpected: 42 });
    expect(serialized.explanation_md).toBe('Updated explanation');

    // Explicitly setting a valid value replaces the preserved invalid value
    const fixed = serializeObjectiveConfig({ ...edited, kind: 'single_choice', points: 5 });
    expect(fixed.kind).toBe('single_choice');
    expect(fixed.points).toBe(5);
    expect(fixed.partial_credit_mode).toBe('unknown_mode');
  });

  it('preserves unknown fields inside options[] and blanks[] and empty-string blank.label on round-trip', () => {
    const rawChoice: Record<string, unknown> = {
      kind: 'single_choice',
      points: 2,
      options: [
        { option_id: 'opt_a', content_md: 'Alpha', custom_hint: 'keep-me', rank: 1 },
        { option_id: 'opt_b', content_md: 'Beta' },
      ],
      answer_key: 'opt_a',
    };
    const parsedChoice = readObjectiveConfig(rawChoice);
    const editedChoice = {
      ...parsedChoice,
      options: parsedChoice.options?.map((o) =>
        o.option_id === 'opt_a' ? { ...o, content_md: 'Alpha Edited' } : o,
      ),
    };
    expect(serializeObjectiveConfig(editedChoice)).toEqual({
      kind: 'single_choice',
      points: 2,
      options: [
        { option_id: 'opt_a', content_md: 'Alpha Edited', custom_hint: 'keep-me', rank: 1 },
        { option_id: 'opt_b', content_md: 'Beta' },
      ],
      answer_key: 'opt_a',
    });

    const rawBlanks: Record<string, unknown> = {
      kind: 'fill_blank',
      points: 3,
      blanks: [
        {
          blank_id: 'b1',
          label: '',
          weight: 1,
          case_insensitive: true,
          trim_whitespace: true,
          accepted_answers: ['42'],
          custom_blank_meta: { tag: 'math' },
        },
      ],
    };
    const parsedBlanks = readObjectiveConfig(rawBlanks);
    expect(parsedBlanks.blanks?.[0].label).toBe('');
    expect(serializeObjectiveConfig(parsedBlanks)).toEqual(rawBlanks);
  });

  it('switches between single_choice and multi_choice while preserving options, explanation, and converting answer_key', () => {
    const initial = {
      kind: 'single_choice',
      points: 3,
      options: [
        { option_id: 'opt_a', content_md: 'Option A' },
        { option_id: 'opt_b', content_md: 'Option B' },
      ],
      answer_key: 'opt_b',
      explanation_md: 'Detailed explanation',
      show_explanation_in_practice: true,
    };

    const toMulti = switchObjectiveKind(initial, 'multi_choice', {});
    expect(toMulti.config).toMatchObject({
      kind: 'multi_choice',
      points: 3,
      options: initial.options,
      answer_key: ['opt_b'],
      partial_credit_mode: 'none',
      explanation_md: 'Detailed explanation',
      show_explanation_in_practice: true,
    });

    const backToSingle = switchObjectiveKind(toMulti.config, 'single_choice', toMulti.cache);
    expect(backToSingle.config).toMatchObject({
      kind: 'single_choice',
      points: 3,
      options: initial.options,
      answer_key: 'opt_b',
      explanation_md: 'Detailed explanation',
      show_explanation_in_practice: true,
    });
    expect(backToSingle.config).not.toHaveProperty('partial_credit_mode');
  });

  it('caches choice options when switching to true_false and restores them on switch back', () => {
    const initial = {
      kind: 'single_choice',
      points: 2,
      options: [
        { option_id: 'opt_a', content_md: 'Keep me A' },
        { option_id: 'opt_b', content_md: 'Keep me B' },
      ],
      answer_key: 'opt_a',
      explanation_md: 'Keep explanation',
    };

    const toTf = switchObjectiveKind(initial, 'true_false', {});
    expect(toTf.config).toMatchObject({
      kind: 'true_false',
      points: 2,
      answer_key: true,
      explanation_md: 'Keep explanation',
    });
    expect(toTf.config).not.toHaveProperty('options');

    const back = switchObjectiveKind(toTf.config, 'single_choice', toTf.cache as ObjectiveKindCache);
    expect(back.config.options).toEqual(initial.options);
    expect(back.config.answer_key).toBe('opt_a');
  });

  it('initializes fill_blank from {{blank_id}} placeholders in statement_md', () => {
    const switched = switchObjectiveKind(
      { kind: 'true_false', points: 5, answer_key: false, explanation_md: 'Exp' },
      'fill_blank',
      {},
      'The capital of France is {{blank_1}} and 2+2={{blank_2}}.',
    );
    expect(switched.config.kind).toBe('fill_blank');
    expect(switched.config.points).toBe(5);
    expect(switched.config.explanation_md).toBe('Exp');
    expect(switched.config.blanks).toEqual([
      { blank_id: 'blank_1', case_insensitive: false, trim_whitespace: true, accepted_answers: [] },
      { blank_id: 'blank_2', case_insensitive: false, trim_whitespace: true, accepted_answers: [] },
    ]);
  });

  it('does not create an orphan blank_1 when switching to fill_blank with empty stem, and syncs blanks with stem edits', () => {
    const switched = switchObjectiveKind(
      { kind: 'single_choice', points: 1, options: [{ option_id: 'opt_a', content_md: 'A' }], answer_key: 'opt_a' },
      'fill_blank',
      {},
      '1 + 1 =',
    );
    expect(switched.config.blanks).toEqual([]);

    const added = syncBlanksWithStatement('1 + 1 = {{blank_1}}', []);
    expect(added.changed).toBe(true);
    expect(added.blanks.map((b) => b.blank_id)).toEqual(['blank_1']);

    // Removing an empty placeholder auto-prunes it
    const pruned = syncBlanksWithStatement('1 + 1 =', added.blanks);
    expect(pruned.changed).toBe(true);
    expect(pruned.blanks).toEqual([]);

    // Removing a placeholder that already has answers preserves it so work is not lost
    const withAnswer = [{ ...added.blanks[0], accepted_answers: ['2'] }];
    const kept = syncBlanksWithStatement('1 + 1 =', withAnswer);
    expect(kept.changed).toBe(false);
    expect(kept.blanks).toEqual(withAnswer);

    expect(removeBlankPlaceholderFromMarkdown('1 + 1 = {{blank_1}}!', 'blank_1')).toBe('1 + 1 = !');
  });

  it('only creates and removes blanks in Markdown prose, preserving literal examples verbatim', () => {
    const examples = [
      '`{{x}}` and ``a ` {{span}}`` and $x_{{i}}$',
      '', '```js', '  {{x}}  +  {{fenced}}', '```',
      '', '~~~', '{{tilde}}', '~~~',
      '', '    {{indented}}',
      '', '$$', '{{formula}} + {{x}}', '$$',
    ].join('\n');
    const stem = `${examples}\n\nFirst {{x}}, then {{second}}, repeat {{x}}.`;
    expect(extractBlankIdsFromMarkdown(examples)).toEqual([]);
    expect(syncBlanksWithStatement(stem, []).blanks.map((b) => b.blank_id)).toEqual(['x', 'second']);
    expect(removeBlankPlaceholderFromMarkdown(stem, 'x')).toBe(`${examples}\n\nFirst , then {{second}}, repeat .`);
    expect(deriveDefaultTitleFromMarkdown('`{{x}}` and {{x}}')).toBe('{{x}} and ____');
  });

  it('derives concise plain-text title from statement_md', () => {
    expect(deriveDefaultTitleFromMarkdown('# **Hello** `World` [Link](https://example.com)')).toBe(
      'Hello World Link',
    );
    const longMd = '这是一道非常长的客观题题干内容用来测试自动截取三十到四十个字符作为默认标题的功能行为';
    const derived = deriveDefaultTitleFromMarkdown(longMd, 36);
    expect(derived.length).toBeLessThanOrEqual(37);
    expect(derived.endsWith('…')).toBe(true);
    expect(deriveDefaultTitleFromMarkdown('Fill {{blank_1}} here')).toBe('Fill ____ here');
  });

  it('extracts unique blank IDs and generates next option/blank IDs', () => {
    expect(extractBlankIdsFromMarkdown('A {{blank_1}}, B {{blank_2}}, repeat {{blank_1}}')).toEqual([
      'blank_1',
      'blank_2',
    ]);
    expect(
      nextOptionId([
        { option_id: 'opt_a', content_md: '' },
        { option_id: 'opt_b', content_md: '' },
        { option_id: 'opt_c', content_md: '' },
        { option_id: 'opt_d', content_md: '' },
      ]),
    ).toBe('opt_e');
    expect(nextBlankId([{ blank_id: 'blank_1' }, { blank_id: 'blank_2' }])).toBe('blank_3');
    expect(reorderArray(['a', 'b', 'c'], 2, 0)).toEqual(['c', 'a', 'b']);
  });

  it('invalidates trials for changed questions, not shuffled options or new grading rules', () => {
    const config = readObjectiveConfig({
      kind: 'multi_choice',
      options: [{ option_id: 'a', content_md: 'One' }, { option_id: 'b', content_md: 'Two' }],
      answer_key: ['a'],
    });
    const before = objectiveAnswerIdentity('Choose', config);
    const reordered = { ...config, options: config.options?.slice().reverse(), points: 8, answer_key: ['b'] };
    expect(objectiveAnswerIdentity('Choose', reordered)).toBe(before);
    expect(objectiveAnswerIdentity('Different stem', config)).not.toBe(before);
    expect(objectiveAnswerIdentity('Choose', { ...config, kind: 'single_choice' })).not.toBe(before);
    expect(objectiveAnswerIdentity('Choose', {
      ...config,
      options: [{ option_id: 'a', content_md: 'Two' }, { option_id: 'b', content_md: 'One' }],
    })).not.toBe(before);

    const blank = { blank_id: 'id', label: 'Name', accepted_answers: ['Ada'] };
    const initial = objectiveAnswerIdentity('{{id}}', { kind: 'fill_blank', blanks: [blank] });
    const newKey = { ...blank, weight: 5, accepted_answers: ['Grace'] };
    expect(objectiveAnswerIdentity('{{id}}', { kind: 'fill_blank', blanks: [newKey] })).toBe(initial);
    expect(objectiveAnswerIdentity('{{id}}', {
      kind: 'fill_blank', blanks: [{ ...blank, label: 'Surname' }],
    })).not.toBe(initial);
    expect(objectiveAnswerIdentity('{{id}}', {
      kind: 'fill_blank', blanks: [{ ...blank, blank_id: 'new_id' }],
    })).not.toBe(initial);
  });

  it('keeps fractional blank credits until the final score is displayed', () => {
    const config = {
      kind: 'fill_blank', points: 1,
      blanks: ['a', 'b', 'c'].map((blank_id) => ({ blank_id, accepted_answers: ['yes'] })),
    };
    const partial = simulateObjectiveGrade(config, { blank_answers: { a: 'yes', b: 'yes' } });
    expect(partial?.rawScore).toBeCloseTo(2 / 3, 12);
    expect(partial?.meta.blanks?.[0].score).toBeCloseTo(1 / 3, 12);
    expect(simulateObjectiveGrade(config, { blank_answers: { a: 'yes', b: 'yes', c: 'yes' } })?.rawScore).toBe(1);
  });

  it('simulates live graded preview for multi_choice half_credit and fill_blank', () => {
    const mcConfig = {
      kind: 'multi_choice',
      points: 4,
      partial_credit_mode: 'half_credit',
      options: [
        { option_id: 'opt_a', content_md: 'A' },
        { option_id: 'opt_b', content_md: 'B' },
        { option_id: 'opt_c', content_md: 'C' },
      ],
      answer_key: ['opt_a', 'opt_b'],
      explanation_md: 'A and B are correct',
    };
    const partial = simulateObjectiveGrade(mcConfig, { selected_option_ids: ['opt_a'] });
    expect(partial?.verdict).toBe('Partial');
    expect(partial?.rawScore).toBe(2);
    expect(partial?.rawMaxScore).toBe(4);
    expect(partial?.meta.feedback_revealed).toBe(true);
    expect(partial?.meta.explanation_md).toBe('A and B are correct');

    const wrong = simulateObjectiveGrade(mcConfig, { selected_option_ids: ['opt_a', 'opt_c'] });
    expect(wrong?.verdict).toBe('WrongAnswer');
    expect(wrong?.rawScore).toBe(0);

    const fbConfig = {
      kind: 'fill_blank',
      points: 6,
      blanks: [
        { blank_id: 'b1', weight: 1, case_insensitive: true, trim_whitespace: true, accepted_answers: ['Paris'] },
        { blank_id: 'b2', weight: 2, case_insensitive: false, trim_whitespace: true, accepted_answers: ['4'] },
      ],
    };
    const fbGrade = simulateObjectiveGrade(fbConfig, { blank_answers: { b1: '  paris ', b2: '5' } });
    expect(fbGrade?.verdict).toBe('Partial');
    expect(fbGrade?.rawScore).toBe(2);
    expect(fbGrade?.rawMaxScore).toBe(6);
  });
});
