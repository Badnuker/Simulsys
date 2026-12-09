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
  judge_mode: JudgeMode;
  allowed_languages: string[];
  time_limit_ms: number;
  memory_limit_mb: number;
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

export interface SamplePair {
  id: string;
  input: string;
  output: string;
  explanation?: string;
}

export interface StructuredStatement {
  background: string;
  description: string;
  inputFormat: string;
  outputFormat: string;
  samples: SamplePair[];
  constraintsAndHints: string;
}

export type DatasetFileRole = 'input' | 'output' | 'source' | 'header' | 'other';

export interface AutoPairedCase {
  id: string;
  input: string;
  output?: string;
  subtaskHint?: string;
}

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
];

export function isCodingPlugin(pluginId: string | undefined): boolean {
  return pluginId === 'plugin.oi_coding';
}

/**
 * Normalizes a raw draft_config record into a typed OICodingConfig with safe defaults
 * for visual editing while preserving valid schema fields.
 */
export function readCodingConfig(raw: Record<string, unknown>): OICodingConfig {
  const judgeMode: JudgeMode = raw.judge_mode === 'interactive' ? 'interactive' : 'standard';
  const allowedLanguages = Array.isArray(raw.allowed_languages)
    ? raw.allowed_languages.map((v) => String(v)).filter(Boolean)
    : [];
  const timeLimitMs = typeof raw.time_limit_ms === 'number' ? raw.time_limit_ms : 1000;
  const memoryLimitMb = typeof raw.memory_limit_mb === 'number' ? raw.memory_limit_mb : 256;
  const ioMode: IOMode = raw.io_mode === 'file' ? 'file' : 'stdio';

  const cfg: OICodingConfig = {
    judge_mode: judgeMode,
    allowed_languages: allowedLanguages,
    time_limit_ms: timeLimitMs,
    memory_limit_mb: memoryLimitMb,
    io_mode: ioMode,
  };

  if (typeof raw.output_limit_kb === 'number') cfg.output_limit_kb = raw.output_limit_kb;
  if (ioMode === 'file') {
    if (typeof raw.input_filename === 'string') cfg.input_filename = raw.input_filename;
    if (typeof raw.output_filename === 'string') cfg.output_filename = raw.output_filename;
  }
  if (typeof raw.forbid_pragma_optimize === 'boolean') {
    cfg.forbid_pragma_optimize = raw.forbid_pragma_optimize;
  }
  if (typeof raw.compile_time_limit_ms === 'number') {
    cfg.compile_time_limit_ms = raw.compile_time_limit_ms;
  }
  if (typeof raw.compile_memory_limit_mb === 'number') {
    cfg.compile_memory_limit_mb = raw.compile_memory_limit_mb;
  }
  if (typeof raw.batch_size === 'number') cfg.batch_size = raw.batch_size;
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
      ...(typeof c.abs_tol === 'number' ? { abs_tol: c.abs_tol } : {}),
      ...(typeof c.rel_tol === 'number' ? { rel_tol: c.rel_tol } : {}),
      ...(typeof c.source_path === 'string' && c.source_path ? { source_path: c.source_path } : {}),
      ...(typeof c.binary_path === 'string' && c.binary_path ? { binary_path: c.binary_path } : {}),
      ...(typeof c.language === 'string' && c.language ? { language: c.language } : {}),
      ...(typeof c.time_limit_ms === 'number' ? { time_limit_ms: c.time_limit_ms } : {}),
      ...(typeof c.memory_limit_mb === 'number' ? { memory_limit_mb: c.memory_limit_mb } : {}),
    };
  }
  if (raw.interactor && typeof raw.interactor === 'object' && !Array.isArray(raw.interactor)) {
    const it = raw.interactor as Record<string, unknown>;
    cfg.interactor = {
      ...(typeof it.source_path === 'string' && it.source_path ? { source_path: it.source_path } : {}),
      ...(typeof it.binary_path === 'string' && it.binary_path ? { binary_path: it.binary_path } : {}),
      ...(typeof it.language === 'string' && it.language ? { language: it.language } : {}),
      ...(typeof it.clock_limit_ms === 'number' ? { clock_limit_ms: it.clock_limit_ms } : {}),
      ...(typeof it.grace_period_ms === 'number' ? { grace_period_ms: it.grace_period_ms } : {}),
      ...(typeof it.time_limit_ms === 'number' ? { time_limit_ms: it.time_limit_ms } : {}),
      ...(typeof it.memory_limit_mb === 'number' ? { memory_limit_mb: it.memory_limit_mb } : {}),
      ...(typeof it.export_log === 'boolean' ? { export_log: it.export_log } : {}),
      ...(it.log_visibility === 'public' ||
      it.log_visibility === 'hidden' ||
      it.log_visibility === 'after_close'
        ? { log_visibility: it.log_visibility }
        : {}),
      ...(typeof it.max_log_bytes === 'number' ? { max_log_bytes: it.max_log_bytes } : {}),
    };
  }
  if (Array.isArray(raw.subtasks)) {
    cfg.subtasks = raw.subtasks
      .filter((s): s is Record<string, unknown> => Boolean(s && typeof s === 'object'))
      .map((s) => ({
        id: typeof s.id === 'string' ? s.id : '',
        ...(typeof s.label === 'string' && s.label ? { label: s.label } : {}),
        points: typeof s.points === 'number' ? s.points : 10,
        scoring_mode: s.scoring_mode === 'sum' ? 'sum' : 'min',
        ...(Array.isArray(s.depends_on) && s.depends_on.length > 0
          ? { depends_on: s.depends_on.map(String) }
          : {}),
        ...(typeof s.fail_fast === 'boolean' ? { fail_fast: s.fail_fast } : {}),
        ...(s.visibility === 'public' || s.visibility === 'hidden' || s.visibility === 'after_close'
          ? { visibility: s.visibility }
          : {}),
        cases: Array.isArray(s.cases)
          ? s.cases
              .filter((c): c is Record<string, unknown> => Boolean(c && typeof c === 'object'))
              .map((c) => ({
                id: typeof c.id === 'string' ? c.id : '',
                input: typeof c.input === 'string' ? c.input : '',
                ...(typeof c.output === 'string' && c.output ? { output: c.output } : {}),
                ...(c.visibility === 'public' ||
                c.visibility === 'hidden' ||
                c.visibility === 'after_close'
                  ? { visibility: c.visibility }
                  : {}),
              }))
          : [],
      }));
  } else if (Array.isArray(raw.cases)) {
    cfg.cases = raw.cases
      .filter((c): c is Record<string, unknown> => Boolean(c && typeof c === 'object'))
      .map((c) => ({
        id: typeof c.id === 'string' ? c.id : '',
        input: typeof c.input === 'string' ? c.input : '',
        ...(typeof c.output === 'string' && c.output ? { output: c.output } : {}),
        ...(typeof c.points === 'number' ? { points: c.points } : {}),
        ...(c.visibility === 'public' || c.visibility === 'hidden' || c.visibility === 'after_close'
          ? { visibility: c.visibility }
          : {}),
      }));
  }

  return cfg;
}

