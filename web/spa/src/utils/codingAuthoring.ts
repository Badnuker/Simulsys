import type { DatasetSummaryFile } from '../types/api';

export type JudgeMode = 'standard' | 'interactive';
export type IOMode = 'stdio' | 'file';
export type CheckerKind = 'token_ignore_ws' | 'strict_bytes' | 'float_tolerance' | 'custom_testlib';
export type ScoringMode = 'min' | 'sum';
export type CaseVisibility = 'public' | 'hidden' | 'after_close';

export interface CheckerConfig {
  kind: CheckerKind;
  abs_tol?: number;
  rel_tol?: number;
  source_path?: string;
  binary_path?: string;
  language?: string;
  time_limit_ms?: number;
  memory_limit_mb?: number;
}

export interface InteractorConfig {
  source_path?: string;
  binary_path?: string;
  language?: string;
  clock_limit_ms?: number;
  grace_period_ms?: number;
  time_limit_ms?: number;
  memory_limit_mb?: number;
  export_log?: boolean;
  log_visibility?: CaseVisibility;
  max_log_bytes?: number;
}

export interface TestCaseSpec {
  id: string;
  input: string;
  output?: string;
  points?: number;
  visibility?: CaseVisibility;
}

export interface SubtaskSpec {
  id: string;
  label?: string;
  points: number;
  scoring_mode?: ScoringMode;
  depends_on?: string[];
  fail_fast?: boolean;
  visibility?: CaseVisibility;
  cases: TestCaseSpec[];
}

export interface OICodingConfig {
  judge_mode?: JudgeMode;
  allowed_languages: string[];
  time_limit_ms?: number;
  memory_limit_mb?: number;
  output_limit_kb?: number;
  io_mode?: IOMode;
  input_filename?: string;
  output_filename?: string;
  forbid_pragma_optimize?: boolean;
  compile_time_limit_ms?: number;
  compile_memory_limit_mb?: number;
  batch_size?: number;
  extra_compile_files?: string[];
  checker?: CheckerConfig;
  interactor?: InteractorConfig;
  cases?: TestCaseSpec[];
  subtasks?: SubtaskSpec[];
}

export type DatasetFileRole = 'input' | 'output' | 'source' | 'header' | 'other';

export interface CodingSemanticIssue {
  path: string;
  code: string;
  severity: 'error' | 'warning';
  messageZh: string;
  messageEn: string;
}

export const DEFAULT_CODING_LANGUAGES: readonly { id: string; label: string }[] = [
  { id: 'cpp', label: 'C++' },
  { id: 'c', label: 'C' },
  { id: 'python3', label: 'Python 3' },
  { id: 'java', label: 'Java' },
];

export function isCodingPlugin(pluginId: string | undefined): boolean {
  return pluginId === 'plugin.oi_coding';
}

export type AuthoringQuestionType = 'oi_coding' | 'objective' | 'short_answer';

export interface AuthoringQuestionTypeOption {
  id: AuthoringQuestionType;
  pluginId: string;
  labelKey: string;
  descKey: string;
}

export const AUTHORING_QUESTION_TYPE_OPTIONS: readonly AuthoringQuestionTypeOption[] = [
  {
    id: 'oi_coding',
    pluginId: 'plugin.oi_coding',
    labelKey: 'authoring.typeOiCoding',
    descKey: 'authoring.typeOiCodingDesc',
  },
  {
    id: 'objective',
    pluginId: 'builtin.objective',
    labelKey: 'authoring.typeObjective',
    descKey: 'authoring.typeObjectiveDesc',
  },
  {
    id: 'short_answer',
    pluginId: 'builtin.short_answer',
    labelKey: 'authoring.typeShortAnswer',
    descKey: 'authoring.typeShortAnswerDesc',
  },
];

export function getQuestionTypeFromPluginId(pluginId: string | undefined): AuthoringQuestionType | 'other' {
  if (pluginId === 'plugin.oi_coding') return 'oi_coding';
  if (pluginId === 'builtin.objective') return 'objective';
  if (pluginId === 'builtin.short_answer') return 'short_answer';
  return 'other';
}

export function hasMissingRequiredCodingFields(cfg: OICodingConfig): boolean {
  const hasJudgeMode = cfg.judge_mode === 'standard' || cfg.judge_mode === 'interactive';
  const hasLanguages =
    Array.isArray(cfg.allowed_languages) &&
    cfg.allowed_languages.some((lang) => lang.trim().length > 0);
  const hasTimeLimit = typeof cfg.time_limit_ms === 'number' && Number.isFinite(cfg.time_limit_ms);
  const hasMemoryLimit =
    typeof cfg.memory_limit_mb === 'number' && Number.isFinite(cfg.memory_limit_mb);
  return !(hasJudgeMode && hasLanguages && hasTimeLimit && hasMemoryLimit);
}

export function buildDefaultCodingConfig(): OICodingConfig {
  return {
    judge_mode: 'standard',
    allowed_languages: ['cpp', 'c', 'python3'],
    time_limit_ms: 1000,
    memory_limit_mb: 256,
    output_limit_kb: 16384,
    io_mode: 'stdio',
    checker: { kind: 'token_ignore_ws' },
  };
}

function readTestCase(raw: Record<string, unknown>, flat: boolean): TestCaseSpec {
  const row: TestCaseSpec = {
    ...raw,
    id: typeof raw.id === 'string' ? raw.id : '',
    input: typeof raw.input === 'string' ? raw.input : '',
  };
  if (typeof raw.output !== 'string' || !raw.output) delete row.output;
  if (flat && (typeof raw.points !== 'number' || !Number.isFinite(raw.points))) delete row.points;
  if (raw.visibility !== 'public' && raw.visibility !== 'hidden' && raw.visibility !== 'after_close') {
    delete row.visibility;
  }
  return row;
}

function cleanTestCase(row: TestCaseSpec, flat: boolean): Record<string, unknown> {
  const result = { ...row };
  if (!row.output) delete result.output;
  if (flat && !(typeof row.points === 'number' && row.points > 0)) delete result.points;
  if (!row.visibility) delete result.visibility;
  return result;
}

