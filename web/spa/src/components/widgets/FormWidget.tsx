import { useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { ObjectiveKind, ObjectivePublicConfig } from '../../types/api';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import {
  computeObjectiveAnswerProgress,
  isObjectivePublicConfig,
} from '../../utils/objectiveDraftStorage';
import {
  FillBlankInlineStem,
  getUnreferencedBlanks,
  hasInlineFillBlanks,
} from './FillBlankInlineStem';
import { SafeMarkdown } from './SafeMarkdown';

export interface FormWidgetProps {
  schema?: Record<string, unknown>;
  publicConfig?: Record<string, unknown>;
  statementMd?: string;
  layout?: string;
  value: Record<string, unknown>;
  onChange: (next: Record<string, unknown>) => void;
  errors?: SchemaValidationError[];
  readOnly?: boolean;
}

function getFieldError(errors: SchemaValidationError[] | undefined, field: string): string | null {
  if (!errors?.length) return null;
  const match = errors.find((e) => e.field === field || e.path === `/${field}`);
  return match ? match.message : null;
}

export function FormWidget({
  schema,
  publicConfig,
  statementMd,
  layout,
  value,
  onChange,
  errors,
  readOnly = false,
}: FormWidgetProps) {
  const { t } = useLocale();
  const [newKey, setNewKey] = useState('');
  const [newVal, setNewVal] = useState('');

  if (
    (layout === 'objective_item' || layout === 'item_cards') &&
    isObjectivePublicConfig(publicConfig)
  ) {
    return (
      <ObjectiveSingleItemCard
        config={publicConfig}
        statementMd={statementMd}
        value={value}
        errors={errors}
        readOnly={readOnly}
        onChange={onChange}
      />
    );
  }

  const properties = (schema?.properties ?? {}) as Record<string, Record<string, unknown>>;
  const required = new Set<string>(
    Array.isArray(schema?.required) ? (schema.required as string[]) : [],
  );
  const propEntries = Object.entries(properties);

  const allowDynamicKeyValue =
    propEntries.length === 0 && schema?.additionalProperties !== false;

  if (allowDynamicKeyValue) {
    const entries = Object.entries(value);
    return (
      <div
        data-testid="widget-form-kv"
        style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}
      >
        {entries.map(([k, v]) => (
          <div
            key={k}
            style={{
              display: 'grid',
              gridTemplateColumns: 'minmax(120px, 0.4fr) 1fr auto',
              gap: '8px',
              alignItems: 'center',
            }}
          >
            <input type="text" className="input mono" value={k} disabled aria-label={k} />
            <input
              type="text"
              className="input"
              value={typeof v === 'string' ? v : JSON.stringify(v ?? '')}
              disabled={readOnly}
              onChange={(e) => {
                onChange({ ...value, [k]: e.target.value });
              }}
            />
            {!readOnly && (
              <button
                type="button"
                className="btn btn-xs btn-danger"
                onClick={() => {
                  const next = { ...value };
                  delete next[k];
                  onChange(next);
                }}
              >
                {t('widgets.removeAttachment')}
              </button>
            )}
          </div>
        ))}

        {!readOnly && (
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'minmax(120px, 0.4fr) 1fr auto',
              gap: '8px',
              alignItems: 'center',
            }}
          >
            <input
              type="text"
              className="input mono"
              placeholder={t('widgets.keyPlaceholder')}
              value={newKey}
              onChange={(e) => setNewKey(e.target.value)}
            />
            <input
              type="text"
              className="input"
              placeholder={t('widgets.valuePlaceholder')}
              value={newVal}
              onChange={(e) => setNewVal(e.target.value)}
            />
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => {
                const trimmed = newKey.trim();
                if (!trimmed) return;
                onChange({ ...value, [trimmed]: newVal });
                setNewKey('');
                setNewVal('');
              }}
            >
              {t('widgets.keyValueAdd')}
            </button>
          </div>
        )}
      </div>
    );
  }

  return (
    <div
      data-testid="widget-form-schema"
      style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
    >
      {propEntries.map(([fieldName, propSchema]) => {
        const label =
          typeof propSchema.title === 'string' && propSchema.title.trim()
            ? propSchema.title
            : fieldName;
        const description =
          typeof propSchema.description === 'string' ? propSchema.description : '';
        const fieldErr = getFieldError(errors, fieldName);
        const fieldValue = value[fieldName];
        const fieldType = propSchema.type;

        if (fieldType === 'object' && propSchema.properties) {
          return (
            <fieldset
              key={fieldName}
              style={{
                border: '1px solid var(--border)',
                borderRadius: 'var(--radius-sm)',
                padding: '12px 14px',
                margin: 0,
              }}
            >
              <legend style={{ fontWeight: 600, fontSize: '14px', padding: '0 6px' }}>
                {label}
                {required.has(fieldName) ? ' *' : ''}
              </legend>
              <FormWidget
                schema={propSchema}
                value={
                  fieldValue && typeof fieldValue === 'object' && !Array.isArray(fieldValue)
                    ? (fieldValue as Record<string, unknown>)
                    : {}
                }
                onChange={(subVal) => onChange({ ...value, [fieldName]: subVal })}
                readOnly={readOnly}
              />
            </fieldset>
          );
        }

        if (Array.isArray(propSchema.enum)) {
          const options = propSchema.enum.map(String);
          return (
            <div key={fieldName}>
              <label style={{ display: 'block', fontWeight: 600, marginBottom: '6px' }}>
                {label}
                {required.has(fieldName) ? ' *' : ''}
              </label>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
                {options.map((opt) => (
                  <label
                    key={opt}
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: '6px',
                      padding: '6px 10px',
                      borderRadius: 'var(--radius-sm)',
                      border:
                        fieldValue === opt
                          ? '1px solid var(--accent)'
                          : '1px solid var(--border)',
                      background:
                        fieldValue === opt ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                      cursor: readOnly ? 'default' : 'pointer',
                    }}
                  >
                    <input
                      type="radio"
                      name={`form-${fieldName}`}
                      value={opt}
                      checked={fieldValue === opt}
                      disabled={readOnly}
                      onChange={() => onChange({ ...value, [fieldName]: opt })}
                    />
                    <span>{opt}</span>
                  </label>
                ))}
              </div>
              {description && (
                <div style={{ fontSize: '12.5px', color: 'var(--text-soft)', marginTop: '4px' }}>
                  {description}
                </div>
              )}
              {fieldErr && (
                <div style={{ fontSize: '12.5px', color: 'var(--err)', marginTop: '4px' }}>
                  {fieldErr}
                </div>
              )}
            </div>
          );
        }

        if (
          fieldType === 'array' &&
          propSchema.items &&
          typeof propSchema.items === 'object' &&
          Array.isArray((propSchema.items as Record<string, unknown>).enum)
        ) {
          const options = ((propSchema.items as Record<string, unknown>).enum as unknown[]).map(
            String,
          );
          const selected = new Set(Array.isArray(fieldValue) ? fieldValue.map(String) : []);
          return (
            <div key={fieldName}>
              <label style={{ display: 'block', fontWeight: 600, marginBottom: '6px' }}>
                {label}
                {required.has(fieldName) ? ' *' : ''}
              </label>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
                {options.map((opt) => (
                  <label
                    key={opt}
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: '6px',
                      padding: '6px 10px',
                      borderRadius: 'var(--radius-sm)',
                      border: selected.has(opt)
                        ? '1px solid var(--accent)'
                        : '1px solid var(--border)',
                      background: selected.has(opt)
                        ? 'var(--accent-soft)'
                        : 'var(--surface-subtle)',
                      cursor: readOnly ? 'default' : 'pointer',
                    }}
                  >
                    <input
                      type="checkbox"
                      checked={selected.has(opt)}
                      disabled={readOnly}
                      onChange={() => {
                        const nextSet = new Set(selected);
                        if (nextSet.has(opt)) {
                          nextSet.delete(opt);
                        } else {
                          nextSet.add(opt);
                        }
                        onChange({ ...value, [fieldName]: Array.from(nextSet) });
                      }}
                    />
                    <span>{opt}</span>
                  </label>
                ))}
              </div>
              {fieldErr && (
                <div style={{ fontSize: '12.5px', color: 'var(--err)', marginTop: '4px' }}>
                  {fieldErr}
                </div>
              )}
            </div>
          );
        }

        if (fieldType === 'boolean') {
          return (
            <div key={fieldName}>
              <label
                style={{
                  display: 'inline-flex',
                  alignItems: 'center',
                  gap: '8px',
                  fontWeight: 600,
                }}
              >
                <input
                  type="checkbox"
                  checked={Boolean(fieldValue)}
                  disabled={readOnly}
                  onChange={(e) => onChange({ ...value, [fieldName]: e.target.checked })}
                />
                <span>{label}</span>
              </label>
              {fieldErr && (
                <div style={{ fontSize: '12.5px', color: 'var(--err)', marginTop: '4px' }}>
                  {fieldErr}
                </div>
              )}
            </div>
          );
        }

        if (fieldType === 'number' || fieldType === 'integer') {
          return (
            <div key={fieldName}>
              <label
                htmlFor={`field-${fieldName}`}
                style={{ display: 'block', fontWeight: 600, marginBottom: '6px' }}
              >
                {label}
                {required.has(fieldName) ? ' *' : ''}
              </label>
              <input
                id={`field-${fieldName}`}
                type="number"
                step={fieldType === 'integer' ? 1 : 'any'}
                className="input mono"
                value={typeof fieldValue === 'number' ? String(fieldValue) : ''}
                disabled={readOnly}
                onChange={(e) => {
                  const raw = e.target.value;
                  if (raw === '') {
                    const next = { ...value };
                    delete next[fieldName];
                    onChange(next);
                  } else {
                    const num = fieldType === 'integer' ? parseInt(raw, 10) : Number(raw);
                    if (!Number.isNaN(num)) {
                      onChange({ ...value, [fieldName]: num });
                    }
                  }
                }}
              />
              {fieldErr && (
                <div style={{ fontSize: '12.5px', color: 'var(--err)', marginTop: '4px' }}>
                  {fieldErr}
                </div>
              )}
            </div>
          );
        }

        return (
          <div key={fieldName}>
            <label
              htmlFor={`field-${fieldName}`}
              style={{ display: 'block', fontWeight: 600, marginBottom: '6px' }}
            >
              {label}
              {required.has(fieldName) ? ' *' : ''}
            </label>
            <input
              id={`field-${fieldName}`}
              type="text"
              className="input"
              value={typeof fieldValue === 'string' ? fieldValue : ''}
              disabled={readOnly}
              onChange={(e) => onChange({ ...value, [fieldName]: e.target.value })}
            />
            {description && (
              <div style={{ fontSize: '12.5px', color: 'var(--text-soft)', marginTop: '4px' }}>
                {description}
              </div>
            )}
            {fieldErr && (
              <div style={{ fontSize: '12.5px', color: 'var(--err)', marginTop: '4px' }}>
                {fieldErr}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

function optionLetter(index: number): string {
  if (index >= 0 && index < 26) {
    return String.fromCharCode(65 + index);
  }
  return String(index + 1);
}

function ObjectiveSingleItemCard({
  config,
  statementMd,
  value,
  errors,
  readOnly,
  onChange,
}: {
  config: ObjectivePublicConfig & { kind: ObjectiveKind };
  statementMd?: string;
  value: Record<string, unknown>;
  errors?: SchemaValidationError[];
  readOnly: boolean;
  onChange: (next: Record<string, unknown>) => void;
}) {
  const { t } = useLocale();
  const progress = computeObjectiveAnswerProgress(
    config as unknown as Record<string, unknown>,
    value,
  );
  const isAnswered = progress.total > 0 && progress.answered === progress.total;
  const firstError = errors?.[0]?.message ?? null;

  const kindLabel =
    config.kind === 'single_choice'
      ? t('widgets.singleChoiceHint')
      : config.kind === 'multi_choice'
        ? t('widgets.multiChoiceHint')
        : config.kind === 'true_false'
          ? t('widgets.trueFalseHint')
          : t('widgets.fillBlankHint');

  const partialModeHint =
    config.kind === 'multi_choice'
      ? config.partial_credit_mode === 'proportional'
        ? t('widgets.partialCreditProportional')
        : config.partial_credit_mode === 'half_credit'
          ? t('widgets.partialCreditHalf')
          : t('widgets.partialCreditNone')
      : null;

  const selectedSingle =
    typeof value.selected_option_id === 'string' ? value.selected_option_id : '';
  const selectedMulti = Array.isArray(value.selected_option_ids)
    ? value.selected_option_ids.map(String)
    : [];
  const boolVal = typeof value.boolean_answer === 'boolean' ? value.boolean_answer : null;
  const blankAnswers =
    value.blank_answers && typeof value.blank_answers === 'object' && !Array.isArray(value.blank_answers)
      ? (value.blank_answers as Record<string, string>)
      : {};

  return (
    <div
      id="objective-item-answer"
      data-testid="widget-objective-item"
      className="card"
      style={{
        borderColor: firstError
          ? 'var(--err-border)'
          : isAnswered
            ? 'var(--ok-border)'
            : 'var(--border)',
      }}
    >
      <div className="card-head" style={{ padding: '10px 14px' }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <span className="badge badge-accent">{kindLabel}</span>
          {typeof config.points === 'number' && (
            <span className="badge mono">
              {config.points} {t('problems.pointsUnit')}
            </span>
          )}
          {partialModeHint && <span className="badge">{partialModeHint}</span>}
        </div>
        <span className={`badge ${isAnswered ? 'badge-ok' : ''}`}>
          {isAnswered ? t('problems.answered') : t('problems.unanswered')}
        </span>
      </div>

      <div className="card-pad" style={{ padding: '14px 16px' }}>
        {config.kind === 'single_choice' && Array.isArray(config.options) && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
            {config.options.map((opt, idx) => {
              const checked = selectedSingle === opt.option_id;
              return (
                <label
                  key={opt.option_id}
                  data-testid={`objective-option-${opt.option_id}`}
                  style={{
                    display: 'flex',
                    alignItems: 'flex-start',
                    gap: '10px',
                    padding: '10px 12px',
                    borderRadius: 'var(--radius-sm)',
                    border: checked ? '1px solid var(--accent)' : '1px solid var(--border)',
                    background: checked ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                    cursor: readOnly ? 'default' : 'pointer',
                  }}
                >
                  <input
                    type="radio"
                    name="objective-single-choice"
                    value={opt.option_id}
                    checked={checked}
                    disabled={readOnly}
                    style={{ marginTop: '3px' }}
                    onChange={() => onChange({ selected_option_id: opt.option_id })}
                  />
                  <span className="badge mono" style={{ flexShrink: 0 }}>
                    {optionLetter(idx)}
                  </span>
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <SafeMarkdown content={opt.content_md} />
                  </div>
                </label>
              );
            })}
          </div>
        )}

        {config.kind === 'multi_choice' && Array.isArray(config.options) && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
            {config.options.map((opt, idx) => {
              const checked = selectedMulti.includes(opt.option_id);
              return (
                <label
                  key={opt.option_id}
                  data-testid={`objective-option-${opt.option_id}`}
                  style={{
                    display: 'flex',
                    alignItems: 'flex-start',
                    gap: '10px',
                    padding: '10px 12px',
                    borderRadius: 'var(--radius-sm)',
                    border: checked ? '1px solid var(--accent)' : '1px solid var(--border)',
                    background: checked ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                    cursor: readOnly ? 'default' : 'pointer',
                  }}
                >
                  <input
                    type="checkbox"
                    value={opt.option_id}
                    checked={checked}
                    disabled={readOnly}
                    style={{ marginTop: '3px' }}
                    onChange={() => {
                      const next = checked
                        ? selectedMulti.filter((x) => x !== opt.option_id)
                        : [...selectedMulti, opt.option_id];
                      onChange(next.length > 0 ? { selected_option_ids: next } : {});
                    }}
                  />
                  <span className="badge mono" style={{ flexShrink: 0 }}>
                    {optionLetter(idx)}
                  </span>
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <SafeMarkdown content={opt.content_md} />
                  </div>
                </label>
              );
            })}
          </div>
        )}

        {config.kind === 'true_false' && (
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: '10px' }}>
            {[
              { val: true, label: t('widgets.trueOption'), testId: 'objective-tf-true' },
              { val: false, label: t('widgets.falseOption'), testId: 'objective-tf-false' },
            ].map((choice) => {
              const checked = boolVal === choice.val;
              return (
                <label
                  key={String(choice.val)}
                  data-testid={choice.testId}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'center',
                    gap: '8px',
                    padding: '12px 14px',
                    borderRadius: 'var(--radius-sm)',
                    border: checked ? '1px solid var(--accent)' : '1px solid var(--border)',
                    background: checked ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                    fontWeight: 600,
                    cursor: readOnly ? 'default' : 'pointer',
                  }}
                >
                  <input
                    type="radio"
                    name="objective-true-false"
                    checked={checked}
                    disabled={readOnly}
                    onChange={() => onChange({ boolean_answer: choice.val })}
                  />
                  <span>{choice.label}</span>
                </label>
              );
            })}
          </div>
        )}

        {config.kind === 'fill_blank' && Array.isArray(config.blanks) && (() => {
          const handleBlankValueChange = (blankId: string, nextVal: string) => {
            const nextBlanks = { ...blankAnswers, [blankId]: nextVal };
            if (!nextVal) {
              delete nextBlanks[blankId];
            }
            onChange(Object.keys(nextBlanks).length > 0 ? { blank_answers: nextBlanks } : {});
          };

          const inlineActive = hasInlineFillBlanks(
            config as unknown as Record<string, unknown>,
            statementMd,
          );
          const fallbackBlanks = inlineActive
            ? getUnreferencedBlanks(config, statementMd)
            : config.blanks;

          return (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
              {inlineActive && statementMd && (
                <FillBlankInlineStem
                  statementMd={statementMd}
                  blanks={config.blanks}
                  blankAnswers={blankAnswers}
                  readOnly={readOnly}
                  onChangeBlank={handleBlankValueChange}
                />
              )}

              {fallbackBlanks.length > 0 && (
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '12px' }}>
                  {fallbackBlanks.map((blank) => {
                    const idx = config.blanks!.findIndex((b) => b.blank_id === blank.blank_id);
                    const blankVal =
                      typeof blankAnswers[blank.blank_id] === 'string'
                        ? blankAnswers[blank.blank_id]
                        : '';
                    const labelText =
                      blank.label?.trim() || `${t('widgets.blankLabelPrefix')} ${idx + 1}`;
                    return (
                      <div
                        key={blank.blank_id}
                        id={`objective-blank-${blank.blank_id}`}
                        data-testid={`objective-blank-${blank.blank_id}`}
                        style={{
                          flex: '1 1 220px',
                          maxWidth: '340px',
                          display: 'flex',
                          flexDirection: 'column',
                          gap: '5px',
                        }}
                      >
                        <label
                          htmlFor={`input-blank-${blank.blank_id}`}
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            gap: '6px',
                            fontSize: '12.5px',
                            fontWeight: 600,
                            color: 'var(--text-muted)',
                          }}
                        >
                          <span style={{ display: 'inline-flex', alignItems: 'center', gap: '6px' }}>
                            <span className="fb-inline-num">{idx + 1}</span>
                            <span>{labelText}</span>
                          </span>
                          {blank.case_insensitive && (
                            <span className="badge" style={{ fontWeight: 400 }}>
                              {t('widgets.caseInsensitiveHint')}
                            </span>
                          )}
                        </label>
                        <input
                          id={`input-blank-${blank.blank_id}`}
                          type="text"
                          className="input"
                          aria-label={labelText}
                          placeholder={t('widgets.fillBlankPlaceholder')}
                          value={blankVal}
                          disabled={readOnly}
                          onChange={(e) => handleBlankValueChange(blank.blank_id, e.target.value)}
                        />
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          );
        })()}

        {firstError && (
          <div style={{ fontSize: '13px', color: 'var(--err)', marginTop: '8px' }}>{firstError}</div>
        )}
      </div>
    </div>
  );
}
