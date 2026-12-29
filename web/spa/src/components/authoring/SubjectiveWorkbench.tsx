import { useState, type CSSProperties } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectivePublicConfig } from '../../types/api';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';
import { MarkdownEditorWidget } from '../widgets/MarkdownEditorWidget';
import { AnswerFileSummary } from './AnswerFileSettings';
import { SafeMarkdown } from '../widgets/SafeMarkdown';
import { PublicRubric } from '../widgets/PublicRubric';
import { PaneSeparator } from '../widgets/PaneSeparator';
import { SubjectiveEditor, type SubjectiveEditorProps } from './SubjectiveEditor';
import { SubjectiveChecks } from './SubjectiveChecks';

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
  const [trial, setTrial] = useState<string>();
  return (
    <div className="subjective-workspace" data-full={full} data-layout={layout}
      onKeyDown={event => { if (event.key === 'Escape') setFull(false); }}>
      <div className="subjective-row subjective-controls">
        {layouts.map(([mode, label]) => (
          <button key={mode} type="button" className={`btn btn-sm${mode === layout ? ' btn-primary' : ''}`}
            data-layout-choice={mode} aria-pressed={mode === layout} onClick={() => setLayout(mode)}>
            {t(label)}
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
        <section className="card subjective-pane" aria-label={t('authoring.subjective.preview')}>
          <div className="subjective-scroll">
            <h2>{editor.title}</h2>
            <SafeMarkdown content={editor.statementMd} />
            <PublicRubric config={visible} />
            <AnswerFileSummary config={visible} platform={editor.platform} />
            {visible.answer_mode === 'file' && visible.answer_instructions_md && <SafeMarkdown content={visible.answer_instructions_md} />}
            {visible.answer_mode && visible.answer_mode !== 'file' && <MarkdownEditorWidget config={visible}
              value={trial ?? visible.answer_template_md ?? ''} onChange={setTrial} />}
          </div>
        </section>
      </div>
    </div>
  );
}
