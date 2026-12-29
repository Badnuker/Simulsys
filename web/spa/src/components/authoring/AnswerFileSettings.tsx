import { useState, type ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { SubjectivePublicConfig } from '../../types/api';
import {
  allowsFiles, effectiveLimits, extensionPattern, fileFields, requirementLabels, type AttachmentLimits,
} from '../../utils/answerFiles';
import { formatBytes } from '../../utils/format';
import { answerModeLabels, type SubjectiveDraft } from '../../utils/subjectiveAuthoring';

const groups = [
  ['answerFiles.images', ['.jpg', '.jpeg', '.png', '.webp']],
  ['answerFiles.documents', ['.pdf', '.doc', '.docx', '.ppt', '.pptx', '.txt']],
  ['answerFiles.sheets', ['.csv', '.xls', '.xlsx', '.ods']],
  ['answerFiles.archives', ['.zip', '.7z', '.rar', '.tar.gz']],
] as const;

interface SummaryProps {
  config: Partial<SubjectivePublicConfig>;
  platform?: AttachmentLimits | null;
}

export function AnswerFileSummary({ config, platform }: SummaryProps) {
  const { t } = useLocale();
  if (!config.answer_mode) return null;
  const limits = platform && effectiveLimits(config, platform);
  return <div>
    <strong>{t(answerModeLabels[config.answer_mode])}</strong>
    {config.answer_mode === 'mixed' && <p>{t(requirementLabels[config.mixed_requirement ?? 'either'])}</p>}
    {allowsFiles(config) && (limits
      ? <p>{t('answerFiles.limits', { count: limits.count, single: formatBytes(limits.file_bytes), total: formatBytes(limits.total_bytes),
          types: config.allowed_extensions?.join(', ') || t('answerFiles.any') })}</p>
      : <p>{t(platform === null ? 'answerFiles.unavailable' : 'common.loading')}</p>)}
  </div>;
}

interface Props extends SummaryProps {
  id: string;
  hint: (field: string) => ReactNode;
  error: (field: string) => boolean;
  config: SubjectiveDraft;
  onChange: (value: SubjectiveDraft) => void;
}

export function AnswerFileSettings({ config, onChange, platform, hint, error: invalid, id }: Props) {
  const { t } = useLocale();
  const [custom, setCustom] = useState('');
  const [error, setError] = useState(false);
  const active = allowsFiles(config);
  const fieldProps = (field: string) => ({
    'data-subjective-field': field, 'aria-invalid': invalid(field), 'aria-describedby': id + '-' + field,
  });
  const extensions = config.allowed_extensions ?? [];
  const patch = (change: SubjectiveDraft) => onChange({ ...config, ...change });
  function add(types: readonly string[]) {
    patch({ allowed_extensions: [...new Set([...extensions, ...types])] });
  }
  function addCustom() {
    const value = custom.trim().toLowerCase();
    const ext = value.startsWith('.') ? value : '.' + value;
    if (!extensionPattern.test(ext)) { setError(true); return; }
    add([ext]);
    setCustom('');
    setError(false);
  }
  return <>
    <div role="radiogroup" {...fieldProps('answer_mode')} aria-label={t('authoring.subjective.mode')} className="subjective-row answer-modes">
      {(['online', 'file', 'mixed'] as const).map(mode => <label className="card card-pad" key={mode}>
        <input type="radio" checked={config.answer_mode === mode} onChange={() => patch({ answer_mode: mode })} />
        {t(answerModeLabels[mode])}
      </label>)}
    </div>
    {hint('answer_mode')}
    {config.answer_mode === 'online' && <p>{t('authoring.subjective.onlineHelp')}</p>}
    {config.answer_mode === 'mixed' && <label>{t('answerFiles.required')}
      <select className="input" {...fieldProps('mixed_requirement')} value={config.mixed_requirement ?? 'either'} onChange={e => patch({
        mixed_requirement: e.target.value as SubjectivePublicConfig['mixed_requirement'],
      })}>
        {Object.entries(requirementLabels).map(([key, label]) => <option key={key} value={key}>{t(label)}</option>)}
      </select>
      {hint('mixed_requirement')}
    </label>}
    {active && <>
      <div className="subjective-row">
        {groups.map(([label, types]) => <button type="button" key={label}
          className="btn btn-sm" onClick={() => add(types)}>{t(label)}</button>)}
      </div>
      <div className="subjective-row">
        {extensions.map((ext, index) => <button type="button" key={ext} className="btn btn-xs"
          aria-label={t('answerFiles.remove', { ext })}
          onClick={() => patch({ allowed_extensions: extensions.filter((_, i) => i !== index) })}>{ext} ×</button>)}
      </div>
      <div className="subjective-row">
        <label>{t('answerFiles.custom')}
          <input className="input" {...fieldProps('allowed_extensions')} value={custom} placeholder=".dwg" onChange={e => { setCustom(e.target.value); setError(false); }}
            onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); addCustom(); } }} />
        </label>
        <button type="button" className="btn btn-sm" onClick={addCustom}>{t('answerFiles.add')}</button>
        {error && <span role="alert">{t('answerFiles.invalidExtension')}</span>}
        {hint('allowed_extensions')}
      </div>
      <p>{t('answerFiles.inherit')}</p>
      <div className="subjective-row answer-file-limits">
        {fileFields.map(([field, label]) => <label key={field}>
          {t(label)}
          <input className="input" {...fieldProps(field)} type="number" min="1" step="1" value={config[field] ?? ''}
            onChange={e => patch({ [field]: e.target.value ? e.target.valueAsNumber : undefined })} />
          {hint(field)}
        </label>)}
      </div>
      <AnswerFileSummary config={config} platform={platform} />
    </>}
  </>;
}
