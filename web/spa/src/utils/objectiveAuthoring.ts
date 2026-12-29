import type {
  ObjectiveBlankGradeDetail,
  ObjectiveKind,
  ObjectiveOption,
  ObjectivePartialCreditMode,
  ObjectivePublicConfig,
  ObjectiveReportMeta,
} from '../types/api';
import { markdownBlankIds, replaceMarkdownBlanks } from './safeMarkdown';

export interface ObjectiveOptionAuthoring extends ObjectiveOption {
  extra?: Record<string, unknown>;
}

export interface ObjectiveBlankAuthoring {
  blank_id: string;
  label?: string;
  weight?: number;
  case_insensitive?: boolean;
  trim_whitespace?: boolean;
  accepted_answers: string[];
  extra?: Record<string, unknown>;
  preservedInvalid?: Record<string, unknown>;
}

export interface ObjectiveDraftConfig {
  kind?: ObjectiveKind;
  points?: number;
  options?: ObjectiveOptionAuthoring[];
  partial_credit_mode?: ObjectivePartialCreditMode;
  blanks?: ObjectiveBlankAuthoring[];
  answer_key?: string | string[] | boolean;
  explanation_md?: string;
  show_explanation_in_practice?: boolean;
  extra?: Record<string, unknown>;
  preservedInvalid?: Record<string, unknown>;
}

export interface ObjectiveKindCache {
  options?: ObjectiveOptionAuthoring[];
  singleAnswer?: string;
  multiAnswer?: string[];
  partialCreditMode?: ObjectivePartialCreditMode;
  boolAnswer?: boolean;
  blanks?: ObjectiveBlankAuthoring[];
}

const KNOWN_KEYS = new Set([
  'kind',
  'points',
  'options',
  'partial_credit_mode',
  'blanks',
  'answer_key',
  'explanation_md',
  'show_explanation_in_practice',
]);

const KNOWN_OPTION_KEYS = new Set(['option_id', 'content_md']);

const KNOWN_BLANK_KEYS = new Set([
  'blank_id',
  'label',
  'weight',
  'case_insensitive',
  'trim_whitespace',
  'accepted_answers',
]);

const VALID_KINDS = new Set<ObjectiveKind>([
  'single_choice',
  'multi_choice',
  'true_false',
  'fill_blank',
]);

const VALID_PARTIAL_MODES = new Set<ObjectivePartialCreditMode>([
  'none',
  'proportional',
  'half_credit',
]);

/**
 * Parses a raw draft_config record into a typed ObjectiveDraftConfig without
 * fabricating missing required fields on blank `{}` drafts.
 * Invalid values on known keys and unknown keys inside nested options[]/blanks[]
 * are preserved losslessly for untouched round-trips.
 */
