import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type {
  ObjectiveKind,
  ObjectiveOption,
  ObjectivePartialCreditMode,
} from '../../types/api';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import {
  buildDefaultBlank,
  deriveDefaultTitleFromMarkdown,
  extractBlankIdsFromMarkdown,
  isAutoTitleEligible,
  nextBlankId,
  nextOptionId,
  objectiveAnswerIdentity,
  readObjectiveConfig,
  removeBlankPlaceholderFromMarkdown,
  reorderArray,
  serializeObjectiveConfig,
  simulateObjectiveGrade,
  switchObjectiveKind,
  syncBlanksWithStatement,
  type ObjectiveBlankAuthoring,
  type ObjectiveDraftConfig,
  type ObjectiveKindCache,
} from '../../utils/objectiveAuthoring';
import type { StudentVisibilityProjection } from '../../utils/studentVisibility';
import { AnswerInputRenderer } from '../widgets/AnswerInputRenderer';
import { FillBlankStaticStem } from '../widgets/FillBlankInlineStem';
import { ObjectiveGradeCard } from '../widgets/ObjectiveGradeCard';
import { SafeMarkdown } from '../widgets/SafeMarkdown';

export interface ObjectiveProblemWorkbenchProps {
  title: string;
  slug: string;
  visibility: 'public' | 'private';
  statementMd: string;
  configObj: Record<string, unknown>;
  configJsonText: string;
  studentPreview: StudentVisibilityProjection;
  schemaErrors: SchemaValidationError[];
  onTitleChange: (next: string) => void;
  onSlugChange: (next: string) => void;
  onVisibilityChange: (next: 'public' | 'private') => void;
  onStatementChange: (next: string) => void;
  onConfigChange: (next: Record<string, unknown>) => void;
}

const objectiveUI = { answer_input: { widget: 'form', layout: 'objective_item' } };
const emptyAnswer: Record<string, unknown> = {};

function optionLetter(index: number): string {
  if (index >= 0 && index < 26) {
    return String.fromCharCode(65 + index);
  }
  return String(index + 1);
}