/**
 * Parses a raw draft_config record into a typed OICodingConfig without fabricating
 * missing required fields (judge_mode, time_limit_ms, memory_limit_mb) and preserving
 * cases[] and subtasks[] independently.
 */
export function readCodingConfig(raw: Record<string, unknown>): OICodingConfig {
  const judgeMode: JudgeMode | undefined =
    raw.judge_mode === 'standard' || raw.judge_mode === 'interactive' ? raw.judge_mode : undefined;
  const allowedLanguages = Array.isArray(raw.allowed_languages)
    ? raw.allowed_languages.map((v) => (typeof v === 'string' ? v : String(v ?? '')))
    : [];
  const timeLimitMs =
    typeof raw.time_limit_ms === 'number' && Number.isFinite(raw.time_limit_ms)
      ? raw.time_limit_ms
      : undefined;
  const memoryLimitMb =
    typeof raw.memory_limit_mb === 'number' && Number.isFinite(raw.memory_limit_mb)
      ? raw.memory_limit_mb
      : undefined;
  const ioMode: IOMode | undefined =
    raw.io_mode === 'file' || raw.io_mode === 'stdio' ? raw.io_mode : undefined;

  const cfg: OICodingConfig = {
    allowed_languages: allowedLanguages,
    ...(judgeMode !== undefined ? { judge_mode: judgeMode } : {}),
    ...(timeLimitMs !== undefined ? { time_limit_ms: timeLimitMs } : {}),
    ...(memoryLimitMb !== undefined ? { memory_limit_mb: memoryLimitMb } : {}),
    ...(ioMode !== undefined ? { io_mode: ioMode } : {}),
  };

  if (typeof raw.output_limit_kb === 'number' && Number.isFinite(raw.output_limit_kb)) {
    cfg.output_limit_kb = raw.output_limit_kb;
  }
  if (ioMode === 'file') {
    if (typeof raw.input_filename === 'string') cfg.input_filename = raw.input_filename;
    if (typeof raw.output_filename === 'string') cfg.output_filename = raw.output_filename;
  }
  if (typeof raw.forbid_pragma_optimize === 'boolean') {
    cfg.forbid_pragma_optimize = raw.forbid_pragma_optimize;
  }
  if (typeof raw.compile_time_limit_ms === 'number' && Number.isFinite(raw.compile_time_limit_ms)) {
    cfg.compile_time_limit_ms = raw.compile_time_limit_ms;
  }
  if (
    typeof raw.compile_memory_limit_mb === 'number' &&
    Number.isFinite(raw.compile_memory_limit_mb)
  ) {
    cfg.compile_memory_limit_mb = raw.compile_memory_limit_mb;
  }
  if (typeof raw.batch_size === 'number' && Number.isFinite(raw.batch_size)) {
    cfg.batch_size = raw.batch_size;
  }
  if (Array.isArray(raw.extra_compile_files)) {
    cfg.extra_compile_files = raw.extra_compile_files.map((v) => String(v)).filter(Boolean);
  }
  if (raw.checker && typeof raw.checker === 'object' && !Array.isArray(raw.checker)) {
    const c = raw.checker as Record<string, unknown>;
    const kind =
      c.kind === 'strict_bytes' || c.kind === 'float_tolerance' || c.kind === 'custom_testlib'
        ? c.kind
        : 'token_ignore_ws';
    cfg.checker = {
      kind,
      ...(typeof c.abs_tol === 'number' && Number.isFinite(c.abs_tol) ? { abs_tol: c.abs_tol } : {}),
      ...(typeof c.rel_tol === 'number' && Number.isFinite(c.rel_tol) ? { rel_tol: c.rel_tol } : {}),
      ...(typeof c.source_path === 'string' && c.source_path ? { source_path: c.source_path } : {}),
      ...(typeof c.binary_path === 'string' && c.binary_path ? { binary_path: c.binary_path } : {}),
      ...(typeof c.language === 'string' && c.language ? { language: c.language } : {}),
      ...(typeof c.time_limit_ms === 'number' && Number.isFinite(c.time_limit_ms)
        ? { time_limit_ms: c.time_limit_ms }
        : {}),
      ...(typeof c.memory_limit_mb === 'number' && Number.isFinite(c.memory_limit_mb)
        ? { memory_limit_mb: c.memory_limit_mb }
        : {}),
    };
  }
  if (raw.interactor && typeof raw.interactor === 'object' && !Array.isArray(raw.interactor)) {
    const it = raw.interactor as Record<string, unknown>;
    cfg.interactor = {
      ...(typeof it.source_path === 'string' && it.source_path ? { source_path: it.source_path } : {}),
      ...(typeof it.binary_path === 'string' && it.binary_path ? { binary_path: it.binary_path } : {}),
      ...(typeof it.language === 'string' && it.language ? { language: it.language } : {}),
      ...(typeof it.clock_limit_ms === 'number' && Number.isFinite(it.clock_limit_ms)
        ? { clock_limit_ms: it.clock_limit_ms }
        : {}),
      ...(typeof it.grace_period_ms === 'number' && Number.isFinite(it.grace_period_ms)
        ? { grace_period_ms: it.grace_period_ms }
        : {}),
      ...(typeof it.time_limit_ms === 'number' && Number.isFinite(it.time_limit_ms)
        ? { time_limit_ms: it.time_limit_ms }
        : {}),
      ...(typeof it.memory_limit_mb === 'number' && Number.isFinite(it.memory_limit_mb)
        ? { memory_limit_mb: it.memory_limit_mb }
        : {}),
      ...(typeof it.export_log === 'boolean' ? { export_log: it.export_log } : {}),
      ...(it.log_visibility === 'public' ||
      it.log_visibility === 'hidden' ||
      it.log_visibility === 'after_close'
        ? { log_visibility: it.log_visibility }
        : {}),
      ...(typeof it.max_log_bytes === 'number' && Number.isFinite(it.max_log_bytes)
        ? { max_log_bytes: it.max_log_bytes }
        : {}),
    };
  }
  if (Array.isArray(raw.subtasks)) {
    cfg.subtasks = raw.subtasks
      .filter((s): s is Record<string, unknown> => Boolean(s && typeof s === 'object'))
      .map((s) => ({
        id: typeof s.id === 'string' ? s.id : '',
        ...(typeof s.label === 'string' && s.label ? { label: s.label } : {}),
        points: typeof s.points === 'number' && Number.isFinite(s.points) ? s.points : 0,
        scoring_mode: s.scoring_mode === 'sum' ? 'sum' : 'min',
        ...(Array.isArray(s.depends_on) && s.depends_on.length > 0
          ? { depends_on: s.depends_on.map(String) }
          : {}),
        ...(typeof s.fail_fast === 'boolean' ? { fail_fast: s.fail_fast } : {}),
        ...(s.visibility === 'public' || s.visibility === 'hidden' || s.visibility === 'after_close'
          ? { visibility: s.visibility }
          : {}),
        cases: Array.isArray(s.cases)
          ? s.cases.filter((c) => c && typeof c === 'object').map((c) => readTestCase(c, false))
          : [],
      }));
  }
  if (Array.isArray(raw.cases)) {
    cfg.cases = raw.cases.filter((c) => c && typeof c === 'object').map((c) => readTestCase(c, true));
  }

  return cfg;
}

