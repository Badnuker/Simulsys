import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useDraftShortcut } from './useDraftShortcut';
import { flushSync } from 'react-dom';
import { ConfirmDialog, Dialog, DialogClose, useUnsavedChanges } from '../ui/Dialog';
import { PersistentError, Toast } from '../ui/Feedback';
import { Link, useNavigate } from 'react-router-dom';
import { authoringApi } from '../../api/authoring';
import { ApiError } from '../../api/client';
import { problemsApi } from '../../api/problems';
import { useLocale } from '../../contexts/LocaleContext';
import type {
  PluginListItem,
  ProblemAuthoringDetail,
  ProblemSummary,
} from '../../types/api';
import { getQuestionTypeFromPluginId } from '../../utils/codingAuthoring';
import {
  parsedObjectiveItemToDraftConfig,
  type ParsedObjectiveItem,
} from '../../utils/objectiveBatchParser';
import { deriveDefaultTitleFromMarkdown } from '../../utils/objectiveAuthoring';
import { SafeMarkdown } from '../widgets/SafeMarkdown';
import { GroupLibraryPickerDrawer } from './GroupLibraryPickerDrawer';
import { ProblemProperties } from './ProblemProperties';
import { GroupPublishDialog } from './GroupPublishDialog';
import { allowsFiles, useFileLimits } from '../../utils/answerFiles';
import { isSubjectivePlugin } from '../../utils/pluginPresentation';
import { subjectiveIssues, type SubjectiveIssue } from '../../utils/subjectivePublish';
import { GroupTryView, QuickGroupPreview, type TrySession } from './GroupPreview';
import { InlineGroupMemberEditor, type InlineMemberDraft } from './InlineGroupMemberEditor';
import { SmartBatchImportModal } from './SmartBatchImportModal';
import { useGroupPreview, type EditableMember, type PreviewMode } from './useGroupPreview';

export interface ProblemGroupWorkbenchProps {
  resourceOnly?: boolean;
  detail: ProblemAuthoringDetail;
  plugins: PluginListItem[];
  onReload: () => Promise<void>;
  history?: { button: ReactNode; drawer: ReactNode; revisionNo?: number; archived: boolean };
}

interface InlineEdits {
  expanded: string | null;
  drafts: Map<string, InlineMemberDraft>;
}

function withoutInlineDraft({ expanded, drafts }: InlineEdits, id: string): InlineEdits {
  if (drafts.has(id)) {
    drafts = new Map(drafts);
    drafts.delete(id);
  }
  return { expanded: expanded === id ? null : expanded, drafts };
}

function inlineTitle(draft: InlineMemberDraft, member: EditableMember) {
  if (isSubjectivePlugin(member.source_plugin_id)) return draft.title.trim();
  return draft.title.trim() || deriveDefaultTitleFromMarkdown(draft.statementMd) || member.source_title;
}

function roundPoints(val: number): number {
  return Math.round(val * 100) / 100;
}

export function ProblemGroupWorkbench(props: ProblemGroupWorkbenchProps) {
  // The trial and its authorized revision cache belong to one editing session.
  return <GroupEditor key={props.detail.id} {...props} />;
}

