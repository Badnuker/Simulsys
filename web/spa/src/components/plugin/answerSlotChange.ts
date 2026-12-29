import type { AnswerAttachment } from '../../types/api';

/**
 * Normalizes a plugin `answer_input` CHANGE payload into host `(content, attachments)` updates.
 * Accepts either `{ content: {...}, attachments?: [...] }` or a direct content object `{ ... }`.
 */
export function applyAnswerSlotChange(
  rawValue: unknown,
  onAnswerChange: (next: Record<string, unknown>) => void,
  onAttachmentsChange?: (next: AnswerAttachment[]) => void,
): void {
  if (!rawValue || typeof rawValue !== 'object' || Array.isArray(rawValue)) {
    return;
  }
  const obj = rawValue as Record<string, unknown>;
  if (
    'content' in obj &&
    obj.content &&
    typeof obj.content === 'object' &&
    !Array.isArray(obj.content)
  ) {
    onAnswerChange(obj.content as Record<string, unknown>);
    if (Array.isArray(obj.attachments)) {
      onAttachmentsChange?.(obj.attachments as AnswerAttachment[]);
    }
    return;
  }
  onAnswerChange(obj);
}