/**
 * Serializes OICodingConfig into a clean JSON-schema-compliant object with no empty optional keys.
 * Preserves both cases[] and subtasks[] when both are non-empty so validation can catch AMBIGUOUS_CASES.
 */
export function cleanCodingConfig(cfg: OICodingConfig): Record<string, unknown> {
  const out: Record<string, unknown> = {};

  if (cfg.judge_mode !== undefined) {
    out.judge_mode = cfg.judge_mode;
  }
  if (Array.isArray(cfg.allowed_languages) && cfg.allowed_languages.length > 0) {
    out.allowed_languages = cfg.allowed_languages;
  }
  if (typeof cfg.time_limit_ms === 'number' && Number.isFinite(cfg.time_limit_ms)) {
    out.time_limit_ms = cfg.time_limit_ms;
  }
  if (typeof cfg.memory_limit_mb === 'number' && Number.isFinite(cfg.memory_limit_mb)) {
    out.memory_limit_mb = cfg.memory_limit_mb;
  }
  if (typeof cfg.output_limit_kb === 'number' && cfg.output_limit_kb > 0) {
    out.output_limit_kb = cfg.output_limit_kb;
  }
  if (cfg.io_mode) {
    out.io_mode = cfg.io_mode;
  }
  if (cfg.io_mode === 'file') {
    if (cfg.input_filename !== undefined) out.input_filename = cfg.input_filename;
    if (cfg.output_filename !== undefined) out.output_filename = cfg.output_filename;
  }
  if (cfg.forbid_pragma_optimize) {
    out.forbid_pragma_optimize = true;
  }
  if (typeof cfg.compile_time_limit_ms === 'number' && cfg.compile_time_limit_ms > 0) {
    out.compile_time_limit_ms = cfg.compile_time_limit_ms;
  }
  if (typeof cfg.compile_memory_limit_mb === 'number' && cfg.compile_memory_limit_mb > 0) {
    out.compile_memory_limit_mb = cfg.compile_memory_limit_mb;
  }
  if (typeof cfg.batch_size === 'number' && cfg.batch_size > 0) {
    out.batch_size = cfg.batch_size;
  }
  if (cfg.extra_compile_files && cfg.extra_compile_files.length > 0) {
    out.extra_compile_files = cfg.extra_compile_files;
  }

  if ((cfg.judge_mode === 'standard' || cfg.judge_mode === undefined) && cfg.checker) {
    const c: Record<string, unknown> = { kind: cfg.checker.kind };
    if (cfg.checker.kind === 'float_tolerance') {
      if (typeof cfg.checker.abs_tol === 'number') c.abs_tol = cfg.checker.abs_tol;
      if (typeof cfg.checker.rel_tol === 'number') c.rel_tol = cfg.checker.rel_tol;
    } else if (cfg.checker.kind === 'custom_testlib') {
      if (cfg.checker.source_path) c.source_path = cfg.checker.source_path;
      if (cfg.checker.binary_path) c.binary_path = cfg.checker.binary_path;
      if (cfg.checker.language) c.language = cfg.checker.language;
      if (typeof cfg.checker.time_limit_ms === 'number' && cfg.checker.time_limit_ms > 0) {
        c.time_limit_ms = cfg.checker.time_limit_ms;
      }
      if (typeof cfg.checker.memory_limit_mb === 'number' && cfg.checker.memory_limit_mb > 0) {
        c.memory_limit_mb = cfg.checker.memory_limit_mb;
      }
    }
    out.checker = c;
  }

  if ((cfg.judge_mode === 'interactive' || cfg.judge_mode === undefined) && cfg.interactor) {
    const it: Record<string, unknown> = {};
    if (cfg.interactor.source_path) it.source_path = cfg.interactor.source_path;
    if (cfg.interactor.binary_path) it.binary_path = cfg.interactor.binary_path;
    if (cfg.interactor.language) it.language = cfg.interactor.language;
    if (typeof cfg.interactor.clock_limit_ms === 'number' && cfg.interactor.clock_limit_ms > 0) {
      it.clock_limit_ms = cfg.interactor.clock_limit_ms;
    }
    if (typeof cfg.interactor.grace_period_ms === 'number' && cfg.interactor.grace_period_ms > 0) {
      it.grace_period_ms = cfg.interactor.grace_period_ms;
    }
    if (typeof cfg.interactor.time_limit_ms === 'number' && cfg.interactor.time_limit_ms > 0) {
      it.time_limit_ms = cfg.interactor.time_limit_ms;
    }
    if (typeof cfg.interactor.memory_limit_mb === 'number' && cfg.interactor.memory_limit_mb > 0) {
      it.memory_limit_mb = cfg.interactor.memory_limit_mb;
    }
    if (typeof cfg.interactor.export_log === 'boolean') {
      it.export_log = cfg.interactor.export_log;
    }
    if (cfg.interactor.log_visibility) {
      it.log_visibility = cfg.interactor.log_visibility;
    }
    if (typeof cfg.interactor.max_log_bytes === 'number' && cfg.interactor.max_log_bytes > 0) {
      it.max_log_bytes = cfg.interactor.max_log_bytes;
    }
    out.interactor = it;
  }

  if (cfg.subtasks && cfg.subtasks.length > 0) {
    out.subtasks = cfg.subtasks.map((st) => {
      const sObj: Record<string, unknown> = {
        id: st.id,
        points: st.points,
        cases: st.cases.map((tc) => cleanTestCase(tc, false)),
      };
      if (st.label) sObj.label = st.label;
      if (st.scoring_mode) sObj.scoring_mode = st.scoring_mode;
      if (st.depends_on && st.depends_on.length > 0) sObj.depends_on = st.depends_on;
      if (typeof st.fail_fast === 'boolean') sObj.fail_fast = st.fail_fast;
      if (st.visibility) sObj.visibility = st.visibility;
      return sObj;
    });
  }

  if (cfg.cases && cfg.cases.length > 0) {
    out.cases = cfg.cases.map((tc) => cleanTestCase(tc, true));
  }

  return out;
}

