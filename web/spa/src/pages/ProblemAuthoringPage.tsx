import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useBeforeUnload, useBlocker, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { authoringApi } from '../api/authoring';
import { ResourceCrumb } from '../components/layout/ResourceCrumb';
import { ApiError } from '../api/client';
import { problemsApi } from '../api/problems';
import {
  CodingProblemWorkbench,
  type CodingWorkbenchTab,
} from '../components/authoring/CodingProblemWorkbench';
import { ProblemGroupWorkbench } from '../components/authoring/ProblemGroupWorkbench';
import { ObjectiveProblemWorkbench } from '../components/authoring/ObjectiveProblemWorkbench';
import { SubjectiveWorkbench } from '../components/authoring/SubjectiveWorkbench';
import { DraftImages } from '../components/authoring/DraftImages';
import { QuickAddDatasetFileForm } from '../components/authoring/QuickAddDatasetFileForm';
import { StudentVisibilityPanel } from '../components/authoring/StudentVisibilityPanel';
import { PluginSlotFrame } from '../components/plugin/PluginSlotFrame';
import { FormWidget } from '../components/widgets/FormWidget';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ProblemMaintainer,
  ProblemRevisionAuthor,
  ValidationDiagnostic,
} from '../types/api';
import {
  collectReferencedDatasetFiles,
  directCaseFiles,
  draftWithDirectCase,
  hasCanonicalCases,
  isCodingPlugin,
  orderedCases,
  readCodingConfig,
  reindexCodingCases,
  type DirectCaseData,
} from '../utils/codingAuthoring';
import {
  downloadAuthoringRecovery,
  matchesSavedDraft,
  readAuthoringRecovery,
  type AuthoringRecovery,
  type CaseReorderCheckpoint,
} from '../utils/authoringRecovery';
import { undoCaseReorder } from '../utils/undoCaseReorder';
import { formatBytes, formatDateTime, shortId } from '../utils/format';
import {
  validateAgainstJsonSchema,
  type SchemaValidationError,
} from '../utils/jsonSchemaValidator';
import { projectStudentVisible } from '../utils/studentVisibility';
import { isObjectivePlugin, isSubjectivePlugin } from '../utils/pluginPresentation';
import { subjectiveIssues } from '../utils/subjectivePublish';
import { SubjectivePublishSummary } from '../components/authoring/SubjectivePublishSummary';
import { allowsFiles, useFileLimits } from '../utils/answerFiles';
import { firstMarkdownTitle } from '../utils/safeMarkdown';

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

function UnsavedDraftGuard({ discarded }: { discarded: { current: boolean } }) {
  const { t } = useLocale();
  useBeforeUnload(event => {
    event.preventDefault();
    event.returnValue = true;
  });
  useBlocker(({ currentLocation, nextLocation }) => !discarded.current &&
    currentLocation.pathname !== nextLocation.pathname && !window.confirm(t('authoring.subjective.leave')));
  return null;
}

export function ProblemAuthoringPage() {
  const { problemId } = useParams();
  const userId = useAuth().user?.id;
  return <AuthoringSession key={`${userId}:${problemId}`} />;
}

