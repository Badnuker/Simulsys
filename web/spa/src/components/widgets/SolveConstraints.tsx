import { useLocale } from '../../contexts/LocaleContext';
import type { OICodingPublicConfig, SubjectivePublicConfig } from '../../types/api';

export function SolveConstraints({ config }: { config?: Record<string, unknown> }) {
  const { t } = useLocale();
  if (!config) return null;
  const oi: Partial<OICodingPublicConfig> = config;
  const text: Partial<SubjectivePublicConfig> = config;
  const limits: string[] = [];
  if (typeof oi.time_limit_ms === 'number') limits.push(t('problems.timeLimit') + ': ' + oi.time_limit_ms + ' ms');
  if (typeof oi.memory_limit_mb === 'number') limits.push(t('problems.memoryLimit') + ': ' + oi.memory_limit_mb + ' MB');
  if (typeof oi.output_limit_kb === 'number') limits.push(t('problems.outputLimit') + ': ' + oi.output_limit_kb + ' KB');
  if (oi.judge_mode === 'interactive') limits.push(t('authoring.coding.judgeModeInteractive'));
  if (oi.io_mode === 'file') {
    limits.push(t('authoring.coding.ioModeFile') + ': ' + oi.input_filename + ' / ' + oi.output_filename);
  } else if (oi.io_mode === 'stdio') limits.push(t('authoring.coding.ioModeStdio'));
  if (typeof text.min_words === 'number' || typeof text.max_words === 'number') {
    limits.push(t('problems.wordLimit') + ': ' + (text.min_words ?? 0) + ' – ' + (text.max_words ?? '∞'));
  }
  if (typeof text.max_attachments === 'number' && text.answer_mode !== 'online') {
    limits.push(t('problems.attachmentsAllowed') + ' ≤ ' + text.max_attachments);
  }
  if (!limits.length && !oi.subtasks?.length) return null;
  return (
    <div className="solve-limits" data-testid="public-constraints-panel">
      {limits.map(limit => <span key={limit}>{limit}</span>)}
      {Array.isArray(oi.subtasks) && oi.subtasks.map(st => (
        <span key={st.id}>{st.label || st.id}: {st.points} {t('problems.pointsUnit')}</span>
      ))}
    </div>
  );
}
