import type { TranslationKey } from '../i18n';
import type { SubjectiveRubricItem } from '../types/api';
import { rubricMaximum, scaleLevelScore } from './rubric';
import { validPoints } from './subjectiveAuthoring';

function readMaximum(value: string) {
  if (!/^(?:\d+|\d*\.\d{1,2})$/.test(value)) return null;
  const [whole, fraction = ''] = value.split('.');
  const cents = Number(whole + fraction.padEnd(2, '0'));
  if (!Number.isSafeInteger(cents) || cents === 0 || Math.round(cents / 100 * 100) !== cents) return null;
  return cents / 100;
}

// Read text only in an inert template: never render clipboard markup or load its images.
export function clipboardTable(html: string) {
  const template = document.createElement('template');
  template.innerHTML = html;
  const table = template.content.querySelector('table');
  if (!table) return;
  for (const br of table.querySelectorAll('br')) br.replaceWith('\n');
  return Array.from(table.rows, row => Array.from(row.cells, cell => {
    const text = cell.textContent ?? '';
    return /["\t\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text;
  }).join('\t')).join('\n');
}

// Spreadsheet cells containing tabs, quotes or line breaks are double-quoted.
export function readRubricTable(text: string) {
  const rows = [];
  let total = 0;
  let start = 0;
  while (start < text.length) {
    const offset = start;
    const cells: string[] = [];
    let malformed = false;
    for (;;) {
      let value = '';
      if (text[start] === '"') {
        start++;
        for (;;) {
          const end = text.indexOf('"', start);
          if (end < 0) {
            malformed = true;
            value += text.slice(start);
            start = text.length;
            break;
          }
          value += text.slice(start, end);
          start = end + 1;
          if (text[start] !== '"') break;
          value += '"';
          start++;
        }
        if (start < text.length && text[start] !== '\t' && text[start] !== '\n') malformed = true;
      }
      const tail = start;
      while (start < text.length && text[start] !== '\t' && text[start] !== '\n') start++;
      cells.push(value + text.slice(tail, start));
      if (text[start] !== '\t') break;
      start++;
    }
    const end = start++;
    const label = cells[0].trim();
    const raw = cells[1]?.trim() ?? '';
    const points = readMaximum(raw);
    const next = total + Math.round((points ?? 0) * 100);
    const error: TranslationKey | undefined = malformed ? 'authoring.subjective.tableQuotes'
      : cells.length < 2 || cells.length > 3 ? 'authoring.subjective.tableColumns'
      : !label ? 'authoring.subjective.needName'
      : !points ? 'authoring.subjective.invalidMax'
      : !Number.isSafeInteger(next) || Math.round(next / 100 * 100) !== next ? 'authoring.subjective.totalTooLarge' : undefined;
    rows.push({ label, raw, points, notes: cells[2], error, offset, end });
    if (!error) total = next;
  }
  return { rows, sum: total / 100 };
}

// Reserve a cent for shares below the minimum, then apportion the remaining
// cents by largest remainder. Integer products avoid floating-point tie drift.
function proportionalCents(items: SubjectiveRubricItem[], cents: number) {
  const shares = items.map((item, index) => ({ index, weight: BigInt(Math.round(item.max_points! * 100)), remainder: 0n }));
  let weight = shares.reduce((sum, share) => sum + share.weight, 0n);
  let remaining = BigInt(cents);
  const amounts: number[] = [];
  shares.sort((a, b) => Number(b.weight - a.weight));
  while (shares[shares.length - 1].weight * remaining < weight) {
    const share = shares.pop()!;
    amounts[share.index] = 1;
    weight -= share.weight;
    remaining--;
  }
  let spare = Number(remaining);
  for (const share of shares) {
    const product = share.weight * remaining;
    amounts[share.index] = Number(product / weight);
    spare -= amounts[share.index];
    share.remainder = product % weight;
  }
  if (spare) {
    shares.sort((a, b) => Number(b.remainder - a.remainder) || a.index - b.index);
    for (let i = 0; i < spare; i++) amounts[shares[i].index]++;
  }
  return amounts;
}

export function adjustRubric(items: SubjectiveRubricItem[], value: string, proportional: boolean):
  { error: TranslationKey; rubric?: never } | { rubric: SubjectiveRubricItem[]; error?: never } {
  if (!items.length) return { error: 'authoring.subjective.needItem' };
  const total = readMaximum(value);
  if (!total) return { error: 'authoring.subjective.invalidMax' };
  const cents = Math.round(total * 100);
  if (cents < items.length) return { error: 'authoring.subjective.totalTooSmall' };
  for (const item of items) {
    const max = item.max_points;
    if (proportional && (!max || !validPoints(max))) return { error: 'authoring.subjective.needWeights' };
    if (item.levels?.length && (!max || !validPoints(max) || item.levels.some(level =>
      level.score == null || !validPoints(level.score) || level.score > max))) {
      return { error: 'authoring.subjective.fixScale' };
    }
  }
  const amounts = proportional ? proportionalCents(items, cents) : undefined;
  const share = proportional ? 0 : Math.floor(cents / items.length);
  const extra = proportional ? 0 : cents % items.length;
  const rubric = items.map((item, i) => {
    const max_points = (amounts ? amounts[i] : share + (i < extra ? 1 : 0)) / 100;
    return {
      ...item, max_points,
      levels: item.levels?.map(level => ({ ...level, score: scaleLevelScore(level.score!, item.max_points!, max_points) })),
    };
  });
  if (rubricMaximum(rubric) !== total) return { error: 'authoring.subjective.totalTooLarge' };
  return { rubric };
}
