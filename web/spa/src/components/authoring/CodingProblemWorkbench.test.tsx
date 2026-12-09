import { fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import type { DatasetSummaryView, PluginListItem, ProblemAuthoringDetail } from '../../types/api';
import {
  autoPairDatasetFiles,
  checkCodingSemantics,
  cleanCodingConfig,
  composeStructuredStatement,
  parseStructuredStatement,
  readCodingConfig,
} from '../../utils/codingAuthoring';
import { projectStudentVisible } from '../../utils/studentVisibility';
import {
  CodingProblemWorkbench,
  type CodingWorkbenchTab,
} from './CodingProblemWorkbench';

const OI_SCHEMA: Record<string, unknown> = {
  type: 'object',
  required: ['judge_mode', 'allowed_languages', 'time_limit_ms', 'memory_limit_mb'],
  properties: {
    judge_mode: { type: 'string', enum: ['standard', 'interactive'], 'x-student-visible': true },
    allowed_languages: { type: 'array', 'x-student-visible': true },
    time_limit_ms: { type: 'integer', 'x-student-visible': true },
    memory_limit_mb: { type: 'integer', 'x-student-visible': true },
    io_mode: { type: 'string', enum: ['stdio', 'file'], 'x-student-visible': true },
    checker: { type: 'object' },
    interactor: { type: 'object' },
    cases: { type: 'array' },
    subtasks: {
      type: 'array',
      'x-student-visible': true,
      items: {
        type: 'object',
        properties: {
          id: { type: 'string', 'x-student-visible': true },
          label: { type: 'string', 'x-student-visible': true },
          points: { type: 'number', 'x-student-visible': true },
          scoring_mode: { type: 'string', 'x-student-visible': true },
          cases: { type: 'array' },
        },
      },
    },
  },
};

const SAMPLE_PLUGIN: PluginListItem = {
  id: 'pl-oi-1',
  plugin_id: 'plugin.oi_coding',
  version: '1.0.0',
  major_version: 1,
  plugin_api_version: 'v1',
  execution_mode: 'staged_dag',
  enabled: true,
  manifest: {
    display_name: 'OI Coding & Interactive',
    description: 'OI coding plugin',
    problem_config_schema: OI_SCHEMA,
  },
  created_at: '2026-06-01T00:00:00Z',
  updated_at: '2026-06-01T00:00:00Z',
};

const SAMPLE_DETAIL: ProblemAuthoringDetail = {
  id: 'prob-oi-1',
  slug: 'tree-partition',
  title: 'Tree Partition',
  visibility: 'private',
  plugin_id: 'plugin.oi_coding',
  plugin_version: '1.0.0',
  statement_md: '',
  draft_config: {},
  draft_version: 2,
  created_by: 'u-inst',
  created_at: '2026-06-01T00:00:00Z',
  updated_at: '2026-06-01T00:00:00Z',
};

const SAMPLE_DATASET: DatasetSummaryView = {
  dataset_digest: 'sha256:abcdef1234567890',
  file_count: 5,
  total_bytes: 2048,
  files: [
    { path: 'data/sub1_01.in', size_bytes: 120, mode: '0644', sha256: 'a1' },
    { path: 'data/sub1_01.ans', size_bytes: 20, mode: '0644', sha256: 'a2' },
    { path: 'data/sub2_01.in', size_bytes: 400, mode: '0644', sha256: 'a3' },
    { path: 'data/sub2_01.ans', size_bytes: 80, mode: '0644', sha256: 'a4' },
    { path: 'checker/spj.cpp', size_bytes: 1428, mode: '0644', sha256: 'a5' },
  ],
};

describe('codingAuthoring pure utilities', () => {
  it('round-trips structured statement blocks and sample explanations', () => {
    const md = composeStructuredStatement(
      {
        background: 'Network optimization background.',
        description: 'Minimize path count $k$.',
        inputFormat: 'First line contains $n, L$.',
        outputFormat: 'Print $k$.',
        samples: [
          {
            id: 's1',
            input: '3 5\n1 2 3\n2 3 2',
            output: '1',
            explanation: 'Single path covers all edges.',
          },
        ],
        constraintsAndHints: '$n \\le 2 \\times 10^5$',
      },
      'zh-CN',
    );
    const parsed = parseStructuredStatement(md);
    expect(parsed.background).toBe('Network optimization background.');
    expect(parsed.description).toBe('Minimize path count $k$.');
    expect(parsed.inputFormat).toBe('First line contains $n, L$.');
    expect(parsed.outputFormat).toBe('Print $k$.');
    expect(parsed.samples).toHaveLength(1);
    expect(parsed.samples[0].input).toBe('3 5\n1 2 3\n2 3 2');
    expect(parsed.samples[0].output).toBe('1');
    expect(parsed.samples[0].explanation).toBe('Single path covers all edges.');
    expect(parsed.constraintsAndHints).toBe('$n \\le 2 \\times 10^5$');
  });

  it('auto-pairs .in and .ans/.out files and extracts subtask hints', () => {
    const pairs = autoPairDatasetFiles(SAMPLE_DATASET.files);
    expect(pairs).toEqual([
      {
        id: 'sub1_01',
        input: 'data/sub1_01.in',
        output: 'data/sub1_01.ans',
        subtaskHint: 'sub1',
      },
      {
        id: 'sub2_01',
        input: 'data/sub2_01.in',
        output: 'data/sub2_01.ans',
        subtaskHint: 'sub2',
      },
    ]);
  });

  it('detects subtask dependency cycles and missing checker source files', () => {
    const cfg = readCodingConfig({
      judge_mode: 'standard',
      allowed_languages: ['cpp'],
      time_limit_ms: 1000,
      memory_limit_mb: 256,
      checker: { kind: 'custom_testlib', source_path: 'missing_spj.cpp' },
      subtasks: [
        { id: 's1', points: 50, depends_on: ['s2'], cases: [{ id: 'c1', input: 'data/sub1_01.in' }] },
        { id: 's2', points: 50, depends_on: ['s1'], cases: [{ id: 'c2', input: 'data/sub2_01.in' }] },
      ],
    });
    const issues = checkCodingSemantics(cfg, SAMPLE_DATASET.files);
    const codes = issues.map((i) => i.code);
    expect(codes).toContain('MISSING_DATASET_FILE');
    expect(codes).toContain('SUBTASK_DEPENDENCY_CYCLE');
  });

  it('cleans stale fields when switching judge_mode and io_mode', () => {
    const cleaned = cleanCodingConfig({
      judge_mode: 'interactive',
      allowed_languages: ['cpp'],
      time_limit_ms: 1500,
      memory_limit_mb: 256,
      io_mode: 'stdio',
      input_filename: 'stale.in',
      output_filename: 'stale.out',
      checker: { kind: 'token_ignore_ws' },
      interactor: { source_path: 'interactor.cpp', clock_limit_ms: 5000 },
    });
    expect(cleaned).not.toHaveProperty('checker');
    expect(cleaned).not.toHaveProperty('input_filename');
    expect(cleaned).not.toHaveProperty('output_filename');
    expect(cleaned.interactor).toEqual({ source_path: 'interactor.cpp', clock_limit_ms: 5000 });
  });
});

function WorkbenchHarness({
  initialConfig,
  initialTab = 'statement',
  onNotify,
}: {
  initialConfig: Record<string, unknown>;
  initialTab?: CodingWorkbenchTab;
  onNotify?: (msg: string) => void;
}) {
  const [tab, setTab] = useState<CodingWorkbenchTab>(initialTab);
  const [title, setTitle] = useState('Tree Partition');
  const [slug, setSlug] = useState('tree-partition');
  const [visibility, setVisibility] = useState<'public' | 'private'>('private');
  const [statementMd, setStatementMd] = useState('## 题目描述\n\nGiven a tree.');
  const [configObj, setConfigObj] = useState<Record<string, unknown>>(initialConfig);
  const [configJsonText, setConfigJsonText] = useState(() => JSON.stringify(initialConfig, null, 2));

  const studentPreview = projectStudentVisible(OI_SCHEMA, configObj);

  return (
    <LocaleProvider>
      <CodingProblemWorkbench
        detail={SAMPLE_DETAIL}
        plugins={[SAMPLE_PLUGIN]}
        activePlugin={SAMPLE_PLUGIN}
        activeTab={tab}
        onTabChange={setTab}
        title={title}
        onTitleChange={setTitle}
        slug={slug}
        onSlugChange={setSlug}
        visibility={visibility}
        onVisibilityChange={setVisibility}
        pluginKey="plugin.oi_coding@1.0.0"
        onPluginKeyChange={() => {}}
        statementMd={statementMd}
        onStatementMdChange={setStatementMd}
        configObj={configObj}
        configJsonText={configJsonText}
        jsonError={null}
        clientSchemaErrors={[]}
        onConfigObjChange={(next) => {
          setConfigObj(next);
          setConfigJsonText(JSON.stringify(next, null, 2));
        }}
        onConfigJsonTextChange={(raw) => {
          setConfigJsonText(raw);
          try {
            setConfigObj(JSON.parse(raw) as Record<string, unknown>);
          } catch {
            // ignore in test harness
          }
        }}
        studentPreview={studentPreview}
        dataset={SAMPLE_DATASET}
        uploadingDataset={false}
        onUploadArchive={async () => {}}
        onUploadQuickFile={async () => true}
        onNotify={onNotify}
      />
    </LocaleProvider>
  );
}

describe('CodingProblemWorkbench (LibreOJ Variant A)', () => {
  it('auto-pairs dataset files into grouped subtasks and projects x-student-visible preview', () => {
    const notify = vi.fn();
    render(
      <WorkbenchHarness
        initialTab="judge"
        onNotify={notify}
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp', 'python3'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          checker: { kind: 'custom_testlib', source_path: 'checker/spj.cpp' },
        }}
      />,
    );

    fireEvent.click(screen.getByTestId('coding-auto-pair-btn'));
    expect(notify).toHaveBeenCalledTimes(1);

    // Switch to visibility tab and confirm checker & subtasks[].cases are stripped from student projection
    fireEvent.click(screen.getByTestId('coding-tab-visibility'));
    expect(screen.getByTestId('stripped-fields-list')).toHaveTextContent('checker');
    expect(screen.getByTestId('stripped-fields-list')).toHaveTextContent('subtasks[].cases');

    const previewText = screen.getByTestId('student-visible-preview-json').textContent ?? '';
    expect(previewText).toContain('"judge_mode": "standard"');
    expect(previewText).toContain('"subtasks"');
    expect(previewText).not.toContain('data/sub1_01.in');
    expect(previewText).not.toContain('checker/spj.cpp');
  });

  it('switches to interactive mode and renders dataset binding statuses on Testdata tab', () => {
    render(
      <WorkbenchHarness
        initialTab="judge"
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
        }}
      />,
    );

    fireEvent.click(screen.getByTestId('judge-mode-interactive'));
    fireEvent.click(screen.getByTestId('coding-tab-testdata'));

    expect(screen.getByRole('cell', { name: 'data/sub1_01.in' })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'checker/spj.cpp' })).toBeInTheDocument();
  });
});
