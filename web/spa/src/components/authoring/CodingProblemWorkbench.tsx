import { useMemo, useRef, useState } from 'react';
import { authoringApi } from '../../api/authoring';
import { useLocale } from '../../contexts/LocaleContext';
import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
} from '../../types/api';
import {
  DEFAULT_CODING_LANGUAGES,
  autoPairDatasetFiles,
  checkCodingSemantics,
  classifyDatasetFile,
  cleanCodingConfig,
  collectReferencedDatasetFiles,
  composeStructuredStatement,
  computeCodingTotalPoints,
  parseStructuredStatement,
  readCodingConfig,
  type CaseVisibility,
  type CheckerKind,
  type OICodingConfig,
  type SamplePair,
  type ScoringMode,
  type StructuredStatement,
  type SubtaskSpec,
  type TestCaseSpec,
} from '../../utils/codingAuthoring';
import { formatBytes } from '../../utils/format';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { CheckIcon, CopyIcon } from '../icons/Icons';
import { PluginSlotFrame } from '../plugin/PluginSlotFrame';
import { SafeMarkdown } from '../widgets/SafeMarkdown';

export type CodingWorkbenchTab = 'statement' | 'judge' | 'testdata' | 'visibility';

export interface CodingProblemWorkbenchProps {
  detail: ProblemAuthoringDetail;
  plugins: PluginListItem[];
  activePlugin: PluginListItem | null;
  activeTab: CodingWorkbenchTab;
  onTabChange: (tab: CodingWorkbenchTab) => void;
  title: string;
  onTitleChange: (next: string) => void;
  slug: string;
  onSlugChange: (next: string) => void;
  visibility: 'public' | 'private';
  onVisibilityChange: (next: 'public' | 'private') => void;
  pluginKey: string;
  onPluginKeyChange: (next: string) => void;
  statementMd: string;
  onStatementMdChange: (next: string) => void;
  configObj: Record<string, unknown>;
  configJsonText: string;
  jsonError: string | null;
  clientSchemaErrors: SchemaValidationError[];
  onConfigObjChange: (next: Record<string, unknown>) => void;
  onConfigJsonTextChange: (raw: string) => void;
  studentPreview: {
    projected: Record<string, unknown>;
    strippedPaths: string[];
  };
  dataset: DatasetSummaryView | null;
  uploadingDataset: boolean;
  onUploadArchive: (file: File | undefined) => Promise<void>;
  onUploadQuickFile: (path: string, content: string) => Promise<boolean>;
  onNotify?: (message: string) => void;
}