export function readObjectiveConfig(raw: Record<string, unknown>): ObjectiveDraftConfig {
  const cfg: ObjectiveDraftConfig = {};
  const preservedInvalid: Record<string, unknown> = {};

  if (typeof raw.kind === 'string' && VALID_KINDS.has(raw.kind as ObjectiveKind)) {
    cfg.kind = raw.kind as ObjectiveKind;
  } else if ('kind' in raw && raw.kind !== undefined) {
    preservedInvalid.kind = raw.kind;
  }

  if (typeof raw.points === 'number' && Number.isFinite(raw.points)) {
    cfg.points = raw.points;
  } else if ('points' in raw && raw.points !== undefined) {
    preservedInvalid.points = raw.points;
  }

  if (Array.isArray(raw.options)) {
    cfg.options = raw.options
      .filter((item): item is Record<string, unknown> => Boolean(item && typeof item === 'object'))
      .map((item) => {
        const opt: ObjectiveOptionAuthoring = {
          option_id: typeof item.option_id === 'string' ? item.option_id : '',
          content_md: typeof item.content_md === 'string' ? item.content_md : '',
        };
        const optExtra: Record<string, unknown> = {};
        for (const [k, v] of Object.entries(item)) {
          if (!KNOWN_OPTION_KEYS.has(k)) {
            optExtra[k] = v;
          }
        }
        if (Object.keys(optExtra).length > 0) {
          opt.extra = optExtra;
        }
        return opt;
      });
  } else if ('options' in raw && raw.options !== undefined) {
    preservedInvalid.options = raw.options;
  }

  if (
    typeof raw.partial_credit_mode === 'string' &&
    VALID_PARTIAL_MODES.has(raw.partial_credit_mode as ObjectivePartialCreditMode)
  ) {
    cfg.partial_credit_mode = raw.partial_credit_mode as ObjectivePartialCreditMode;
  } else if ('partial_credit_mode' in raw && raw.partial_credit_mode !== undefined) {
    preservedInvalid.partial_credit_mode = raw.partial_credit_mode;
  }

  if (Array.isArray(raw.blanks)) {
    cfg.blanks = raw.blanks
      .filter((item): item is Record<string, unknown> => Boolean(item && typeof item === 'object'))
      .map((item) => {
        const blank: ObjectiveBlankAuthoring = {
          blank_id: typeof item.blank_id === 'string' ? item.blank_id : '',
          accepted_answers: Array.isArray(item.accepted_answers)
            ? item.accepted_answers.map((v) => String(v))
            : [],
        };
        const blankInvalid: Record<string, unknown> = {};
        if (typeof item.label === 'string') {
          blank.label = item.label;
        } else if ('label' in item && item.label !== undefined) {
          blankInvalid.label = item.label;
        }
        if (typeof item.weight === 'number' && Number.isFinite(item.weight)) {
          blank.weight = item.weight;
        } else if ('weight' in item && item.weight !== undefined) {
          blankInvalid.weight = item.weight;
        }
        if (typeof item.case_insensitive === 'boolean') {
          blank.case_insensitive = item.case_insensitive;
        } else if ('case_insensitive' in item && item.case_insensitive !== undefined) {
          blankInvalid.case_insensitive = item.case_insensitive;
        }
        if (typeof item.trim_whitespace === 'boolean') {
          blank.trim_whitespace = item.trim_whitespace;
        } else if ('trim_whitespace' in item && item.trim_whitespace !== undefined) {
          blankInvalid.trim_whitespace = item.trim_whitespace;
        }
        const blankExtra: Record<string, unknown> = {};
        for (const [k, v] of Object.entries(item)) {
          if (!KNOWN_BLANK_KEYS.has(k)) {
            blankExtra[k] = v;
          }
        }
        if (Object.keys(blankExtra).length > 0) {
          blank.extra = blankExtra;
        }
        if (Object.keys(blankInvalid).length > 0) {
          blank.preservedInvalid = blankInvalid;
        }
        return blank;
      });
  } else if ('blanks' in raw && raw.blanks !== undefined) {
    preservedInvalid.blanks = raw.blanks;
  }

  if (
    typeof raw.answer_key === 'string' ||
    typeof raw.answer_key === 'boolean' ||
    Array.isArray(raw.answer_key)
  ) {
    cfg.answer_key = Array.isArray(raw.answer_key)
      ? raw.answer_key.map((v) => String(v))
      : raw.answer_key;
  } else if ('answer_key' in raw && raw.answer_key !== undefined) {
    preservedInvalid.answer_key = raw.answer_key;
  }

  if (typeof raw.explanation_md === 'string') {
    cfg.explanation_md = raw.explanation_md;
  } else if ('explanation_md' in raw && raw.explanation_md !== undefined) {
    preservedInvalid.explanation_md = raw.explanation_md;
  }

  if (typeof raw.show_explanation_in_practice === 'boolean') {
    cfg.show_explanation_in_practice = raw.show_explanation_in_practice;
  } else if ('show_explanation_in_practice' in raw && raw.show_explanation_in_practice !== undefined) {
    preservedInvalid.show_explanation_in_practice = raw.show_explanation_in_practice;
  }

  const extra: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(raw)) {
    if (!KNOWN_KEYS.has(k)) {
      extra[k] = v;
    }
  }
  if (Object.keys(extra).length > 0) {
    cfg.extra = extra;
  }
  if (Object.keys(preservedInvalid).length > 0) {
    cfg.preservedInvalid = preservedInvalid;
  }

  return cfg;
}

/**
 * Serializes ObjectiveDraftConfig back to a plain JSON object without fabricating
 * missing fields and while preserving any extra keys and untouched invalid values.
 */
