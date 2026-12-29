import { useMemo } from 'react';
import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectivePublicConfig, SubmissionView } from '../../types/api';
import { activeAnswerImages, problemPictures } from '../../utils/safeMarkdown';
import { SafeMarkdown } from './SafeMarkdown';

interface AnswerProps {
  text: string;
  images?: unknown;
  local?: ReadonlyMap<string, File>;
  config?: Partial<SubjectivePublicConfig>;
  submissionId?: string;
  problemImages?: string;
}

export function AnswerMarkdown({ text, images, config, submissionId, problemImages, local }: AnswerProps) {
  const { t } = useLocale();
  const template = config?.answer_template_md;
  const allowed = config?.allow_inline_images !== false && config?.answer_mode !== 'file';
  const answer = useMemo(() => {
    const urls: Record<string, string> = {};
    const active = allowed && activeAnswerImages(text, images);
    if (active) {
      for (const [id, digest] of Object.entries(active)) {
        urls[id] = submissionId ? submissionsApi.getArtifactDownloadUrl(submissionId, digest)
          : `/data/v1/uploads/attachments/${digest}`;
      }
    }
    return { urls, local: allowed ? local : undefined, template: problemPictures(template ?? ''), blocked: t('answerControl.imageBlocked') };
  }, [allowed, images, text, submissionId, template, t, local]);
  return <SafeMarkdown content={text} problemImages={problemImages} answer={answer} />;
}

export function SubmittedAnswer({ submission, config, problemImages }: Pick<AnswerProps, 'config' | 'problemImages'> & { submission?: SubmissionView }) {
  const { t } = useLocale();
  const content = submission?.answer_payload?.content;
  if (!submission || !content?.inline_images || typeof content.text !== 'string') return null;
  return <section className="card card-pad" aria-label={t('selfCheck.answer')}>
    <strong>{t('selfCheck.answer')}</strong>
    {submission.file_download_restricted ? <p>{t('attachmentViewer.restricted')}</p> :
      <AnswerMarkdown text={content.text} images={content.inline_images} config={config} submissionId={submission.id} problemImages={problemImages} />}
  </section>;
}
