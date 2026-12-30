import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type { ObjectiveKind, ObjectiveReportMeta } from '../../types/api';
import { verdictBadgeClass } from '../../utils/format';
import { SafeMarkdown } from './SafeMarkdown';

const VALID_KINDS = new Set<ObjectiveKind>([
  'single_choice',
  'multi_choice',
  'true_false',
  'fill_blank',
]);

export function extractObjectiveReportMeta(
  metrics?: Record<string, unknown>,
): ObjectiveReportMeta | null {
  if (!metrics || typeof metrics !== 'object') return null;
  const raw = metrics.objective;
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const candidate = raw as Partial<ObjectiveReportMeta>;
  if (typeof candidate.kind !== 'string' || !VALID_KINDS.has(candidate.kind as ObjectiveKind)) {
    return null;
  }
  return candidate as ObjectiveReportMeta;
}

export function optionLetter(index: number): string {
  if (index >= 0 && index < 26) {
    return String.fromCharCode(65 + index);
  }
  return String(index + 1);
}

export function displayScore(n: number) {
  return Math.round(n * 10000) / 10000;
}

export interface ObjectiveGradeCardProps {
  meta: ObjectiveReportMeta;
  verdict: string | null;
  rawScore?: number | null;
  rawMaxScore?: number | null;
  preview?: boolean;
}

