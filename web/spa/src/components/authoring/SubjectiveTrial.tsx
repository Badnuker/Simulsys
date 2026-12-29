import { useLocale, type LocaleContextValue } from '../../contexts/LocaleContext';
import { useState } from 'react';
import { ConfirmDialog } from '../ui/Dialog';
import type { SubjectivePublicConfig } from '../../types/api';
import { allowsFiles, effectiveLimits, requirementLabels, type AttachmentLimits } from '../../utils/answerFiles';
import { answerModeLabels } from '../../utils/subjectiveAuthoring';
import { activeTrialImages } from '../../utils/safeMarkdown';
import { formatBytes } from '../../utils/format';
import { checkSubjectiveAnswer } from '../../utils/subjectiveAnswer';
import { LocalAttachmentPreview } from '../widgets/AnswerAttachments';
import { AnswerMarkdown } from '../widgets/AnswerMarkdown';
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

export interface ActiveTrialFiles {
  files: File[];
  images?: ReadonlyMap<string, File>;
  imageBytes: number;
}

export interface CheckedTrialFiles {
  files: File[];
  images?: ReadonlyMap<string, File>;
  limits?: AttachmentLimits | null;
  issues: (string | undefined)[];
  overBudget: boolean;
  invalid: boolean;
}

interface Props {
  statement: string;
  config: Partial<SubjectivePublicConfig>;
  platform?: AttachmentLimits | null;
  value: TrialAnswer;
  checkedFiles?: CheckedTrialFiles;
  onChange: (next: TrialAnswer) => void;
}

const empty: File[] = [];

type TrialProps = Pick<Props, 'config' | 'platform' | 'value' | 'checkedFiles'>;

export function activeTrialFiles(config: Partial<SubjectivePublicConfig>, value: TrialAnswer): ActiveTrialFiles {
  const mode = config.answer_mode;
  const files = allowsFiles(config) ? value.files ?? empty : empty;
  const images = mode !== 'file' && config.allow_inline_images !== false ? value.images : undefined;
  let imageBytes = 0;
  if (images) for (const image of images.values()) imageBytes += image.size;
  return { files, images, imageBytes };
}

export function checkTrialFiles({ config, platform, value }: TrialProps, t: LocaleContextValue['t'],
  { files, images, imageBytes } = activeTrialFiles(config, value)): CheckedTrialFiles {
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
  const disabledImages = config.answer_mode !== 'file' && config.allow_inline_images === false && !!value.images?.size;
  const overBudget = !!images?.size && !!platform && imageBytes > platform.total_bytes;
  return { files, images, limits, issues, overBudget, invalid: invalid || disabledImages || overBudget };
}

export function TrialResponse({ config, platform, value, checkedFiles }: TrialProps) {
  const { t } = useLocale();
  const { files, images, issues, invalid, overBudget } = checkedFiles ?? checkTrialFiles({ config, platform, value }, t);
  const text = config.answer_mode === 'file' ? '' : value.text ?? config.answer_template_md ?? '';
  const { state, issue, fileIssue } = checkSubjectiveAnswer(config, text, !!files.length, images);
  return <section className="card card-pad rubric-editor">
    <strong>{t('review.studentAnswerTitle')} · {t(`groupSolving.${invalid ? 'partial' : state}`)}</strong>
    {issue && <small className="subjective-warning">{t(issue)}{fileIssue && ` · ${t(fileIssue)}`}</small>}
    {overBudget && <small className="subjective-error">{t('answerControl.imageLimit')}</small>}
    {text && <AnswerMarkdown text={text} config={config} local={images} />}
    {files.map((file, index) => <div className="subjective-row" key={`${file.name}-${index}`}>
      <span>{file.name} · {formatBytes(file.size)} · {file.type || 'application/octet-stream'}</span>
      <LocalAttachmentPreview file={file} />
      {issues[index] && <small className="subjective-error">{issues[index]}</small>}
    </div>)}
  </section>;
}

export function SubjectiveTrial({ statement, config, platform, value, checkedFiles, onChange }: Props) {
  const [clear, setClear] = useState(false);
  const { t } = useLocale();
  const mode = config.answer_mode;
  const { files, images, limits, issues, invalid, overBudget } = checkedFiles ?? checkTrialFiles({ config, platform, value }, t);
  function change(text: string, local = value.images) {
    onChange({ ...value, text, images: activeTrialImages(text, local) });
  }
  return <>
    <small>{t('authoring.subjective.trialHint')}</small>
    <div><button className="btn btn-xs" type="button" disabled={value.text === undefined && !value.files?.length}
      onClick={() => setClear(true)}>
      {t('authoring.subjective.clearTrial')}
    </button></div>
    <ConfirmDialog open={clear} title={t('authoring.subjective.clearTrial')}
      description={t('authoring.subjective.confirmClearTrial')} confirmLabel={t('authoring.subjective.clearTrial')}
      onClose={() => setClear(false)} onConfirm={() => { setClear(false); onChange({}); }} />
    <SafeMarkdown content={statement} />
    <PublicRubric config={config} />
    {mode && <strong>{t(answerModeLabels[mode])}</strong>}
    {mode === 'mixed' && <strong>{t(requirementLabels[config.mixed_requirement ?? 'either'])}</strong>}
    {mode === 'file' && <>
      {config.answer_instructions_md && <SafeMarkdown content={config.answer_instructions_md} />}
      <span aria-live="polite">{!files.length ? t('answerFiles.missing') : t(invalid ? 'groupSolving.partial' : 'groupSolving.completed')}</span>
    </>}
    {overBudget && <small className="subjective-error">{t('answerControl.imageLimit')}</small>}
    {mode && mode !== 'file' && <MarkdownEditorWidget config={config}
      trial={{ files, invalid, images, platform, change, edited: value.text !== undefined }}
      value={value.text ?? config.answer_template_md ?? ''}
      onChange={text => change(text)} />}
    {allowsFiles(config) && <AttachmentUploaderWidget rules={config}
      trial={{ files, limits, issues, change: files => onChange({ ...value, files }) }} />}
  </>;
}
