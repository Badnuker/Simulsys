import { useMemo, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { PluginUIDescriptor } from '../../types/api';
import { AnswerInputRenderer, AnswerSurface, type AnswerInputRendererProps } from '../widgets/AnswerInputRenderer';
import { applyAnswerSlotChange } from './answerSlotChange';
import { PluginSlotFrame } from './PluginSlotFrame';

export interface AnswerInputSlotProps extends Omit<AnswerInputRendererProps, 'pluginId' | 'uiSchema' | 'answerPayloadSchema'> {
  descriptor: PluginUIDescriptor | null;
  /** Advance on an external reset, even if the host answer was already empty. */
  resetKey?: number;
}

/**
 * Renders the sandboxed `answer_input` Plugin UI Slot when declared by the plugin manifest,
 * with deterministic fallback to the built-in `AnswerInputRenderer` on timeout/error/user-switch.
 */
export function AnswerInputSlot({
  descriptor,
  resetKey = 0,
  publicProblemConfig,
  statementMd,
  showStatement = false,
  embedded = false,
  preview = false,
  onClear,
  value,
  attachments,
  onChange,
  onAttachmentsChange,
  errors,
  readOnly = false,
  uploadContext,
}: AnswerInputSlotProps) {
  const { t } = useLocale();
  const answerSlotSpec = descriptor?.ui_slots?.answer_input;
  const [clearCount, setClearCount] = useState(0);

  const fallbackRenderer = (
    <AnswerInputRenderer
      pluginId={descriptor?.plugin_id}
      uiSchema={descriptor?.ui_schema}
      answerPayloadSchema={descriptor?.answer_payload_schema}
      publicProblemConfig={publicProblemConfig}
      statementMd={answerSlotSpec && showStatement ? undefined : statementMd}
      showStatement={showStatement && !answerSlotSpec}
      onClear={answerSlotSpec ? undefined : onClear}
      embedded={embedded}
      preview={preview}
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

  const uploadDisabledReason = preview
    ? t('answerControl.previewUploadsDisabled')
    : !onAttachmentsChange ? t('answerControl.uploadsDisabled') : undefined;

  return (
    <AnswerSurface
      statementMd={showStatement ? statementMd : undefined}
      onClear={readOnly || embedded || !onClear ? undefined : () => {
        setClearCount((n) => n + 1);
        onClear();
      }}
    >
      <PluginSlotFrame
        slot="answer_input"
        resetKey={`${resetKey}:${clearCount}`}
        pluginId={descriptor.plugin_id}
        resolvedVersion={descriptor.resolved_version}
        slotSpec={answerSlotSpec}
        assetsBaseUrl={descriptor.assets_base_url}
        mode={readOnly ? 'readonly' : 'edit'}
        payload={slotPayload}
        uploadContext={uploadContext}
        uploadDisabledReason={uploadDisabledReason}
        onChange={readOnly ? undefined : (nextVal) =>
          applyAnswerSlotChange(nextVal, onChange, preview ? undefined : onAttachmentsChange)
        }
        fallback={fallbackRenderer}
      />
    </AnswerSurface>
  );
}