export function ObjectiveGradeCard({
  meta,
  verdict,
  rawScore,
  rawMaxScore,
  preview = false,
}: ObjectiveGradeCardProps) {
  const { t } = useLocale();
  const feedbackRevealed = meta.feedback_revealed === true;
  const score = (value: number) => preview ? displayScore(value) : value;

  const kindLabel =
    meta.kind === 'single_choice'
      ? t('widgets.singleChoiceHint')
      : meta.kind === 'multi_choice'
        ? t('widgets.multiChoiceHint')
        : meta.kind === 'true_false'
          ? t('widgets.trueFalseHint')
          : t('widgets.fillBlankHint');

  const selectedSingle =
    typeof meta.student_answer?.selected_option_id === 'string'
      ? meta.student_answer.selected_option_id
      : '';
  const selectedMulti = Array.isArray(meta.student_answer?.selected_option_ids)
    ? meta.student_answer.selected_option_ids.map(String)
    : [];
  const selectedBool =
    typeof meta.student_answer?.boolean_answer === 'boolean'
      ? meta.student_answer.boolean_answer
      : null;

  const refSingle =
    feedbackRevealed && typeof meta.reference_answer === 'string' ? meta.reference_answer : null;
  const refMulti =
    feedbackRevealed && Array.isArray(meta.reference_answer)
      ? new Set(meta.reference_answer.map(String))
      : null;
  const refBool =
    feedbackRevealed && typeof meta.reference_answer === 'boolean' ? meta.reference_answer : null;

  const verdictText = verdict ? t(`verdicts.${verdict}` as TranslationKey) : '-';

  return (
    <section className="card" data-testid="objective-grade-card">
      <div className="card-head">
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <strong>{t('report.objectiveCardTitle')}</strong>
          <span className="badge badge-accent">{kindLabel}</span>
          {verdict && (
            <span className={verdictBadgeClass(verdict)} data-testid="objective-grade-verdict">
              {verdictText}
            </span>
          )}
        </div>
        {rawScore != null && rawMaxScore != null && (
          <span className="badge mono" data-testid="objective-grade-score">
            {score(rawScore)} / {score(rawMaxScore)} {t('problems.pointsUnit')}
          </span>
        )}
      </div>

      <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        {(meta.kind === 'single_choice' || meta.kind === 'multi_choice') &&
          Array.isArray(meta.options) && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
              {meta.options.map((opt, idx) => {
                const isSelected =
                  meta.kind === 'single_choice'
                    ? selectedSingle === opt.option_id
                    : selectedMulti.includes(opt.option_id);
                const isReference =
                  meta.kind === 'single_choice'
                    ? refSingle === opt.option_id
                    : Boolean(refMulti?.has(opt.option_id));
                const isWrongSelected = feedbackRevealed && isSelected && !isReference;

                let borderColor = 'var(--border)';
                let background = 'var(--surface-subtle)';
                if (isReference) {
                  borderColor = 'var(--ok-border)';
                  background = 'var(--ok-bg)';
                } else if (isWrongSelected) {
                  borderColor = 'var(--err-border)';
                  background = 'var(--err-bg)';
                } else if (isSelected) {
                  borderColor = 'var(--accent)';
                  background = 'var(--accent-soft)';
                }

                return (
                  <div
                    key={opt.option_id}
                    data-testid={`objective-report-option-${opt.option_id}`}
                    style={{
                      display: 'flex',
                      alignItems: 'flex-start',
                      justifyContent: 'space-between',
                      gap: '10px',
                      padding: '10px 12px',
                      borderRadius: 'var(--radius-sm)',
                      border: `1px solid ${borderColor}`,
                      background,
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'flex-start', gap: '10px', flex: 1, minWidth: 0 }}>
                      <span className="badge mono" style={{ flexShrink: 0 }}>
                        {optionLetter(idx)}
                      </span>
                      <div style={{ flex: 1, minWidth: 0 }}>
                        <SafeMarkdown content={opt.content_md} />
                      </div>
                    </div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexShrink: 0, flexWrap: 'wrap' }}>
                      {isSelected && (
                        <span className={`badge ${isWrongSelected ? 'badge-err' : 'badge-accent'}`}>
                          {t('report.objectiveYourAnswer')}
                        </span>
                      )}
                      {isReference && (
                        <span className="badge badge-ok" data-testid={`objective-ref-option-${opt.option_id}`}>
                          {t('report.objectiveReferenceAnswer')}
                        </span>
                      )}
                    </div>
                  </div>
                );
              })}
              {((meta.kind === 'single_choice' && !selectedSingle) ||
                (meta.kind === 'multi_choice' && selectedMulti.length === 0)) && (
                <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                  {t('report.objectiveYourAnswer')}: {t('report.objectiveNoAnswer')}
                </div>
              )}
            </div>
          )}

        {meta.kind === 'true_false' && (
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: '10px' }}>
            {[
              { val: true, label: t('widgets.trueOption'), key: 'true' },
              { val: false, label: t('widgets.falseOption'), key: 'false' },
            ].map((choice) => {
              const isSelected = selectedBool === choice.val;
              const isReference = refBool === choice.val;
              const isWrongSelected = feedbackRevealed && isSelected && !isReference;

              let borderColor = 'var(--border)';
              let background = 'var(--surface-subtle)';
              if (isReference) {
                borderColor = 'var(--ok-border)';
                background = 'var(--ok-bg)';
              } else if (isWrongSelected) {
                borderColor = 'var(--err-border)';
                background = 'var(--err-bg)';
              } else if (isSelected) {
                borderColor = 'var(--accent)';
                background = 'var(--accent-soft)';
              }

              return (
                <div
                  key={choice.key}
                  data-testid={`objective-report-tf-${choice.key}`}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: '8px',
                    padding: '12px 14px',
                    borderRadius: 'var(--radius-sm)',
                    border: `1px solid ${borderColor}`,
                    background,
                  }}
                >
                  <strong>{choice.label}</strong>
                  <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                    {isSelected && (
                      <span className={`badge ${isWrongSelected ? 'badge-err' : 'badge-accent'}`}>
                        {t('report.objectiveYourAnswer')}
                      </span>
                    )}
                    {isReference && (
                      <span className="badge badge-ok">{t('report.objectiveReferenceAnswer')}</span>
                    )}
                  </div>
                </div>
              );
            })}
            {selectedBool === null && (
              <div style={{ gridColumn: '1 / -1', fontSize: '13px', color: 'var(--text-soft)' }}>
                {t('report.objectiveYourAnswer')}: {t('report.objectiveNoAnswer')}
              </div>
            )}
          </div>
        )}

        {meta.kind === 'fill_blank' && Array.isArray(meta.blanks) && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
            {meta.blanks.map((blank, idx) => {
              const label = blank.label?.trim() || `${t('widgets.blankLabelPrefix')} ${idx + 1}`;
              const hasAnswer =
                typeof blank.student_answer === 'string' && blank.student_answer.length > 0;
              return (
                <div
                  key={blank.blank_id}
                  data-testid={`objective-report-blank-${blank.blank_id}`}
                  style={{
                    padding: '10px 12px',
                    borderRadius: 'var(--radius-sm)',
                    border: `1px solid ${
                      blank.verdict === 'Accepted' ? 'var(--ok-border)' : 'var(--err-border)'
                    }`,
                    background: 'var(--surface-subtle)',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: '8px',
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
                    <strong>{label}</strong>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                      <span className={verdictBadgeClass(blank.verdict)}>
                        {t(`verdicts.${blank.verdict}` as TranslationKey)}
                      </span>
                      <span className="badge mono">
                        {score(blank.score)} / {score(blank.max_score)}
                      </span>
                    </div>
                  </div>
                  <div style={{ fontSize: '13.5px' }}>
                    <span style={{ color: 'var(--text-muted)', marginRight: '6px' }}>
                      {t('report.objectiveYourAnswer')}:
                    </span>
                    <span className="mono">
                      {hasAnswer ? blank.student_answer : t('report.objectiveNoAnswer')}
                    </span>
                  </div>
                  {feedbackRevealed &&
                    Array.isArray(blank.accepted_answers) &&
                    blank.accepted_answers.length > 0 && (
                      <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                        <span style={{ fontSize: '13px', color: 'var(--text-muted)' }}>
                          {t('report.objectiveAcceptedAnswers')}:
                        </span>
                        {blank.accepted_answers.map((acc) => (
                          <span key={acc} className="badge badge-ok mono">
                            {acc}
                          </span>
                        ))}
                      </div>
                    )}
                </div>
              );
            })}
          </div>
        )}

        {feedbackRevealed && meta.explanation_md && meta.explanation_md.trim() && (
          <div
            data-testid="objective-report-explanation"
            style={{
              padding: '12px 14px',
              borderRadius: 'var(--radius-sm)',
              border: '1px solid var(--border)',
              background: 'var(--surface-subtle)',
            }}
          >
            <div style={{ fontSize: '13px', fontWeight: 700, marginBottom: '6px' }}>
              {t('report.objectiveExplanationTitle')}
            </div>
            <SafeMarkdown content={meta.explanation_md} />
          </div>
        )}

        {!feedbackRevealed && (
          <div
            data-testid="objective-report-feedback-hidden"
            style={{ fontSize: '13px', color: 'var(--text-soft)' }}
          >
            {t('report.objectiveFeedbackHidden')}
          </div>
        )}
      </div>
    </section>
  );
}