export function ObjectiveProblemWorkbench({
  title,
  slug,
  visibility,
  statementMd,
  configObj,
  configJsonText,
  studentPreview,
  schemaErrors,
  onTitleChange,
  onSlugChange,
  onVisibilityChange,
  onStatementChange,
  onConfigChange,
}: ObjectiveProblemWorkbenchProps) {
  const { t } = useLocale();
  const cfg = useMemo(() => readObjectiveConfig(configObj), [configObj]);
  const workbenchId = useId();
  const identity = useMemo(() => objectiveAnswerIdentity(statementMd, cfg), [statementMd, cfg]);

  const [mobileTab, setMobileTab] = useState<'edit' | 'preview'>('edit');
  const [previewMode, setPreviewMode] = useState<'solving' | 'graded'>('solving');
  const [trial, setTrial] = useState<{ identity: string; answer: Record<string, unknown> } | null>(null);
  const [previewReset, setPreviewReset] = useState(false);
  const staleTrial = trial !== null && trial.identity !== identity;
  const previewAnswer = trial && !staleTrial ? trial.answer : emptyAnswer;

  useEffect(() => {
    if (!staleTrial) return;
    setTrial(null);
    setPreviewReset(true);
    setPreviewMode('solving');
  }, [staleTrial]);

  function updateTrial(answer: Record<string, unknown>) {
    setTrial(Object.keys(answer).length > 0 ? { identity, answer } : null);
    setPreviewReset(false);
  }
  const [explanationOpen, setExplanationOpen] = useState<boolean>(
    Boolean(cfg.explanation_md && cfg.explanation_md.trim().length > 0),
  );
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [dragOptionIndex, setDragOptionIndex] = useState<number | null>(null);
  const [blankChipDrafts, setBlankChipDrafts] = useState<Record<string, string>>({});

  const kindCacheRef = useRef<ObjectiveKindCache>({});
  const lastAutoTitleRef = useRef<string>(deriveDefaultTitleFromMarkdown(statementMd));
  const stemRef = useRef<HTMLTextAreaElement | null>(null);
  const optionInputRefs = useRef<Record<string, HTMLInputElement | null>>({});
  const pendingFocusOptionIdRef = useRef<string | null>(null);

  useEffect(() => {
    const focusId = pendingFocusOptionIdRef.current;
    if (focusId && optionInputRefs.current[focusId]) {
      optionInputRefs.current[focusId]?.focus();
      pendingFocusOptionIdRef.current = null;
    }
  }, [cfg.options]);

  const hasCustomWeights = useMemo(
    () => Boolean(cfg.blanks?.some((b) => typeof b.weight === 'number')),
    [cfg.blanks],
  );

  const detectedBlankIdSet = useMemo(
    () => new Set(cfg.kind === 'fill_blank' ? extractBlankIdsFromMarkdown(statementMd) : []),
    [cfg.kind, statementMd],
  );

  const simulatedGrade = useMemo(
    () => previewMode === 'graded' && !staleTrial ? simulateObjectiveGrade(configObj, previewAnswer) : null,
    [configObj, previewAnswer, previewMode, staleTrial],
  );

  const previewPublicConfig = useMemo<Record<string, unknown>>(() => {
    if (studentPreview.projected && typeof studentPreview.projected.kind === 'string') {
      return studentPreview.projected;
    }
    if (!cfg.kind) return {};
    const out: Record<string, unknown> = { kind: cfg.kind };
    if (typeof cfg.points === 'number') out.points = cfg.points;
    if (cfg.options) out.options = cfg.options;
    if (cfg.partial_credit_mode) out.partial_credit_mode = cfg.partial_credit_mode;
    if (cfg.blanks) {
      out.blanks = cfg.blanks.map(({ blank_id, label, weight, case_insensitive, trim_whitespace }) => ({
        blank_id,
        ...(label ? { label } : {}),
        ...(typeof weight === 'number' ? { weight } : {}),
        ...(typeof case_insensitive === 'boolean' ? { case_insensitive } : {}),
        ...(typeof trim_whitespace === 'boolean' ? { trim_whitespace } : {}),
      }));
    }
    return out;
  }, [cfg, studentPreview]);

  function commitConfig(patch: (prev: ObjectiveDraftConfig) => ObjectiveDraftConfig) {
    const next = patch(cfg);
    onConfigChange(serializeObjectiveConfig(next));
  }

  function handleKindSwitch(targetKind: ObjectiveKind) {
    if (cfg.kind === targetKind) return;
    const result = switchObjectiveKind(configObj, targetKind, kindCacheRef.current, statementMd);
    kindCacheRef.current = result.cache;
    onConfigChange(result.config);
  }

  function handleStemChange(nextStatement: string, skipAutoBlankSync = false) {
    onStatementChange(nextStatement);
    if (isAutoTitleEligible(title, lastAutoTitleRef.current)) {
      const derived = deriveDefaultTitleFromMarkdown(nextStatement);
      lastAutoTitleRef.current = derived;
      if (derived) {
        onTitleChange(derived);
      }
    }
    if (!skipAutoBlankSync && cfg.kind === 'fill_blank') {
      const synced = syncBlanksWithStatement(nextStatement, cfg.blanks ?? []);
      if (synced.changed) {
        commitConfig((prev) => ({ ...prev, blanks: synced.blanks }));
      }
    }
  }

  function handleTitleInputChange(nextTitle: string) {
    if (nextTitle.trim() === '') {
      lastAutoTitleRef.current = '';
    }
    onTitleChange(nextTitle);
  }

  function handleInsertBlank(reuseBlankId?: string) {
    const blanks = cfg.blanks ?? [];
    const unreferenced = blanks.find((b) => !detectedBlankIdSet.has(b.blank_id));
    const targetId = reuseBlankId ?? unreferenced?.blank_id ?? nextBlankId(blanks);
    const placeholder = `{{${targetId}}}`;
    const el = stemRef.current;
    let nextStatement: string;
    if (el && typeof el.selectionStart === 'number' && typeof el.selectionEnd === 'number') {
      const start = el.selectionStart;
      const end = el.selectionEnd;
      nextStatement = `${statementMd.slice(0, start)}${placeholder}${statementMd.slice(end)}`;
    } else {
      nextStatement = statementMd ? `${statementMd} ${placeholder}` : placeholder;
    }
    handleStemChange(nextStatement, true);
    commitConfig((prev) => {
      const existing = prev.blanks ?? [];
      if (existing.some((b) => b.blank_id === targetId)) {
        const synced = syncBlanksWithStatement(nextStatement, existing);
        return { ...prev, blanks: synced.blanks };
      }
      const synced = syncBlanksWithStatement(nextStatement, [...existing, buildDefaultBlank(targetId)]);
      return { ...prev, blanks: synced.blanks };
    });
  }

  function handleRemoveBlank(blankId: string) {
    const nextStatement = removeBlankPlaceholderFromMarkdown(statementMd, blankId);
    if (nextStatement !== statementMd) {
      handleStemChange(nextStatement, true);
    }
    commitConfig((prev) => ({
      ...prev,
      blanks: (prev.blanks ?? []).filter((b) => b.blank_id !== blankId),
    }));
  }

  function handleAddOption(afterIndex?: number) {
    const currentOpts = cfg.options ?? [];
    const newId = nextOptionId(currentOpts);
    const newOpt: ObjectiveOption = { option_id: newId, content_md: '' };
    const nextOpts = currentOpts.slice();
    if (afterIndex !== undefined && afterIndex >= 0 && afterIndex < nextOpts.length) {
      nextOpts.splice(afterIndex + 1, 0, newOpt);
    } else {
      nextOpts.push(newOpt);
    }
    pendingFocusOptionIdRef.current = newId;
    commitConfig((prev) => ({ ...prev, options: nextOpts }));
  }

  function handleUpdateOptionText(optionId: string, contentMd: string) {
    commitConfig((prev) => ({
      ...prev,
      options: (prev.options ?? []).map((o) =>
        o.option_id === optionId ? { ...o, content_md: contentMd } : o,
      ),
    }));
  }

  function handleRemoveOption(optionId: string) {
    commitConfig((prev) => {
      const nextOpts = (prev.options ?? []).filter((o) => o.option_id !== optionId);
      let nextKey = prev.answer_key;
      if (prev.kind === 'single_choice' && nextKey === optionId) {
        nextKey = nextOpts[0]?.option_id ?? '';
      } else if (prev.kind === 'multi_choice' && Array.isArray(nextKey)) {
        nextKey = nextKey.filter((id) => id !== optionId);
      }
      return { ...prev, options: nextOpts, answer_key: nextKey };
    });
  }

  function handleReorderOption(fromIdx: number, toIdx: number) {
    commitConfig((prev) => ({
      ...prev,
      options: reorderArray(prev.options ?? [], fromIdx, toIdx),
    }));
  }

  function handleToggleCorrectOption(optionId: string) {
    if (cfg.kind === 'single_choice') {
      commitConfig((prev) => ({ ...prev, answer_key: optionId }));
      return;
    }
    if (cfg.kind === 'multi_choice') {
      const current = Array.isArray(cfg.answer_key) ? cfg.answer_key : [];
      const next = current.includes(optionId)
        ? current.filter((id) => id !== optionId)
        : [...current, optionId];
      commitConfig((prev) => ({ ...prev, answer_key: next }));
    }
  }

  function updateBlank(blankId: string, updater: (blank: ObjectiveBlankAuthoring) => ObjectiveBlankAuthoring) {
    commitConfig((prev) => ({
      ...prev,
      blanks: (prev.blanks ?? []).map((b) => (b.blank_id === blankId ? updater(b) : b)),
    }));
  }

  function handleAddAcceptedAnswer(blankId: string) {
    const raw = (blankChipDrafts[blankId] ?? '').trim();
    if (!raw) return;
    updateBlank(blankId, (b) => ({
      ...b,
      accepted_answers: b.accepted_answers.includes(raw)
        ? b.accepted_answers
        : [...b.accepted_answers, raw],
    }));
    setBlankChipDrafts((prev) => ({ ...prev, [blankId]: '' }));
  }

  function handleToggleWeightMode(custom: boolean) {
    commitConfig((prev) => ({
      ...prev,
      blanks: (prev.blanks ?? []).map((b) => {
        if (custom) {
          return { ...b, weight: typeof b.weight === 'number' && b.weight > 0 ? b.weight : 1 };
        }
        const copy = { ...b };
        delete copy.weight;
        return copy;
      }),
    }));
  }

  const kindOptions: { kind: ObjectiveKind; label: string }[] = [
    { kind: 'single_choice', label: t('authoring.objective.kindSingleChoice') },
    { kind: 'multi_choice', label: t('authoring.objective.kindMultiChoice') },
    { kind: 'true_false', label: t('authoring.objective.kindTrueFalse') },
    { kind: 'fill_blank', label: t('authoring.objective.kindFillBlank') },
  ];

  const partialModes: { mode: ObjectivePartialCreditMode; label: string }[] = [
    { mode: 'none', label: t('widgets.partialCreditNone') },
    { mode: 'proportional', label: t('widgets.partialCreditProportional') },
    { mode: 'half_credit', label: t('widgets.partialCreditHalf') },
  ];

  return (
    <div data-testid="objective-authoring-workbench" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
      {/* Narrow-viewport Edit / Preview tab switcher */}
      <div className="obj-wb-mobile-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={mobileTab === 'edit'}
          data-testid="objective-mobile-tab-edit"
          className={`btn btn-sm${mobileTab === 'edit' ? ' btn-primary' : ''}`}
          onClick={() => setMobileTab('edit')}
        >
          {t('authoring.objective.mobileTabEdit')}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={mobileTab === 'preview'}
          data-testid="objective-mobile-tab-preview"
          className={`btn btn-sm${mobileTab === 'preview' ? ' btn-primary' : ''}`}
          onClick={() => setMobileTab('preview')}
        >
          {t('authoring.objective.mobileTabPreview')}
        </button>
      </div>

      <div className="obj-wb-split" data-mobile-tab={mobileTab}>
        {/* Left Pane: Native Objective Editor */}
        <section className="card obj-wb-editor-pane">
          <div className="card-head">
            <div className="obj-wb-segmented" role="group" aria-label={t('authoring.fieldPlugin')}>
              {kindOptions.map((opt) => (
                <button
                  key={opt.kind}
                  type="button"
                  data-testid={`objective-kind-${opt.kind}`}
                  aria-pressed={cfg.kind === opt.kind}
                  onClick={() => handleKindSwitch(opt.kind)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
            <span style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
              {t('authoring.objective.shortcutSaveHint')}
            </span>
          </div>

          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
            {schemaErrors.length > 0 && (
              <div className="alert alert-warn" data-testid="authoring-schema-errors">
                <div style={{ fontWeight: 700, marginBottom: '4px' }}>
                  {t('authoring.schemaErrorsTitle')}
                </div>
                <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '13px' }}>
                  {schemaErrors.map((err, i) => (
                    <li key={`${err.path}-${i}`}>
                      <code className="mono">{err.field}</code>: {err.message}
                    </li>
                  ))}
                </ul>
              </div>
            )}

            {/* Title & Points Row */}
            <div style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr) 120px', gap: '12px' }}>
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.fieldTitle')}
                </div>
                <input
                  type="text"
                  className="input"
                  data-testid="objective-title-input"
                  value={title}
                  onChange={(e) => handleTitleInputChange(e.target.value)}
                />
                <div style={{ fontSize: '11.5px', color: 'var(--text-soft)', marginTop: '3px' }}>
                  {t('authoring.objective.titleAutoHint')}
                </div>
              </label>

              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.objective.pointsLabel')}
                </div>
                <input
                  type="number"
                  min={0.5}
                  step="any"
                  className="input mono"
                  data-testid="objective-points-input"
                  value={typeof cfg.points === 'number' ? String(cfg.points) : ''}
                  placeholder="1"
                  onChange={(e) => {
                    const raw = e.target.value;
                    commitConfig((prev) => {
                      const next = { ...prev };
                      if (raw === '') {
                        delete next.points;
                      } else {
                        const num = Number(raw);
                        if (!Number.isNaN(num)) next.points = num;
                      }
                      return next;
                    });
                  }}
                />
              </label>
            </div>

            {/* Question Stem (statement_md) */}
            <div>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: '8px',
                  marginBottom: '6px',
                }}
              >
                <label htmlFor={`${workbenchId}-stem`} style={{ fontSize: '13px', fontWeight: 700 }}>
                  {t('authoring.objective.stemLabel')}
                </label>
                {cfg.kind === 'fill_blank' && (
                  <button
                    type="button"
                    className="btn btn-xs btn-primary"
                    data-testid="objective-insert-blank-btn"
                    onClick={() => handleInsertBlank()}
                  >
                    + {t('authoring.objective.insertBlankBtn')}
                  </button>
                )}
              </div>
              <textarea
                id={`${workbenchId}-stem`}
                ref={stemRef}
                className="input mono"
                data-testid="objective-stem-input"
                rows={4}
                placeholder={t('authoring.objective.stemPlaceholder')}
                value={statementMd}
                onChange={(e) => handleStemChange(e.target.value)}
              />
            </div>

            {/* Empty / Uninitialized Kind State (Schema Fidelity: no fabricated defaults) */}
            {!cfg.kind && (
              <div className="alert" data-testid="objective-blank-config-prompt">
                {t('authoring.objective.selectKindPrompt')}
              </div>
            )}

            {/* Single Choice & Multiple Choice Interactive Options */}
            {(cfg.kind === 'single_choice' || cfg.kind === 'multi_choice') && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: '8px',
                    flexWrap: 'wrap',
                  }}
                >
                  <div style={{ fontSize: '13px', fontWeight: 700 }}>
                    {t('authoring.objective.optionsTitle')}
                  </div>
                  <span style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                    {cfg.kind === 'single_choice'
                      ? t('authoring.objective.optionsHintSingle')
                      : t('authoring.objective.optionsHintMulti')}
                  </span>
                </div>

                <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                  {(cfg.options ?? []).map((opt, idx) => {
                    const isCorrect =
                      cfg.kind === 'single_choice'
                        ? cfg.answer_key === opt.option_id
                        : Array.isArray(cfg.answer_key) && cfg.answer_key.includes(opt.option_id);
                    const letter = optionLetter(idx);
                    return (
                      <div
                        key={opt.option_id}
                        draggable
                        data-testid={`objective-option-row-${opt.option_id}`}
                        onDragStart={() => setDragOptionIndex(idx)}
                        onDragOver={(e) => e.preventDefault()}
                        onDrop={() => {
                          if (dragOptionIndex !== null && dragOptionIndex !== idx) {
                            handleReorderOption(dragOptionIndex, idx);
                          }
                          setDragOptionIndex(null);
                        }}
                        onDragEnd={() => setDragOptionIndex(null)}
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          gap: '8px',
                          padding: '8px 10px',
                          borderRadius: 'var(--radius-sm)',
                          border: `1px solid ${isCorrect ? 'var(--ok-border)' : 'var(--border)'}`,
                          background: isCorrect ? 'var(--ok-bg)' : 'var(--surface-subtle)',
                        }}
                      >
                        <input
                          type={cfg.kind === 'single_choice' ? 'radio' : 'checkbox'}
                          name={`${workbenchId}-answer-key`}
                          data-testid={`objective-answer-toggle-${opt.option_id}`}
                          aria-label={t('authoring.objective.markCorrectAria', { letter })}
                          checked={isCorrect}
                          onChange={() => handleToggleCorrectOption(opt.option_id)}
                          style={{ cursor: 'pointer', flexShrink: 0 }}
                        />
                        <span
                          className={`badge mono${isCorrect ? ' badge-ok' : ''}`}
                          style={{ flexShrink: 0, cursor: 'grab' }}
                        >
                          {letter}
                        </span>
                        <input
                          ref={(node) => {
                            optionInputRefs.current[opt.option_id] = node;
                          }}
                          type="text"
                          className="input"
                          data-testid={`objective-option-input-${opt.option_id}`}
                          placeholder={t('authoring.objective.optionPlaceholder', { letter })}
                          value={opt.content_md}
                          onChange={(e) => handleUpdateOptionText(opt.option_id, e.target.value)}
                          onKeyDown={(e) => {
                            if (e.key === 'Enter' && !e.shiftKey) {
                              e.preventDefault();
                              handleAddOption(idx);
                            }
                          }}
                          style={{ flex: 1, minWidth: 0, background: 'var(--surface)' }}
                        />
                        <div style={{ display: 'flex', gap: '4px', flexShrink: 0 }}>
                          <button
                            type="button"
                            className="btn btn-xs"
                            disabled={idx === 0}
                            title={t('authoring.objective.moveUp')}
                            onClick={() => handleReorderOption(idx, idx - 1)}
                          >
                            &uarr;
                          </button>
                          <button
                            type="button"
                            className="btn btn-xs"
                            disabled={idx === (cfg.options?.length ?? 0) - 1}
                            title={t('authoring.objective.moveDown')}
                            onClick={() => handleReorderOption(idx, idx + 1)}
                          >
                            &darr;
                          </button>
                          <button
                            type="button"
                            className="btn btn-xs btn-danger"
                            disabled={(cfg.options?.length ?? 0) <= 2}
                            onClick={() => handleRemoveOption(opt.option_id)}
                          >
                            {t('authoring.objective.removeOption')}
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>

                <div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    data-testid="objective-add-option-btn"
                    onClick={() => handleAddOption()}
                  >
                    + {t('authoring.objective.addOption')}
                  </button>
                </div>

                {/* Multi-choice 3-tier Partial Credit Policy */}
                {cfg.kind === 'multi_choice' && (
                  <div
                    style={{
                      padding: '12px 14px',
                      borderRadius: 'var(--radius-sm)',
                      border: '1px solid var(--border)',
                      background: 'var(--surface-subtle)',
                      display: 'flex',
                      flexDirection: 'column',
                      gap: '8px',
                    }}
                  >
                    <div style={{ fontSize: '13px', fontWeight: 700 }}>
                      {t('authoring.objective.partialCreditTitle')}
                    </div>
                    <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                      {partialModes.map((pm) => {
                        const active = (cfg.partial_credit_mode ?? 'none') === pm.mode;
                        return (
                          <button
                            key={pm.mode}
                            type="button"
                            data-testid={`objective-partial-${pm.mode}`}
                            className={`btn btn-sm${active ? ' btn-primary' : ''}`}
                            onClick={() =>
                              commitConfig((prev) => ({ ...prev, partial_credit_mode: pm.mode }))
                            }
                          >
                            {pm.label}
                          </button>
                        );
                      })}
                    </div>
                    <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                      {t('authoring.objective.partialCreditHint')}
                    </div>
                  </div>
                )}
              </div>
            )}

            {/* True / False Two Large Cards */}
            {cfg.kind === 'true_false' && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                <div style={{ fontSize: '13px', fontWeight: 700 }}>
                  {t('authoring.objective.trueFalseTitle')}
                </div>
                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: '12px' }}>
                  {[
                    { val: true, label: t('widgets.trueOption'), testId: 'objective-tf-card-true' },
                    { val: false, label: t('widgets.falseOption'), testId: 'objective-tf-card-false' },
                  ].map((item) => {
                    const selected = cfg.answer_key === item.val;
                    return (
                      <button
                        key={item.testId}
                        type="button"
                        data-testid={item.testId}
                        aria-pressed={selected}
                        onClick={() => commitConfig((prev) => ({ ...prev, answer_key: item.val }))}
                        style={{
                          padding: '18px 16px',
                          borderRadius: 'var(--radius)',
                          border: `2px solid ${selected ? 'var(--ok-border)' : 'var(--border)'}`,
                          background: selected ? 'var(--ok-bg)' : 'var(--surface-subtle)',
                          color: selected ? 'var(--ok)' : 'var(--text)',
                          fontWeight: 700,
                          fontSize: '15px',
                          cursor: 'pointer',
                        }}
                      >
                        {item.label}
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {/* Fill-in-the-Blank Editor */}
            {cfg.kind === 'fill_blank' && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: '8px',
                    flexWrap: 'wrap',
                  }}
                >
                  <div style={{ fontSize: '13px', fontWeight: 700 }}>
                    {t('authoring.objective.blanksTitle')}
                  </div>
                  <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                    <button
                      type="button"
                      className={`btn btn-xs${!hasCustomWeights ? ' btn-primary' : ''}`}
                      onClick={() => handleToggleWeightMode(false)}
                    >
                      {t('authoring.objective.weightModeEqual')}
                    </button>
                    <button
                      type="button"
                      className={`btn btn-xs${hasCustomWeights ? ' btn-primary' : ''}`}
                      onClick={() => handleToggleWeightMode(true)}
                    >
                      {t('authoring.objective.weightModeCustom')}
                    </button>
                  </div>
                </div>

                {(cfg.blanks ?? []).length === 0 ? (
                  <div
                    data-testid="objective-blanks-empty"
                    style={{
                      padding: '16px',
                      borderRadius: 'var(--radius-sm)',
                      border: '1px dashed var(--border-strong, var(--border))',
                      background: 'var(--surface-subtle)',
                      display: 'flex',
                      flexDirection: 'column',
                      alignItems: 'flex-start',
                      gap: '10px',
                    }}
                  >
                    <div style={{ fontSize: '13px', color: 'var(--text-muted)' }}>
                      {t('authoring.objective.blanksEmptyHint')}
                    </div>
                    <button
                      type="button"
                      className="btn btn-sm btn-primary"
                      data-testid="objective-add-blank-btn"
                      onClick={() => handleInsertBlank()}
                    >
                      + {t('authoring.objective.insertBlankBtn')}
                    </button>
                  </div>
                ) : (
                  <>
                    <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                      {(cfg.blanks ?? []).map((blank, idx) => {
                        const isReferenced = detectedBlankIdSet.has(blank.blank_id);
                        return (
                          <div
                            key={blank.blank_id}
                            data-testid={`objective-blank-card-${blank.blank_id}`}
                            style={{
                              padding: '12px 14px',
                              borderRadius: 'var(--radius-sm)',
                              border: `1px solid ${isReferenced ? 'var(--border)' : 'var(--warn)'}`,
                              background: 'var(--surface-subtle)',
                              display: 'flex',
                              flexDirection: 'column',
                              gap: '10px',
                            }}
                          >
                            <div
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                justifyContent: 'space-between',
                                gap: '8px',
                                flexWrap: 'wrap',
                              }}
                            >
                              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flex: 1, minWidth: '180px', flexWrap: 'wrap' }}>
                                <span className="badge badge-accent mono">
                                  #{idx + 1} {blank.blank_id}
                                </span>
                                {!isReferenced && (
                                  <>
                                    <span className="badge badge-warn">
                                      {t('authoring.objective.blankUnreferencedBadge')}
                                    </span>
                                    <button
                                      type="button"
                                      className="btn btn-xs"
                                      onClick={() => handleInsertBlank(blank.blank_id)}
                                    >
                                      + {t('authoring.objective.insertExistingBlankBtn')}
                                    </button>
                                  </>
                                )}
                                <input
                                  type="text"
                                  className="input"
                                  style={{ maxWidth: '200px', padding: '4px 8px', fontSize: '12.5px' }}
                                  placeholder={t('authoring.objective.blankLabelPlaceholder')}
                                  value={blank.label ?? ''}
                                  onChange={(e) =>
                                    updateBlank(blank.blank_id, (b) => ({ ...b, label: e.target.value }))
                                  }
                                />
                              </div>
                              <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                                {hasCustomWeights && (
                                  <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '12.5px' }}>
                                    <span>{t('authoring.objective.weightLabel')}</span>
                                    <input
                                      type="number"
                                      min={0.1}
                                      step="any"
                                      className="input mono"
                                      style={{ width: '72px', padding: '4px 6px', fontSize: '12.5px' }}
                                      value={typeof blank.weight === 'number' ? String(blank.weight) : '1'}
                                      onChange={(e) => {
                                        const num = Number(e.target.value);
                                        if (!Number.isNaN(num) && num > 0) {
                                          updateBlank(blank.blank_id, (b) => ({ ...b, weight: num }));
                                        }
                                      }}
                                    />
                                  </label>
                                )}
                                <button
                                  type="button"
                                  className="btn btn-xs btn-danger"
                                  onClick={() => handleRemoveBlank(blank.blank_id)}
                                >
                                  {t('authoring.objective.removeOption')}
                                </button>
                              </div>
                            </div>

                            {/* Tag-chip accepted answers */}
                            <div>
                              <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '6px' }}>
                                {t('authoring.objective.acceptedAnswersLabel')}
                              </div>
                              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px', marginBottom: '6px' }}>
                                {blank.accepted_answers.map((ans) => (
                                  <span key={ans} className="badge badge-ok mono" style={{ gap: '6px' }}>
                                    <span>{ans}</span>
                                    <button
                                      type="button"
                                      aria-label={`${t('authoring.objective.removeOption')} ${ans}`}
                                      onClick={() =>
                                        updateBlank(blank.blank_id, (b) => ({
                                          ...b,
                                          accepted_answers: b.accepted_answers.filter((item) => item !== ans),
                                        }))
                                      }
                                      style={{
                                        border: 0,
                                        background: 'transparent',
                                        color: 'inherit',
                                        cursor: 'pointer',
                                        padding: 0,
                                        fontWeight: 700,
                                      }}
                                    >
                                      &times;
                                    </button>
                                  </span>
                                ))}
                              </div>
                              <div style={{ display: 'flex', gap: '6px' }}>
                                <input
                                  type="text"
                                  className="input"
                                  data-testid={`objective-blank-chip-input-${blank.blank_id}`}
                                  placeholder={t('authoring.objective.acceptedAnswerPlaceholder')}
                                  value={blankChipDrafts[blank.blank_id] ?? ''}
                                  onChange={(e) =>
                                    setBlankChipDrafts((prev) => ({
                                      ...prev,
                                      [blank.blank_id]: e.target.value,
                                    }))
                                  }
                                  onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                      e.preventDefault();
                                      handleAddAcceptedAnswer(blank.blank_id);
                                    }
                                  }}
                                />
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  onClick={() => handleAddAcceptedAnswer(blank.blank_id)}
                                >
                                  {t('authoring.objective.addAcceptedAnswer')}
                                </button>
                              </div>
                            </div>

                            {/* Case-insensitive & Trim whitespace toggles */}
                            <div style={{ display: 'flex', gap: '16px', flexWrap: 'wrap', fontSize: '12.5px' }}>
                              <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', cursor: 'pointer' }}>
                                <input
                                  type="checkbox"
                                  checked={Boolean(blank.case_insensitive)}
                                  onChange={(e) =>
                                    updateBlank(blank.blank_id, (b) => ({
                                      ...b,
                                      case_insensitive: e.target.checked,
                                    }))
                                  }
                                />
                                <span>{t('authoring.objective.caseInsensitiveToggle')}</span>
                              </label>
                              <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', cursor: 'pointer' }}>
                                <input
                                  type="checkbox"
                                  checked={blank.trim_whitespace !== false}
                                  onChange={(e) =>
                                    updateBlank(blank.blank_id, (b) => ({
                                      ...b,
                                      trim_whitespace: e.target.checked,
                                    }))
                                  }
                                />
                                <span>{t('authoring.objective.trimWhitespaceToggle')}</span>
                              </label>
                            </div>
                          </div>
                        );
                      })}
                    </div>

                    <div>
                      <button
                        type="button"
                        className="btn btn-sm"
                        data-testid="objective-add-blank-btn"
                        onClick={() => handleInsertBlank()}
                      >
                        + {t('authoring.objective.insertBlankBtn')}
                      </button>
                    </div>
                  </>
                )}
              </div>
            )}

            {/* Collapsible Explanation & Free-Practice Reveal Toggle */}
            <div
              style={{
                borderTop: '1px solid var(--border)',
                paddingTop: '12px',
                display: 'flex',
                flexDirection: 'column',
                gap: '10px',
              }}
            >
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '8px' }}>
                <button
                  type="button"
                  className="btn btn-xs"
                  data-testid="objective-explanation-toggle"
                  onClick={() => setExplanationOpen((v) => !v)}
                >
                  {explanationOpen ? '−' : '+'} {t('authoring.objective.explanationTitle')}
                </button>
                <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px', cursor: 'pointer' }}>
                  <input
                    type="checkbox"
                    data-testid="objective-show-explanation-toggle"
                    checked={Boolean(cfg.show_explanation_in_practice)}
                    onChange={(e) =>
                      commitConfig((prev) => ({
                        ...prev,
                        show_explanation_in_practice: e.target.checked,
                      }))
                    }
                  />
                  <span>{t('authoring.objective.showExplanationInPractice')}</span>
                </label>
              </div>

              {explanationOpen && (
                <textarea
                  className="input mono"
                  data-testid="objective-explanation-input"
                  rows={3}
                  placeholder={t('authoring.objective.explanationPlaceholder')}
                  value={cfg.explanation_md ?? ''}
                  onChange={(e) =>
                    commitConfig((prev) => ({ ...prev, explanation_md: e.target.value }))
                  }
                />
              )}
            </div>

            {/* Secondary Metadata & Read-Only Debug JSON Drawer */}
            <div style={{ borderTop: '1px solid var(--border)', paddingTop: '12px' }}>
              <button
                type="button"
                className="btn btn-xs"
                data-testid="objective-advanced-drawer-toggle"
                onClick={() => setAdvancedOpen((v) => !v)}
              >
                {advancedOpen ? '−' : '+'} {t('authoring.objective.advancedDrawerTitle')}
              </button>

              {advancedOpen && (
                <div
                  data-testid="objective-advanced-drawer"
                  style={{
                    marginTop: '10px',
                    padding: '12px 14px',
                    borderRadius: 'var(--radius-sm)',
                    border: '1px solid var(--border)',
                    background: 'var(--surface-subtle)',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: '12px',
                  }}
                >
                  <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: '10px' }}>
                    <label>
                      <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                        {t('authoring.fieldSlug')}
                      </div>
                      <input
                        className="input mono"
                        aria-label={t('authoring.fieldSlug')}
                        placeholder={t('authoring.fieldSlugPlaceholder')}
                        value={slug}
                        onChange={(e) => onSlugChange(e.target.value)}
                      />
                    </label>
                    <label>
                      <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                        {t('authoring.fieldVisibility')}
                      </div>
                      <select
                        className="input"
                        value={visibility}
                        onChange={(e) => onVisibilityChange(e.target.value as 'public' | 'private')}
                      >
                        <option value="private">{t('problems.visibilityPrivate')}</option>
                        <option value="public">{t('problems.visibilityPublic')}</option>
                      </select>
                    </label>
                  </div>

                  <div>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.objective.debugConfigJson')}
                    </div>
                    <pre
                      data-testid="objective-debug-json"
                      className="mono"
                      style={{
                        margin: 0,
                        padding: '10px',
                        borderRadius: 'var(--radius-sm)',
                        background: 'var(--surface)',
                        border: '1px solid var(--border)',
                        fontSize: '12px',
                        maxHeight: '200px',
                        overflow: 'auto',
                      }}
                    >
                      {configJsonText}
                    </pre>
                  </div>

                  <div>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.objective.debugStudentVisibleJson')}
                    </div>
                    <pre
                      className="mono"
                      style={{
                        margin: 0,
                        padding: '10px',
                        borderRadius: 'var(--radius-sm)',
                        background: 'var(--surface)',
                        border: '1px solid var(--border)',
                        fontSize: '12px',
                        maxHeight: '160px',
                        overflow: 'auto',
                      }}
                    >
                      {JSON.stringify(studentPreview.projected, null, 2)}
                    </pre>
                  </div>
                </div>
              )}
            </div>
          </div>
        </section>

        {/* Right Pane: Live Student Preview (Solving View / Graded View) */}
        <section className="card obj-wb-preview-pane" data-testid="objective-live-preview">
          <div className="card-head">
            <strong>{t('authoring.objective.previewTitle')}</strong>
            <div style={{ display: 'flex', gap: '6px' }}>
              <button
                type="button"
                data-testid="objective-preview-mode-solving"
                className={`btn btn-xs${previewMode === 'solving' ? ' btn-primary' : ''}`}
                onClick={() => setPreviewMode('solving')}
              >
                {t('authoring.objective.previewModeSolving')}
              </button>
              <button
                type="button"
                data-testid="objective-preview-mode-graded"
                className={`btn btn-xs${previewMode === 'graded' ? ' btn-primary' : ''}`}
                onClick={() => setPreviewMode('graded')}
              >
                {t('authoring.objective.previewModeGraded')}
              </button>
            </div>
          </div>

          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            {title.trim() && (
              <h2 style={{ margin: 0, fontSize: '16px', fontWeight: 700 }}>{title}</h2>
            )}
            {previewReset && (
              <div className="alert" role="status" data-testid="objective-preview-reset">
                {t('answerControl.previewReset')}
              </div>
            )}
            {!statementMd.trim() ? (
              <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                {t('authoring.objective.previewEmptyStem')}
              </div>
            ) : (previewMode === 'graded' || !cfg.kind) && (
              cfg.kind === 'fill_blank' ? (
                <FillBlankStaticStem statementMd={statementMd} blanks={cfg.blanks ?? []} />
              ) : (
                <SafeMarkdown content={statementMd} />
              )
            )}

            {previewMode === 'solving' ? (
              cfg.kind ? (
                <AnswerInputRenderer
                  uiSchema={objectiveUI}
                  publicProblemConfig={previewPublicConfig}
                  statementMd={statementMd}
                  showStatement
                  preview
                  attachments={[]}
                  value={previewAnswer}
                  onChange={updateTrial}
                  onClear={() => updateTrial(emptyAnswer)}
                />
              ) : null
            ) : simulatedGrade ? (
              <ObjectiveGradeCard {...simulatedGrade} preview />
            ) : null}
          </div>
        </section>
      </div>
    </div>
  );
}