export function CodingProblemWorkbench({
  detail,
  plugins,
  activePlugin,
  activeTab,
  onTabChange,
  title,
  onTitleChange,
  slug,
  onSlugChange,
  visibility,
  onVisibilityChange,
  pluginKey,
  onPluginKeyChange,
  statementMd,
  onStatementMdChange,
  configObj,
  configJsonText,
  jsonError,
  clientSchemaErrors,
  onConfigObjChange,
  onConfigJsonTextChange,
  studentPreview,
  dataset,
  uploadingDataset,
  onUploadArchive,
  onUploadQuickFile,
  onNotify,
}: CodingProblemWorkbenchProps) {
  const { locale, t } = useLocale();
  const archiveInputRef = useRef<HTMLInputElement | null>(null);

  const [statementMode, setStatementMode] = useState<'structured' | 'raw'>('structured');
  const [judgeEditMode, setJudgeEditMode] = useState<'visual' | 'slot' | 'json'>('visual');
  const [customLangInput, setCustomLangInput] = useState('');
  const [copiedSampleId, setCopiedSampleId] = useState<string | null>(null);
  const [showQuickFile, setShowQuickFile] = useState(false);
  const [quickFilePath, setQuickFilePath] = useState('');
  const [quickFileContent, setQuickFileContent] = useState('');

  const codingCfg = useMemo(() => readCodingConfig(configObj), [configObj]);
  const datasetFiles = useMemo(() => dataset?.files ?? [], [dataset]);
  const referencedFiles = useMemo(() => collectReferencedDatasetFiles(codingCfg), [codingCfg]);
  const totalPoints = useMemo(() => computeCodingTotalPoints(codingCfg), [codingCfg]);
  const semanticIssues = useMemo(
    () => checkCodingSemantics(codingCfg, datasetFiles),
    [codingCfg, datasetFiles],
  );
  const structuredStatement = useMemo(() => parseStructuredStatement(statementMd), [statementMd]);

  const problemEditorSlotSpec = activePlugin?.manifest?.ui_slots?.problem_editor;
  const problemEditorPayload = useMemo(
    () => ({
      problem_config: configObj,
      problem_config_schema: activePlugin?.manifest?.problem_config_schema,
      dataset_files_summary: dataset,
    }),
    [configObj, activePlugin, dataset],
  );

  const isSubtaskMode = Boolean(codingCfg.subtasks && codingCfg.subtasks.length > 0);
  const inputFiles = useMemo(
    () => datasetFiles.filter((f) => classifyDatasetFile(f.path) === 'input'),
    [datasetFiles],
  );
  const outputFiles = useMemo(
    () => datasetFiles.filter((f) => classifyDatasetFile(f.path) === 'output'),
    [datasetFiles],
  );
  const sourceFiles = useMemo(
    () => datasetFiles.filter((f) => classifyDatasetFile(f.path) === 'source'),
    [datasetFiles],
  );
  const compileExtraCandidates = useMemo(
    () =>
      datasetFiles.filter((f) => {
        const role = classifyDatasetFile(f.path);
        return role === 'header' || role === 'source';
      }),
    [datasetFiles],
  );

  const patchCodingConfig = (updater: (prev: OICodingConfig) => OICodingConfig) => {
    const next = updater(codingCfg);
    onConfigObjChange(cleanCodingConfig(next));
  };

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

  const toggleLanguage = (langId: string) => {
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
          points: flat.reduce((sum, tc) => sum + (tc.points && tc.points > 0 ? tc.points : 10), 0) || 100,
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

  const handleAutoPairFromDataset = () => {
    const pairs = autoPairDatasetFiles(datasetFiles);
    if (pairs.length === 0) {
      onNotify?.(t('authoring.coding.autoPairEmpty'));
      return;
    }

    patchCodingConfig((prev) => {
      const grouped = new Map<string, TestCaseSpec[]>();
      for (const p of pairs) {
        const key = p.subtaskHint ?? 'sub1';
        const list = grouped.get(key) ?? [];
        list.push({
          id: p.id,
          input: p.input,
          ...(p.output ? { output: p.output } : {}),
          visibility: 'hidden',
        });
        grouped.set(key, list);
      }

      if (grouped.size > 1 || isSubtaskMode) {
        const keys = Array.from(grouped.keys());
        const base = Math.floor(100 / keys.length);
        const rem = 100 - base * keys.length;
        const subtasks: SubtaskSpec[] = keys.map((key, idx) => ({
          id: key,
          label: `Subtask ${idx + 1}`,
          points: base + (idx === keys.length - 1 ? rem : 0),
          scoring_mode: 'min',
          ...(idx > 0 ? { depends_on: [keys[idx - 1]] } : {}),
          fail_fast: true,
          visibility: idx === 0 ? 'public' : 'hidden',
          cases: grouped.get(key) ?? [],
        }));
        const next: OICodingConfig = { ...prev, subtasks };
        delete next.cases;
        return next;
      }

      const per = Math.floor(100 / pairs.length);
      const rem = 100 - per * pairs.length;
      const cases: TestCaseSpec[] = pairs.map((p, idx) => ({
        id: p.id,
        input: p.input,
        ...(p.output ? { output: p.output } : {}),
        points: per + (idx === pairs.length - 1 ? rem : 0),
        visibility: idx === 0 ? 'public' : 'hidden',
      }));
      const next: OICodingConfig = { ...prev, cases };
      delete next.subtasks;
      return next;
    });

    onNotify?.(t('authoring.coding.autoPairApplied', { count: pairs.length }));
  };

  async function handleSubmitQuickFile() {
    if (!quickFilePath.trim()) return;
    const ok = await onUploadQuickFile(quickFilePath.trim(), quickFileContent);
    if (ok) {
      setQuickFilePath('');
      setQuickFileContent('');
      setShowQuickFile(false);
    }
  }

  const allLanguageChips = useMemo(() => {
    const known = new Map<string, string>(DEFAULT_CODING_LANGUAGES.map((l) => [l.id, l.label]));
    for (const id of codingCfg.allowed_languages) {
      if (!known.has(id)) known.set(id, id);
    }
    return Array.from(known.entries()).map(([id, label]) => ({ id, label }));
  }, [codingCfg.allowed_languages]);

  const roleBadge = (filePath: string): { label: string; cls: string } => {
    const role = classifyDatasetFile(filePath);
    if (role === 'input') return { label: t('authoring.coding.fileRoleInput'), cls: 'badge-accent' };
    if (role === 'output') return { label: t('authoring.coding.fileRoleOutput'), cls: 'badge-ok' };
    if (role === 'source') return { label: t('authoring.coding.fileRoleSource'), cls: 'badge-purple' };
    if (role === 'header') return { label: t('authoring.coding.fileRoleHeader'), cls: 'badge-warn' };
    return { label: t('authoring.coding.fileRoleOther'), cls: '' };
  };

  const semanticErrorCount = semanticIssues.filter((i) => i.severity === 'error').length;

  return (
    <div
      data-testid="coding-authoring-workbench"
      style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
    >
      {/* Hidden archive input kept mounted across tabs for reliable dataset archive uploads */}
      <input
        ref={archiveInputRef}
        type="file"
        accept=".tar,.tar.gz,.tgz"
        style={{ display: 'none' }}
        onChange={(e) => {
          const f = e.target.files?.[0];
          void onUploadArchive(f).finally(() => {
            if (archiveInputRef.current) archiveInputRef.current.value = '';
          });
        }}
      />

      {/* Shared datalists for dataset file path autocompletion */}
      <datalist id="coding-dataset-inputs">
        {inputFiles.map((f) => (
          <option key={f.path} value={f.path} />
        ))}
      </datalist>
      <datalist id="coding-dataset-outputs">
        {outputFiles.map((f) => (
          <option key={f.path} value={f.path} />
        ))}
      </datalist>
      <datalist id="coding-dataset-sources">
        {sourceFiles.map((f) => (
          <option key={f.path} value={f.path} />
        ))}
      </datalist>

      {/* LibreOJ-style Problem Identity & Metadata Header */}
      <section className="card" style={{ padding: '16px 20px' }}>
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: '8px',
            flexWrap: 'wrap',
            marginBottom: '12px',
          }}
        >
          <span className="badge badge-accent mono">{pluginKey}</span>
          <span className="badge">
            {codingCfg.judge_mode === 'interactive'
              ? t('authoring.coding.judgeModeInteractive')
              : t('authoring.coding.judgeModeStandard')}
          </span>
          <span className="badge mono">
            {codingCfg.time_limit_ms} ms / {codingCfg.memory_limit_mb} MiB
          </span>
          <span className={`badge mono ${totalPoints === 100 ? 'badge-ok' : 'badge-warn'}`}>
            {t('authoring.coding.totalPointsLabel', { points: totalPoints })}
          </span>
          <span className="badge mono">draft v{detail.draft_version ?? 1}</span>
        </div>

        <div
          style={{
            display: 'grid',
            gridTemplateColumns: 'minmax(240px, 2fr) minmax(160px, 1fr) minmax(130px, 0.7fr) minmax(200px, 1.1fr)',
            gap: '10px',
            alignItems: 'end',
          }}
        >
          <label>
            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-muted)' }}>
              {t('authoring.fieldTitle')}
            </div>
            <input
              className="input"
              style={{ fontWeight: 600 }}
              aria-label={t('authoring.fieldTitle')}
              value={title}
              onChange={(e) => onTitleChange(e.target.value)}
            />
          </label>
          <label>
            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-muted)' }}>
              {t('authoring.fieldSlug')}
            </div>
            <input
              className="input mono"
              aria-label={t('authoring.fieldSlug')}
              value={slug}
              onChange={(e) => onSlugChange(e.target.value)}
            />
          </label>
          <label>
            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-muted)' }}>
              {t('authoring.fieldVisibility')}
            </div>
            <select
              className="input"
              aria-label={t('authoring.fieldVisibility')}
              value={visibility}
              onChange={(e) => onVisibilityChange(e.target.value as 'public' | 'private')}
            >
              <option value="private">{t('problems.visibilityPrivate')}</option>
              <option value="public">{t('problems.visibilityPublic')}</option>
            </select>
          </label>
          <label>
            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-muted)' }}>
              {t('authoring.fieldPlugin')}
            </div>
            <select
              className="input mono"
              aria-label={t('authoring.fieldPlugin')}
              value={pluginKey}
              onChange={(e) => onPluginKeyChange(e.target.value)}
            >
              {plugins.map((p) => {
                const key = `${p.plugin_id}@${p.version}`;
                return (
                  <option key={key} value={key}>
                    {key}
                  </option>
                );
              })}
            </select>
          </label>
        </div>
      </section>

      {/* LibreOJ 4-Tab Horizontal Sub-Navigation */}
      <div className="va-subtabs" style={{ marginBottom: 0 }}>
        <div className="va-subtab-list" role="tablist">
          {(
            [
              {
                id: 'statement' as const,
                label: t('authoring.coding.tabStatement'),
                badge: t('authoring.coding.samplesBadge', { count: structuredStatement.samples.length }),
              },
              {
                id: 'judge' as const,
                label: t('authoring.coding.tabJudge'),
                badge: isSubtaskMode
                  ? t('authoring.coding.subtasksBadge', { count: codingCfg.subtasks?.length ?? 0 })
                  : t('authoring.coding.casesBadge', { count: codingCfg.cases?.length ?? 0 }),
              },
              {
                id: 'testdata' as const,
                label: t('authoring.coding.tabTestdata'),
                badge: `${dataset?.file_count ?? 0}`,
              },
              {
                id: 'visibility' as const,
                label: t('authoring.coding.tabVisibility'),
                badge: t('authoring.coding.strippedBadge', {
                  count: studentPreview.strippedPaths.length,
                }),
              },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              data-testid={`coding-tab-${tab.id}`}
              aria-selected={activeTab === tab.id}
              className={`va-subtab${activeTab === tab.id ? ' active' : ''}`}
              onClick={() => onTabChange(tab.id)}
            >
              <span>{tab.label}</span>
              <span className="badge mono" style={{ fontSize: '11px', padding: '1px 7px' }}>
                {tab.badge}
              </span>
            </button>
          ))}
        </div>
      </div>

      {/* Inline JSON / Schema Error Banners */}
      {jsonError && <div className="alert alert-err">{jsonError}</div>}
      {clientSchemaErrors.length > 0 && (
        <div className="alert alert-warn" data-testid="authoring-schema-errors">
          <div style={{ fontWeight: 700, marginBottom: '4px' }}>
            {t('authoring.schemaErrorsTitle')}
          </div>
          <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '13px' }}>
            {clientSchemaErrors.map((err, i) => (
              <li key={`${err.path}-${i}`}>
                <code className="mono">{err.field}</code>: {err.message}
              </li>
            ))}
          </ul>
        </div>
      )}

      {/* TAB 1: Structured Statement & Live LibreOJ Student Problem View */}
      {activeTab === 'statement' && (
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
                        <input
                          className="input"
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
                    {t('authoring.coding.timeLimitBadge', { ms: codingCfg.time_limit_ms })}
                  </span>
                  <span className="badge mono">
                    {t('authoring.coding.memoryLimitBadge', { mb: codingCfg.memory_limit_mb })}
                  </span>
                  <span className="badge">
                    {codingCfg.io_mode === 'file'
                      ? t('authoring.coding.ioModeFileBadge', {
                          input: codingCfg.input_filename || '?',
                          output: codingCfg.output_filename || '?',
                        })
                      : t('authoring.coding.ioModeStdio')}
                  </span>
                  <span className="badge badge-accent">
                    {codingCfg.judge_mode === 'interactive'
                      ? t('authoring.coding.judgeModeInteractive')
                      : t('authoring.coding.judgeModeStandard')}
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
      )}

      {/* TAB 2: Judge Settings, Checker/Interactor & Subtasks Builder */}
      {activeTab === 'judge' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '8px' }}>
            <div style={{ display: 'inline-flex', gap: '6px' }}>
              <button
                type="button"
                className={`btn btn-sm${judgeEditMode === 'visual' ? ' btn-primary' : ''}`}
                onClick={() => setJudgeEditMode('visual')}
              >
                {t('authoring.coding.modeVisual')}
              </button>
              {problemEditorSlotSpec && (
                <button
                  type="button"
                  className={`btn btn-sm${judgeEditMode === 'slot' ? ' btn-primary' : ''}`}
                  onClick={() => setJudgeEditMode('slot')}
                >
                  {t('pluginSlot.modeCustom')}
                </button>
              )}
              <button
                type="button"
                className={`btn btn-sm${judgeEditMode === 'json' ? ' btn-primary' : ''}`}
                onClick={() => setJudgeEditMode('json')}
              >
                {t('authoring.modeJson')}
              </button>
            </div>
            {semanticIssues.length > 0 && (
              <span className={`badge ${semanticErrorCount > 0 ? 'badge-err' : 'badge-warn'}`}>
                {t('authoring.coding.semanticChecksTitle')}: {semanticIssues.length}
              </span>
            )}
          </div>

          {judgeEditMode === 'slot' && activePlugin && problemEditorSlotSpec ? (
            <section className="card card-pad">
              <PluginSlotFrame
                slot="problem_editor"
                pluginId={activePlugin.plugin_id}
                resolvedVersion={activePlugin.version}
                slotSpec={problemEditorSlotSpec}
                mode="edit"
                payload={problemEditorPayload}
                onChange={(nextVal) => {
                  if (nextVal && typeof nextVal === 'object' && !Array.isArray(nextVal)) {
                    onConfigObjChange(nextVal as Record<string, unknown>);
                  }
                }}
                fallback={
                  <textarea
                    className="input mono"
                    rows={16}
                    value={configJsonText}
                    onChange={(e) => onConfigJsonTextChange(e.target.value)}
                  />
                }
              />
            </section>
          ) : judgeEditMode === 'json' ? (
            <section className="card card-pad">
              <textarea
                className="input mono"
                data-testid="problem-config-json-editor"
                rows={18}
                value={configJsonText}
                onChange={(e) => onConfigJsonTextChange(e.target.value)}
              />
            </section>
          ) : (
            <>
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
                          value={codingCfg.time_limit_ms}
                          onChange={(e) =>
                            patchCodingConfig((prev) => ({
                              ...prev,
                              time_limit_ms: Number(e.target.value) || 0,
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
                          value={codingCfg.memory_limit_mb}
                          onChange={(e) =>
                            patchCodingConfig((prev) => ({
                              ...prev,
                              memory_limit_mb: Number(e.target.value) || 0,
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

                    {compileExtraCandidates.length > 0 && (
                      <div>
                        <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-soft)' }}>
                          {t('authoring.coding.extraCompileFilesLabel')}
                        </div>
                        <div style={{ fontSize: '11.5px', color: 'var(--text-soft)', marginBottom: '6px' }}>
                          {t('authoring.coding.extraCompileFilesHint')}
                        </div>
                        <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                          {compileExtraCandidates.map((f) => {
                            const selected = (codingCfg.extra_compile_files ?? []).includes(f.path);
                            return (
                              <label
                                key={f.path}
                                style={{
                                  display: 'inline-flex',
                                  alignItems: 'center',
                                  gap: '5px',
                                  padding: '3px 8px',
                                  borderRadius: '999px',
                                  fontSize: '12px',
                                  border: selected ? '1px solid var(--accent)' : '1px solid var(--border)',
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
                                      if (cur.has(f.path)) cur.delete(f.path);
                                      else cur.add(f.path);
                                      return { ...prev, extra_compile_files: Array.from(cur) };
                                    })
                                  }
                                />
                                <span className="mono">{f.path}</span>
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
                                          source_path: prev.checker?.source_path ?? sourceFiles[0]?.path ?? '',
                                          language: prev.checker?.language ?? 'cpp',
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
                        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: '10px' }}>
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
                                    binary_path: e.target.value ? undefined : prev.checker?.binary_path,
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
                      )}
                    </div>
                  ) : (
                    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(190px, 1fr))', gap: '12px' }}>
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
                                binary_path: e.target.value ? undefined : prev.interactor?.binary_path,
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
                  )}
                </div>
              </section>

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
                      onClick={handleAutoPairFromDataset}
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

                        <table className="tbl" style={{ fontSize: '13px' }}>
                          <thead>
                            <tr>
                              <th style={{ width: '110px' }}>{t('authoring.coding.caseIdCol')}</th>
                              <th>{t('authoring.coding.caseInputCol')}</th>
                              <th>{t('authoring.coding.caseOutputCol')}</th>
                              <th style={{ width: '130px' }}>{t('authoring.coding.caseVisibilityCol')}</th>
                              <th style={{ width: '70px' }} />
                            </tr>
                          </thead>
                          <tbody>
                            {st.cases.map((tc, cIdx) => (
                              <tr key={`${tc.id}-${cIdx}`}>
                                <td>
                                  <input
                                    className="input mono"
                                    style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                    value={tc.id}
                                    onChange={(e) =>
                                      patchCodingConfig((prev) => ({
                                        ...prev,
                                        subtasks: (prev.subtasks ?? []).map((item, i) =>
                                          i === stIdx
                                            ? {
                                                ...item,
                                                cases: item.cases.map((c, j) =>
                                                  j === cIdx ? { ...c, id: e.target.value } : c,
                                                ),
                                              }
                                            : item,
                                        ),
                                      }))
                                    }
                                  />
                                </td>
                                <td>
                                  <input
                                    list="coding-dataset-inputs"
                                    className="input mono"
                                    style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                    placeholder={t('authoring.coding.selectDatasetFile')}
                                    value={tc.input}
                                    onChange={(e) =>
                                      patchCodingConfig((prev) => ({
                                        ...prev,
                                        subtasks: (prev.subtasks ?? []).map((item, i) =>
                                          i === stIdx
                                            ? {
                                                ...item,
                                                cases: item.cases.map((c, j) =>
                                                  j === cIdx ? { ...c, input: e.target.value } : c,
                                                ),
                                              }
                                            : item,
                                        ),
                                      }))
                                    }
                                  />
                                </td>
                                <td>
                                  <input
                                    list="coding-dataset-outputs"
                                    className="input mono"
                                    style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                    placeholder={t('authoring.coding.noOutputOption')}
                                    value={tc.output ?? ''}
                                    onChange={(e) =>
                                      patchCodingConfig((prev) => ({
                                        ...prev,
                                        subtasks: (prev.subtasks ?? []).map((item, i) =>
                                          i === stIdx
                                            ? {
                                                ...item,
                                                cases: item.cases.map((c, j) =>
                                                  j === cIdx
                                                    ? { ...c, output: e.target.value || undefined }
                                                    : c,
                                                ),
                                              }
                                            : item,
                                        ),
                                      }))
                                    }
                                  />
                                </td>
                                <td>
                                  <select
                                    className="input"
                                    style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                    value={tc.visibility ?? 'hidden'}
                                    onChange={(e) =>
                                      patchCodingConfig((prev) => ({
                                        ...prev,
                                        subtasks: (prev.subtasks ?? []).map((item, i) =>
                                          i === stIdx
                                            ? {
                                                ...item,
                                                cases: item.cases.map((c, j) =>
                                                  j === cIdx
                                                    ? { ...c, visibility: e.target.value as CaseVisibility }
                                                    : c,
                                                ),
                                              }
                                            : item,
                                        ),
                                      }))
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
                                    onClick={() =>
                                      patchCodingConfig((prev) => ({
                                        ...prev,
                                        subtasks: (prev.subtasks ?? []).map((item, i) =>
                                          i === stIdx
                                            ? { ...item, cases: item.cases.filter((_, j) => j !== cIdx) }
                                            : item,
                                        ),
                                      }))
                                    }
                                  >
                                    {t('authoring.coding.removeSample')}
                                  </button>
                                </td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    ))
                  ) : (
                    <table className="tbl" style={{ fontSize: '13px' }}>
                      <thead>
                        <tr>
                          <th style={{ width: '110px' }}>{t('authoring.coding.caseIdCol')}</th>
                          <th>{t('authoring.coding.caseInputCol')}</th>
                          <th>{t('authoring.coding.caseOutputCol')}</th>
                          <th style={{ width: '90px' }}>{t('authoring.coding.casePointsCol')}</th>
                          <th style={{ width: '130px' }}>{t('authoring.coding.caseVisibilityCol')}</th>
                          <th style={{ width: '70px' }} />
                        </tr>
                      </thead>
                      <tbody>
                        {(codingCfg.cases ?? []).map((tc, idx) => (
                          <tr key={`${tc.id}-${idx}`}>
                            <td>
                              <input
                                className="input mono"
                                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                value={tc.id}
                                onChange={(e) =>
                                  patchCodingConfig((prev) => ({
                                    ...prev,
                                    cases: (prev.cases ?? []).map((c, i) =>
                                      i === idx ? { ...c, id: e.target.value } : c,
                                    ),
                                  }))
                                }
                              />
                            </td>
                            <td>
                              <input
                                list="coding-dataset-inputs"
                                className="input mono"
                                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                value={tc.input}
                                onChange={(e) =>
                                  patchCodingConfig((prev) => ({
                                    ...prev,
                                    cases: (prev.cases ?? []).map((c, i) =>
                                      i === idx ? { ...c, input: e.target.value } : c,
                                    ),
                                  }))
                                }
                              />
                            </td>
                            <td>
                              <input
                                list="coding-dataset-outputs"
                                className="input mono"
                                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                placeholder={t('authoring.coding.noOutputOption')}
                                value={tc.output ?? ''}
                                onChange={(e) =>
                                  patchCodingConfig((prev) => ({
                                    ...prev,
                                    cases: (prev.cases ?? []).map((c, i) =>
                                      i === idx ? { ...c, output: e.target.value || undefined } : c,
                                    ),
                                  }))
                                }
                              />
                            </td>
                            <td>
                              <input
                                type="number"
                                className="input mono"
                                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                value={tc.points ?? 10}
                                onChange={(e) =>
                                  patchCodingConfig((prev) => ({
                                    ...prev,
                                    cases: (prev.cases ?? []).map((c, i) =>
                                      i === idx ? { ...c, points: Number(e.target.value) || 0 } : c,
                                    ),
                                  }))
                                }
                              />
                            </td>
                            <td>
                              <select
                                className="input"
                                style={{ padding: '4px 7px', fontSize: '12.5px' }}
                                value={tc.visibility ?? 'hidden'}
                                onChange={(e) =>
                                  patchCodingConfig((prev) => ({
                                    ...prev,
                                    cases: (prev.cases ?? []).map((c, i) =>
                                      i === idx
                                        ? { ...c, visibility: e.target.value as CaseVisibility }
                                        : c,
                                    ),
                                  }))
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
                                onClick={() =>
                                  patchCodingConfig((prev) => ({
                                    ...prev,
                                    cases: (prev.cases ?? []).filter((_, i) => i !== idx),
                                  }))
                                }
                              >
                                {t('authoring.coding.removeSample')}
                              </button>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                </div>
              </section>
            </>
          )}
        </div>
      )}

      {/* TAB 3: Full-Width Real Dataset Manifest Manager */}
      {activeTab === 'testdata' && (
        <section className="card">
          <div className="card-head">
            <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
              <strong>{t('authoring.datasetColTitle')}</strong>
              <span className="badge mono">{dataset ? `${dataset.file_count}` : '0'}</span>
              {dataset && dataset.dataset_digest && (
                <code className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                  {dataset.dataset_digest.slice(0, 20)}...
                </code>
              )}
            </div>
            <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
              <button
                type="button"
                className="btn btn-sm"
                disabled={uploadingDataset}
                onClick={() => archiveInputRef.current?.click()}
              >
                {t('authoring.datasetUploadArchive')}
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setShowQuickFile((v) => !v)}
              >
                {t('authoring.datasetUploadText')}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={datasetFiles.length === 0}
                onClick={handleAutoPairFromDataset}
              >
                {t('authoring.coding.autoPairBtn')}
              </button>
              {dataset && dataset.file_count > 0 && (
                <a
                  className="btn btn-sm"
                  href={authoringApi.getDatasetDownloadUrl(detail.id)}
                  title={t('authoring.datasetDownloadAuditHint')}
                >
                  {t('authoring.datasetDownloadRaw')}
                </a>
              )}
            </div>
          </div>

          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: '8px', fontSize: '12.5px', color: 'var(--text-soft)' }}>
              <span>{t('authoring.datasetReadOnlyHint')}</span>
              <span>{t('authoring.datasetDownloadAuditHint')}</span>
            </div>

            {showQuickFile && (
              <div
                style={{
                  border: '1px solid var(--border-strong)',
                  borderRadius: 'var(--radius-sm)',
                  padding: '12px',
                  background: 'var(--surface-subtle)',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: '8px',
                }}
              >
                <input
                  className="input mono"
                  placeholder={t('authoring.datasetAddPathPlaceholder')}
                  value={quickFilePath}
                  onChange={(e) => setQuickFilePath(e.target.value)}
                />
                <textarea
                  className="input mono"
                  rows={4}
                  placeholder={t('authoring.datasetAddContentPlaceholder')}
                  value={quickFileContent}
                  onChange={(e) => setQuickFileContent(e.target.value)}
                />
                <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setShowQuickFile(false)}
                  >
                    {t('authoring.cancel')}
                  </button>
                  <button
                    type="button"
                    className="btn btn-sm btn-primary"
                    disabled={uploadingDataset}
                    onClick={() => void handleSubmitQuickFile()}
                  >
                    {t('authoring.datasetAddSubmit')}
                  </button>
                </div>
              </div>
            )}

            {dataset && dataset.file_count > 0 ? (
              <>
                <div className="alert" style={{ padding: '8px 12px', fontSize: '13px' }}>
                  <strong>{t('authoring.datasetDigestLabel')}:</strong>{' '}
                  <code className="mono">{dataset.dataset_digest}</code>{' · '}
                  {t('authoring.datasetStats', {
                    count: dataset.file_count,
                    bytes: formatBytes(dataset.total_bytes),
                  })}
                </div>
                <table className="tbl" style={{ fontSize: '13px' }}>
                  <thead>
                    <tr>
                      <th>{t('authoring.datasetPath')}</th>
                      <th>{t('authoring.coding.fileRoleCol')}</th>
                      <th>{t('authoring.coding.fileBindingCol')}</th>
                      <th>{t('authoring.datasetSize')}</th>
                      <th>{t('authoring.datasetMode')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {dataset.files.map((f) => {
                      const role = roleBadge(f.path);
                      const bound = referencedFiles.has(f.path);
                      return (
                        <tr key={f.path}>
                          <td className="mono" style={{ wordBreak: 'break-all' }}>
                            {f.path}
                          </td>
                          <td>
                            <span className={`badge ${role.cls}`}>{role.label}</span>
                          </td>
                          <td>
                            <span className={`badge ${bound ? 'badge-ok' : 'badge-warn'}`}>
                              {bound ? t('authoring.coding.fileBound') : t('authoring.coding.fileUnbound')}
                            </span>
                          </td>
                          <td className="mono">{formatBytes(f.size_bytes)}</td>
                          <td className="mono">{f.mode}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </>
            ) : (
              <div className="alert" style={{ fontSize: '13.5px' }}>
                {t('authoring.datasetEmpty')}
              </div>
            )}
          </div>
        </section>
      )}

      {/* TAB 4: x-student-visible Projection & Full JSON Source */}
      {activeTab === 'visibility' && (
        <div className="va-grid-2" style={{ alignItems: 'start' }}>
          <section className="card">
            <div className="card-head">
              <strong>{t('authoring.previewColTitle')}</strong>
              <span className="badge badge-accent mono">x-student-visible</span>
            </div>
            <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
              <div>
                <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '6px' }}>
                  {t('authoring.previewStrippedTitle')}
                </div>
                {studentPreview.strippedPaths.length > 0 ? (
                  <div
                    data-testid="stripped-fields-list"
                    style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}
                  >
                    {studentPreview.strippedPaths.map((p) => (
                      <span key={p} className="badge badge-warn mono">
                        {p}
                      </span>
                    ))}
                  </div>
                ) : (
                  <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
                    {t('authoring.previewStrippedEmpty')}
                  </div>
                )}
              </div>

              <div>
                <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '6px' }}>
                  {t('authoring.previewVisibleTitle')}
                </div>
                <pre
                  data-testid="student-visible-preview-json"
                  className="diff-log-box"
                  style={{ padding: '10px', margin: 0, maxHeight: '340px' }}
                >
                  {JSON.stringify(studentPreview.projected, null, 2)}
                </pre>
              </div>
            </div>
          </section>

          <section className="card">
            <div className="card-head">
              <strong>{t('authoring.coding.configJsonTitle')}</strong>
              <span className="badge mono">{pluginKey}</span>
            </div>
            <div className="card-pad">
              <textarea
                className="input mono"
                data-testid="problem-config-json-editor"
                rows={18}
                value={configJsonText}
                onChange={(e) => onConfigJsonTextChange(e.target.value)}
              />
            </div>
          </section>
        </div>
      )}
    </div>
  );
}
