import { useMemo, useState } from 'react';
import { useLocale } from '../../../contexts/LocaleContext';
import type { DatasetSummaryFile } from '../../../types/api';
import {
  DEFAULT_CODING_LANGUAGES,
  classifyDatasetFile,
  hasMissingRequiredCodingFields,
  type CaseVisibility,
  type CheckerKind,
  type CodingSemanticIssue,
  type OICodingConfig,
  type ScoringMode,
  type SubtaskSpec,
  type TestCaseSpec,
} from '../../../utils/codingAuthoring';

type DirectCaseData = Record<string, { input: string; output: string }>;

interface TestCaseRowsTableProps {
  cases: TestCaseSpec[];
  showPoints?: boolean;
  directData: DirectCaseData;
  onDirectDataChange: (next: DirectCaseData) => void;
  occupiedPaths: ReadonlySet<string>;
  onUpdateCase: (index: number, patch: Partial<TestCaseSpec>) => void;
  onRemoveCase: (index: number) => void;
}

function TestCaseRowsTable({
  cases,
  showPoints = false,
  directData,
  onDirectDataChange,
  occupiedPaths,
  onUpdateCase,
  onRemoveCase,
}: TestCaseRowsTableProps) {
  const { t } = useLocale();

  return (
    <table className="tbl" style={{ fontSize: '13px' }}>
      <thead>
        <tr>
          <th style={{ width: '110px' }}>{t('authoring.coding.caseIdCol')}</th>
          <th>{t('authoring.coding.caseDataMode')}</th>
          <th>{t('authoring.coding.caseInputCol')}</th>
          <th>{t('authoring.coding.caseOutputCol')}</th>
          {showPoints && <th style={{ width: '90px' }}>{t('authoring.coding.casePointsCol')}</th>}
          <th style={{ width: '130px' }}>{t('authoring.coding.caseVisibilityCol')}</th>
          <th style={{ width: '70px' }} />
        </tr>
      </thead>
      <tbody>
        {cases.map((tc, idx) => (
          <tr key={`${tc.id}-${idx}`}>
            <td>
              <input
                className="input mono"
                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                value={tc.id}
                onChange={(e) => onUpdateCase(idx, { id: e.target.value })}
              />
            </td>
            <td>
              <select
                aria-label={t('authoring.coding.caseDataMode')}
                value={directData[tc.input] ? 'direct' : 'path'}
                onChange={(e) => {
                  if (e.target.value === 'direct') {
                    const base = tc.id.replace(/[^a-zA-Z0-9_-]/g, '_') || 'case';
                    let stem = `case/${base}`;
                    let suffix = 2;
                    while (occupiedPaths.has(`${stem}.in`) || occupiedPaths.has(`${stem}.out`) || directData[`${stem}.in`]) {
                      stem = `case/${base}_${suffix++}`;
                    }
                    const input = `${stem}.in`;
                    onDirectDataChange({ ...directData, [input]: { input: '', output: '' } });
                    onUpdateCase(idx, { input, output: `${stem}.out` });
                  } else {
                    const next = { ...directData };
                    delete next[tc.input];
                    onDirectDataChange(next);
                  }
                }}
              >
                <option value="path">{t('authoring.coding.casePathMode')}</option>
                <option value="direct">{t('authoring.coding.caseDirectMode')}</option>
              </select>
            </td>
            <td>
              {directData[tc.input] ? <textarea
                className="input mono"
                aria-label={t('authoring.coding.caseDirectInput')}
                value={directData[tc.input].input}
                onChange={(e) => onDirectDataChange({ ...directData, [tc.input]: { ...directData[tc.input], input: e.target.value } })}
              /> : <input
                list="coding-dataset-inputs"
                className="input mono"
                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                placeholder={t('authoring.coding.selectDatasetFile')}
                value={tc.input}
                onChange={(e) => onUpdateCase(idx, { input: e.target.value })}
              />}
            </td>
            <td>
              {directData[tc.input] ? <textarea
                className="input mono"
                aria-label={t('authoring.coding.caseDirectOutput')}
                value={directData[tc.input].output}
                onChange={(e) => onDirectDataChange({ ...directData, [tc.input]: { ...directData[tc.input], output: e.target.value } })}
              /> : <input
                list="coding-dataset-outputs"
                className="input mono"
                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                placeholder={t('authoring.coding.noOutputOption')}
                value={tc.output ?? ''}
                onChange={(e) => onUpdateCase(idx, { output: e.target.value || undefined })}
              />}
            </td>
            {showPoints && (
              <td>
                <input
                  type="number"
                  className="input mono"
                  aria-label={t('authoring.coding.casePointsCol')}
                  style={{ padding: '4px 7px', fontSize: '12.5px' }}
                  placeholder="1"
                  value={tc.points ?? ''}
                  onChange={(e) =>
                    onUpdateCase(idx, {
                      points: e.target.value === '' ? undefined : Number(e.target.value),
                    })
                  }
                />
              </td>
            )}
            <td>
              <select
                className="input"
                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                value={tc.visibility ?? 'hidden'}
                onChange={(e) =>
                  onUpdateCase(idx, { visibility: e.target.value as CaseVisibility })
                }
              >
                <option value="public">{t('authoring.coding.visPublic')}</option>
                <option value="after_close">{t('authoring.coding.visAfterClose')}</option>
                <option value="hidden">{t('authoring.coding.visHidden')}</option>
              </select>
            </td>
            <td>
              <button
                type="button"
                className="btn btn-xs btn-danger"
                onClick={() => onRemoveCase(idx)}
              >
                {t('authoring.coding.removeCase')}
              </button>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

export interface CodingJudgeTabProps {
  codingCfg: OICodingConfig;
  datasetFiles: readonly DatasetSummaryFile[];
  inputFiles: readonly DatasetSummaryFile[];
  outputFiles: readonly DatasetSummaryFile[];
  sourceFiles: readonly DatasetSummaryFile[];
  totalPoints: number;
  semanticIssues: readonly CodingSemanticIssue[];
  patchCodingConfig: (updater: (prev: OICodingConfig) => OICodingConfig) => void;
  onInitDefaults: () => void;
  onAutoPairFromDataset: () => void;
  directData: DirectCaseData;
  onDirectDataChange: (next: DirectCaseData) => void;
}

export function CodingJudgeTab({
  codingCfg,
  datasetFiles,
  inputFiles,
  outputFiles,
  sourceFiles,
  totalPoints,
  semanticIssues,
  patchCodingConfig,
  onInitDefaults,
  onAutoPairFromDataset,
  directData,
  onDirectDataChange,
}: CodingJudgeTabProps) {
  const { locale, t } = useLocale();
  const [customLangInput, setCustomLangInput] = useState('');
  const [customLanguages, setCustomLanguages] = useState<string[]>([]);
  const [checkerExecMode, setCheckerExecMode] = useState<'source' | 'binary'>(() =>
    codingCfg.checker?.binary_path && !codingCfg.checker?.source_path ? 'binary' : 'source',
  );
  const [interactorExecMode, setInteractorExecMode] = useState<'source' | 'binary'>(() =>
    codingCfg.interactor?.binary_path && !codingCfg.interactor?.source_path ? 'binary' : 'source',
  );

  const isSubtaskMode = Boolean(codingCfg.subtasks && codingCfg.subtasks.length > 0);
  const missingRequired = hasMissingRequiredCodingFields(codingCfg);
  const semanticErrorCount = semanticIssues.filter((i) => i.severity === 'error').length;

  const effectiveCheckerMode: 'source' | 'binary' =
    codingCfg.checker?.binary_path && !codingCfg.checker?.source_path
      ? 'binary'
      : codingCfg.checker?.source_path && !codingCfg.checker?.binary_path
        ? 'source'
        : checkerExecMode;

  const effectiveInteractorMode: 'source' | 'binary' =
    codingCfg.interactor?.binary_path && !codingCfg.interactor?.source_path
      ? 'binary'
      : codingCfg.interactor?.source_path && !codingCfg.interactor?.binary_path
        ? 'source'
        : interactorExecMode;

  const allLanguageChips = useMemo(() => {
    const known = new Map<string, string>(DEFAULT_CODING_LANGUAGES.map((l) => [l.id, l.label]));
    for (const id of [...customLanguages, ...codingCfg.allowed_languages]) {
      if (!known.has(id)) known.set(id, id);
    }
    return Array.from(known.entries()).map(([id, label]) => ({ id, label }));
  }, [customLanguages, codingCfg.allowed_languages]);

  const extraCompileEntries = useMemo(() => {
    const datasetPathSet = new Set(datasetFiles.map((f) => f.path));
    const seen = new Set<string>();
    const entries: Array<{ path: string; stale: boolean }> = [];
    for (const f of datasetFiles) {
      const role = classifyDatasetFile(f.path);
      if (role === 'header' || role === 'source') {
        seen.add(f.path);
        entries.push({ path: f.path, stale: false });
      }
    }
    for (const configured of codingCfg.extra_compile_files ?? []) {
      if (!seen.has(configured)) {
        seen.add(configured);
        entries.push({ path: configured, stale: !datasetPathSet.has(configured) });
      }
    }
    return entries;
  }, [datasetFiles, codingCfg.extra_compile_files]);

  const toggleLanguage = (langId: string) => {
    if (!DEFAULT_CODING_LANGUAGES.some((language) => language.id === langId)) {
      setCustomLanguages((prev) => prev.includes(langId) ? prev : [...prev, langId]);
    }
    patchCodingConfig((prev) => {
      const exists = prev.allowed_languages.includes(langId);
      return {
        ...prev,
        allowed_languages: exists
          ? prev.allowed_languages.filter((l) => l !== langId)
          : [...prev.allowed_languages, langId],
      };
    });
  };

  const handleAddCustomLanguage = () => {
    const id = customLangInput.trim();
    if (!id) return;
    if (!DEFAULT_CODING_LANGUAGES.some((language) => language.id === id)) {
      setCustomLanguages((prev) => prev.includes(id) ? prev : [...prev, id]);
    }
    if (!codingCfg.allowed_languages.includes(id)) {
      patchCodingConfig((prev) => ({
        ...prev,
        allowed_languages: [...prev.allowed_languages, id],
      }));
    }
    setCustomLangInput('');
  };

  const switchScoringStructure = (mode: 'subtasks' | 'cases') => {
    patchCodingConfig((prev) => {
      if (mode === 'subtasks') {
        if (prev.subtasks && prev.subtasks.length > 0) return prev;
        const flat = prev.cases ?? [];
        const subtask: SubtaskSpec = {
          id: 'sub1',
          label: 'Subtask 1',
          points:
            flat.reduce((sum, tc) => sum + (tc.points && tc.points > 0 ? tc.points : 1), 0) || 100,
          scoring_mode: 'min',
          fail_fast: true,
          visibility: 'hidden',
          cases:
            flat.length > 0
              ? flat.map(({ id, input, output, visibility: v }) => ({
                  id,
                  input,
                  ...(output ? { output } : {}),
                  ...(v ? { visibility: v } : {}),
                }))
              : [
                  {
                    id: 'c1',
                    input: inputFiles[0]?.path ?? '1.in',
                    ...(outputFiles[0]?.path ? { output: outputFiles[0].path } : {}),
                    visibility: 'hidden',
                  },
                ],
        };
        const next: OICodingConfig = { ...prev, subtasks: [subtask] };
        delete next.cases;
        return next;
      }

      if (prev.cases && prev.cases.length > 0) return prev;
      const flattened: TestCaseSpec[] = (prev.subtasks ?? []).flatMap((st) => {
        const per = Math.max(1, Math.round(st.points / Math.max(1, st.cases.length)));
        return st.cases.map((tc) => ({ ...tc, points: per }));
      });
      const next: OICodingConfig = {
        ...prev,
        cases:
          flattened.length > 0
            ? flattened
            : [
                {
                  id: 'c1',
                  input: inputFiles[0]?.path ?? '1.in',
                  ...(outputFiles[0]?.path ? { output: outputFiles[0].path } : {}),
                  points: 100,
                  visibility: 'hidden',
                },
              ],
      };
      delete next.subtasks;
      return next;
    });
  };

  const handleCheckerExecModeChange = (mode: 'source' | 'binary') => {
    setCheckerExecMode(mode);
    patchCodingConfig((prev) => ({
      ...prev,
      checker: {
        ...(prev.checker ?? { kind: 'custom_testlib' }),
        kind: 'custom_testlib',
        ...(mode === 'source'
          ? { binary_path: undefined }
          : { source_path: undefined }),
      },
    }));
  };

  const handleInteractorExecModeChange = (mode: 'source' | 'binary') => {
    setInteractorExecMode(mode);
    patchCodingConfig((prev) => ({
      ...prev,
      interactor: {
        ...(prev.interactor ?? {}),
        ...(mode === 'source'
          ? { binary_path: undefined }
          : { source_path: undefined }),
      },
    }));
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
      {missingRequired && (
        <div
          className="alert alert-warn"
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: '12px',
            flexWrap: 'wrap',
          }}
        >
          <span>{t('authoring.coding.missingRequiredBanner')}</span>
          <button
            type="button"
            className="btn btn-sm btn-primary"
            data-testid="coding-init-defaults-btn"
            onClick={onInitDefaults}
          >
            {t('authoring.coding.initDefaultsBtn')}
          </button>
        </div>
      )}

      {semanticIssues.length > 0 && (
        <div className={`alert ${semanticErrorCount > 0 ? 'alert-err' : 'alert-warn'}`}>
          <div style={{ fontWeight: 700, marginBottom: '4px' }}>
            {t('authoring.coding.semanticChecksTitle')}
          </div>
          <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '13px' }}>
            {semanticIssues.map((issue, idx) => (
              <li key={`${issue.path}-${issue.code}-${idx}`}>
                <code className="mono">{issue.path}</code>:{' '}
                {locale === 'zh-CN' ? issue.messageZh : issue.messageEn}
              </li>
            ))}
          </ul>
        </div>
      )}

      {/* Row 1: Judge Mode + I/O + Languages | Resource & Compile Limits */}
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(360px, 1fr))', gap: '14px' }}>
        <section className="card">
          <div className="card-head">
            <strong>{t('authoring.coding.judgeModeAndIoTitle')}</strong>
            <span className="badge mono">x-student-visible</span>
          </div>
          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '10px' }}>
              {(
                [
                  {
                    mode: 'standard' as const,
                    title: t('authoring.coding.judgeModeStandard'),
                    desc: t('authoring.coding.judgeModeStandardDesc'),
                  },
                  {
                    mode: 'interactive' as const,
                    title: t('authoring.coding.judgeModeInteractive'),
                    desc: t('authoring.coding.judgeModeInteractiveDesc'),
                  },
                ] as const
              ).map((item) => {
                const active = codingCfg.judge_mode === item.mode;
                return (
                  <button
                    key={item.mode}
                    type="button"
                    data-testid={`judge-mode-${item.mode}`}
                    onClick={() =>
                      patchCodingConfig((prev) => ({
                        ...prev,
                        judge_mode: item.mode,
                        io_mode: item.mode === 'interactive' ? 'stdio' : prev.io_mode ?? 'stdio',
                        checker:
                          item.mode === 'standard'
                            ? prev.checker ?? { kind: 'token_ignore_ws' }
                            : undefined,
                        interactor:
                          item.mode === 'interactive'
                            ? prev.interactor ?? {
                                source_path: sourceFiles[0]?.path ?? '',
                                language: 'cpp',
                                clock_limit_ms: 6000,
                                export_log: true,
                                log_visibility: 'after_close',
                              }
                            : undefined,
                      }))
                    }
                    style={{
                      textAlign: 'left',
                      padding: '12px',
                      borderRadius: 'var(--radius-sm)',
                      border: active ? '2px solid var(--accent)' : '1px solid var(--border)',
                      background: active ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                      cursor: 'pointer',
                    }}
                  >
                    <div style={{ fontWeight: 700, fontSize: '14px', color: 'var(--text)' }}>
                      {item.title}
                    </div>
                    <div style={{ fontSize: '12px', color: 'var(--text-soft)', marginTop: '4px' }}>
                      {item.desc}
                    </div>
                  </button>
                );
              })}
            </div>

            <div style={{ display: 'flex', gap: '10px', alignItems: 'center', flexWrap: 'wrap' }}>
              <span style={{ fontSize: '13px', fontWeight: 600 }}>
                {t('authoring.coding.ioModeLabel')}:
              </span>
              {(['stdio', 'file'] as const).map((io) => {
                const disabled = codingCfg.judge_mode === 'interactive' && io === 'file';
                return (
                  <label
                    key={io}
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      gap: '6px',
                      padding: '5px 10px',
                      borderRadius: 'var(--radius-sm)',
                      border:
                        (codingCfg.io_mode ?? 'stdio') === io
                          ? '1px solid var(--accent)'
                          : '1px solid var(--border)',
                      background:
                        (codingCfg.io_mode ?? 'stdio') === io
                          ? 'var(--accent-soft)'
                          : 'var(--surface)',
                      opacity: disabled ? 0.5 : 1,
                      cursor: disabled ? 'not-allowed' : 'pointer',
                    }}
                  >
                    <input
                      type="radio"
                      checked={(codingCfg.io_mode ?? 'stdio') === io}
                      disabled={disabled}
                      onChange={() =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          io_mode: io,
                        }))
                      }
                    />
                    <span>
                      {io === 'stdio'
                        ? t('authoring.coding.ioModeStdio')
                        : t('authoring.coding.ioModeFile')}
                    </span>
                  </label>
                );
              })}
            </div>

            {codingCfg.io_mode === 'file' && (
              <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '10px' }}>
                <label>
                  <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('authoring.coding.inputFilenameLabel')}
                  </div>
                  <input
                    className="input mono"
                    placeholder="problem.in"
                    value={codingCfg.input_filename ?? ''}
                    onChange={(e) =>
                      patchCodingConfig((prev) => ({
                        ...prev,
                        input_filename: e.target.value,
                      }))
                    }
                  />
                </label>
                <label>
                  <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('authoring.coding.outputFilenameLabel')}
                  </div>
                  <input
                    className="input mono"
                    placeholder="problem.out"
                    value={codingCfg.output_filename ?? ''}
                    onChange={(e) =>
                      patchCodingConfig((prev) => ({
                        ...prev,
                        output_filename: e.target.value,
                      }))
                    }
                  />
                </label>
              </div>
            )}

            <div>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '6px' }}>
                {t('authoring.coding.allowedLanguagesLabel')}
              </div>
              <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', marginBottom: '8px' }}>
                {allLanguageChips.map((lang) => {
                  const active = codingCfg.allowed_languages.includes(lang.id);
                  return (
                    <button
                      key={lang.id}
                      type="button"
                      className={`btn btn-sm${active ? ' btn-primary' : ''}`}
                      aria-pressed={active}
                      onClick={() => toggleLanguage(lang.id)}
                    >
                      <span>{lang.label}</span>
                      <span className="mono" style={{ fontSize: '11px', opacity: 0.85 }}>
                        ({lang.id})
                      </span>
                    </button>
                  );
                })}
              </div>
              <div style={{ display: 'flex', gap: '6px', maxWidth: '300px' }}>
                <input
                  className="input mono"
                  style={{ padding: '5px 8px', fontSize: '12.5px' }}
                  placeholder={t('authoring.coding.customLangPlaceholder')}
                  value={customLangInput}
                  onChange={(e) => setCustomLangInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      handleAddCustomLanguage();
                    }
                  }}
                />
                <button type="button" className="btn btn-sm" onClick={handleAddCustomLanguage}>
                  {t('authoring.coding.addLanguage')}
                </button>
              </div>
            </div>
          </div>
        </section>

        <section className="card">
          <div className="card-head">
            <strong>{t('authoring.coding.limitsCardTitle')}</strong>
            <span className="badge mono">precision_sandbox</span>
          </div>
          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: '10px' }}>
              <label>
                <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.coding.timeLimitLabel')}
                </div>
                <input
                  type="number"
                  className="input mono"
                  min={100}
                  max={60000}
                  placeholder="1000"
                  value={codingCfg.time_limit_ms ?? ''}
                  onChange={(e) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      time_limit_ms: e.target.value === '' ? undefined : Number(e.target.value),
                    }))
                  }
                />
              </label>
              <label>
                <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.coding.memoryLimitLabel')}
                </div>
                <input
                  type="number"
                  className="input mono"
                  min={16}
                  max={4096}
                  placeholder="256"
                  value={codingCfg.memory_limit_mb ?? ''}
                  onChange={(e) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      memory_limit_mb: e.target.value === '' ? undefined : Number(e.target.value),
                    }))
                  }
                />
              </label>
              <label>
                <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.coding.outputLimitLabel')}
                </div>
                <input
                  type="number"
                  className="input mono"
                  min={64}
                  value={codingCfg.output_limit_kb ?? ''}
                  placeholder="16384"
                  onChange={(e) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      output_limit_kb: e.target.value ? Number(e.target.value) : undefined,
                    }))
                  }
                />
              </label>
            </div>

            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: '10px' }}>
              <label>
                <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-soft)' }}>
                  {t('authoring.coding.compileTimeLimitLabel')}
                </div>
                <input
                  type="number"
                  className="input mono"
                  min={1000}
                  placeholder="10000"
                  value={codingCfg.compile_time_limit_ms ?? ''}
                  onChange={(e) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      compile_time_limit_ms: e.target.value ? Number(e.target.value) : undefined,
                    }))
                  }
                />
              </label>
              <label>
                <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-soft)' }}>
                  {t('authoring.coding.compileMemoryLimitLabel')}
                </div>
                <input
                  type="number"
                  className="input mono"
                  min={128}
                  placeholder="1024"
                  value={codingCfg.compile_memory_limit_mb ?? ''}
                  onChange={(e) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      compile_memory_limit_mb: e.target.value ? Number(e.target.value) : undefined,
                    }))
                  }
                />
              </label>
              <label>
                <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-soft)' }}>
                  {t('authoring.coding.batchSizeLabel')}
                </div>
                <input
                  type="number"
                  className="input mono"
                  min={1}
                  max={256}
                  placeholder="4"
                  value={codingCfg.batch_size ?? ''}
                  onChange={(e) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      batch_size: e.target.value ? Number(e.target.value) : undefined,
                    }))
                  }
                />
              </label>
            </div>

            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={Boolean(codingCfg.forbid_pragma_optimize)}
                onChange={(e) =>
                  patchCodingConfig((prev) => ({
                    ...prev,
                    forbid_pragma_optimize: e.target.checked,
                  }))
                }
              />
              <span style={{ fontSize: '13.5px', fontWeight: 600 }}>
                {t('authoring.coding.forbidPragmaLabel')}
              </span>
            </label>

            {extraCompileEntries.length > 0 && (
              <div>
                <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-soft)' }}>
                  {t('authoring.coding.extraCompileFilesLabel')}
                </div>
                <div style={{ fontSize: '11.5px', color: 'var(--text-soft)', marginBottom: '6px' }}>
                  {t('authoring.coding.extraCompileFilesHint')}
                </div>
                <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                  {extraCompileEntries.map((entry) => {
                    const selected = (codingCfg.extra_compile_files ?? []).includes(entry.path);
                    return (
                      <label
                        key={entry.path}
                        style={{
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: '5px',
                          padding: '3px 8px',
                          borderRadius: '999px',
                          fontSize: '12px',
                          border: entry.stale
                            ? '1px solid var(--danger, #dc2626)'
                            : selected
                              ? '1px solid var(--accent)'
                              : '1px solid var(--border)',
                          background: selected ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                          cursor: 'pointer',
                        }}
                      >
                        <input
                          type="checkbox"
                          checked={selected}
                          onChange={() =>
                            patchCodingConfig((prev) => {
                              const cur = new Set(prev.extra_compile_files ?? []);
                              if (cur.has(entry.path)) cur.delete(entry.path);
                              else cur.add(entry.path);
                              return { ...prev, extra_compile_files: Array.from(cur) };
                            })
                          }
                        />
                        <span className="mono">{entry.path}</span>
                        {entry.stale && (
                          <span className="badge badge-err" style={{ fontSize: '10.5px', padding: '1px 6px' }}>
                            {t('authoring.coding.staleFileBadge')}
                          </span>
                        )}
                      </label>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        </section>
      </div>

      {/* Row 2: Checker (Standard) or Interactor (Interactive) */}
      {(codingCfg.judge_mode === 'standard' || codingCfg.judge_mode === 'interactive') && (
        <section className="card">
          <div className="card-head">
            <strong>
              {codingCfg.judge_mode === 'interactive'
                ? t('authoring.coding.interactorSectionTitle')
                : t('authoring.coding.checkerSectionTitle')}
            </strong>
            <span className="badge badge-warn">{t('authoring.coding.controlPlaneOnlyBadge')}</span>
          </div>
          <div className="card-pad">
            {codingCfg.judge_mode === 'standard' ? (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(190px, 1fr))', gap: '8px' }}>
                  {(
                    [
                      { kind: 'token_ignore_ws' as const, title: t('authoring.coding.checkerTokenIgnoreWs') },
                      { kind: 'strict_bytes' as const, title: t('authoring.coding.checkerStrictBytes') },
                      { kind: 'float_tolerance' as const, title: t('authoring.coding.checkerFloatTolerance') },
                      { kind: 'custom_testlib' as const, title: t('authoring.coding.checkerCustomTestlib') },
                    ] as const
                  ).map((opt) => {
                    const active = (codingCfg.checker?.kind ?? 'token_ignore_ws') === opt.kind;
                    return (
                      <button
                        key={opt.kind}
                        type="button"
                        onClick={() =>
                          patchCodingConfig((prev) => ({
                            ...prev,
                            checker: {
                              kind: opt.kind as CheckerKind,
                              ...(opt.kind === 'float_tolerance'
                                ? {
                                    abs_tol: prev.checker?.abs_tol ?? 1e-6,
                                    rel_tol: prev.checker?.rel_tol ?? 1e-6,
                                  }
                                : {}),
                              ...(opt.kind === 'custom_testlib'
                                ? {
                                    ...(prev.checker?.binary_path && !prev.checker?.source_path
                                      ? { binary_path: prev.checker.binary_path }
                                      : {
                                          source_path: prev.checker?.source_path ?? sourceFiles[0]?.path ?? '',
                                          language: prev.checker?.language ?? 'cpp',
                                        }),
                                    time_limit_ms: prev.checker?.time_limit_ms ?? 2000,
                                    memory_limit_mb: prev.checker?.memory_limit_mb ?? 512,
                                  }
                                : {}),
                            },
                          }))
                        }
                        style={{
                          textAlign: 'left',
                          padding: '10px 12px',
                          borderRadius: 'var(--radius-sm)',
                          border: active ? '2px solid var(--accent)' : '1px solid var(--border)',
                          background: active ? 'var(--accent-soft)' : 'var(--surface-subtle)',
                          cursor: 'pointer',
                        }}
                      >
                        <div style={{ fontWeight: 700, fontSize: '13.5px', color: 'var(--text)' }}>
                          {opt.title}
                        </div>
                        <div className="mono" style={{ fontSize: '11.5px', color: 'var(--text-soft)', marginTop: '2px' }}>
                          {opt.kind}
                        </div>
                      </button>
                    );
                  })}
                </div>

                {codingCfg.checker?.kind === 'float_tolerance' && (
                  <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '10px', maxWidth: '460px' }}>
                    <label>
                      <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                        {t('authoring.coding.absTolLabel')} (abs_tol)
                      </div>
                      <input
                        type="number"
                        step="any"
                        className="input mono"
                        value={codingCfg.checker.abs_tol ?? 1e-6}
                        onChange={(e) =>
                          patchCodingConfig((prev) => ({
                            ...prev,
                            checker: {
                              ...(prev.checker ?? { kind: 'float_tolerance' }),
                              abs_tol: Number(e.target.value),
                            },
                          }))
                        }
                      />
                    </label>
                    <label>
                      <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                        {t('authoring.coding.relTolLabel')} (rel_tol)
                      </div>
                      <input
                        type="number"
                        step="any"
                        className="input mono"
                        value={codingCfg.checker.rel_tol ?? 1e-6}
                        onChange={(e) =>
                          patchCodingConfig((prev) => ({
                            ...prev,
                            checker: {
                              ...(prev.checker ?? { kind: 'float_tolerance' }),
                              rel_tol: Number(e.target.value),
                            },
                          }))
                        }
                      />
                    </label>
                  </div>
                )}

                {codingCfg.checker?.kind === 'custom_testlib' && (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                    <div style={{ display: 'inline-flex', gap: '6px' }}>
                      <button
                        type="button"
                        data-testid="checker-mode-source"
                        className={`btn btn-xs${effectiveCheckerMode === 'source' ? ' btn-primary' : ''}`}
                        onClick={() => handleCheckerExecModeChange('source')}
                      >
                        {t('authoring.coding.helperSourceMode')}
                      </button>
                      <button
                        type="button"
                        data-testid="checker-mode-binary"
                        className={`btn btn-xs${effectiveCheckerMode === 'binary' ? ' btn-primary' : ''}`}
                        onClick={() => handleCheckerExecModeChange('binary')}
                      >
                        {t('authoring.coding.helperBinaryMode')}
                      </button>
                    </div>

                    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: '10px' }}>
                      {effectiveCheckerMode === 'source' ? (
                        <>
                          <label>
                            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                              {t('authoring.coding.sourcePathLabel')}
                            </div>
                            <input
                              list="coding-dataset-sources"
                              className="input mono"
                              placeholder="checker/spj.cpp"
                              value={codingCfg.checker.source_path ?? ''}
                              onChange={(e) =>
                                patchCodingConfig((prev) => ({
                                  ...prev,
                                  checker: {
                                    ...(prev.checker ?? { kind: 'custom_testlib' }),
                                    source_path: e.target.value || undefined,
                                    binary_path: undefined,
                                  },
                                }))
                              }
                            />
                          </label>
                          <label>
                            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                              {t('authoring.coding.helperLanguageLabel')}
                            </div>
                            <input
                              className="input mono"
                              placeholder="cpp"
                              value={codingCfg.checker.language ?? 'cpp'}
                              onChange={(e) =>
                                patchCodingConfig((prev) => ({
                                  ...prev,
                                  checker: {
                                    ...(prev.checker ?? { kind: 'custom_testlib' }),
                                    language: e.target.value || undefined,
                                  },
                                }))
                              }
                            />
                          </label>
                        </>
                      ) : (
                        <label>
                          <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                            {t('authoring.coding.binaryPathLabel')}
                          </div>
                          <input
                            list="coding-dataset-all"
                            className="input mono"
                            placeholder="checker/spj"
                            value={codingCfg.checker.binary_path ?? ''}
                            onChange={(e) =>
                              patchCodingConfig((prev) => ({
                                ...prev,
                                checker: {
                                  ...(prev.checker ?? { kind: 'custom_testlib' }),
                                  binary_path: e.target.value || undefined,
                                  source_path: undefined,
                                },
                              }))
                            }
                          />
                        </label>
                      )}
                      <label>
                        <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                          {t('authoring.coding.helperTimeLimitLabel')}
                        </div>
                        <input
                          type="number"
                          className="input mono"
                          value={codingCfg.checker.time_limit_ms ?? ''}
                          placeholder="2000"
                          onChange={(e) =>
                            patchCodingConfig((prev) => ({
                              ...prev,
                              checker: {
                                ...(prev.checker ?? { kind: 'custom_testlib' }),
                                time_limit_ms: e.target.value ? Number(e.target.value) : undefined,
                              },
                            }))
                          }
                        />
                      </label>
                      <label>
                        <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                          {t('authoring.coding.helperMemoryLimitLabel')}
                        </div>
                        <input
                          type="number"
                          className="input mono"
                          value={codingCfg.checker.memory_limit_mb ?? ''}
                          placeholder="512"
                          onChange={(e) =>
                            patchCodingConfig((prev) => ({
                              ...prev,
                              checker: {
                                ...(prev.checker ?? { kind: 'custom_testlib' }),
                                memory_limit_mb: e.target.value ? Number(e.target.value) : undefined,
                              },
                            }))
                          }
                        />
                      </label>
                    </div>
                  </div>
                )}
              </div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                <div style={{ display: 'inline-flex', gap: '6px' }}>
                  <button
                    type="button"
                    data-testid="interactor-mode-source"
                    className={`btn btn-xs${effectiveInteractorMode === 'source' ? ' btn-primary' : ''}`}
                    onClick={() => handleInteractorExecModeChange('source')}
                  >
                    {t('authoring.coding.helperSourceMode')}
                  </button>
                  <button
                    type="button"
                    data-testid="interactor-mode-binary"
                    className={`btn btn-xs${effectiveInteractorMode === 'binary' ? ' btn-primary' : ''}`}
                    onClick={() => handleInteractorExecModeChange('binary')}
                  >
                    {t('authoring.coding.helperBinaryMode')}
                  </button>
                </div>

                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(190px, 1fr))', gap: '12px' }}>
                  {effectiveInteractorMode === 'source' ? (
                    <>
                      <label>
                        <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                          {t('authoring.coding.sourcePathLabel')}
                        </div>
                        <input
                          list="coding-dataset-sources"
                          className="input mono"
                          placeholder="interactor.cpp"
                          value={codingCfg.interactor?.source_path ?? ''}
                          onChange={(e) =>
                            patchCodingConfig((prev) => ({
                              ...prev,
                              interactor: {
                                ...(prev.interactor ?? {}),
                                source_path: e.target.value || undefined,
                                binary_path: undefined,
                              },
                            }))
                          }
                        />
                      </label>
                      <label>
                        <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                          {t('authoring.coding.helperLanguageLabel')}
                        </div>
                        <input
                          className="input mono"
                          placeholder="cpp"
                          value={codingCfg.interactor?.language ?? ''}
                          onChange={(e) =>
                            patchCodingConfig((prev) => ({
                              ...prev,
                              interactor: {
                                ...(prev.interactor ?? {}),
                                language: e.target.value || undefined,
                              },
                            }))
                          }
                        />
                      </label>
                    </>
                  ) : (
                    <label>
                      <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                        {t('authoring.coding.binaryPathLabel')}
                      </div>
                      <input
                        list="coding-dataset-all"
                        className="input mono"
                        placeholder="interactor"
                        value={codingCfg.interactor?.binary_path ?? ''}
                        onChange={(e) =>
                          patchCodingConfig((prev) => ({
                            ...prev,
                            interactor: {
                              ...(prev.interactor ?? {}),
                              binary_path: e.target.value || undefined,
                              source_path: undefined,
                            },
                          }))
                        }
                      />
                    </label>
                  )}
                  <label>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.coding.interactorTimeLimitLabel')}
                    </div>
                    <input
                      type="number"
                      className="input mono"
                      min={100}
                      placeholder="2000"
                      value={codingCfg.interactor?.time_limit_ms ?? ''}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          interactor: {
                            ...(prev.interactor ?? {}),
                            time_limit_ms: e.target.value ? Number(e.target.value) : undefined,
                          },
                        }))
                      }
                    />
                  </label>
                  <label>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.coding.interactorMemoryLimitLabel')}
                    </div>
                    <input
                      type="number"
                      className="input mono"
                      min={16}
                      placeholder="512"
                      value={codingCfg.interactor?.memory_limit_mb ?? ''}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          interactor: {
                            ...(prev.interactor ?? {}),
                            memory_limit_mb: e.target.value ? Number(e.target.value) : undefined,
                          },
                        }))
                      }
                    />
                  </label>
                  <label>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.coding.clockLimitLabel')}
                    </div>
                    <input
                      type="number"
                      className="input mono"
                      min={500}
                      placeholder="6000"
                      value={codingCfg.interactor?.clock_limit_ms ?? ''}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          interactor: {
                            ...(prev.interactor ?? {}),
                            clock_limit_ms: e.target.value ? Number(e.target.value) : undefined,
                          },
                        }))
                      }
                    />
                  </label>
                  <label>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.coding.gracePeriodLabel')}
                    </div>
                    <input
                      type="number"
                      className="input mono"
                      min={100}
                      placeholder="500"
                      value={codingCfg.interactor?.grace_period_ms ?? ''}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          interactor: {
                            ...(prev.interactor ?? {}),
                            grace_period_ms: e.target.value ? Number(e.target.value) : undefined,
                          },
                        }))
                      }
                    />
                  </label>
                  <label>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.coding.logVisibilityLabel')}
                    </div>
                    <select
                      className="input"
                      value={codingCfg.interactor?.log_visibility ?? 'after_close'}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          interactor: {
                            ...(prev.interactor ?? {}),
                            log_visibility: e.target.value as CaseVisibility,
                          },
                        }))
                      }
                    >
                      <option value="public">{t('authoring.coding.visPublic')}</option>
                      <option value="after_close">{t('authoring.coding.visAfterClose')}</option>
                      <option value="hidden">{t('authoring.coding.visHidden')}</option>
                    </select>
                  </label>
                  <label>
                    <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('authoring.coding.maxLogBytesLabel')}
                    </div>
                    <input
                      type="number"
                      className="input mono"
                      min={256}
                      placeholder="65536"
                      value={codingCfg.interactor?.max_log_bytes ?? ''}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          interactor: {
                            ...(prev.interactor ?? {}),
                            max_log_bytes: e.target.value ? Number(e.target.value) : undefined,
                          },
                        }))
                      }
                    />
                  </label>
                  <label style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', paddingTop: '20px' }}>
                    <input
                      type="checkbox"
                      checked={Boolean(codingCfg.interactor?.export_log)}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          interactor: {
                            ...(prev.interactor ?? {}),
                            export_log: e.target.checked,
                          },
                        }))
                      }
                    />
                    <span style={{ fontSize: '13.5px', fontWeight: 600 }}>
                      {t('authoring.coding.exportLogLabel')}
                    </span>
                  </label>
                </div>
              </div>
            )}
          </div>
        </section>
      )}

      {/* Row 3: Test Cases & Subtasks Builder */}
      <section className="card">
        <div className="card-head">
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
            <strong>{t('authoring.coding.scoringSectionTitle')}</strong>
            <div style={{ display: 'inline-flex', gap: '4px' }}>
              <button
                type="button"
                className={`btn btn-xs${isSubtaskMode ? ' btn-primary' : ''}`}
                onClick={() => switchScoringStructure('subtasks')}
              >
                {t('authoring.coding.structureSubtasks')}
              </button>
              <button
                type="button"
                className={`btn btn-xs${!isSubtaskMode ? ' btn-primary' : ''}`}
                onClick={() => switchScoringStructure('cases')}
              >
                {t('authoring.coding.structureCases')}
              </button>
            </div>
          </div>

          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
            <span className={`badge mono ${totalPoints === 100 ? 'badge-ok' : 'badge-warn'}`}>
              {t('authoring.coding.totalPointsLabel', { points: totalPoints })}
            </span>
            <button
              type="button"
              className="btn btn-sm"
              data-testid="coding-auto-pair-btn"
              onClick={onAutoPairFromDataset}
            >
              {t('authoring.coding.autoPairBtn')}
            </button>
            {isSubtaskMode ? (
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() =>
                  patchCodingConfig((prev) => {
                    const list = prev.subtasks ?? [];
                    const nextId = `sub${list.length + 1}`;
                    return {
                      ...prev,
                      subtasks: [
                        ...list,
                        {
                          id: nextId,
                          label: `Subtask ${list.length + 1}`,
                          points: 10,
                          scoring_mode: 'min',
                          fail_fast: true,
                          visibility: 'hidden',
                          cases: [
                            {
                              id: `${nextId}_c1`,
                              input: inputFiles[0]?.path ?? '',
                              ...(outputFiles[0]?.path ? { output: outputFiles[0].path } : {}),
                              visibility: 'hidden',
                            },
                          ],
                        },
                      ],
                    };
                  })
                }
              >
                + {t('authoring.coding.addSubtask')}
              </button>
            ) : (
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() =>
                  patchCodingConfig((prev) => {
                    const list = prev.cases ?? [];
                    return {
                      ...prev,
                      cases: [
                        ...list,
                        {
                          id: `c${list.length + 1}`,
                          input: inputFiles[list.length]?.path ?? '',
                          ...(outputFiles[list.length]?.path
                            ? { output: outputFiles[list.length].path }
                            : {}),
                          points: 10,
                          visibility: 'hidden',
                        },
                      ],
                    };
                  })
                }
              >
                + {t('authoring.coding.addCase')}
              </button>
            )}
          </div>
        </div>

        <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          {isSubtaskMode ? (
            (codingCfg.subtasks ?? []).map((st, stIdx) => (
              <div
                key={`${st.id}-${stIdx}`}
                style={{
                  border: '1px solid var(--border-strong)',
                  borderRadius: 'var(--radius)',
                  overflow: 'hidden',
                }}
              >
                <div
                  style={{
                    background: 'var(--surface-subtle)',
                    padding: '10px 14px',
                    borderBottom: '1px solid var(--border)',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: '10px',
                    flexWrap: 'wrap',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                    <input
                      className="input mono"
                      style={{ width: '92px', padding: '4px 8px', fontSize: '13px', fontWeight: 700 }}
                      placeholder={t('authoring.coding.subtaskIdPlaceholder')}
                      value={st.id}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          subtasks: (prev.subtasks ?? []).map((item, i) =>
                            i === stIdx ? { ...item, id: e.target.value } : item,
                          ),
                        }))
                      }
                    />
                    <input
                      className="input"
                      style={{ width: '200px', padding: '4px 8px', fontSize: '13px' }}
                      placeholder={t('authoring.coding.subtaskLabelPlaceholder')}
                      value={st.label ?? ''}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          subtasks: (prev.subtasks ?? []).map((item, i) =>
                            i === stIdx ? { ...item, label: e.target.value || undefined } : item,
                          ),
                        }))
                      }
                    />
                    <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '12.5px' }}>
                      <span>{t('authoring.coding.subtaskPointsLabel')}</span>
                      <input
                        type="number"
                        className="input mono"
                        style={{ width: '72px', padding: '4px 8px', fontSize: '13px' }}
                        value={st.points}
                        onChange={(e) =>
                          patchCodingConfig((prev) => ({
                            ...prev,
                            subtasks: (prev.subtasks ?? []).map((item, i) =>
                              i === stIdx ? { ...item, points: Number(e.target.value) || 0 } : item,
                            ),
                          }))
                        }
                      />
                    </label>
                    <select
                      className="input"
                      style={{ width: 'auto', padding: '4px 8px', fontSize: '12.5px' }}
                      value={st.scoring_mode ?? 'min'}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          subtasks: (prev.subtasks ?? []).map((item, i) =>
                            i === stIdx
                              ? { ...item, scoring_mode: e.target.value as ScoringMode }
                              : item,
                          ),
                        }))
                      }
                    >
                      <option value="min">{t('authoring.coding.scoringModeMin')}</option>
                      <option value="sum">{t('authoring.coding.scoringModeSum')}</option>
                    </select>
                    <select
                      className="input"
                      aria-label={t('authoring.coding.subtaskVisibilityLabel')}
                      style={{ width: 'auto', padding: '4px 8px', fontSize: '12.5px' }}
                      value={st.visibility ?? 'hidden'}
                      onChange={(e) =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          subtasks: (prev.subtasks ?? []).map((item, i) =>
                            i === stIdx
                              ? { ...item, visibility: e.target.value as CaseVisibility }
                              : item,
                          ),
                        }))
                      }
                    >
                      <option value="public">{t('authoring.coding.visPublic')}</option>
                      <option value="after_close">{t('authoring.coding.visAfterClose')}</option>
                      <option value="hidden">{t('authoring.coding.visHidden')}</option>
                    </select>
                    <label style={{ display: 'inline-flex', alignItems: 'center', gap: '5px', fontSize: '12.5px' }}>
                      <input
                        type="checkbox"
                        checked={Boolean(st.fail_fast)}
                        onChange={(e) =>
                          patchCodingConfig((prev) => ({
                            ...prev,
                            subtasks: (prev.subtasks ?? []).map((item, i) =>
                              i === stIdx ? { ...item, fail_fast: e.target.checked } : item,
                            ),
                          }))
                        }
                      />
                      <span>{t('authoring.coding.failFastLabel')}</span>
                    </label>
                  </div>

                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                    <button
                      type="button"
                      className="btn btn-xs"
                      onClick={() =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          subtasks: (prev.subtasks ?? []).map((item, i) =>
                            i === stIdx
                              ? {
                                  ...item,
                                  cases: [
                                    ...item.cases,
                                    {
                                      id: `${item.id}_c${item.cases.length + 1}`,
                                      input: '',
                                      visibility: item.visibility ?? 'hidden',
                                    },
                                  ],
                                }
                              : item,
                          ),
                        }))
                      }
                    >
                      + {t('authoring.coding.addCase')}
                    </button>
                    <button
                      type="button"
                      className="btn btn-xs btn-danger"
                      onClick={() =>
                        patchCodingConfig((prev) => ({
                          ...prev,
                          subtasks: (prev.subtasks ?? []).filter((_, i) => i !== stIdx),
                        }))
                      }
                    >
                      {t('authoring.coding.deleteSubtask')}
                    </button>
                  </div>
                </div>

                {(codingCfg.subtasks?.length ?? 0) > 1 && (
                  <div
                    style={{
                      padding: '8px 14px',
                      borderBottom: '1px solid var(--border)',
                      display: 'flex',
                      alignItems: 'center',
                      gap: '8px',
                      flexWrap: 'wrap',
                      fontSize: '12.5px',
                    }}
                  >
                    <span style={{ color: 'var(--text-soft)', fontWeight: 600 }}>
                      {t('authoring.coding.dependsOnLabel')}:
                    </span>
                    {(codingCfg.subtasks ?? [])
                      .filter((other) => other.id !== st.id)
                      .map((other) => {
                        const checked = (st.depends_on ?? []).includes(other.id);
                        return (
                          <label
                            key={other.id}
                            style={{
                              display: 'inline-flex',
                              alignItems: 'center',
                              gap: '5px',
                              padding: '2px 8px',
                              borderRadius: '999px',
                              border: checked
                                ? '1px solid var(--accent)'
                                : '1px solid var(--border)',
                              background: checked ? 'var(--accent-soft)' : 'var(--surface)',
                              cursor: 'pointer',
                            }}
                          >
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={() =>
                                patchCodingConfig((prev) => ({
                                  ...prev,
                                  subtasks: (prev.subtasks ?? []).map((item, i) => {
                                    if (i !== stIdx) return item;
                                    const cur = new Set(item.depends_on ?? []);
                                    if (cur.has(other.id)) cur.delete(other.id);
                                    else cur.add(other.id);
                                    return { ...item, depends_on: Array.from(cur) };
                                  }),
                                }))
                              }
                            />
                            <span className="mono">{other.id}</span>
                          </label>
                        );
                      })}
                  </div>
                )}

                <TestCaseRowsTable
                  cases={st.cases}
                  directData={directData}
                  onDirectDataChange={onDirectDataChange}
                  occupiedPaths={new Set([...datasetFiles.map((file) => file.path), ...(codingCfg.cases ?? []).flatMap((c) => [c.input, c.output ?? '']), ...(codingCfg.subtasks ?? []).flatMap((s) => s.cases.flatMap((c) => [c.input, c.output ?? '']))])}
                  showPoints={false}
                  onUpdateCase={(cIdx, patch) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      subtasks: (prev.subtasks ?? []).map((item, i) =>
                        i === stIdx
                          ? {
                              ...item,
                              cases: item.cases.map((c, j) => (j === cIdx ? { ...c, ...patch } : c)),
                            }
                          : item,
                      ),
                    }))
                  }
                  onRemoveCase={(cIdx) =>
                    patchCodingConfig((prev) => ({
                      ...prev,
                      subtasks: (prev.subtasks ?? []).map((item, i) =>
                        i === stIdx
                          ? { ...item, cases: item.cases.filter((_, j) => j !== cIdx) }
                          : item,
                      ),
                    }))
                  }
                />
              </div>
            ))
          ) : (
            <TestCaseRowsTable
              cases={codingCfg.cases ?? []}
              directData={directData}
              onDirectDataChange={onDirectDataChange}
              occupiedPaths={new Set([...datasetFiles.map((file) => file.path), ...(codingCfg.cases ?? []).flatMap((c) => [c.input, c.output ?? '']), ...(codingCfg.subtasks ?? []).flatMap((s) => s.cases.flatMap((c) => [c.input, c.output ?? '']))])}
              showPoints
              onUpdateCase={(idx, patch) =>
                patchCodingConfig((prev) => ({
                  ...prev,
                  cases: (prev.cases ?? []).map((c, i) => (i === idx ? { ...c, ...patch } : c)),
                }))
              }
              onRemoveCase={(idx) =>
                patchCodingConfig((prev) => ({
                  ...prev,
                  cases: (prev.cases ?? []).filter((_, i) => i !== idx),
                }))
              }
            />
          )}
        </div>
      </section>
    </div>
  );
}
