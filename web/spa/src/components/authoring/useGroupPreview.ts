import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { problemsApi } from '../../api/problems';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type {
  GroupDraftMemberView,
  GroupRevisionMemberPublicView,
  ManualGrading,
  ObjectivePublicConfig,
  PluginListItem,
  PluginUIDescriptor,
  ProblemRevisionPublic,
} from '../../types/api';
import { answerReadinessIssue, objectiveIssue } from '../../utils/answerReadiness';
import { descriptorKey } from '../../utils/groupSolving';
import { objectiveAnswerIdentity, readObjectiveConfig } from '../../utils/objectiveAuthoring';
import { isObjectivePublicConfig } from '../../utils/objectiveProgress';
import { isObjectivePlugin, isSubjectivePlugin } from '../../utils/pluginPresentation';
import { projectStudentVisible } from '../../utils/studentVisibility';
import type { SubjectiveDraft } from '../../utils/subjectiveAuthoring';

export interface EditableMember extends GroupDraftMemberView {
  localKey: string;
}

export type PreviewMode = 'edit' | 'solve' | 'grade';

type Config = Record<string, unknown>;

type Shuffle = { items: boolean; options: boolean; seed: number };

const issueLabels = {
  missingConfig: 'groupTry.missingConfig',
  missingKind: 'groupTry.missingKind',
  invalidOptions: 'groupTry.invalidOptions',
  invalidBlanks: 'groupTry.invalidBlanks',
} as const;

export interface GroupPreview {
  questions: GroupRevisionMemberPublicView[];
  quickIds: (string | number)[];
  descriptors: Record<string, PluginUIDescriptor | null>;
  issues: Record<string, string>;
  references: Map<string, Config>;
  manual: Map<string, ManualGrading>;
  gradeIssues: Map<string, TranslationKey>;
  loading: boolean;
  shuffle: Shuffle;
  setShuffle: (shuffle: Shuffle) => void;
  retryable: Set<string>;
  retry: (id: string) => void;
}

function shufflePreview<T>(items: T[], seed: string): T[] {
  if (items.length < 2) return items;
  let state = 2166136261;
  for (let i = 0; i < seed.length; i++) {
    state = Math.imul(state ^ seed.charCodeAt(i), 16777619) >>> 0;
  }
  const out = [...items];
  for (let i = out.length - 1; i > 0; i--) {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    const j = state % (i + 1);
    [out[i], out[j]] = [out[j], out[i]];
  }
  return out;
}

// The draft parser preserves unknown fields, including nested ones. Never spread
// its options or blanks into the student surface (or a plugin bridge payload).
function publicObjective(raw: Config, points: number): Config & ObjectivePublicConfig {
  const { kind, options, blanks, partial_credit_mode } = readObjectiveConfig(raw);
  if (kind === 'single_choice' || kind === 'multi_choice') {
    return {
      kind, points, partial_credit_mode,
      options: options?.map(({ option_id, content_md }) => ({ option_id, content_md })),
    };
  }
  if (kind === 'fill_blank') {
    return {
      kind, points,
      blanks: blanks?.map(({ blank_id, label, weight, case_insensitive, trim_whitespace }) => ({
        blank_id, label, weight, case_insensitive, trim_whitespace,
      })),
    };
  }
  return { kind, points };
}

// simulateObjectiveGrade intentionally accepts partial drafts. A missing or
// inaccessible reference is not a wrong answer and must not enter the denominator.
function hasReference(raw: Config, visible: ObjectivePublicConfig): boolean {
  if (raw.kind !== visible.kind) return false;
  const key = raw.answer_key;
  switch (visible.kind) {
    case 'single_choice':
      return Boolean(visible.options?.some((o) => o.option_id === key));
    case 'multi_choice': {
      const ids = new Set(visible.options?.map((o) => o.option_id));
      return Array.isArray(key) && key.length > 0 && new Set(key).size === key.length &&
        key.every((id) => ids.has(id)) &&
        (raw.partial_credit_mode === undefined || raw.partial_credit_mode === visible.partial_credit_mode);
    }
    case 'true_false':
      return typeof key === 'boolean';
    case 'fill_blank':
      return Array.isArray(raw.blanks) && raw.blanks.length === visible.blanks?.length &&
        raw.blanks.every((blank, i) => blank?.blank_id === visible.blanks?.[i].blank_id &&
          (blank.weight === undefined || (Number.isFinite(blank.weight) && blank.weight > 0)) &&
          Array.isArray(blank.accepted_answers) && blank.accepted_answers.length > 0 &&
          blank.accepted_answers.every((v: unknown) => typeof v === 'string' && v.trim()));
    default:
      return false;
  }
}

