import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectivePublicConfig } from '../../types/api';
import { allowsFiles, effectiveLimits, requirementLabels, type AttachmentLimits } from '../../utils/answerFiles';
import { answerModeLabels } from '../../utils/subjectiveAuthoring';
import { activeTrialImages } from '../../utils/safeMarkdown';
import { attachmentIssue, AttachmentUploaderWidget } from '../widgets/AttachmentUploaderWidget';
import { MarkdownEditorWidget } from '../widgets/MarkdownEditorWidget';
import { PublicRubric } from '../widgets/PublicRubric';
import { SafeMarkdown } from '../widgets/SafeMarkdown';

// The workbench owns the trial, never the serializable problem draft. Absence of
// text follows template edits; an explicit empty string is a student's edit.
export interface TrialAnswer {
  text?: string;
  files?: File[];
  images?: ReadonlyMap<string, File>;
}

interface Props {
  statement: string;
  config: Partial<SubjectivePublicConfig>;
  platform?: AttachmentLimits | null;
  value: TrialAnswer;
  onChange: (next: TrialAnswer) => void;
}

const empty: File[] = [];

export function SubjectiveTrial({ statement, config, platform, value, onChange }: Props) {
  const { t } = useLocale();
  const mode = config.answer_mode;
  const files = allowsFiles(config) ? value.files ?? empty : empty;
  const images = mode !== 'file' && config.allow_inline_images !== false ? value.images : undefined;
  let imageBytes = 0;
  if (images) for (const image of images.values()) imageBytes += image.size;
  // Inline images share the platform byte budget, not the question's file quota.
  const limits = platform && effectiveLimits(config, platform);
  if (platform && limits) limits.total_bytes = Math.min(limits.total_bytes, Math.max(0, platform.total_bytes - imageBytes));
  const accept = config.allowed_extensions?.join(',');
  let total = 0;
  const issues = files.map((file, index) => {
    total += file.size;
    if (limits) return attachmentIssue(file, index + 1, total, limits, accept, t);
  });
  const invalid = files.length > 0 && (!limits || issues.some(Boolean));
  const disabledImages = config.allow_inline_images === false && !!value.images?.size;
  function change(text: string, local = value.images) {
    onChange({ ...value, text, images: activeTrialImages(text, local) });
  }
  return <>
    <small>{t('authoring.subjective.trialHint')}</small>
    <div><button className="btn btn-xs" type="button" disabled={value.text === undefined && !value.files?.length}
      onClick={() => { if (window.confirm(t('authoring.subjective.confirmClearTrial'))) onChange({}); }}>
      {t('authoring.subjective.clearTrial')}
    </button></div>
    <SafeMarkdown content={statement} />
    <PublicRubric config={config} />
    {mode && <strong>{t(answerModeLabels[mode])}</strong>}
    {mode === 'mixed' && <strong>{t(requirementLabels[config.mixed_requirement ?? 'either'])}</strong>}
    {mode === 'file' && <>
      {config.answer_instructions_md && <SafeMarkdown content={config.answer_instructions_md} />}
      <span aria-live="polite">{!files.length ? t('answerFiles.missing') : t(invalid ? 'groupSolving.partial' : 'groupSolving.completed')}</span>
    </>}
    {mode && mode !== 'file' && <MarkdownEditorWidget config={config}
      trial={{ files, invalid: invalid || disabledImages, images, platform, change, edited: value.text !== undefined }}
      value={value.text ?? config.answer_template_md ?? ''}
      onChange={text => change(text)} />}
    {allowsFiles(config) && <AttachmentUploaderWidget rules={config}
      trial={{ files, limits, issues, change: files => onChange({ ...value, files }) }} />}
  </>;
}
