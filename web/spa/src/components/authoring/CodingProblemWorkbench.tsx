import { useMemo, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ValidationDiagnostic,
} from '../../types/api';
import {
  autoPairDatasetFiles,
  buildDefaultCodingConfig,
  checkCodingSemantics,
  classifyDatasetFile,
  cleanCodingConfig,
  collectReferencedDatasetFiles,
  computeCodingTotalPoints,
  parseStructuredStatement,
  readCodingConfig,
  type OICodingConfig,
  type SubtaskSpec,
  type TestCaseSpec,
} from '../../utils/codingAuthoring';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { CodingJudgeTab } from './coding/CodingJudgeTab';
import { CodingStatementTab, formatJudgeModeBadgeLabel } from './coding/CodingStatementTab';
import { CodingTestdataTab } from './coding/CodingTestdataTab';
import { CodingVisibilityTab } from './coding/CodingVisibilityTab';

export type CodingWorkbenchTab = 'statement' | 'judge' | 'testdata' | 'visibility';

export interface CodingWorkbenchMetaProps {
  detail: ProblemAuthoringDetail;
  plugins: PluginListItem[];
  title: string;
  slug: string;
  visibility: 'public' | 'private';
  pluginKey: string;
  onTitleChange: (next: string) => void;
  onSlugChange: (next: string) => void;
  onVisibilityChange: (next: 'public' | 'private') => void;
}

export interface CodingWorkbenchStatementProps {
  markdown: string;
  onChange: (next: string) => void;
}

export interface CodingWorkbenchConfigProps {
  obj: Record<string, unknown>;
  jsonText: string;
  jsonError: string | null;
  schemaErrors: SchemaValidationError[];
  serverDiagnostics: ValidationDiagnostic[];
  studentPreview: {
    projected: Record<string, unknown>;
    strippedPaths: string[];
  };
  onObjChange: (next: Record<string, unknown>) => void;
  onJsonTextChange: (raw: string) => void;
  directData: Record<string, { input: string; output: string }>;
  onDirectDataChange: (next: Record<string, { input: string; output: string }>) => void;
}

export interface CodingWorkbenchDatasetProps {
  summary: DatasetSummaryView | null;
  uploading: boolean;
  onUploadArchive: (file: File | undefined) => Promise<void>;
  onUploadQuickFile: (path: string, content: string) => Promise<boolean>;
  onDatasetChanged: (version: number, summary: DatasetSummaryView) => void;
}

export interface CodingProblemWorkbenchProps {
  meta: CodingWorkbenchMetaProps;
  statement: CodingWorkbenchStatementProps;
  config: CodingWorkbenchConfigProps;
  dataset: CodingWorkbenchDatasetProps;
  activeTab: CodingWorkbenchTab;
  onTabChange: (tab: CodingWorkbenchTab) => void;
  onNotify?: (message: string) => void;
}

