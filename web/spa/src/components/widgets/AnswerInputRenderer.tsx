import { useState, type ReactNode } from 'react';
import { activeAnswerImages } from '../../utils/safeMarkdown';
import type { AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type {
  AnswerAttachment,
  SubjectivePublicConfig,
  UISchema,
} from '../../types/api';
import { requirementLabels } from '../../utils/answerFiles';
import { isSubjectivePlugin } from '../../utils/pluginPresentation';
import { resolvePathValue } from '../../utils/format';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { AttachmentUploaderWidget } from './AttachmentUploaderWidget';
import { CodeEditorWidget } from './CodeEditorWidget';
import { hasInlineFillBlanks } from './FillBlankInlineStem';
import { FormWidget } from './FormWidget';
import { MarkdownEditorWidget } from './MarkdownEditorWidget';
import { PublicRubric } from './PublicRubric';
import { SafeMarkdown } from './SafeMarkdown';

export interface AnswerInputRendererProps {
  pluginId?: string;
  uiSchema?: UISchema;
  answerPayloadSchema?: Record<string, unknown>;
  publicProblemConfig?: Record<string, unknown>;
  statementMd?: string;
  showStatement?: boolean;
  embedded?: boolean;
  preview?: boolean;
  value: Record<string, unknown>;
  attachments: AnswerAttachment[];
  onChange: (next: Record<string, unknown>) => void;
  onAttachmentsChange?: (next: AnswerAttachment[]) => void;
  onClear?: () => void;
  errors?: SchemaValidationError[];
  readOnly?: boolean;
  uploadContext?: AttachmentUploadContext;
}

export function extractAllowedLanguages(
  uiSchema?: UISchema,
  publicProblemConfig?: Record<string, unknown>,
): string[] {
  const fromPath = uiSchema?.answer_input?.allowed_languages_from;
  if (typeof fromPath === 'string' && fromPath.trim()) {
    const trimmed = fromPath.replace(/^public_problem_config\./, '');
    const resolved = resolvePathValue(publicProblemConfig, trimmed);
    if (Array.isArray(resolved)) {
      return resolved.filter((x): x is string => typeof x === 'string' && x.trim().length > 0);
    }
  }
  const direct = publicProblemConfig?.allowed_languages;
  if (Array.isArray(direct)) {
    return direct.filter((x): x is string => typeof x === 'string' && x.trim().length > 0);
  }
  return [];
}

/** Shared host chrome for native inputs, sandbox slots and the single-question workbench. */
export function AnswerSurface({
  statementMd,
  onClear,
  children,
}: {
  statementMd?: string;
  onClear?: () => void;
  children: ReactNode;
}) {
  const { t } = useLocale();
  return (
    <div className="answer-surface" style={{ display: 'flex', flexDirection: 'column', gap: '14px', minWidth: 0 }}>
      {statementMd?.trim() && <SafeMarkdown statement content={statementMd} />}
      {children}
      {onClear && (
        <button
          type="button"
          className="btn btn-xs"
          style={{ alignSelf: 'flex-end' }}
          data-testid="clear-answer"
          onClick={onClear}
        >
          {t('answerControl.clear')}
        </button>
      )}
    </div>
  );
}

/**
 * Declaratively renders the built-in answer widget specified by `manifest.ui_schema.answer_input`.
 * Also used when a sandboxed answer slot times out or fails.
 */
export function AnswerInputRenderer({
  pluginId,
  uiSchema,
  answerPayloadSchema,
  publicProblemConfig,
  statementMd,
  showStatement = false,
  embedded = false,
  preview = false,
  value,
  attachments,
  onChange,
  onAttachmentsChange,
  onClear,
  errors,
  readOnly = false,
  uploadContext,
}: AnswerInputRendererProps) {
  const { t } = useLocale();
  const inputSpec = uiSchema?.answer_input;
  const widget = inputSpec?.widget || 'form';

  const subjectiveConfig = isSubjectivePlugin(pluginId) ? publicProblemConfig as SubjectivePublicConfig | undefined : undefined;
  const [uploading, setUploading] = useState<'inline' | 'attachment'>();
  const inlineImages = value.inline_images as Record<string, string> | undefined;
  function upload(kind: 'inline' | 'attachment') {
    return uploadContext && {
      ...uploadContext,
      inlineImages,
      onUploading: (busy: boolean) => {
        setUploading(busy ? kind : undefined);
        uploadContext.onUploading?.(busy);
      },
    };
  }
  const showAttachments =
    inputSpec?.attachments_widget === 'attachment_uploader' &&
    subjectiveConfig?.answer_mode !== 'online';

  const inline = showStatement && widget === 'form' &&
    (inputSpec?.layout === 'objective_item' || inputSpec?.layout === 'item_cards') &&
    hasInlineFillBlanks(publicProblemConfig, statementMd);

  let control: ReactNode;
  if (widget === 'code_editor') {
    const langField = inputSpec?.language_field || 'language';
    const codeField = inputSpec?.code_field || 'source_code';
    const allowedLanguages = extractAllowedLanguages(uiSchema, publicProblemConfig);
    const currentLang =
      typeof value[langField] === 'string' && value[langField]
        ? (value[langField] as string)
        : allowedLanguages[0] || '';
    const currentCode = typeof value[codeField] === 'string' ? (value[codeField] as string) : '';

    control = (
      <CodeEditorWidget
        language={currentLang}
        code={currentCode}
        allowedLanguages={allowedLanguages}
        languageField={langField}
        codeField={codeField}
        errors={errors}
        readOnly={readOnly}
        onLanguageChange={(nextLang) => onChange({ ...value, [langField]: nextLang })}
        onCodeChange={(nextCode) =>
          onChange({ ...value, [langField]: currentLang, [codeField]: nextCode })
        }
      />
    );
  } else if (widget === 'markdown_editor' && subjectiveConfig?.answer_mode === 'file') {
    control = subjectiveConfig.answer_instructions_md && <SafeMarkdown content={subjectiveConfig.answer_instructions_md} />;
  } else if (widget === 'markdown_editor') {
    control = (
      <MarkdownEditorWidget
        value={typeof value.text === 'string' ? value.text : ''}
        fieldName="text"
        config={subjectiveConfig}
        attachments={attachments}
        images={inlineImages}
        uploadContext={!preview && uploading !== 'attachment' ? upload('inline') : undefined}
        errors={errors}
        readOnly={readOnly}
        onChange={(text, receipts = inlineImages) => {
          const next = { ...value, text, inline_images: activeAnswerImages(text, receipts) };
          if (!next.inline_images) delete next.inline_images;
          onChange(next);
        }}
      />
    );
  } else {
    control = (
      <FormWidget
        schema={answerPayloadSchema}
        publicConfig={publicProblemConfig}
        statementMd={statementMd}
        layout={inputSpec?.layout}
        embedded={embedded}
        value={value}
        onChange={onChange}
        errors={errors}
        readOnly={readOnly}
      />
    );
  }

  return (
    <AnswerSurface
      statementMd={showStatement && !inline ? statementMd : undefined}
      onClear={readOnly || embedded ? undefined : onClear}
    >
      {widget === 'markdown_editor' && <PublicRubric config={subjectiveConfig} />}
      {showAttachments && subjectiveConfig?.answer_mode === 'mixed' &&
        <strong>{t(requirementLabels[subjectiveConfig.mixed_requirement ?? 'either'])}</strong>}
      {control}
      {showAttachments && (
        <AttachmentUploaderWidget
          attachments={attachments}
          validationError={errors?.find(error => error.field === 'attachments')}
          onChange={onAttachmentsChange}
          uploadContext={upload('attachment')}
          rules={subjectiveConfig?.answer_mode ? subjectiveConfig : undefined}
          readOnly={readOnly || uploading === 'inline'}
          preview={preview}
        />
      )}
    </AnswerSurface>
  );
}