export function serializeObjectiveConfig(cfg: ObjectiveDraftConfig): Record<string, unknown> {
  const out: Record<string, unknown> = {
    ...(cfg.extra ?? {}),
    ...(cfg.preservedInvalid ?? {}),
  };

  if (cfg.kind !== undefined) out.kind = cfg.kind;
  if (typeof cfg.points === 'number' && Number.isFinite(cfg.points)) out.points = cfg.points;
  if (cfg.options !== undefined) {
    out.options = cfg.options.map((opt) => ({
      ...(opt.extra ?? {}),
      option_id: opt.option_id,
      content_md: opt.content_md,
    }));
  }
  if (cfg.partial_credit_mode !== undefined) out.partial_credit_mode = cfg.partial_credit_mode;
  if (cfg.blanks !== undefined) {
    out.blanks = cfg.blanks.map((blank) => {
      const item: Record<string, unknown> = {
        ...(blank.extra ?? {}),
        ...(blank.preservedInvalid ?? {}),
        blank_id: blank.blank_id,
        accepted_answers: blank.accepted_answers,
      };
      if (blank.label !== undefined) item.label = blank.label;
      if (typeof blank.weight === 'number' && Number.isFinite(blank.weight)) {
        item.weight = blank.weight;
      }
      if (typeof blank.case_insensitive === 'boolean') {
        item.case_insensitive = blank.case_insensitive;
      }
      if (typeof blank.trim_whitespace === 'boolean') {
        item.trim_whitespace = blank.trim_whitespace;
      }
      return item;
    });
  }
  if (cfg.answer_key !== undefined) out.answer_key = cfg.answer_key;
  if (cfg.explanation_md !== undefined) out.explanation_md = cfg.explanation_md;
  if (typeof cfg.show_explanation_in_practice === 'boolean') {
    out.show_explanation_in_practice = cfg.show_explanation_in_practice;
  }

  return out;
}

export function buildDefaultChoiceOptions(): ObjectiveOption[] {
  return [
    { option_id: 'opt_a', content_md: '' },
    { option_id: 'opt_b', content_md: '' },
    { option_id: 'opt_c', content_md: '' },
    { option_id: 'opt_d', content_md: '' },
  ];
}

export function buildDefaultBlank(blankId = 'blank_1'): ObjectiveBlankAuthoring {
  return {
    blank_id: blankId,
    case_insensitive: false,
    trim_whitespace: true,
    accepted_answers: [],
  };
}

export function extractBlankIdsFromMarkdown(markdown: string): string[] {
  return Array.from(markdownBlankIds(markdown));
}

export function nextOptionId(options: readonly ObjectiveOption[]): string {
  const existing = new Set(options.map((o) => o.option_id));
  for (let i = 0; i < 26; i++) {
    const candidate = `opt_${String.fromCharCode(97 + i)}`;
    if (!existing.has(candidate)) return candidate;
  }
  let n = options.length + 1;
  while (existing.has(`opt_${n}`)) n++;
  return `opt_${n}`;
}

export function nextBlankId(blanks: readonly { blank_id: string }[]): string {
  const existing = new Set(blanks.map((b) => b.blank_id));
  let n = 1;
  while (existing.has(`blank_${n}`)) n++;
  return `blank_${n}`;
}

function isEmptyBlankConfig(blank: ObjectiveBlankAuthoring): boolean {
  return (
    blank.accepted_answers.length === 0 &&
    !blank.label?.trim() &&
    blank.weight === undefined
  );
}

/**
 * Keeps fill_blank `blanks` automatically synchronized with `{{blank_id}}` placeholders
 * in `statementMd`:
 * - Adds newly typed placeholders in order of appearance.
 * - Drops blanks removed from `statementMd` when they have no answers/label/weight yet.
 * - Preserves removed blanks that already have answers so authors never silently lose work.
 */
export function syncBlanksWithStatement(
  statementMd: string,
  currentBlanks: readonly ObjectiveBlankAuthoring[],
): { blanks: ObjectiveBlankAuthoring[]; changed: boolean } {
  const detected = markdownBlankIds(statementMd);
  const byId = new Map<string, ObjectiveBlankAuthoring>();
  for (const b of currentBlanks) {
    byId.set(b.blank_id, b);
  }

  const next: ObjectiveBlankAuthoring[] = [];
  for (const id of detected) {
    next.push(byId.get(id) ?? buildDefaultBlank(id));
  }
  for (const b of currentBlanks) {
    if (!detected.has(b.blank_id) && !isEmptyBlankConfig(b)) {
      next.push(b);
    }
  }

  const changed =
    next.length !== currentBlanks.length ||
    next.some((b, i) => b.blank_id !== currentBlanks[i]?.blank_id);
  return { blanks: next, changed };
}

