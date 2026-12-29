import type { SubjectivePublicConfig } from '../types/api';
import { requirementIssue } from './answerFiles';
import { activeAnswerImages } from './safeMarkdown';

// Same Markdown exclusions and Unicode boundaries as answertext on the server.
const markup = /^[ \t]*(?:\[[^\]\n]+\]:[^\n]*|[0-9]+[.)][ \t]+|`{3,}[^\n]*|~{3,}[^\n]*)|(?:!\[[^\]\n]*)?\](?:\((?:[^()\n]|\([^()\n]*\))*\)|\[[^\]\n]*\])|<[^>\n]+>|&(?:[a-z]+|#\d+);|(?:https?:\/\/|ftp:\/\/|www\.|mailto:|data:|blob:|(?:^|\s)\.{0,2}\/)[^\s<>]+/gimu;

function tokens(value: string): string[] {
  const plain = value.replace(markup, ' ');
  return plain.match(/\p{Script=Han}|(?:(?!\p{Script=Han})[\p{L}\p{N}])+/gu) ?? [];
}

function countWords(text: string, template?: string): number {
  if (!text || text === template) return 0;
  const words = tokens(text);
  if (!template || !words.length) return words.length;
  const base = tokens(template);
  const compact = base.join('');
  let pos = 0;
  for (const ch of words.join('')) {
    const index = compact.indexOf(ch, pos);
    if (index < 0) return addedWords(base, words);
    pos = index + ch.length;
  }
  return 0;
}

// Same ordered subsequence and dense-repeat bound as answertext.addedWords.
function addedWords(base: string[], words: string[]): number {
  let start = 0, end = words.length, limit = base.length;
  while (start < end && start < limit && words[start] === base[start]) start++;
  while (start < end && start < limit && words[end - 1] === base[limit - 1]) { end--; limit--; }
  if (start === limit || start === end) return end - start;
  const positions = new Map<string, number[]>();
  for (let i = start; i < limit; i++) {
    const list = positions.get(base[i]);
    if (list) list.push(i);
    else positions.set(base[i], [i]);
  }
  const maxPairs = 250_000;
  let pairs = 0;
  for (let i = start; i < end && pairs <= maxPairs; i++) pairs += positions.get(words[i])?.length ?? 0;
  // Pop the earliest unused occurrence in constant time for dense inputs.
  if (pairs > maxPairs) for (const list of positions.values()) list.reverse();
  const ends: number[] = [];
  for (let i = start; i < end; i++) {
    const list = positions.get(words[i]);
    if (!list) continue;
    for (let j = list.length - 1; j >= 0; j--) {
      const pos = list[j];
      let lo = 0, hi = ends.length;
      while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        if (ends[mid] < pos) lo = mid + 1;
        else hi = mid;
      }
      ends[lo] = pos;
      if (pairs > maxPairs) { list.pop(); break; }
    }
  }
  return end - start - ends.length;
}

export interface AnswerCheck {
  words: number;
  state: 'pending' | 'partial' | 'completed';
  issue: 'answerControl.missingText' | 'answerControl.tooShort' | 'answerControl.tooLong' | ReturnType<typeof requirementIssue>;
  fileIssue?: NonNullable<ReturnType<typeof requirementIssue>>;
}

export function checkSubjectiveAnswer(
  config: Partial<SubjectivePublicConfig> | undefined, text: unknown, hasAttachments = false, images?: unknown,
): AnswerCheck {
  const words = config?.answer_mode === 'file' ? 0 : countWords(typeof text === 'string' ? text : '', config?.answer_template_md);
  const files = hasAttachments && (config?.answer_mode === 'file' || config?.answer_mode === 'mixed');
  const online = words > 0 || (config?.answer_mode !== 'file' && config?.allow_inline_images !== false &&
    typeof text === 'string' && (images instanceof Map ? images.size > 0 : !!activeAnswerImages(text, images)));
  const requirement = config && requirementIssue(config, online, files);
  if (!online && !files) return { words, state: 'pending', issue: requirement ?? 'answerControl.missingText' };
  const bounds = online && config?.min_words != null && words < config.min_words ? 'answerControl.tooShort'
    : online && config?.max_words != null && words > config.max_words ? 'answerControl.tooLong' : null;
  const issue = bounds ?? requirement ?? null;
  return { words, state: issue ? 'partial' : 'completed', issue, fileIssue: bounds && requirement || undefined };
}
