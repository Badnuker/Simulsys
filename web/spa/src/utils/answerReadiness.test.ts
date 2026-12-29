import { describe, expect, it } from 'vitest';
import type { PluginUIDescriptor } from '../types/api';
import { isAnswerReady } from './answerReadiness';

const descriptor: PluginUIDescriptor = {
  plugin_id: 'builtin.objective', requested_version: '1.0.0', resolved_version: '1.0.0',
  display_name: 'Objective', execution_mode: 'single_shot', answer_payload_schema: {},
  ui_schema: { answer_input: { widget: 'form', layout: 'objective_item' } },
};
const first = { option_id: 'a', content_md: 'One' };
const second = { option_id: 'b', content_md: 'Two' };
const blank = { blank_id: 'x' };

describe('objective answer readiness', () => {
  it.each([
    { problem: 'unknown kind', config: { kind: 'other' } },
    { problem: 'one option', config: { kind: 'single_choice', options: [first] } },
    { problem: 'duplicate option IDs', config: { kind: 'multi_choice', options: [first, { ...second, option_id: 'a' }] } },
    { problem: 'empty option ID', config: { kind: 'single_choice', options: [first, { ...second, option_id: ' ' }] } },
    { problem: 'empty option text', config: { kind: 'multi_choice', options: [first, { ...second, content_md: '\t' }] } },
    { problem: 'malformed extra option', config: { kind: 'single_choice', options: [first, second, null] } },
    { problem: 'no blanks', config: { kind: 'fill_blank', blanks: [] } },
    { problem: 'empty blank ID', config: { kind: 'fill_blank', blanks: [{ blank_id: ' ' }] } },
    { problem: 'duplicate blank IDs', config: { kind: 'fill_blank', blanks: [blank, blank] } },
    { problem: 'IDs identical after trimming', config: { kind: 'fill_blank', blanks: [blank, { blank_id: ' x ' }] } },
  ])('rejects $problem', ({ config }) => {
    expect(isAnswerReady(descriptor.plugin_id, descriptor, config, 'Stem')).toBe(false);
  });

  it('distinguishes missing projections and unmatched placeholders from legitimate legacy fallbacks', () => {
    const config = { kind: 'fill_blank', blanks: [blank] };
    const ready = (stem?: string) => isAnswerReady(descriptor.plugin_id, descriptor, config, stem);
    expect(ready()).toBe(false);
    expect(ready('')).toBe(true);
    expect(ready('`{{x}}` and $a_{{index}}$')).toBe(true);
    expect(ready('{{x}} twice: {{x}}')).toBe(true);
    expect(ready('{{x}} and {{missing}}')).toBe(false);
    expect(isAnswerReady(descriptor.plugin_id, descriptor, { kind: 'single_choice', options: [first, second] }, '')).toBe(true);
  });
});
