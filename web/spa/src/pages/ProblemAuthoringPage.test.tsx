import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { authoringApi } from '../api/authoring';
import { problemsApi } from '../api/problems';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ProblemAuthoringPage } from './ProblemAuthoringPage';

vi.mock('../api/authoring', () => ({ authoringApi: {
  listPlugins: vi.fn(), getProblem: vi.fn(), getDatasetSummary: vi.fn(),
  listRevisions: vi.fn(), listMaintainers: vi.fn(), uploadDatasetFiles: vi.fn(),
  updateDraft: vi.fn(), publishRevision: vi.fn(), readDatasetFile: vi.fn(), getDatasetDownloadUrl: vi.fn(() => '/download'),
} }));
vi.mock('../components/plugin/PluginSlotFrame', () => ({ PluginSlotFrame: () => null }));
vi.mock('../api/problems', () => ({ problemsApi: { list: vi.fn() } }));

const config = { judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
  cases: [{ id: '01', input: 'original.in', output: 'original.out', points: 100 }] };
const problem = { id: 'p1', title: 'Problem', slug: 'P1000', visibility: 'private' as const,
  plugin_id: 'plugin.oi_coding', plugin_version: '1.0.0', statement_md: '', draft_config: config,
  draft_version: 2, created_by: 'u1', created_at: '', updated_at: '' };
const dataset = { dataset_digest: 'digest', file_count: 1, total_bytes: 1,
  files: [{ path: 'keep.txt', size_bytes: 1, mode: '0644', sha256: 'abc' }] };

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(problemsApi.list).mockResolvedValue({ problems: [problem] });
  vi.mocked(authoringApi.listPlugins).mockResolvedValue({ plugins: [] });
  vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem });
  vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue(dataset);
  vi.mocked(authoringApi.listRevisions).mockResolvedValue({ revisions: [] });
  vi.mocked(authoringApi.listMaintainers).mockResolvedValue({ maintainers: [] });
  vi.mocked(authoringApi.uploadDatasetFiles).mockResolvedValue({ dataset, draftVersion: 3 });
  vi.mocked(authoringApi.updateDraft).mockResolvedValue({ problem: { ...problem, draft_version: 4 } });
  vi.mocked(authoringApi.publishRevision).mockResolvedValue({ revision: { revision_no: 1 } } as never);
});

async function enterDirectCase() {
  render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
    <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
  </Routes></MemoryRouter></LocaleProvider>);
  fireEvent.click(await screen.findByTestId('coding-tab-judge'));
  fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'direct' } });
  fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: 'hello\n' } });
  fireEvent.change(screen.getByLabelText('直接填写期望输出'), { target: { value: 'world\n' } });
}