export function CodingProblemWorkbench({
  meta,
  statement,
  config,
  dataset,
  activeTab,
  onTabChange,
  onNotify,
}: CodingProblemWorkbenchProps) {
  const { t } = useLocale();
  const archiveInputRef = useRef<HTMLInputElement | null>(null);
  const [unpairedFiles, setUnpairedFiles] = useState<string[] | null>(null);

  const codingCfg = useMemo(() => readCodingConfig(config.obj), [config.obj]);
  const datasetFiles = useMemo(() => dataset.summary?.files ?? [], [dataset.summary]);
  const referencedFiles = useMemo(() => collectReferencedDatasetFiles(codingCfg), [codingCfg]);
  const totalPoints = useMemo(() => computeCodingTotalPoints(codingCfg), [codingCfg]);
  const semanticIssues = useMemo(
    () => checkCodingSemantics(codingCfg, datasetFiles),
    [codingCfg, datasetFiles],
  );
  const structuredStatement = useMemo(
    () => parseStructuredStatement(statement.markdown),
    [statement.markdown],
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

  const semanticErrorCount = semanticIssues.filter((i) => i.severity === 'error').length;
  const semanticWarnCount = semanticIssues.filter((i) => i.severity === 'warning').length;
  const serverErrorCount = config.serverDiagnostics.filter((d) => d.severity !== 'warning').length;
  const serverWarnCount = config.serverDiagnostics.filter((d) => d.severity === 'warning').length;
  const errorCount =
    semanticErrorCount + config.schemaErrors.length + (config.jsonError ? 1 : 0) + serverErrorCount;
  const warnCount = semanticWarnCount + serverWarnCount;

  const patchCodingConfig = (updater: (prev: OICodingConfig) => OICodingConfig) => {
    const next = updater(codingCfg);
    config.onObjChange(cleanCodingConfig(next));
  };

  const handleInitDefaults = () => {
    config.onObjChange(cleanCodingConfig(buildDefaultCodingConfig()));
  };

  const handleAutoPairFromDataset = () => {
    const pairs = autoPairDatasetFiles(datasetFiles);
    const pairedPaths = new Set(pairs.flatMap((pair) => [pair.input, pair.output ?? '']));
    setUnpairedFiles(datasetFiles.filter((file) => !pairedPaths.has(file.path)).map((file) => file.path));
    if (pairs.length === 0) {
      onNotify?.(t('authoring.coding.autoPairEmpty'));
      return;
    }

    patchCodingConfig((prev) => {
      const grouped = new Map<string, TestCaseSpec[]>();
      const hints = new Set(pairs.flatMap((pair) => pair.subtaskHint ? [pair.subtaskHint] : []));
      let ungrouped = 'ungrouped';
      while (hints.has(ungrouped)) ungrouped += '_';
      for (const p of pairs) {
        const key = p.subtaskHint ?? ungrouped;
        const list = grouped.get(key) ?? [];
        list.push({
          id: p.id,
          input: p.input,
          ...(p.output ? { output: p.output } : {}),
          visibility: 'hidden',
        });
        grouped.set(key, list);
      }

      if (pairs.some((pair) => pair.subtaskHint) || isSubtaskMode) {
        const keys = Array.from(grouped.keys());
        const base = keys.length <= 100 ? Math.floor(100 / keys.length) : 100 / keys.length;
        const rem = 100 - base * keys.length;
        const subtasks: SubtaskSpec[] = keys.map((key, idx) => ({
          id: key,
          label: `Subtask ${idx + 1}`,
          points: base + (idx === keys.length - 1 ? rem : 0),
          scoring_mode: 'min',
          fail_fast: true,
          visibility: idx === 0 ? 'public' : 'hidden',
          cases: grouped.get(key) ?? [],
        }));
        const next: OICodingConfig = { ...prev, subtasks };
        delete next.cases;
        return next;
      }

      const per = pairs.length <= 100 ? Math.floor(100 / pairs.length) : 100 / pairs.length;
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

    onNotify?.(t('authoring.coding.autoPairApplied', { count: pairs.length }) +
      (datasetFiles.some((file) => !pairedPaths.has(file.path)) ? ` ${t('authoring.coding.unpairedFilesHint')}` : ''));
  };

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
          void dataset.onUploadArchive(f).finally(() => {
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
      <datalist id="coding-dataset-all">
        {datasetFiles.map((f) => (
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
          <span className="badge badge-accent mono">{meta.pluginKey}</span>
          <span className="badge" data-testid="coding-header-judge-badge">
            {formatJudgeModeBadgeLabel(codingCfg, t)}
          </span>
          <span className="badge mono" data-testid="coding-header-limits-badge">
            {codingCfg.time_limit_ms ?? '—'} ms / {codingCfg.memory_limit_mb ?? '—'} MiB
          </span>
          <span className={`badge mono ${totalPoints === 100 ? 'badge-ok' : 'badge-warn'}`}>
            {t('authoring.coding.totalPointsLabel', { points: totalPoints })}
          </span>
          <span className="badge mono">draft v{meta.detail.draft_version ?? 1}</span>
          {errorCount > 0 ? (
            <span className="badge badge-err" data-testid="coding-readiness-badge">
              {t('authoring.coding.readinessBlocked', { count: errorCount })}
            </span>
          ) : warnCount > 0 ? (
            <span className="badge badge-warn" data-testid="coding-readiness-badge">
              {t('authoring.coding.readinessWarnings', { count: warnCount })}
            </span>
          ) : (
            <span className="badge badge-ok" data-testid="coding-readiness-badge">
              {t('authoring.coding.readinessReady')}
            </span>
          )}
        </div>

        <div
          style={{
            display: 'grid',
            gridTemplateColumns:
              'minmax(240px, 2fr) minmax(160px, 1fr) minmax(130px, 0.7fr) minmax(200px, 1.1fr)',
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
              value={meta.title}
              onChange={(e) => meta.onTitleChange(e.target.value)}
            />
          </label>
          <label>
            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-muted)' }}>
              {t('authoring.fieldSlug')}
            </div>
            <input
              className="input mono"
              aria-label={t('authoring.fieldSlug')}
              value={meta.slug}
              onChange={(e) => meta.onSlugChange(e.target.value)}
            />
          </label>
          <label>
            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-muted)' }}>
              {t('authoring.fieldVisibility')}
            </div>
            <select
              className="input"
              aria-label={t('authoring.fieldVisibility')}
              value={meta.visibility}
              onChange={(e) => meta.onVisibilityChange(e.target.value as 'public' | 'private')}
            >
              <option value="private">{t('problems.visibilityPrivate')}</option>
              <option value="public">{t('problems.visibilityPublic')}</option>
            </select>
          </label>
          <div>
            <div style={{ fontSize: '12px', fontWeight: 600, marginBottom: '4px', color: 'var(--text-muted)' }}>
              {t('authoring.fieldPlugin')}
            </div>
            <span className="badge mono">{meta.pluginKey}</span>
          </div>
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
                badge: `${dataset.summary?.file_count ?? 0}`,
              },
              {
                id: 'visibility' as const,
                label: t('authoring.coding.tabVisibility'),
                badge: t('authoring.coding.strippedBadge', {
                  count: config.studentPreview.strippedPaths.length,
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
      {config.jsonError && <div className="alert alert-err">{config.jsonError}</div>}
      {config.schemaErrors.length > 0 && (
        <div className="alert alert-warn" data-testid="authoring-schema-errors">
          <div style={{ fontWeight: 700, marginBottom: '4px' }}>
            {t('authoring.schemaErrorsTitle')}
          </div>
          <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '13px' }}>
            {config.schemaErrors.map((err, i) => (
              <li key={`${err.path}-${i}`}>
                <code className="mono">{err.field}</code>: {err.message}
              </li>
            ))}
          </ul>
        </div>
      )}

      {activeTab === 'statement' && (
        <CodingStatementTab
          title={meta.title}
          statementMd={statement.markdown}
          onStatementMdChange={statement.onChange}
          structuredStatement={structuredStatement}
          codingCfg={codingCfg}
        />
      )}

      <div hidden={activeTab !== 'judge'}>
        <CodingJudgeTab
          codingCfg={codingCfg}
          datasetFiles={datasetFiles}
          inputFiles={inputFiles}
          outputFiles={outputFiles}
          sourceFiles={sourceFiles}
          totalPoints={totalPoints}
          semanticIssues={semanticIssues}
          patchCodingConfig={patchCodingConfig}
          onInitDefaults={handleInitDefaults}
          onAutoPairFromDataset={handleAutoPairFromDataset}
          directData={config.directData}
          onDirectDataChange={config.onDirectDataChange}
        />
      </div>

      {activeTab === 'testdata' && (
        <CodingTestdataTab
          problemId={meta.detail.id}
          dataset={dataset.summary}
          uploading={dataset.uploading}
          referencedFiles={referencedFiles}
          unpairedFiles={unpairedFiles}
          onTriggerArchiveUpload={() => archiveInputRef.current?.click()}
          onUploadQuickFile={dataset.onUploadQuickFile}
          onDatasetChanged={dataset.onDatasetChanged}
          onAutoPairFromDataset={handleAutoPairFromDataset}
        />
      )}

      {activeTab === 'visibility' && (
        <CodingVisibilityTab
          pluginKey={meta.pluginKey}
          configJsonText={config.jsonText}
          jsonError={config.jsonError}
          schemaErrors={config.schemaErrors}
          semanticIssues={semanticIssues}
          serverDiagnostics={config.serverDiagnostics}
          studentPreview={config.studentPreview}
          onConfigJsonTextChange={config.onJsonTextChange}
        />
      )}
    </div>
  );
}