function AuthoringSession() {
  const { problemId: routeProblemId } = useParams();
  const [searchParams] = useSearchParams();
  const attachToGroupId = searchParams.get('attachToGroup');
  const [attachingToGroup, setAttachingToGroup] = useState(false);
  const navigate = useNavigate();
  const { locale, t } = useLocale();
  const userId = useAuth().user?.id;
  const archiveInputRef = useRef<HTMLInputElement | null>(null);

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
  const [directData, setDirectData] = useState<DirectCaseData>({});
  const directBaseline = useRef<DirectCaseData>({});
  const directCurrent = useRef(directData);
  const directLoadSequence = useRef(0);
  // Position in the persisted manifest, or zero for a newly typed pair.
  const [caseSources, setCaseSources] = useState<number[] | null>(null);
  const [reorderCheckpoint, setReorderCheckpoint] = useState<CaseReorderCheckpoint | null>(null);
  const [recoveryConflict, setRecoveryConflict] = useState<AuthoringRecovery | null>(null);
  const [recoveryUnavailable, setRecoveryUnavailable] = useState(false);
  const backupWriter = useRef<((data: AuthoringRecovery | null) => boolean) | null>(null);
  const discarded = useRef(false);
  const detailRequest = useRef(0);
  const [configMode, setConfigMode] = useState<'slot' | 'form' | 'json'>('form');
  const [codingTab, setCodingTab] = useState<CodingWorkbenchTab>('statement');
  const [configJsonText, setConfigJsonText] = useState('{}');
  const [jsonError, setJsonError] = useState<string | null>(null);

  // Publish & action states
  const [saving, setSaving] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [diagnostics, setDiagnostics] = useState<ValidationDiagnostic[]>([]);
  const [uploadingDataset, setUploadingDataset] = useState(false);
  const [showQuickFile, setShowQuickFile] = useState(false);
  const [showPublishConfirm, setShowPublishConfirm] = useState(false);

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
      const maintainable = (probRes.problems ?? []).filter((p) => p.is_maintainer === true);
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

  useEffect(() => () => { detailRequest.current++; }, []);

  async function handleEditCase(input: string) {
    if (!detail || !dataset || saving || publishing || uploadingDataset || jsonError) return;
    const match = /^cases\/([1-9]\d*)\.in$/.exec(input);
    if (!match) {
      setError(t('authoring.coding.invalidCaseFormat'));
      return;
    }
    const position = Number(match[1]);
    const source = caseSources?.[position - 1] ?? position;
    const stem = `cases/${source}`;
    setError(null);
    if (!source || !dataset?.files.some((f) => f.path === `${stem}.in` || f.path === `${stem}.out`)) {
      handleDirectDataChange({ ...directCurrent.current, [input]: { input: '', output: '' } });
      return;
    }
    const sequence = ++directLoadSequence.current;
    setUploadingDataset(true);
    try {
      const read = async (path: string) => {
        const { content_base64 } = await authoringApi.readDatasetFile(detail.id, path, dataset.dataset_digest);
        const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(Uint8Array.from(atob(content_base64), (c) => c.charCodeAt(0)));
        if (text.includes('\0')) throw new Error(t('authoring.workspaceBinary'));
        return text;
      };
      const [text, output] = await Promise.all([read(`${stem}.in`), read(`${stem}.out`)]);
      if (sequence !== directLoadSequence.current) return;
      const data = { input: text, output };
      directBaseline.current = { ...directBaseline.current, [input]: data };
      handleDirectDataChange({ ...directCurrent.current, [input]: data });
    } catch (err) {
      if (sequence === directLoadSequence.current) setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setUploadingDataset(false);
    }
  }

  const loadProblemDetail = useCallback(
    async (id: string, restore = true) => {
      const request = ++detailRequest.current;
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
          authoringApi.getDatasetSummary(id).catch(() => null),
          authoringApi.listRevisions(id).catch(() => ({ revisions: [] })),
          authoringApi.listMaintainers(id).catch(() => ({ maintainers: [] })),
        ]);
        if (request !== detailRequest.current) return;
        const p = probRes.problem;
        let cached: AuthoringRecovery | null = null;
        try {
          const recovery = userId ? readAuthoringRecovery(userId, p.id) : null;
          backupWriter.current = recovery?.write ?? null;
          if (restore) cached = recovery?.data ?? null;
        } catch {
          // Do not erase a backup we could not read.
          backupWriter.current = null;
        }
        const recovered = cached && cached.version === p.draft_version &&
          (cached.digest ?? '') === (p.draft_dataset_digest ?? '') ? cached : null;
        setRecoveryConflict(cached && !recovered ? cached : null);
        setRecoveryUnavailable(false);
        setDetail(p);
        setDataset(dsRes && (p.draft_dataset_digest ?? '') === dsRes.dataset_digest ? dsRes : null);
        setRevisions(revRes.revisions ?? []);
        setMaintainers(maintRes.maintainers ?? []);

        setTitle(recovered?.title ?? (isSubjectivePlugin(p.plugin_id) && p.draft_config?.auto_title
          ? firstMarkdownTitle(p.statement_md ?? '') : p.title ?? ''));
        setSlug(recovered?.slug ?? p.slug ?? '');
        setVisibility(recovered?.visibility ?? p.visibility ?? 'private');
        setPluginKey(`${p.plugin_id}@${p.plugin_version}`);
        setStatementMd(recovered?.statement ?? p.statement_md ?? '');
        const cfg = recovered?.config ?? p.draft_config ?? {};
        setConfigObj(cfg);
        setConfigJsonText(recovered?.jsonText ?? JSON.stringify(cfg, null, 2));
        setJsonError(recovered?.jsonError ?? null);
        if (recovered) setNotice(t('authoring.recoveryRestored'));
        directLoadSequence.current++;
        setCaseSources(recovered?.sources ?? null);
        setReorderCheckpoint(recovered?.reorder ?? null);
        directBaseline.current = recovered?.baseline ?? {};
        directCurrent.current = recovered?.directData ?? {};
        setDirectData(directCurrent.current);
      } catch (err) {
        if (request === detailRequest.current) setError(err instanceof Error ? err.message : t('common.unknownError'));
      }
    },
    [t, userId],
  );

  useEffect(() => {
    if (selectedId) {
      void loadProblemDetail(selectedId);
    }
  }, [selectedId, loadProblemDetail]);

  const backup = useMemo(() => {
    if (!detail || detail.id !== selectedId) return null;
    const data = {
      version: detail.draft_version, digest: detail.draft_dataset_digest,
      title, slug, visibility, statement: statementMd, config: configObj, jsonText: configJsonText, jsonError,
      directData, baseline: directBaseline.current, sources: caseSources, reorder: reorderCheckpoint,
    };
    return matchesSavedDraft(detail, data) ? null : data;
  }, [detail, selectedId, title, slug, visibility, statementMd, configObj, configJsonText,
    jsonError, directData, caseSources, reorderCheckpoint]);

  useEffect(() => {
    if (!userId || !detail || detail.id !== selectedId || recoveryConflict) return;
    try {
      setRecoveryUnavailable(!backupWriter.current?.(backup));
    } catch {
      setRecoveryUnavailable(true);
    }
  }, [userId, detail, selectedId, recoveryConflict, backup]);

  const activePlugin = useMemo(() => {
    const [pid, ver] = pluginKey.split('@');
    return plugins.find((p) => p.plugin_id === pid && p.version === ver) ?? null;
  }, [plugins, pluginKey]);
  const isCodingWorkbench = isCodingPlugin(pluginKey.split('@')[0]);
  const isObjectiveWorkbench = isObjectivePlugin(pluginKey.split('@')[0]);
  const missingObjectiveStem = isObjectiveWorkbench && !statementMd.trim();
  const isSubjectiveWorkbench = isSubjectivePlugin(pluginKey.split('@')[0]);
  const fileMode = isSubjectiveWorkbench && allowsFiles(configObj);
  const platform = useFileLimits(isSubjectiveWorkbench);
  const issues = isSubjectiveWorkbench ? subjectiveIssues(configObj, title, statementMd, visibility, platform) : [];
  const blocked = issues.some(issue => !issue.warning) || (fileMode && !platform);
  const draft = useMemo(() => ({ title, slug, visibility, statementMd, configObj }),
    [title, slug, visibility, statementMd, configObj]);
  const currentDraft = useRef(draft);
  currentDraft.current = draft;
  const reviewed = useRef(draft);
  useEffect(() => {
    if (isSubjectiveWorkbench && showPublishConfirm && !publishing && reviewed.current !== draft) {
      setShowPublishConfirm(false);
      setError(t('authoring.subjective.reviewAgain'));
    }
  }, [draft, isSubjectiveWorkbench, publishing, showPublishConfirm, t]);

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

  function handleFormConfigChange(next: Record<string, unknown>) {
    if (isCodingWorkbench) {
      const previous = readCodingConfig(configObj);
      if (uploadingDataset || jsonError || previous.cases?.length && previous.subtasks?.length) return;
      const before = orderedCases(previous);
      const after = orderedCases(readCodingConfig(next));
      if (after.length < before.length || after.some((tc) => tc.id === '')) {
        if (!dataset || saving || publishing) return;
        if (!hasCanonicalCases(previous)) {
          setError(t('authoring.coding.invalidCaseFormat'));
          return;
        }
        const indexed = reindexCodingCases(next, directData);
        const paths = new Set(dataset.files.map((file) => file.path));
        const oldSources = caseSources ?? before.map((tc) => paths.has(tc.input) ? Number(tc.id) : 0);
        const sources = indexed.sources.map((id) => id ? oldSources[id - 1] : 0);
        const moved = sources.some((id, i) => id !== 0 && id !== i + 1);
        const removed = after.length < before.length && oldSources.some((id, i) => id !== 0 && id !== sources[i]);
        if (!caseSources && paths.has(`cases/${before.length + 1}.in`)) {
          setError(t('authoring.coding.existingCaseFiles'));
          return;
        }
        if (caseSources || moved || removed) {
          // Cancel a pending remap when edits return every stored pair to its original position.
          const storedPairs = dataset.files.filter((file) => /^cases\/[1-9]\d*\.in$/.test(file.path)).length;
          const unchanged = sources.filter(Boolean).length === storedPairs &&
            sources.every((id, i) => id === (paths.has(`cases/${i + 1}.in`) ? i + 1 : 0));
          setCaseSources(unchanged ? null : sources);
          setReorderCheckpoint(unchanged ? null : {
            ...(reorderCheckpoint ?? { config: configObj, directData, baseline: directBaseline.current }),
            origins: indexed.sources.map((id) => id ? (reorderCheckpoint ? reorderCheckpoint.origins[id - 1] ?? 0 : id) : 0),
          });
          setNotice(null);
        }
        const baseline: DirectCaseData = {};
        indexed.sources.forEach((id, i) => {
          const original = directBaseline.current[`cases/${id}.in`];
          if (id && original) baseline[`cases/${i + 1}.in`] = original;
        });
        directBaseline.current = baseline;
        directLoadSequence.current++;
        handleDirectDataChange(indexed.directData);
        next = indexed.config;
      }
    }
    setConfigObj(next);
    setConfigJsonText(JSON.stringify(next, null, 2));
    setJsonError(null);
  }

  function cancelCaseReorder() {
    if (!reorderCheckpoint || saving || publishing || uploadingDataset || jsonError) return;
    const restored = undoCaseReorder(reorderCheckpoint, configObj, directData, directBaseline.current);
    directBaseline.current = restored.baseline;
    handleDirectDataChange(restored.directData);
    setConfigObj(restored.config);
    setConfigJsonText(JSON.stringify(restored.config, null, 2));
    setCaseSources(null);
    setReorderCheckpoint(null);
  }

  function handleJsonTextChange(raw: string) {
    if (isCodingWorkbench && (uploadingDataset || saving || publishing)) return;
    setConfigJsonText(raw);
    try {
      const parsed = JSON.parse(raw) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setJsonError(t('authoring.jsonParseError'));
        return;
      }
      const next = parsed as Record<string, unknown>;
      if (isCodingWorkbench) {
        const cfg = readCodingConfig(next);
        if (!(cfg.cases?.length && cfg.subtasks?.length)) {
          if (!hasCanonicalCases(cfg)) {
            setJsonError(t('authoring.coding.invalidCaseFormat'));
            return;
          }
          const count = orderedCases(cfg).length;
          const persisted = orderedCases(readCodingConfig(detail?.draft_config ?? {})).length;
          if (caseSources ? count !== caseSources.length : count < persisted) {
            setJsonError(t('authoring.coding.removeInEditor'));
            return;
          }
        }
      }
      setConfigObj(next);
      setJsonError(null);
    } catch {
      setJsonError(t('authoring.jsonParseError'));
    }
  }
  function handleDirectDataChange(next: typeof directData) {
    directCurrent.current = next;
    setDirectData(next);
  }

  function datasetChanged(version: number, summary: DatasetSummaryView) {
    if (!detail) return;
    setDetail((prev) => prev && prev.id === detail.id && version === (prev.draft_version ?? 0) + 1
      ? { ...prev, draft_version: version, draft_dataset_digest: summary.dataset_digest } : prev);
    setDataset(summary);
  }

  async function reloadDataset() {
    if (!detail || uploadingDataset) return;
    setUploadingDataset(true);
    setError(null);
    try {
      const summary = await authoringApi.getDatasetSummary(detail.id);
      if ((detail.draft_dataset_digest ?? '') !== summary.dataset_digest) {
        setError(t('authoring.coding.summaryFailed'));
        return;
      }
      setDataset(summary);
    } catch {
      setDataset(null);
    } finally {
      setUploadingDataset(false);
    }
  }

  async function refreshSavedDataset(saved: ProblemAuthoringDetail) {
    try {
      const summary = await authoringApi.getDatasetSummary(saved.id);
      if ((saved.draft_dataset_digest ?? '') !== summary.dataset_digest) {
        throw new Error(t('authoring.coding.summaryFailed'));
      }
      setDataset(summary);
    } catch (err) {
      setDataset(null);
      throw err;
    }
  }

  async function saveDraft() {
    if (!detail) throw new Error('No problem selected');
    const cfg = readCodingConfig(configObj);
    if (isCodingWorkbench && !hasCanonicalCases(cfg)) throw new Error(t('authoring.coding.invalidCaseFormat'));
    const referenced = collectReferencedDatasetFiles(cfg);
    const files = Array.from(directCaseFiles(referenced, directData, directBaseline.current));
    const [pid, ver] = pluginKey.split('@');
    const res = await authoringApi.updateDraft(detail.id, {
      title: title.trim(),
      slug: slug.trim() || (isSubjectiveWorkbench && detail.slug ? '' : undefined),
      visibility,
      plugin_id: pid || detail.plugin_id,
      plugin_version: ver || detail.plugin_version,
      statement_md: statementMd,
      draft_config: configObj,
      expected_draft_version: detail.draft_version,
      dataset_files: files,
      ...(caseSources && { dataset_case_sources: caseSources }),
    });
    directBaseline.current = directData;
    setDetail(res.problem);
    if (isSubjectiveWorkbench) {
      setTitle(value => value === title ? res.problem.title : value);
      setSlug(value => value === slug ? res.problem.slug ?? '' : value);
    }
    if (files.length || caseSources) {
      setCaseSources(null);
      setReorderCheckpoint(null);
      setDataset(null);
      await refreshSavedDataset(res.problem);
    }
    return res.problem.draft_version;
  }

  async function handleSaveDirectCase(linkInput: string) {
    if (!detail || !dataset || saving || publishing || uploadingDataset || jsonError || caseSources) return;
    const draft = draftWithDirectCase(detail.draft_config ?? {}, configObj, linkInput);
    setNotice(null);
    if (!draft) {
      setError(t('authoring.coding.caseSaveConflict'));
      return;
    }

    const data = directData[linkInput];
    setSaving(true);
    setError(null);
    try {
      const { problem } = await authoringApi.updateDraft(detail.id, {
        expected_draft_version: detail.draft_version,
        draft_config: draft,
        dataset_files: Array.from(directCaseFiles(
          collectReferencedDatasetFiles(readCodingConfig(draft)), { [linkInput]: data }, directBaseline.current,
        )),
      });
      setDetail(problem);
      directBaseline.current = { ...directBaseline.current, [linkInput]: data };
      setNotice(t('authoring.coding.caseSaved'));
      // Keep edits made while the save was in flight, including edits to other rows.
      if (directCurrent.current[linkInput] === directData[linkInput]) {
        const next = { ...directCurrent.current };
        delete next[linkInput];
        handleDirectDataChange(next);
      }
      setDataset(null);
      await refreshSavedDataset(problem);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSaving(false);
    }
  }

  function draftError(err: unknown) {
    if (err instanceof ApiError) {
      if (err.code === 'DRAFT_VERSION_CONFLICT') return t('authoring.versionConflict');
      if (err.code === 'CONFLICT') return t('authoring.slugConflictError');
    }
    return err instanceof Error ? err.message : t('common.unknownError');
  }

  async function handleSaveDraft() {
    if (!detail || detail.problem_kind === 'group' || saving || publishing || uploadingDataset || jsonError || isCodingWorkbench && !dataset) return;
    if (!isSubjectiveWorkbench && clientSchemaErrors.length > 0) {
      setError(t('authoring.schemaErrorsTitle'));
      return;
    }
    setSaving(true);
    setError(null);
    setNotice(null);
    try {
      await saveDraft();
      setNotice(t(isSubjectiveWorkbench && currentDraft.current !== draft
        ? 'authoring.subjective.newerChanges' : 'authoring.draftSaved'));

    } catch (err) {
      setError(draftError(err));
    } finally {
      setSaving(false);
    }
  }

  const saveShortcutRef = useRef(handleSaveDraft);
  saveShortcutRef.current = handleSaveDraft;

  useEffect(() => {
    if (detail?.problem_kind === 'group') return;
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 's') {
        e.preventDefault();
        void saveShortcutRef.current();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [detail?.problem_kind]);

  async function handlePublish() {
    if (!detail || blocked || missingObjectiveStem || publishing || uploadingDataset || jsonError || isCodingWorkbench && !dataset) return;
    if (clientSchemaErrors.length > 0) {
      setError(t('authoring.schemaErrorsTitle'));
      return;
    }

    reviewed.current = draft;
    setShowPublishConfirm(true);
  }

  async function handleConfirmPublish() {
    if (!detail || blocked || missingObjectiveStem || publishing || saving || uploadingDataset || jsonError || isCodingWorkbench && !dataset) return;
    if (isSubjectiveWorkbench && reviewed.current !== draft) return;
    const request = detailRequest.current;

    // Step 1: Save the draft first
    setSaving(true);
    setError(null);
    setNotice(null);
    setDiagnostics([]);

    let savedDraftVersion: number;
    try {
      savedDraftVersion = await saveDraft();

    } catch (err) {
      setError(draftError(err));
      setShowPublishConfirm(false);
      return;
    } finally {
      setSaving(false);
    }

    if (request !== detailRequest.current) return;
    if (isSubjectiveWorkbench && currentDraft.current !== draft) {
      setError(t('authoring.subjective.reviewAgain'));
      setShowPublishConfirm(false);
      return;
    }

    // Step 2: Publish the exact saved draft version
    setPublishing(true);
    try {
      const res = await authoringApi.publishRevision(detail.id, savedDraftVersion);
      if (isSubjectiveWorkbench) {
        // First publication may assign a code and increment the draft version. Don't reload
        // mutable fields: either a local edit or another maintainer may already be ahead.
        setDetail(prev => prev && ({ ...prev, latest_revision_id: res.revision.id,
          draft_version: res.draft_version, slug: res.slug }));
        setSlug(value => value.trim() === slug.trim() ? res.slug ?? '' : value);
        setRevisions(prev => [res.revision, ...prev]);
      } else {
        await loadProblemDetail(detail.id, false);
      }
      const published = `${t('authoring.publishSuccess')} (v${res.revision.revision_no})`;
      setNotice(isSubjectiveWorkbench && currentDraft.current !== draft
        ? `${published} · ${t('authoring.subjective.newerChanges')}` : published);
    } catch (err) {
      const diags = extractDiagnostics(err);
      setDiagnostics(diags);
      setError(
        diags.length > 0
          ? t('authoring.publishFailed')
          : draftError(err),
      );
    } finally {
      setPublishing(false);
      setShowPublishConfirm(false);
    }
  }


  async function handleUploadArchive(file: File | undefined) {
    if (!detail || !file || saving || publishing || uploadingDataset) return;
    if (isCodingWorkbench && (!dataset || jsonError || !window.confirm(t('authoring.coding.replaceConfirm')))) return;

    setUploadingDataset(true);
    setError(null);
    setNotice(null);
    try {
      const result = await authoringApi.uploadDatasetArchive(detail.id, file, isCodingWorkbench ? detail.draft_version : undefined);
      if (isCodingWorkbench) {
        if (!result.draftConfig) throw new Error(t('authoring.coding.summaryFailed'));
        // Only the case tree is overwritten; retain all other unsaved settings.
        const next = { ...configObj };
        delete next.cases;
        delete next.subtasks;
        for (const key of ['cases', 'subtasks']) {
          if (key in result.draftConfig) next[key] = result.draftConfig[key];
        }
        setConfigObj(next);
        setConfigJsonText(JSON.stringify(next, null, 2));
        directLoadSequence.current++;
        directBaseline.current = {};
        handleDirectDataChange({});
        setCaseSources(null);
        setReorderCheckpoint(null);
        setDiagnostics([]);
        setDetail({ ...detail, draft_config: result.draftConfig, draft_version: result.draftVersion,
          draft_dataset_digest: result.dataset.dataset_digest });
        setDataset(result.dataset);
        setNotice(t('authoring.coding.imported'));
      } else {
        datasetChanged(result.draftVersion, result.dataset);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setUploadingDataset(false);
      if (archiveInputRef.current) archiveInputRef.current.value = '';
    }
  }

  async function uploadQuickFile(path: string, content: string): Promise<boolean> {
    if (!detail || !path.trim()) return false;

    setUploadingDataset(true);
    setError(null);
    try {
      const { dataset: nextDataset, draftVersion } = await authoringApi.uploadDatasetFiles(detail.id, [
        { path: path.trim(), content, mode: '0644' },
      ]);
      datasetChanged(draftVersion, { ...nextDataset, directories: dataset?.directories });
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      return false;
    } finally {
      setUploadingDataset(false);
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
      const request = detailRequest.current;
      await authoringApi.deleteRevision(detail.id, revId);
      const res = await authoringApi.listRevisions(detail.id);
      if (request !== detailRequest.current) return;
      const latest = res.revisions?.[0];
      setRevisions(res.revisions ?? []);
      setDetail(current => current?.latest_revision_id === revId
        ? { ...current, latest_revision_id: latest?.id ?? null, latest_revision: null }
        : current);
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
      setSelectedId(res.problem.id);
      navigate(`/authoring/problems/${res.problem.id}`, { replace: true });
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleDiscardDraft() {
    if (!detail || saving || publishing || uploadingDataset ||
        !window.confirm(t(detail.latest_revision_id ? 'authoring.confirmRevertDraft' : 'authoring.confirmDeleteDraft'))) return;
    setError(null);
    try {
      const result = await authoringApi.discardDraft(detail.id, detail.latest_revision_id ?? null);
      backupWriter.current?.(null);
      if (result.deleted) {
        discarded.current = true;
        navigate('/authoring/problems');
      } else {
        await loadProblemDetail(detail.id, false);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleAttachAndReturn() {
    if (!attachToGroupId || !detail || attachingToGroup) return;
    if (!detail.latest_revision_id) {
      setError(t('problemGroup.attachPublishFirst'));
      return;
    }
    setAttachingToGroup(true);
    setError(null);
    try {
      await authoringApi.appendGroupMembers(attachToGroupId, {
        members: [
          {
            source_problem_id: detail.id,
            pinned_source_revision_id: detail.latest_revision_id,
            points: 10,
          },
        ],
      });
      navigate(`/authoring/problems/${encodeURIComponent(attachToGroupId)}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setAttachingToGroup(false);
    }
  }

  const revisionsButton = (
    <button type="button" className="btn btn-sm" aria-expanded={activeDrawer === 'revisions'}
      onClick={() => setActiveDrawer(activeDrawer === 'revisions' ? 'none' : 'revisions')}>
      {t('authoring.revisionsBtn')} ({revisions.length})
    </button>
  );
  const revisionsDrawer = activeDrawer === 'revisions' && detail && (
    <section className="card card-pad" aria-label={t('authoring.revisionsTitle')} style={{ overflowX: 'auto' }}>
      <strong>{t('authoring.revisionsTitle')}</strong>
      <table className="tbl">
        <thead>
          <tr>
            <th>{t('authoring.revisionNo')}</th>
            <th>{t('authoring.revisionStatus')}</th>
            <th>{t('authoring.revisionPublishedAt')}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {revisions.map((r) => (
            <tr key={r.id}>
              <td className="mono" title={r.id}>
                v{r.revision_no} ({shortId(r.id)})
              </td>
              <td>
                <span className={`badge ${r.archived_at ? 'badge-warn' : 'badge-ok'}`}>
                  {r.archived_at ? t('authoring.revisionArchived') : t('authoring.revisionActive')}
                </span>
              </td>
              <td>{formatDateTime(r.created_at, locale)}</td>
              <td style={{ display: 'flex', gap: '6px' }}>
                {!r.archived_at && (
                  <button type="button" className="btn btn-sm" onClick={() => void handleArchiveRevision(r.id)}>
                    {t('authoring.archiveRevision')}
                  </button>
                )}
                <button type="button" className="btn btn-sm" onClick={() => void handleDeleteRevision(r.id)}>
                  {t('authoring.deleteRevision')}
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );

  if (detail?.problem_kind === 'group') {
    const latest = revisions.find(r => r.id === detail.latest_revision_id);
    return (
      <><ResourceCrumb label={detail.slug || detail.title} />
      <ProblemGroupWorkbench
        detail={detail}
        plugins={plugins}
        onReload={() => loadProblemDetail(detail.id, false)}
        history={{
          button: revisionsButton,
          drawer: <>{error && <div className="alert alert-err" role="alert">{error}</div>}{revisionsDrawer}</>,
          revisionNo: latest?.revision_no,
          archived: Boolean(latest?.archived_at),
        }}
      /></>
    );
  }

  return (
    <div className={isSubjectiveWorkbench ? 'subjective-page' : undefined} style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
      {isSubjectiveWorkbench && backup && <UnsavedDraftGuard discarded={discarded} />}
      {attachToGroupId && detail && (
        <div
          className="alert alert-ok"
          data-testid="attach-to-group-banner"
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            gap: '12px',
            flexWrap: 'wrap',
          }}
        >
          <span>{t('problemGroup.attachBanner')}</span>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={attachingToGroup}
            onClick={() => void handleAttachAndReturn()}
            data-testid="attach-and-return-btn"
          >
            {attachingToGroup ? t('common.loading') : t('problemGroup.attachAndReturn')}
          </button>
        </div>
      )}

      <ResourceCrumb label={detail?.slug || detail?.title} />
      {/* Top Workbench Controls */}
      <div
        className="card card-pad subjective-actions"
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
          padding: '14px 18px',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '12px', flexWrap: 'wrap' }}>
          <Link
            to="/authoring/problems"
            className="btn btn-sm"
            style={{ textDecoration: 'none', display: 'inline-flex', alignItems: 'center', gap: '4px' }}
          >
            &larr; {t('authoring.backToList')}
          </Link>
          <h1 style={{ margin: 0, fontSize: '18px', fontWeight: 700 }}>
            {detail?.slug ? `${detail.slug} - ` : ''}{(isSubjectiveWorkbench ? title : detail?.title) || t('authoring.title')}
          </h1>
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
              {revisionsButton}
              <button type="button" className="btn btn-sm" disabled={saving || publishing || uploadingDataset} onClick={() => void handleDiscardDraft()}>
                {t(detail.latest_revision_id ? 'authoring.revertDraft' : 'authoring.deleteDraft')}
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void handleSaveDraft()}
                disabled={saving || publishing || uploadingDataset || Boolean(jsonError) || isCodingWorkbench && !dataset}
              >
                {saving ? t('authoring.savingDraft') : t('authoring.saveDraft')}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                data-testid="publish-revision-btn"
                onClick={() => void handlePublish()}
                disabled={blocked || missingObjectiveStem || saving || publishing || uploadingDataset || Boolean(jsonError) || isCodingWorkbench && !dataset}
              >
                {publishing ? t('authoring.publishing') : t('authoring.publish')}
              </button>
            </>
          )}
        </div>
      </div>

      {detail && missingObjectiveStem && (
        <div className="alert alert-warn" role="status" data-testid="objective-stem-required">
          {t('solvePage.objectiveStemRequired')}
        </div>
      )}
      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}
      {caseSources ? <div className="alert alert-warn" role="status">
        {t('authoring.coding.pendingReorder')}{' '}
        <button type="button" className="btn btn-xs" disabled={saving || publishing || uploadingDataset || Boolean(jsonError)}
          onClick={cancelCaseReorder}>{t('authoring.coding.cancelReorder')}</button>
      </div> : notice && <div className="alert alert-ok">{notice}</div>}
      {recoveryUnavailable && <div className="alert alert-warn" role="alert">{t('authoring.recoveryUnavailable')}</div>}
      {recoveryConflict && <div className="alert alert-warn" role="alert">
        {t('authoring.recoveryConflict')}{' '}
        <button type="button" className="btn btn-xs" onClick={() => downloadAuthoringRecovery(recoveryConflict)}>
          {t('authoring.recoveryDownload')}
        </button>{' '}
        {isSubjectiveWorkbench && <button type="button" className="btn btn-xs" disabled={saving || publishing} onClick={() => {
          if (backup && !window.confirm(t('authoring.subjective.replaceEdits'))) return;
          setTitle(recoveryConflict.title);
          setSlug(recoveryConflict.slug);
          setVisibility(recoveryConflict.visibility);
          setStatementMd(recoveryConflict.statement);
          handleFormConfigChange(recoveryConflict.config);
          setRecoveryConflict(null);
          setNotice(t('authoring.recoveryRestored'));
        }}>{t('authoring.subjective.restoreBackup')}</button>}
        <button type="button" className="btn btn-xs" onClick={() => setRecoveryConflict(null)}>
          {t('authoring.recoveryDismiss')}
        </button>
      </div>}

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
              <input className="input mono" placeholder={t('authoring.fieldSlugPlaceholder')} value={createSlug} onChange={(e) => setCreateSlug(e.target.value)} />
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
            if (!saving && !publishing && e.target === e.currentTarget) setShowPublishConfirm(false);
          }}
        >
          <div
            className="card card-pad" role="dialog" aria-modal="true" aria-label={t('authoring.publishConfirmTitle')}
            style={{
              maxWidth: '500px', maxHeight: '90dvh', overflow: 'auto',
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
              {isSubjectiveWorkbench && <SubjectivePublishSummary config={configObj} visibility={visibility} issues={issues} platform={platform} />}
            </div>
            <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setShowPublishConfirm(false)}
                disabled={saving || publishing}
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

      {revisionsDrawer}
      {loading && <div className="card card-pad">{t('common.loading')}</div>}

      {/* Authoring Workbench: LibreOJ Multi-Tab Workbench for plugin.oi_coding, 3-Column Workbench for other plugins */}
      {!loading && detail && isCodingWorkbench && (
        <CodingProblemWorkbench
          meta={{
            detail,
            plugins,
            title,
            slug,
            visibility,
            pluginKey,
            onTitleChange: setTitle,
            onSlugChange: setSlug,
            onVisibilityChange: setVisibility,
          }}
          statement={{
            markdown: statementMd,
            onChange: setStatementMd,
          }}
          config={{
            obj: configObj,
            jsonText: configJsonText,
            jsonError,
            schemaErrors: clientSchemaErrors,
            serverDiagnostics: diagnostics,
            studentPreview,
            onObjChange: handleFormConfigChange,
            onJsonTextChange: handleJsonTextChange,
            caseEditor: {
              directData,
              onDirectDataChange: handleDirectDataChange,
              onEditCase: handleEditCase,
              onSaveDirectCase: saving || publishing || uploadingDataset || jsonError || caseSources || !dataset ||
                !hasCanonicalCases(readCodingConfig(configObj)) ? null : handleSaveDirectCase,
            },
          }}
          dataset={{
            summary: dataset,
            uploading: uploadingDataset || saving || publishing,
            uploadBlocked: Boolean(jsonError) || !dataset,
            onRetry: !dataset ? () => void reloadDataset() : undefined,
            caseSources,
            onUploadArchive: handleUploadArchive,
          }}
          activeTab={codingTab}
          onTabChange={setCodingTab}
        />
      )}

      {!loading && detail && isObjectiveWorkbench && (
        <ObjectiveProblemWorkbench
          title={title}
          slug={slug}
          visibility={visibility}
          statementMd={statementMd}
          configObj={configObj}
          configJsonText={configJsonText}
          studentPreview={studentPreview}
          schemaErrors={clientSchemaErrors}
          onTitleChange={setTitle}
          onSlugChange={setSlug}
          onVisibilityChange={setVisibility}
          onStatementChange={setStatementMd}
          onConfigChange={handleFormConfigChange}
        />
      )}

      {!loading && detail && isSubjectiveWorkbench && (
        <DraftImages key={detail.id} id={detail.id} statement={statementMd} config={configObj}>
        <SubjectiveWorkbench title={title} statementMd={statementMd} config={configObj} issues={issues}
          platform={platform}
          visible={studentPreview.projected} onTitleChange={setTitle} onStatementChange={setStatementMd}
          onConfigChange={handleFormConfigChange} properties={
            <div className="subjective-row">
              <label>{t('authoring.fieldSlug')}
                <input className="input mono" value={slug} onChange={event => setSlug(event.target.value)} />
              </label>
              <label>{t('authoring.fieldVisibility')}
                <select className="input" value={visibility} onChange={event => setVisibility(event.target.value as 'public' | 'private')}>
                  <option value="private">{t('problems.visibilityPrivate')}</option>
                  <option value="public">{t('problems.visibilityPublic')}</option>
                </select>
              </label>
            </div>
          } />
        </DraftImages>
      )}
      {!loading && detail && !isCodingWorkbench && !isObjectiveWorkbench && !isSubjectiveWorkbench && (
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
                <QuickAddDatasetFileForm
                  uploading={uploadingDataset}
                  onSubmit={uploadQuickFile}
                  onCancel={() => setShowQuickFile(false)}
                />
              )}
            </div>
            <div className="va-pane-footer" style={{ flexDirection: 'column', alignItems: 'stretch', gap: '6px' }}>
              <input
                ref={archiveInputRef}
                type="file"
                accept=".tar,.tar.gz,.tgz,.zip"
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
              <div style={{ display: 'grid', gridTemplateColumns: '2fr 1fr 1fr', gap: '10px' }}>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('authoring.fieldTitle')}
                  </div>
                  <input className="input" value={title} onChange={(e) => setTitle(e.target.value)} />
                </label>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('authoring.fieldSlug')}
                  </div>
                  <input className="input mono" aria-label={t('authoring.fieldSlug')} placeholder={t('authoring.fieldSlugPlaceholder')} value={slug} onChange={(e) => setSlug(e.target.value)} />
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

              <div>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('authoring.fieldPlugin')}
                </div>
                <span className="badge mono">{pluginKey}</span>
              </div>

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
                {pluginKey}
              </span>
            </div>
          </section>

          {/* Column 3: Live x-student-visible Student Preview */}
          <StudentVisibilityPanel
            studentPreview={studentPreview}
            sectionClassName="card va-pane-locked"
            bodyClassName="va-pane-body"
            maxJsonHeight="220px"
          >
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
          </StudentVisibilityPanel>
        </div>
      )}
    </div>
  );
}
