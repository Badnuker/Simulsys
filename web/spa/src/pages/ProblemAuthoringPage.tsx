import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { useDraftShortcut } from '../components/authoring/useDraftShortcut';
import { ConfirmDialog, Dialog, DialogClose, useUnsavedChanges } from '../components/ui/Dialog';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { authoringApi } from '../api/authoring';
import { ResourceCrumb } from '../components/layout/ResourceCrumb';
import { UnavailablePage } from '../components/layout/UnavailablePage';
import { ApiError } from '../api/client';
import { ProblemManagement } from '../components/authoring/ProblemManagement';
import {
  CodingProblemWorkbench,
  type CodingWorkbenchTab,
} from '../components/authoring/CodingProblemWorkbench';
import { ProblemGroupWorkbench } from '../components/authoring/ProblemGroupWorkbench';
import { ObjectiveProblemWorkbench } from '../components/authoring/ObjectiveProblemWorkbench';
import { SubjectiveWorkbench } from '../components/authoring/SubjectiveWorkbench';
import { DraftImages } from '../components/authoring/DraftImages';
import { QuickAddDatasetFileForm } from '../components/authoring/QuickAddDatasetFileForm';
import { ProblemProperties } from '../components/authoring/ProblemProperties';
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
import { formatBytes } from '../utils/format';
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
  const { t } = useLocale();
  const { user } = useAuth();
  const userId = user?.id;
  const resourceOnly = user?.global_role === 'student';
  const returnPath = resourceOnly ? '/' : '/authoring/problems';
  const [unavailable, setUnavailable] = useState(false);
  const archiveInputRef = useRef<HTMLInputElement | null>(null);

  const [plugins, setPlugins] = useState<PluginListItem[]>([]);
  const selectedId = routeProblemId;
  const [detail, setDetail] = useState<ProblemAuthoringDetail | null>(null);
  const [dataset, setDataset] = useState<DatasetSummaryView | null>(null);
  const [revisions, setRevisions] = useState<ProblemRevisionAuthor[] | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // Draft form state
  const [title, setTitle] = useState('');
  const [slug, setSlug] = useState('');
  const [propertiesDirty, setPropertiesDirty] = useState(false);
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
  const [archive, setArchive] = useState<File>();
  const [uploadError, setUploadError] = useState<string | null>(null);
  const [recoveryAction, setRecoveryAction] = useState<'restore' | 'dismiss'>();
  const [showPublishConfirm, setShowPublishConfirm] = useState(false);

  const loadLists = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const result = await authoringApi.listPlugins(true);
      setPlugins(result.plugins ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [t]);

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
        const [probRes, dsRes, revRes] = await Promise.all([
          authoringApi.getProblem(id),
          authoringApi.getDatasetSummary(id).catch(() => null),
          authoringApi.listRevisions(id).catch(() => null),
        ]);
        if (request !== detailRequest.current) return;
        const p = probRes.problem;
        if (p.draft_version === undefined || (resourceOnly && (!p.is_maintainer || p.visibility_scope !== 'library'))) {
          setUnavailable(true);
          return;
        }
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
        setRevisions(revRes ? revRes.revisions ?? [] : null);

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
        if (request !== detailRequest.current) return;
        if (err instanceof ApiError && [400, 403, 404].includes(err.status)) setUnavailable(true);
        else setError(err instanceof Error ? err.message : t('common.unknownError'));
      }
    },
    [t, userId, resourceOnly],
  );

  useEffect(() => {
    if (selectedId) {
      void loadProblemDetail(selectedId);
    }
    // A language switch must not reload over local edits.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId]);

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
      slug: slug.trim() || (detail.slug ? '' : undefined),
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
    setTitle(value => value === title ? res.problem.title : value);
    setSlug(value => value === slug ? res.problem.slug ?? '' : value);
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
      setNotice(t(currentDraft.current !== draft
        ? 'authoring.subjective.newerChanges' : 'authoring.draftSaved'));

    } catch (err) {
      setError(draftError(err));
    } finally {
      setSaving(false);
    }
  }

  const editing = !!detail && detail.problem_kind !== 'group';
  const busy = saving || publishing || uploadingDataset;
  useUnsavedChanges(editing && (!!backup || busy), () => {
    if (!recoveryConflict) backupWriter.current?.(null);
  }, busy);
  useDraftShortcut(editing && !busy && !propertiesDirty, handleSaveDraft);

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
        setRevisions(prev => prev && [res.revision, ...prev]);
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


  async function selectArchive(file: File | undefined) {
    if (!file || busy || (isCodingWorkbench && (!dataset || jsonError))) return;
    setUploadError(null);
    setArchive(file);
    if (archiveInputRef.current) archiveInputRef.current.value = '';
  }

  async function handleUploadArchive(file: File) {
    if (!detail || busy) return;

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
        setNotice(t('authoring.datasetUpdated'));
      }
      setArchive(undefined);
    } catch (err) {
      setUploadError(draftError(err));
    } finally {
      setUploadingDataset(false);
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
      setNotice(t('authoring.datasetUpdated'));
      return true;
    } catch (err) {
      setUploadError(draftError(err));
      return false;
    } finally {
      setUploadingDataset(false);
    }
  }

  function restoreBackup(copy: AuthoringRecovery) {
    setTitle(copy.title);
    setSlug(copy.slug);
    setVisibility(copy.visibility);
    setStatementMd(copy.statement);
    handleFormConfigChange(copy.config);
    setRecoveryConflict(null);
    setNotice(t('authoring.recoveryRestored'));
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

  if (!selectedId || unavailable) return <UnavailablePage />;
  if (resourceOnly && !detail) {
    return error ? <UnavailablePage retry={() => void loadProblemDetail(selectedId)} />
      : <p role="status">{t('common.loading')}</p>;
  }

  const management = detail && <ProblemManagement problem={detail} revisions={revisions}
    onRevisions={next => {
      setRevisions(next);
      if (detail.latest_revision_id && !next.some(r => r.id === detail.latest_revision_id)) {
        setDetail({ ...detail, latest_revision_id: next[0]?.id ?? null, latest_revision: null });
      }
    }}
    onDiscard={deleted => {
      backupWriter.current?.(null);
      flushSync(() => setDetail(null));
      if (deleted) navigate(returnPath);
      else void loadProblemDetail(detail.id, false).then(() => setNotice(t('authoring.reverted')));
    }} />;

  if (detail?.problem_kind === 'group') {
    const latest = revisions?.find(r => r.id === detail.latest_revision_id);
    return (
      <><ResourceCrumb label={detail.slug || detail.title} />
      <ProblemGroupWorkbench
        resourceOnly={resourceOnly}
        detail={detail}
        plugins={plugins}
        onReload={() => loadProblemDetail(detail.id, false)}
        history={{
          button: management,
          drawer: <><PersistentError message={error} />{notice && <Toast message={notice} />}</>,
          revisionNo: latest?.revision_no,
          archived: Boolean(latest?.archived_at),
        }}
      /></>
    );
  }

  return (
    <div className={isSubjectiveWorkbench ? 'subjective-page' : undefined} style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>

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
            to={returnPath}
            className="btn btn-sm"
            style={{ textDecoration: 'none', display: 'inline-flex', alignItems: 'center', gap: '4px' }}
          >
            &larr; {t(resourceOnly ? 'home.title' : 'authoring.backToList')}
          </Link>
          <h1 style={{ margin: 0, fontSize: '18px', fontWeight: 700 }}>
            {detail?.slug ? `${detail.slug} - ` : ''}{(isSubjectiveWorkbench ? title : detail?.title) || t('authoring.title')}
          </h1>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          {detail && (
            <>
              {propertiesDirty && <small role="status" className="subjective-warning">{t('authoring.propertiesPending')}</small>}
              {management}
              <button
                type="button"
                className="btn btn-sm"
                title="Ctrl / ⌘ + S" aria-keyshortcuts="Control+S Meta+S"
                onClick={() => void handleSaveDraft()}
                disabled={busy || propertiesDirty || Boolean(jsonError) || isCodingWorkbench && !dataset}
              >
                {saving ? t('authoring.savingDraft') : t('authoring.saveDraft')}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                data-testid="publish-revision-btn"
                onClick={() => void handlePublish()}
                disabled={blocked || missingObjectiveStem || busy || propertiesDirty || Boolean(jsonError) || isCodingWorkbench && !dataset}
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
      <PersistentError message={error} />
      {caseSources ? <div className="alert alert-warn" role="status">
        {t('authoring.coding.pendingReorder')}{' '}
        <button type="button" className="btn btn-xs" disabled={saving || publishing || uploadingDataset || Boolean(jsonError)}
          onClick={cancelCaseReorder}>{t('authoring.coding.cancelReorder')}</button>
      </div> : notice && <Toast message={notice} />}
      {recoveryUnavailable && <div className="alert alert-warn" role="alert">{t('authoring.recoveryUnavailable')}</div>}
      {recoveryConflict && <div className="alert alert-warn" role="alert">
        {t('authoring.recoveryConflict')}{' '}
        <button type="button" className="btn btn-xs" onClick={() => downloadAuthoringRecovery(recoveryConflict)}>
          {t('authoring.recoveryDownload')}
        </button>{' '}
        {isSubjectiveWorkbench && <button type="button" className="btn btn-xs" disabled={busy}
          onClick={() => backup ? setRecoveryAction('restore') : restoreBackup(recoveryConflict)}>
          {t('authoring.subjective.restoreBackup')}
        </button>}
        <button type="button" className="btn btn-xs" disabled={busy} onClick={() => setRecoveryAction('dismiss')}>
          {t('authoring.recoveryDismiss')}
        </button>
        {recoveryAction && <ConfirmDialog open title={t('authoring.properties')}
          description={t(recoveryAction === 'restore' ? 'authoring.subjective.replaceEdits' : 'authoring.discardRecovery')}
          confirmLabel={t(recoveryAction === 'restore' ? 'authoring.subjective.restoreBackup' : 'authoring.recoveryDismiss')}
          onClose={() => setRecoveryAction(undefined)} onConfirm={() => {
            if (recoveryAction === 'restore') restoreBackup(recoveryConflict);
            else setRecoveryConflict(null);
            setRecoveryAction(undefined);
          }} />}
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

      <Dialog open={showPublishConfirm} title={t('authoring.publishConfirmTitle')}
        busy={saving || publishing} onClose={() => setShowPublishConfirm(false)}>
        <strong>{title || detail?.title || t('authoring.newProblem')}</strong>
        <p>{t('authoring.publishConfirmMessage')}</p>
        {isSubjectiveWorkbench && <SubjectivePublishSummary config={configObj} visibility={visibility} issues={issues} platform={platform} />}
        <div className="ui-actions">
          <DialogClose type="button" className="btn" disabled={saving || publishing}>{t('common.cancel')}</DialogClose>
          <button type="button" className="btn btn-primary" disabled={saving || publishing}
            onClick={() => void handleConfirmPublish()}>
            {saving || publishing ? t('authoring.publishing') : t('authoring.publishConfirmBtn')}
          </button>
        </div>
      </Dialog>
      {archive && <ConfirmDialog open title={archive.name} busy={uploadingDataset} error={uploadError}
        description={t(isCodingWorkbench ? 'authoring.coding.replaceConfirm' : 'authoring.replaceDataset')}
        confirmLabel={t('authoring.importArchive')} onClose={() => setArchive(undefined)}
        onConfirm={() => void handleUploadArchive(archive)} />}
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
            onPropertiesDirtyChange: setPropertiesDirty,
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
            onUploadArchive: selectArchive,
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
          onPropertiesDirtyChange={setPropertiesDirty}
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
            <ProblemProperties slug={slug} visibility={visibility} onDirtyChange={setPropertiesDirty}
              onSlugChange={setSlug} onVisibilityChange={setVisibility} />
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
                  error={uploadError}
                  exists={path => !!dataset?.files.some(file => file.path === path)}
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
                onChange={(e) => void selectArchive(e.target.files?.[0])}
              />
              <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busy}
                  onClick={() => archiveInputRef.current?.click()}
                >
                  {t('authoring.datasetUploadArchive')}
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busy || !dataset}
                  onClick={() => { setUploadError(null); setShowQuickFile(true); }}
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
              <div className="problem-title-row">
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('authoring.fieldTitle')}
                  </div>
                  <input className="input" value={title} onChange={(e) => setTitle(e.target.value)} />
                </label>
                <ProblemProperties slug={slug} visibility={visibility} onDirtyChange={setPropertiesDirty}
                  onSlugChange={setSlug} onVisibilityChange={setVisibility}>
                  {() => <div>{t('authoring.fieldPlugin')} <span className="badge mono">{pluginKey}</span></div>}
                </ProblemProperties>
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
