import type { ObjectiveKind, ObjectiveOption } from '../types/api';
import { deriveDefaultTitleFromMarkdown } from './objectiveAuthoring';

export type ParsedObjectiveIssueCode =
  | 'missing_stem'
  | 'missing_options'
  | 'missing_answer'
  | 'invalid_answer_option'
  | 'missing_blank_answers';

export interface ParsedObjectiveItem {
  id: string;
  index: number;
  kind: ObjectiveKind;
  title: string;
  statement_md: string;
  options: ObjectiveOption[];
  answer_key: string | string[] | boolean | null;
  blanks: Array<{ blank_id: string; accepted_answers: string[] }>;
  explanation_md: string;
  points: number;
  issues: ParsedObjectiveIssueCode[];
}

const QUESTION_START_RE =
  /^\s*(?:(?:\(|（)?\d{1,3}(?:[、．）]\s*|[.)]\s+)|Q\d{1,3}[.:)\s]\s*|第\s*\d{1,3}\s*题[.:：\s]*)/i;
const OPTION_LINE_RE = /^\s*(?:\(|（)?([A-H])(?:\)|）|[.、．:：])\s*(.+)$/;
const ANSWER_LINE_RE = /^\s*(?:【?\s*(?:参考答案|标准答案|标答|答案|Answer|Ans|Key)\s*】?\s*[:：]?\s*)(.+)$/i;
const EXPLANATION_LINE_RE = /^\s*(?:【?\s*(?:答案解析|题目解析|解析|Explanation|Analysis|Note)\s*】?\s*[:：]?\s*)(.*)$/i;
const POINTS_INLINE_RE = /(?:\(|（|\[|【)\s*(\d+(?:\.\d+)?)\s*(?:分|pts?|points?)\s*(?:\)|）|\]|】)/i;

function optionIdForLetter(letter: string): string {
  return `opt_${letter.toLowerCase()}`;
}

function parseTrueFalseAnswer(raw: string): boolean | null {
  const s = raw.trim().toLowerCase();
  if (['t', 'true', 'yes', 'y', '1', '对', '正确', '√', '是'].includes(s)) {
    return true;
  }
  if (['f', 'false', 'no', 'n', '0', '错', '错误', '×', '否'].includes(s)) {
    return false;
  }
  return null;
}

function extractOptionLetters(raw: string): string[] {
  const cleaned = raw
    .trim()
    .toUpperCase()
    .replace(/[\s,，、;；/]+/g, '');
  if (!cleaned || !/^[A-H]+$/.test(cleaned)) {
    return [];
  }
  return Array.from(new Set(cleaned.split('')));
}

function trySplitInlineOptions(line: string): Array<{ letter: string; text: string }> | null {
  // Matches lines like "A. foo   B. bar   C. baz   D. qux"
  const markerRe = /(?:^|\s{2,}|\t)(?:\(|（)?([A-H])(?:\)|）|[.、．:：])\s*/g;
  const matches: Array<{ letter: string; start: number; contentStart: number }> = [];
  let m: RegExpExecArray | null;
  while ((m = markerRe.exec(line)) !== null) {
    matches.push({
      letter: m[1].toUpperCase(),
      start: m.index,
      contentStart: m.index + m[0].length,
    });
  }
  if (matches.length < 2) return null;
  const out: Array<{ letter: string; text: string }> = [];
  for (let i = 0; i < matches.length; i++) {
    const end = i + 1 < matches.length ? matches[i + 1].start : line.length;
    const text = line.slice(matches[i].contentStart, end).trim();
    if (text) {
      out.push({ letter: matches[i].letter, text });
    }
  }
  return out.length >= 2 ? out : null;
}

function splitIntoQuestionBlocks(rawText: string): string[] {
  const normalized = rawText.replace(/\r\n?/g, '\n').trim();
  if (!normalized) return [];

  const lines = normalized.split('\n');
  const numberedStarts: number[] = [];
  for (let i = 0; i < lines.length; i++) {
    if (QUESTION_START_RE.test(lines[i])) {
      numberedStarts.push(i);
    }
  }

  if (numberedStarts.length > 0) {
    const blocks: string[] = [];
    if (numberedStarts[0] > 0) {
      const prefix = lines.slice(0, numberedStarts[0]).join('\n').trim();
      if (prefix) blocks.push(prefix);
    }
    for (let i = 0; i < numberedStarts.length; i++) {
      const start = numberedStarts[i];
      const end = i + 1 < numberedStarts.length ? numberedStarts[i + 1] : lines.length;
      const chunk = lines.slice(start, end).join('\n').trim();
      if (chunk) blocks.push(chunk);
    }
    return blocks;
  }

  // Fallback: split on double newlines
  return normalized
    .split(/\n{2,}/)
    .map((b) => b.trim())
    .filter(Boolean);
}

