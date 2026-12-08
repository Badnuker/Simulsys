import { useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { ObjectiveItemConfig, ObjectivePublicConfig } from '../../types/api';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { SafeMarkdown } from './SafeMarkdown';

export interface FormWidgetProps {
  schema?: Record<string, unknown>;
  publicConfig?: Record<string, unknown>;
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
  layout,
  value,
  onChange,
  errors,
  readOnly = false,
}: FormWidgetProps) {
  const { t } = useLocale();
  const [newKey, setNewKey] = useState('');
  const [newVal, setNewVal] = useState('');

  const objectiveItems = (publicConfig as ObjectivePublicConfig | undefined)?.items;
  if (layout === 'item_cards' && Array.isArray(objectiveItems)) {
    return (
      <div
        data-testid="widget-form-item-cards"
        style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
      >
        {objectiveItems.map((item, idx) => (
          <ObjectiveItemCard
            key={item.item_id}
            index={idx}
            item={item}
            value={value[item.item_id]}
            error={getFieldError(errors, item.item_id)}
            readOnly={readOnly}
            onChange={(itemVal) => {
              const next = { ...value };
              if (
                itemVal === undefined ||
                itemVal === '' ||
                (Array.isArray(itemVal) && itemVal.length === 0)
              ) {
                delete next[item.item_id];
              } else {
                next[item.item_id] = itemVal;
              }
              onChange(next);
            }}
          />
        ))}
      </div>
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

function ObjectiveItemCard({
  index,
  item,
  value,
  error,
  readOnly,
  onChange,
}: {
  index: number;
  item: ObjectiveItemConfig;
  value: unknown;
  error: string | null;
  readOnly: boolean;
  onChange: (next: string | string[] | undefined) => void;
}) {
  const { t } = useLocale();
  const isAnswered = Array.isArray(value)
    ? value.length > 0
    : typeof value === 'string' && value.trim().length > 0;

  const kindLabel =
    item.kind === 'single_choice'
      ? t('widgets.singleChoiceHint')
      : item.kind === 'multi_choice'
        ? t('widgets.multiChoiceHint')
        : t('widgets.fillBlankHint');

  return (
    <div
      id={`objective-item-${item.item_id}`}
      data-testid={`objective-item-${item.item_id}`}
      className="card"
      style={{
        borderColor: error
          ? 'var(--err-border)'
          : isAnswered
            ? 'var(--ok-border)'
            : 'var(--border)',
      }}
    >
      <div className="card-head" style={{ padding: '10px 14px' }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <strong className="mono">Q{index + 1}</strong>
          <span className="badge">{kindLabel}</span>
          <span className="badge mono">
            {item.points} {t('problems.pointsUnit')}
          </span>
        </div>
        <span className={`badge ${isAnswered ? 'badge-ok' : ''}`}>
          {isAnswered ? t('problems.answered') : t('problems.unanswered')}
        </span>
      </div>

      <div className="card-pad" style={{ padding: '14px 16px' }}>
        <div style={{ marginBottom: '12px' }}>
          <SafeMarkdown content={item.prompt} />
        </div>

        {item.kind === 'single_choice' && Array.isArray(item.options) && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
            {item.options.map((opt) => {
              const checked = value === opt;
              return (
                <label
                  key={opt}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    gap: '10px',
                    padding: '9px 12px',
                    borderRadius: 'var(--radius-sm)',
                    border: checked ? '1px solid var(--accent)' : '1px solid var(--border)',
                    background: checked ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                    cursor: readOnly ? 'default' : 'pointer',
                  }}
                >
                  <input
                    type="radio"
                    name={`objective-${item.item_id}`}
                    value={opt}
                    checked={checked}
                    disabled={readOnly}
                    onChange={() => onChange(opt)}
                  />
                  <span>{opt}</span>
                </label>
              );
            })}
          </div>
        )}

        {item.kind === 'multi_choice' && Array.isArray(item.options) && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
            {item.options.map((opt) => {
              const selected = Array.isArray(value) ? value.map(String) : [];
              const checked = selected.includes(opt);
              return (
                <label
                  key={opt}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    gap: '10px',
                    padding: '9px 12px',
                    borderRadius: 'var(--radius-sm)',
                    border: checked ? '1px solid var(--accent)' : '1px solid var(--border)',
                    background: checked ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                    cursor: readOnly ? 'default' : 'pointer',
                  }}
                >
                  <input
                    type="checkbox"
                    value={opt}
                    checked={checked}
                    disabled={readOnly}
                    onChange={() => {
                      const next = checked
                        ? selected.filter((x) => x !== opt)
                        : [...selected, opt];
                      onChange(next);
                    }}
                  />
                  <span>{opt}</span>
                </label>
              );
            })}
          </div>
        )}

        {item.kind === 'fill_blank' && (
          <input
            type="text"
            className="input"
            aria-label={item.item_id}
            placeholder={t('widgets.fillBlankPlaceholder')}
            value={typeof value === 'string' ? value : ''}
            disabled={readOnly}
            onChange={(e) => onChange(e.target.value)}
          />
        )}

        {error && (
          <div style={{ fontSize: '13px', color: 'var(--err)', marginTop: '8px' }}>{error}</div>
        )}
      </div>
    </div>
  );
}