describe('direct case data', () => {
  it.each(['save', 'publish'])('saves files and configuration atomically before %s', async (action) => {
    await enterDirectCase();
    if (action === 'save') fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    else {
      fireEvent.click(screen.getByTestId('publish-revision-btn'));
      fireEvent.click(screen.getByRole('button', { name: '保存并发布' }));
    }
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalled());
    expect(authoringApi.uploadDatasetFiles).not.toHaveBeenCalled();
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({
      expected_draft_version: 2,
      dataset_files: [
        { path: 'case/01.in', content: 'hello\n' },
        { path: 'case/01.out', content: 'world\n' },
      ],
    }));
    if (action === 'publish') await waitFor(() => expect(authoringApi.publishRevision).toHaveBeenCalledWith('p1', 4));
  });

  it('does not publish when the atomic save fails', async () => {
    vi.mocked(authoringApi.updateDraft).mockRejectedValue(new Error('save failed'));
    await enterDirectCase();
    fireEvent.click(screen.getByTestId('publish-revision-btn'));
    fireEvent.click(screen.getByRole('button', { name: '保存并发布' }));
    expect(await screen.findByText('save failed')).toBeInTheDocument();
    expect(authoringApi.publishRevision).not.toHaveBeenCalled();
  });

  it('reopens direct data and does not rewrite it on an unchanged save', async () => {
    const savedConfig = { ...config, cases: [{ ...config.cases[0], input: 'case/01.in', output: 'case/01.out' }] };
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: savedConfig } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue({ ...dataset, files: [
      { path: 'case/01.in', size_bytes: 6, mode: '0644', sha256: 'a' },
      { path: 'case/01.out', size_bytes: 6, mode: '0644', sha256: 'b' },
    ] });
    vi.mocked(authoringApi.readDatasetFile).mockImplementation(async (_id, path) => ({
      content_base64: btoa(path.endsWith('.in') ? 'hello\n' : 'world\n'),
    }));
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    expect(await screen.findByLabelText('直接填写输入数据')).toHaveValue('hello\n');
    expect(screen.getByLabelText('直接填写期望输出')).toHaveValue('world\n');
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({
      expected_draft_version: 2, dataset_files: [],
    })));
  });

  it('retains a subsequent file manager edit when the draft is saved', async () => {
    const savedConfig = { ...config, cases: [{ ...config.cases[0], input: 'case/01.in', output: 'case/01.out' }] };
    const savedDataset = { ...dataset, files: [
      { path: 'case/01.in', size_bytes: 6, mode: '0644', sha256: 'a' },
      { path: 'case/01.out', size_bytes: 6, mode: '0644', sha256: 'b' },
    ] };
    let input = 'hello\n';
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: savedConfig } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue(savedDataset);
    vi.mocked(authoringApi.readDatasetFile).mockImplementation(async (_id, path) => ({
      content_base64: btoa(path.endsWith('.in') ? input : 'world\n'),
    }));
    vi.mocked(authoringApi.uploadDatasetFiles).mockImplementation(async () => {
      input = 'edited\n';
      return { dataset: savedDataset, draftVersion: 3 };
    });
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    expect(await screen.findByLabelText('直接填写输入数据')).toHaveValue('hello\n');
    fireEvent.click(screen.getByTestId('coding-tab-testdata'));
    fireEvent.click(screen.getByRole('button', { name: 'case/' }));
    fireEvent.click(screen.getByRole('button', { name: '01.in' }));
    const editor = await waitFor(() => {
      const matches = screen.getAllByDisplayValue(/hello/);
      const fileEditor = matches.find((element) => !element.hasAttribute('aria-label'));
      expect(fileEditor).toBeDefined();
      return fileEditor!;
    });
    fireEvent.change(editor, { target: { value: 'edited\n' } });
    fireEvent.click(within(editor.parentElement!).getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.uploadDatasetFiles).toHaveBeenCalled());
    fireEvent.click(screen.getByTestId('coding-tab-judge'));
    await waitFor(() => expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('edited\n'));
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({
      expected_draft_version: 3, dataset_files: [],
    })));
  });

  it('keeps unsaved direct data when an unrelated workspace file is edited', async () => {
    const changed = { ...dataset, files: [{ ...dataset.files[0], sha256: 'updated' }] };
    vi.mocked(authoringApi.readDatasetFile).mockResolvedValue({ content_base64: btoa('old') });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValueOnce(dataset).mockResolvedValue(changed);
    vi.mocked(authoringApi.uploadDatasetFiles).mockResolvedValue({ dataset: changed, draftVersion: 3 });
    await enterDirectCase();
    fireEvent.click(screen.getByTestId('coding-tab-testdata'));
    fireEvent.click(screen.getByRole('button', { name: 'keep.txt' }));
    const editor = await screen.findByDisplayValue('old');
    fireEvent.change(editor, { target: { value: 'new' } });
    fireEvent.click(within(editor.parentElement!).getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.uploadDatasetFiles).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByDisplayValue('new')).not.toBeInTheDocument());
    fireEvent.click(screen.getByTestId('coding-tab-judge'));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('hello\n');
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({
      expected_draft_version: 3,
      dataset_files: [{ path: 'case/01.in', content: 'hello\n' }, { path: 'case/01.out', content: 'world\n' }],
    })));
  });

  it('keeps the old version when workspace and direct edits touch the same file', async () => {
    const savedConfig = { ...config, cases: [{ ...config.cases[0], input: 'case/01.in', output: 'case/01.out' }] };
    const savedDataset = { ...dataset, files: [
      { path: 'case/01.in', size_bytes: 3, mode: '0644', sha256: 'a' },
      { path: 'case/01.out', size_bytes: 3, mode: '0644', sha256: 'b' },
    ] };
    const changed = { ...savedDataset, files: [{ ...savedDataset.files[0], sha256: 'new' }, savedDataset.files[1]] };
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: savedConfig } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValueOnce(savedDataset).mockResolvedValue(changed);
    vi.mocked(authoringApi.readDatasetFile).mockImplementation(async (_id, path) => ({
      content_base64: btoa(path.endsWith('.in') ? 'old input' : 'old output'),
    }));
    vi.mocked(authoringApi.uploadDatasetFiles).mockResolvedValue({ dataset: changed, draftVersion: 3 });
    vi.mocked(authoringApi.updateDraft).mockRejectedValue(new Error('draft version conflict'));
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    fireEvent.change(await screen.findByLabelText('直接填写输入数据'), { target: { value: 'unsaved' } });
    fireEvent.click(screen.getByTestId('coding-tab-testdata'));
    fireEvent.click(screen.getByRole('button', { name: 'case/' }));
    fireEvent.click(screen.getByRole('button', { name: '01.in' }));
    const editor = await screen.findByDisplayValue('old input');
    fireEvent.change(editor, { target: { value: 'workspace edit' } });
    fireEvent.click(within(editor.parentElement!).getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(screen.queryByDisplayValue('workspace edit')).not.toBeInTheDocument());
    fireEvent.click(screen.getByTestId('coding-tab-judge'));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('unsaved');
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    expect(await screen.findByText('draft version conflict')).toBeInTheDocument();
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({ expected_draft_version: 2 }));
  });

  it('does not replace direct edits made while old file contents are loading', async () => {
    const savedConfig = { ...config, cases: [{ ...config.cases[0], input: 'case/01.in', output: 'case/01.out' }] };
    const savedDataset = { ...dataset, files: [
      { path: 'case/01.in', size_bytes: 3, mode: '0644', sha256: 'a' },
      { path: 'case/01.out', size_bytes: 3, mode: '0644', sha256: 'b' },
    ] };
    let resolveInput!: (value: { content_base64: string }) => void;
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: savedConfig } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue(savedDataset);
    vi.mocked(authoringApi.readDatasetFile).mockImplementation((_id, path) => path.endsWith('.in')
      ? new Promise((resolve) => { resolveInput = resolve; })
      : Promise.resolve({ content_base64: btoa('old output') }));
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    await waitFor(() => expect(resolveInput).toBeDefined());
    fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'direct' } });
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: 'new input' } });
    await act(async () => { resolveInput({ content_base64: btoa('old input') }); });
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('new input');
  });

  it('reopens readable direct cases even when another case cannot be read', async () => {
    const savedConfig = { ...config, cases: [
      { id: '01', input: 'case/01.in', output: 'case/01.out', points: 50 },
      { id: '02', input: 'case/02.in', output: 'case/02.out', points: 50 },
    ] };
    const files = ['case/01.in', 'case/01.out', 'case/02.in', 'case/02.out'].map((path) =>
      ({ path, size_bytes: 1, mode: '0644', sha256: path }));
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: savedConfig } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue({ ...dataset, files });
    vi.mocked(authoringApi.readDatasetFile).mockImplementation(async (_id, path) => {
      if (path === 'case/01.in') throw new Error('file too large');
      return { content_base64: btoa(path.endsWith('.in') ? 'readable input' : 'readable output') };
    });
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    expect(await screen.findByLabelText('直接填写输入数据')).toHaveValue('readable input');
    expect(screen.getByText('file too large')).toBeInTheDocument();
  });
});
