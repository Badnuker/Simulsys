import { fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ValidationDiagnostic,
} from '../../types/api';
import {
  autoPairDatasetFiles,
  checkCodingSemantics,
  cleanCodingConfig,
  composeStructuredStatement,
  parseStructuredStatement,
  readCodingConfig,
} from '../../utils/codingAuthoring';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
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
        subtaskHint: 'data',
      },
      {
        id: 'sub2_01',
        input: 'data/sub2_01.in',
        output: 'data/sub2_01.ans',
        subtaskHint: 'data',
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
  dataset = SAMPLE_DATASET,
  schemaErrors = [],
  serverDiagnostics = [],
  onConfigSpy,
  onNotify,
  onUploadQuickFile,
}: {
  initialConfig: Record<string, unknown>;
  initialTab?: CodingWorkbenchTab;
  dataset?: DatasetSummaryView | null;
  schemaErrors?: SchemaValidationError[];
  serverDiagnostics?: ValidationDiagnostic[];
  onConfigSpy?: (next: Record<string, unknown>) => void;
  onNotify?: (msg: string) => void;
  onUploadQuickFile?: (path: string, content: string) => Promise<boolean>;
}) {
  const [tab, setTab] = useState<CodingWorkbenchTab>(initialTab);
  const [title, setTitle] = useState('Tree Partition');
  const [slug, setSlug] = useState('tree-partition');
  const [visibility, setVisibility] = useState<'public' | 'private'>('private');
  const [statementMd, setStatementMd] = useState('## 题目描述\n\nGiven a tree.');
  const [configObj, setConfigObj] = useState<Record<string, unknown>>(initialConfig);
  const [directData, setDirectData] = useState<Record<string, { input: string; output: string }>>({});
  const [configJsonText, setConfigJsonText] = useState(() => JSON.stringify(initialConfig, null, 2));

  const studentPreview = projectStudentVisible(OI_SCHEMA, configObj);

  return (
    <LocaleProvider>
      <CodingProblemWorkbench
        meta={{
          detail: SAMPLE_DETAIL,
          plugins: [SAMPLE_PLUGIN],
          title,
          slug,
          visibility,
          pluginKey: 'plugin.oi_coding@1.0.0',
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
          jsonError: null,
          schemaErrors,
          serverDiagnostics,
          studentPreview,
          directData,
          onDirectDataChange: setDirectData,
          onObjChange: (next) => {
            setConfigObj(next);
            setConfigJsonText(JSON.stringify(next, null, 2));
            onConfigSpy?.(next);
          },
          onJsonTextChange: (raw) => {
            setConfigJsonText(raw);
            try {
              const parsed = JSON.parse(raw) as Record<string, unknown>;
              setConfigObj(parsed);
              onConfigSpy?.(parsed);
            } catch {
              // ignore in test harness
            }
          },
        }}
        dataset={{
          summary: dataset,
          uploading: false,
          onUploadArchive: async () => {},
          onUploadQuickFile: onUploadQuickFile ?? (async () => true),
          onDatasetChanged: () => {},
        }}
        activeTab={tab}
        onTabChange={setTab}
        onNotify={onNotify}
      />
    </LocaleProvider>
  );
}

