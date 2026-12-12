import { useMemo, useRef } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ValidationDiagnostic,
} from '../../types/api';
import {
  buildDefaultCodingConfig,
  checkCodingSemantics,
  classifyDatasetFile,
  cleanCodingConfig,
  collectReferencedDatasetFiles,
  computeCodingTotalPoints,
  describeCodingDataset,
  hasCanonicalCases,
  orderedCases,
  directCaseFiles,
  projectCaseFiles,
  readCodingConfig,
  type OICodingConfig,
} from '../../utils/codingAuthoring';
import { parseStructuredStatement } from '../../utils/codingStatement';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { CodingJudgeTab, type CodingJudgeTabProps } from './coding/CodingJudgeTab';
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
  caseEditor: CodingJudgeTabProps['caseEditor'];
}

export interface CodingWorkbenchDatasetProps {
  summary: DatasetSummaryView | null;
  caseSources?: readonly number[] | null;
  uploading: boolean;
  onUploadArchive: (file: File | undefined) => Promise<void>;
  uploadBlocked?: boolean;
  onRetry?: () => void;
}

export interface CodingProblemWorkbenchProps {
  meta: CodingWorkbenchMetaProps;
  statement: CodingWorkbenchStatementProps;
  config: CodingWorkbenchConfigProps;
  dataset: CodingWorkbenchDatasetProps;
  activeTab: CodingWorkbenchTab;
  onTabChange: (tab: CodingWorkbenchTab) => void;
}

function savedDatasetExportUrl(detail: ProblemAuthoringDetail, summary: DatasetSummaryView | null) {
  if (!summary?.dataset_digest || !detail.draft_version || summary.dataset_digest !== detail.draft_dataset_digest) return;
  const config = readCodingConfig(detail.draft_config ?? {});
  if (!hasCanonicalCases(config)) return;
  const cases = orderedCases(config);
  const paths = new Set(summary.files.map((file) => file.path));
  if (!cases.length || config.subtasks?.some((group) => !group.cases.length) || paths.has('dataset.json') ||
      !cases.every((row) => row.output && paths.delete(row.input) && paths.delete(row.output))) return;
  for (const path of paths) {
    if (/^cases(?:\/|$)|\.(in|out|ans)$/i.test(path)) return;
  }
  return `/api/v1/problems/${encodeURIComponent(detail.id)}/dataset?package_version=${detail.draft_version}`;
}

export function CodingProblemWorkbench({
  meta,
  statement,
  config,
  dataset,
  activeTab,
  onTabChange,
}: CodingProblemWorkbenchProps) {
  const { t } = useLocale();
  const archiveInputRef = useRef<HTMLInputElement | null>(null);

  const codingCfg = useMemo(() => readCodingConfig(config.obj), [config.obj]);
  const datasetFiles = useMemo(
    () => projectCaseFiles(dataset.summary?.files ?? [], dataset.caseSources),
    [dataset.summary, dataset.caseSources],
  );
  const referencedFiles = useMemo(() => collectReferencedDatasetFiles(codingCfg), [codingCfg]);
  const totalPoints = useMemo(() => computeCodingTotalPoints(codingCfg), [codingCfg]);
  const semanticIssues = useMemo(
    () => checkCodingSemantics(
      codingCfg,
      datasetFiles,
      directCaseFiles(referencedFiles, config.caseEditor.directData),
    ),
    [codingCfg, datasetFiles, referencedFiles, config.caseEditor.directData],
  );
  const structuredStatement = useMemo(
    () => parseStructuredStatement(statement.markdown),
    [statement.markdown],
  );

  const isSubtaskMode = Boolean(codingCfg.subtasks && codingCfg.subtasks.length > 0);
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
    if (dataset.uploading || config.jsonError || codingCfg.cases?.length && codingCfg.subtasks?.length) return;
    const next = updater(codingCfg);
    config.onObjChange(cleanCodingConfig(next));
  };

  const handleInitDefaults = () => {
    const defaults = buildDefaultCodingConfig();
    patchCodingConfig((prev) => ({
      ...defaults,
      ...prev,
      allowed_languages: prev.allowed_languages.length ? prev.allowed_languages : defaults.allowed_languages,
    }));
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
        accept=".tar,.tar.gz,.tgz,.zip"
        style={{ display: 'none' }}
        onChange={(e) => {
          const f = e.target.files?.[0];
          void dataset.onUploadArchive(f).finally(() => {
            if (archiveInputRef.current) archiveInputRef.current.value = '';
          });
        }}
      />

      {/* Shared datalists for dataset file path autocompletion */}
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
              placeholder={t('authoring.fieldSlugPlaceholder')}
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
                badge: `${datasetFiles.length}`,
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
      {dataset.onRetry && (
        <div role="alert" className="alert alert-warn">
          {t('authoring.coding.summaryFailed')}{' '}
          <button type="button" className="btn btn-sm" disabled={dataset.uploading} onClick={dataset.onRetry}>
            {t('authoring.coding.retrySummary')}
          </button>
        </div>
      )}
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
          busy={dataset.uploading || Boolean(dataset.onRetry) || Boolean(config.jsonError) ||
            Boolean(codingCfg.cases?.length && codingCfg.subtasks?.length)}
          sourceFiles={sourceFiles}
          totalPoints={totalPoints}
          semanticIssues={semanticIssues}
          patchCodingConfig={patchCodingConfig}
          onInitDefaults={handleInitDefaults}
          caseEditor={config.caseEditor}
        />
      </div>

      {activeTab === 'testdata' && (
        <CodingTestdataTab
          key={`${meta.detail.id}:${dataset.summary?.dataset_digest ?? ''}:${dataset.caseSources?.join(',') ?? ''}`}
          problemId={meta.detail.id}
          datasetDigest={dataset.summary?.dataset_digest}
          files={datasetFiles}
          caseSources={dataset.caseSources}
          descriptor={describeCodingDataset(codingCfg)}
          exportUrl={savedDatasetExportUrl(meta.detail, dataset.summary)}
          uploading={dataset.uploading}
          uploadBlocked={dataset.uploadBlocked}
          onTriggerArchiveUpload={() => archiveInputRef.current?.click()}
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
