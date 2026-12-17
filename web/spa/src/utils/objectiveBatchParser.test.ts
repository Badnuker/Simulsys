import { describe, expect, it } from 'vitest';
import {
  parseObjectiveBatchText,
  parsedObjectiveItemToDraftConfig,
  validateParsedObjectiveItem,
} from './objectiveBatchParser';

describe('parseObjectiveBatchText', () => {
  it('parses single choice, multiple choice, true/false, and fill-blank questions with explanations', () => {
    const sample = `
1. (5分) What is the time complexity of binary search?
A. O(1)
B. O(log n)
C. O(n)
D. O(n log n)
答案：B
解析：Binary search halves the search range each step.

2. Which of the following are prime numbers?
A. 2   B. 4   C. 5   D. 9
Answer: AC
Explanation: 2 and 5 are prime.

3、HTTP is a stateless protocol.
参考答案：正确
解析：Each request is independent.

4. The capital of France is ____ and its currency is ____.
答案：Paris | paris ; Euro
`;

    const items = parseObjectiveBatchText(sample, 10);
    expect(items).toHaveLength(4);

    // 1. Single choice with inline points
    expect(items[0].kind).toBe('single_choice');
    expect(items[0].points).toBe(5);
    expect(items[0].options).toHaveLength(4);
    expect(items[0].answer_key).toBe('opt_b');
    expect(items[0].explanation_md).toContain('halves the search range');
    expect(items[0].issues).toEqual([]);

    // 2. Multi choice with inline options
    expect(items[1].kind).toBe('multi_choice');
    expect(items[1].points).toBe(10);
    expect(items[1].options.map((o) => o.content_md)).toEqual(['2', '4', '5', '9']);
    expect(items[1].answer_key).toEqual(['opt_a', 'opt_c']);
    expect(items[1].issues).toEqual([]);

    // 3. True/False
    expect(items[2].kind).toBe('true_false');
    expect(items[2].answer_key).toBe(true);
    expect(items[2].issues).toEqual([]);

    // 4. Fill blank with multiple blanks & equivalent answers
    expect(items[3].kind).toBe('fill_blank');
    expect(items[3].statement_md).toContain('{{blank_1}}');
    expect(items[3].statement_md).toContain('{{blank_2}}');
    expect(items[3].blanks).toEqual([
      { blank_id: 'blank_1', accepted_answers: ['Paris', 'paris'] },
      { blank_id: 'blank_2', accepted_answers: ['Euro'] },
    ]);
    expect(items[3].issues).toEqual([]);

    // Draft config serialization
    const cfg0 = parsedObjectiveItemToDraftConfig(items[0]);
    expect(cfg0.kind).toBe('single_choice');
    expect(cfg0.answer_key).toBe('opt_b');
  });

  it('flags missing answers and invalid option letters for inline correction', () => {
    const sample = `
1. Missing answer key question
A. Alpha
B. Beta

2. Invalid answer letter question
A. One
B. Two
Answer: D
`;

    const items = parseObjectiveBatchText(sample, 5);
    expect(items).toHaveLength(2);
    expect(items[0].issues).toContain('missing_answer');
    expect(items[1].issues).toContain('invalid_answer_option');

    // Fixing inline clears validation issues
    const fixed = { ...items[1], answer_key: 'opt_a' };
    expect(validateParsedObjectiveItem(fixed)).toEqual([]);
  });
});
