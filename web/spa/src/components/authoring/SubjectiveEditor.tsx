import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { RubricEditor } from './RubricEditor';
import { useLocale } from '../../contexts/LocaleContext';
import type { ManualGrading } from '../../types/api';
import { firstMarkdownTitle } from '../../utils/safeMarkdown';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';
import type { AttachmentLimits } from '../../utils/answerFiles';
import type { SubjectiveDraft } from '../../utils/subjectiveAuthoring';
import { AnswerFileSettings } from './AnswerFileSettings';
import { MarkdownField } from './MarkdownField';
import { PrivateImages } from './DraftImages';

const tabs = [
  ['content', 'authoring.subjective.content'],
  ['answer', 'authoring.subjective.answer'],
  ['grading', 'authoring.subjective.grading'],
] as const;

export interface SubjectiveEditorProps {
  title: string;
  statementMd: string;
  config: SubjectiveDraft;
  issues: SubjectiveIssue[];
  target?: { issue: SubjectiveIssue };
  properties?: ReactNode;
  platform?: AttachmentLimits | null;
  onTitleChange: (value: string) => void;
  onStatementChange: (value: string) => void;
  onConfigChange: (value: SubjectiveDraft) => void;
}

export function SubjectiveEditor({
  title, statementMd, config, issues, target, properties, platform, onTitleChange, onStatementChange, onConfigChange,
}: SubjectiveEditorProps) {
  const { t } = useLocale();
  const [tab, setTab] = useState<typeof tabs[number][0]>('content');
  const grading = config.manual_grading;
  const pane = useRef<HTMLElement>(null);
  const titleInput = useRef<HTMLInputElement>(null);
  const id = useId();
  const error = (field: string) => issues.some(issue => issue.field === field && !issue.warning);
  function hint(field: string) {
    const issue = issues.find(item => item.field === field);
    return issue && <small id={`${id}-${field}`} className={issue.warning ? 'subjective-warning' : 'subjective-error'}>{t(issue.message)}</small>;
  }
  useLayoutEffect(() => {
    if (!target) return;
    setTab(target.issue.tab);
    // Wait for tab/layout changes and Markdown source mode before revealing nested fields.
    const frame = requestAnimationFrame(() => {
      const field = Array.from(pane.current?.querySelectorAll<HTMLElement>('[data-subjective-field]') ?? [])
        .find(element => element.dataset.subjectiveField === target.issue.field);
      if (!field) return;
      for (let parent: HTMLElement | null = field; parent && parent !== pane.current; parent = parent.parentElement) {
        if (parent instanceof HTMLDetailsElement) parent.open = true;
      }
      const control = 'input,textarea,select,button';
      const input = field.matches(control) ? field : field.querySelector<HTMLElement>(control);
      input?.focus({ preventScroll: true });
      (input ?? field).scrollIntoView?.({ block: 'center' });
    });
    return () => cancelAnimationFrame(frame);
  }, [target]);
  function setGrading(change: Partial<ManualGrading>) {
    onConfigChange({ ...config, manual_grading: { ...grading, ...change } });
  }
  return (
    <section ref={pane} className="card subjective-pane">
      <div className="subjective-row" role="tablist">
        {tabs.map(([key, label]) => {
          const count = issues.filter(issue => issue.tab === key && !issue.warning).length;
          return <button type="button" key={key} role="tab" aria-selected={key === tab}
            className={`va-subtab${key === tab ? ' active' : ''}`} onClick={() => setTab(key)}>
            {t(label)}{count > 0 && ` (${count})`}
          </button>;
        })}
      </div>
      <div role="tabpanel" className="subjective-scroll" hidden={tab !== 'content'}>
        <div>
          <label htmlFor={`${id}-title-input`}>{t('authoring.fieldTitle')}</label>
          <div className="subjective-title-controls">
            <input ref={titleInput} id={`${id}-title-input`} className="input" value={title}
              data-subjective-field="title" aria-invalid={error('title')}
              aria-describedby={`${id}-title`} onChange={event => {
                onTitleChange(event.target.value);
                if (config.auto_title) onConfigChange({ ...config, auto_title: false });
              }} />
            {!config.auto_title && (
              <button className="btn" type="button" onClick={() => {
                onConfigChange({ ...config, auto_title: true });
                onTitleChange(firstMarkdownTitle(statementMd));
                titleInput.current?.focus();
              }}>{t('authoring.subjective.restoreTitle')}</button>
            )}
          </div>
        </div>
        {hint('title')}
        <MarkdownField label={t('authoring.subjective.stem')} field="stem" invalid={error('stem')}
          reveal={target?.issue.field === 'stem' ? target : undefined} describedBy={`${id}-stem`} value={statementMd} onChange={value => {
          onStatementChange(value);
          if (config.auto_title) onTitleChange(firstMarkdownTitle(value));
        }} />
        {hint('stem')}
        {properties}
      </div>
      <div role="tabpanel" className="subjective-scroll" hidden={tab !== 'answer'}>
        <details>
          <summary>{t('authoring.subjective.instructions')}</summary>
          <MarkdownField compact label={t('authoring.subjective.instructions')} value={config.answer_instructions_md ?? ''}
            field="answer_instructions_md" reveal={target?.issue.field === 'answer_instructions_md' ? target : undefined}
            onChange={answer_instructions_md => onConfigChange({ ...config, answer_instructions_md })} />
        </details>
        <strong>{t('authoring.subjective.mode')}</strong>
        <AnswerFileSettings config={config} onChange={onConfigChange} platform={platform} hint={hint} error={error} id={id} />
        {config.answer_mode && config.answer_mode !== 'file' && <div className="card card-pad">
          <div className="subjective-row">
            {(['min_words', 'max_words'] as const).map(field => (
              <label key={field}>{t(field === 'min_words' ? 'authoring.subjective.minimumWords' : 'authoring.subjective.maximumWords')}
                <input className="input" type="number" min="1" step="1" value={config[field] ?? ''}
                  data-subjective-field={field} aria-invalid={error(field)} aria-describedby={`${id}-${field}`}
                  onChange={event => onConfigChange({ ...config, [field]: event.target.value ? event.target.valueAsNumber : undefined })} />
                {hint(field)}
              </label>
            ))}
          </div>
          <label className="subjective-row">
            <input type="checkbox" checked={config.allow_inline_images !== false}
              onChange={event => onConfigChange({ ...config, allow_inline_images: event.target.checked })} />
            {t('answerControl.allowImages')}
          </label>
          <MarkdownField label={t('authoring.subjective.template')} value={config.answer_template_md ?? ''}
            field="answer_template_md" reveal={target?.issue.field === 'answer_template_md' ? target : undefined}
            onChange={answer_template_md => onConfigChange({ ...config, answer_template_md })} />
        </div>}
      </div>
      <PrivateImages.Provider value>
      <div role="tabpanel" className="subjective-scroll" hidden={tab !== 'grading'}>
        <MarkdownField label={t('authoring.subjective.reference')} field="reference" describedBy={`${id}-reference`}
          reveal={target?.issue.field === 'reference' ? target : undefined} value={grading?.reference_answer_md ?? ''}
          onChange={reference_answer_md => setGrading({ reference_answer_md })} />
        <label className="subjective-row">
          <input type="checkbox" checked={config.show_reference_in_practice === true}
            onChange={event => onConfigChange({ ...config, show_reference_in_practice: event.target.checked })} />
          {t('selfCheck.open')}
        </label>
        {config.show_reference_in_practice && !grading?.reference_answer_md?.trim() && (
          <p className="alert alert-warn" role="status">{t('selfCheck.emptyWarning')}</p>
        )}
        {!config.show_reference_in_practice && hint('reference')}
        <p>{t('authoring.subjective.disclosure')}</p>
        <RubricEditor grading={grading} onChange={setGrading} issues={issues} />
        <MarkdownField compact label={t('authoring.subjective.notes')} value={grading?.grading_notes_md ?? ''}
          onChange={grading_notes_md => setGrading({ grading_notes_md })} />
      </div>
      </PrivateImages.Provider>
    </section>
  );
}
