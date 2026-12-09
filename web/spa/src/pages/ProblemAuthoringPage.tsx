import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { authoringApi } from '../api/authoring';
import { ApiError } from '../api/client';
import { problemsApi } from '../api/problems';
import {
  CodingProblemWorkbench,
  type CodingWorkbenchTab,
} from '../components/authoring/CodingProblemWorkbench';
import { FirstPublishChecklist } from '../components/authoring/FirstPublishChecklist';
import { PluginSlotFrame } from '../components/plugin/PluginSlotFrame';
import { FormWidget } from '../components/widgets/FormWidget';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { useLocale } from '../contexts/LocaleContext';
import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ProblemMaintainer,
  ProblemRevisionAuthor,
  ProblemSummary,
  ValidationDiagnostic,
} from '../types/api';
import { isCodingPlugin } from '../utils/codingAuthoring';
import { formatBytes, formatDateTime } from '../utils/format';
import {
  validateAgainstJsonSchema,
  type SchemaValidationError,
} from '../utils/jsonSchemaValidator';
import { projectStudentVisible } from '../utils/studentVisibility';

function extractDiagnostics(err: unknown): ValidationDiagnostic[] {
  if (!(err instanceof ApiError)) return [];
  const details = err.details as Record<string, unknown> | undefined;
  if (!details || typeof details !== 'object') return [];
  const raw = details.diagnostics ?? details.issues;
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((item): item is Record<string, unknown> => Boolean(item && typeof item === 'object'))
    .map((item) => ({
      path: typeof item.path === 'string' ? item.path : undefined,
      code: typeof item.code === 'string' ? item.code : undefined,
      severity: typeof item.severity === 'string' ? item.severity : 'error',
      message: typeof item.message === 'string' ? item.message : String(item),
    }));
}