export function validateParsedObjectiveItem(
  item: Omit<ParsedObjectiveItem, 'issues'>,
): ParsedObjectiveIssueCode[] {
  const issues: ParsedObjectiveIssueCode[] = [];
  if (!item.statement_md.trim()) {
    issues.push('missing_stem');
  }
  if (item.kind === 'single_choice' || item.kind === 'multi_choice') {
    const nonEmptyOpts = item.options.filter((o) => o.content_md.trim().length > 0);
    if (nonEmptyOpts.length < 2) {
      issues.push('missing_options');
    }
    const validIds = new Set(item.options.map((o) => o.option_id));
    if (item.kind === 'single_choice') {
      if (typeof item.answer_key !== 'string' || !item.answer_key.trim()) {
        issues.push('missing_answer');
      } else if (!validIds.has(item.answer_key)) {
        issues.push('invalid_answer_option');
      }
    } else {
      if (!Array.isArray(item.answer_key) || item.answer_key.length === 0) {
        issues.push('missing_answer');
      } else if (item.answer_key.some((id) => !validIds.has(id))) {
        issues.push('invalid_answer_option');
      }
    }
  } else if (item.kind === 'true_false') {
    if (typeof item.answer_key !== 'boolean') {
      issues.push('missing_answer');
    }
  } else if (item.kind === 'fill_blank') {
    if (
      item.blanks.length === 0 ||
      item.blanks.some((b) => b.accepted_answers.filter((a) => a.trim().length > 0).length === 0)
    ) {
      issues.push('missing_blank_answers');
    }
  }
  return issues;
}

