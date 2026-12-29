import { useState, type CSSProperties } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectivePublicConfig } from '../../types/api';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';
import { SubjectiveTrial, TrialResponse, type TrialAnswer } from './SubjectiveTrial';
import { PaneSeparator } from '../widgets/PaneSeparator';
import { SubjectiveEditor, type SubjectiveEditorProps } from './SubjectiveEditor';
import { SubjectiveChecks } from './SubjectiveChecks';
import { MockReview, type MockReviews } from './MockReview';

interface Props extends SubjectiveEditorProps {
  visible: Partial<SubjectivePublicConfig>;
}

const layouts = [
  ['edit', 'authoring.subjective.edit'],
  ['both', 'authoring.subjective.both'],
  ['preview', 'authoring.subjective.preview'],
] as const;

export function SubjectiveWorkbench({ visible, ...editor }: Props) {
  const { t } = useLocale();
  const [layout, setLayout] = useState<'edit' | 'both' | 'preview'>('both');
  const [width, setWidth] = useState(55);
  const [full, setFull] = useState(false);
  const [target, setTarget] = useState<{ issue: SubjectiveIssue }>();
  const [trial, setTrial] = useState<{ answer: TrialAnswer; revision: number }>({ answer: {}, revision: 0 });
  const [reviewing, setReviewing] = useState(false);
  const [reviews, setReviews] = useState<MockReviews>({});
  const grading = editor.config.manual_grading;
  const mode = grading?.mode;
  return (
    <div className="subjective-workspace" data-full={full} data-layout={layout}
      onKeyDown={event => { if (event.key === 'Escape') setFull(false); }}>
      <div className="subjective-row subjective-controls">
        {layouts.map(([mode, label]) => (
          <button key={mode} type="button" className={`btn btn-sm${mode === layout ? ' btn-primary' : ''}`}
            data-layout-choice={mode} aria-pressed={mode === layout} onClick={() => setLayout(mode)}>
            {t(mode === 'preview' && reviewing ? 'authoring.subjective.mockReview' : label)}
          </button>
        ))}
        <button className="btn btn-sm" type="button" onClick={() => setFull(!full)}>
          {full ? t('authoring.subjective.exit') : t('authoring.subjective.fullscreen')}
        </button>
      </div>
      <SubjectiveChecks issues={editor.issues} onLocate={issue => {
        if (layout === 'preview') setLayout('edit');
        setTarget({ issue });
      }} />
      <div className="subjective-split" style={{ '--editor-width': `${width}%` } as CSSProperties}>
        <SubjectiveEditor {...editor} target={target} />
        <PaneSeparator label={t('authoring.subjective.resize')} width={width} onChange={setWidth} />
        <div className="card subjective-pane">
          <div className="subjective-row" role="tablist">
            <button type="button" role="tab" aria-selected={!reviewing} className={`va-subtab${reviewing ? '' : ' active'}`}
              onClick={() => setReviewing(false)}>{t('authoring.subjective.preview')}</button>
            <button type="button" role="tab" aria-selected={reviewing} className={`va-subtab${reviewing ? ' active' : ''}`}
              onClick={() => setReviewing(true)}>{t('authoring.subjective.mockReview')}</button>
          </div>
          <section className="subjective-scroll" hidden={reviewing} aria-label={t('authoring.subjective.preview')}>
            <h2>{editor.title}</h2>
            <SubjectiveTrial statement={editor.statementMd} config={visible} platform={editor.platform}
              value={trial.answer} onChange={answer => setTrial({ answer, revision: trial.revision + 1 })} />
          </section>
          <section className="subjective-scroll" hidden={!reviewing} aria-label={t('authoring.subjective.mockReview')}>
            {/* Keep scored fields reconciled even when a level is disabled and re-enabled from the student tab. */}
            {mode && (reviewing || reviews[mode]) && <MockReview grading={grading} revision={trial.revision}
              value={reviews[mode]} onChange={value => setReviews({ ...reviews, [mode]: value })} onReset={() => setReviews({})}>
              {reviewing && <TrialResponse config={visible} value={trial.answer} platform={editor.platform} />}
            </MockReview>}
            {!mode && <p>{t('authoring.subjective.invalidRules')}</p>}
          </section>
        </div>
      </div>
    </div>
  );
}
