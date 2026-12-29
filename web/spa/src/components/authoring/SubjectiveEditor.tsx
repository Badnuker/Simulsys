import { useState, type ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { ManualGrading } from '../../types/api';
import { firstMarkdownTitle } from '../../utils/safeMarkdown';
import { answerModeLabels, type SubjectiveDraft } from '../../utils/subjectiveAuthoring';
import { MarkdownField } from './MarkdownField';

const tabs = [
  ['content', 'authoring.subjective.content'],
  ['answer', 'authoring.subjective.answer'],
  ['grading', 'authoring.subjective.grading'],
] as const;

export interface SubjectiveEditorProps {
  title: string;
  statementMd: string;
  config: SubjectiveDraft;
  properties?: ReactNode;
  onTitleChange: (value: string) => void;
  onStatementChange: (value: string) => void;
  onConfigChange: (value: SubjectiveDraft) => void;
}

export function SubjectiveEditor({
  title, statementMd, config, properties, onTitleChange, onStatementChange, onConfigChange,
}: SubjectiveEditorProps) {
  const { t } = useLocale();
  const [tab, setTab] = useState<typeof tabs[number][0]>('content');
  const grading = config.manual_grading;
  function setGrading(change: Partial<ManualGrading>) {
    onConfigChange({ ...config, manual_grading: { ...grading, ...change } });
  }
  return (
    <section className="card subjective-pane">
      <div className="subjective-row" role="tablist">
        {tabs.map(([key, label]) => (
          <button type="button" key={key} role="tab" aria-selected={key === tab}
            className={`va-subtab${key === tab ? ' active' : ''}`} onClick={() => setTab(key)}>
            {t(label)}
          </button>
        ))}
      </div>
      <div role="tabpanel" className="subjective-scroll" hidden={tab !== 'content'}>
        <div className="subjective-row">
          <label className="subjective-title">{t('authoring.fieldTitle')}
            <input className="input" value={title} onChange={event => {
              onTitleChange(event.target.value);
              if (config.auto_title) onConfigChange({ ...config, auto_title: false });
            }} />
          </label>
          {!config.auto_title && (
            <button className="btn btn-sm" type="button" onClick={() => {
              onConfigChange({ ...config, auto_title: true });
              onTitleChange(firstMarkdownTitle(statementMd));
            }}>{t('authoring.subjective.restoreTitle')}</button>
          )}
        </div>
        <MarkdownField label={t('authoring.subjective.stem')} value={statementMd} onChange={value => {
          onStatementChange(value);
          if (config.auto_title) onTitleChange(firstMarkdownTitle(value));
        }} />
        {properties && <details>
          <summary>{t('authoring.subjective.properties')}</summary>
          {properties}
        </details>}
      </div>
      <div role="tabpanel" className="subjective-scroll" hidden={tab !== 'answer'}>
        <strong>{t('authoring.subjective.mode')}</strong>
        {config.answer_mode && <div className="card card-pad">
          <strong>{t(answerModeLabels[config.answer_mode])}</strong>
          <p>{t('authoring.subjective.onlineHelp')}</p>
        </div>}
      </div>
      <div role="tabpanel" className="subjective-scroll" hidden={tab !== 'grading'}>
        <MarkdownField label={t('authoring.subjective.reference')} value={grading?.reference_answer_md ?? ''}
          onChange={reference_answer_md => setGrading({ reference_answer_md })} />
        <label className="subjective-row">
          <input type="checkbox" checked={config.show_reference_in_practice === true}
            onChange={event => onConfigChange({ ...config, show_reference_in_practice: event.target.checked })} />
          {t('selfCheck.open')}
        </label>
        {config.show_reference_in_practice && !grading?.reference_answer_md?.trim() && (
          <p className="alert alert-warn" role="status">{t('selfCheck.emptyWarning')}</p>
        )}
        <p>{t('authoring.subjective.disclosure')}</p>
        {grading?.mode === 'holistic' && <div className="subjective-row">
          <strong>{t('authoring.subjective.holistic')}</strong>
          <label>{t('authoring.subjective.maximum')}
            <input className="input" type="number" min="0.01" step="0.01" value={grading.max_points ?? ''}
              onChange={event => setGrading({ max_points: event.target.value ? event.target.valueAsNumber : null })} />
          </label>
        </div>}
        {grading?.mode === 'analytic' && <section>
          <strong>{t('authoring.subjective.analytic')}</strong>
          {grading.rubric?.map(item => <p key={item.id}>{item.label}: {item.max_points}</p>)}
        </section>}
        <MarkdownField compact label={t('authoring.subjective.notes')} value={grading?.grading_notes_md ?? ''}
          onChange={grading_notes_md => setGrading({ grading_notes_md })} />
      </div>
    </section>
  );
}
