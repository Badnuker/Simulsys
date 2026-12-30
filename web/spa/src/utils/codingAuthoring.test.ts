import { describe, expect, it } from 'vitest';
import type { DatasetSummaryFile } from '../types/api';
import {
  buildDefaultCodingConfig,
  checkCodingSemantics,
  classifyDatasetFile,
  cleanCodingConfig,
  collectReferencedDatasetFiles,
  computeCodingTotalPoints,
  draftWithDirectCase,
  projectCaseFiles,
  reindexCodingCases,
  hasMissingRequiredCodingFields,
  isCodingPlugin,
  readCodingConfig,
  type OICodingConfig,
} from './codingAuthoring';
import { composeStructuredStatement, parseStructuredStatement } from './codingStatement';

function makeFiles(paths: string[]): DatasetSummaryFile[] {
  return paths.map((path) => ({
    path,
    size_bytes: 128,
    mode: '0644',
    sha256: 'deadbeef',
  }));
}

describe('codingAuthoring core utilities', () => {
  describe('draftWithDirectCase', () => {
    const selected = { id: '2', input: 'cases/2.in', output: 'cases/2.out', visibility: 'hidden' as const };
    const first = { id: '1', input: 'cases/1.in', output: 'cases/1.out' };
    const group = { id: 's1', points: 100, label: 'Original', cases: [first] };

    it('appends one case without persisting sibling, parent or unrelated configuration edits', () => {
      const saved = { subtasks: [group], extra_compile_files: ['lib.h'] };
      const current = { subtasks: [{
        ...group, label: 'Pending', points: 80, cases: [{ ...first, visibility: 'public' }, selected],
      }] };
      expect(draftWithDirectCase(saved, current, selected.input)).toEqual({
        ...saved, subtasks: [{ ...group, cases: [first, selected] }],
      });
    });

    it('updates just the selected row, keeping extensions and allowing an override to be cleared', () => {
      const original = { ...selected, extra: { data: 'keep' } };
      const saved = { subtasks: [{ ...group, cases: [first, original] }], output_limit_kb: 100 };
      const current = {
        subtasks: [{
          ...group, points: 40, cases: [
            { ...first, visibility: 'public' },
            { id: selected.id, input: selected.input, output: selected.output, annotation: 'added' },
          ],
        }],
        output_limit_kb: 200,
      };
      expect(draftWithDirectCase(saved, current, selected.input)).toEqual({
        ...saved,
        subtasks: [{
          ...group, cases: [
            first, { id: selected.id, input: selected.input, output: selected.output, extra: original.extra, annotation: 'added' },
          ],
        }],
      });
    });

    it('creates only the required parent and selected case from a canonical prefix', () => {
      const saved = { subtasks: [group], output_limit_kb: 100 };
      const current = {
        subtasks: [
          { ...group, label: 'Keep original' },
          { id: 'empty-pending', points: 10, cases: [] },
          {
            id: 'new', points: 30, label: 'Not required', visibility: 'public',
            cases: [selected, { id: '3', input: '', output: '' }],
          },
        ],
        output_limit_kb: 200,
      };
      expect(draftWithDirectCase(saved, current, selected.input)).toEqual({
        ...saved, subtasks: [group, { id: 'new', points: 30, cases: [selected] }],
      });
    });

    it('refuses ambiguous IDs, gaps, another scoring structure, and implicit moves of saved pairs', () => {
      const current = { cases: [first, selected] };
      expect(draftWithDirectCase({ subtasks: [group] }, current, selected.input)).toBeNull();
      expect(draftWithDirectCase({}, current, selected.input)).toBeNull();
      expect(draftWithDirectCase({}, { cases: [selected, { ...first, id: '2' }] }, selected.input)).toBeNull();
      expect(draftWithDirectCase({ cases: [first] }, { cases: [first, selected, selected] }, selected.input)).toBeNull();

      const secondGroup = { id: 's2', points: 50, cases: [selected] };
      expect(draftWithDirectCase({ subtasks: [group, secondGroup] }, { subtasks: [
        { ...group, cases: [first, selected] },
        { ...secondGroup, cases: [{ id: '3', input: 'cases/3.in', output: 'cases/3.out' }] },
      ] }, selected.input)).toBeNull();
    });
  });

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
        cases: [{ id: 'c1', input: '1.in', output: '1.out', points: 100, annotation: 'keep' }],
      };
      const cfg = readCodingConfig(raw);
      expect(cfg.subtasks).toEqual([]);
      expect(cfg.cases).toEqual(raw.cases);

      const cleaned = cleanCodingConfig(cfg);
      expect(cleaned.subtasks).toBeUndefined();
      expect(cleaned.cases).toEqual(raw.cases);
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

    it('recognizes legacy headings only outside fenced code, including sample blocks', () => {
      const md = [
        '## Problem Description', '',
        '  Intro', '````markdown', '## Background <!-- simulsys-statement:background -->', '```', '## Input', '````', '',
        '## Sample #1', '',
        '### Sample Input #1', '',
        '~~~~text', '## Output', '### Explanation #1', '  ', '~~~~', '',
        '### Sample Output #1', '',
        '```text', '  17  ', '```', '',
        '### Explanation #1', '',
        '  Real explanation  ', '',
        '## Input Format', '',
        'One line.',
      ].join('\r\n');
      expect(parseStructuredStatement(md)).toEqual({
        background: '',
        description: [
          '  Intro', '````markdown', '## Background <!-- simulsys-statement:background -->', '```', '## Input', '````',
        ].join('\r\n'),
        inputFormat: 'One line.',
        outputFormat: '',
        samples: [{
          id: 'sample-1', input: '## Output\r\n### Explanation #1\r\n  ',
          output: '  17  ', explanation: '  Real explanation  ',
        }],
        constraintsAndHints: '',
      });
    });

    it('pairs standalone input and output headings rather than inventing empty partners', () => {
      const raw = [
        'Question', '', '## 样例输入 #1', '```text', 'a', 'b', '```', '## 样例输出 #1', '```', 'c ', '```', '',
        '### Sample Input 2', '~~~', '  d', '~~~', '### Sample Output 2', '~~~', 'e', '~~~', '',
        '### Explanation #2', 'Public note.', '', '## Constraints and Hints', 'Limits.',
      ].join('\n');
      const parsed = parseStructuredStatement(raw);
      expect(parsed.samples).toEqual([
        { id: 'sample-1', input: 'a\nb', output: 'c ', explanation: '' },
        { id: 'sample-2', input: '  d', output: 'e', explanation: 'Public note.' },
      ]);
      expect(parseStructuredStatement(composeStructuredStatement(parsed))).toEqual(parsed);
    });

    it('keeps a mismatched pair in prose instead of inventing an output while editing', () => {
      const raw = '## Sample Input #1\n```\na\n```\n## Sample Output #2\n```\nb\n```';
      const parsed = parseStructuredStatement(raw);
      expect(parsed.samples).toEqual([]);
      expect(parsed.description).toBe(raw);
    });

    it('round-trips exact field and sample whitespace even with Markdown headings, fences and marker text', () => {
      const statement = {
        background: '\n  \t\n',
        description: '  Keep this.\r\n\r\n## Input Format\n\n  More text.\n\n## Input <!-- simulsys-statement:inputFormat -->\n\n',
        inputFormat: '  The input.\n\n````unclosed\n## Output Format',
        outputFormat: '  The output.  \n\n',
        samples: [{
          id: 'sample-1',
          input: '\n  1 2\n```text\n## Sample #2\n```\n\n',
          output: '  3  \n',
          explanation: '\n### Explanation #2\n\n## Constraints and Hints\n\t  \n',
        }],
        constraintsAndHints: '\n  Final text.\n  \n',
      };
      expect(parseStructuredStatement(composeStructuredStatement(statement, 'en-US'))).toEqual(statement);
    });
  });

  describe('dataset classification & reference collection', () => {
    it('classifies dataset files accurately', () => {
      expect(classifyDatasetFile('cases/1.in')).toBe('input');
      expect(classifyDatasetFile('cases/1.OUT')).toBe('output');
      expect(classifyDatasetFile('cases/1.ans')).toBe('other');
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

  describe('strict case layout', () => {
    it.each([
      ['old.in', 'old.out'], ['cases/01.in', 'cases/01.out'], ['cases/1.in', 'cases/1.ans'],
      ['cases/1.in'], ['cases/2.in', 'cases/2.out'], ['cases/s1/1.in', 'cases/s1/1.out'],
      ['cases/1.in', 'cases/1.out', 'extra.in'], ['cases/1.in', 'cases/1.out', 'cases/checker.cpp'],
    ])('rejects the entire malformed set starting with %s', (...paths) => {
      const files = makeFiles(paths);
      expect(checkCodingSemantics(buildDefaultCodingConfig(), files).some((issue) => issue.code === 'INVALID_CASE_FORMAT')).toBe(true);
    });

    it('counts direct pairs between persisted files during a subtask insertion', () => {
      const cfg = { ...buildDefaultCodingConfig(), cases: [1, 2, 3].map((n) => ({
        id: String(n), input: `cases/${n}.in`, output: `cases/${n}.out`, points: n === 1 ? 40 : 30,
      })) };
      const files = makeFiles(['cases/1.in', 'cases/1.out', 'cases/2.in', 'cases/2.out']);
      expect(checkCodingSemantics(cfg, projectCaseFiles(files, [1, 0, 2]),
        [{ path: 'cases/2.in' }, { path: 'cases/2.out' }])).toEqual([]);
    });

    it('preserves direct text and projects saved file digests when removing across subtasks', () => {
      const last = { id: '3', input: 'cases/3.in', output: 'cases/3.out', annotation: 'retain' };
      const cfg = { extra: { limit: 10 }, subtasks: [
        { id: 'a', points: 50, cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', other: true }] },
        { id: 'b', points: 50, metadata: { note: 'original' }, cases: [last] },
      ] };
      const next = reindexCodingCases(cfg, {
        'cases/2.in': { input: 'removed', output: 'gone' },
        'cases/3.in': { input: 'third', output: 'value' },
      });
      expect(next.sources).toEqual([1, 3]);
      expect(next.config).toEqual({
        ...cfg, subtasks: [cfg.subtasks[0], {
          ...cfg.subtasks[1], cases: [{ ...last, id: '2', input: 'cases/2.in', output: 'cases/2.out' }],
        }],
      });
      expect(next.directData).toEqual({ 'cases/2.in': { input: 'third', output: 'value' } });
      const files = makeFiles(['cases/1.in', 'cases/1.out', 'cases/2.in', 'cases/2.out', 'cases/3.in', 'cases/3.out']);
      files[4].sha256 = 'third-input';
      expect(projectCaseFiles(files, next.sources).map((f) => [f.path, f.sha256])).toEqual([
        ['cases/1.in', 'deadbeef'], ['cases/1.out', 'deadbeef'],
        ['cases/2.in', 'third-input'], ['cases/2.out', 'deadbeef'],
      ]);
    });
  });

  describe('checkCodingSemantics', () => {
    it('passes cleanly for a valid standard problem totaling 100 points with all files referenced', () => {
      const cfg: OICodingConfig = {
        ...buildDefaultCodingConfig(),
        cases: [
          { id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 40 },
          { id: '2', input: 'cases/2.in', output: 'cases/2.out', points: 60 },
        ],
      };
      const issues = checkCodingSemantics(cfg, makeFiles(['cases/1.in', 'cases/1.out', 'cases/2.in', 'cases/2.out']));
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
      expect(spjBoth.some((i) => i.code === 'MISSING_OUTPUT_PATH')).toBe(true);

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
          cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
        },
        makeFiles(['cases/1.in', 'cases/1.out', 'bin/interactor']),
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