// ---------- Dataset classification, referencing & auto-pairing ----------

export function classifyDatasetFile(filePath: string): DatasetFileRole {
  const lower = filePath.toLowerCase();
  if (lower.endsWith('.in')) return 'input';
  if (lower.endsWith('.out')) return 'output';
  if (/\.(cpp|cc|cxx|c|py)$/.test(lower)) return 'source';
  if (/\.(h|hpp)$/.test(lower)) return 'header';
  return 'other';
}

export function collectReferencedDatasetFiles(cfg: OICodingConfig): Set<string> {
  const refs = new Set<string>();
  if (cfg.checker?.source_path) refs.add(cfg.checker.source_path);
  if (cfg.checker?.binary_path) refs.add(cfg.checker.binary_path);
  if (cfg.interactor?.source_path) refs.add(cfg.interactor.source_path);
  if (cfg.interactor?.binary_path) refs.add(cfg.interactor.binary_path);
  for (const extra of cfg.extra_compile_files ?? []) {
    if (extra) refs.add(extra);
  }
  for (const tc of cfg.cases ?? []) {
    if (tc.input) refs.add(tc.input);
    if (tc.output) refs.add(tc.output);
  }
  for (const st of cfg.subtasks ?? []) {
    for (const tc of st.cases) {
      if (tc.input) refs.add(tc.input);
      if (tc.output) refs.add(tc.output);
    }
  }
  return refs;
}

export type DirectCaseData = Record<string, { input: string; output: string }>;

function casePaths(position: number) {
  const id = String(position);
  return { id, input: `cases/${id}.in`, output: `cases/${id}.out` };
}

/** Preview the descriptor without requiring the draft's files to be saved yet. */
export function describeCodingDataset(cfg: OICodingConfig) {
  const descriptor: Record<string, unknown> = {};
  if (cfg.cases?.length) {
    descriptor.cases = cfg.cases.map(({ points, visibility }) => ({
      points: points || 1,
      visibility: visibility || 'public',
    }));
  }
  if (cfg.subtasks?.length) {
    descriptor.subtasks = cfg.subtasks.map(({ cases, id, label, points, scoring_mode, depends_on, fail_fast, visibility = 'public' }) => {
      const overrides = cases.map((row) => row.visibility && row.visibility !== visibility ? row.visibility : '');
      return {
        id, label, points, count: cases.length, visibility, scoring_mode, depends_on, fail_fast,
        case_visibility: overrides.some(Boolean) ? overrides : undefined,
      };
    });
  }
  return JSON.stringify(descriptor, null, 2);
}

export function orderedCases(cfg: OICodingConfig): TestCaseSpec[] {
  return cfg.subtasks?.length ? cfg.subtasks.flatMap((st) => st.cases) : cfg.cases ?? [];
}

function isCaseAtPosition(row: TestCaseSpec | Record<string, unknown>, position: number): boolean {
  const expected = casePaths(position);
  return row.id === expected.id && row.input === expected.input && row.output === expected.output;
}

export function hasCanonicalCases(cfg: OICodingConfig): boolean {
  if (cfg.subtasks?.length && cfg.cases?.length) return false;
  return orderedCases(cfg).every((tc, i) => isCaseAtPosition(tc, i + 1));
}

// Only the visual editor emits a blank ID for an explicit insertion. Existing
// IDs identify the source position until this operation has renumbered all rows.
export function reindexCodingCases(raw: Record<string, unknown>, directData: DirectCaseData) {
  const sources: number[] = [];
  const next: DirectCaseData = {};
  const reindex = (rows: Record<string, unknown>[]) => {
    let result = rows;
    rows.forEach((row, index) => {
      if (typeof row?.id !== 'string' || typeof row.input !== 'string') return;
      sources.push(Number(row.id));
      const paths = casePaths(sources.length);
      const data = row.id === '' ? { input: '', output: '' } : directData[row.input];
      if (data) next[paths.input] = data;
      if (row.id !== paths.id || row.input !== paths.input || row.output !== paths.output) {
        if (result === rows) result = rows.slice();
        result[index] = { ...row, ...paths };
      }
    });
    return result;
  };

  let config = raw;
  if (Array.isArray(raw.subtasks) && raw.subtasks.length) {
    const groups = raw.subtasks;
    let subtasks = groups;
    groups.forEach((group, index) => {
      if (!Array.isArray(group?.cases)) return;
      const cases = reindex(group.cases);
      if (cases !== group.cases) {
        if (subtasks === groups) subtasks = groups.slice();
        subtasks[index] = { ...group, cases };
      }
    });
    if (subtasks !== groups) config = { ...raw, subtasks };
  } else if (Array.isArray(raw.cases)) {
    const cases = reindex(raw.cases);
    if (cases !== raw.cases) config = { ...raw, cases };
  }
  return { config, directData: next, sources };
}

function hasCanonicalSavedCases(groups: Record<string, unknown>[], flat: Record<string, unknown>[]) {
  if (!groups.length) return flat.every((row, i) => row && isCaseAtPosition(row, i + 1));
  if (flat.length) return false;
  let position = 0;
  return groups.every((group) => Array.isArray(group?.cases) &&
    group.cases.every((row) => row && isCaseAtPosition(row, ++position)));
}