/**
 * Serializes OICodingConfig into a clean JSON-schema-compliant object with no empty optional keys.
 */
export function cleanCodingConfig(cfg: OICodingConfig): Record<string, unknown> {
  const out: Record<string, unknown> = {
    judge_mode: cfg.judge_mode,
    allowed_languages: cfg.allowed_languages,
    time_limit_ms: cfg.time_limit_ms,
    memory_limit_mb: cfg.memory_limit_mb,
  };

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

  if (cfg.judge_mode === 'standard' && cfg.checker) {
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

  if (cfg.judge_mode === 'interactive' && cfg.interactor) {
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
        cases: st.cases.map((tc) => ({
          id: tc.id,
          input: tc.input,
          ...(tc.output ? { output: tc.output } : {}),
          ...(tc.visibility ? { visibility: tc.visibility } : {}),
        })),
      };
      if (st.label) sObj.label = st.label;
      if (st.scoring_mode) sObj.scoring_mode = st.scoring_mode;
      if (st.depends_on && st.depends_on.length > 0) sObj.depends_on = st.depends_on;
      if (typeof st.fail_fast === 'boolean') sObj.fail_fast = st.fail_fast;
      if (st.visibility) sObj.visibility = st.visibility;
      return sObj;
    });
  } else if (cfg.cases && cfg.cases.length > 0) {
    out.cases = cfg.cases.map((tc) => ({
      id: tc.id,
      input: tc.input,
      ...(tc.output ? { output: tc.output } : {}),
      ...(typeof tc.points === 'number' && tc.points > 0 ? { points: tc.points } : {}),
      ...(tc.visibility ? { visibility: tc.visibility } : {}),
    }));
  }

  return out;
}