export function removeBlankPlaceholderFromMarkdown(statementMd: string, blankId: string): string {
  return replaceMarkdownBlanks(statementMd, '', blankId);
}

export function reorderArray<T>(items: readonly T[], fromIndex: number, toIndex: number): T[] {
  if (
    fromIndex === toIndex ||
    fromIndex < 0 ||
    toIndex < 0 ||
    fromIndex >= items.length ||
    toIndex >= items.length
  ) {
    return items.slice();
  }
  const next = items.slice();
  const [moved] = next.splice(fromIndex, 1);
  next.splice(toIndex, 0, moved);
  return next;
}

/**
 * Switches an objective draft between single_choice, multi_choice, true_false, and fill_blank
 * while preserving stem-independent metadata (points, explanation_md, show_explanation_in_practice),
 * compatible choice options, and session cache for lossless round-trip toggling.
 */
export function switchObjectiveKind(
  currentRaw: Record<string, unknown>,
  targetKind: ObjectiveKind,
  cache: ObjectiveKindCache,
  statementMd = '',
): { config: Record<string, unknown>; cache: ObjectiveKindCache } {
  const current = readObjectiveConfig(currentRaw);
  const nextCache: ObjectiveKindCache = { ...cache };

  if (current.kind === 'single_choice') {
    if (current.options && current.options.length > 0) nextCache.options = current.options;
    if (typeof current.answer_key === 'string') nextCache.singleAnswer = current.answer_key;
  } else if (current.kind === 'multi_choice') {
    if (current.options && current.options.length > 0) nextCache.options = current.options;
    if (Array.isArray(current.answer_key)) nextCache.multiAnswer = current.answer_key;
    if (current.partial_credit_mode) nextCache.partialCreditMode = current.partial_credit_mode;
  } else if (current.kind === 'true_false') {
    if (typeof current.answer_key === 'boolean') nextCache.boolAnswer = current.answer_key;
  } else if (current.kind === 'fill_blank') {
    if (current.blanks && current.blanks.length > 0) nextCache.blanks = current.blanks;
  }

  const next: ObjectiveDraftConfig = {
    kind: targetKind,
    points: current.points ?? 1,
    ...(current.explanation_md !== undefined ? { explanation_md: current.explanation_md } : {}),
    ...(current.show_explanation_in_practice !== undefined
      ? { show_explanation_in_practice: current.show_explanation_in_practice }
      : {}),
    ...(current.extra ? { extra: current.extra } : {}),
  };

  if (targetKind === 'single_choice') {
    const opts =
      (current.options && current.options.length > 0 ? current.options : nextCache.options) ??
      buildDefaultChoiceOptions();
    const validIds = new Set(opts.map((o) => o.option_id));
    let key: string | undefined;
    if (typeof current.answer_key === 'string' && validIds.has(current.answer_key)) {
      key = current.answer_key;
    } else if (Array.isArray(current.answer_key)) {
      key = current.answer_key.find((id) => validIds.has(id));
    } else if (nextCache.singleAnswer && validIds.has(nextCache.singleAnswer)) {
      key = nextCache.singleAnswer;
    }
    next.options = opts;
    next.answer_key = key ?? opts[0]?.option_id ?? 'opt_a';
  } else if (targetKind === 'multi_choice') {
    const opts =
      (current.options && current.options.length > 0 ? current.options : nextCache.options) ??
      buildDefaultChoiceOptions();
    const validIds = new Set(opts.map((o) => o.option_id));
    let keys: string[] = [];
    if (Array.isArray(current.answer_key)) {
      keys = current.answer_key.filter((id) => validIds.has(id));
    } else if (typeof current.answer_key === 'string' && validIds.has(current.answer_key)) {
      keys = [current.answer_key];
    } else if (nextCache.multiAnswer) {
      keys = nextCache.multiAnswer.filter((id) => validIds.has(id));
    }
    if (keys.length === 0 && opts[0]?.option_id) {
      keys = [opts[0].option_id];
    }
    next.options = opts;
    next.partial_credit_mode = current.partial_credit_mode ?? nextCache.partialCreditMode ?? 'none';
    next.answer_key = keys;
  } else if (targetKind === 'true_false') {
    next.answer_key =
      typeof current.answer_key === 'boolean'
        ? current.answer_key
        : (nextCache.boolAnswer ?? true);
  } else if (targetKind === 'fill_blank') {
    const cachedById = new Map<string, ObjectiveBlankAuthoring>();
    for (const b of nextCache.blanks ?? []) {
      cachedById.set(b.blank_id, b);
    }
    const detected = extractBlankIdsFromMarkdown(statementMd);
    if (detected.length > 0) {
      next.blanks = detected.map((id) => cachedById.get(id) ?? buildDefaultBlank(id));
    } else if (nextCache.blanks && nextCache.blanks.some((b) => !isEmptyBlankConfig(b))) {
      next.blanks = nextCache.blanks.filter((b) => !isEmptyBlankConfig(b));
    } else {
      next.blanks = [];
    }
  }

  return {
    config: serializeObjectiveConfig(next),
    cache: nextCache,
  };
}

