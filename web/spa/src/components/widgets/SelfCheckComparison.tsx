import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { GradeReport, SubmissionView } from '../../types/api';
import { formatBytes } from '../../utils/format';
import { SafeMarkdown } from './SafeMarkdown';
import { PublicRubric } from './PublicRubric';

export function SelfCheckComparison({ submission, report }: { submission: SubmissionView; report: GradeReport }) {
  const { t } = useLocale();
  const paper = report.self_check;
  if (!paper) return null;
  const answer = submission.answer_payload;
  const text = answer?.content.text;
  const ownLabel = t('selfCheck.answer');
  const referenceLabel = t('review.referenceSolutionTitle');
  return (
    <>
      <details className="card card-pad">
        <summary>{t('selfCheck.question')}</summary>
        <SafeMarkdown content={paper.statement_md} />
        <PublicRubric config={paper.public_problem_config} />
      </details>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 340px), 1fr))', gap: '16px', overflowWrap: 'anywhere' }}>
        <section aria-label={ownLabel} className="card card-pad">
          <strong>{ownLabel}</strong>
          {typeof text === 'string' && <SafeMarkdown content={text} />}
          {!!answer?.attachments?.length && (
            <ul>
              {answer.attachments.map((file, index) => (
                <li key={`${index}:${file.sha256}`}>
                  <a href={submissionsApi.getArtifactDownloadUrl(submission.id, file.sha256)} download={file.name}>{file.name}</a>
                  {' '}({formatBytes(file.size_bytes)})
                </li>
              ))}
            </ul>
          )}
        </section>
        <section aria-label={referenceLabel} className="card card-pad">
          <strong>{referenceLabel}</strong>
          {report.reference_answer_md
            ? <SafeMarkdown content={report.reference_answer_md} />
            : <p>{t(paper.reference_status === 'missing' ? 'selfCheck.missing' : 'selfCheck.withheld')}</p>}
        </section>
      </div>
    </>
  );
}
