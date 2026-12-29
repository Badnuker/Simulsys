import { useLocale } from '../../contexts/LocaleContext';
import { disclosureLabels, rubricMaximum } from '../../utils/rubric';
import { answerModeLabels, type SubjectiveDraft } from '../../utils/subjectiveAuthoring';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';

interface Props {
  config: SubjectiveDraft;
  visibility: 'public' | 'private';
  issues: SubjectiveIssue[];
}

export function SubjectivePublishSummary({ config, visibility, issues }: Props) {
  const { t } = useLocale();
  const grading = config.manual_grading;
  const maximum = grading?.mode === 'analytic'
    ? rubricMaximum(grading.rubric ?? [])
    : grading?.max_points;
  return (
    <section>
      <ul>
        <li>{t('authoring.fieldVisibility')}: {t(visibility === 'public' ? 'problems.visibilityPublic' : 'problems.visibilityPrivate')}</li>
        {config.answer_mode && <li>{t(answerModeLabels[config.answer_mode])}</li>}
        {config.answer_instructions_md?.trim() && <li>{t('authoring.subjective.instructions')}</li>}
        {config.answer_template_md?.trim() && <li>{t('authoring.subjective.template')}</li>}
        {(config.min_words != null || config.max_words != null) &&
          <li>{t('problems.wordLimit')}: {config.min_words ?? 0} – {config.max_words ?? '∞'}</li>}
        {config.answer_mode === 'mixed' && config.max_attachments != null &&
          <li>{t('problems.attachmentsAllowed')}: {config.max_attachments}</li>}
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