export function deriveDefaultTitleFromMarkdown(markdown: string, maxLength = 36): string {
  const plain = replaceMarkdownBlanks(markdown, '\x00BLANK\x00')
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/\$\$([\s\S]*?)\$\$/g, '$1')
    .replace(/\$([^$\n]+)\$/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^\s{0,3}(?:#{1,6}\s+|>\s+|[-*+]\s+|\d+\.\s+)/gm, '')
    .replace(/\{\{[\w-]+\}\}|[*_~]+/g, (match) => match.startsWith('{{') ? match : '')
    .replace(/\x00BLANK\x00/g, '____')
    .replace(/\s+/g, ' ')
    .trim();

  if (!plain) return '';
  if (plain.length <= maxLength) return plain;
  return `${plain.slice(0, maxLength).trimEnd()}…`;
}

export function isAutoTitleEligible(title: string, lastAutoTitle: string): boolean {
  const trimmed = title.trim();
  return trimmed === '' || trimmed === 'Untitled Problem' || title === lastAutoTitle;
}

/** A trial answer follows stable option IDs, not display order, point values or grading keys. */
export function objectiveAnswerIdentity(statementMd: string, config: ObjectivePublicConfig): string {
  const options = config.kind === 'single_choice' || config.kind === 'multi_choice'
    ? config.options?.map((option) => [option.option_id, option.content_md])
        .sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0)
    : undefined;
  const blanks = config.kind === 'fill_blank'
    ? config.blanks?.map((blank) => [blank.blank_id, blank.label?.trim() || ''])
    : undefined;
  return JSON.stringify([config.kind, statementMd, options, blanks]);
}

export interface SimulatedObjectiveGrade {
  meta: ObjectiveReportMeta;
  verdict: string;
  rawScore: number;
  rawMaxScore: number;
}