function GroupEditor({
  resourceOnly,
  detail,
  plugins,
  onReload,
  history,
}: ProblemGroupWorkbenchProps) {
  const { t } = useLocale();
  const navigate = useNavigate();

  const [title, setTitle] = useState(detail.title || '');
  const [slug, setSlug] = useState(detail.slug ?? '');
  const [visibility, setVisibility] = useState<'public' | 'private'>(detail.visibility || 'private');
  const [statementMd, setStatementMd] = useState(detail.statement_md || '');
  const [materialExpanded, setMaterialExpanded] = useState(Boolean(detail.statement_md));
  const [members, setMembers] = useState<EditableMember[]>([]);
  const [dirty, setDirty] = useState(false);
  const [propertiesDirty, setPropertiesDirty] = useState(false);
  const savedVersion = useRef(detail.draft_version ?? 1);

  const [saving, setSaving] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [discardMember, setDiscardMember] = useState<{ member: EditableMember; remove: boolean }>();
  const discardFocus = useRef<HTMLElement>(null);
  const pickerTrigger = useRef<HTMLButtonElement>(null);
  const [locate, setLocate] = useState<{ id: string; issue?: SubjectiveIssue }>();
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // Drag state
  const [dragIndex, setDragIndex] = useState<number | null>(null);

  // Batch scoring controls
  const [batchPluginId, setBatchPluginId] = useState('');
  const [batchPluginPoints, setBatchPluginPoints] = useState('5');
  const [batchTargetTotal, setBatchTargetTotal] = useState('100');

  // Library picker drawer
  const [pickerOpen, setPickerOpen] = useState(false);
  const [libraryProblems, setLibraryProblems] = useState<ProblemSummary[]>([]);

  // Quick-create & attach modal
  const [quickCreateOpen, setQuickCreateOpen] = useState(false);
  const [quickCreateTitle, setQuickCreateTitle] = useState('');
  const [quickCreatePluginKey, setQuickCreatePluginKey] = useState('');
  const [quickCreating, setQuickCreating] = useState(false);

  // Inline authoring, promote, sync, and smart batch import states
  const [{ expanded: expandedInlineMemberId, drafts: inlineDrafts }, setInlineEdits] = useState<InlineEdits>(
    () => ({ expanded: null, drafts: new Map() }),
  );
  const [savingMembers, setSavingMembers] = useState(() => new Set<string>());
  const [expandedDiffMemberId, setExpandedDiffMemberId] = useState<string | null>(null);
  const [inlineCreatingPlugin, setInlineCreatingPlugin] = useState<string | null>(null);
  const [promotingMemberId, setPromotingMemberId] = useState<string | null>(null);
  const [syncingTarget, setSyncingTarget] = useState<string | null>(null);
  const [batchImportOpen, setBatchImportOpen] = useState(false);
  const [batchImporting, setBatchImporting] = useState(false);

  const inlineSaveBlocked = saving || publishing || inlineCreatingPlugin !== null || promotingMemberId !== null ||
    syncingTarget !== null || batchImporting;
  const saveBusy = inlineSaveBlocked || savingMembers.size > 0;
  const saveBlocked = saveBusy || propertiesDirty;
  const [mode, setMode] = useState<PreviewMode>('edit');
  const [trial, setTrial] = useState<TrySession>(() => ({ responses: new Map(), trials: new Map(), flagged: [] }));
  const editingScroll = useRef<number | null>(null);
  const [trialTarget, setTrialTarget] = useState<string>();
  function openTrial(id?: string) {
    editingScroll.current = window.scrollY;
    setTrialTarget(id);
    setMode('solve');
  }
  const editing = mode === 'edit';

  useLayoutEffect(() => {
    if (editingScroll.current === null) return;
    const top = editing ? editingScroll.current : 0;
    if (window.scrollY !== top) window.scrollTo({ top });
    if (editing) editingScroll.current = null;
  }, [editing]);

  useEffect(() => {
    savedVersion.current = detail.draft_version ?? 1;
    setTitle(detail.title || '');
    setSlug(detail.slug ?? '');
    setVisibility(detail.visibility || 'private');
    setStatementMd(detail.statement_md || '');
    setMembers(
      (detail.group_members ?? []).map((m, i) => ({
        ...m,
        localKey: m.member_id || `m_${i}_${m.source_problem_id}`,
      })),
    );
    setDirty(false);
  }, [detail.id, detail.draft_version, detail.title, detail.slug, detail.visibility, detail.statement_md, detail.group_members]);

  useEffect(() => {
    if (!quickCreatePluginKey && plugins.length > 0) {
      setQuickCreatePluginKey(`${plugins[0].plugin_id}@${plugins[0].version}`);
    }
  }, [plugins, quickCreatePluginKey]);

  const totalPoints = useMemo(
    () => roundPoints(members.reduce((sum, m) => sum + (Number.isFinite(m.points) ? m.points : 0), 0)),
    [members],
  );

  const breakdown = useMemo(() => {
    const map = new Map<string, { pluginId: string; count: number; points: number }>();
    for (const m of members) {
      const cur = map.get(m.source_plugin_id) ?? {
        pluginId: m.source_plugin_id,
        count: 0,
        points: 0,
      };
      cur.count += 1;
      cur.points = roundPoints(cur.points + (Number.isFinite(m.points) ? m.points : 0));
      map.set(m.source_plugin_id, cur);
    }
    return Array.from(map.values()).sort((a, b) => b.points - a.points);
  }, [members]);

  useEffect(() => {
    if (!batchPluginId && breakdown.length > 0) {
      setBatchPluginId(breakdown[0].pluginId);
    }
  }, [batchPluginId, breakdown]);

  const inlineCapablePlugins = useMemo(
    () => plugins.filter((pl) => pl.enabled && pl.supports_inline_group_authoring === true),
    [plugins],
  );

  const objectiveInlinePlugin = useMemo(
    () =>
      inlineCapablePlugins.find(
        (pl) => getQuestionTypeFromPluginId(pl.plugin_id) === 'objective',
      ) ?? null,
    [inlineCapablePlugins],
  );

  const outdatedMembers = useMemo(
    () => members.filter((m) => m.has_upstream_update),
    [members],
  );

  const previewMembers = useMemo(() => {
    if (!inlineDrafts.size) return members;
    return members.map((m) => {
      const draft = inlineDrafts.get(m.localKey);
      if (!draft) return m;
      return {
        ...m,
        source_title: inlineTitle(draft, m),
        source_statement_md: draft.statementMd,
        source_draft_config: draft.config,
        needs_inline_publish: true,
      };
    });
  }, [members, inlineDrafts]);
  const preview = useGroupPreview(detail.id, previewMembers, plugins, mode);
  const files = preview.questions.some(q => isSubjectivePlugin(q.plugin_id) && allowsFiles(q.public_problem_config ?? {}));
  const platform = useFileLimits(files || (!editing && preview.questions.some(q => isSubjectivePlugin(q.plugin_id))));
  const issues = useMemo(() => {
    const checks = new Map<string, SubjectiveIssue[]>();
    for (const member of previewMembers) {
      if (member.source_visibility_scope !== 'group_private' || !isSubjectivePlugin(member.source_plugin_id)) continue;
      checks.set(member.localKey, subjectiveIssues(member.source_draft_config ?? {}, member.source_title,
        member.source_statement_md ?? '', visibility, platform));
    }
    return checks;
  }, [previewMembers, visibility, platform]);

  function locateMember(member: EditableMember, issue?: SubjectiveIssue) {
    setConfirming(false);
    if (member.source_visibility_scope === 'group_private') {
      setInlineEdits(prev => ({ ...prev, expanded: member.member_id }));
      setLocate({ id: member.localKey, issue });
    } else {
      const row = document.getElementById(`group-member-${member.localKey}`);
      row?.scrollIntoView?.({ block: 'center' });
      requestAnimationFrame(() => row?.querySelector('input')?.focus());
    }
  }

  function clearInlineDraft(id: string) {
    setInlineEdits((prev) => withoutInlineDraft(prev, id));
    setError(null);
  }

  function draftError(err: unknown) {
    if (err instanceof ApiError && err.code === 'DRAFT_VERSION_CONFLICT') return t('authoring.versionConflict');
    return err instanceof Error ? err.message : t('common.unknownError');
  }

  async function saveInlineMember(member: EditableMember, submitted: InlineMemberDraft) {
    const id = member.localKey;
    if (inlineSaveBlocked || savingMembers.has(id)) return;
    setSavingMembers(prev => new Set(prev).add(id));
    setError(null);
    try {
      const { problem } = await authoringApi.updateDraft(member.source_problem_id, {
        title: inlineTitle(submitted, member),
        statement_md: submitted.statementMd,
        draft_config: submitted.config,
        expected_draft_version: submitted.version,
      });
      // A child PATCH doesn't advance the group version. Keep local order, points and material.
      setMembers((prev) => prev.map((item) => item.localKey === id ? {
        ...item,
        source_title: problem.title,
        source_statement_md: problem.statement_md,
        source_draft_config: problem.draft_config,
        source_draft_version: problem.draft_version,
        needs_inline_publish: true,
      } : item));
      setInlineEdits((prev) => {
        const latest = prev.drafts.get(id);
        // Each edit replaces the draft. Only close the exact snapshot we submitted.
        if (!latest || latest === submitted) return withoutInlineDraft(prev, id);
        const drafts = new Map(prev.drafts).set(id, { ...latest, version: problem.draft_version });
        return { ...prev, drafts };
      });
    } catch (err) {
      setError(`${submitted.title || member.source_title}: ${draftError(err)}`);
    } finally {
      setSavingMembers(prev => {
        const remaining = new Set(prev);
        remaining.delete(id);
        return remaining;
      });
    }
  }

  function checkInlineChanges() {
    const index = members.findIndex((m) => inlineDrafts.has(m.localKey));
    if (index === -1) return true;
    setError(t('groupTry.saveInlineFirst', { number: index + 1 }));
    locateMember(members[index]);
    return false;
  }

  useUnsavedChanges(dirty || inlineDrafts.size > 0 || saveBusy, undefined, saveBusy);
  useDraftShortcut(editing && !saveBlocked && !confirming && !pickerOpen && !quickCreateOpen && !batchImportOpen, saveGroup);

  function formatPluginLabel(pluginId: string): string {
    const qType = getQuestionTypeFromPluginId(pluginId);
    if (qType === 'oi_coding') return t('authoring.typeOiCoding');
    if (qType === 'objective') return t('authoring.typeObjective');
    if (qType === 'subjective') return t('authoring.typeSubjective');
    const found = plugins.find((pl) => pl.plugin_id === pluginId);
    return found?.manifest?.display_name || pluginId;
  }

  async function openPicker() {
    setError(null);
    try {
      const res = await problemsApi.list();
      setLibraryProblems(res.problems ?? []);
      setPickerOpen(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  function handleAddFromPicker(selected: ProblemSummary[], defaultPoints: number) {
    const appended = selected.map((p, idx): EditableMember => {
      const pinned = p.latest_revision?.id === p.latest_revision_id ? p.latest_revision : null;
      return {
        // The API accepts caller-assigned member IDs. Keep this position's ID
        // through reorder and save, even for two copies of the same problem.
        localKey: `m_${crypto.getRandomValues(new Uint32Array(4)).join('_')}`,
        member_id: '',
        ordinal: members.length + idx + 1,
        points: defaultPoints,
        source_problem_id: p.id,
        source_slug: p.slug ?? null,
        source_title: p.title,
        pinned_revision_title: pinned?.title,
        source_statement_md: pinned?.statement_md,
        source_public_config: pinned?.public_problem_config,
        source_visibility: p.visibility,
        source_visibility_scope: p.visibility_scope ?? 'library',
        source_plugin_id: p.plugin_id,
        source_plugin_version: p.plugin_version,
        pinned_source_revision_id: p.latest_revision_id ?? null,
        pinned_revision_no: pinned?.revision_no ?? 1,
        latest_source_revision_id: p.latest_revision_id ?? null,
        latest_revision_no: pinned?.revision_no ?? null,
        has_upstream_update: false,
      };
    });
    setMembers((prev) => [...prev, ...appended]);
    setDirty(true);
  }

  function moveMember(fromIdx: number, toIdx: number) {
    if (toIdx < 0 || toIdx >= members.length || fromIdx === toIdx) return;
    setMembers((prev) => {
      const next = [...prev];
      const [moved] = next.splice(fromIdx, 1);
      next.splice(toIdx, 0, moved);
      return next.map((m, i) => ({ ...m, ordinal: i + 1 }));
    });
    setDirty(true);
  }

  function updateMemberPoints(index: number, raw: string) {
    const val = Number(raw);
    setMembers((prev) =>
      prev.map((m, i) => (i === index ? { ...m, points: Number.isFinite(val) ? val : 0 } : m)),
    );
    setDirty(true);
  }

  function removeMember(index: number) {
    clearInlineDraft(members[index].localKey);
    setMembers((prev) => prev.filter((_, i) => i !== index).map((m, i) => ({ ...m, ordinal: i + 1 })));
    setDirty(true);
  }

  function applyBatchByType() {
    const pts = Number(batchPluginPoints);
    if (!batchPluginId || !Number.isFinite(pts) || pts <= 0) return;
    setMembers((prev) =>
      prev.map((m) => (m.source_plugin_id === batchPluginId ? { ...m, points: roundPoints(pts) } : m)),
    );
    setDirty(true);
  }

  function applyEvenDistribution() {
    const target = Number(batchTargetTotal);
    if (members.length === 0 || !Number.isFinite(target) || target <= 0) return;
    const base = Math.floor((target / members.length) * 100) / 100;
    const sumWithoutLast = roundPoints(base * (members.length - 1));
    const lastPts = roundPoints(target - sumWithoutLast);
    setMembers((prev) =>
      prev.map((m, i) => ({
        ...m,
        points: i === prev.length - 1 ? Math.max(0.01, lastPts) : Math.max(0.01, base),
      })),
    );
    setDirty(true);
  }

  async function saveGroup(): Promise<number | null> {
    if (!checkInlineChanges()) return null;
    setSaving(true);
    setError(null);
    setNotice(null);
    try {
      let draftVersion = savedVersion.current;
      const metaRes = await authoringApi.updateDraft(detail.id, {
        title: title.trim() || detail.title,
        slug: slug.trim() || (detail.slug ? '' : undefined),
        statement_md: statementMd,
        visibility,
        expected_draft_version: draftVersion,
      });
      draftVersion = metaRes.problem.draft_version ?? draftVersion + 1;
      // The metadata PATCH commits independently of the member replacement.
      savedVersion.current = draftVersion;

      const memRes = await authoringApi.replaceGroupMembers(detail.id, {
        expected_draft_version: draftVersion,
        members: members.map((m) => ({
          member_id: m.localKey,
          source_problem_id: m.source_problem_id,
          pinned_source_revision_id: m.pinned_source_revision_id ?? undefined,
          points: m.points,
        })),
      });
      const finalVersion = memRes.problem.draft_version ?? draftVersion + 1;
      savedVersion.current = finalVersion;
      await onReload();
      setDirty(false);
      setNotice(t('problemGroup.membersSaved'));
      return finalVersion;
    } catch (err) {
      setError(draftError(err));
      return null;
    } finally {
      setSaving(false);
    }
  }

  function reviewPublish() {
    if (!checkInlineChanges()) return;
    if (members.length === 0) {
      setError(t('problemGroup.publishEmptyError'));
      return;
    }
    for (const [index, member] of members.entries()) {
      const issue = issues.get(member.localKey)?.find(item => !item.warning);
      if (issue) {
        setError(`#${index + 1} ${member.source_title}: ${t(issue.message)}`);
        locateMember(member, issue);
        return;
      }
    }
    const missing = preview.questions.find(q => isSubjectivePlugin(q.plugin_id) && !q.public_problem_config);
    if (missing) {
      setError(`${missing.title}: ${preview.issues[missing.member_id]}`);
      return;
    }
    if (files && !platform) {
      setError(t(platform === null ? 'answerFiles.unavailable' : 'common.loading'));
      return;
    }
    setError(null);
    setConfirming(true);
  }

  async function handlePublish() {
    setPublishing(true);
    setError(null);
    setNotice(null);
    try {
      let draftVersion = detail.draft_version ?? 1;
      if (dirty) {
        const savedVer = await saveGroup();
        if (savedVer === null) return;
        draftVersion = savedVer;
      }
      const reviewed = Object.fromEntries(members.filter(m => m.source_visibility_scope === 'group_private')
        .map(m => [m.localKey, m.source_draft_version!]));
      const res = await authoringApi.publishRevision(detail.id, draftVersion, reviewed);
      setInlineEdits({ expanded: null, drafts: new Map() });
      setNotice(t('problemGroup.publishedNotice', { rev: String(res.revision.revision_no) }));
      await onReload();
    } catch (err) {
      setError(draftError(err));
    } finally {
      setPublishing(false);
      setConfirming(false);
    }
  }


  async function handleQuickCreateAndAttach() {
    if (quickCreating || !quickCreatePluginKey) return;
    const [pluginId, pluginVersion] = quickCreatePluginKey.split('@');
    if (!pluginId || !pluginVersion || !checkInlineChanges()) return;
    setQuickCreating(true);
    setError(null);
    try {
      if (await ensureGroupSavedDraftVersion() === null) return;
      const res = await authoringApi.createProblem({
        title: quickCreateTitle.trim() || undefined,
        plugin_id: pluginId,
        plugin_version: pluginVersion,
        visibility: 'private',
      });
      flushSync(() => { setQuickCreating(false); setQuickCreateOpen(false); });
      navigate(`/authoring/problems/${res.problem.id}?attachToGroup=${encodeURIComponent(detail.id)}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setQuickCreating(false);
    }
  }

  async function ensureGroupSavedDraftVersion(): Promise<number | null> {
    if (!dirty) {
      return detail.draft_version ?? 1;
    }
    return saveGroup();
  }

  async function handleCreateInlineMember(plugin: PluginListItem) {
    if (inlineCreatingPlugin) return;
    setInlineCreatingPlugin(plugin.plugin_id);
    setError(null);
    setNotice(null);
    try {
      const draftVersion = await ensureGroupSavedDraftVersion();
      if (draftVersion === null) return;
      const res = await authoringApi.createInlineGroupMembers(detail.id, {
        expected_draft_version: draftVersion,
        items: [
          {
            title: isSubjectivePlugin(plugin.plugin_id) ? '' : t('problemGroup.inlineDefaultTitle', {
              type: formatPluginLabel(plugin.plugin_id),
            }),
            statement_md: '',
            plugin_id: plugin.plugin_id,
            plugin_version: plugin.version,
            points: 5,
          },
        ],
      });
      const createdId = res.created_member_ids[0] ?? null;
      await onReload();
      if (createdId) {
        setInlineEdits((prev) => ({ ...prev, expanded: createdId }));
      }
      setNotice(t('problemGroup.inlineCreatedNotice'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setInlineCreatingPlugin(null);
    }
  }

  async function handlePromoteMember(member: EditableMember) {
    if (promotingMemberId || !member.member_id || !checkInlineChanges()) return;
    setPromotingMemberId(member.member_id);
    setError(null);
    setNotice(null);
    try {
      const draftVersion = await ensureGroupSavedDraftVersion();
      if (draftVersion === null) return;
      const res = await authoringApi.promoteGroupMember(detail.id, member.member_id, {
        expected_draft_version: draftVersion,
        visibility: 'private',
      });
      setInlineEdits((prev) => prev.expanded === member.member_id ? { ...prev, expanded: null } : prev);
      setNotice(
        t('problemGroup.promotedNotice', {
          code: res.promoted_problem.slug || res.promoted_problem.title,
        }),
      );
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setPromotingMemberId(null);
    }
  }

  async function handleSyncMembers(memberIds?: string[]) {
    if (syncingTarget) return;
    const key = memberIds && memberIds.length === 1 ? memberIds[0] : 'all';
    setSyncingTarget(key);
    setError(null);
    setNotice(null);
    try {
      const draftVersion = await ensureGroupSavedDraftVersion();
      if (draftVersion === null) return;
      const res = await authoringApi.syncGroupMembers(detail.id, {
        expected_draft_version: draftVersion,
        member_ids: memberIds,
      });
      setNotice(t('problemGroup.syncedNotice', { count: String(res.synced_count) }));
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSyncingTarget(null);
    }
  }

  async function handleBatchImport(items: ParsedObjectiveItem[], mode: 'inline' | 'bank') {
    if (!objectiveInlinePlugin || items.length === 0) return;
    setBatchImporting(true);
    setError(null);
    setNotice(null);
    let committed = false;
    try {
      let draftVersion = await ensureGroupSavedDraftVersion();
      if (draftVersion === null) return;
      const created = await authoringApi.createInlineGroupMembers(detail.id, {
        expected_draft_version: draftVersion,
        items: items.map((item) => ({
          title: item.title,
          statement_md: item.statement_md,
          plugin_id: objectiveInlinePlugin.plugin_id,
          plugin_version: objectiveInlinePlugin.version,
          draft_config: parsedObjectiveItemToDraftConfig(item),
          points: item.points,
        })),
      });
      committed = true;
      draftVersion = created.problem.draft_version ?? draftVersion + 1;
      try {
        if (mode === 'bank') {
          for (const memberId of created.created_member_ids) {
            const promoted = await authoringApi.promoteGroupMember(detail.id, memberId, {
              expected_draft_version: draftVersion,
              visibility: 'private',
            });
            draftVersion = promoted.problem.draft_version ?? draftVersion + 1;
          }
        }
      } catch (err) {
        await onReload();
        setError(t('problemGroup.promotionFailed') + ' ' + draftError(err));
        return;
      }
      await onReload();
      setNotice(
        t('problemGroup.batchImportedNotice', {
          count: String(created.created_member_ids.length),
        }),
      );
    } catch (err) {
      setError(draftError(err));
    } finally {
      // Keep uncommitted input for retry, but never offer to create committed members twice.
      if (committed) setBatchImportOpen(false);
      setBatchImporting(false);
    }
  }

  if (!editing) {
    return (
      <div data-testid="problem-group-workbench">
        <GroupTryView
          title={title.trim() || detail.title}
          statementMd={statementMd}
          preview={preview}
          platform={platform}
          grading={mode === 'grade'}
          onGrade={(grade) => setMode(grade ? 'grade' : 'solve')}
          session={trial}
          setSession={setTrial}
          initialMember={trialTarget}
          onClose={() => setMode('edit')}
        />
      </div>
    );
  }

  const revNo = history?.revisionNo ?? detail.latest_revision?.revision_no;

  return (
    <div data-testid="problem-group-workbench">
      {discardMember && <ConfirmDialog open title={discardMember.member.source_title || t('authoring.subjective.untitled')}
        description={t(discardMember.remove ? 'problemGroup.removeRisk' : 'account.discardTitle')}
        confirmLabel={t(discardMember.remove ? 'problemGroup.removeMember' : 'account.discard')}
        returnFocus={discardFocus} onClose={() => { discardFocus.current = null; setDiscardMember(undefined); }}
        onConfirm={() => {
          const index = members.indexOf(discardMember.member);
          const target = discardMember.remove ? members[index + 1] ?? members[index - 1] : discardMember.member;
          discardFocus.current = target
            ? document.getElementById(`group-member-${target.localKey}`)?.querySelector('input') ?? null
            : pickerTrigger.current;
          if (discardMember.remove) removeMember(index);
          else clearInlineDraft(discardMember.member.localKey);
          setDiscardMember(undefined);
        }} />}
      {confirming && <GroupPublishDialog members={members} visibility={visibility} issues={issues}
        platform={platform} preview={preview} busy={publishing} onCancel={() => setConfirming(false)}
        onLocate={locateMember} onPublish={() => void handlePublish()} />}
      <div inert={confirming || inlineSaveBlocked} style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      {/* Zone 1: Top Summary & Action Header Bar */}
      <header
        className="card card-pad"
        style={{
          display: 'flex',
          flexDirection: 'column',
          gap: '12px',
        }}
      >
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '12px', flexWrap: 'wrap' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap', flex: 1 }}>
            <Link to={resourceOnly ? '/' : '/authoring/problems'} className="btn btn-xs">
              {t(resourceOnly ? 'home.title' : 'problemGroup.backToLibrary')}
            </Link>
            <span className="badge badge-accent">{t('problemGroup.typeBadge')}</span>
            {detail.slug && <span className="badge mono">{detail.slug}</span>}
            {revNo ? (
              <span className={`badge ${history?.archived ? 'badge-warn' : 'badge-ok'}`} data-testid="group-publish-status">
                {t(history?.archived ? 'authoring.statusArchived' : 'authoring.statusPublished', { rev: String(revNo) })}
              </span>
            ) : (
              <span className="badge badge-warn" data-testid="group-publish-status">
                {t('authoring.statusDraft')}
              </span>
            )}
            <span className="badge" data-testid="group-header-member-count">
              {t('problemGroup.memberCountSummary', { count: String(members.length) })}
            </span>
            <span className="badge badge-accent" data-testid="group-header-total-points">
              {t('problemGroup.totalPointsLabel', { points: String(totalPoints) })}
            </span>
            {(propertiesDirty || dirty || inlineDrafts.size > 0) && (
              <span role="status" style={{ fontSize: '12px', color: 'var(--warn)' }}>
                {t(propertiesDirty ? 'authoring.propertiesPending' : 'problemGroup.unsavedHint')}
              </span>
            )}
          </div>

          <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
            {history?.button}
            <button
              type="button"
              className="btn btn-sm"
              data-testid="group-try-open"
              disabled={!members.length || saving || publishing || propertiesDirty}
              onClick={() => openTrial()}
            >
              {t('groupTry.open')}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={saveBlocked}
              onClick={() => void saveGroup()}
              title="Ctrl / ⌘ + S" aria-keyshortcuts="Control+S Meta+S"
              data-testid="group-save-btn"
            >
              {saving ? t('common.loading') : t('problemGroup.saveMembers')}
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={saveBlocked}
              onClick={reviewPublish}
              data-testid="group-publish-btn"
            >
              {publishing ? t('common.loading') : t('authoring.publish')}
            </button>

          </div>
        </div>
        {history?.drawer}

        <div className="problem-title-row">
          <input
            type="text"
            className="input"
            style={{ fontWeight: 600 }}
            value={title}
            onChange={(e) => {
              setTitle(e.target.value);
              setDirty(true);
            }}
            data-testid="group-title-input"
            aria-label={t('problemGroup.groupTitle')}
          />
          <ProblemProperties slug={slug} visibility={visibility} onDirtyChange={setPropertiesDirty}
            onSlugChange={next => { if (slug !== next) { setSlug(next); setDirty(true); } }}
            onVisibilityChange={next => { if (visibility !== next) { setVisibility(next); setDirty(true); } }} />
        </div>
      </header>

      {error && !batchImportOpen && !quickCreateOpen && <div data-testid="group-error-alert"><PersistentError message={error} /></div>}
      {notice && <Toast message={notice} />}

      {outdatedMembers.length > 0 && (
        <div
          className="alert alert-warn"
          data-testid="group-upstream-update-banner"
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            gap: '12px',
            flexWrap: 'wrap',
          }}
        >
          <span>
            {t('problemGroup.upstreamBannerText', { count: String(outdatedMembers.length) })}
          </span>
          <button
            type="button"
            className="btn btn-primary btn-xs"
            disabled={syncingTarget !== null || saveBlocked}
            onClick={() => void handleSyncMembers()}
            data-testid="group-sync-all-btn"
          >
            {syncingTarget === 'all' ? t('common.loading') : t('problemGroup.syncAllBtn')}
          </button>
        </div>
      )}

      {/* Zones 2 & 3: Main Stream + Right Outline/Breakdown Sidebar */}
      <div className="group-authoring-columns">
        {/* Zone 2: Main Authoring Stream */}
        <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
          {/* Collapsible Shared Material */}
          <section className="card card-pad">
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px' }}>
              <h2 style={{ margin: 0, fontSize: '15px', fontWeight: 700 }}>
                {t('problemGroup.sharedMaterialTitle')}
              </h2>
              <button
                type="button"
                className="btn btn-xs"
                onClick={() => setMaterialExpanded((v) => !v)}
                data-testid="toggle-shared-material-btn"
              >
                {materialExpanded ? t('problemGroup.collapseMaterial') : t('problemGroup.expandMaterial')}
              </button>
            </div>
            {materialExpanded && (
              <div style={{ marginTop: '12px', display: 'flex', flexDirection: 'column', gap: '10px' }}>
                <textarea
                  className="input mono"
                  rows={5}
                  placeholder={t('problemGroup.sharedMaterialPlaceholder')}
                  value={statementMd}
                  onChange={(e) => {
                    setStatementMd(e.target.value);
                    setDirty(true);
                  }}
                  data-testid="group-shared-material-input"
                />
                {statementMd.trim() && (
                  <div
                    style={{
                      padding: '10px 12px',
                      borderRadius: '8px',
                      border: '1px solid var(--border)',
                      background: 'var(--bg-muted, rgba(0,0,0,0.02))',
                    }}
                  >
                    <SafeMarkdown content={statementMd} />
                  </div>
                )}
              </div>
            )}
          </section>

          {/* Member Actions + Batch Scoring */}
          <section className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '10px', flexWrap: 'wrap' }}>
              <h2 style={{ margin: 0, fontSize: '15px', fontWeight: 700 }}>
                {t('problemGroup.membersHeading')} ({members.length})
              </h2>
              <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  ref={pickerTrigger}
                  onClick={() => void openPicker()}
                  data-testid="open-library-picker-btn"
                >
                  + {t('problemGroup.pickFromLibrary')}
                </button>
                {!resourceOnly && inlineCapablePlugins.map((pl) => (
                  <button
                    key={`${pl.plugin_id}@${pl.version}`}
                    type="button"
                    className="btn btn-sm"
                    disabled={inlineCreatingPlugin !== null || saveBlocked}
                    onClick={() => void handleCreateInlineMember(pl)}
                    data-testid={`create-inline-btn-${pl.plugin_id}`}
                  >
                    + {t('problemGroup.createInlineBtn', { type: formatPluginLabel(pl.plugin_id) })}
                  </button>
                ))}
                {!resourceOnly && objectiveInlinePlugin && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={saveBlocked}
                    onClick={() => { setError(null); setBatchImportOpen(true); }}
                    data-testid="open-batch-import-btn"
                  >
                    {t('problemGroup.batchImportBtn')}
                  </button>
                )}
                {!resourceOnly && <button
                  type="button"
                  className="btn btn-sm"
                  disabled={saveBlocked}
                  onClick={() => { setError(null); setQuickCreateOpen(true); }}
                  data-testid="open-quick-create-attach-btn"
                >
                  + {t('problemGroup.quickCreateAndAttach')}
                </button>}
              </div>
            </div>

            {members.length > 0 && (
              <div
                style={{
                  display: 'flex',
                  gap: '12px',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  padding: '10px 12px',
                  borderRadius: '8px',
                  border: '1px solid var(--border)',
                  background: 'var(--bg-muted, rgba(0,0,0,0.02))',
                }}
              >
                <strong style={{ fontSize: '12.5px' }}>{t('problemGroup.batchScoringTitle')}:</strong>

                <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                  <span style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                    {t('problemGroup.batchByTypeLabel')}
                  </span>
                  <select
                    className="input"
                    style={{ width: 'auto', padding: '4px 8px', fontSize: '12.5px' }}
                    value={batchPluginId}
                    onChange={(e) => setBatchPluginId(e.target.value)}
                    data-testid="batch-plugin-select"
                  >
                    {breakdown.map((b) => (
                      <option key={b.pluginId} value={b.pluginId}>
                        {formatPluginLabel(b.pluginId)}
                      </option>
                    ))}
                  </select>
                  <input
                    type="number"
                    min="0.5"
                    step="0.5"
                    className="input"
                    style={{ width: '70px', padding: '4px 8px', fontSize: '12.5px' }}
                    value={batchPluginPoints}
                    onChange={(e) => setBatchPluginPoints(e.target.value)}
                    data-testid="batch-plugin-points-input"
                  />
                  <button
                    type="button"
                    className="btn btn-xs"
                    onClick={applyBatchByType}
                    data-testid="apply-batch-type-btn"
                  >
                    {t('problemGroup.applyBatchByType')}
                  </button>
                </div>

                <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                  <span style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                    {t('problemGroup.batchTargetTotalLabel')}
                  </span>
                  <input
                    type="number"
                    min="1"
                    step="1"
                    className="input"
                    style={{ width: '78px', padding: '4px 8px', fontSize: '12.5px' }}
                    value={batchTargetTotal}
                    onChange={(e) => setBatchTargetTotal(e.target.value)}
                    data-testid="batch-target-total-input"
                  />
                  <button
                    type="button"
                    className="btn btn-xs"
                    onClick={applyEvenDistribution}
                    data-testid="apply-even-total-btn"
                  >
                    {t('problemGroup.applyEvenTotal')}
                  </button>
                </div>
              </div>
            )}

            {/* Member Cards */}
            {members.length === 0 ? (
              <div style={{ padding: '24px 12px', color: 'var(--text-muted)', textAlign: 'center', fontSize: '13.5px' }}>
                {t('problemGroup.emptyMembers')}
              </div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }} data-testid="group-member-list">
                {members.map((m, idx) => (
                  <div
                    key={m.localKey}
                    id={`group-member-${m.localKey}`}
                    draggable={expandedInlineMemberId !== m.member_id}
                    onDragStart={() => setDragIndex(idx)}
                    onDragOver={(e) => e.preventDefault()}
                    onDrop={() => {
                      if (dragIndex !== null && dragIndex !== idx) {
                        moveMember(dragIndex, idx);
                      }
                      setDragIndex(null);
                    }}
                    data-testid={`group-member-card-${idx}`}
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      gap: '12px',
                      padding: '12px',
                      borderRadius: '8px',
                      border: '1px solid var(--border)',
                      background: 'var(--bg-card)',
                      flexWrap: 'wrap',
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'flex-start', gap: '10px', flex: '1 1 260px', minWidth: 0 }}>
                      <span
                        className="badge mono"
                        style={{ cursor: 'grab', userSelect: 'none' }}
                      >
                        #{idx + 1}
                      </span>
                      <div style={{ minWidth: 0 }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                          {m.source_slug && (
                            <span className="mono" style={{ fontSize: '12.5px', fontWeight: 600 }}>
                              {m.source_slug}
                            </span>
                          )}
                          <span style={{ fontWeight: 600, fontSize: '14px' }}>
                            {m.source_visibility_scope === 'group_private'
                              ? previewMembers[idx].source_title || t('authoring.subjective.untitled')
                              : m.pinned_revision_title || m.source_title}
                          </span>
                        </div>
                        <div style={{ display: 'flex', gap: '6px', marginTop: '4px', flexWrap: 'wrap' }}>
                          <span className="badge badge-accent">{formatPluginLabel(m.source_plugin_id)}</span>
                          {m.source_visibility_scope === 'group_private' ? (
                            <>
                              <span className="badge" data-testid={`member-inline-badge-${idx}`}>
                                {t('problemGroup.inlinePrivateBadge')}
                              </span>
                              {inlineDrafts.has(m.localKey) && (
                                <span className="badge badge-warn">{t('groupTry.unsavedInline')}</span>
                              )}
                              {m.needs_inline_publish && (
                                <span className="badge badge-warn">
                                  {t('problemGroup.inlinePendingPublishBadge')}
                                </span>
                              )}
                            </>
                          ) : (
                            <>
                              <span className={`badge ${m.source_visibility === 'public' ? 'badge-ok' : ''}`}>
                                {m.source_visibility === 'public'
                                  ? t('problems.visibilityPublic')
                                  : t('problems.visibilityPrivate')}
                              </span>
                              <span className="badge">
                                {t('problemGroup.pinnedVersion', { rev: String(m.pinned_revision_no || 1) })}
                              </span>
                              {m.has_upstream_update && m.latest_revision_no && (
                                <span className="badge badge-warn" data-testid={`member-upstream-badge-${idx}`}>
                                  {t('problemGroup.upstreamVersionTransition', {
                                    from: String(m.pinned_revision_no || 1),
                                    to: String(m.latest_revision_no),
                                  })}
                                  {m.upstream_changes && m.upstream_changes.length > 0
                                    ? ` (${m.upstream_changes.join(', ')})`
                                    : ''}
                                </span>
                              )}
                            </>
                          )}
                        </div>
                      </div>
                    </div>

                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                      <label style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                        {t('problemGroup.pointsLabel')}
                      </label>
                      <input
                        type="number"
                        min="0.5"
                        step="0.5"
                        className="input"
                        style={{ width: '76px', padding: '4px 8px' }}
                        value={m.points}
                        onChange={(e) => updateMemberPoints(idx, e.target.value)}
                        data-testid={`member-points-input-${idx}`}
                        aria-label={t('problemGroup.pointsLabel')}
                      />
                      <button type="button" className="btn btn-xs" disabled={saving || publishing || propertiesDirty}
                        onClick={() => openTrial(m.localKey)}>{t('groupTry.tryMember')}</button>
                      {m.source_visibility_scope === 'group_private' ? (
                        <>
                          <button
                            type="button"
                            className="btn btn-xs"
                            onClick={() => {
                              setLocate(undefined);
                              setInlineEdits(prev => ({ ...prev, expanded: prev.expanded === m.member_id ? null : m.member_id }));
                            }}
                            data-testid={`member-edit-inline-${idx}`}
                          >
                            {expandedInlineMemberId === m.member_id
                              ? t('problemGroup.inlineCloseEditor')
                              : t('problemGroup.inlineEditBtn')}
                          </button>
                          {!resourceOnly && <button
                            type="button"
                            className="btn btn-xs"
                            disabled={promotingMemberId !== null || saveBlocked}
                            onClick={() => void handlePromoteMember(m)}
                            data-testid={`member-promote-${idx}`}
                          >
                            {promotingMemberId === m.member_id
                              ? t('common.loading')
                              : t('problemGroup.promoteToBankBtn')}
                          </button>}
                        </>
                      ) : (
                        <>
                          {m.has_upstream_update && m.upstream_diff && (
                            <button
                              type="button"
                              className="btn btn-xs"
                              onClick={() =>
                                setExpandedDiffMemberId((cur) =>
                                  cur === m.member_id ? null : m.member_id,
                                )
                              }
                              data-testid={`member-inspect-diff-${idx}`}
                            >
                              {expandedDiffMemberId === m.member_id
                                ? t('problemGroup.hideChangesBtn')
                                : t('problemGroup.inspectChangesBtn')}
                            </button>
                          )}
                          {m.has_upstream_update && (
                            <button
                              type="button"
                              className="btn btn-primary btn-xs"
                              disabled={syncingTarget !== null || saveBlocked}
                              onClick={() => void handleSyncMembers([m.member_id])}
                              data-testid={`member-sync-btn-${idx}`}
                            >
                              {syncingTarget === m.member_id
                                ? t('common.loading')
                                : t('problemGroup.syncSingleBtn')}
                            </button>
                          )}
                          <Link
                            to={`/authoring/problems/${m.source_problem_id}`}
                            className="btn btn-xs"
                            data-testid={`member-open-original-${idx}`}
                          >
                            {t('problemGroup.openOriginal')}
                          </Link>
                        </>
                      )}
                      <button
                        type="button"
                        className="btn btn-xs"
                        disabled={idx === 0}
                        onClick={() => moveMember(idx, idx - 1)}
                        data-testid={`member-move-up-${idx}`}
                      >
                        {t('problemGroup.moveUp')}
                      </button>
                      <button
                        type="button"
                        className="btn btn-xs"
                        disabled={idx === members.length - 1}
                        onClick={() => moveMember(idx, idx + 1)}
                        data-testid={`member-move-down-${idx}`}
                      >
                        {t('problemGroup.moveDown')}
                      </button>
                      <button
                        type="button"
                        className="btn btn-xs"
                        disabled={saveBusy}
                        onClick={() => setDiscardMember({ member: m, remove: true })}
                        data-testid={`member-remove-${idx}`}
                      >
                        {t('problemGroup.removeMember')}
                      </button>
                    </div>
                    {m.source_visibility_scope === 'group_private' &&
                      expandedInlineMemberId === m.member_id && (
                        <InlineGroupMemberEditor
                          member={m}
                          draft={inlineDrafts.get(m.localKey)}
                          platform={platform}
                          issues={issues.get(m.localKey)}
                          locate={locate?.id === m.localKey ? locate : undefined}
                          saveState={savingMembers.has(m.localKey) ? 'saving' : inlineSaveBlocked ? 'blocked' : 'ready'}
                          onChange={(change, current) => setInlineEdits(prev => {
                            const draft = { ...(prev.drafts.get(m.localKey) ?? current), ...change };
                            return { ...prev, drafts: new Map(prev.drafts).set(m.localKey, draft) };
                          })}
                          onSave={(submitted) => void saveInlineMember(m, submitted)}
                          onClose={() => inlineDrafts.has(m.localKey) ? setDiscardMember({ member: m, remove: false }) : clearInlineDraft(m.localKey)}
                        />
                      )}
                    {m.has_upstream_update &&
                      m.upstream_diff &&
                      expandedDiffMemberId === m.member_id && (
                        <div
                          data-testid={`member-upstream-diff-${idx}`}
                          style={{
                            flexBasis: '100%',
                            marginTop: '8px',
                            padding: '12px',
                            borderRadius: '8px',
                            border: '1px solid var(--border)',
                            background: 'var(--bg-muted, rgba(0,0,0,0.02))',
                            display: 'flex',
                            flexDirection: 'column',
                            gap: '10px',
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
                            <strong style={{ fontSize: '13px' }}>
                              {t('problemGroup.upstreamDiffTitle')}
                            </strong>
                            <span
                              className={`badge ${m.upstream_diff.config_changed ? 'badge-warn' : ''}`}
                              data-testid={`member-upstream-diff-config-${idx}`}
                            >
                              {m.upstream_diff.config_changed
                                ? t('problemGroup.upstreamDiffConfigChanged')
                                : t('problemGroup.upstreamDiffNoConfigChange')}
                            </span>
                          </div>
                          <div
                            style={{
                              display: 'grid',
                              gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))',
                              gap: '10px',
                            }}
                          >
                            <div
                              style={{
                                padding: '10px',
                                borderRadius: '6px',
                                border: '1px solid var(--border)',
                                background: 'var(--bg-card)',
                                display: 'flex',
                                flexDirection: 'column',
                                gap: '6px',
                              }}
                            >
                              <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-muted)' }}>
                                {t('problemGroup.upstreamDiffPinned', {
                                  rev: String(m.pinned_revision_no || 1),
                                })}
                              </div>
                              <div style={{ fontSize: '12.5px' }}>
                                <span style={{ color: 'var(--text-muted)' }}>
                                  {t('problemGroup.upstreamDiffTitleLabel')}:{' '}
                                </span>
                                <strong>{m.upstream_diff.pinned_title}</strong>
                              </div>
                              <div style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                                {t('problemGroup.upstreamDiffStatementLabel')}:
                              </div>
                              <pre
                                className="mono"
                                style={{
                                  margin: 0,
                                  fontSize: '12px',
                                  whiteSpace: 'pre-wrap',
                                  wordBreak: 'break-word',
                                  maxHeight: '180px',
                                  overflowY: 'auto',
                                }}
                              >
                                {m.upstream_diff.pinned_statement_md || '—'}
                              </pre>
                            </div>
                            <div
                              style={{
                                padding: '10px',
                                borderRadius: '6px',
                                border: '1px solid var(--accent)',
                                background: 'var(--bg-card)',
                                display: 'flex',
                                flexDirection: 'column',
                                gap: '6px',
                              }}
                            >
                              <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--accent)' }}>
                                {t('problemGroup.upstreamDiffLatest', {
                                  rev: String(m.latest_revision_no ?? ''),
                                })}
                              </div>
                              <div style={{ fontSize: '12.5px' }}>
                                <span style={{ color: 'var(--text-muted)' }}>
                                  {t('problemGroup.upstreamDiffTitleLabel')}:{' '}
                                </span>
                                <strong>{m.upstream_diff.latest_title}</strong>
                              </div>
                              <div style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                                {t('problemGroup.upstreamDiffStatementLabel')}:
                              </div>
                              <pre
                                className="mono"
                                style={{
                                  margin: 0,
                                  fontSize: '12px',
                                  whiteSpace: 'pre-wrap',
                                  wordBreak: 'break-word',
                                  maxHeight: '180px',
                                  overflowY: 'auto',
                                }}
                              >
                                {m.upstream_diff.latest_statement_md || '—'}
                              </pre>
                            </div>
                          </div>
                        </div>
                      )}
                  </div>
                ))}
              </div>
            )}
          </section>
        </div>

        {/* Zone 3: Right Outline & Score Breakdown Sidebar */}
        <aside style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
          <section className="card card-pad">
            <h3 style={{ margin: '0 0 10px', fontSize: '14px', fontWeight: 700 }}>
              {t('problemGroup.outlineTitle')}
            </h3>
            {members.length === 0 ? (
              <div style={{ fontSize: '12.5px', color: 'var(--text-muted)' }}>
                {t('problemGroup.noBreakdown')}
              </div>
            ) : (
              <ol style={{ margin: 0, paddingLeft: '18px', display: 'flex', flexDirection: 'column', gap: '6px' }}>
                {members.map((m, idx) => (
                  <li key={m.localKey} style={{ fontSize: '13px' }}>
                    <a
                      href={`#group-member-${m.localKey}`}
                      style={{
                        color: 'var(--text)',
                        textDecoration: 'none',
                        display: 'flex',
                        justifyContent: 'space-between',
                        gap: '6px',
                      }}
                    >
                      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {(m.source_visibility_scope === 'group_private' ? previewMembers[idx].source_title : m.pinned_revision_title || m.source_title) || `#${idx + 1}`}
                      </span>
                      <span className="mono" style={{ color: 'var(--text-muted)', flexShrink: 0 }}>
                        {m.points}
                      </span>
                    </a>
                  </li>
                ))}
              </ol>
            )}
          </section>

          <section className="card card-pad" data-testid="group-score-breakdown">
            <h3 style={{ margin: '0 0 10px', fontSize: '14px', fontWeight: 700 }}>
              {t('problemGroup.breakdownTitle')}
            </h3>
            {breakdown.length === 0 ? (
              <div style={{ fontSize: '12.5px', color: 'var(--text-muted)' }}>
                {t('problemGroup.noBreakdown')}
              </div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                {breakdown.map((b) => {
                  const pct = totalPoints > 0 ? Math.round((b.points / totalPoints) * 100) : 0;
                  return (
                    <div key={b.pluginId} style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: '12.5px' }}>
                        <span>
                          {formatPluginLabel(b.pluginId)} ({b.count})
                        </span>
                        <span className="mono">
                          {b.points} ({pct}%)
                        </span>
                      </div>
                      <div
                        style={{
                          height: '6px',
                          borderRadius: '999px',
                          background: 'var(--border)',
                          overflow: 'hidden',
                        }}
                      >
                        <div
                          style={{
                            width: `${pct}%`,
                            height: '100%',
                            background: 'var(--accent)',
                          }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>

          <QuickGroupPreview statementMd={statementMd} preview={preview} />
        </aside>
      </div>

      </div>
      {/* Multi-Select Library Picker Drawer */}
      {pickerOpen && <GroupLibraryPickerDrawer open
        problems={libraryProblems}
        plugins={plugins}
        onClose={() => setPickerOpen(false)}
        onAdd={handleAddFromPicker}
      />}

      {/* Smart Batch Paste Import Modal */}
      {batchImportOpen && <SmartBatchImportModal open error={error}
        importing={batchImporting}
        onClose={() => setBatchImportOpen(false)}
        onImport={handleBatchImport}
      />}

      {/* Quick-Create & Attach Modal */}
      {quickCreateOpen && (
        <Dialog open busy={quickCreating || saving} title={t('problemGroup.quickCreateModalTitle')}
          description={t('problemGroup.quickCreateModalSubtitle')}
          dirty={!!quickCreateTitle || quickCreatePluginKey !== plugins[0]?.plugin_id + '@' + plugins[0]?.version}
          onClose={() => { setQuickCreateTitle(''); setQuickCreatePluginKey(''); setQuickCreateOpen(false); }}>
          <div data-testid="quick-create-attach-modal" style={{ display: 'grid', gap: 12 }}>
            <PersistentError message={error} />
            <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
              <label style={{ fontSize: '13px', fontWeight: 600 }}>
                {t('problemGroup.quickCreateTitleLabel')}
              </label>
              <input
                type="text"
                aria-label={t('problemGroup.quickCreateTitleLabel')} disabled={quickCreating}
                className="input"
                value={quickCreateTitle}
                onChange={(e) => setQuickCreateTitle(e.target.value)}
                data-testid="quick-create-attach-title"
              />
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
              <label style={{ fontSize: '13px', fontWeight: 600 }}>
                {t('problemGroup.quickCreatePluginLabel')}
              </label>
              <select
                aria-label={t('problemGroup.quickCreatePluginLabel')} disabled={quickCreating}
                className="input"
                value={quickCreatePluginKey}
                onChange={(e) => setQuickCreatePluginKey(e.target.value)}
                data-testid="quick-create-attach-plugin"
              >
                {plugins.map((pl) => (
                  <option key={`${pl.plugin_id}@${pl.version}`} value={`${pl.plugin_id}@${pl.version}`}>
                    {pl.manifest?.display_name || pl.plugin_id} ({pl.plugin_id}@{pl.version})
                  </option>
                ))}
              </select>
            </div>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', marginTop: '4px' }}>
              <DialogClose type="button" className="btn btn-sm" disabled={quickCreating}>{t('common.cancel')}</DialogClose>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={quickCreating || !quickCreatePluginKey}
                onClick={() => void handleQuickCreateAndAttach()}
                data-testid="quick-create-attach-submit"
              >
                {quickCreating ? t('common.loading') : t('problemGroup.quickCreateSubmit')}
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </div>
  );
}