// Each request belongs to an immutable revision or plugin version. Late results
// cannot overwrite an edited member, even when two positions share a source.
function usePreviewResources<T>() {
  const [results, setResults] = useState<Record<string, T | null>>({});
  const requested = useRef(new Set<string>());
  const load = useCallback((key: string, request: () => Promise<T | null>, retry = false) => {
    if (requested.current.has(key) && !retry) return;
    requested.current.add(key);
    if (retry) {
      setResults((prev) => {
        const next = { ...prev };
        delete next[key];
        return next;
      });
    }
    void request().then(
      (value) => setResults((prev) => ({ ...prev, [key]: value })),
      () => setResults((prev) => ({ ...prev, [key]: null })),
    );
  }, []);
  return [results, load] as const;
}

async function readPinned(m: EditableMember, id: string, solve: boolean) {
  const { revision } = solve
    ? await problemsApi.getRevision(m.source_problem_id, id, 'solve')
    : await problemsApi.getRevision(m.source_problem_id, id);
  if (revision.id !== id || revision.problem_id !== m.source_problem_id || revision.problem_kind === 'group' ||
    revision.plugin_id !== m.source_plugin_id || revision.plugin_version !== m.source_plugin_version ||
    typeof revision.statement_md !== 'string' || (solve && !revision.public_problem_config)) return null;
  return revision;
}

