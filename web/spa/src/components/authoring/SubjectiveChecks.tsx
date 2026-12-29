import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';

export function SubjectiveChecks({ issues, onLocate }: {
  issues: SubjectiveIssue[];
  onLocate: (issue: SubjectiveIssue) => void;
}) {
  const { t } = useLocale();
  if (!issues.length) return null;
  return (
    <section className="subjective-checks" aria-label={t('authoring.subjective.checks')}>
      <strong>{t('authoring.subjective.checks')}</strong>
      {issues.map(issue => (
        <button type="button" className={`btn btn-xs ${issue.warning ? 'alert-warn' : 'alert-err'}`}
          key={`${issue.field}:${issue.message}`} onClick={() => onLocate(issue)}>
          {issue.warning && `${t('authoring.subjective.warning')}: `}
          {issue.label && <>{t(issue.label)}{issue.itemNumber && ` ${issue.itemNumber}`}: </>}{t(issue.message)}
        </button>
      ))}
    </section>
  );
}
