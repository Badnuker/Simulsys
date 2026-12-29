import { useLayoutEffect, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { GroupDraftMemberView, ObjectiveKind } from '../../types/api';
import { getQuestionTypeFromPluginId } from '../../utils/codingAuthoring';
import { DraftImages } from './DraftImages';
import { SubjectiveEditor } from './SubjectiveEditor';
import { SubjectiveChecks } from './SubjectiveChecks';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';
import type { AttachmentLimits } from '../../utils/answerFiles';
import {
  buildDefaultChoiceOptions,
  extractBlankIdsFromMarkdown,
  nextBlankId,
  nextOptionId,
  readObjectiveConfig,
  removeBlankPlaceholderFromMarkdown,
  serializeObjectiveConfig,
  switchObjectiveKind,
  syncBlanksWithStatement,
  type ObjectiveDraftConfig,
  type ObjectiveKindCache,
} from '../../utils/objectiveAuthoring';

export interface InlineMemberDraft {
  title: string;
  statementMd: string;
  config: Record<string, unknown>;
  kindCache: ObjectiveKindCache;
  version?: number;
}

export interface InlineGroupMemberEditorProps {
  member: GroupDraftMemberView;
  draft?: InlineMemberDraft;
  issues?: SubjectiveIssue[];
  platform?: AttachmentLimits | null;
  locate?: { issue?: SubjectiveIssue };
  saveState: 'ready' | 'saving' | 'blocked';
  onChange: (change: Partial<InlineMemberDraft>, current: InlineMemberDraft) => void;
  onSave: (draft: InlineMemberDraft) => void;
  onClose: () => void;
}

export function InlineGroupMemberEditor({
  member,
  draft,
  issues = [],
  platform,
  locate,
  saveState,
  onChange: changeDraft,
  onSave,
  onClose,
}: InlineGroupMemberEditorProps) {
  const { t } = useLocale();
  const qType = getQuestionTypeFromPluginId(member.source_plugin_id);
  const [full, setFull] = useState(false);
  const [target, setTarget] = useState<{ issue: SubjectiveIssue }>();
  const save = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    if (!locate) return;
    if (locate.issue) setTarget({ issue: locate.issue });
    else {
      save.current?.focus({ preventScroll: true });
      save.current?.scrollIntoView?.({ block: 'center' });
    }
  }, [locate]);

  const current: InlineMemberDraft = draft ?? {
    title: member.source_title,
    statementMd: member.source_statement_md ?? '',
    config: member.source_draft_config ?? {},
    version: member.source_draft_version,
    kindCache: {},
  };
  const { title, statementMd, config: draftConfig, kindCache } = current;
  const stemRef = useRef<HTMLTextAreaElement>(null);
  const objCfg = qType === 'objective' ? readObjectiveConfig(draftConfig) : null;
  const objKind = objCfg?.kind;
  const onChange = (change: Partial<InlineMemberDraft>) => changeDraft(change, current);

  const referenced = new Set(objKind === 'fill_blank' ? extractBlankIdsFromMarkdown(statementMd) : []);

  function updateObjective(updater: (cur: ObjectiveDraftConfig) => ObjectiveDraftConfig) {
    if (!objCfg) return;
    onChange({ ...current, config: serializeObjectiveConfig(updater(objCfg)) });
  }

  function changeStem(next: string) {
    if (objCfg?.kind === 'fill_blank') {
      const synced = syncBlanksWithStatement(next, objCfg.blanks ?? []);
      if (synced.changed) {
        onChange({ ...current, statementMd: next, config: serializeObjectiveConfig({ ...objCfg, blanks: synced.blanks }) });
        return;
      }
    }
    onChange({ ...current, statementMd: next });
  }

  function insertBlank(id = nextBlankId(objCfg?.blanks ?? [])) {
    const start = stemRef.current?.selectionStart ?? statementMd.length;
    const end = stemRef.current?.selectionEnd ?? start;
    changeStem(`${statementMd.slice(0, start)}{{${id}}}${statementMd.slice(end)}`);
  }

  return (
    <fieldset
      data-testid={`inline-member-editor-${member.member_id}`}
      className="inline-member-editor" data-full={full}
      onKeyDown={event => {
        if (event.key === 'Escape') setFull(false);
        if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 's') {
          event.preventDefault();
          event.stopPropagation();
          if (saveState === 'ready') onSave(current);
        }
      }}
      style={{
        width: '100%',
        minWidth: 0,
        margin: 0,
        padding: '12px',
        borderRadius: '8px',
        border: '1px solid var(--border)',
        background: full ? 'var(--bg)' : 'var(--bg-muted, rgba(0,0,0,0.02))',
        display: 'flex',
        flexDirection: 'column',
        gap: '10px',
      }}
    >
      {qType === 'subjective' ? (
        <DraftImages id={member.source_problem_id} statement={statementMd} config={draftConfig}>
          <div className="subjective-row subjective-controls">
            <strong>{title || t('authoring.subjective.untitled')}</strong>
            <button type="button" className="btn btn-sm" aria-expanded={full} onClick={() => setFull(!full)}>
              {t(full ? 'problemGroup.compactEditor' : 'problemGroup.expandEditor')}
            </button>
          </div>
          <SubjectiveChecks issues={issues} onLocate={issue => setTarget({ issue })} />
          <SubjectiveEditor title={title} statementMd={statementMd} config={draftConfig}
            issues={issues} platform={platform} target={target}
            onTitleChange={title => onChange({ title })}
            onStatementChange={statementMd => onChange({ statementMd })}
            onConfigChange={config => onChange({ config })} />
        </DraftImages>
      ) : <>
      <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
        <input
          type="text"
          className="input"
          style={{ flex: '1 1 220px', fontSize: '13.5px', fontWeight: 600 }}
          value={title}
          placeholder={t('problemGroup.inlineTitlePlaceholder')}
          onChange={(e) => onChange({ ...current, title: e.target.value })}
          data-testid={`inline-editor-title-${member.member_id}`}
        />

        {qType === 'objective' && (
          <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
            {(['single_choice', 'multi_choice', 'true_false', 'fill_blank'] as ObjectiveKind[]).map((k) => (
              <button
                key={k}
                type="button"
                aria-pressed={objKind === k}
                className={`btn btn-xs ${objKind === k ? 'btn-primary' : ''}`}
                onClick={() => {
                  if (objCfg?.kind === k) return;
                  const switched = switchObjectiveKind(draftConfig, k, kindCache, statementMd);
                  onChange({ ...current, config: switched.config, kindCache: switched.cache });
                }}
              >
                {k === 'single_choice'
                  ? t('authoring.objective.kindSingleChoice')
                  : k === 'multi_choice'
                    ? t('authoring.objective.kindMultiChoice')
                    : k === 'true_false'
                      ? t('authoring.objective.kindTrueFalse')
                      : t('authoring.objective.kindFillBlank')}
              </button>
            ))}
          </div>
        )}
      </div>

      <textarea
        className="input mono"
        rows={3}
        placeholder={t('problemGroup.inlineStemPlaceholder')}
        value={statementMd}
        ref={stemRef}
        onChange={(e) => changeStem(e.target.value)}
        data-testid={`inline-editor-stem-${member.member_id}`}
      />

      {qType === 'objective' && objCfg && (
        <>
          {!objKind && <div className="alert">{t('authoring.objective.selectKindPrompt')}</div>}
          {(objKind === 'single_choice' || objKind === 'multi_choice') && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
              {(objCfg.options ?? buildDefaultChoiceOptions()).map((opt, idx) => {
                const isAnswer =
                  objKind === 'single_choice'
                    ? objCfg.answer_key === opt.option_id
                    : Array.isArray(objCfg.answer_key) && objCfg.answer_key.includes(opt.option_id);
                return (
                  <div key={opt.option_id} style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                    <input
                      type={objKind === 'single_choice' ? 'radio' : 'checkbox'}
                      name={`inline-ans-${member.member_id}`}
                      aria-label={t('authoring.objective.markCorrectAria', { letter: String.fromCharCode(65 + idx) })}
                      checked={isAnswer}
                      onChange={() => {
                        updateObjective((cur) => {
                          if (objKind === 'single_choice') {
                            return { ...cur, kind: 'single_choice', answer_key: opt.option_id };
                          }
                          const arr = Array.isArray(cur.answer_key) ? cur.answer_key : [];
                          const nextArr = arr.includes(opt.option_id)
                            ? arr.filter((id) => id !== opt.option_id)
                            : [...arr, opt.option_id];
                          return { ...cur, kind: 'multi_choice', answer_key: nextArr };
                        });
                      }}
                    />
                    <span className="mono" style={{ fontSize: '12px', fontWeight: 600 }}>
                      {String.fromCharCode(65 + idx)}.
                    </span>
                    <input
                      type="text"
                      className="input"
                      style={{ flex: 1, fontSize: '13px', padding: '4px 8px' }}
                      value={opt.content_md}
                      data-testid={`inline-option-${member.member_id}-${opt.option_id}`}
                      onChange={(e) => {
                        const val = e.target.value;
                        updateObjective((cur) => ({
                          ...cur,
                          options: (cur.options ?? buildDefaultChoiceOptions()).map((o) =>
                            o.option_id === opt.option_id ? { ...o, content_md: val } : o,
                          ),
                        }));
                      }}
                    />
                    <button type="button" className="btn btn-xs" onClick={() => updateObjective((cur) => ({
                      ...cur,
                      options: (cur.options ?? buildDefaultChoiceOptions()).filter((o) => o.option_id !== opt.option_id),
                      answer_key: Array.isArray(cur.answer_key)
                        ? cur.answer_key.filter((id) => id !== opt.option_id)
                        : cur.answer_key === opt.option_id ? undefined : cur.answer_key,
                    }))}>
                      {t('authoring.objective.removeOption')}
                    </button>
                  </div>
                );
              })}
              <div>
                <button
                  type="button"
                  className="btn btn-xs"
                  onClick={() =>
                    updateObjective((cur) => {
                      const opts = cur.options ?? buildDefaultChoiceOptions();
                      return {
                        ...cur,
                        options: [...opts, { option_id: nextOptionId(opts), content_md: '' }],
                      };
                    })
                  }
                >
                  + {t('authoring.objective.addOption')}
                </button>
              </div>
            </div>
          )}

          {objKind === 'true_false' && (
            <div style={{ display: 'flex', gap: '8px' }}>
              {[true, false].map((val) => (
                <button
                  key={String(val)}
                  type="button"
                  className={`btn btn-xs ${objCfg.answer_key === val ? 'btn-primary' : ''}`}
                  onClick={() => updateObjective((cur) => ({ ...cur, kind: 'true_false', answer_key: val }))}
                >
                  {val ? t('widgets.trueOption') : t('widgets.falseOption')}
                </button>
              ))}
            </div>
          )}

          {objKind === 'fill_blank' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
              <div>
                <button type="button" className="btn btn-xs" onClick={() => insertBlank()}
                  data-testid={`inline-insert-blank-${member.member_id}`}>
                  {t('authoring.objective.insertBlankBtn')}
                </button>
              </div>
              {!objCfg.blanks?.length && <span>{t('authoring.objective.blanksEmptyHint')}</span>}
              {objCfg.blanks?.map((blank, bIdx) => (
                <div key={blank.blank_id} style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                  <span className="mono" style={{ fontSize: '12px' }}>{blank.blank_id}</span>
                  {!referenced.has(blank.blank_id) && (
                    <>
                      <span className="badge badge-warn">{t('authoring.objective.blankUnreferencedBadge')}</span>
                      <button type="button" className="btn btn-xs" onClick={() => insertBlank(blank.blank_id)}>
                        {t('authoring.objective.insertExistingBlankBtn')}
                      </button>
                    </>
                  )}
                  <input
                    type="text"
                    className="input"
                    style={{ flex: 1, fontSize: '12.5px', padding: '4px 8px' }}
                    defaultValue={blank.accepted_answers.join(' | ')}
                    aria-label={`${t('authoring.objective.acceptedAnswersLabel')} ${blank.blank_id}`}
                    placeholder={t('groupTry.acceptedAnswers')}
                    data-testid={`inline-blank-${member.member_id}-${blank.blank_id}`}
                    onChange={(e) => {
                      const accepted = e.target.value
                        .split('|')
                        .map((s) => s.trim())
                        .filter(Boolean);
                      updateObjective((cur) => ({
                        ...cur,
                        kind: 'fill_blank',
                        blanks: cur.blanks?.map((b, bi) => bi === bIdx ? { ...b, accepted_answers: accepted } : b),
                      }));
                    }}
                  />
                  <button type="button" className="btn btn-xs" onClick={() => onChange({
                    ...current,
                    statementMd: removeBlankPlaceholderFromMarkdown(statementMd, blank.blank_id),
                    config: serializeObjectiveConfig({
                      ...objCfg,
                      blanks: objCfg.blanks?.filter((b) => b.blank_id !== blank.blank_id),
                    }),
                  })}>
                    {t('authoring.objective.removeOption')}
                  </button>
                </div>
              ))}
            </div>
          )}

          <textarea
            className="input"
            rows={2}
            aria-label={t('authoring.objective.explanationTitle')}
            placeholder={t('authoring.objective.explanationPlaceholder')}
            value={objCfg.explanation_md ?? ''}
            onChange={(e) => onChange({ ...current, config: { ...draftConfig, explanation_md: e.target.value } })}
          />
        </>
      )}

      </>}

      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
        <button type="button" className="btn btn-xs" disabled={saveState === 'saving'} onClick={onClose}>
          {t('authoring.cancel')}
        </button>
        <button
          type="button"
          className="btn btn-primary btn-xs"
          ref={save}
          disabled={saveState !== 'ready'}
          onClick={() => onSave(current)}
          data-testid={`inline-editor-save-${member.member_id}`}
        >
          {saveState === 'saving' ? t('common.loading') : t('problemGroup.inlineSaveBtn')}
        </button>
      </div>
    </fieldset>
  );
}
