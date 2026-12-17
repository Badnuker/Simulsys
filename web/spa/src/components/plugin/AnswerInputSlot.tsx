import { useMemo } from 'react';
import type { AttachmentUploadContext } from '../../api/submissions';
import type { AnswerAttachment, PluginUIDescriptor } from '../../types/api';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { AnswerInputRenderer } from '../widgets/AnswerInputRenderer';
import { applyAnswerSlotChange } from './answerSlotChange';
import { PluginSlotFrame } from './PluginSlotFrame';

export interface AnswerInputSlotProps {
  descriptor: PluginUIDescriptor | null;
  publicProblemConfig?: Record<string, unknown>;
  statementMd?: string;
  value: Record<string, unknown>;
  attachments: AnswerAttachment[];
  onChange: (next: Record<string, unknown>) => void;
  onAttachmentsChange: (next: AnswerAttachment[]) => void;
  errors?: SchemaValidationError[];
  readOnly?: boolean;
  uploadContext?: AttachmentUploadContext;
}

/**
 * Renders the sandboxed `answer_input` Plugin UI Slot when declared by the plugin manifest,
 * with deterministic fallback to the built-in `AnswerInputRenderer` on timeout/error/user-switch.
 */
export function AnswerInputSlot({
  descriptor,
  publicProblemConfig,
  statementMd,
  value,
  attachments,
  onChange,
  onAttachmentsChange,
  errors,
  readOnly = false,
  uploadContext,
}: AnswerInputSlotProps) {
  const answerSlotSpec = descriptor?.ui_slots?.answer_input;

  const fallbackRenderer = (
    <AnswerInputRenderer
      uiSchema={descriptor?.ui_schema}
      answerPayloadSchema={descriptor?.answer_payload_schema}
      publicProblemConfig={publicProblemConfig}
      statementMd={statementMd}
      value={value}
      attachments={attachments}
      onChange={onChange}
      onAttachmentsChange={onAttachmentsChange}
      errors={errors}
      readOnly={readOnly}
      uploadContext={uploadContext}
    />
  );

  const slotPayload = useMemo(
    () => ({
      value,
      attachments,
      answer_payload_schema: descriptor?.answer_payload_schema,
      public_problem_config: publicProblemConfig ?? {},
    }),
    [value, attachments, descriptor?.answer_payload_schema, publicProblemConfig],
  );

  if (!descriptor || !answerSlotSpec) {
    return fallbackRenderer;
  }

  return (
    <PluginSlotFrame
      slot="answer_input"
      pluginId={descriptor.plugin_id}
      resolvedVersion={descriptor.resolved_version}
      slotSpec={answerSlotSpec}
      assetsBaseUrl={descriptor.assets_base_url}
      mode={readOnly ? 'readonly' : 'edit'}
      payload={slotPayload}
      uploadContext={uploadContext}
      onChange={(nextVal) => applyAnswerSlotChange(nextVal, onChange, onAttachmentsChange)}
      fallback={fallbackRenderer}
    />
  );
}
