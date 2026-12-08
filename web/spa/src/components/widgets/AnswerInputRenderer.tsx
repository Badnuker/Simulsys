import type { AttachmentUploadContext } from '../../api/submissions';
import type {
  AnswerAttachment,
  ShortAnswerPublicConfig,
  UISchema,
} from '../../types/api';
import { resolvePathValue } from '../../utils/format';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { AttachmentUploaderWidget } from './AttachmentUploaderWidget';
import { CodeEditorWidget } from './CodeEditorWidget';
import { FormWidget } from './FormWidget';
import { MarkdownEditorWidget } from './MarkdownEditorWidget';

export interface AnswerInputRendererProps {
  uiSchema?: UISchema;
  answerPayloadSchema?: Record<string, unknown>;
  publicProblemConfig?: Record<string, unknown>;
  value: Record<string, unknown>;
  attachments: AnswerAttachment[];
  onChange: (next: Record<string, unknown>) => void;
  onAttachmentsChange: (next: AnswerAttachment[]) => void;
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

/**
 * Declaratively renders the built-in answer widget specified by `manifest.ui_schema.answer_input`.
 * Designed cleanly so Ticket 06 can wrap or swap in sandboxed `Plugin UI Slot` (`answer_input`)
 * and fall back to this component deterministically on timeout/error.
 */
export function AnswerInputRenderer({
  uiSchema,
  answerPayloadSchema,
  publicProblemConfig,
  value,
  attachments,
  onChange,
  onAttachmentsChange,
  errors,
  readOnly = false,
  uploadContext,
}: AnswerInputRendererProps) {
  const inputSpec = uiSchema?.answer_input;
  const widget = inputSpec?.widget || 'form';

  const shortCfg = publicProblemConfig as ShortAnswerPublicConfig | undefined;
  const showAttachments =
    inputSpec?.attachments_widget === 'attachment_uploader' &&
    shortCfg?.allow_attachments !== false;

  if (widget === 'code_editor') {
    const langField = inputSpec?.language_field || 'language';
    const codeField = inputSpec?.code_field || 'source_code';
    const allowedLanguages = extractAllowedLanguages(uiSchema, publicProblemConfig);
    const currentLang =
      typeof value[langField] === 'string' && value[langField]
        ? (value[langField] as string)
        : allowedLanguages[0] || '';
    const currentCode = typeof value[codeField] === 'string' ? (value[codeField] as string) : '';

    return (
      <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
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
        {showAttachments && (
          <AttachmentUploaderWidget
            attachments={attachments}
            onChange={onAttachmentsChange}
            uploadContext={uploadContext}
            maxAttachments={shortCfg?.max_attachments ?? 5}
            readOnly={readOnly}
          />
        )}
      </div>
    );
  }

  if (widget === 'markdown_editor') {
    const textVal = typeof value.text === 'string' ? value.text : '';
    return (
      <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
        <MarkdownEditorWidget
          value={textVal}
          fieldName="text"
          minWords={shortCfg?.min_words}
          maxWords={shortCfg?.max_words}
          errors={errors}
          readOnly={readOnly}
          onChange={(nextText) => onChange({ ...value, text: nextText })}
        />
        {showAttachments && (
          <AttachmentUploaderWidget
            attachments={attachments}
            onChange={onAttachmentsChange}
            uploadContext={uploadContext}
            maxAttachments={shortCfg?.max_attachments ?? 5}
            readOnly={readOnly}
          />
        )}
      </div>
    );
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
      <FormWidget
        schema={answerPayloadSchema}
        publicConfig={publicProblemConfig}
        layout={inputSpec?.layout}
        value={value}
        onChange={onChange}
        errors={errors}
        readOnly={readOnly}
      />
      {showAttachments && (
        <AttachmentUploaderWidget
          attachments={attachments}
          onChange={onAttachmentsChange}
          uploadContext={uploadContext}
          maxAttachments={shortCfg?.max_attachments ?? 5}
          readOnly={readOnly}
        />
      )}
    </div>
  );
}
