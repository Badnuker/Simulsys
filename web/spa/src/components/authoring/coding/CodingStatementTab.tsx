import { useState } from 'react';
import { useLocale } from '../../../contexts/LocaleContext';
import type { TranslationKey } from '../../../i18n';
import type { OICodingConfig } from '../../../utils/codingAuthoring';
import { composeStructuredStatement, type SamplePair, type StructuredStatement } from '../../../utils/codingStatement';
import { CheckIcon, CopyIcon } from '../../icons/Icons';
import { SafeMarkdown } from '../../widgets/SafeMarkdown';

export interface CodingStatementTabProps {
  title: string;
  statementMd: string;
  onStatementMdChange: (next: string) => void;
  structuredStatement: StructuredStatement;
  codingCfg: OICodingConfig;
}

export function formatJudgeModeBadgeLabel(
  codingCfg: OICodingConfig,
  t: (key: TranslationKey, params?: Record<string, string | number>) => string,
): string {
  if (codingCfg.judge_mode === 'interactive') {
    return t('authoring.coding.judgeModeInteractive');
  }
  if (codingCfg.judge_mode === 'standard') {
    if (codingCfg.checker?.kind === 'custom_testlib') {
      return t('authoring.coding.specialJudgeBadge');
    }
    return t('authoring.coding.judgeModeStandard');
  }
  return '—';
}