describe('CodingProblemWorkbench (LibreOJ Variant A)', () => {
  it('edits direct data without replacing existing dataset files', () => {
    const onConfigSpy = vi.fn();
    render(<WorkbenchHarness initialTab="judge" onConfigSpy={onConfigSpy} initialConfig={{
      judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
      cases: [{ id: '01', input: 'data/sub1_01.in', output: 'data/sub1_01.ans', points: 100 }],
    }} />);
    fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'direct' } });
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: '1\n2\n' } });
    fireEvent.change(screen.getByLabelText('直接填写期望输出'), { target: { value: '3\n' } });
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('1\n2\n');
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({
      cases: [expect.objectContaining({ input: 'case/01.in', output: 'case/01.out' })],
    }));
  });
  it('does not overwrite a file already using the default direct-data path', () => {
    const onConfigSpy = vi.fn();
    const dataset = { ...SAMPLE_DATASET, files: [
      ...SAMPLE_DATASET.files, { path: 'case/01.in', size_bytes: 1, mode: '0644', sha256: 'x' },
    ] };
    render(<WorkbenchHarness initialTab="judge" dataset={dataset} onConfigSpy={onConfigSpy} initialConfig={{
      judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
      cases: [{ id: '01', input: 'other.in', points: 100 }],
    }} />);
    fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'direct' } });
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({
      cases: [expect.objectContaining({ input: 'case/01_2.in', output: 'case/01_2.out' })],
    }));
  });


  it('generates grouped cases totaling 100 and warns about unpaired files', () => {
    const onConfigSpy = vi.fn();
    const paths = ['case/alpha/01.in', 'case/alpha/01.out', 'beta/02.in', 'beta/02.ans', 'orphan.in'];
    const dataset = { ...SAMPLE_DATASET, files: paths.map((path) => ({ path, size_bytes: 1, mode: '0644', sha256: 'x' })) };
    render(<WorkbenchHarness initialTab="testdata" dataset={dataset} onConfigSpy={onConfigSpy} initialConfig={{
      judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
    }} />);
    fireEvent.click(screen.getByRole('button', { name: '自动配对数据包' }));
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({
      subtasks: [
        expect.objectContaining({ id: 'beta', points: 50, cases: [expect.objectContaining({ input: 'beta/02.in' })] }),
        expect.objectContaining({ id: 'alpha', points: 50, cases: [expect.objectContaining({ input: 'case/alpha/01.in' })] }),
      ],
    }));
    expect(screen.getByRole('alert')).toHaveTextContent('orphan.in');
  });

  it('keeps preset and custom languages available when toggled off', () => {
    const onConfigSpy = vi.fn();
    render(
      <WorkbenchHarness
        initialTab="judge"
        onConfigSpy={onConfigSpy}
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp', 'c', 'python3'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
        }}
      />,
    );

    const python = screen.getByRole('button', { name: /Python 3.*python3/ });
    expect(screen.getByRole('button', { name: /Java.*java/ })).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(python);
    expect(python).toHaveAttribute('aria-pressed', 'false');
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({ allowed_languages: ['cpp', 'c'] }));
    fireEvent.click(python);
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({ allowed_languages: ['cpp', 'c', 'python3'] }));

    fireEvent.change(screen.getByPlaceholderText(/语言|language/i), { target: { value: 'rust' } });
    fireEvent.keyDown(screen.getByPlaceholderText(/语言|language/i), { key: 'Enter' });
    const rust = screen.getByRole('button', { name: /rust/ });
    expect(rust).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(rust);
    expect(rust).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(screen.getByRole('tab', { name: /题面与样例/ }));
    fireEvent.click(screen.getByRole('tab', { name: /评测配置/ }));
    expect(screen.getByRole('button', { name: /rust/ })).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(rust);
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({ allowed_languages: ['cpp', 'c', 'python3', 'rust'] }));
  });

  it('shows the selected plugin without a plugin selector', () => {
    render(<WorkbenchHarness initialConfig={{}} />);
    expect(screen.getAllByText('plugin.oi_coding@1.0.0').length).toBeGreaterThan(0);
    expect(screen.queryByRole('combobox', { name: '题型插件' })).not.toBeInTheDocument();
  });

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

    // Tab 2 should NOT have a duplicate problem-config-json-editor
    expect(screen.queryByTestId('problem-config-json-editor')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('coding-auto-pair-btn'));
    expect(notify).toHaveBeenCalledTimes(1);

    // Switch to visibility tab and confirm checker & subtasks[].cases are stripped from student projection
    fireEvent.click(screen.getByTestId('coding-tab-visibility'));
    expect(screen.getByTestId('stripped-fields-list')).toHaveTextContent('checker');
    expect(screen.getByTestId('stripped-fields-list')).toHaveTextContent('subtasks[].cases');
    expect(screen.getByTestId('problem-config-json-editor')).toBeInTheDocument();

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

    fireEvent.click(screen.getByRole('button', { name: 'data/' }));
    expect(screen.getByRole('button', { name: 'sub1_01.in' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /根目录|Root/ }));
    fireEvent.click(screen.getByRole('button', { name: 'checker/' }));
    expect(screen.getByRole('button', { name: 'spj.cpp' })).toBeInTheDocument();
  });

  it('honestly represents empty config {} and supports 1-click recommended defaults', () => {
    const onConfigSpy = vi.fn();
    render(<WorkbenchHarness initialTab="judge" initialConfig={{}} onConfigSpy={onConfigSpy} />);

    // Limits badge displays placeholders instead of fabricated numbers
    expect(screen.getByTestId('coding-header-limits-badge')).toHaveTextContent('— ms / — MiB');
    expect(screen.getByTestId('coding-header-judge-badge')).toHaveTextContent('—');
    expect(screen.getByTestId('coding-readiness-badge')).toHaveClass('badge-err');

    // Time/memory inputs are empty, not fabricated 1000/256
    const timeInput = screen.getByLabelText(/时间限制（毫秒）|Time Limit \(ms\)/) as HTMLInputElement;
    const memInput = screen.getByLabelText(/内存限制（兆字节）|Memory Limit \(MiB\)/) as HTMLInputElement;
    expect(timeInput.value).toBe('');
    expect(memInput.value).toBe('');

    // Clicking init defaults populates recommended config
    fireEvent.click(screen.getByTestId('coding-init-defaults-btn'));
    expect(onConfigSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        judge_mode: 'standard',
        allowed_languages: ['cpp', 'c', 'python3'],
        time_limit_ms: 1000,
        memory_limit_mb: 256,
      }),
    );
    expect(screen.queryByTestId('coding-init-defaults-btn')).not.toBeInTheDocument();
    expect(screen.getByTestId('coding-header-limits-badge')).toHaveTextContent('1000 ms / 256 MiB');
  });

  it('displays Special Judge badge on Tab 1 student preview and top header for custom_testlib checker', () => {
    render(
      <WorkbenchHarness
        initialTab="statement"
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          checker: { kind: 'custom_testlib', source_path: 'checker/spj.cpp' },
        }}
      />,
    );

    expect(screen.getByTestId('statement-preview-judge-badge')).toHaveTextContent(
      /特殊比较器|Special Judge/,
    );
    expect(screen.getByTestId('coding-header-judge-badge')).toHaveTextContent(
      /特殊比较器|Special Judge/,
    );
  });

  it('enforces Checker/Interactor source_path vs binary_path XOR and allows editing Subtask visibility', () => {
    const onConfigSpy = vi.fn();
    render(
      <WorkbenchHarness
        initialTab="judge"
        onConfigSpy={onConfigSpy}
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          checker: { kind: 'custom_testlib', source_path: 'checker/spj.cpp', language: 'cpp' },
          subtasks: [
            {
              id: 'sub1',
              points: 100,
              visibility: 'hidden',
              cases: [{ id: 'c1', input: 'data/sub1_01.in', output: 'data/sub1_01.ans' }],
            },
          ],
        }}
      />,
    );

    // Switch custom_testlib checker from source_path to binary_path
    fireEvent.click(screen.getByTestId('checker-mode-binary'));
    const binInput = screen.getByLabelText(/数据包预编译路径|Dataset Binary Path/);
    fireEvent.change(binInput, { target: { value: 'checker/spj.bin' } });
    const latestCheckerCfg = onConfigSpy.mock.calls.at(-1)?.[0] as {
      checker?: Record<string, unknown>;
    };
    expect(latestCheckerCfg.checker?.binary_path).toBe('checker/spj.bin');
    expect(latestCheckerCfg.checker?.source_path).toBeUndefined();

    // Update Subtask visibility to public
    const subtaskVisSelect = screen.getByLabelText(/子任务可见性|Subtask Visibility/);
    fireEvent.change(subtaskVisSelect, { target: { value: 'public' } });
    const afterVis = onConfigSpy.mock.calls.at(-1)?.[0] as {
      subtasks?: Array<{ visibility?: string }>;
    };
    expect(afterVis.subtasks?.[0]?.visibility).toBe('public');

    // Switch to interactive mode and verify interactor XOR + time/memory/language inputs
    fireEvent.click(screen.getByTestId('judge-mode-interactive'));
    const langInput = screen.getByLabelText(/编译语言|Helper Language/);
    fireEvent.change(langInput, { target: { value: 'python3' } });
    const interTimeInput = screen.getByLabelText(/交互器限时|Interactor Time/);
    fireEvent.change(interTimeInput, { target: { value: '3000' } });
    const interMemInput = screen.getByLabelText(/交互器内存|Interactor Memory/);
    fireEvent.change(interMemInput, { target: { value: '512' } });

    fireEvent.click(screen.getByTestId('interactor-mode-binary'));
    const interBinInput = screen.getByLabelText(/数据包预编译路径|Dataset Binary Path/);
    fireEvent.change(interBinInput, { target: { value: 'interactor/bin' } });
    const latestInterCfg = onConfigSpy.mock.calls.at(-1)?.[0] as {
      interactor?: Record<string, unknown>;
    };
    expect(latestInterCfg.interactor?.binary_path).toBe('interactor/bin');
    expect(latestInterCfg.interactor?.source_path).toBeUndefined();
    expect(latestInterCfg.interactor?.time_limit_ms).toBe(3000);
    expect(latestInterCfg.interactor?.memory_limit_mb).toBe(512);
  });

  it('edits and clears flat cases[].points cleanly without snapping back to 10', () => {
    const onConfigSpy = vi.fn();
    render(
      <WorkbenchHarness
        initialTab="judge"
        onConfigSpy={onConfigSpy}
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          cases: [{ id: 'c1', input: 'data/sub1_01.in', output: 'data/sub1_01.ans', points: 25 }],
        }}
      />,
    );

    const pointsInput = screen.getByLabelText(/分值|Points/) as HTMLInputElement;
    expect(pointsInput.value).toBe('25');

    // Clearing the field leaves it empty (placeholder="1") and omits points instead of snapping to 10
    fireEvent.change(pointsInput, { target: { value: '' } });
    expect(pointsInput.value).toBe('');
    expect(pointsInput.placeholder).toBe('1');
    const cleared = onConfigSpy.mock.calls.at(-1)?.[0] as {
      cases?: Array<{ points?: number }>;
    };
    expect(cleared.cases?.[0]?.points).toBeUndefined();

    // Typing a new number persists it accurately
    fireEvent.change(pointsInput, { target: { value: '100' } });
    expect(pointsInput.value).toBe('100');
    const updated = onConfigSpy.mock.calls.at(-1)?.[0] as {
      cases?: Array<{ points?: number }>;
    };
    expect(updated.cases?.[0]?.points).toBe(100);
  });

  it('surfaces stale extra_compile_files with a missing-in-dataset badge and lets authors uncheck them', () => {
    const onConfigSpy = vi.fn();
    render(
      <WorkbenchHarness
        initialTab="judge"
        onConfigSpy={onConfigSpy}
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          extra_compile_files: ['deleted/header.h'],
          cases: [{ id: 'c1', input: 'data/sub1_01.in', output: 'data/sub1_01.ans', points: 100 }],
        }}
      />,
    );

    expect(screen.getByText('deleted/header.h')).toBeInTheDocument();
    expect(screen.getByText(/数据包中缺失|Missing in Dataset/)).toBeInTheDocument();

    const staleCheckbox = screen.getByRole('checkbox', { name: /deleted\/header\.h/ });
    expect(staleCheckbox).toBeChecked();
    fireEvent.click(staleCheckbox);

    const latest = onConfigSpy.mock.calls.at(-1)?.[0] as {
      extra_compile_files?: string[];
    };
    expect(latest.extra_compile_files).toBeUndefined();
    expect(screen.queryByText('deleted/header.h')).not.toBeInTheDocument();
  });

  it('renders Tab 4 live diagnostics and updates header readiness badge from blocked to ready', () => {
    const cleanDataset: DatasetSummaryView = {
      dataset_digest: 'sha256:clean1234',
      file_count: 2,
      total_bytes: 128,
      files: [
        { path: '1.in', size_bytes: 64, mode: '0644', sha256: 'h1' },
        { path: '1.ans', size_bytes: 64, mode: '0644', sha256: 'h2' },
      ],
    };

    const { rerender } = render(
      <WorkbenchHarness
        initialTab="visibility"
        dataset={cleanDataset}
        serverDiagnostics={[
          { path: 'cases[0].input', code: 'MISSING_DATASET', severity: 'error', message: 'Missing file' },
        ]}
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          cases: [{ id: 'c1', input: '1.in', output: '1.ans', points: 100 }],
        }}
      />,
    );

    expect(screen.getByTestId('coding-readiness-badge')).toHaveClass('badge-err');
    expect(screen.getByTestId('coding-live-diagnostics')).toHaveTextContent('MISSING_DATASET');

    rerender(
      <WorkbenchHarness
        initialTab="visibility"
        dataset={cleanDataset}
        serverDiagnostics={[]}
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          cases: [{ id: 'c1', input: '1.in', output: '1.ans', points: 100 }],
        }}
      />,
    );

    expect(screen.getByTestId('coding-readiness-badge')).toHaveClass('badge-ok');
    expect(screen.getByTestId('coding-diagnostics-all-clear')).toBeInTheDocument();
  });
});
