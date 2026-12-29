import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { GradeReport, SubmissionView } from '../../types/api';
import { formatBytes } from '../../utils/format';
import { SafeMarkdown } from './SafeMarkdown';
import { PublicRubric } from './PublicRubric';

export function SelfCheckComparison({ submission, report, evaluationId, memberId }: {
  submission: SubmissionView;
  report: GradeReport;
  evaluationId: string;
  memberId?: string;
}) {
  const { t } = useLocale();
  const paper = report.self_check;
  if (!paper) return null;
  const images = `/data/v1/evaluations/${evaluationId}/problem-images`;
  const instructions = paper.public_problem_config.answer_instructions_md;
  const answer = submission.answer_payload;
  const content = memberId ? answer?.content[memberId] : answer?.content;
  const text = content && typeof content === 'object' && 'text' in content ? content.text : undefined;
  const ownLabel = t('selfCheck.answer');
  const referenceLabel = t('review.referenceSolutionTitle');
  return (
    <>
      <details className="card card-pad">
        <summary>{t('selfCheck.question')}</summary>
        <SafeMarkdown content={paper.statement_md} problemImages={images} />
        {typeof instructions === 'string' && <SafeMarkdown content={instructions} problemImages={images} />}
        <PublicRubric config={paper.public_problem_config} />
      </details>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 340px), 1fr))', gap: '16px', overflowWrap: 'anywhere' }}>
        <section aria-label={ownLabel} className="card card-pad">
          <strong>{ownLabel}</strong>
          {typeof text === 'string' ? <SafeMarkdown content={text} /> : memberId && <p>{t('groupReport.memberUnanswered')}</p>}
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
            ? <SafeMarkdown content={report.reference_answer_md} problemImages={images} />
            : <p>{t(paper.reference_status === 'missing' ? 'selfCheck.missing' : 'selfCheck.withheld')}</p>}
        </section>
      </div>
    </>
  );
}
