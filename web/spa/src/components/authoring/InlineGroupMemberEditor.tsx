import { useState } from 'react';
import { authoringApi } from '../../api/authoring';
import { useLocale } from '../../contexts/LocaleContext';
import type { GroupDraftMemberView, ObjectiveKind } from '../../types/api';
import { getQuestionTypeFromPluginId } from '../../utils/codingAuthoring';
import {
  buildDefaultChoiceOptions,
  deriveDefaultTitleFromMarkdown,
  nextOptionId,
  readObjectiveConfig,
  serializeObjectiveConfig,
  switchObjectiveKind,
  type ObjectiveKindCache,
} from '../../utils/objectiveAuthoring';

export interface InlineGroupMemberEditorProps {
  member: GroupDraftMemberView;
  onSaved: () => Promise<void>;
  onClose: () => void;
}

export function InlineGroupMemberEditor({
  member,
  onSaved,
  onClose,
}: InlineGroupMemberEditorProps) {
  const { t } = useLocale();
  const qType = getQuestionTypeFromPluginId(member.source_plugin_id);

  const [title, setTitle] = useState(member.source_title || '');
  const [statementMd, setStatementMd] = useState(member.source_statement_md || '');
  const [draftConfig, setDraftConfig] = useState<Record<string, unknown>>(
    member.source_draft_config ?? {},
  );
  const [kindCache, setKindCache] = useState<ObjectiveKindCache>({});
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const objCfg = qType === 'objective' ? readObjectiveConfig(draftConfig) : null;
  const objKind: ObjectiveKind = objCfg?.kind ?? 'single_choice';

  function updateObjective(updater: (cur: ReturnType<typeof readObjectiveConfig>) => ReturnType<typeof readObjectiveConfig>) {
    const next = updater(readObjectiveConfig(draftConfig));
    setDraftConfig(serializeObjectiveConfig(next));
  }

  async function handleSave() {
    setSaving(true);
    setError(null);
    try {
      const effectiveTitle =
        title.trim() ||
        deriveDefaultTitleFromMarkdown(statementMd) ||
        member.source_title ||
        'Untitled Inline Question';
      await authoringApi.updateDraft(member.source_problem_id, {
        title: effectiveTitle,
        statement_md: statementMd,
        draft_config: draftConfig,
        expected_draft_version: member.source_draft_version,
      });
      await onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div
      data-testid={`inline-member-editor-${member.member_id}`}
      style={{
        width: '100%',
        marginTop: '10px',
        padding: '12px',
        borderRadius: '8px',
        border: '1px solid var(--border)',
        background: 'var(--bg-muted, rgba(0,0,0,0.02))',
        display: 'flex',
        flexDirection: 'column',
        gap: '10px',
      }}
    >
      {error && <div className="alert alert-err">{error}</div>}

      <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
        <input
          type="text"
          className="input"
          style={{ flex: '1 1 220px', fontSize: '13.5px', fontWeight: 600 }}
          value={title}
          placeholder={t('problemGroup.inlineTitlePlaceholder')}
          onChange={(e) => setTitle(e.target.value)}
          data-testid={`inline-editor-title-${member.member_id}`}
        />

        {qType === 'objective' && (
          <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
            {(['single_choice', 'multi_choice', 'true_false', 'fill_blank'] as ObjectiveKind[]).map((k) => (
              <button
                key={k}
                type="button"
                className={`btn btn-xs ${objKind === k ? 'btn-primary' : ''}`}
                onClick={() => {
                  const switched = switchObjectiveKind(draftConfig, k, kindCache, statementMd);
                  setDraftConfig(switched.config);
                  setKindCache(switched.cache);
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
        onChange={(e) => setStatementMd(e.target.value)}
        data-testid={`inline-editor-stem-${member.member_id}`}
      />

      {qType === 'objective' && objCfg && (
        <>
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
              {(objCfg.blanks ?? [{ blank_id: 'blank_1', accepted_answers: [] }]).map((blank, bIdx) => (
                <div key={blank.blank_id} style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                  <span className="mono" style={{ fontSize: '12px' }}>{blank.blank_id}</span>
                  <input
                    type="text"
                    className="input"
                    style={{ flex: 1, fontSize: '12.5px', padding: '4px 8px' }}
                    value={blank.accepted_answers.join(' | ')}
                    onChange={(e) => {
                      const accepted = e.target.value
                        .split('|')
                        .map((s) => s.trim())
                        .filter(Boolean);
                      updateObjective((cur) => ({
                        ...cur,
                        kind: 'fill_blank',
                        blanks: (cur.blanks ?? [{ blank_id: 'blank_1', accepted_answers: [] }]).map((b, bi) =>
                          bi === bIdx ? { ...b, accepted_answers: accepted } : b,
                        ),
                      }));
                    }}
                  />
                </div>
              ))}
            </div>
          )}

          <textarea
            className="input"
            rows={2}
            placeholder={t('authoring.objective.explanationPlaceholder')}
            value={objCfg.explanation_md ?? ''}
            onChange={(e) =>
              updateObjective((cur) => ({
                ...cur,
                explanation_md: e.target.value,
              }))
            }
          />
        </>
      )}

      {qType === 'short_answer' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
          <textarea
            className="input"
            rows={2}
            placeholder={t('problemGroup.inlineReferenceSolutionPlaceholder')}
            value={typeof draftConfig.reference_solution === 'string' ? draftConfig.reference_solution : ''}
            onChange={(e) =>
              setDraftConfig((prev) => ({
                ...prev,
                reference_solution: e.target.value,
              }))
            }
            data-testid={`inline-editor-ref-${member.member_id}`}
          />
        </div>
      )}

      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
        <button type="button" className="btn btn-xs" disabled={saving} onClick={onClose}>
          {t('authoring.cancel')}
        </button>
        <button
          type="button"
          className="btn btn-primary btn-xs"
          disabled={saving}
          onClick={() => void handleSave()}
          data-testid={`inline-editor-save-${member.member_id}`}
        >
          {saving ? t('common.loading') : t('problemGroup.inlineSaveBtn')}
        </button>
      </div>
    </div>
  );
}