// ---------- LibreOJ Structured Statement <-> Markdown ----------

export function composeStructuredStatement(
  s: StructuredStatement,
  locale: 'zh-CN' | 'en-US' = 'zh-CN',
): string {
  const zh = locale === 'zh-CN';
  const parts: string[] = [];

  if (s.background.trim()) {
    parts.push(`## ${zh ? '题目背景' : 'Background'}\n\n${s.background.trim()}`);
  }
  if (s.description.trim()) {
    parts.push(`## ${zh ? '题目描述' : 'Problem Description'}\n\n${s.description.trim()}`);
  }
  if (s.inputFormat.trim()) {
    parts.push(`## ${zh ? '输入格式' : 'Input Format'}\n\n${s.inputFormat.trim()}`);
  }
  if (s.outputFormat.trim()) {
    parts.push(`## ${zh ? '输出格式' : 'Output Format'}\n\n${s.outputFormat.trim()}`);
  }

  s.samples.forEach((sample, idx) => {
    const num = idx + 1;
    const hSample = zh ? `样例 #${num}` : `Sample #${num}`;
    const hIn = zh ? `样例输入 #${num}` : `Sample Input #${num}`;
    const hOut = zh ? `样例输出 #${num}` : `Sample Output #${num}`;
    const hExpl = zh ? `样例解释 #${num}` : `Explanation #${num}`;
    let block = `## ${hSample}\n\n### ${hIn}\n\n\`\`\`text\n${sample.input}\n\`\`\`\n\n### ${hOut}\n\n\`\`\`text\n${sample.output}\n\`\`\``;
    if (sample.explanation?.trim()) {
      block += `\n\n### ${hExpl}\n\n${sample.explanation.trim()}`;
    }
    parts.push(block);
  });

  if (s.constraintsAndHints.trim()) {
    parts.push(`## ${zh ? '数据范围与提示' : 'Constraints and Hints'}\n\n${s.constraintsAndHints.trim()}`);
  }

  return parts.join('\n\n');
}

