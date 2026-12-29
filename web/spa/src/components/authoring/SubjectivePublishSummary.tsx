import { useLocale } from '../../contexts/LocaleContext';
import { disclosureLabels, rubricMaximum } from '../../utils/rubric';
import type { SubjectiveDraft } from '../../utils/subjectiveAuthoring';
import type { AttachmentLimits } from '../../utils/answerFiles';
import { AnswerFileSummary } from './AnswerFileSettings';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';

interface Props {
  config: SubjectiveDraft;
  platform?: AttachmentLimits | null;
  visibility: 'public' | 'private';
  issues: SubjectiveIssue[];
}

export function AnswerRules({ config, platform }: Pick<Props, 'config' | 'platform'>) {
  const { t } = useLocale();
  return <>
    <li><AnswerFileSummary config={config} platform={platform} /></li>
    {config.answer_instructions_md?.trim() && <li>{t('authoring.subjective.instructions')}</li>}
    {config.answer_mode !== 'file' && config.answer_template_md?.trim() && <li>{t('authoring.subjective.template')}</li>}
    {config.answer_mode !== 'file' && <li>{t(config.allow_inline_images === false ? 'answerControl.disabledImages' : 'answerControl.allowImages')}</li>}
    {config.answer_mode !== 'file' && (config.min_words != null || config.max_words != null) &&
      <li>{t('problems.wordLimit')}: {config.min_words ?? 0} – {config.max_words ?? '∞'}</li>}
  </>;
}

export function SubjectivePublishSummary({ config, visibility, issues, platform }: Props) {
  const { t } = useLocale();
  const grading = config.manual_grading;
  const maximum = grading?.mode === 'analytic'
    ? rubricMaximum(grading.rubric ?? [])
    : grading?.max_points;
  return (
    <section>
      <ul>
        <li>{t('authoring.fieldVisibility')}: {t(visibility === 'public' ? 'problems.visibilityPublic' : 'problems.visibilityPrivate')}</li>
        <AnswerRules config={config} platform={platform} />
        <li>{t(grading?.mode === 'analytic' ? 'authoring.subjective.analytic' : 'authoring.subjective.holistic')} · {maximum} {t('problems.pointsUnit')}</li>
        {grading?.mode === 'analytic' && <li>{t('authoring.subjective.visibility')}: {t(disclosureLabels[grading.rubric_visibility ?? 'hidden'])}</li>}
        <li>{t(grading?.reference_answer_md?.trim() ? 'authoring.subjective.hasReference' : 'authoring.subjective.noReference')}</li>
        <li>{t(config.show_reference_in_practice ? 'selfCheck.open' : 'authoring.subjective.practiceClosed')}</li>
      </ul>
      <p>{t('authoring.subjective.disclosure')}</p>
      {issues.filter(issue => issue.warning).map(issue => (
        <div className="alert alert-warn" key={issue.field}>{t(issue.message)}</div>
      ))}
    </section>
  );
}
