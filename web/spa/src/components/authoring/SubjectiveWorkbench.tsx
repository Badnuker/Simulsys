import { useState, type CSSProperties } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectivePublicConfig } from '../../types/api';
import { answerModeLabels } from '../../utils/subjectiveAuthoring';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';
import { MarkdownEditorWidget } from '../widgets/MarkdownEditorWidget';
import { SafeMarkdown } from '../widgets/SafeMarkdown';
import { PublicRubric } from '../widgets/PublicRubric';
import { SubjectiveEditor, type SubjectiveEditorProps } from './SubjectiveEditor';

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
  const resize = (value: number) => setWidth(Math.max(25, Math.min(75, value)));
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
      {editor.issues.length > 0 && (
        <section className="subjective-checks" aria-label={t('authoring.subjective.checks')}>
          <strong>{t('authoring.subjective.checks')}</strong>
          {editor.issues.map(issue => (
            <button type="button" className={`btn btn-xs ${issue.warning ? 'alert-warn' : 'alert-err'}`}
              key={`${issue.field}:${issue.message}`} onClick={() => {
                if (layout === 'preview') setLayout('edit');
                setTarget({ issue });
              }}>
              {issue.warning && `${t('authoring.subjective.warning')}: `}
              {issue.label && <>{t(issue.label)}{issue.itemNumber && ` ${issue.itemNumber}`}: </>}{t(issue.message)}
            </button>
          ))}
        </section>
      )}
      <div className="subjective-split" style={{ '--editor-width': `${width}%` } as CSSProperties}>
        <SubjectiveEditor {...editor} target={target} />
        <div role="separator" tabIndex={0} aria-orientation="vertical" aria-label={t('authoring.subjective.resize')}
          aria-valuenow={width} aria-valuemin={25} aria-valuemax={75}
          onPointerDown={event => event.currentTarget.setPointerCapture(event.pointerId)}
          onPointerMove={event => {
            if (!event.currentTarget.hasPointerCapture(event.pointerId)) return;
            const { left, width } = event.currentTarget.parentElement!.getBoundingClientRect();
            resize(Math.round((event.clientX - left) * 100 / width));
          }}
          onKeyDown={event => {
            if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
            event.preventDefault();
            resize(width + (event.key === 'ArrowLeft' ? -2 : 2));
          }} />
        <section className="card subjective-pane" aria-label={t('authoring.subjective.preview')}>
          <div className="subjective-scroll">
            <h2>{editor.title}</h2>
            <SafeMarkdown content={editor.statementMd} />
            <PublicRubric config={visible} />
            {visible.answer_mode && <strong>{t(answerModeLabels[visible.answer_mode])}</strong>}
            {visible.answer_mode && <MarkdownEditorWidget config={visible}
              value={trial ?? visible.answer_template_md ?? ''} onChange={setTrial} />}
            {visible.answer_mode === 'mixed' && visible.max_attachments != null &&
              <p>{t('problems.attachmentsAllowed')}: {visible.max_attachments}</p>}
          </div>
        </section>
      </div>
    </div>
  );
}
