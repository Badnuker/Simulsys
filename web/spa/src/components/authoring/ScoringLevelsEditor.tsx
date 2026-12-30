import { useId, useRef, useState } from 'react';
import { RubricAction } from './RubricAction';
import { useLocale } from '../../contexts/LocaleContext';
import type { ScoringLevel, SubjectiveRubricItem } from '../../types/api';
import { descendingScore, newLevel, orderedLevels } from '../../utils/rubric';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';

interface Props {
  item: SubjectiveRubricItem;
  index: number;
  issues: Map<string, SubjectiveIssue>;
  onChange: (change: Partial<SubjectiveRubricItem>) => void;
}

export function ScoringLevelsEditor({ item, index, issues, onChange }: Props) {
  const { t } = useLocale();
  const id = useId();
  const [deleted, setDeleted] = useState<{ level: ScoringLevel; row: number }>();
  const levels = item.levels_enabled && item.levels ? orderedLevels(item.levels) : [];
  const addField = `add-level-${index}`;
  const addLevel = useRef<HTMLButtonElement>(null);
  function hint(field: string) {
    const issue = issues.get(field);
    return issue && <small id={id + field} className="subjective-error">{t(issue.message)}</small>;
  }
  function toggle(enabled: boolean) {
    if (!enabled || item.levels !== undefined) {
      onChange({ levels_enabled: enabled });
      return;
    }
    const max = item.max_points;
    onChange({
      levels_enabled: true, levels: [
        newLevel(t('authoring.subjective.fullLevel'), max),
        newLevel(t('authoring.subjective.partialLevel'), max == null ? null : Math.round(max * 50) / 100),
        newLevel(t('authoring.subjective.zeroLevel'), 0),
      ]
    });
  }
  function edit(row: number, change: Partial<ScoringLevel>) {
    const next = levels.slice();
    next[row] = { ...next[row], ...change };
    if ('score' in change) next.sort(descendingScore);
    onChange({ levels: next });
  }
  function move(row: number, to: number) {
    const next = levels.slice();
    [next[row], next[to]] = [next[to], next[row]];
    onChange({ levels: next });
  }
  return <>
    <label className="subjective-row">
      <input type="checkbox" checked={!!item.levels_enabled} onChange={event => toggle(event.target.checked)} />
      {t('authoring.subjective.enableLevels')}
    </label>
    {item.levels_enabled && <>
      {levels.map((level, row) => {
        const name = `level-name-${index}-${row}`;
        const score = `level-score-${index}-${row}`;
        return <div key={level.id} className="rubric-level">
          <div className="subjective-row">
            <label className="subjective-title">{t('authoring.subjective.levelName')}
              <input className="input" value={level.label ?? ''} data-subjective-field={name}
                aria-invalid={issues.has(name)} aria-describedby={id + name}
                onChange={event => edit(row, { label: event.target.value })} />
            </label>
            <label className="rubric-points">{t('authoring.subjective.levelScore')}
              <input type="number" className="input" min="0" max={item.max_points ?? undefined} step="0.01"
                value={level.score ?? ''} data-subjective-field={score} aria-invalid={issues.has(score)} aria-describedby={id + score}
                onChange={event => edit(row, { score: event.target.value ? event.target.valueAsNumber : null })} />
            </label>
            {level.score != null && level.score === levels[row - 1]?.score &&
              <button type="button" className="btn btn-xs" onClick={() => move(row, row - 1)}>{t('authoring.subjective.moveLevelUp')}</button>}
            {level.score != null && level.score === levels[row + 1]?.score &&
              <button type="button" className="btn btn-xs" onClick={() => move(row, row + 1)}>{t('authoring.subjective.moveLevelDown')}</button>}
            <button type="button" className="btn btn-xs" onClick={() => {
              if (level.label || level.score != null || level.criteria_md) setDeleted({ level, row });
              onChange({ levels: levels.filter(entry => entry !== level) });
            }}>{t('authoring.subjective.deleteLevel')}</button>
          </div>
          {hint(name)}
          {hint(score)}
          <label>{t('authoring.subjective.criteria')}
            <textarea className="input" rows={2} value={level.criteria_md ?? ''}
              onChange={event => edit(row, { criteria_md: event.target.value })} />
          </label>
        </div>;
      })}
      {hint(addField)}
      <div className="subjective-row">
        <button ref={addLevel} type="button" className="btn btn-xs" data-subjective-field={addField}
          onClick={() => onChange({ levels: [...levels, newLevel()] })}>{t('authoring.subjective.addLevel')}</button>
        {deleted && <button type="button" className="btn btn-xs" onClick={() => {
          const next = levels.slice();
          next.splice(deleted.row, 0, deleted.level);
          onChange({ levels: next.sort(descendingScore) });
          setDeleted(undefined);
        }}>{t('authoring.subjective.undoDelete')} {deleted.level.label}</button>}
        {levels.length > 0 && <RubricAction compact label={t('authoring.subjective.clearLevels')} returnFocus={addLevel}
          warning={t('authoring.subjective.confirmClearLevels')} onApply={() => {
            setDeleted(undefined);
            onChange({ levels: [] });
          }} />}
      </div>
    </>}
  </>;
}
