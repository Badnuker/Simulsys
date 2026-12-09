import { describe, expect, it } from 'vitest';
import type { DatasetSummaryFile } from '../types/api';
import {
  autoPairDatasetFiles,
  buildDefaultCodingConfig,
  checkCodingSemantics,
  classifyDatasetFile,
  cleanCodingConfig,
  collectReferencedDatasetFiles,
  composeStructuredStatement,
  computeCodingTotalPoints,
  hasMissingRequiredCodingFields,
  isCodingPlugin,
  parseStructuredStatement,
  readCodingConfig,
  type OICodingConfig,
} from './codingAuthoring';

function makeFiles(paths: string[]): DatasetSummaryFile[] {
  return paths.map((path) => ({
    path,
    size_bytes: 128,
    mode: '0644',
    sha256: 'deadbeef',
  }));
}

describe('codingAuthoring core utilities', () => {
  describe('isCodingPlugin', () => {
    it('matches only plugin.oi_coding', () => {
      expect(isCodingPlugin('plugin.oi_coding')).toBe(true);
      expect(isCodingPlugin('plugin.objective')).toBe(false);
      expect(isCodingPlugin(undefined)).toBe(false);
    });
  });

  describe('readCodingConfig, cleanCodingConfig, defaults & required fields', () => {
    it('does not fabricate missing required fields when reading empty {}', () => {
      const cfg = readCodingConfig({});
      expect(cfg.judge_mode).toBeUndefined();
      expect(cfg.time_limit_ms).toBeUndefined();
      expect(cfg.memory_limit_mb).toBeUndefined();
      expect(cfg.io_mode).toBeUndefined();
      expect(cfg.allowed_languages).toEqual([]);
      expect(hasMissingRequiredCodingFields(cfg)).toBe(true);
      expect(cleanCodingConfig(cfg)).toEqual({});
    });

    it('provides valid recommended defaults via buildDefaultCodingConfig', () => {
      const a = buildDefaultCodingConfig();
      const b = buildDefaultCodingConfig();
      expect(a).toEqual({
        judge_mode: 'standard',
        allowed_languages: ['cpp', 'c', 'python3'],
        time_limit_ms: 1000,
        memory_limit_mb: 256,
        output_limit_kb: 16384,
        io_mode: 'stdio',
        checker: { kind: 'token_ignore_ws' },
      });
      expect(hasMissingRequiredCodingFields(a)).toBe(false);
      // Fresh instances prevent accidental mutation sharing.
      a.allowed_languages.push('rust');
      expect(b.allowed_languages).toEqual(['cpp', 'c', 'python3']);
    });

    it('detects each individually missing required field', () => {
      const base = buildDefaultCodingConfig();
      expect(hasMissingRequiredCodingFields({ ...base, judge_mode: undefined })).toBe(true);
      expect(hasMissingRequiredCodingFields({ ...base, allowed_languages: [] })).toBe(true);
      expect(hasMissingRequiredCodingFields({ ...base, allowed_languages: ['  '] })).toBe(true);
      expect(hasMissingRequiredCodingFields({ ...base, time_limit_ms: undefined })).toBe(true);
      expect(hasMissingRequiredCodingFields({ ...base, memory_limit_mb: undefined })).toBe(true);
    });

    it('preserves cases[] even when subtasks: [] is present in raw config', () => {
      const raw = {
        judge_mode: 'standard',
        allowed_languages: ['cpp'],
        time_limit_ms: 1000,
        memory_limit_mb: 256,
        subtasks: [],
        cases: [{ id: 'c1', input: '1.in', output: '1.out', points: 100 }],
      };
      const cfg = readCodingConfig(raw);
      expect(cfg.subtasks).toEqual([]);
      expect(cfg.cases).toEqual([{ id: 'c1', input: '1.in', output: '1.out', points: 100 }]);

      const cleaned = cleanCodingConfig(cfg);
      expect(cleaned.subtasks).toBeUndefined();
      expect(cleaned.cases).toEqual([{ id: 'c1', input: '1.in', output: '1.out', points: 100 }]);
    });

    it('preserves both non-empty cases[] and subtasks[] so validation catches AMBIGUOUS_CASES', () => {
      const raw = {
        judge_mode: 'standard',
        allowed_languages: ['cpp'],
        time_limit_ms: 1000,
        memory_limit_mb: 256,
        subtasks: [
          {
            id: 'sub1',
            points: 50,
            cases: [{ id: 's1', input: 's1.in', output: 's1.out' }],
          },
        ],
        cases: [{ id: 'c1', input: '1.in', output: '1.out', points: 50 }],
      };
      const cfg = readCodingConfig(raw);
      expect(cfg.subtasks).toHaveLength(1);
      expect(cfg.cases).toHaveLength(1);

      const cleaned = cleanCodingConfig(cfg);
      expect(Array.isArray(cleaned.subtasks)).toBe(true);
      expect(Array.isArray(cleaned.cases)).toBe(true);

      const issues = checkCodingSemantics(cfg, makeFiles(['s1.in', 's1.out', '1.in', '1.out']));
      expect(issues.some((i) => i.code === 'AMBIGUOUS_CASES' && i.severity === 'error')).toBe(true);
    });

    it('omits undefined or non-positive flat case points in cleanCodingConfig and defaults to 1 in total', () => {
      const cfg: OICodingConfig = {
        ...buildDefaultCodingConfig(),
        cases: [
          { id: 'c1', input: '1.in', output: '1.out' },
          { id: 'c2', input: '2.in', output: '2.out', points: 0 },
          { id: 'c3', input: '3.in', output: '3.out', points: 25 },
        ],
      };

      expect(computeCodingTotalPoints(cfg)).toBe(27);
      const cleaned = cleanCodingConfig(cfg);
      expect(cleaned.cases).toEqual([
        { id: 'c1', input: '1.in', output: '1.out' },
        { id: 'c2', input: '2.in', output: '2.out' },
        { id: 'c3', input: '3.in', output: '3.out', points: 25 },
      ]);
    });

    it('strips mode-irrelevant helper blocks when judge_mode is explicitly set', () => {
      const stdCleaned = cleanCodingConfig({
        ...buildDefaultCodingConfig(),
        judge_mode: 'standard',
        checker: { kind: 'custom_testlib', source_path: 'chk.cpp', time_limit_ms: 2000 },
        interactor: { source_path: 'inter.cpp' },
      });
      expect(stdCleaned.checker).toEqual({
        kind: 'custom_testlib',
        source_path: 'chk.cpp',
        time_limit_ms: 2000,
      });
      expect(stdCleaned.interactor).toBeUndefined();

      const intCleaned = cleanCodingConfig({
        ...buildDefaultCodingConfig(),
        judge_mode: 'interactive',
        checker: { kind: 'token_ignore_ws' },
        interactor: { binary_path: 'bin/interactor', clock_limit_ms: 5000, export_log: true },
      });
      expect(intCleaned.checker).toBeUndefined();
      expect(intCleaned.interactor).toEqual({
        binary_path: 'bin/interactor',
        clock_limit_ms: 5000,
        export_log: true,
      });
    });
  });

  describe('structured statement compose & parse', () => {
    it('round-trips zh-CN and en-US structured statements with samples', () => {
      const sample = {
        background: 'Story background',
        description: 'Given $a$ and $b$, print $a + b$.',
        inputFormat: 'Two integers.',
        outputFormat: 'One integer.',
        samples: [
          { id: 'sample-1', input: '1 2', output: '3', explanation: '1 + 2 = 3' },
          { id: 'sample-2', input: '10 20', output: '30', explanation: '' },
        ],
        constraintsAndHints: '$|a|, |b| \\le 10^9$.',
      };

      for (const locale of ['zh-CN', 'en-US'] as const) {
        const md = composeStructuredStatement(sample, locale);
        const parsed = parseStructuredStatement(md);
        expect(parsed).toEqual(sample);
      }
    });
  });

  describe('dataset classification & reference collection', () => {
    it('classifies dataset files accurately', () => {
      expect(classifyDatasetFile('cases/1.in')).toBe('input');
      expect(classifyDatasetFile('cases/1.OUT')).toBe('output');
      expect(classifyDatasetFile('cases/1.ans')).toBe('output');
      expect(classifyDatasetFile('spj/checker.cpp')).toBe('source');
      expect(classifyDatasetFile('include/testlib.h')).toBe('header');
      expect(classifyDatasetFile('bin/interactor')).toBe('other');
    });

    it('collects all referenced files across checker, interactor, extras, cases, and subtasks', () => {
      const refs = collectReferencedDatasetFiles({
        ...buildDefaultCodingConfig(),
        extra_compile_files: ['grader.h'],
        checker: { kind: 'custom_testlib', source_path: 'chk.cpp' },
        interactor: { binary_path: 'inter.bin' },
        cases: [{ id: 'c1', input: '1.in', output: '1.out' }],
        subtasks: [
          {
            id: 'sub1',
            points: 100,
            cases: [{ id: 's1', input: 'sub1/1.in', output: 'sub1/1.ans' }],
          },
        ],
      });
      expect(Array.from(refs).sort()).toEqual([
        '1.in',
        '1.out',
        'chk.cpp',
        'grader.h',
        'inter.bin',
        'sub1/1.ans',
        'sub1/1.in',
      ]);
    });
  });

  describe('autoPairDatasetFiles', () => {
    it('pairs .in with .out/.ans and preserves clean basenames when unique', () => {
      const files = makeFiles(['data/2.in', 'data/2.ans', 'data/1.in', 'data/1.out', 'readme.txt']);
      expect(autoPairDatasetFiles(files)).toEqual([
        { id: '1', input: 'data/1.in', output: 'data/1.out', subtaskHint: undefined },
        { id: '2', input: 'data/2.in', output: 'data/2.ans', subtaskHint: undefined },
      ]);
    });

    it('disambiguates colliding basenames across directories using parent segments', () => {
      const files = makeFiles([
        'sub2/1.in',
        'sub2/1.out',
        'sub1/1.in',
        'sub1/1.out',
        'sub1/2.in',
        'sub1/2.out',
      ]);
      const pairs = autoPairDatasetFiles(files);
      expect(pairs).toEqual([
        { id: 'sub1_1', input: 'sub1/1.in', output: 'sub1/1.out', subtaskHint: 'sub1' },
        { id: '2', input: 'sub1/2.in', output: 'sub1/2.out', subtaskHint: 'sub1' },
        { id: 'sub2_1', input: 'sub2/1.in', output: 'sub2/1.out', subtaskHint: 'sub2' },
      ]);
      expect(new Set(pairs.map((p) => p.id)).size).toBe(pairs.length);
    });

    it('disambiguates deeply nested and sanitization-colliding names with deterministic suffixes', () => {
      const files = makeFiles([
        'a/sub1/1.in',
        'b/sub1/1.in',
        'same/case 1.in',
        'same/case.1.in',
        'same/case_1.in',
        'sub1_1.in',
      ]);
      const pairs = autoPairDatasetFiles(files);
      const ids = pairs.map((p) => p.id);
      expect(new Set(ids).size).toBe(ids.length);
      expect(ids).toContain('a_sub1_1');
      expect(ids).toContain('b_sub1_1');
      // Deterministic regardless of input order.
      const reversedPairs = autoPairDatasetFiles([...files].reverse());
      expect(reversedPairs).toEqual(pairs);
    });
  });

  describe('checkCodingSemantics', () => {
    it('passes cleanly for a valid standard problem totaling 100 points with all files referenced', () => {
      const cfg: OICodingConfig = {
        ...buildDefaultCodingConfig(),
        cases: [
          { id: 'c1', input: '1.in', output: '1.out', points: 40 },
          { id: 'c2', input: '2.in', output: '2.out', points: 60 },
        ],
      };
      const issues = checkCodingSemantics(cfg, makeFiles(['1.in', '1.out', '2.in', '2.out']));
      expect(issues).toEqual([]);
    });

    it('reports required field errors and NO_TEST_CASES as error (not warning) on empty config', () => {
      const issues = checkCodingSemantics(readCodingConfig({}), []);
      const codes = new Map(issues.map((i) => [i.code, i.severity]));
      expect(codes.get('INVALID_JUDGE_MODE')).toBe('error');
      expect(codes.get('EMPTY_LANGUAGES')).toBe('error');
      expect(codes.get('INVALID_TIME_LIMIT')).toBe('error');
      expect(codes.get('INVALID_MEMORY_LIMIT')).toBe('error');
      expect(codes.get('NO_TEST_CASES')).toBe('error');

      for (const issue of issues) {
        expect(issue.messageZh.trim().length).toBeGreaterThan(0);
        expect(issue.messageEn.trim().length).toBeGreaterThan(0);
      }
    });

    it('validates language blanks/duplicates and all numeric range limits', () => {
      const cfg: OICodingConfig = {
        judge_mode: 'standard',
        allowed_languages: ['cpp', '  ', 'cpp'],
        time_limit_ms: 50,
        memory_limit_mb: 8192,
        output_limit_kb: 32,
        compile_time_limit_ms: 500,
        compile_memory_limit_mb: 64,
        batch_size: 512,
        cases: [{ id: 'c1', input: '1.in', output: '1.out', points: 100 }],
      };
      const issues = checkCodingSemantics(cfg, makeFiles(['1.in', '1.out']));
      const codes = issues.map((i) => i.code);
      expect(codes).toContain('BLANK_LANGUAGE');
      expect(codes).toContain('DUPLICATE_LANGUAGE');
      expect(codes).toContain('INVALID_TIME_LIMIT');
      expect(codes).toContain('INVALID_MEMORY_LIMIT');
      expect(codes).toContain('INVALID_OUTPUT_LIMIT');
      expect(codes).toContain('INVALID_COMPILE_TIME_LIMIT');
      expect(codes).toContain('INVALID_COMPILE_MEMORY_LIMIT');
      expect(codes).toContain('INVALID_BATCH_SIZE');
    });

    it('validates file I/O constraints and extra_compile_files dataset existence', () => {
      const cfg: OICodingConfig = {
        ...buildDefaultCodingConfig(),
        judge_mode: 'interactive',
        io_mode: 'file',
        input_filename: '../bad.in',
        output_filename: '../bad.in',
        extra_compile_files: ['missing.h', '../escape.h'],
        interactor: { source_path: 'inter.cpp', clock_limit_ms: 100 },
        cases: [{ id: 'c1', input: '1.in', points: 100 }],
      };
      const issues = checkCodingSemantics(cfg, makeFiles(['1.in', 'inter.cpp']));
      const byCode = new Set(issues.map((i) => i.code));
      expect(byCode.has('INVALID_IO_MODE')).toBe(true);
      expect(byCode.has('INVALID_FILENAME')).toBe(true);
      expect(byCode.has('DUPLICATE_FILENAME')).toBe(true);
      expect(byCode.has('MISSING_DATASET_FILE')).toBe(true);
      expect(byCode.has('INVALID_DATASET_PATH')).toBe(true);
      expect(byCode.has('INVALID_CLOCK_LIMIT')).toBe(true);
    });

    it('validates built-in checker tolerances, custom_testlib XOR, and interactor XOR via shared helper', () => {
      const tolIssues = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          checker: { kind: 'float_tolerance', abs_tol: -1e-6 },
          cases: [{ id: 'c1', input: '1.in', points: 100 }],
        },
        makeFiles(['1.in']),
      );
      expect(tolIssues.some((i) => i.code === 'INVALID_CHECKER_TOLERANCE')).toBe(true);
      expect(tolIssues.some((i) => i.code === 'MISSING_OUTPUT_PATH')).toBe(true);

      const spjBoth = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          checker: { kind: 'custom_testlib', source_path: 'chk.cpp', binary_path: 'chk' },
          cases: [{ id: 'c1', input: '1.in', points: 100 }],
        },
        makeFiles(['1.in', 'chk.cpp', 'chk']),
      );
      expect(spjBoth.some((i) => i.code === 'INVALID_CHECKER_SOURCE')).toBe(true);
      // custom_testlib does not require output file on cases.
      expect(spjBoth.some((i) => i.code === 'MISSING_OUTPUT_PATH')).toBe(false);

      const spjMissingBin = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          checker: { kind: 'custom_testlib', binary_path: 'bin/chk' },
          cases: [{ id: 'c1', input: '1.in', points: 100 }],
        },
        makeFiles(['1.in']),
      );
      expect(
        spjMissingBin.some(
          (i) => i.path === 'checker.binary_path' && i.code === 'MISSING_DATASET_FILE',
        ),
      ).toBe(true);

      const interMissing = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          judge_mode: 'interactive',
          cases: [{ id: 'c1', input: '1.in', points: 100 }],
        },
        makeFiles(['1.in']),
      );
      expect(interMissing.some((i) => i.code === 'MISSING_INTERACTOR')).toBe(true);

      const interValid = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          judge_mode: 'interactive',
          interactor: { binary_path: 'bin/interactor', clock_limit_ms: 5000 },
          cases: [{ id: 'c1', input: '1.in', points: 100 }],
        },
        makeFiles(['1.in', 'bin/interactor']),
      );
      expect(interValid).toEqual([]);
    });

    it('validates case IDs, inputs/outputs, negative flat points, subtasks, dependencies, cycles, and warnings', () => {
      const flatIssues = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          cases: [
            { id: '', input: '', output: '1.out', points: -5 },
            { id: 'dup', input: '1.in', output: 'missing.out', points: 20 },
            { id: 'dup', input: 'missing.in', output: '1.out', points: 20 },
          ],
        },
        makeFiles(['1.in', '1.out', 'unused.txt']),
      );
      const flatCodes = flatIssues.map((i) => i.code);
      expect(flatCodes).toContain('EMPTY_CASE_ID');
      expect(flatCodes).toContain('DUPLICATE_CASE_ID');
      expect(flatCodes).toContain('MISSING_INPUT');
      expect(flatCodes).toContain('MISSING_DATASET_FILE');
      expect(flatCodes).toContain('INVALID_POINTS');
      expect(flatCodes).toContain('NON_100_POINTS');
      expect(flatCodes).toContain('UNREFERENCED_FILES');

      const subtaskIssues = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          subtasks: [
            {
              id: '',
              points: 0,
              cases: [],
            },
            {
              id: 's1',
              points: 40,
              depends_on: ['s1', 'ghost', 's2'],
              cases: [{ id: 'c1', input: '1.in', output: '1.out' }],
            },
            {
              id: 's2',
              points: 40,
              depends_on: ['s1'],
              cases: [{ id: 'c1', input: '1.in', output: '1.out' }],
            },
            {
              id: 's2',
              points: 20,
              cases: [{ id: 'c2', input: '2.in', output: '2.out' }],
            },
          ],
        },
        makeFiles(['1.in', '1.out', '2.in', '2.out']),
      );
      const subCodes = subtaskIssues.map((i) => i.code);
      expect(subCodes).toContain('EMPTY_SUBTASK_ID');
      expect(subCodes).toContain('DUPLICATE_SUBTASK_ID');
      expect(subCodes).toContain('INVALID_POINTS');
      expect(subCodes).toContain('EMPTY_SUBTASK_CASES');
      expect(subCodes).toContain('DUPLICATE_CASE_ID');
      expect(subCodes).toContain('SELF_DEPENDENCY');
      expect(subCodes).toContain('UNKNOWN_DEPENDENCY');
      expect(subCodes).toContain('SUBTASK_DEPENDENCY_CYCLE');
    });

    it('does not falsely report SUBTASK_DEPENDENCY_CYCLE on acyclic subtasks with duplicate IDs', () => {
      const issues = checkCodingSemantics(
        {
          ...buildDefaultCodingConfig(),
          subtasks: [
            {
              id: 's1',
              points: 50,
              cases: [{ id: 'c1', input: '1.in', output: '1.out' }],
            },
            {
              id: 's1',
              points: 50,
              cases: [{ id: 'c2', input: '2.in', output: '2.out' }],
            },
          ],
        },
        makeFiles(['1.in', '1.out', '2.in', '2.out']),
      );
      expect(issues.some((i) => i.code === 'DUPLICATE_SUBTASK_ID')).toBe(true);
      expect(issues.some((i) => i.code === 'SUBTASK_DEPENDENCY_CYCLE')).toBe(false);
    });
  });
});