// PATCH replaces draft_config. Use persisted siblings and parent metadata;
// only append a row when the persisted pair order does not need a remap.
export function draftWithDirectCase(
  saved: Record<string, unknown>,
  current: Record<string, unknown>,
  input: string,
): Record<string, unknown> | null {
  const flat: Record<string, unknown>[] = Array.isArray(saved.cases) ? saved.cases : [];
  const groups: Record<string, unknown>[] = Array.isArray(saved.subtasks) ? saved.subtasks : [];
  if (!hasCanonicalSavedCases(groups, flat)) return null;

  const currentGroups: Record<string, unknown>[] = Array.isArray(current.subtasks) ? current.subtasks : [];
  const currentFlat: Record<string, unknown>[] = Array.isArray(current.cases) ? current.cases : [];
  if (currentGroups.length && currentFlat.length) return null;

  let position = 0;
  let canonicalPrefix = true;
  let selected: Record<string, unknown> | undefined;
  let group: Record<string, unknown> | undefined;
  for (const parent of currentGroups.length ? currentGroups : [undefined]) {
    const rows = parent ? parent.cases : currentFlat;
    if (!Array.isArray(rows)) continue;
    for (const row of rows) {
      if (!selected) {
        position++;
        canonicalPrefix &&= Boolean(row && isCaseAtPosition(row, position));
      }
      if (row?.input === input) {
        if (selected || !canonicalPrefix) return null;
        selected = row;
        group = parent;
      }
    }
  }
  if (!selected) return null;
  if (group ? flat.length : groups.length) return null;

  let parentIndex = -1;
  let parent: Record<string, unknown> | undefined;
  if (group) {
    const id = group.id;
    if (typeof id !== 'string' || !id.trim() || currentGroups.some((other) => other !== group && other?.id === id)) {
      return null;
    }
    parentIndex = groups.findIndex((other) => other?.id === id);
    parent = groups[parentIndex];
    if (groups.some((other, index) => index !== parentIndex && other?.id === id)) return null;
  }
  const existing = parent ? parent.cases : group ? [] : flat;
  if (!Array.isArray(existing)) return null;
  const id = selected.id;
  const index = existing.findIndex((row) => row?.id === id);
  const cases = existing.slice();
  if (index === -1) {
    cases.push(selected);
  } else {
    const row = { ...existing[index], ...selected };
    // Omission of a known optional setting in the current row clears it. Other
    // original fields survive even if an editor did not include them in its view.
    if (!('visibility' in selected)) delete row.visibility;
    if (!group && !('points' in selected)) delete row.points;
    cases[index] = row;
  }

  if (!group) return hasCanonicalSavedCases(groups, cases) ? { ...saved, cases } : null;

  const subtasks = groups.slice();
  subtasks[parentIndex >= 0 ? parentIndex : subtasks.length] = parent
    ? { ...parent, cases }
    : { id: group.id, points: group.points, cases };
  return hasCanonicalSavedCases(subtasks, flat) ? { ...saved, subtasks } : null;
}

// Validation sees every referenced pair; saving only needs pairs changed since loading.
export function* directCaseFiles(
  referenced: ReadonlySet<string>,
  directData: DirectCaseData,
  baseline?: DirectCaseData,
) {
  for (const inputPath in directData) {
    if (!referenced.has(inputPath)) continue;
    const outputPath = `${inputPath.slice(0, -3)}.out`;
    if (!referenced.has(outputPath)) continue;
    const data = directData[inputPath];
    const original = baseline?.[inputPath];
    if (original?.input !== data.input) yield { path: inputPath, content: data.input };
    if (original?.output !== data.output) yield { path: outputPath, content: data.output };
  }
}

export function computeCodingTotalPoints(cfg: OICodingConfig): number {
  if (cfg.subtasks && cfg.subtasks.length > 0) {
    return cfg.subtasks.reduce((sum, st) => sum + (Number(st.points) || 0), 0);
  }
  if (cfg.cases && cfg.cases.length > 0) {
    return cfg.cases.reduce((sum, tc) => sum + (typeof tc.points === 'number' && tc.points > 0 ? tc.points : 1), 0);
  }
  return 0;
}

// Show pending file moves without modifying the persisted manifest.
export function projectCaseFiles(files: readonly DatasetSummaryFile[], sources?: readonly number[] | null) {
  if (!sources) return files;
  const originals = new Map(files.map((file) => [file.path, file]));
  const projected = files.filter((file) => !file.path.startsWith('cases/'));
  sources.forEach((source, index) => {
    if (source === 0) return;
    for (const ext of ['in', 'out']) {
      const file = originals.get(`cases/${source}.${ext}`);
      if (file) projected.push({ ...file, path: `cases/${index + 1}.${ext}` });
    }
  });
  return projected;
}

function casePairCount(files: Iterable<string>): number {
  const paths = new Set<string>();
  for (const path of files) {
    if (!/^cases(?:\/|$)/i.test(path) && !/\.(in|out|ans)$/i.test(path)) continue;
    if (!/^cases\/[1-9]\d*\.(in|out)$/.test(path) || paths.has(path)) return -1;
    paths.add(path);
  }
  const count = paths.size / 2;
  if (!Number.isInteger(count)) return -1;
  for (let i = 1; i <= count; i++) {
    const { input, output } = casePaths(i);
    if (!paths.has(input) || !paths.has(output)) return -1;
  }
  return count;
}

type AddSemanticIssue = (
  path: string,
  code: string,
  severity: 'error' | 'warning',
  messageZh: string,
  messageEn: string,
) => void;

function isSafeSimpleFilename(name: string | undefined): boolean {
  const trimmed = (name ?? '').trim();
  if (!trimmed || trimmed === '.' || trimmed === '..') {
    return false;
  }
  return !/[\\/]/.test(trimmed);
}

function normalizeSafeRelPath(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith('/') || trimmed.startsWith('\\') || /^[A-Za-z]:[\\/]/.test(trimmed)) {
    return null;
  }
  const slashed = trimmed.replace(/\\/g, '/');
  const rawSegs = slashed.split('/');
  if (rawSegs.some((seg) => seg === '..')) {
    return null;
  }
  const cleanSegs = rawSegs.filter((seg) => seg !== '' && seg !== '.');
  if (cleanSegs.length === 0) return null;
  return cleanSegs.join('/');
}

