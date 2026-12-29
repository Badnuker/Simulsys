import { useLocale } from '../../contexts/LocaleContext';
import type { GradeReport } from '../../types/api';
import { SafeMarkdown } from './SafeMarkdown';

export function ReviewFeedback({ report, evaluationId }: { report: GradeReport; evaluationId: string }) {
  const { t } = useLocale();
  return (
    <>
      {report.review_comment && <section>
        <strong>{t('review.commentLabel')}</strong>
        <div style={{ whiteSpace: 'pre-wrap' }}>{report.review_comment}</div>
      </section>}
      {report.reference_answer_md && <section>
        <strong>{t('review.referenceSolutionTitle')}</strong>
        <SafeMarkdown content={report.reference_answer_md} problemImages={`/data/v1/evaluations/${evaluationId}/problem-images`} />
      </section>}
    </>
  );
}
