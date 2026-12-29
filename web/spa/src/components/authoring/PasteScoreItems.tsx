import { useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectiveRubricItem } from '../../types/api';
import { newScoreItem } from '../../utils/rubric';
import { clipboardTable, readRubricTable } from '../../utils/bulkRubric';

interface Props {
  onApply: (items: SubjectiveRubricItem[], replace: boolean) => void;
}

export function PasteScoreItems({ onApply }: Props) {
  const { t } = useLocale();
  const [source, setSource] = useState<string>();
  const input = useRef<HTMLTextAreaElement>(null);
  if (source === undefined) return <button type="button" className="btn btn-sm" onClick={() => setSource('')}>
    {t('authoring.subjective.pasteItems')}
  </button>;

  const { rows, sum } = readRubricTable(source);
  const blocked = !rows.length || rows.some(row => row.error);
  function apply(replace: boolean) {
    if (replace && !window.confirm(t('authoring.subjective.confirmReplace'))) return;
    onApply(rows.map(row => ({ ...newScoreItem(row.points), label: row.label, grading_notes_md: row.notes })), replace);
    setSource(undefined);
  }
  return <section className="card card-pad rubric-editor" aria-label={t('authoring.subjective.importPreview')}>
    <label>{t('authoring.subjective.tableContents')}
      <textarea autoFocus className="input" rows={5} ref={input} value={source} onChange={event => setSource(event.target.value)}
        onPaste={event => {
          if (event.clipboardData.getData('text/plain').includes('\t')) return;
          const html = event.clipboardData.getData('text/html');
          const table = html && clipboardTable(html);
          if (!table) return;
          event.preventDefault();
          const field = event.currentTarget;
          field.setRangeText(table, field.selectionStart, field.selectionEnd, 'end');
          setSource(field.value);
        }} />
    </label>
    <small>{t('authoring.subjective.tableHint')}</small>
    {rows.length > 0 && <>
      <strong>{t('authoring.subjective.importPreview')} · {t('review.rubricSumLabel')}: {sum} {t('problems.pointsUnit')}</strong>
      <div className="rubric-import">
        <table>
          <thead><tr><th>#</th><th>{t('authoring.subjective.itemName')}</th><th>{t('authoring.subjective.itemMaximum')}</th>
            <th>{t('authoring.subjective.itemNotes')}</th></tr></thead>
          <tbody>{rows.map((row, i) => <tr key={i}>
            <th scope="row">{i + 1}</th><td>{row.label}</td><td>{row.raw}</td>
            <td>{row.notes}{row.error && <button type="button" className="btn btn-xs subjective-error" onClick={() => {
              input.current?.focus();
              input.current?.setSelectionRange(row.offset, row.end);
            }}>{t(row.error)}</button>}</td>
          </tr>)}</tbody>
        </table>
      </div>
    </>}
    <div className="subjective-row">
      <button type="button" className="btn btn-sm" disabled={blocked} onClick={() => apply(false)}>{t('authoring.subjective.appendItems')}</button>
      <button type="button" className="btn btn-sm" disabled={blocked} onClick={() => apply(true)}>{t('authoring.subjective.replaceItems')}</button>
      <button type="button" className="btn btn-sm" onClick={() => setSource(undefined)}>{t('common.cancel')}</button>
    </div>
  </section>;
}
