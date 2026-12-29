import { useId, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectiveRubricItem } from '../../types/api';
import { adjustRubric } from '../../utils/bulkRubric';
import { rubricMaximum } from '../../utils/rubric';

interface Props {
  items: SubjectiveRubricItem[];
  onApply: (items: SubjectiveRubricItem[]) => void;
}

export function AdjustRubric({ items, onApply }: Props) {
  const { t } = useLocale();
  const group = useId();
  const [total, setTotal] = useState<string>();
  const [proportional, setProportional] = useState(false);
  if (total === undefined) return <button type="button" className="btn btn-sm" onClick={() => setTotal(String(rubricMaximum(items)))}>
    {t('authoring.subjective.moreActions')}
  </button>;

  const { error, rubric } = adjustRubric(items, total, proportional);
  return <section className="card card-pad rubric-editor" aria-label={t('authoring.subjective.adjustPreview')}>
    <strong>{t('authoring.subjective.adjustPreview')}</strong>
    <small>{t('authoring.subjective.adjustHint')}</small>
    <div className="subjective-row">
      <label className="rubric-points">{t('authoring.subjective.newTotal')}
        <input className="input" autoFocus type="number" min="0.01" step="0.01" value={total}
          onChange={event => setTotal(event.target.value)} />
      </label>
      <label><input type="radio" name={group} checked={!proportional} onChange={() => setProportional(false)} />
        {t('authoring.subjective.equally')}</label>
      <label><input type="radio" name={group} checked={proportional} onChange={() => setProportional(true)} />
        {t('authoring.subjective.proportionally')}</label>
    </div>
    {error && <small role="alert" className="subjective-error">{t(error)}</small>}
    {rubric?.map((item, i) => <div key={item.id}>
      <strong>{i + 1}. {item.label}: {items[i].max_points ?? '—'} → {item.max_points}</strong>
      {item.levels?.map((level, row) => <div key={level.id}>{level.label}: {items[i].levels![row].score} → {level.score}</div>)}
    </div>)}
    <div className="subjective-row">
      <button type="button" className="btn btn-sm" disabled={!rubric} onClick={() => {
        if (rubric) onApply(rubric);
        setTotal(undefined);
      }}>{t('authoring.subjective.applyChanges')}</button>
      <button type="button" className="btn btn-sm" onClick={() => setTotal(undefined)}>{t('common.cancel')}</button>
    </div>
  </section>;
}