export function useGroupPreview(
  groupId: string,
  members: EditableMember[],
  plugins: PluginListItem[],
  mode: PreviewMode,
): GroupPreview {
  const { t } = useLocale();
  const [shuffle, setShuffle] = useState({ items: false, options: false, seed: 1 });
  const [revisions, loadRevision] = usePreviewResources<ProblemRevisionPublic>();
  const [reviewRules, loadRules] = usePreviewResources<ProblemRevisionPublic>();
  const [descriptors, loadDescriptor] = usePreviewResources<PluginUIDescriptor>();

  const loadSource = useCallback((m: EditableMember, retry = false) => {
    const id = m.pinned_source_revision_id;
    if (!id || m.source_visibility_scope === 'group_private') return;
    loadRevision(id, () => readPinned(m, id, !isObjectivePlugin(m.source_plugin_id)), retry);
  }, [loadRevision]);

  const loadPlugin = useCallback((m: EditableMember, retry = false) => {
    const { source_plugin_id: id, source_plugin_version: version } = m;
    loadDescriptor(descriptorKey(id, version), async () => {
      const descriptor = await problemsApi.getPluginUIDescriptor(id, version);
      return descriptor.plugin_id === id ? descriptor : null;
    }, retry);
  }, [loadDescriptor]);

  // Saved members normally already carry the pinned public view. Resolve a
  // library pick immediately, but request an additional key only on grading.
  const required = useMemo(() => {
    const pinned = new Map<string, EditableMember>();
    for (const m of members) {
      if (m.source_visibility_scope === 'group_private' || !m.pinned_source_revision_id) continue;
      if (!m.source_public_config || typeof m.source_statement_md !== 'string' ||
        (mode === 'grade' && isObjectivePlugin(m.source_plugin_id))) {
        pinned.set(m.pinned_source_revision_id, m);
      }
    }
    return pinned;
  }, [members, mode]);

  useEffect(() => {
    for (const m of required.values()) loadSource(m);
    if (mode !== 'edit') {
      for (const m of members) {
        loadPlugin(m);
        // Never pass a library author's private grading rules to the answer surface.
        const pin = m.pinned_source_revision_id;
        if (mode === 'grade' && pin && m.source_visibility_scope !== 'group_private' && isSubjectivePlugin(m.source_plugin_id)) {
          loadRules(pin, () => readPinned(m, pin, false));
        }
      }
    }
  }, [members, mode, required, loadSource, loadPlugin, loadRules]);

  const preview = useMemo(() => {
    const issues: Record<string, string> = Object.create(null);
    const retryable = new Set<string>();
    const gradeIssues = new Map<string, TranslationKey>();
    const references = new Map<string, Config>();
    const manual = new Map<string, ManualGrading>();
    const ordered = shuffle.items ? shufflePreview(members, `preview:items:${groupId}:${shuffle.seed}`) : members;
    let loading = false;
    const questions = ordered.map((m, index): GroupRevisionMemberPublicView => {
      const id = m.localKey;
      const inline = m.source_visibility_scope === 'group_private';
      const pin = m.pinned_source_revision_id;
      const revision = !inline && pin ? revisions[pin] : undefined;
      const objective = isObjectivePlugin(m.source_plugin_id);
      const statement = revision?.statement_md ?? m.source_statement_md ?? '';
      const title = inline ? m.source_title : revision?.title ?? m.pinned_revision_title ?? m.source_title;
      const raw = inline ? m.source_draft_config : objective ? revision?.problem_config : undefined;
      const saved = typeof m.source_statement_md === 'string' ? m.source_public_config : undefined;
      let config = inline ? undefined : revision?.public_problem_config ?? saved;
      if (inline && raw && isSubjectivePlugin(m.source_plugin_id)) {
        const manifest = plugins.find((pl) => pl.plugin_id === m.source_plugin_id && pl.version === m.source_plugin_version)?.manifest;
        config = projectStudentVisible(manifest?.problem_config_schema, raw).projected;
      }
      if (mode === 'grade' && isSubjectivePlugin(m.source_plugin_id)) {
        const author = !inline && pin ? reviewRules[pin] : undefined;
        const draft: SubjectiveDraft | undefined = inline ? raw : author?.problem_config;
        if (draft?.manual_grading?.mode) manual.set(id, draft.manual_grading);
        else if (inline) gradeIssues.set(id, 'authoring.subjective.invalidRules');
        else if (pin && author === undefined) {
          loading = true;
          gradeIssues.set(id, 'common.loading');
        } else gradeIssues.set(id, author === null ? 'groupTry.loadRules' : 'groupTry.noRules');
      }
      // Validate the original rows before the draft parser filters malformed entries.
      const inputConfig = config ?? (objective ? raw : undefined);
      const pluginKey = descriptorKey(m.source_plugin_id, m.source_plugin_version);
      const descriptor = descriptors[pluginKey];
      const pending = pin && required.has(pin) && revision === undefined;
      let issue: TranslationKey | null = null;
      if (!inline && !pin) issue = 'groupTry.missingRevision';
      else if (!inputConfig) {
        issue = pending ? 'common.loading' : inline ? 'groupTry.missingConfig' : 'groupTry.loadRevision';
      } else if (!Number.isFinite(m.points) || m.points <= 0) issue = 'groupTry.invalidPoints';

      if (objective) {
        const visible = publicObjective(inputConfig ?? {}, m.points);
        if (inline && (!pin || m.needs_inline_publish) && !statement.trim()) issue = 'groupTry.missingStem';
        if (shuffle.options && visible.options) {
          visible.options = shufflePreview(visible.options, `preview:opts:${groupId}:${id}:${shuffle.seed}`);
        }
        config = visible;
        if (mode === 'grade') {
          if (raw && hasReference(raw, visible)) {
            references.set(id, { ...raw, points: m.points, options: visible.options });
          } else {
            gradeIssues.set(id, pending ? 'common.loading' : revision === null ? 'groupTry.loadReference' :
              raw ? 'groupTry.invalidReference' : 'groupTry.noReference');
          }
        }
      }

      if (!issue) {
        if (mode !== 'edit' && !descriptor) {
          issue = descriptor === undefined ? 'common.loading' : 'groupTry.loadPlugin';
        } else {
          const reason = mode !== 'edit' ? answerReadinessIssue(m.source_plugin_id, descriptor, inputConfig, statement)
            : objective ? objectiveIssue(inputConfig, statement) : null;
          if (reason) issue = issueLabels[reason];
        }
      }
      if (issue) issues[id] = t(issue);
      if (issue === 'groupTry.loadPlugin' || (issue === 'groupTry.loadRevision' && revision === null)) {
        retryable.add(id);
      }
      if (issue === 'common.loading' || pending) loading = true;
      return {
        member_id: id,
        ordinal: index + 1,
        points: m.points,
        child_problem_id: m.source_problem_id,
        child_problem_revision_id: inline ? '' : pin ?? '',
        child_revision_no: revision?.revision_no ?? m.pinned_revision_no,
        title,
        statement_md: statement,
        plugin_id: m.source_plugin_id,
        plugin_version: m.source_plugin_version,
        public_problem_config: config,
      };
    });
    const quickIds = ordered.map((m, i) => m.member_id || i);
    return { questions, quickIds, issues, references, manual, gradeIssues, loading, retryable };
  }, [members, plugins, revisions, reviewRules, descriptors, required, shuffle, groupId, mode, t]);

  function retry(id: string) {
    const source = members.find((m) => m.localKey === id);
    if (!source) return;
    const plugin = descriptorKey(source.source_plugin_id, source.source_plugin_version);
    if (source.pinned_source_revision_id && revisions[source.pinned_source_revision_id] === null) loadSource(source, true);
    const pin = source.pinned_source_revision_id;
    if (pin && reviewRules[pin] === null) loadRules(pin, () => readPinned(source, pin, false), true);
    if (descriptors[plugin] === null) loadPlugin(source, true);
  }

  return { ...preview, descriptors, shuffle, setShuffle, retry };
}

// Option and blank IDs, not their display positions, are encoded in an answer.
export function answerIdentity(member: GroupRevisionMemberPublicView): string {
  const config = member.public_problem_config;
  const obj = member.plugin_id === 'builtin.objective' && isObjectivePublicConfig(config) ? config : undefined;
  return JSON.stringify([
    member.child_problem_id, member.child_problem_revision_id, member.plugin_id, member.plugin_version,
    obj ? objectiveAnswerIdentity(member.statement_md, obj) : isSubjectivePlugin(member.plugin_id) ? null : member.statement_md,
  ]);
}
