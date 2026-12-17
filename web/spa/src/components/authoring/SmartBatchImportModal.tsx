import { useEffect, useMemo, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import {
  parseObjectiveBatchText,
  validateParsedObjectiveItem,
  type ParsedObjectiveIssueCode,
  type ParsedObjectiveItem,
} from '../../utils/objectiveBatchParser';

export interface SmartBatchImportModalProps {
  open: boolean;
  importing: boolean;
  onClose: () => void;
  onImport: (items: ParsedObjectiveItem[], mode: 'inline' | 'bank') => Promise<void>;
}

const SAMPLE_BATCH_TEXT = `1. (5分) 以下哪种排序算法的平均时间复杂度为 O(n log n)？
A. 冒泡排序
B. 快速排序
C. 插入排序
D. 选择排序
答案：B
解析：快速排序在平均情况下的时间复杂度为 O(n log n)。

2. (5分) 以下哪些属于无状态协议？
A. HTTP   B. FTP   C. UDP   D. TCP
答案：AC
解析：HTTP 与 UDP 均为无状态协议。

3. (5分) 二叉搜索树的中序遍历结果一定是有序序列。
答案：正确
解析：按左-根-右遍历二叉搜索树会得到单调有序序列。`;

export function SmartBatchImportModal({
  open,
  importing,
  onClose,
  onImport,
}: SmartBatchImportModalProps) {
  const { t } = useLocale();
  const [rawText, setRawText] = useState('');
  const [defaultPoints, setDefaultPoints] = useState('5');
  const [targetMode, setTargetMode] = useState<'inline' | 'bank'>('inline');
  const [items, setItems] = useState<ParsedObjectiveItem[]>([]);

  useEffect(() => {
    if (!open) return;
    const pts = Number(defaultPoints);
    setItems(parseObjectiveBatchText(rawText, Number.isFinite(pts) && pts > 0 ? pts : 5));
  }, [rawText, defaultPoints, open]);

  const invalidCount = useMemo(
    () => items.filter((item) => item.issues.length > 0).length,
    [items],
  );

  if (!open) return null;

  function updateItem(index: number, updater: (cur: ParsedObjectiveItem) => ParsedObjectiveItem) {
    setItems((prev) =>
      prev.map((item, i) => {
        if (i !== index) return item;
        const next = updater(item);
        return {
          ...next,
          issues: validateParsedObjectiveItem(next),
        };
      }),
    );
  }

  function removeItem(index: number) {
    setItems((prev) => prev.filter((_, i) => i !== index));
  }

  function formatIssue(code: ParsedObjectiveIssueCode): string {
    switch (code) {
      case 'missing_stem':
        return t('problemGroup.batchIssueMissingStem');
      case 'missing_options':
        return t('problemGroup.batchIssueMissingOptions');
      case 'missing_answer':
        return t('problemGroup.batchIssueMissingAnswer');
      case 'invalid_answer_option':
        return t('problemGroup.batchIssueInvalidAnswer');
      case 'missing_blank_answers':
        return t('problemGroup.batchIssueMissingBlankAnswers');
    }
  }

  async function handleConfirm() {
    if (items.length === 0 || invalidCount > 0 || importing) return;
    await onImport(items, targetMode);
  }

  return (
    <div
      data-testid="smart-batch-import-modal"
      style={{
        position: 'fixed',
        inset: 0,
        background: 'rgba(0,0,0,0.48)',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        zIndex: 1050,
        padding: '16px',
      }}
      onClick={(e) => {
        if (e.target === e.currentTarget && !importing) onClose();
      }}
    >
      <div
        className="card card-pad"
        style={{
          width: 'min(1080px, 96vw)',
          maxHeight: '90vh',
          display: 'flex',
          flexDirection: 'column',
          gap: '12px',
          overflow: 'hidden',
        }}
      >
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: '12px' }}>
          <div>
            <h2 style={{ margin: '0 0 4px', fontSize: '17px', fontWeight: 700 }}>
              {t('problemGroup.batchImportTitle')}
            </h2>
            <p style={{ margin: 0, fontSize: '12.5px', color: 'var(--text-muted)' }}>
              {t('problemGroup.batchImportSubtitle')}
            </p>
          </div>
          <button
            type="button"
            className="btn btn-xs"
            disabled={importing}
            onClick={onClose}
          >
            {t('authoring.cancel')}
          </button>
        </div>

        <div
          style={{
            display: 'grid',
            gridTemplateColumns: 'minmax(280px, 1fr) minmax(360px, 1.3fr)',
            gap: '14px',
            flex: 1,
            minHeight: 0,
            overflow: 'hidden',
          }}
        >
          {/* Left: Raw Text Paste Area */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: '10px', minHeight: 0 }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
              <label style={{ fontSize: '13px', fontWeight: 600 }}>
                {t('problemGroup.batchImportInputLabel')}
              </label>
              <button
                type="button"
                className="btn btn-xs"
                onClick={() => setRawText(SAMPLE_BATCH_TEXT)}
                data-testid="batch-import-fill-sample"
              >
                {t('problemGroup.batchImportInsertSample')}
              </button>
            </div>
            <textarea
              className="input mono"
              style={{ flex: 1, minHeight: '260px', resize: 'none', fontSize: '12.5px' }}
              placeholder={t('problemGroup.batchImportPlaceholder')}
              value={rawText}
              onChange={(e) => setRawText(e.target.value)}
              data-testid="batch-import-textarea"
            />
            <div style={{ display: 'flex', gap: '12px', alignItems: 'center', flexWrap: 'wrap' }}>
              <label style={{ display: 'flex', alignItems: 'center', gap: '6px', fontSize: '12.5px' }}>
                <span>{t('problemGroup.defaultPointsLabel')}</span>
                <input
                  type="number"
                  min="0.5"
                  step="0.5"
                  className="input"
                  style={{ width: '70px', padding: '4px 8px' }}
                  value={defaultPoints}
                  onChange={(e) => setDefaultPoints(e.target.value)}
                  data-testid="batch-import-default-points"
                />
              </label>

              <div style={{ display: 'flex', gap: '10px', alignItems: 'center', fontSize: '12.5px' }}>
                <label style={{ display: 'flex', alignItems: 'center', gap: '4px', cursor: 'pointer' }}>
                  <input
                    type="radio"
                    name="batch-import-mode"
                    checked={targetMode === 'inline'}
                    onChange={() => setTargetMode('inline')}
                    data-testid="batch-import-mode-inline"
                  />
                  <span>{t('problemGroup.batchImportModeInline')}</span>
                </label>
                <label style={{ display: 'flex', alignItems: 'center', gap: '4px', cursor: 'pointer' }}>
                  <input
                    type="radio"
                    name="batch-import-mode"
                    checked={targetMode === 'bank'}
                    onChange={() => setTargetMode('bank')}
                    data-testid="batch-import-mode-bank"
                  />
                  <span>{t('problemGroup.batchImportModeBank')}</span>
                </label>
              </div>
            </div>
          </div>

          {/* Right: Structured Preview & Inline Correction */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: '8px', minHeight: 0, overflow: 'hidden' }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px' }}>
              <strong style={{ fontSize: '13px' }} data-testid="batch-import-summary">
                {t('problemGroup.batchImportPreviewSummary', {
                  total: String(items.length),
                  invalid: String(invalidCount),
                })}
              </strong>
            </div>

            <div
              style={{
                flex: 1,
                overflowY: 'auto',
                display: 'flex',
                flexDirection: 'column',
                gap: '10px',
                paddingRight: '4px',
              }}
              data-testid="batch-import-preview-list"
            >
              {items.length === 0 ? (
                <div style={{ padding: '32px 12px', textAlign: 'center', color: 'var(--text-muted)', fontSize: '13px' }}>
                  {t('problemGroup.batchImportEmpty')}
                </div>
              ) : (
                items.map((item, idx) => {
                  const hasIssue = item.issues.length > 0;
                  return (
                    <div
                      key={item.id}
                      data-testid={`batch-import-item-${idx}`}
                      style={{
                        padding: '10px 12px',
                        borderRadius: '8px',
                        border: hasIssue ? '1px solid var(--err, #dc2626)' : '1px solid var(--border)',
                        background: hasIssue ? 'rgba(220, 38, 38, 0.04)' : 'var(--bg-card)',
                        display: 'flex',
                        flexDirection: 'column',
                        gap: '8px',
                      }}
                    >
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                          <span className="badge mono">#{idx + 1}</span>
                          <span className="badge badge-accent">{item.kind}</span>
                          {hasIssue ? (
                            item.issues.map((code) => (
                              <span key={code} className="badge badge-err" data-testid={`batch-item-issue-${idx}-${code}`}>
                                {formatIssue(code)}
                              </span>
                            ))
                          ) : (
                            <span className="badge badge-ok">{t('problemGroup.batchImportItemReady')}</span>
                          )}
                        </div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                          <input
                            type="number"
                            min="0.5"
                            step="0.5"
                            className="input"
                            style={{ width: '64px', padding: '2px 6px', fontSize: '12px' }}
                            value={item.points}
                            onChange={(e) => {
                              const v = Number(e.target.value);
                              updateItem(idx, (cur) => ({
                                ...cur,
                                points: Number.isFinite(v) && v > 0 ? v : cur.points,
                              }));
                            }}
                          />
                          <button
                            type="button"
                            className="btn btn-xs"
                            onClick={() => removeItem(idx)}
                          >
                            {t('problemGroup.removeMember')}
                          </button>
                        </div>
                      </div>

                      <input
                        type="text"
                        className="input"
                        style={{ fontSize: '13px' }}
                        value={item.statement_md}
                        onChange={(e) =>
                          updateItem(idx, (cur) => ({
                            ...cur,
                            statement_md: e.target.value,
                            title: e.target.value.slice(0, 36) || cur.title,
                          }))
                        }
                        data-testid={`batch-item-stem-${idx}`}
                      />

                      {(item.kind === 'single_choice' || item.kind === 'multi_choice') && (
                        <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                          {item.options.map((opt) => {
                            const selected =
                              item.kind === 'single_choice'
                                ? item.answer_key === opt.option_id
                                : Array.isArray(item.answer_key) && item.answer_key.includes(opt.option_id);
                            return (
                              <label
                                key={opt.option_id}
                                style={{
                                  display: 'flex',
                                  alignItems: 'center',
                                  gap: '6px',
                                  fontSize: '12.5px',
                                  cursor: 'pointer',
                                  padding: '3px 6px',
                                  borderRadius: '6px',
                                  background: selected ? 'rgba(22, 163, 74, 0.12)' : 'transparent',
                                }}
                              >
                                <input
                                  type={item.kind === 'single_choice' ? 'radio' : 'checkbox'}
                                  name={`batch-ans-${item.id}`}
                                  checked={selected}
                                  data-testid={`batch-item-opt-${idx}-${opt.option_id}`}
                                  onChange={() => {
                                    updateItem(idx, (cur) => {
                                      if (cur.kind === 'single_choice') {
                                        return { ...cur, answer_key: opt.option_id };
                                      }
                                      const prevArr = Array.isArray(cur.answer_key) ? cur.answer_key : [];
                                      const nextArr = prevArr.includes(opt.option_id)
                                        ? prevArr.filter((id) => id !== opt.option_id)
                                        : [...prevArr, opt.option_id];
                                      return { ...cur, answer_key: nextArr };
                                    });
                                  }}
                                />
                                <span className="mono" style={{ fontWeight: 600 }}>
                                  {opt.option_id.replace('opt_', '').toUpperCase()}.
                                </span>
                                <span>{opt.content_md}</span>
                              </label>
                            );
                          })}
                        </div>
                      )}

                      {item.kind === 'true_false' && (
                        <div style={{ display: 'flex', gap: '8px' }}>
                          {[true, false].map((val) => (
                            <button
                              key={String(val)}
                              type="button"
                              className={`btn btn-xs ${item.answer_key === val ? 'btn-primary' : ''}`}
                              onClick={() => updateItem(idx, (cur) => ({ ...cur, answer_key: val }))}
                            >
                              {val ? t('widgets.trueOption') : t('widgets.falseOption')}
                            </button>
                          ))}
                        </div>
                      )}

                      {item.kind === 'fill_blank' && (
                        <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                          {item.blanks.map((blank, bIdx) => (
                            <div key={blank.blank_id} style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                              <span className="mono" style={{ fontSize: '12px' }}>{blank.blank_id}:</span>
                              <input
                                type="text"
                                className="input"
                                style={{ fontSize: '12px', padding: '3px 8px' }}
                                value={blank.accepted_answers.join(' | ')}
                                onChange={(e) => {
                                  const nextAnswers = e.target.value
                                    .split('|')
                                    .map((s) => s.trim())
                                    .filter(Boolean);
                                  updateItem(idx, (cur) => ({
                                    ...cur,
                                    blanks: cur.blanks.map((b, bi) =>
                                      bi === bIdx ? { ...b, accepted_answers: nextAnswers } : b,
                                    ),
                                  }));
                                }}
                              />
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  );
                })
              )}
            </div>
          </div>
        </div>

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', borderTop: '1px solid var(--border)', paddingTop: '10px' }}>
          <button
            type="button"
            className="btn btn-sm"
            disabled={importing}
            onClick={onClose}
          >
            {t('authoring.cancel')}
          </button>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={importing || items.length === 0 || invalidCount > 0}
            onClick={() => void handleConfirm()}
            data-testid="batch-import-confirm-btn"
          >
            {importing
              ? t('common.loading')
              : t('problemGroup.batchImportConfirm', { count: String(items.length) })}
          </button>
        </div>
      </div>
    </div>
  );
}