function checkDatasetPathExists(
  diagPath: string,
  relPath: string,
  fileSet: ReadonlySet<string>,
  add: AddSemanticIssue,
  labelZh: string,
  labelEn: string,
): void {
  const clean = normalizeSafeRelPath(relPath);
  if (!clean) {
    add(
      diagPath,
      'INVALID_DATASET_PATH',
      'error',
      `${labelZh}路径不合法，必须为数据包内的相对路径`,
      `${labelEn} path must be a valid relative path inside the dataset`,
    );
    return;
  }
  if (!fileSet.has(clean) && !fileSet.has(relPath.trim())) {
    add(
      diagPath,
      'MISSING_DATASET_FILE',
      'error',
      `数据包中未找到${labelZh} "${clean}"`,
      `${labelEn} "${clean}" not found in dataset`,
    );
  }
}

function validateHelperExecutable(
  prefix: 'checker' | 'interactor',
  spec: { source_path?: string; binary_path?: string } | undefined,
  fileSet: ReadonlySet<string>,
  add: AddSemanticIssue,
): void {
  const isChecker = prefix === 'checker';
  const zhRole = isChecker ? '自定义比较器' : '交互器';
  const enRole = isChecker ? 'Custom testlib checker' : 'Interactor';

  if (!spec) {
    add(
      prefix,
      isChecker ? 'MISSING_CHECKER' : 'MISSING_INTERACTOR',
      'error',
      isChecker ? '自定义特殊比较器模式必须配置比较器' : '交互题必须配置交互器',
      isChecker
        ? 'Custom testlib mode requires checker configuration'
        : 'Interactive mode requires interactor configuration',
    );
    return;
  }

  const src = spec.source_path?.trim() ?? '';
  const bin = spec.binary_path?.trim() ?? '';
  const hasSrc = src.length > 0;
  const hasBin = bin.length > 0;
  if (hasSrc === hasBin) {
    add(
      prefix,
      isChecker ? 'INVALID_CHECKER_SOURCE' : 'INVALID_INTERACTOR_SOURCE',
      'error',
      `${zhRole}须且仅须指定源码路径或预编译二进制路径之一`,
      `${enRole} requires exactly one of ${prefix}.source_path or ${prefix}.binary_path`,
    );
    return;
  }

  if (hasSrc) {
    checkDatasetPathExists(
      `${prefix}.source_path`,
      src,
      fileSet,
      add,
      `${zhRole}源码`,
      `${enRole} source`,
    );
  } else {
    checkDatasetPathExists(
      `${prefix}.binary_path`,
      bin,
      fileSet,
      add,
      `${zhRole}预编译二进制`,
      `${enRole} binary`,
    );
  }
}

/**
 * Mirrors plugins/oi_coding/config.go semantic rules for immediate client-side guidance
 * before clicking Publish (server-side ValidateProblem remains authoritative).
 */
