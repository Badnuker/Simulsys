import { useState } from 'react';
import { RubricAction } from './RubricAction';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectiveRubricItem } from '../../types/api';
import { copyLevel, orderedLevels, scaleLevelScore } from '../../utils/rubric';
import { validPoints } from '../../utils/subjectiveAuthoring';

interface Props {
  source: SubjectiveRubricItem;
  items: SubjectiveRubricItem[];
  invalid: boolean;
  onApply: (items: SubjectiveRubricItem[]) => void;
}

export function CopyScoringLevels({ source, items, invalid, onApply }: Props) {
  const { t } = useLocale();
  const [selected, setSelected] = useState<Set<string>>();
  const toggle = <button type="button" className="btn btn-xs" aria-expanded={!!selected}
    onClick={() => setSelected(selected ? undefined : new Set())}>{t('authoring.subjective.copyLevels')}</button>;
  if (!selected) return toggle;

  const targets = items.filter(item => selected.has(item.id));
  const from = source.max_points;
  const levels = orderedLevels(source.levels ?? []);
  const blocked = invalid || !from || !validPoints(from) || targets.some(item => !item.max_points || !validPoints(item.max_points));
  const scaled = new Map<string, number[]>();
  if (!blocked) {
    for (const item of targets) {
      scaled.set(item.id, levels.map(level => scaleLevelScore(level.score!, from, item.max_points!)));
    }
  }
  function apply() {
    onApply(items.map(item => {
      const scores = scaled.get(item.id);
      if (!scores) return item;
      return { ...item, levels_enabled: true, levels: levels.map((level, i) => copyLevel(level, scores[i])) };
    }));
    setSelected(undefined);
  }
  return <>
    {toggle}
    <section className="rubric-editor" aria-label={t('authoring.subjective.scalingPreview')}>
      <strong>{t('authoring.subjective.scalingPreview')}</strong>
      <small>{t('authoring.subjective.selectTargets')}</small>
      {items.map((item, index) => item.id !== source.id && <div key={item.id}>
        <label className="subjective-row">
          <input type="checkbox" checked={selected.has(item.id)} onChange={event => {
            const next = new Set(selected);
            if (event.target.checked) next.add(item.id); else next.delete(item.id);
            setSelected(next);
          }} />
          {index + 1}. {item.label} / {item.max_points}
        </label>
        {scaled.get(item.id)?.map((score, i) => <div key={levels[i].id}>{levels[i].label}: {levels[i].score} → {score}</div>)}
      </div>)}
      {blocked && <small className="subjective-error">{t('authoring.subjective.fixLevels')}</small>}
      <RubricAction disabled={!scaled.size} label={t('authoring.subjective.applyLevels')} onApply={apply}
        warning={targets.some(item => item.levels?.length) ? t('authoring.subjective.overwriteLevels') : undefined} />
    </section>
  </>;
}