export function parseObjectiveBatchText(
  rawText: string,
  defaultPoints = 5,
): ParsedObjectiveItem[] {
  const blocks = splitIntoQuestionBlocks(rawText);
  const safePoints = Number.isFinite(defaultPoints) && defaultPoints > 0 ? defaultPoints : 5;

  return blocks.map((block, idx) => {
    const lines = block.split('\n');
    const stemLines: string[] = [];
    const optionsMap = new Map<string, string>();
    const optionOrder: string[] = [];
    let rawAnswer = '';
    const explanationLines: string[] = [];
    let mode: 'stem' | 'options' | 'explanation' = 'stem';
    let points = safePoints;

    for (let i = 0; i < lines.length; i++) {
      let line = lines[i];
      if (i === 0) {
        line = line.replace(QUESTION_START_RE, '');
        const ptsMatch = line.match(POINTS_INLINE_RE);
        if (ptsMatch) {
          const parsedPts = Number(ptsMatch[1]);
          if (Number.isFinite(parsedPts) && parsedPts > 0) {
            points = parsedPts;
          }
          line = line.replace(POINTS_INLINE_RE, '').trim();
        }
      }

      const trimmed = line.trim();
      if (!trimmed) continue;

      const expMatch = line.match(EXPLANATION_LINE_RE);
      if (expMatch) {
        mode = 'explanation';
        if (expMatch[1].trim()) {
          explanationLines.push(expMatch[1].trim());
        }
        continue;
      }

      const ansMatch = line.match(ANSWER_LINE_RE);
      if (ansMatch) {
        rawAnswer = ansMatch[1].trim();
        continue;
      }

      if (mode === 'explanation') {
        explanationLines.push(trimmed);
        continue;
      }

      const inlineOpts = trySplitInlineOptions(line);
      if (inlineOpts) {
        mode = 'options';
        for (const opt of inlineOpts) {
          if (!optionsMap.has(opt.letter)) optionOrder.push(opt.letter);
          optionsMap.set(opt.letter, opt.text);
        }
        continue;
      }

      const optMatch = line.match(OPTION_LINE_RE);
      if (optMatch) {
        mode = 'options';
        const letter = optMatch[1].toUpperCase();
        if (!optionsMap.has(letter)) optionOrder.push(letter);
        optionsMap.set(letter, optMatch[2].trim());
        continue;
      }

      if (mode === 'options' && optionOrder.length > 0) {
        const lastLetter = optionOrder[optionOrder.length - 1];
        optionsMap.set(lastLetter, `${optionsMap.get(lastLetter) ?? ''}\n${trimmed}`.trim());
      } else {
        stemLines.push(trimmed);
      }
    }

    let statementMd = stemLines.join('\n').trim();
    const options: ObjectiveOption[] = optionOrder.map((letter) => ({
      option_id: optionIdForLetter(letter),
      content_md: optionsMap.get(letter) ?? '',
    }));

    // Determine kind & answer key
    let kind: ObjectiveKind = 'single_choice';
    let answerKey: string | string[] | boolean | null = null;
    const blanks: Array<{ blank_id: string; accepted_answers: string[] }> = [];

    if (options.length > 0) {
      const letters = extractOptionLetters(rawAnswer);
      if (letters.length > 1) {
        kind = 'multi_choice';
        answerKey = letters.map(optionIdForLetter);
      } else if (letters.length === 1) {
        kind = 'single_choice';
        answerKey = optionIdForLetter(letters[0]);
      } else {
        kind = 'single_choice';
        answerKey = null;
      }
    } else {
      const tf = rawAnswer ? parseTrueFalseAnswer(rawAnswer) : null;
      if (tf !== null) {
        kind = 'true_false';
        answerKey = tf;
      } else if (rawAnswer || /_{2,}|\{\{blank_\d+\}\}/.test(statementMd)) {
        kind = 'fill_blank';
        const parts = rawAnswer
          ? rawAnswer
              .split(/[;；]/)
              .map((p) => p.trim())
              .filter(Boolean)
          : [];
        const blankCount = Math.max(parts.length, 1);
        for (let b = 0; b < blankCount; b++) {
          const accepted = parts[b]
            ? parts[b]
                .split('|')
                .map((s) => s.trim())
                .filter(Boolean)
            : [];
          blanks.push({
            blank_id: `blank_${b + 1}`,
            accepted_answers: accepted,
          });
        }
        // Replace raw underscores with canonical {{blank_N}} placeholders if not already present
        if (!/\{\{blank_\d+\}\}/.test(statementMd)) {
          let bIdx = 0;
          if (/_{2,}/.test(statementMd)) {
            statementMd = statementMd.replace(/_{2,}/g, () => `{{blank_${++bIdx}}}`);
          } else if (statementMd) {
            statementMd = `${statementMd} {{blank_1}}`;
          }
        }
      } else {
        kind = 'single_choice';
        answerKey = null;
      }
    }

    const explanationMd = explanationLines.join('\n').trim();
    const title = deriveDefaultTitleFromMarkdown(statementMd) || `Question ${idx + 1}`;
    const baseItem = {
      id: `batch_${idx + 1}`,
      index: idx + 1,
      kind,
      title,
      statement_md: statementMd,
      options,
      answer_key: answerKey,
      blanks,
      explanation_md: explanationMd,
      points,
    };

    return {
      ...baseItem,
      issues: validateParsedObjectiveItem(baseItem),
    };
  });
}

export function parsedObjectiveItemToDraftConfig(
  item: ParsedObjectiveItem,
): Record<string, unknown> {
  const base: Record<string, unknown> = {
    kind: item.kind,
    points: item.points,
    explanation_md: item.explanation_md,
    show_explanation_in_practice: false,
  };
  if (item.kind === 'single_choice') {
    base.options = item.options;
    base.answer_key = typeof item.answer_key === 'string' ? item.answer_key : '';
  } else if (item.kind === 'multi_choice') {
    base.options = item.options;
    base.answer_key = Array.isArray(item.answer_key) ? item.answer_key : [];
    base.partial_credit_mode = 'proportional';
  } else if (item.kind === 'true_false') {
    base.answer_key = typeof item.answer_key === 'boolean' ? item.answer_key : true;
  } else if (item.kind === 'fill_blank') {
    base.blanks = item.blanks.map((b) => ({
      blank_id: b.blank_id,
      weight: 1,
      case_insensitive: true,
      trim_whitespace: true,
      accepted_answers: b.accepted_answers,
    }));
  }
  return base;
}
