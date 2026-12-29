import type { ObjectiveKind, ObjectivePublicConfig } from '../types/api';

const VALID_OBJECTIVE_KINDS = new Set<ObjectiveKind>([
  'single_choice',
  'multi_choice',
  'true_false',
  'fill_blank',
]);

export function isObjectivePublicConfig(
  cfg: Record<string, unknown> | undefined | null,
): cfg is Record<string, unknown> & ObjectivePublicConfig & { kind: ObjectiveKind } {
  if (!cfg || typeof cfg !== 'object') return false;
  return typeof cfg.kind === 'string' && VALID_OBJECTIVE_KINDS.has(cfg.kind as ObjectiveKind);
}

export interface ObjectiveProgressSlot {
  id: string;
  label: string;
  filled: boolean;
}

export interface ObjectiveAnswerProgress {
  answered: number;
  total: number;
  slots: ObjectiveProgressSlot[];
}

export function computeObjectiveAnswerProgress(
  cfg: Record<string, unknown> | undefined | null,
  content: Record<string, unknown> | undefined | null,
): ObjectiveAnswerProgress {
  if (!isObjectivePublicConfig(cfg)) {
    return { answered: 0, total: 0, slots: [] };
  }
  const ans = content ?? {};

  if (cfg.kind === 'fill_blank') {
    const blanks = Array.isArray(cfg.blanks) ? cfg.blanks : [];
    const blankAnswers =
      ans.blank_answers && typeof ans.blank_answers === 'object' && !Array.isArray(ans.blank_answers)
        ? (ans.blank_answers as Record<string, unknown>)
        : {};
    const slots = blanks.map((b, idx) => {
      const raw = blankAnswers[b.blank_id];
      const filled = typeof raw === 'string' && raw.trim().length > 0;
      return {
        id: b.blank_id,
        label: b.label?.trim() || `#${idx + 1}`,
        filled,
      };
    });
    return {
      answered: slots.filter((s) => s.filled).length,
      total: slots.length,
      slots,
    };
  }

  let filled = false;
  if (cfg.kind === 'single_choice') {
    filled = typeof ans.selected_option_id === 'string' && ans.selected_option_id.trim().length > 0;
  } else if (cfg.kind === 'multi_choice') {
    filled = Array.isArray(ans.selected_option_ids) && ans.selected_option_ids.length > 0;
  } else if (cfg.kind === 'true_false') {
    filled = typeof ans.boolean_answer === 'boolean';
  }

  return {
    answered: filled ? 1 : 0,
    total: 1,
    slots: [{ id: 'answer', label: 'Q1', filled }],
  };
}

export function hasNonEmptyAnswerContent(content: Record<string, unknown> | undefined | null): boolean {
  if (!content || typeof content !== 'object') return false;
  if (typeof content.selected_option_id === 'string' && content.selected_option_id.trim().length > 0) {
    return true;
  }
  if (Array.isArray(content.selected_option_ids) && content.selected_option_ids.length > 0) {
    return true;
  }
  if (typeof content.boolean_answer === 'boolean') {
    return true;
  }
  if (content.blank_answers && typeof content.blank_answers === 'object') {
    const vals = Object.values(content.blank_answers as Record<string, unknown>);
    if (vals.some((v) => typeof v === 'string' && v.trim().length > 0)) {
      return true;
    }
  }
  return false;
}