export function CodingStatementTab({
  title,
  statementMd,
  onStatementMdChange,
  structuredStatement,
  codingCfg,
}: CodingStatementTabProps) {
  const { locale, t } = useLocale();
  const [statementMode, setStatementMode] = useState<'structured' | 'raw'>('structured');
  const [copiedSampleId, setCopiedSampleId] = useState<string | null>(null);

  const updateStructured = (patch: Partial<StructuredStatement>) => {
    const next = { ...structuredStatement, ...patch };
    onStatementMdChange(composeStructuredStatement(next, locale));
  };

  const updateSample = (idx: number, patch: Partial<SamplePair>) => {
    const nextSamples = structuredStatement.samples.map((s, i) =>
      i === idx ? { ...s, ...patch } : s,
    );
    updateStructured({ samples: nextSamples });
  };

  return (
    <div className="va-grid-2" style={{ alignItems: 'start' }}>
      <section className="card">
        <div className="card-head">
          <strong>{t('authoring.coding.statementEditorTitle')}</strong>
          <div style={{ display: 'inline-flex', gap: '6px' }}>
            <button
              type="button"
              className={`btn btn-xs${statementMode === 'structured' ? ' btn-primary' : ''}`}
              onClick={() => setStatementMode('structured')}
            >
              {t('authoring.coding.statementModeStructured')}
            </button>
            <button
              type="button"
              className={`btn btn-xs${statementMode === 'raw' ? ' btn-primary' : ''}`}
              onClick={() => setStatementMode('raw')}
            >
              {t('authoring.coding.statementModeRaw')}
            </button>
          </div>
        </div>

        <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          {statementMode === 'raw' ? (
            <textarea
              aria-label={t('authoring.fieldStatement')}
              className="input mono"
              rows={22}
              style={{ lineHeight: 1.55 }}
              value={statementMd}
              onChange={(e) => onStatementMdChange(e.target.value)}
            />
          ) : (
            <>
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '5px', color: 'var(--text-muted)' }}>
                  {t('authoring.coding.sectionBackground')}
                </div>
                <textarea
                  className="input"
                  rows={2}
                  placeholder={t('authoring.coding.sectionBackgroundPlaceholder')}
                  value={structuredStatement.background}
                  onChange={(e) => updateStructured({ background: e.target.value })}
                />
              </label>

              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '5px', color: 'var(--text-muted)' }}>
                  {t('authoring.coding.sectionDescription')} *
                </div>
                <textarea
                  className="input"
                  rows={5}
                  placeholder={t('authoring.coding.sectionDescriptionPlaceholder')}
                  value={structuredStatement.description}
                  onChange={(e) => updateStructured({ description: e.target.value })}
                />
              </label>

              <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '12px' }}>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '5px', color: 'var(--text-muted)' }}>
                    {t('authoring.coding.sectionInputFormat')}
                  </div>
                  <textarea
                    className="input"
                    rows={4}
                    value={structuredStatement.inputFormat}
                    onChange={(e) => updateStructured({ inputFormat: e.target.value })}
                  />
                </label>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '5px', color: 'var(--text-muted)' }}>
                    {t('authoring.coding.sectionOutputFormat')}
                  </div>
                  <textarea
                    className="input"
                    rows={4}
                    value={structuredStatement.outputFormat}
                    onChange={(e) => updateStructured({ outputFormat: e.target.value })}
                  />
                </label>
              </div>

              {/* Structured Sample Pairs */}
              <div
                style={{
                  border: '1px solid var(--border)',
                  borderRadius: 'var(--radius-sm)',
                  padding: '12px',
                  background: 'var(--surface-subtle)',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: '10px',
                }}
              >
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <strong style={{ fontSize: '13.5px' }}>
                    {t('authoring.coding.sectionSamples')}
                  </strong>
                  <button
                    type="button"
                    className="btn btn-xs btn-primary"
                    onClick={() =>
                      updateStructured({
                        samples: [
                          ...structuredStatement.samples,
                          { id: `sample-${Date.now()}`, input: '', output: '', explanation: '' },
                        ],
                      })
                    }
                  >
                    + {t('authoring.coding.addSample')}
                  </button>
                </div>

                {structuredStatement.samples.map((sample, idx) => (
                  <div
                    key={sample.id}
                    className="card"
                    style={{ padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: '8px' }}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                      <span className="badge badge-accent">
                        {t('authoring.coding.sampleTitle', { num: idx + 1 })}
                      </span>
                      <button
                        type="button"
                        className="btn btn-xs btn-danger"
                        onClick={() =>
                          updateStructured({
                            samples: structuredStatement.samples.filter((_, i) => i !== idx),
                          })
                        }
                      >
                        {t('authoring.coding.removeSample')}
                      </button>
                    </div>
                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '8px' }}>
                      <textarea
                        className="input mono"
                        rows={3}
                        placeholder={t('authoring.coding.sampleInputPlaceholder')}
                        value={sample.input}
                        onChange={(e) => updateSample(idx, { input: e.target.value })}
                      />
                      <textarea
                        className="input mono"
                        rows={3}
                        placeholder={t('authoring.coding.sampleOutputPlaceholder')}
                        value={sample.output}
                        onChange={(e) => updateSample(idx, { output: e.target.value })}
                      />
                    </div>
                    <textarea
                      className="input"
                      rows={2}
                      style={{ fontSize: '13px' }}
                      placeholder={t('authoring.coding.sampleExplanationPlaceholder')}
                      value={sample.explanation ?? ''}
                      onChange={(e) => updateSample(idx, { explanation: e.target.value })}
                    />
                  </div>
                ))}
              </div>

              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '5px', color: 'var(--text-muted)' }}>
                  {t('authoring.coding.sectionConstraints')}
                </div>
                <textarea
                  className="input"
                  rows={4}
                  value={structuredStatement.constraintsAndHints}
                  onChange={(e) => updateStructured({ constraintsAndHints: e.target.value })}
                />
              </label>
            </>
          )}
        </div>
      </section>

      {/* Sticky Live Student Problem Preview */}
      <section className="card" style={{ position: 'sticky', top: '76px' }}>
        <div className="card-head">
          <strong>{t('authoring.coding.studentViewTitle')}</strong>
          <span className="badge badge-ok">{t('authoring.coding.studentViewBadge')}</span>
        </div>
        <div className="card-pad" style={{ maxHeight: 'calc(100vh - 200px)', overflowY: 'auto' }}>
          <div
            style={{
              textAlign: 'center',
              marginBottom: '16px',
              paddingBottom: '14px',
              borderBottom: '1px solid var(--border)',
            }}
          >
            <h2 style={{ margin: '0 0 10px', fontSize: '21px', fontWeight: 800 }}>
              {title.trim() || t('authoring.coding.untitledProblem')}
            </h2>
            <div style={{ display: 'flex', justifyContent: 'center', gap: '6px', flexWrap: 'wrap' }}>
              <span className="badge mono">
                {t('authoring.coding.timeLimitBadge', { ms: codingCfg.time_limit_ms ?? '—' })}
              </span>
              <span className="badge mono">
                {t('authoring.coding.memoryLimitBadge', { mb: codingCfg.memory_limit_mb ?? '—' })}
              </span>
              <span className="badge">
                {codingCfg.io_mode === 'file'
                  ? t('authoring.coding.ioModeFileBadge', {
                      input: codingCfg.input_filename || '?',
                      output: codingCfg.output_filename || '?',
                    })
                  : t('authoring.coding.ioModeStdio')}
              </span>
              <span className="badge badge-accent" data-testid="statement-preview-judge-badge">
                {formatJudgeModeBadgeLabel(codingCfg, t)}
              </span>
            </div>
          </div>

          <SafeMarkdown content={statementMd} />

          {structuredStatement.samples.length > 0 && (
            <div style={{ marginTop: '14px', paddingTop: '12px', borderTop: '1px dashed var(--border)' }}>
              <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                {structuredStatement.samples.map((s, idx) => {
                  const isCopied = copiedSampleId === s.id;
                  return (
                    <button
                      key={s.id}
                      type="button"
                      className="btn btn-xs"
                      onClick={() => {
                        void navigator.clipboard?.writeText(s.input);
                        setCopiedSampleId(s.id);
                        window.setTimeout(() => setCopiedSampleId(null), 1500);
                      }}
                    >
                      {isCopied ? <CheckIcon size={12} /> : <CopyIcon size={12} />}
                      <span>
                        {isCopied
                          ? t('authoring.coding.copiedSampleInput', { num: idx + 1 })
                          : t('authoring.coding.copySampleInput', { num: idx + 1 })}
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>
          )}
        </div>
      </section>
    </div>
  );
}