export function checkCodingSemantics(
  cfg: OICodingConfig,
  files: readonly DatasetSummaryFile[],
  directFiles: Iterable<{ path: string }> = [],
): CodingSemanticIssue[] {
  const issues: CodingSemanticIssue[] = [];
  const fileSet = new Set(files.map((f) => f.path));
  for (const file of directFiles) fileSet.add(file.path);

  const add: AddSemanticIssue = (path, code, severity, messageZh, messageEn) => {
    issues.push({ path, code, severity, messageZh, messageEn });
  };

  // Required fields & numeric ranges.
  if (cfg.judge_mode !== 'standard' && cfg.judge_mode !== 'interactive') {
    add(
      'judge_mode',
      'INVALID_JUDGE_MODE',
      'error',
      '评测模式必须为传统题或交互题',
      'judge_mode must be "standard" or "interactive"',
    );
  }

  if (!Array.isArray(cfg.allowed_languages) || cfg.allowed_languages.length === 0) {
    add(
      'allowed_languages',
      'EMPTY_LANGUAGES',
      'error',
      '至少需要配置一种允许提交的编程语言',
      'allowed_languages must contain at least one language',
    );
  } else {
    const seenLang = new Set<string>();
    cfg.allowed_languages.forEach((lang, idx) => {
      const trimmed = lang.trim();
      if (!trimmed) {
        add(
          `allowed_languages[${idx}]`,
          'BLANK_LANGUAGE',
          'error',
          '编程语言标识不能为空白',
          'Language identifier must not be blank',
        );
        return;
      }
      if (seenLang.has(trimmed)) {
        add(
          `allowed_languages[${idx}]`,
          'DUPLICATE_LANGUAGE',
          'error',
          `存在重复的编程语言 "${trimmed}"`,
          `Duplicate language "${trimmed}"`,
        );
        return;
      }
      seenLang.add(trimmed);
    });
  }

  if (
    typeof cfg.time_limit_ms !== 'number' ||
    !Number.isFinite(cfg.time_limit_ms) ||
    cfg.time_limit_ms < 100 ||
    cfg.time_limit_ms > 60_000
  ) {
    add(
      'time_limit_ms',
      'INVALID_TIME_LIMIT',
      'error',
      '时间限制必须在 100 至 60000 毫秒之间',
      'time_limit_ms must be between 100 and 60000',
    );
  }

  if (
    typeof cfg.memory_limit_mb !== 'number' ||
    !Number.isFinite(cfg.memory_limit_mb) ||
    cfg.memory_limit_mb < 16 ||
    cfg.memory_limit_mb > 4096
  ) {
    add(
      'memory_limit_mb',
      'INVALID_MEMORY_LIMIT',
      'error',
      '内存限制必须在 16 至 4096 兆字节之间',
      'memory_limit_mb must be between 16 and 4096',
    );
  }

  if (
    cfg.output_limit_kb !== undefined &&
    cfg.output_limit_kb !== 0 &&
    (cfg.output_limit_kb < 64 || cfg.output_limit_kb > 262_144)
  ) {
    add(
      'output_limit_kb',
      'INVALID_OUTPUT_LIMIT',
      'error',
      '输出上限必须在 64 至 262144 千字节之间',
      'output_limit_kb must be between 64 and 262144',
    );
  }

  if (
    cfg.compile_time_limit_ms !== undefined &&
    cfg.compile_time_limit_ms !== 0 &&
    (cfg.compile_time_limit_ms < 1000 || cfg.compile_time_limit_ms > 60_000)
  ) {
    add(
      'compile_time_limit_ms',
      'INVALID_COMPILE_TIME_LIMIT',
      'error',
      '编译限时必须在 1000 至 60000 毫秒之间',
      'compile_time_limit_ms must be between 1000 and 60000',
    );
  }

  if (
    cfg.compile_memory_limit_mb !== undefined &&
    cfg.compile_memory_limit_mb !== 0 &&
    (cfg.compile_memory_limit_mb < 128 || cfg.compile_memory_limit_mb > 4096)
  ) {
    add(
      'compile_memory_limit_mb',
      'INVALID_COMPILE_MEMORY_LIMIT',
      'error',
      '编译内存限制必须在 128 至 4096 兆字节之间',
      'compile_memory_limit_mb must be between 128 and 4096',
    );
  }

  if (cfg.batch_size !== undefined && (cfg.batch_size < 1 || cfg.batch_size > 256)) {
    add(
      'batch_size',
      'INVALID_BATCH_SIZE',
      'error',
      '评测批大小必须在 1 至 256 之间',
      'batch_size must be between 1 and 256',
    );
  }

  // I/O mode policy.
  const ioMode = cfg.io_mode ?? 'stdio';
  if (ioMode === 'file') {
    if (cfg.judge_mode === 'interactive') {
      add(
        'io_mode',
        'INVALID_IO_MODE',
        'error',
        '交互题仅支持标准输入输出模式',
        'Interactive mode requires standard I/O (stdio)',
      );
    }
    if (!isSafeSimpleFilename(cfg.input_filename)) {
      add(
        'input_filename',
        'INVALID_FILENAME',
        'error',
        '文件读写模式需要有效的单层输入文件名',
        'File I/O mode requires a safe single-level input filename',
      );
    }
    if (!isSafeSimpleFilename(cfg.output_filename)) {
      add(
        'output_filename',
        'INVALID_FILENAME',
        'error',
        '文件读写模式需要有效的单层输出文件名',
        'File I/O mode requires a safe single-level output filename',
      );
    }
    if (cfg.input_filename?.trim() && cfg.input_filename.trim() === cfg.output_filename?.trim()) {
      add(
        'output_filename',
        'DUPLICATE_FILENAME',
        'error',
        '输入文件名与输出文件名不能相同',
        'Input filename and output filename must be distinct',
      );
    }
  } else if (ioMode !== 'stdio') {
    add(
      'io_mode',
      'INVALID_IO_MODE',
      'error',
      '读写方式必须为标准输入输出或文件读写',
      'io_mode must be "stdio" or "file"',
    );
  }

  // Extra compile files existence.
  (cfg.extra_compile_files ?? []).forEach((extra, idx) => {
    checkDatasetPathExists(
      `extra_compile_files[${idx}]`,
      extra,
      fileSet,
      add,
      '额外编译文件',
      'Extra compile file',
    );
  });

  // Checker (standard) or Interactor (interactive).
  if (cfg.judge_mode === 'standard') {
    const kind = cfg.checker?.kind ?? 'token_ignore_ws';
    if (kind === 'token_ignore_ws' || kind === 'strict_bytes' || kind === 'float_tolerance') {
      if (
        cfg.checker &&
        ((typeof cfg.checker.abs_tol === 'number' && cfg.checker.abs_tol < 0) ||
          (typeof cfg.checker.rel_tol === 'number' && cfg.checker.rel_tol < 0))
      ) {
        add(
          'checker',
          'INVALID_CHECKER_TOLERANCE',
          'error',
          '浮点数比较器容差必须为非负数',
          'Checker tolerances must be non-negative',
        );
      }
    } else if (kind === 'custom_testlib') {
      validateHelperExecutable('checker', cfg.checker, fileSet, add);
    } else {
      add(
        'checker.kind',
        'INVALID_CHECKER_KIND',
        'error',
        '不支持的输出比较器类型',
        `Unsupported checker kind "${String(kind)}"`,
      );
    }
  } else if (cfg.judge_mode === 'interactive') {
    validateHelperExecutable('interactor', cfg.interactor, fileSet, add);
    if (
      cfg.interactor?.clock_limit_ms !== undefined &&
      cfg.interactor.clock_limit_ms !== 0 &&
      (cfg.interactor.clock_limit_ms < 500 || cfg.interactor.clock_limit_ms > 60_000)
    ) {
      add(
        'interactor.clock_limit_ms',
        'INVALID_CLOCK_LIMIT',
        'error',
        '交互器墙钟超时必须在 500 至 60000 毫秒之间',
        'interactor.clock_limit_ms must be between 500 and 60000',
      );
    }
  }

  // Cases[] vs Subtasks[].
  const hasCases = (cfg.cases?.length ?? 0) > 0;
  const hasSubtasks = (cfg.subtasks?.length ?? 0) > 0;
  if (hasCases && hasSubtasks) {
    add(
      'subtasks',
      'AMBIGUOUS_CASES',
      'error',
      '不能同时配置平铺测试点与子任务，请仅保留其一',
      'Specify either flat cases[] or grouped subtasks[], not both',
    );
  } else if (!hasCases && !hasSubtasks) {
    add(
      'cases',
      'NO_TEST_CASES',
      'error',
      '必须至少配置一个测试点或子任务',
      'Problem must define at least one test case in cases[] or subtasks[]',
    );
  }

  if (!hasCanonicalCases(cfg) || casePairCount(fileSet) < 0) {
    add('cases', 'INVALID_CASE_FORMAT', 'error',
      '不支持的测试数据格式：测试点须从 1 连续编号，使用 cases/1.in 和 cases/1.out 等成对文件。',
      'Unsupported test data format: use consecutive IDs starting at 1 and paired cases/1.in and cases/1.out files.');
  }

  const seenCaseIds = new Set<string>();

  const validateCaseEntry = (tc: TestCaseSpec, basePath: string, isFlat: boolean) => {
    const cid = tc.id.trim();
    if (!cid) {
      add(`${basePath}.id`, 'EMPTY_CASE_ID', 'error', '测试点标识不能为空', 'Case ID is required');
    } else if (seenCaseIds.has(cid)) {
      add(
        `${basePath}.id`,
        'DUPLICATE_CASE_ID',
        'error',
        `测试点标识 "${cid}" 重复`,
        `Duplicate case ID "${cid}"`,
      );
    } else {
      seenCaseIds.add(cid);
    }

    if (isFlat && typeof tc.points === 'number' && tc.points < 0) {
      add(
        `${basePath}.points`,
        'INVALID_POINTS',
        'error',
        '测试点分值必须大于 0',
        'Case points must be greater than 0',
      );
    }

    const inp = tc.input.trim();
    if (!inp) {
      add(
        `${basePath}.input`,
        'MISSING_INPUT',
        'error',
        '测试点必须指定输入文件路径',
        'Test case must specify an input file path',
      );
    } else {
      checkDatasetPathExists(`${basePath}.input`, inp, fileSet, add, '测试输入文件', 'Case input file');
    }

    const outp = tc.output?.trim() ?? '';
    if (outp) {
      checkDatasetPathExists(
        `${basePath}.output`,
        outp,
        fileSet,
        add,
        '测试输出文件',
        'Case output file',
      );
    } else {
      add(
        `${basePath}.output`,
        'MISSING_OUTPUT_PATH',
        'error',
        '每个测试点都必须指定标准输出文件',
        'Each case requires an output file path',
      );
    }
  };

  if (hasCases && cfg.cases) {
    cfg.cases.forEach((tc, i) => {
      validateCaseEntry(tc, `cases[${i}]`, true);
    });
  }

  if (hasSubtasks && cfg.subtasks) {
    const subtaskIdSet = new Set<string>();
    cfg.subtasks.forEach((st, i) => {
      const p = `subtasks[${i}]`;
      const sid = st.id.trim();
      if (!sid) {
        add(`${p}.id`, 'EMPTY_SUBTASK_ID', 'error', '子任务标识不能为空', 'Subtask ID is required');
      } else if (subtaskIdSet.has(sid)) {
        add(
          `${p}.id`,
          'DUPLICATE_SUBTASK_ID',
          'error',
          `子任务标识 "${sid}" 重复`,
          `Duplicate subtask ID "${sid}"`,
        );
      } else {
        subtaskIdSet.add(sid);
      }

      if (typeof st.points !== 'number' || !Number.isFinite(st.points) || st.points <= 0) {
        add(
          `${p}.points`,
          'INVALID_POINTS',
          'error',
          '子任务分值必须大于 0',
          'Subtask points must be greater than 0',
        );
      }

      if (!st.cases || st.cases.length === 0) {
        add(
          `${p}.cases`,
          'EMPTY_SUBTASK_CASES',
          'error',
          '每个子任务至少需要包含一个测试点',
          'Subtask must contain at least one test case',
        );
      } else {
        st.cases.forEach((tc, j) => {
          validateCaseEntry(tc, `${p}.cases[${j}]`, false);
        });
      }
    });

    // Subtask dependency checks and Kahn's cycle detection.
    const inDeg = new Map<string, number>();
    const adj = new Map<string, string[]>();
    subtaskIdSet.forEach((id) => {
      inDeg.set(id, 0);
      adj.set(id, []);
    });

    cfg.subtasks.forEach((st, i) => {
      const sid = st.id.trim();
      if (!sid) return;
      const seenDep = new Set<string>();
      (st.depends_on ?? []).forEach((rawDep, j) => {
        const dep = rawDep.trim();
        const dp = `subtasks[${i}].depends_on[${j}]`;
        if (!dep) {
          add(
            dp,
            'EMPTY_DEPENDENCY',
            'error',
            '前置依赖标识不能为空白',
            'depends_on entry must not be blank',
          );
          return;
        }
        if (dep === sid) {
          add(
            dp,
            'SELF_DEPENDENCY',
            'error',
            `子任务 "${sid}" 不能依赖自身`,
            `Subtask "${sid}" cannot depend on itself`,
          );
          return;
        }
        if (!subtaskIdSet.has(dep)) {
          add(
            dp,
            'UNKNOWN_DEPENDENCY',
            'error',
            `子任务 "${sid}" 依赖了不存在的子任务 "${dep}"`,
            `Subtask "${sid}" depends on unknown subtask "${dep}"`,
          );
          return;
        }
        if (seenDep.has(dep)) return;
        seenDep.add(dep);
        adj.get(dep)!.push(sid);
        inDeg.set(sid, (inDeg.get(sid) ?? 0) + 1);
      });
    });

    const q: string[] = [];
    inDeg.forEach((deg, id) => {
      if (deg === 0) q.push(id);
    });
    let visited = 0;
    while (q.length > 0) {
      const cur = q.shift()!;
      visited++;
      for (const nxt of adj.get(cur) ?? []) {
        const nd = (inDeg.get(nxt) ?? 1) - 1;
        inDeg.set(nxt, nd);
        if (nd === 0) q.push(nxt);
      }
    }
    if (visited !== subtaskIdSet.size) {
      add(
        'subtasks',
        'SUBTASK_DEPENDENCY_CYCLE',
        'error',
        '子任务依赖关系存在循环，请解除环路',
        'Subtask depends_on graph contains a cycle',
      );
    }
  }

  // Non-blocking warnings.
  const total = computeCodingTotalPoints(cfg);
  if (total > 0 && total !== 100) {
    add(
      'points',
      'NON_100_POINTS',
      'warning',
      `当前配置总分为 ${total} 分（常规编程题建议设为 100 分）`,
      `Current total points is ${total} (100 is recommended for standard coding problems)`,
    );
  }

  if (files.length > 0) {
    const referenced = collectReferencedDatasetFiles(cfg);
    const unreferencedCount = files.filter((f) => !referenced.has(f.path)).length;
    if (unreferencedCount > 0) {
      add(
        'dataset',
        'UNREFERENCED_FILES',
        'warning',
        `数据包中存在 ${unreferencedCount} 个未被引用的文件`,
        `${unreferencedCount} file(s) in the dataset are not referenced by the configuration`,
      );
    }
  }

  return issues;
}
