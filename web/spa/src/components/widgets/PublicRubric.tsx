import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectivePublicConfig } from '../../types/api';

export function PublicRubric({ config }: { config?: Partial<SubjectivePublicConfig> }) {
  const { t } = useLocale();
  const items = config?.manual_grading?.rubric;
  if (!items?.length) return null;
  return (
    <section>
      <strong>{t('report.scoreItemsTitle')}</strong>
      <ol>{items.map((item, index) => (
        <li key={index}>{item.label}{item.max_points != null && <> · {item.max_points} {t('problems.pointsUnit')}</>}</li>
      ))}</ol>
    </section>
  );
}
