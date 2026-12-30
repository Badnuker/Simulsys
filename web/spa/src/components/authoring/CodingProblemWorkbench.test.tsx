import { fireEvent, render, screen } from '@testing-library/react';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { zhCN } from '../../i18n/zh-CN';
import type {
  DatasetSummaryView,
  PluginListItem,
  ProblemAuthoringDetail,
  ValidationDiagnostic,
} from '../../types/api';
import {
  checkCodingSemantics,
  cleanCodingConfig,
  readCodingConfig,
  reindexCodingCases,
  type DirectCaseData,
} from '../../utils/codingAuthoring';
import { composeStructuredStatement, parseStructuredStatement } from '../../utils/codingStatement';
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
    { path: 'cases/2.out', size_bytes: 80, mode: '0644', sha256: 'a4' },
    { path: 'cases/1.in', size_bytes: 120, mode: '0644', sha256: 'a1' },
    { path: 'cases/1.out', size_bytes: 20, mode: '0644', sha256: 'a2' },
    { path: 'cases/2.in', size_bytes: 400, mode: '0644', sha256: 'a3' },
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

  it('detects subtask dependency cycles and missing checker source files', () => {
    const cfg = readCodingConfig({
      judge_mode: 'standard',
      allowed_languages: ['cpp'],
      time_limit_ms: 1000,
      memory_limit_mb: 256,
      checker: { kind: 'custom_testlib', source_path: 'missing_spj.cpp' },
      subtasks: [
        { id: 's1', points: 50, depends_on: ['s2'], cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out' }] },
        { id: 's2', points: 50, depends_on: ['s1'], cases: [{ id: '2', input: 'cases/2.in', output: 'cases/2.out' }] },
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
  initialStatement = '## 题目描述\n\nGiven a tree.',
  initialTab = 'statement',
  dataset = SAMPLE_DATASET,
  savedCaseData = {},
  caseSources,
  uploading = false,
  schemaErrors = [],
  serverDiagnostics = [],
  onConfigSpy,
}: {
  initialConfig: Record<string, unknown>;
  initialStatement?: string;
  initialTab?: CodingWorkbenchTab;
  dataset?: DatasetSummaryView | null;
  savedCaseData?: DirectCaseData;
  caseSources?: readonly number[] | null;
  uploading?: boolean;
  schemaErrors?: SchemaValidationError[];
  serverDiagnostics?: ValidationDiagnostic[];
  onConfigSpy?: (next: Record<string, unknown>) => void;
}) {
  const [tab, setTab] = useState<CodingWorkbenchTab>(initialTab);
  const [title, setTitle] = useState('Tree Partition');
  const [slug, setSlug] = useState('tree-partition');
  const [visibility, setVisibility] = useState<'public' | 'private'>('private');
  const [statementMd, setStatementMd] = useState(initialStatement);
  const [configObj, setConfigObj] = useState<Record<string, unknown>>(initialConfig);
  const [directData, setDirectData] = useState<DirectCaseData>({});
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
          caseEditor: {
            directData,
            onDirectDataChange: setDirectData,
            onEditCase: (path) => setDirectData({ ...directData, [path]: savedCaseData[path] }),
            onSaveDirectCase: null,
          },
          onObjChange: (next) => {
            const indexed = reindexCodingCases(next, directData);
            setDirectData(indexed.directData);
            setConfigObj(indexed.config);
            setConfigJsonText(JSON.stringify(indexed.config, null, 2));
            onConfigSpy?.(indexed.config);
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
          caseSources,
          uploading,
          onUploadArchive: async () => {},
        }}
        activeTab={tab}
        onTabChange={setTab}
      />
    </LocaleProvider>
  );
}

describe('CodingProblemWorkbench (LibreOJ Variant A)', () => {
  it('starts explicit additions in direct mode and does not fabricate files in path mode', () => {
    render(<WorkbenchHarness initialTab="judge" dataset={null} initialConfig={{
      judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
    }} />);
    fireEvent.click(screen.getByRole('button', { name: /添加测试点/ }));
    expect(screen.getByLabelText('测试点数据模式')).toHaveValue('direct');
    fireEvent.change(screen.getByLabelText('分值'), { target: { value: '100' } });
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: '1 1' } });
    fireEvent.change(screen.getByLabelText('直接填写期望输出'), { target: { value: '1' } });
    expect(screen.getByTestId('coding-readiness-badge')).toHaveTextContent('可发布');

    fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'path' } });
    expect(screen.getByText(/未找到测试输入文件/)).toHaveTextContent('cases/1.in');
    expect(screen.getByText(/未找到测试输出文件/)).toHaveTextContent('cases/1.out');
  });

  it('leaves empty scoring structures empty, even with a complete dataset', () => {
    render(<WorkbenchHarness initialTab="judge" initialConfig={{}} />);
    fireEvent.click(screen.getByTestId('coding-init-defaults-btn'));
    expect(screen.queryByLabelText('测试点数据模式')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '子任务模式' }));
    fireEvent.click(screen.getByRole('button', { name: /新增子任务/ }));
    expect(screen.getAllByRole('button', { name: /添加测试点/ })).toHaveLength(2);
    expect(screen.queryByLabelText('测试点数据模式')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '平铺测试点' }));
    expect(screen.queryByLabelText('测试点数据模式')).not.toBeInTheDocument();
  });

  it('keeps direct data attached to surviving rows across subtask insertions and removals', () => {
    const onConfigSpy = vi.fn();
    render(<WorkbenchHarness initialTab="judge" dataset={null} initialConfig={{}} onConfigSpy={onConfigSpy} />);
    fireEvent.click(screen.getByRole('button', { name: /添加测试点/ }));
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: 'first' } });
    fireEvent.click(screen.getByTestId('coding-init-defaults-btn'));
    fireEvent.click(screen.getByRole('button', { name: '子任务模式' }));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('first');
    fireEvent.click(screen.getByRole('button', { name: /新增子任务/ }));
    const add = screen.getAllByRole('button', { name: /添加测试点/ });
    fireEvent.click(add[1]);
    fireEvent.change(screen.getAllByLabelText('直接填写输入数据')[1], { target: { value: 'last' } });
    fireEvent.change(screen.getAllByLabelText('直接填写期望输出')[1], { target: { value: 'answer' } });
    fireEvent.click(add[0]);
    const inputs = screen.getAllByLabelText('直接填写输入数据');
    expect(inputs[0]).toHaveValue('first');
    expect(inputs[1]).toHaveValue('');
    expect(inputs[2]).toHaveValue('last');
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({
      subtasks: [
        expect.objectContaining({ cases: [
          expect.objectContaining({ id: '1', input: 'cases/1.in', output: 'cases/1.out' }),
          expect.objectContaining({ id: '2', input: 'cases/2.in', output: 'cases/2.out' }),
        ] }),
        expect.objectContaining({ cases: [
          expect.objectContaining({ id: '3', input: 'cases/3.in', output: 'cases/3.out' }),
        ] }),
      ],
    }));

    fireEvent.click(screen.getAllByRole('button', { name: '移除' })[1]);
    expect(screen.getAllByLabelText('直接填写输入数据')[1]).toHaveValue('last');
    fireEvent.click(screen.getAllByRole('button', { name: '删除子任务' })[0]);
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('last');
    expect(screen.getByLabelText('直接填写期望输出')).toHaveValue('answer');
    fireEvent.click(screen.getByRole('button', { name: '平铺测试点' }));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('last');
    expect(onConfigSpy).toHaveBeenLastCalledWith(expect.objectContaining({
      cases: [expect.objectContaining({ id: '1', input: 'cases/1.in', output: 'cases/1.out' })],
    }));
  });

  it('loads existing data for direct edits without changing the read-only ID or paths', () => {
    const onConfigSpy = vi.fn();
    render(<WorkbenchHarness initialTab="judge" onConfigSpy={onConfigSpy}
      savedCaseData={{ 'cases/1.in': { input: '1\n2\n', output: '3\n' } }}
      initialConfig={{ cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }] }} />);
    for (const value of ['1', 'cases/1.in', 'cases/1.out']) {
      expect(screen.getByDisplayValue(value)).toHaveAttribute('readonly');
    }
    const mode = screen.getByLabelText('测试点数据模式');
    fireEvent.change(mode, { target: { value: 'direct' } });
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('1\n2\n');
    expect(screen.getByLabelText('直接填写期望输出')).toHaveValue('3\n');
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: 'edited' } });
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('edited');
    fireEvent.change(mode, { target: { value: 'path' } });
    expect(screen.getByDisplayValue('cases/1.in')).toBeInTheDocument();
    expect(screen.getByDisplayValue('cases/1.out')).toBeInTheDocument();
    expect(onConfigSpy).not.toHaveBeenCalled();
  });

  it('blocks structural changes while saving without locking the points editor', () => {
    render(<WorkbenchHarness initialTab="judge" uploading initialConfig={{
      cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
    }} />);
    for (const name of [/添加测试点/, /移除/, /子任务模式/]) {
      expect(screen.getByRole('button', { name })).toBeDisabled();
    }
    expect(screen.getByLabelText('分值')).toBeEnabled();
  });

  it('previews the surviving pair under its new number during a reorder', () => {
    render(<WorkbenchHarness initialTab="judge" caseSources={[2]} initialConfig={{
      judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
      cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
    }} />);
    expect(screen.getByRole('button', { name: /添加测试点/ })).toBeEnabled();
    expect(screen.getByRole('button', { name: '移除' })).toBeEnabled();
    expect(screen.queryByRole('button', { name: '自动配对数据包' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId('coding-tab-testdata'));
    expect(screen.queryByRole('button', { name: '自动配对数据包' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'cases/' }));
    expect(screen.queryByRole('button', { name: '2.in' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '2.out' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: '1.in' })).toBeEnabled();
    expect(screen.getByRole('button', { name: '1.out' })).toBeEnabled();
    expect(screen.queryByText(zhCN.authoring.coding.removeInEditor)).not.toBeInTheDocument();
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

  it('edits public sample pairs in place and restores them from Markdown without exposing judge data', () => {
    const props = {
      initialConfig: { cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out' }] },
      savedCaseData: { 'cases/1.in': { input: 'private input', output: 'private answer' } },
    };
    const { unmount } = render(<WorkbenchHarness {...props} />);
    expect(screen.queryByRole('button', { name: /复制样例/ })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /添加样例/ }));
    const input = '  2\n1 2\n```\n';
    const output = '3\n  4  ';
    fireEvent.change(screen.getByRole('textbox', { name: '样例输入 #1' }), { target: { value: input } });
    fireEvent.change(screen.getByRole('textbox', { name: '样例输出 #1' }), { target: { value: output } });
    expect(screen.getByRole('button', { name: '复制样例输出 #1' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: zhCN.authoring.coding.statementModeRaw }));
    const saved = screen.getByRole<HTMLTextAreaElement>('textbox', { name: zhCN.authoring.fieldStatement }).value;
    expect(saved).not.toMatch(/private input|private answer|cases\//);
    unmount();
    const { container } = render(<WorkbenchHarness {...props} initialStatement={saved} />);
    expect(screen.getByRole('textbox', { name: '样例输入 #1' })).toHaveValue(input);
    expect(screen.getByRole('textbox', { name: '样例输出 #1' })).toHaveValue(output);
    expect(Array.from(container.querySelectorAll('.md-prose pre'), pre => pre.textContent)).toEqual([input, output]);
    fireEvent.click(screen.getByRole('button', { name: '删除' }));
    expect(screen.queryByRole('button', { name: /复制样例/ })).toBeNull();
  });

  it('keeps an incrementally typed heading and whitespace in its field through Raw editing and reload', () => {
    const { unmount } = render(<WorkbenchHarness initialConfig={{}} />);
    const description = screen.getByLabelText(/题目描述/);
    const inputFormat = screen.getByLabelText(/输入格式/);
    fireEvent.change(inputFormat, { target: { value: 'One tree. ' } });
    const prose = '  Given a tree. \n\n';
    for (const suffix of ['#', '##', '## ', '## 输', '## 输入格式', '## 输入格式\n\n  A nested heading.  \n']) {
      fireEvent.change(description, { target: { value: prose + suffix } });
      expect(description).toHaveValue(prose + suffix);
      expect(inputFormat).toHaveValue('One tree. ');
    }

    fireEvent.click(screen.getByRole('button', { name: zhCN.authoring.coding.statementModeRaw }));
    const raw = screen.getByRole<HTMLTextAreaElement>('textbox', { name: zhCN.authoring.fieldStatement });
    const saved = raw.value.replace('One tree. ', '\n  Updated in Raw.  \n');
    fireEvent.change(raw, { target: { value: saved } });
    fireEvent.click(screen.getByRole('button', { name: zhCN.authoring.coding.statementModeStructured }));
    expect(screen.getByLabelText(/输入格式/)).toHaveValue('\n  Updated in Raw.  \n');

    unmount();
    render(<WorkbenchHarness initialConfig={{}} initialStatement={saved} />);
    expect(screen.getByLabelText(/题目描述/)).toHaveValue(prose + '## 输入格式\n\n  A nested heading.  \n');
    expect(screen.getByLabelText(/输入格式/)).toHaveValue('\n  Updated in Raw.  \n');
  });

  it('shows the selected plugin without a plugin selector', () => {
    render(<WorkbenchHarness initialConfig={{}} />);
    fireEvent.click(screen.getByRole('button', { name: '题目属性' }));
    expect(screen.getByText('plugin.oi_coding@1.0.0')).toBeVisible();
    expect(screen.queryByRole('combobox', { name: '题型插件' })).not.toBeInTheDocument();
  });

  it('projects the student-visible preview after grouping cases', () => {
    render(
      <WorkbenchHarness
        initialTab="judge"
        initialConfig={{
          judge_mode: 'standard',
          allowed_languages: ['cpp', 'python3'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          checker: { kind: 'custom_testlib', source_path: 'checker/spj.cpp' },
          cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
        }}
      />,
    );

    // Tab 2 should NOT have a duplicate problem-config-json-editor
    expect(screen.queryByTestId('problem-config-json-editor')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '子任务模式' }));

    // Switch to visibility tab and confirm checker & subtasks[].cases are stripped from student projection
    fireEvent.click(screen.getByTestId('coding-tab-visibility'));
    expect(screen.getByTestId('stripped-fields-list')).toHaveTextContent('checker');
    expect(screen.getByTestId('stripped-fields-list')).toHaveTextContent('subtasks[].cases');
    expect(screen.getByTestId('problem-config-json-editor')).toBeInTheDocument();

    const previewText = screen.getByTestId('student-visible-preview-json').textContent ?? '';
    expect(previewText).toContain('"judge_mode": "standard"');
    expect(previewText).toContain('"subtasks"');
    expect(previewText).not.toContain('cases/1.in');
    expect(previewText).not.toContain('checker/spj.cpp');
  });

  it('switches to interactive mode and browses test files and helpers', () => {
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

    fireEvent.click(screen.getByRole('button', { name: 'cases/' }));
    expect(screen.getByRole('button', { name: '1.in' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '1.out' })).toBeInTheDocument();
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
              cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out' }],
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
          cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 25 }],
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
          cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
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
        { path: 'cases/1.in', size_bytes: 64, mode: '0644', sha256: 'h1' },
        { path: 'cases/1.out', size_bytes: 64, mode: '0644', sha256: 'h2' },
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
          cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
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
          cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
        }}
      />,
    );

    expect(screen.getByTestId('coding-readiness-badge')).toHaveClass('badge-ok');
    expect(screen.getByTestId('coding-diagnostics-all-clear')).toBeInTheDocument();
  });
});