export function parseStructuredStatement(md: string): StructuredStatement {
  const result: StructuredStatement = {
    background: '',
    description: '',
    inputFormat: '',
    outputFormat: '',
    samples: [],
    constraintsAndHints: '',
  };

  const trimmed = md.trim();
  if (!trimmed) return result;

  const sections = trimmed.split(/^##\s+/m);
  if (sections.length <= 1) {
    result.description = trimmed;
    return result;
  }

  const preamble = sections[0].trim();
  if (preamble) {
    result.description = preamble;
  }

  for (let i = 1; i < sections.length; i++) {
    const chunk = sections[i];
    const nl = chunk.indexOf('\n');
    const heading = (nl >= 0 ? chunk.slice(0, nl) : chunk).trim();
    const headingLower = heading.toLowerCase();
    const body = (nl >= 0 ? chunk.slice(nl + 1) : '').trim();

    if (heading.includes('背景') || headingLower.includes('background')) {
      result.background = body;
    } else if (heading.includes('描述') || headingLower.includes('description')) {
      result.description = [result.description, body].filter(Boolean).join('\n\n');
    } else if (heading.includes('输入格式') || headingLower.startsWith('input')) {
      result.inputFormat = body;
    } else if (heading.includes('输出格式') || headingLower.startsWith('output')) {
      result.outputFormat = body;
    } else if (heading.includes('样例') || headingLower.startsWith('sample')) {
      const codeBlocks = Array.from(body.matchAll(/```[^\n]*\n([\s\S]*?)```/g)).map((m) =>
        m[1].replace(/\n$/, ''),
      );
      const explMatch = body.match(/###\s*(?:样例解释|Explanation)[^\n]*\n+([\s\S]*)$/i);
      result.samples.push({
        id: `sample-${result.samples.length + 1}`,
        input: codeBlocks[0] ?? '',
        output: codeBlocks[1] ?? '',
        explanation: explMatch ? explMatch[1].trim() : '',
      });
    } else if (
      heading.includes('数据范围') ||
      heading.includes('提示') ||
      headingLower.includes('constraint') ||
      headingLower.includes('hint')
    ) {
      result.constraintsAndHints = body;
    } else {
      result.description = [result.description, `## ${heading}\n\n${body}`].filter(Boolean).join('\n\n');
    }
  }

  return result;
}

// ---------- Dataset classification, referencing & auto-pairing ----------

export function classifyDatasetFile(filePath: string): DatasetFileRole {
  const lower = filePath.toLowerCase();
  if (lower.endsWith('.in')) return 'input';
  if (lower.endsWith('.out') || lower.endsWith('.ans')) return 'output';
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

export function computeCodingTotalPoints(cfg: OICodingConfig): number {
  if (cfg.subtasks && cfg.subtasks.length > 0) {
    return cfg.subtasks.reduce((sum, st) => sum + (Number(st.points) || 0), 0);
  }
  if (cfg.cases && cfg.cases.length > 0) {
    return cfg.cases.reduce((sum, tc) => sum + (typeof tc.points === 'number' && tc.points > 0 ? tc.points : 1), 0);
  }
  return 0;
}

export function autoPairDatasetFiles(files: readonly DatasetSummaryFile[]): AutoPairedCase[] {
  const pathSet = new Set(files.map((f) => f.path));
  const paired: AutoPairedCase[] = [];

  for (const f of files) {
    if (!f.path.toLowerCase().endsWith('.in')) continue;
    const stem = f.path.slice(0, -3);
    const outCand = [`${stem}.out`, `${stem}.ans`].find((cand) => pathSet.has(cand));
    const baseName = stem.split('/').pop() || stem;
    const subMatch = f.path.match(/sub(?:task)?[_-]?(\d+)/i);
    paired.push({
      id: baseName.replace(/[^a-zA-Z0-9_-]/g, '_'),
      input: f.path,
      output: outCand,
      subtaskHint: subMatch ? `sub${subMatch[1]}` : undefined,
    });
  }

  return paired.sort((a, b) => a.input.localeCompare(b.input, undefined, { numeric: true }));
}

/**
 * Mirrors plugins/oi_coding/config.go semantic rules for immediate client-side guidance
 * before clicking Publish (server-side ValidateProblem remains authoritative).
 */
export function checkCodingSemantics(
  cfg: OICodingConfig,
  files: readonly DatasetSummaryFile[],
): CodingSemanticIssue[] {
  const issues: CodingSemanticIssue[] = [];
  const fileSet = new Set(files.map((f) => f.path));

  const add = (
    path: string,
    code: string,
    severity: 'error' | 'warning',
    messageZh: string,
    messageEn: string,
  ) => issues.push({ path, code, severity, messageZh, messageEn });

  if (cfg.io_mode === 'file') {
    if (cfg.judge_mode === 'interactive') {
      add(
        'io_mode',
        'INVALID_IO_MODE',
        'error',
        '交互题仅支持标准输入输出模式',
        'Interactive mode requires standard I/O (stdio)',
      );
    }
    if (!cfg.input_filename?.trim() || /[\\/]/.test(cfg.input_filename)) {
      add(
        'input_filename',
        'INVALID_FILENAME',
        'error',
        '文件读写模式需要有效的单层输入文件名',
        'File I/O mode requires a safe single-level input filename',
      );
    }
    if (!cfg.output_filename?.trim() || /[\\/]/.test(cfg.output_filename)) {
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
  }

  if (cfg.judge_mode === 'standard' && cfg.checker?.kind === 'custom_testlib') {
    const src = cfg.checker.source_path?.trim();
    const bin = cfg.checker.binary_path?.trim();
    if ((!src && !bin) || (src && bin)) {
      add(
        'checker',
        'INVALID_CHECKER_SOURCE',
        'error',
        '自定义比较器须且仅须指定源码路径或二进制路径之一',
        'Custom testlib checker requires exactly one of source_path or binary_path',
      );
    } else if (src && !fileSet.has(src)) {
      add(
        'checker.source_path',
        'MISSING_DATASET_FILE',
        'error',
        `数据包中未找到比较器源码 "${src}"`,
        `Checker source "${src}" not found in dataset`,
      );
    } else if (bin && !fileSet.has(bin)) {
      add(
        'checker.binary_path',
        'MISSING_DATASET_FILE',
        'error',
        `数据包中未找到比较器二进制 "${bin}"`,
        `Checker binary "${bin}" not found in dataset`,
      );
    }
  }

  if (cfg.judge_mode === 'interactive') {
    const src = cfg.interactor?.source_path?.trim();
    const bin = cfg.interactor?.binary_path?.trim();
    if ((!src && !bin) || (src && bin)) {
      add(
        'interactor',
        'INVALID_INTERACTOR_SOURCE',
        'error',
        '交互题须且仅须指定交互器源码路径或二进制路径之一',
        'Interactive mode requires exactly one of interactor source_path or binary_path',
      );
    } else if (src && !fileSet.has(src)) {
      add(
        'interactor.source_path',
        'MISSING_DATASET_FILE',
        'error',
        `数据包中未找到交互器源码 "${src}"`,
        `Interactor source "${src}" not found in dataset`,
      );
    } else if (bin && !fileSet.has(bin)) {
      add(
        'interactor.binary_path',
        'MISSING_DATASET_FILE',
        'error',
        `数据包中未找到交互器二进制 "${bin}"`,
        `Interactor binary "${bin}" not found in dataset`,
      );
    }
  }

  const hasCases = (cfg.cases?.length ?? 0) > 0;
  const hasSubtasks = (cfg.subtasks?.length ?? 0) > 0;
  if (!hasCases && !hasSubtasks) {
    add(
      'cases',
      'NO_TEST_CASES',
      'warning',
      '尚未配置任何测试点或子任务（发布前必须至少配置一组）',
      'No test cases or subtasks configured yet (required before publish)',
    );
  }

  if (hasSubtasks && cfg.subtasks) {
    const idSet = new Set(cfg.subtasks.map((s) => s.id));
    const inDeg = new Map<string, number>();
    const adj = new Map<string, string[]>();
    cfg.subtasks.forEach((s) => {
      inDeg.set(s.id, 0);
      adj.set(s.id, []);
    });
    cfg.subtasks.forEach((s) => {
      (s.depends_on ?? []).forEach((dep) => {
        if (idSet.has(dep) && dep !== s.id) {
          adj.get(dep)?.push(s.id);
          inDeg.set(s.id, (inDeg.get(s.id) ?? 0) + 1);
        }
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
    if (visited !== cfg.subtasks.length) {
      add(
        'subtasks',
        'SUBTASK_DEPENDENCY_CYCLE',
        'error',
        '子任务依赖关系存在循环，请解除环路',
        'Subtask depends_on graph contains a cycle',
      );
    }
  }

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

  return issues;
}
