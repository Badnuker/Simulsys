import { useMemo, type ReactNode } from 'react';
import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { GradeReport, ObjectivePublicConfig, SubjectivePublicConfig, SubmissionView } from '../../types/api';
import { activeAnswerImages, problemPictures } from '../../utils/safeMarkdown';
import { extractObjectiveReportMeta, optionLetter } from './ObjectiveGradeCard';
import { SafeMarkdown } from './SafeMarkdown';

interface AnswerProps {
  text: string;
  images?: unknown;
  local?: ReadonlyMap<string, File>;
  config?: Partial<SubjectivePublicConfig>;
  submissionId?: string;
  memberId?: string;
  problemImages?: string;
}

export function AnswerMarkdown({ text, images, config, submissionId, memberId, problemImages, local }: AnswerProps) {
  const { t } = useLocale();
  const template = config?.answer_template_md;
  const allowed = config?.allow_inline_images !== false && config?.answer_mode !== 'file';
  const answer = useMemo(() => {
    const urls: Record<string, string> = {};
    const active = allowed && activeAnswerImages(text, images);
    if (active) {
      for (const [id, digest] of Object.entries(active)) {
        urls[id] = submissionId ? submissionsApi.getArtifactDownloadUrl(submissionId, digest, memberId)
          : `/data/v1/uploads/attachments/${digest}`;
      }
    }
    return { urls, local: allowed ? local : undefined, template: problemPictures(template ?? ''), blocked: t('answerControl.imageBlocked') };
  }, [allowed, images, text, submissionId, memberId, template, t, local]);
  return <SafeMarkdown content={text} problemImages={problemImages} answer={answer} />;
}

interface SubmittedAnswerProps {
  submission: SubmissionView;
  report?: GradeReport | null;
  config?: Partial<SubjectivePublicConfig> & ObjectivePublicConfig;
  memberId?: string;
  memberTitle?: string;
  problemImages?: string;
  objectiveOnly?: boolean;
}

export function SubmittedAnswer({ submission, report, config, memberId, memberTitle, problemImages, objectiveOnly }: SubmittedAnswerProps) {
  const { t } = useLocale();
  const answers = submission.answer_payload?.content;
  const content = memberId ? answers?.[memberId] : answers;
  if (!content || typeof content !== 'object' || report?.self_check || extractObjectiveReportMeta(report?.metrics)) return null;

  // The public revision supplies labels in the student's order, never grading data.
  // If the revision has been archived, the submitted IDs still identify the answer.
  let body: ReactNode;
  if ('boolean_answer' in content && typeof content.boolean_answer === 'boolean') {
    body = <div>{t(content.boolean_answer ? 'widgets.trueOption' : 'widgets.falseOption')}</div>;
  } else if ('selected_option_id' in content || 'selected_option_ids' in content) {
    const selected = 'selected_option_id' in content ? [content.selected_option_id] : content.selected_option_ids;
    if (!Array.isArray(selected) || !selected.every(id => typeof id === 'string')) return null;
    body = config?.options?.length ? config.options.map((option, index) => selected.includes(option.option_id) && (
      <div key={option.option_id} style={{ display: 'flex', gap: '10px', alignItems: 'baseline' }}>
        <span className="badge mono">{optionLetter(index)}</span>
        <SafeMarkdown content={option.content_md} problemImages={problemImages} />
      </div>
    )) : <div>{selected.join(', ')}</div>;
  } else if ('blank_answers' in content && content.blank_answers && typeof content.blank_answers === 'object' && !Array.isArray(content.blank_answers)) {
    const values = content.blank_answers as Record<string, unknown>;
    const blanks = config?.blanks ?? Object.keys(values).map(blank_id => ({ blank_id, label: blank_id }));
    body = blanks.map(({ blank_id, label }, index) => {
      const value = values[blank_id];
      return <div key={blank_id}>
        <strong>{label?.trim() || `${t('widgets.blankLabelPrefix')} ${index + 1}`}</strong>{' '}
        <span style={{ whiteSpace: 'pre-wrap' }}>{typeof value === 'string' && value ? value : t('report.objectiveNoAnswer')}</span>
      </div>;
    });
  } else if (objectiveOnly) return null;
  else if ('source_code' in content && typeof content.source_code === 'string') {
    body = <pre className="mono" style={{ overflowX: 'auto' }}><code>{content.source_code}</code></pre>;
  } else if ('text' in content && typeof content.text === 'string' && content.text) {
    const images = 'inline_images' in content ? content.inline_images : undefined;
    body = <>
      {submission.file_download_restricted && !!images && <p>{t('attachmentViewer.restricted')}</p>}
      <AnswerMarkdown text={content.text} images={submission.file_download_restricted ? undefined : images}
        memberId={memberId} config={config} submissionId={submission.id} problemImages={problemImages} />
    </>;
  } else return null;

  const title = memberTitle ? `${memberTitle} · ${t('selfCheck.answer')}` : t('selfCheck.answer');
  return <section className="card card-pad" aria-label={title} style={{ overflowWrap: 'anywhere' }}>
    <strong>{title}</strong>
    {body}
  </section>;
}
