import { useId, useLayoutEffect, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { ManualGrading, SubjectiveRubricItem } from '../../types/api';
import { copyLevel, disclosureLabels, newScoreItem, rubricMaximum } from '../../utils/rubric';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';
import { MarkdownField } from './MarkdownField';
import { ScoringLevelsEditor } from './ScoringLevelsEditor';
import { CopyScoringLevels } from './CopyScoringLevels';
import { PasteScoreItems } from './PasteScoreItems';
import { AdjustRubric } from './AdjustRubric';
import { RubricAction } from './RubricAction';

interface Props {
  issues: SubjectiveIssue[];
  grading?: ManualGrading;
  onChange: (change: Partial<ManualGrading>) => void;
}

export function RubricEditor({ grading, issues, onChange }: Props) {
  const { t } = useLocale();
  const items = grading?.rubric ?? [];
  const [deleted, setDeleted] = useState<{ item: SubjectiveRubricItem; index: number }>();
  const [open, setOpen] = useState(new Set<string>());
  const drag = useRef<string | undefined>(undefined);
  const focus = useRef<string | undefined>(undefined);
  const root = useRef<HTMLDivElement>(null);
  const addItem = useRef<HTMLButtonElement>(null);
  const id = useId();
  const byField = new Map(issues.map(issue => [issue.field, issue]));
  function hint(field: string) {
    const issue = byField.get(field);
    return issue && <small id={id + field} className={issue.warning ? 'subjective-warning' : 'subjective-error'}>{t(issue.message)}</small>;
  }

  useLayoutEffect(() => {
    if (!focus.current) return;
    const index = items.findIndex(item => item.id === focus.current);
    root.current?.querySelector<HTMLInputElement>(`[data-subjective-field="item-name-${index}"]`)?.focus();
    focus.current = undefined;
  }, [items]);

  function insert(index: number, item: SubjectiveRubricItem) {
    focus.current = item.id;
    const rubric = items.slice();
    rubric.splice(index, 0, item);
    onChange({ rubric });
  }

  function update(index: number, change: Partial<SubjectiveRubricItem>) {
    const rubric = items.slice();
    rubric[index] = { ...items[index], ...change };
    onChange({ rubric });
  }

  function move(from: number, to: number) {
    if (from < 0 || from === to || to < 0 || to >= items.length) return;
    const rubric = items.slice();
    rubric.splice(from, 1);
    rubric.splice(to, 0, items[from]);
    onChange({ rubric });
  }

  function switchMode(mode: ManualGrading['mode']) {
    if (mode === 'analytic' && grading?.rubric === undefined) {
      const item = newScoreItem(grading?.max_points);
      focus.current = item.id;
      onChange({ mode, rubric: [item] });
    } else {
      onChange({ mode });
    }
  }

  return <div ref={root} className="rubric-editor">
    <div className="subjective-row">
      <label>{t('authoring.subjective.scoringMode')}
        <select className="input" data-subjective-field="grading_mode" aria-describedby={id + 'grading_mode'}
          value={grading?.mode ?? ''} onChange={event => switchMode(event.target.value as ManualGrading['mode'])}>
          {!grading?.mode && <option value="" disabled />}
          <option value="holistic">{t('authoring.subjective.holistic')}</option>
          <option value="analytic">{t('authoring.subjective.analytic')}</option>
        </select>
      </label>
      {grading?.mode === 'holistic' && <label>{t('authoring.subjective.maximum')}
        <input className="input" type="number" min="0.01" step="0.01" value={grading.max_points ?? ''}
          data-subjective-field="max_points" aria-invalid={byField.has('max_points')} aria-describedby={id + 'max_points'}
          onChange={event => onChange({ max_points: event.target.value ? event.target.valueAsNumber : null })} />
      </label>}
      {grading?.mode === 'analytic' && <>
        <label>{t('authoring.subjective.visibility')}
          <select className="input" value={grading.rubric_visibility ?? 'hidden'}
            data-subjective-field="rubric_visibility" aria-describedby={id + 'rubric_visibility'}
            onChange={event => onChange({ rubric_visibility: event.target.value as ManualGrading['rubric_visibility'] })}>
            {Object.entries(disclosureLabels).map(([key, label]) => <option key={key} value={key}>{t(label)}</option>)}
          </select>
        </label>
        <strong>{t('review.rubricSumLabel')}: {rubricMaximum(items)} {t('problems.pointsUnit')}</strong>
      </>}
    </div>
    {hint('grading_mode')}
    {hint('max_points')}
    {grading?.mode === 'analytic' && <>
      {hint('rubric_visibility')}
      <div className="subjective-row">
        <PasteScoreItems onApply={(imported, replace) => {
          if (replace) {
            setDeleted(undefined);
            setOpen(new Set());
          }
          onChange({ rubric: replace ? imported : items.concat(imported) });
        }} />
        {!!items.length && <AdjustRubric items={items} onApply={rubric => onChange({ rubric })} />}
      </div>
      {hint('add-item')}
      {items.map((item, index) => {
        const expanded = open.has(item.id);
        const nameField = `item-name-${index}`;
        const pointsField = `item-points-${index}`;
        return <section key={item.id} className="card card-pad rubric-item"
          onDragOver={event => { if (drag.current) event.preventDefault(); }}
          onDrop={event => {
            if (!drag.current) return;
            event.preventDefault();
            move(items.findIndex(entry => entry.id === drag.current), index);
            drag.current = undefined;
          }}>
          <div className="subjective-row">
            <button type="button" className="btn btn-sm" draggable aria-label={`${t('authoring.subjective.drag')} ${index + 1}`}
              title={t('authoring.subjective.drag')} onDragStart={event => {
                drag.current = item.id;
                event.dataTransfer.effectAllowed = 'move';
                event.dataTransfer.setData('application/x-score-item', item.id);
              }} onDragEnd={() => { drag.current = undefined; }}
              onKeyDown={event => {
                if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
                event.preventDefault();
                move(index, index + (event.key === 'ArrowUp' ? -1 : 1));
              }}>⠿ {index + 1}</button>
            <label className="subjective-title">{t('authoring.subjective.itemName')}
              <input className="input" data-subjective-field={nameField} aria-describedby={id + nameField} aria-invalid={byField.has(nameField)} value={item.label ?? ''}
                onChange={event => update(index, { label: event.target.value })} />
            </label>
            <label className="rubric-points">{t('authoring.subjective.itemMaximum')}
              <input className="input" data-subjective-field={pointsField} aria-describedby={id + pointsField} aria-invalid={byField.has(pointsField)} type="number" min="0.01" step="0.01"
                value={item.max_points ?? ''} onChange={event => update(index, { max_points: event.target.value ? event.target.valueAsNumber : null })} />
            </label>
          </div>
          {hint(nameField)}
          {hint(pointsField)}
          <div className="subjective-row">
            <button type="button" className="btn btn-xs" aria-expanded={expanded} onClick={() => {
              const next = new Set(open);
              if (expanded) next.delete(item.id); else next.add(item.id);
              setOpen(next);
            }}>{t(expanded ? 'authoring.subjective.hideNotes' : 'authoring.subjective.showNotes')}</button>
            <button type="button" className="btn btn-xs" onClick={() => insert(index + 1, {
              ...item, id: newScoreItem().id, levels: item.levels?.map(level => copyLevel(level)),
            })}>
              {t('authoring.subjective.duplicateItem')}
            </button>
            <button type="button" className="btn btn-xs" onClick={() => {
              if (item.label || item.max_points != null || item.grading_notes_md || item.levels?.length) setDeleted({ item, index });
              onChange({ rubric: items.filter(entry => entry !== item) });
            }}>{t('authoring.subjective.deleteItem')}</button>
          </div>
          {expanded && <MarkdownField compact label={t('authoring.subjective.itemNotes')} value={item.grading_notes_md ?? ''}
            onChange={grading_notes_md => update(index, { grading_notes_md })} />}
          <ScoringLevelsEditor item={item} index={index} issues={byField} onChange={change => update(index, change)} />
          {item.levels_enabled && !!item.levels?.length && items.length > 1 &&
            <CopyScoringLevels source={item} items={items} onApply={rubric => onChange({ rubric })}
              invalid={issues.some(issue => issue.itemNumber === index + 1 && issue.field.startsWith('level-'))} />}
        </section>;
      })}
      <div className="subjective-row">
        <button ref={addItem} type="button" className="btn btn-sm" data-subjective-field="add-item" onClick={() => insert(items.length, newScoreItem())}>
          {t('authoring.subjective.addItem')}
        </button>
        {deleted && <button type="button" className="btn btn-sm" onClick={() => {
          insert(deleted.index, deleted.item);
          setDeleted(undefined);
        }}>{t('authoring.subjective.undoDelete')} {deleted.item.label}</button>}
        {items.length > 0 && <RubricAction label={t('authoring.subjective.clearItems')} returnFocus={addItem}
          warning={t('authoring.subjective.confirmClear')} onApply={() => {
            setDeleted(undefined);
            setOpen(new Set());
            onChange({ rubric: [] });
          }} />}
      </div>
    </>}
  </div>;
}