export function ProblemAuthoringPage() {
  const { problemId: routeProblemId } = useParams();
  const navigate = useNavigate();
  const { locale, t } = useLocale();
  const archiveInputRef = useRef<HTMLInputElement | null>(null);

  const [problems, setProblems] = useState<ProblemSummary[]>([]);
  const [plugins, setPlugins] = useState<PluginListItem[]>([]);
  const [selectedId, setSelectedId] = useState<string>(routeProblemId || '');
  const [detail, setDetail] = useState<ProblemAuthoringDetail | null>(null);
  const [dataset, setDataset] = useState<DatasetSummaryView | null>(null);
  const [maintainers, setMaintainers] = useState<ProblemMaintainer[]>([]);
  const [revisions, setRevisions] = useState<ProblemRevisionAuthor[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // Draft form state
  const [title, setTitle] = useState('');
  const [slug, setSlug] = useState('');
  const [visibility, setVisibility] = useState<'public' | 'private'>('private');
  const [pluginKey, setPluginKey] = useState('');
  const [statementMd, setStatementMd] = useState('');
  const [configObj, setConfigObj] = useState<Record<string, unknown>>({});
  const [configMode, setConfigMode] = useState<'slot' | 'form' | 'json'>('form');
  const [codingTab, setCodingTab] = useState<CodingWorkbenchTab>('statement');
  const [configJsonText, setConfigJsonText] = useState('{}');
  const [jsonError, setJsonError] = useState<string | null>(null);

  // Publish & action states
  const [saving, setSaving] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [diagnostics, setDiagnostics] = useState<ValidationDiagnostic[]>([]);
  const [uploadingDataset, setUploadingDataset] = useState(false);
  const [quickFilePath, setQuickFilePath] = useState('');
  const [quickFileContent, setQuickFileContent] = useState('');
  const [showQuickFile, setShowQuickFile] = useState(false);
  const [showPublishConfirm, setShowPublishConfirm] = useState(false);
  const [showPluginSwitchConfirm, setShowPluginSwitchConfirm] = useState(false);
  const [pendingPluginKey, setPendingPluginKey] = useState('');

  // Drawers / modals
  const [activeDrawer, setActiveDrawer] = useState<'none' | 'maintainers' | 'revisions' | 'create'>(
    'none',
  );
  const [newMaintainerUserId, setNewMaintainerUserId] = useState('');
  const [createTitle, setCreateTitle] = useState('');
  const [createSlug, setCreateSlug] = useState('');
  const [createVisibility, setCreateVisibility] = useState<'public' | 'private'>('private');
  const [createPluginKey, setCreatePluginKey] = useState('');
  const [createStatement, setCreateStatement] = useState('');
  const [createUseDefaultTemplate, setCreateUseDefaultTemplate] = useState(true);
  const [createConfigText, setCreateConfigText] = useState('{}');

  // Load maintainable problems and enabled plugins on mount.
  const loadLists = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [probRes, plugRes] = await Promise.all([
        problemsApi.list(),
        authoringApi.listPlugins(true),
      ]);
      const maintainable = (probRes.problems ?? []).filter((p) => p.is_maintainer !== false);
      setProblems(maintainable);
      const plugList = plugRes.plugins ?? [];
      setPlugins(plugList);
      if (routeProblemId) {
        setSelectedId(routeProblemId);
      } else if (!selectedId && maintainable.length > 0) {
        setSelectedId(maintainable[0].id);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [createPluginKey, routeProblemId, selectedId, t]);

  useEffect(() => {
    void loadLists();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (routeProblemId && routeProblemId !== selectedId) {
      setSelectedId(routeProblemId);
    }
  }, [routeProblemId, selectedId]);

  const loadProblemDetail = useCallback(
    async (id: string) => {
      if (!id) {
        setDetail(null);
        setDataset(null);
        return;
      }
      setError(null);
      setNotice(null);
      setDiagnostics([]);
      try {
        const [probRes, dsRes, revRes, maintRes] = await Promise.all([
          authoringApi.getProblem(id),
          authoringApi.getDatasetSummary(id).catch(() => ({
            dataset_digest: '',
            file_count: 0,
            total_bytes: 0,
            files: [],
          })),
          authoringApi.listRevisions(id).catch(() => ({ revisions: [] })),
          authoringApi.listMaintainers(id).catch(() => ({ maintainers: [] })),
        ]);
        const p = probRes.problem;
        setDetail(p);
        setDataset(dsRes);
        setRevisions(revRes.revisions ?? []);
        setMaintainers(maintRes.maintainers ?? []);

        setTitle(p.title || '');
        setSlug(p.slug || '');
        setVisibility(p.visibility || 'private');
        setPluginKey(`${p.plugin_id}@${p.plugin_version}`);
        setStatementMd(p.statement_md || '');
        const cfg =
          p.draft_config && typeof p.draft_config === 'object' ? p.draft_config : {};
        setConfigObj(cfg);
        setConfigJsonText(JSON.stringify(cfg, null, 2));
        setJsonError(null);
      } catch (err) {
        setError(err instanceof Error ? err.message : t('common.unknownError'));
      }
    },
    [t],
  );

  useEffect(() => {
    if (selectedId) {
      void loadProblemDetail(selectedId);
    }
  }, [selectedId, loadProblemDetail]);

  const activePlugin = useMemo(() => {
    const [pid, ver] = pluginKey.split('@');
    return plugins.find((p) => p.plugin_id === pid && p.version === ver) ?? null;
  }, [plugins, pluginKey]);
  const isCodingWorkbench = isCodingPlugin(pluginKey.split('@')[0]);

  const problemConfigSchema = activePlugin?.manifest?.problem_config_schema;
  const problemEditorSlotSpec = activePlugin?.manifest?.ui_slots?.problem_editor;
  const problemEditorPayload = useMemo(
    () => ({
      problem_config: configObj,
      problem_config_schema: problemConfigSchema,
      dataset_files_summary: dataset,
    }),
    [configObj, problemConfigSchema, dataset],
  );

  useEffect(() => {
    if (problemEditorSlotSpec) {
      setConfigMode('slot');
    } else if (configMode === 'slot') {
      setConfigMode('form');
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activePlugin?.plugin_id, activePlugin?.version, Boolean(problemEditorSlotSpec)]);

  const clientSchemaErrors: SchemaValidationError[] = useMemo(() => {
    if (jsonError) return [];
    return validateAgainstJsonSchema(problemConfigSchema, configObj);
  }, [problemConfigSchema, configObj, jsonError]);

  const studentPreview = useMemo(
    () => projectStudentVisible(problemConfigSchema, configObj),
    [problemConfigSchema, configObj],
  );


  // Navigation handlers for FirstPublishChecklist
  function handleNavigateToStatement() {
    if (isCodingWorkbench) setCodingTab('statement');
  }

  function handleNavigateToConfig() {
    if (isCodingWorkbench) setCodingTab('judge');
  }

  function handleNavigateToDataset() {
    if (isCodingWorkbench) setCodingTab('testdata');
  }

  function handleNavigateToPreview() {
    if (isCodingWorkbench) setCodingTab('visibility');
  }
  function handleFormConfigChange(next: Record<string, unknown>) {
    setConfigObj(next);
    setConfigJsonText(JSON.stringify(next, null, 2));
    setJsonError(null);
  }

  function handleJsonTextChange(raw: string) {
    setConfigJsonText(raw);
    try {
      const parsed = JSON.parse(raw) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setJsonError(t('authoring.jsonParseError'));
        return;
      }
      setConfigObj(parsed as Record<string, unknown>);
      setJsonError(null);
    } catch {
      setJsonError(t('authoring.jsonParseError'));
    }
  }

  async function handleSaveDraft() {
    if (!detail || saving || jsonError) return;
    if (clientSchemaErrors.length > 0) {
      setError(t('authoring.schemaErrorsTitle'));
      return;
    }
    setSaving(true);
    setError(null);
    setNotice(null);
    try {
      const [pid, ver] = pluginKey.split('@');
      const res = await authoringApi.updateDraft(detail.id, {
        title: title.trim(),
        slug: slug.trim() || undefined,
        visibility,
        plugin_id: pid || detail.plugin_id,
        plugin_version: ver || detail.plugin_version,
        statement_md: statementMd,
        draft_config: configObj,
        expected_draft_version: detail.draft_version,
      });
      setDetail(res.problem);
      setNotice(t('authoring.draftSaved'));
      setProblems((prev) =>
        prev.map((item) =>
          item.id === res.problem.id
            ? { ...item, title: res.problem.title, visibility: res.problem.visibility }
            : item,
        ),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSaving(false);
    }
  }

  async function handlePublish() {
    if (!detail || publishing || jsonError) return;
    if (clientSchemaErrors.length > 0) {
      setError(t('authoring.schemaErrorsTitle'));
      return;
    }

    // Show confirmation dialog instead of directly publishing
    setShowPublishConfirm(true);
  }

  async function handleConfirmPublish() {
    if (!detail || publishing || saving || jsonError) return;
    // Don't close dialog yet - keep it open during operation

    // Step 1: Save the draft first
    setSaving(true);
    setError(null);
    setNotice(null);
    setDiagnostics([]);

    let savedDraftVersion: number;
    try {
      const [pid, ver] = pluginKey.split('@');
      const res = await authoringApi.updateDraft(detail.id, {
        title: title.trim(),
        slug: slug.trim() || undefined,
        visibility,
        plugin_id: pid || detail.plugin_id,
        plugin_version: ver || detail.plugin_version,
        statement_md: statementMd,
        draft_config: configObj,
        expected_draft_version: detail.draft_version,
      });
      setDetail(res.problem);
      savedDraftVersion = res.problem.draft_version;
      setProblems((prev) =>
        prev.map((item) =>
          item.id === res.problem.id
            ? { ...item, title: res.problem.title, visibility: res.problem.visibility }
            : item,
        ),
      );
    } catch (err) {
      // Save failed (e.g., conflict) - do not publish
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      setSaving(false);
      setShowPublishConfirm(false);
      return;
    } finally {
      setSaving(false);
    }

    // Step 2: Publish the exact saved draft version
    setPublishing(true);
    try {
      const res = await authoringApi.publishRevision(detail.id, savedDraftVersion);
      await loadProblemDetail(detail.id);
      setNotice(`${t('authoring.publishSuccess')} (v${res.revision.revision_no})`);
    } catch (err) {
      const diags = extractDiagnostics(err);
      setDiagnostics(diags);
      setError(
        diags.length > 0
          ? t('authoring.publishFailed')
          : err instanceof Error
            ? err.message
            : t('common.unknownError'),
      );
    } finally {
      setPublishing(false);
      setShowPublishConfirm(false);
    }
  }

  function handlePluginKeyChange(newKey: string) {
    if (newKey === pluginKey) {
      return;
    }
    // Show confirmation before changing plugin
    setPendingPluginKey(newKey);
    setShowPluginSwitchConfirm(true);
  }

  function handleConfirmPluginSwitch() {
    if (!pendingPluginKey) return;
    // Clear config only, keep statement and dataset
    setPluginKey(pendingPluginKey);
    setConfigObj({});
    setConfigJsonText('{}');
    setJsonError(null);
    // Reset config mode based on new plugin's capabilities
    const [pid, ver] = pendingPluginKey.split('@');
    const newPlugin = plugins.find((p) => p.plugin_id === pid && p.version === ver) ?? null;
    if (newPlugin?.manifest?.ui_slots?.problem_editor) {
      setConfigMode('slot');
    } else {
      setConfigMode('form');
    }
    setShowPluginSwitchConfirm(false);
    setPendingPluginKey('');
  }

  function handleCancelPluginSwitch() {
    setShowPluginSwitchConfirm(false);
    setPendingPluginKey('');
    // State remains unchanged - pluginKey is not updated
  }

  async function handleUploadArchive(file: File | undefined) {
    if (!detail || !file) return;
    const capturedVersion = detail.draft_version;
    setUploadingDataset(true);
    setError(null);
    setNotice(null);
    try {
      const { dataset, draftVersion } = await authoringApi.uploadDatasetArchive(detail.id, file);
      // Keep the current form edits; only the persisted dataset and draft version changed.
      setDetail((prev) => {
        if (!prev || prev.id !== detail.id || prev.draft_version !== capturedVersion) return prev;
        return { ...prev, draft_version: draftVersion };
      });
      setDataset(dataset);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setUploadingDataset(false);
      if (archiveInputRef.current) archiveInputRef.current.value = '';
    }
  }

  async function uploadQuickFile(path: string, content: string): Promise<boolean> {
    if (!detail || !path.trim()) return false;
    const capturedVersion = detail.draft_version;
    setUploadingDataset(true);
    setError(null);
    try {
      const { dataset, draftVersion } = await authoringApi.uploadDatasetFiles(detail.id, [
        { path: path.trim(), content, mode: '0644' },
      ]);
      setDetail((prev) => {
        if (!prev || prev.id !== detail.id || prev.draft_version !== capturedVersion) return prev;
        return { ...prev, draft_version: draftVersion };
      });
      setDataset(dataset);
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      return false;
    } finally {
      setUploadingDataset(false);
    }
  }

  async function handleQuickAddFile() {
    const ok = await uploadQuickFile(quickFilePath, quickFileContent);
    if (ok) {
      setQuickFilePath('');
      setQuickFileContent('');
      setShowQuickFile(false);
    }
  }

  async function handleGrantMaintainer() {
    if (!detail || !newMaintainerUserId.trim()) return;
    setError(null);
    try {
      await authoringApi.grantMaintainer(detail.id, newMaintainerUserId.trim());
      setNewMaintainerUserId('');
      const res = await authoringApi.listMaintainers(detail.id);
      setMaintainers(res.maintainers ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleRevokeMaintainer(userId: string) {
    if (!detail) return;
    setError(null);
    try {
      await authoringApi.revokeMaintainer(detail.id, userId);
      const res = await authoringApi.listMaintainers(detail.id);
      setMaintainers(res.maintainers ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleArchiveRevision(revId: string) {
    if (!detail) return;
    setError(null);
    try {
      await authoringApi.archiveRevision(detail.id, revId);
      const res = await authoringApi.listRevisions(detail.id);
      setRevisions(res.revisions ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleDeleteRevision(revId: string) {
    if (!detail) return;
    setError(null);
    try {
      await authoringApi.deleteRevision(detail.id, revId);
      const res = await authoringApi.listRevisions(detail.id);
      setRevisions(res.revisions ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleCreateProblem() {
    if (!createTitle.trim() || !createPluginKey) return;
    setError(null);
    try {
      const [pid, ver] = createPluginKey.split('@');
      const res = await authoringApi.createProblem({
        title: createTitle.trim(),
        slug: createSlug.trim() || undefined,
        visibility: createVisibility,
        plugin_id: pid,
        plugin_version: ver,
        statement_md: createStatement,
        draft_config: createUseDefaultTemplate
          ? undefined
          : (JSON.parse(createConfigText) as Record<string, unknown>),
      });
      setActiveDrawer('none');
      setCreateTitle('');
      setCreateSlug('');
      setCreateStatement('');
      setCreateUseDefaultTemplate(true);
      setCreateConfigText('{}');
      setProblems((prev) => [res.problem, ...prev]);
      setSelectedId(res.problem.id);
      navigate(`/authoring/problems/${res.problem.id}`, { replace: true });
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
      {/* Top Workbench Controls */}
      <div
        className="card card-pad"
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
          padding: '14px 18px',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
          <h1 style={{ margin: 0, fontSize: '18px', fontWeight: 700 }}>{t('authoring.title')}</h1>
          <select
            className="input"
            aria-label={t('authoring.selectProblem')}
            style={{ width: 'auto', minWidth: '240px' }}
            value={selectedId}
            onChange={(e) => {
              const id = e.target.value;
              setSelectedId(id);
              if (id) navigate(`/authoring/problems/${id}`, { replace: true });
            }}
          >
            {problems.length === 0 && <option value="">{t('authoring.noProblems')}</option>}
            {problems.map((p) => (
              <option key={p.id} value={p.id}>
                {p.title} ({p.plugin_id})
              </option>
            ))}
          </select>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => setActiveDrawer(activeDrawer === 'create' ? 'none' : 'create')}
          >
            {t('authoring.newProblem')}
          </button>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          {detail && (
            <>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() =>
                  setActiveDrawer(activeDrawer === 'maintainers' ? 'none' : 'maintainers')
                }
              >
                {t('authoring.maintainersBtn')} ({maintainers.length})
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() =>
                  setActiveDrawer(activeDrawer === 'revisions' ? 'none' : 'revisions')
                }
              >
                {t('authoring.revisionsBtn')} ({revisions.length})
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void handleSaveDraft()}
                disabled={saving || Boolean(jsonError)}
              >
                {saving ? t('authoring.savingDraft') : t('authoring.saveDraft')}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                data-testid="publish-revision-btn"
                onClick={() => void handlePublish()}
                disabled={publishing || Boolean(jsonError)}
              >
                {publishing ? t('authoring.publishing') : t('authoring.publish')}
              </button>
            </>
          )}
        </div>
      </div>

      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {/* Structured ValidateProblem Diagnostics */}
      {diagnostics.length > 0 && (
        <div className="alert alert-err" data-testid="validation-diagnostics">
          <div style={{ fontWeight: 700, marginBottom: '6px' }}>{t('authoring.diagnosticsTitle')}</div>
          <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '13.5px' }}>
            {diagnostics.map((d, idx) => (
              <li key={`${d.path || ''}-${d.code || ''}-${idx}`}>
                {d.path && <code className="mono">{d.path}</code>}{' '}
                {d.code && <span className="badge mono">{d.code}</span>} {d.message}
              </li>
            ))}
          </ul>
        </div>
      )}

      {/* Create Draft Drawer */}
      {activeDrawer === 'create' && (
        <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div style={{ fontWeight: 700, fontSize: '15px' }}>{t('authoring.createModalTitle')}</div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))', gap: '10px' }}>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>{t('authoring.fieldTitle')}</div>
              <input className="input" value={createTitle} onChange={(e) => setCreateTitle(e.target.value)} />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>{t('authoring.fieldSlug')}</div>
              <input className="input mono" value={createSlug} onChange={(e) => setCreateSlug(e.target.value)} />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>{t('authoring.fieldVisibility')}</div>
              <select
                className="input"
                value={createVisibility}
                onChange={(e) => setCreateVisibility(e.target.value as 'public' | 'private')}
              >
                <option value="private">{t('problems.visibilityPrivate')}</option>
                <option value="public">{t('problems.visibilityPublic')}</option>
              </select>
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>{t('authoring.fieldPlugin')}</div>
              <select
                className="input mono"
                value={createPluginKey}
                onChange={(e) => setCreatePluginKey(e.target.value)}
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
          <label>
            <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>{t('authoring.fieldStatement')}</div>
            <textarea
              className="input mono"
              rows={3}
              value={createStatement}
              onChange={(e) => setCreateStatement(e.target.value)}
            />
          </label>
          <div>
            <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '6px' }}>
              {t('authoring.configSourceLabel')}
            </div>
            <label style={{ display: 'flex', alignItems: 'center', gap: '6px', marginBottom: '6px' }}>
              <input
                type="radio"
                checked={createUseDefaultTemplate}
                onChange={() => setCreateUseDefaultTemplate(true)}
              />
              <span style={{ fontSize: '14px' }}>{t('authoring.configSourceTemplate')}</span>
            </label>
            <label style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <input
                type="radio"
                checked={!createUseDefaultTemplate}
                onChange={() => setCreateUseDefaultTemplate(false)}
              />
              <span style={{ fontSize: '14px' }}>{t('authoring.configSourceBlank')}</span>
            </label>
          </div>
          {!createUseDefaultTemplate && (
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>draft_config (JSON)</div>
              <textarea
                className="input mono"
                rows={4}
                value={createConfigText}
                onChange={(e) => setCreateConfigText(e.target.value)}
              />
            </label>
          )}
          <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end' }}>
            <button type="button" className="btn btn-sm" onClick={() => setActiveDrawer('none')}>
              {t('authoring.cancel')}
            </button>
            <button type="button" className="btn btn-sm btn-primary" onClick={() => void handleCreateProblem()}>
              {t('authoring.createSubmit')}
            </button>
          </div>
        </div>
      )}

      {/* Plugin Switch Confirmation Modal */}
      {showPluginSwitchConfirm && (
        <div
          style={{
            position: 'fixed',
            inset: 0,
            backgroundColor: 'rgba(0, 0, 0, 0.5)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            zIndex: 1000,
          }}
          onClick={(e) => {
            if (e.target === e.currentTarget) handleCancelPluginSwitch();
          }}
        >
          <div
            className="card card-pad"
            style={{
              maxWidth: '500px',
              width: '90%',
              display: 'flex',
              flexDirection: 'column',
              gap: '14px',
            }}
          >
            <div style={{ fontWeight: 700, fontSize: '16px' }}>
              {t('authoring.confirmSwitchPluginTitle')}
            </div>
            <div style={{ fontSize: '14px', lineHeight: '1.5' }}>
              {t('authoring.confirmSwitchPluginMessage')}
            </div>
            <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end' }}>
              <button type="button" className="btn btn-sm" onClick={handleCancelPluginSwitch}>
                {t('authoring.confirmSwitchPluginCancel')}
              </button>
              <button type="button" className="btn btn-sm btn-primary" onClick={handleConfirmPluginSwitch}>
                {t('authoring.confirmSwitchPluginConfirm')}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Publish Confirmation Modal */}
      {showPublishConfirm && (
        <div
          style={{
            position: 'fixed',
            inset: 0,
            backgroundColor: 'rgba(0, 0, 0, 0.5)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            zIndex: 1000,
          }}
          onClick={(e) => {
            if (e.target === e.currentTarget) setShowPublishConfirm(false);
          }}
        >
          <div
            className="card card-pad"
            style={{
              maxWidth: '500px',
              width: '90%',
              display: 'flex',
              flexDirection: 'column',
              gap: '14px',
            }}
          >
            <div style={{ fontWeight: 700, fontSize: '16px' }}>
              {t('authoring.publishConfirmTitle')}
            </div>
            <div style={{ fontSize: '14px', lineHeight: '1.5' }}>
              <div style={{ marginBottom: '8px', fontWeight: 600 }}>
                {title || detail?.title || t('authoring.newProblem')}
              </div>
              {t('authoring.publishConfirmMessage')}
            </div>
            <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setShowPublishConfirm(false)}
              >
                {t('authoring.cancel')}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() => void handleConfirmPublish()}
                disabled={saving || publishing}
              >
                {saving || publishing ? t('authoring.publishing') : t('authoring.publishConfirmBtn')}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Maintainers Drawer */}
      {activeDrawer === 'maintainers' && detail && (
        <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
          <div style={{ fontWeight: 700 }}>{t('authoring.maintainersTitle')}</div>
          <div style={{ display: 'flex', gap: '8px', maxWidth: '460px' }}>
            <input
              className="input mono"
              placeholder={t('authoring.maintainerUserIdPlaceholder')}
              value={newMaintainerUserId}
              onChange={(e) => setNewMaintainerUserId(e.target.value)}
            />
            <button type="button" className="btn btn-sm btn-primary" onClick={() => void handleGrantMaintainer()}>
              {t('authoring.grantMaintainer')}
            </button>
          </div>
          <table className="tbl">
            <thead>
              <tr>
                <th>user_id</th>
                <th>created_at</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {maintainers.map((m) => (
                <tr key={m.user_id}>
                  <td className="mono">{m.user_id}</td>
                  <td>{formatDateTime(m.created_at, locale)}</td>
                  <td>
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => void handleRevokeMaintainer(m.user_id)}
                    >
                      {t('authoring.revokeMaintainer')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {/* Revisions Drawer */}
      {activeDrawer === 'revisions' && detail && (
        <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
          <div style={{ fontWeight: 700 }}>{t('authoring.revisionsTitle')}</div>
          <table className="tbl">
            <thead>
              <tr>
                <th>{t('authoring.revisionNo')}</th>
                <th>{t('authoring.revisionStatus')}</th>
                <th>created_at</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {revisions.map((r) => (
                <tr key={r.id}>
                  <td className="mono">
                    v{r.revision_no} ({r.id.slice(0, 8)})
                  </td>
                  <td>
                    <span className={`badge ${r.archived_at ? 'badge-warn' : 'badge-ok'}`}>
                      {r.archived_at ? t('authoring.revisionArchived') : t('authoring.revisionActive')}
                    </span>
                  </td>
                  <td>{formatDateTime(r.created_at, locale)}</td>
                  <td style={{ display: 'flex', gap: '6px' }}>
                    {!r.archived_at && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => void handleArchiveRevision(r.id)}
                      >
                        {t('authoring.archiveRevision')}
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => void handleDeleteRevision(r.id)}
                    >
                      {t('authoring.deleteRevision')}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {loading && <div className="card card-pad">{t('common.loading')}</div>}

      {/* FirstPublishChecklist Component */}
      {!loading && detail && (
        <FirstPublishChecklist
          statementMd={statementMd}
          configErrors={clientSchemaErrors}
          jsonError={jsonError}
          dataset={dataset}
          activePlugin={activePlugin}
          onNavigateToStatement={handleNavigateToStatement}
          onNavigateToConfig={handleNavigateToConfig}
          onNavigateToDataset={handleNavigateToDataset}
          onNavigateToPreview={handleNavigateToPreview}
        />
      )}

      {/* Authoring Workbench: LibreOJ Multi-Tab Workbench for plugin.oi_coding, 3-Column Workbench for other plugins */}
      {!loading && detail && isCodingWorkbench && (
        <CodingProblemWorkbench
          detail={detail}
          plugins={plugins}
          activePlugin={activePlugin}
          activeTab={codingTab}
          onTabChange={setCodingTab}
          title={title}
          onTitleChange={setTitle}
          slug={slug}
          onSlugChange={setSlug}
          visibility={visibility}
          onVisibilityChange={setVisibility}
          pluginKey={pluginKey}
          onPluginKeyChange={handlePluginKeyChange}
          statementMd={statementMd}
          onStatementMdChange={setStatementMd}
          configObj={configObj}
          configJsonText={configJsonText}
          jsonError={jsonError}
          clientSchemaErrors={clientSchemaErrors}
          onConfigObjChange={handleFormConfigChange}
          onConfigJsonTextChange={handleJsonTextChange}
          studentPreview={studentPreview}
          dataset={dataset}
          uploadingDataset={uploadingDataset}
          onUploadArchive={handleUploadArchive}
          onUploadQuickFile={uploadQuickFile}
          onNotify={setNotice}
        />
      )}

      {!loading && detail && !isCodingWorkbench && (
        <div className="va-grid-3" data-testid="authoring-workbench-3col">
          {/* Column 1: Read-Only Dataset Manifest Summary */}
          <section className="card va-pane-locked">
            <div className="card-head">
              <strong>{t('authoring.datasetColTitle')}</strong>
              <span className="badge mono">
                {dataset ? `${dataset.file_count}` : '0'}
              </span>
            </div>
            <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              <div style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                {t('authoring.datasetReadOnlyHint')}
              </div>

              {dataset && dataset.file_count > 0 ? (
                <>
                  <div className="alert" style={{ padding: '8px 10px', fontSize: '12.5px' }}>
                    <div>
                      <strong>{t('authoring.datasetDigestLabel')}:</strong>{' '}
                      <code className="mono">{dataset.dataset_digest.slice(0, 16)}...</code>
                    </div>
                    <div>
                      {t('authoring.datasetStats', {
                        count: dataset.file_count,
                        bytes: formatBytes(dataset.total_bytes),
                      })}
                    </div>
                  </div>
                  <table className="tbl" style={{ fontSize: '12.5px' }}>
                    <thead>
                      <tr>
                        <th>{t('authoring.datasetPath')}</th>
                        <th>{t('authoring.datasetSize')}</th>
                        <th>{t('authoring.datasetMode')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {dataset.files.map((f) => (
                        <tr key={f.path}>
                          <td className="mono" style={{ wordBreak: 'break-all' }}>
                            {f.path}
                          </td>
                          <td className="mono">{formatBytes(f.size_bytes)}</td>
                          <td className="mono">{f.mode}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </>
              ) : (
                <div className="alert" style={{ fontSize: '13px' }}>
                  {t('authoring.datasetEmpty')}
                </div>
              )}

              {showQuickFile && (
                <div
                  style={{
                    border: '1px solid var(--border)',
                    borderRadius: 'var(--radius-sm)',
                    padding: '10px',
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
                  <button
                    type="button"
                    className="btn btn-sm btn-primary"
                    disabled={uploadingDataset}
                    onClick={() => void handleQuickAddFile()}
                  >
                    {t('authoring.datasetAddSubmit')}
                  </button>
                </div>
              )}
            </div>
            <div className="va-pane-footer" style={{ flexDirection: 'column', alignItems: 'stretch', gap: '6px' }}>
              <input
                ref={archiveInputRef}
                type="file"
                accept=".tar,.tar.gz,.tgz"
                style={{ display: 'none' }}
                onChange={(e) => void handleUploadArchive(e.target.files?.[0])}
              />
              <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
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
              <div style={{ fontSize: '11.5px', color: 'var(--text-soft)' }}>
                {t('authoring.datasetDownloadAuditHint')}
              </div>
            </div>
          </section>

          {/* Column 2: ui_schema Form / JSON Source Editor */}
          <section className="card va-pane-locked">
            <div className="card-head">
              <strong>{t('authoring.configColTitle')}</strong>
              <div style={{ display: 'flex', gap: '6px' }}>
                {problemEditorSlotSpec && (
                  <button
                    type="button"
                    className={`btn btn-sm${configMode === 'slot' ? ' btn-primary' : ''}`}
                    onClick={() => setConfigMode('slot')}
                  >
                    {t('pluginSlot.modeCustom')}
                  </button>
                )}
                <button
                  type="button"
                  className={`btn btn-sm${configMode === 'form' ? ' btn-primary' : ''}`}
                  onClick={() => setConfigMode('form')}
                >
                  {t('authoring.modeForm')}
                </button>
                <button
                  type="button"
                  className={`btn btn-sm${configMode === 'json' ? ' btn-primary' : ''}`}
                  onClick={() => setConfigMode('json')}
                >
                  {t('authoring.modeJson')}
                </button>
              </div>
            </div>
            <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
              <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '10px' }}>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('authoring.fieldTitle')}
                  </div>
                  <input className="input" value={title} onChange={(e) => setTitle(e.target.value)} />
                </label>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('authoring.fieldVisibility')}
                  </div>
                  <select
                    className="input"
                    value={visibility}
                    onChange={(e) => setVisibility(e.target.value as 'public' | 'private')}
                  >
                    <option value="private">{t('problems.visibilityPrivate')}</option>
                    <option value="public">{t('problems.visibilityPublic')}</option>
                  </select>
                </label>
              </div>

              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.fieldPlugin')}
                </div>
                <select
                  className="input mono"
                  value={pluginKey}
                  onChange={(e) => handlePluginKeyChange(e.target.value)}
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

              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.fieldStatement')}
                </div>
                <textarea
                  className="input mono"
                  rows={5}
                  value={statementMd}
                  onChange={(e) => setStatementMd(e.target.value)}
                />
              </label>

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

              {configMode === 'slot' && activePlugin && problemEditorSlotSpec ? (
                <PluginSlotFrame
                  slot="problem_editor"
                  pluginId={activePlugin.plugin_id}
                  resolvedVersion={activePlugin.version}
                  slotSpec={problemEditorSlotSpec}
                  mode="edit"
                  payload={problemEditorPayload}
                  onChange={(nextVal) => {
                    if (nextVal && typeof nextVal === 'object' && !Array.isArray(nextVal)) {
                      handleFormConfigChange(nextVal as Record<string, unknown>);
                    }
                  }}
                  fallback={
                    <FormWidget
                      schema={problemConfigSchema}
                      value={configObj}
                      onChange={handleFormConfigChange}
                      errors={clientSchemaErrors}
                    />
                  }
                />
              ) : configMode === 'form' ? (
                <FormWidget
                  schema={problemConfigSchema}
                  value={configObj}
                  onChange={handleFormConfigChange}
                  errors={clientSchemaErrors}
                />
              ) : (
                <textarea
                  className="input mono"
                  data-testid="problem-config-json-editor"
                  rows={14}
                  value={configJsonText}
                  onChange={(e) => handleJsonTextChange(e.target.value)}
                />
              )}
            </div>
            <div className="va-pane-footer">
              <span className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {pluginKey} · draft v{detail.draft_version ?? 1}
              </span>
            </div>
          </section>

          {/* Column 3: Live x-student-visible Student Preview */}
          <section className="card va-pane-locked">
            <div className="card-head">
              <strong>{t('authoring.previewColTitle')}</strong>
              <span className="badge badge-accent mono">x-student-visible</span>
            </div>
            <div className="va-pane-body" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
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
                  style={{ padding: '10px', margin: 0, maxHeight: '220px' }}
                >
                  {JSON.stringify(studentPreview.projected, null, 2)}
                </pre>
              </div>

              <div>
                <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '6px' }}>
                  {t('authoring.previewStatementTitle')}
                </div>
                <div
                  style={{
                    border: '1px solid var(--border)',
                    borderRadius: 'var(--radius-sm)',
                    padding: '10px 12px',
                  }}
                >
                  <SafeMarkdown content={statementMd} />
                </div>
              </div>
            </div>
          </section>
        </div>
      )}
    </div>
  );
}