export function simulateObjectiveGrade(
  rawConfig: Record<string, unknown>,
  answer: Record<string, unknown>,
): SimulatedObjectiveGrade | null {
  const cfg = readObjectiveConfig(rawConfig);
  if (!cfg.kind) return null;

  const maxScore = typeof cfg.points === 'number' && cfg.points > 0 ? cfg.points : 1;

  if (cfg.kind === 'single_choice') {
    const selected =
      typeof answer.selected_option_id === 'string' ? answer.selected_option_id : undefined;
    const expected = typeof cfg.answer_key === 'string' ? cfg.answer_key : '';
    const correct = Boolean(selected && expected && selected === expected);
    return {
      verdict: correct ? 'Accepted' : 'WrongAnswer',
      rawScore: correct ? maxScore : 0,
      rawMaxScore: maxScore,
      meta: {
        kind: 'single_choice',
        options: cfg.options ?? [],
        student_answer: selected ? { selected_option_id: selected } : {},
        reference_answer: expected,
        explanation_md: cfg.explanation_md ?? '',
        feedback_revealed: true,
      },
    };
  }

  if (cfg.kind === 'multi_choice') {
    const selectedIds = Array.isArray(answer.selected_option_ids)
      ? Array.from(new Set(answer.selected_option_ids.map(String)))
      : [];
    const expectedIds = Array.isArray(cfg.answer_key) ? cfg.answer_key.map(String) : [];
    const expectedSet = new Set(expectedIds);
    const hasWrong = selectedIds.some((id) => !expectedSet.has(id));
    const matched = selectedIds.filter((id) => expectedSet.has(id)).length;
    const mode = cfg.partial_credit_mode ?? 'none';

    let score = 0;
    let verdict = 'WrongAnswer';
    if (!hasWrong && expectedSet.size > 0) {
      if (matched === expectedSet.size) {
        score = maxScore;
        verdict = 'Accepted';
      } else if (matched > 0 && mode === 'proportional') {
        score = maxScore * (matched / expectedSet.size);
        verdict = 'Partial';
      } else if (matched > 0 && mode === 'half_credit') {
        score = maxScore * 0.5;
        verdict = 'Partial';
      }
    }

    return {
      verdict,
      rawScore: score,
      rawMaxScore: maxScore,
      meta: {
        kind: 'multi_choice',
        partial_credit_mode: mode,
        options: cfg.options ?? [],
        student_answer: selectedIds.length > 0 ? { selected_option_ids: selectedIds } : {},
        reference_answer: expectedIds,
        explanation_md: cfg.explanation_md ?? '',
        feedback_revealed: true,
      },
    };
  }

  if (cfg.kind === 'true_false') {
    const selected =
      typeof answer.boolean_answer === 'boolean' ? answer.boolean_answer : undefined;
    const expected = typeof cfg.answer_key === 'boolean' ? cfg.answer_key : undefined;
    const correct = selected !== undefined && expected !== undefined && selected === expected;
    return {
      verdict: correct ? 'Accepted' : 'WrongAnswer',
      rawScore: correct ? maxScore : 0,
      rawMaxScore: maxScore,
      meta: {
        kind: 'true_false',
        student_answer: selected !== undefined ? { boolean_answer: selected } : {},
        reference_answer: expected,
        explanation_md: cfg.explanation_md ?? '',
        feedback_revealed: true,
      },
    };
  }

  // fill_blank
  const blanks = cfg.blanks ?? [];
  const blankAnswers =
    answer.blank_answers && typeof answer.blank_answers === 'object' && !Array.isArray(answer.blank_answers)
      ? (answer.blank_answers as Record<string, string>)
      : {};
  const totalWeight = blanks.reduce(
    (sum, b) => sum + (typeof b.weight === 'number' && b.weight > 0 ? b.weight : 1),
    0,
  );

  let earnedTotal = 0;
  let allCorrect = blanks.length > 0;
  const blankDetails: ObjectiveBlankGradeDetail[] = blanks.map((b) => {
    const w = typeof b.weight === 'number' && b.weight > 0 ? b.weight : 1;
    const blankMax = maxScore * (w / totalWeight);
    const rawStudent = typeof blankAnswers[b.blank_id] === 'string' ? blankAnswers[b.blank_id] : '';
    const trimWs = b.trim_whitespace !== false;
    const normalize = (s: string) => {
      const trimmed = trimWs ? s.trim() : s;
      return b.case_insensitive ? trimmed.toLowerCase() : trimmed;
    };
    const normStudent = normalize(rawStudent);
    const matched =
      rawStudent.length > 0 &&
      b.accepted_answers.some((acc) => acc.length > 0 && normalize(acc) === normStudent);
    const blankScore = matched ? blankMax : 0;
    earnedTotal += blankScore;
    if (!matched) allCorrect = false;
    return {
      blank_id: b.blank_id,
      label: b.label,
      student_answer: rawStudent,
      verdict: matched ? 'Accepted' : 'WrongAnswer',
      score: blankScore,
      max_score: blankMax,
      accepted_answers: b.accepted_answers,
    };
  });

  const verdict = allCorrect ? 'Accepted' : earnedTotal > 0 ? 'Partial' : 'WrongAnswer';
  return {
    verdict,
    rawScore: allCorrect ? maxScore : earnedTotal,
    rawMaxScore: maxScore,
    meta: {
      kind: 'fill_blank',
      blanks: blankDetails,
      student_answer: { blank_answers: blankAnswers },
      explanation_md: cfg.explanation_md ?? '',
      feedback_revealed: true,
    },
  };
}
