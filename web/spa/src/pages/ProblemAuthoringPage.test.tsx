import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createMemoryRouter, MemoryRouter, Route, RouterProvider, Routes } from 'react-router-dom';
import { UnsavedChangesProvider } from '../components/ui/Dialog';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { authoringApi } from '../api/authoring';
import { problemsApi } from '../api/problems';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ProblemAuthoringPage } from './ProblemAuthoringPage';

vi.mock('../api/authoring', () => ({ authoringApi: {
  listPlugins: vi.fn(), getProblem: vi.fn(), getDatasetSummary: vi.fn(), archiveRevision: vi.fn(),
  deleteRevision: vi.fn(), listMaintainers: vi.fn(), revokeMaintainer: vi.fn(),
  listRevisions: vi.fn(), replaceGroupMembers: vi.fn(), uploadDatasetFiles: vi.fn(), uploadDatasetArchive: vi.fn(),
  updateDraft: vi.fn(), publishRevision: vi.fn(), readDatasetFile: vi.fn(), getDatasetDownloadUrl: vi.fn(() => '/download'),
} }));
vi.mock('../contexts/AuthContext', () => ({ useAuth: () => ({ user: { id: 'test-user' } }) }));
vi.mock('../components/plugin/PluginSlotFrame', () => ({ PluginSlotFrame: () => null }));
vi.mock('../api/problems', () => ({ problemsApi: { list: vi.fn() } }));

const config = { judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
  cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }] };
const problem = { id: 'p1', title: 'Problem', slug: 'P1000', visibility: 'private' as const,
  plugin_id: 'plugin.oi_coding', plugin_version: '1.0.0', statement_md: '', draft_config: config,
  draft_version: 2, draft_dataset_digest: 'digest', created_by: 'u1', created_at: '', updated_at: '' };
const dataset = { dataset_digest: 'digest', file_count: 1, total_bytes: 1,
  files: [{ path: 'keep.txt', size_bytes: 1, mode: '0644', sha256: 'abc' }] };

beforeEach(() => {
  vi.resetAllMocks();
  localStorage.clear();
  vi.mocked(problemsApi.list).mockResolvedValue({ problems: [problem] });
  vi.mocked(authoringApi.listPlugins).mockResolvedValue({ plugins: [] });
  vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem });
  vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue(dataset);
  vi.mocked(authoringApi.listRevisions).mockResolvedValue({ revisions: [] });
  vi.mocked(authoringApi.uploadDatasetFiles).mockResolvedValue({ dataset, draftVersion: 3, draftConfig: undefined });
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
  it('keeps the selected archive available after a failed import and preserves direct edits on cancel', async () => {
    await enterDirectCase();
    vi.mocked(authoringApi.uploadDatasetArchive).mockRejectedValueOnce(new Error('Import unavailable'));
    const file = new File(['archive'], 'samples.zip');
    fireEvent.change(document.querySelector('input[type=file]')!, { target: { files: [file] } });
    expect(screen.getByRole('alertdialog')).toHaveTextContent('samples.zip');
    expect(authoringApi.uploadDatasetArchive).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '导入' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Import unavailable');
    expect(screen.getByRole('alertdialog')).toHaveTextContent('samples.zip');
    fireEvent.click(screen.getByRole('button', { name: '取消' }));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('hello\n');
  });

  it('returns to the history sheet when deleting the last revision removes the trigger', async () => {
    const user = userEvent.setup();
    const revision = { ...problem, id: 'rev', problem_id: 'p1', revision_no: 1, problem_config: config, published_by: 'u1' };
    vi.mocked(authoringApi.listRevisions).mockResolvedValue({ revisions: [revision] });
    vi.mocked(authoringApi.deleteRevision).mockResolvedValue({ status: 'ok' });
    await enterDirectCase();
    const history = screen.getByRole('button', { name: /版本历史/ });
    await user.click(history);
    const remove = screen.getByRole('button', { name: '删除未引用版本' });
    await user.click(remove);
    await user.keyboard('{Escape}');
    await waitFor(() => expect(remove).toHaveFocus());
    await user.keyboard('{Enter}');
    await user.click(screen.getByRole('button', { name: '删除未引用版本' }));
    await waitFor(() => expect(remove).not.toBeInTheDocument());
    await waitFor(() => expect(screen.getByRole('button', { name: '关闭' })).toHaveFocus());
    await user.keyboard('{Enter}');
    await waitFor(() => expect(history).toHaveFocus());
  });

  it('leaves keyboard focus in the maintainers sheet after removing a collaborator', async () => {
    const user = userEvent.setup();
    vi.mocked(authoringApi.listMaintainers).mockResolvedValue({ maintainers: [
      { problem_id: 'p1', user_id: 'assistant', created_at: '2026-01-01T00:00:00Z' },
    ] });
    vi.mocked(authoringApi.revokeMaintainer).mockResolvedValue({ status: 'ok' });
    await enterDirectCase();
    const more = screen.getByRole('button', { name: '更多' });
    await user.click(more);
    await user.click(await screen.findByRole('menuitem', { name: '协作者' }));
    await user.click(await screen.findByRole('button', { name: '移除' }));
    expect(screen.getByRole('alertdialog')).toHaveTextContent('assistant');
    await user.click(screen.getByRole('button', { name: '移除' }));
    await waitFor(() => expect(screen.queryByText('assistant')).not.toBeInTheDocument());
    await waitFor(() => expect(screen.getByRole('button', { name: '关闭' })).toHaveFocus());
    await user.keyboard('{Enter}');
    await waitFor(() => expect(more).toHaveFocus());
  });

  it('requires confirmation and retries archiving without losing local case edits', async () => {
    const revision = { ...problem, id: 'rev', problem_id: 'p1', revision_no: 3, problem_config: config, published_by: 'u1' };
    vi.mocked(authoringApi.listRevisions).mockResolvedValue({ revisions: [revision] });
    vi.mocked(authoringApi.archiveRevision).mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce({ revision: { ...revision, archived_at: '2026-01-01T00:00:00Z' } });
    await enterDirectCase();
    fireEvent.click(screen.getByRole('button', { name: /版本历史/ }));
    expect(screen.getByRole('dialog')).toHaveTextContent('v3');
    fireEvent.click(screen.getByRole('button', { name: '归档' }));
    expect(authoringApi.archiveRevision).not.toHaveBeenCalled();
    expect(screen.getByRole('alertdialog')).toHaveTextContent('v3');
    fireEvent.click(screen.getByRole('button', { name: '归档' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('offline');
    fireEvent.click(screen.getByRole('button', { name: '归档' }));
    expect(await screen.findByText('已归档')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '关闭' }));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('hello\n');
  });
  it('restores unsaved test input and output after closing and reopening the editor', async () => {
    const view = render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'direct' } });
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: 'unsubmitted input\n' } });
    fireEvent.change(screen.getByLabelText('直接填写期望输出'), { target: { value: 'unsubmitted answer\n' } });
    view.unmount();
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('unsubmitted input\n');
    expect(screen.getByLabelText('直接填写期望输出')).toHaveValue('unsubmitted answer\n');
    expect(authoringApi.updateDraft).not.toHaveBeenCalled();
  });

  it('clears local recovery after saving when the server returns reordered JSON keys', async () => {
    const savedConfig = {
      cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
      allowed_languages: ['cpp'],
      judge_mode: 'standard',
      memory_limit_mb: 256,
      time_limit_ms: 1000,
    };
    const savedFiles = ['cases/1.in', 'cases/1.out'].map((path) => ({ ...dataset.files[0], path }));
    const savedProblem = { ...problem, draft_version: 4, draft_config: savedConfig };
    vi.mocked(authoringApi.updateDraft).mockResolvedValue({ problem: savedProblem });
    vi.mocked(authoringApi.getDatasetSummary)
      .mockResolvedValueOnce(dataset)
      .mockResolvedValue({ ...dataset, file_count: 2, files: savedFiles });
    const view = render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'direct' } });
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: '1 2\n' } });
    fireEvent.change(screen.getByLabelText('直接填写期望输出'), { target: { value: '3\n' } });
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await screen.findByText('草稿已保存');
    view.unmount();

    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: savedProblem });
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    expect(screen.queryByText('已恢复此浏览器中未保存的草稿修改。')).not.toBeInTheDocument();
    expect(screen.getByLabelText('测试点数据模式')).toHaveValue('path');
  });

  it('persists only the selected row and keeps other changes for the next draft save', async () => {
    await enterDirectCase();
    fireEvent.change(screen.getByLabelText('题目标题'), { target: { value: 'Unsaved title' } });
    fireEvent.change(screen.getByLabelText('时间限制（毫秒）'), { target: { value: '2500' } });
    fireEvent.click(screen.getByRole('button', { name: /添加测试点/ }));
    expect(screen.getAllByLabelText('测试点数据模式')[1]).toHaveValue('direct');
    fireEvent.change(screen.getAllByLabelText('直接填写输入数据')[1], { target: { value: 'other input' } });
    fireEvent.change(screen.getAllByLabelText('直接填写期望输出')[1], { target: { value: 'other output' } });
    const files = ['cases/1.in', 'cases/1.out'].map((path) => ({ ...dataset.files[0], path }));
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue({ ...dataset, file_count: 2, files });
    fireEvent.click(screen.getAllByRole('button', { name: '保存' })[0]);
    await waitFor(() => expect(screen.getAllByLabelText('测试点数据模式')[0]).toHaveValue('path'));
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('other input');
    expect(screen.getByLabelText('直接填写期望输出')).toHaveValue('other output');
    expect(screen.getByLabelText('题目标题')).toHaveValue('Unsaved title');
    expect(screen.getByDisplayValue('cases/1.in')).toBeVisible();
    expect(screen.getByDisplayValue('cases/1.out')).toBeVisible();
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', {
      expected_draft_version: 2,
      draft_config: config,
      dataset_files: [{ path: 'cases/1.in', content: 'hello\n' }, { path: 'cases/1.out', content: 'world\n' }],
    });
    fireEvent.click(screen.getByTestId('coding-tab-testdata'));
    fireEvent.click(screen.getByRole('button', { name: 'cases/' }));
    expect(screen.getByRole('button', { name: '1.in' })).toBeVisible();
    expect(screen.getByRole('button', { name: '1.out' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('p1', expect.objectContaining({
      expected_draft_version: 4,
      title: 'Unsaved title',
      draft_config: expect.objectContaining({ time_limit_ms: 2500 }),
      dataset_files: [{ path: 'cases/2.in', content: 'other input' }, { path: 'cases/2.out', content: 'other output' }],
    })));
  });

  it('does not show another dataset when the summary changes after saving', async () => {
    await enterDirectCase();
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue({ ...dataset, dataset_digest: 'changed' });
    fireEvent.click(screen.getByRole('button', { name: /^保存$/ }));
    await screen.findByRole('button', { name: '重新加载数据包清单' });
    expect(screen.getByLabelText('测试点数据模式')).toHaveValue('path');
    expect(screen.getByLabelText('测试点数据模式')).toBeDisabled();
  });

  it('preserves newer input typed during a row save', async () => {
    await enterDirectCase();
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled();
    fireEvent.change(screen.getByLabelText('直接填写输入数据'), { target: { value: 'later' } });
    await screen.findByText('当前测试点已保存，其他修改未提交');
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('later');
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('p1', expect.objectContaining({
      expected_draft_version: 4,
      dataset_files: [{ path: 'cases/1.in', content: 'later' }],
    })));
  });

  it('keeps direct data editable after a failed row save', async () => {
    vi.mocked(authoringApi.updateDraft).mockRejectedValueOnce(new Error('draft version conflict'));
    await enterDirectCase();
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    expect(await screen.findByText('draft version conflict')).toBeInTheDocument();
    expect(screen.getByLabelText('直接填写输入数据')).toHaveValue('hello\n');
    expect(screen.getByLabelText('直接填写期望输出')).toHaveValue('world\n');
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled();
    fireEvent.click(screen.getByRole('button', { name: '保存' }));
    await waitFor(() => expect(screen.getByLabelText('测试点数据模式')).toHaveValue('path'));
    expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('p1', expect.objectContaining({
      expected_draft_version: 2,
      dataset_files: [{ path: 'cases/1.in', content: 'hello\n' }, { path: 'cases/1.out', content: 'world\n' }],
    }));
  });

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
        { path: 'cases/1.in', content: 'hello\n' },
        { path: 'cases/1.out', content: 'world\n' },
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

  it('preserves BOMs and skips unchanged bytes when saving a linked case as direct data', async () => {
    const savedConfig = config;
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: savedConfig } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue({ ...dataset, files: [
      { path: 'cases/1.in', size_bytes: 6, mode: '0644', sha256: 'a' },
      { path: 'cases/1.out', size_bytes: 6, mode: '0644', sha256: 'b' },
    ] });
    vi.mocked(authoringApi.readDatasetFile).mockImplementation(async (_id, path) => ({
      content_base64: btoa('\xEF\xBB\xBF' + (path.endsWith('.in') ? 'hello\n' : 'world\n')),
    }));
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    expect(screen.getByLabelText('测试点数据模式')).toHaveValue('path');
    expect(authoringApi.readDatasetFile).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText('测试点数据模式'), { target: { value: 'direct' } });
    expect(await screen.findByLabelText('直接填写输入数据')).toHaveValue('\uFEFFhello\n');
    expect(screen.getByLabelText('直接填写期望输出')).toHaveValue('\uFEFFworld\n');
    fireEvent.click(screen.getByRole('button', { name: /^保存$/ }));
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({
      expected_draft_version: 2, dataset_files: [],
    })));
  });

  it('does not edit or reorder files while the summary is unavailable, and retries without discarding edits', async () => {
    vi.mocked(authoringApi.getDatasetSummary).mockRejectedValueOnce(new Error('unavailable'));
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    expect(screen.getByLabelText('测试点数据模式')).toBeDisabled();
    expect(screen.getByRole('button', { name: '移除' })).toBeDisabled();
    expect(screen.getByRole('button', { name: '保存草稿' })).toBeDisabled();
    fireEvent.change(screen.getByLabelText('题目标题'), { target: { value: 'Unsaved title' } });
    fireEvent.click(screen.getByRole('button', { name: '重新加载数据包清单' }));
    await waitFor(() => expect(screen.getByLabelText('测试点数据模式')).toBeEnabled());
    expect(screen.getByLabelText('题目标题')).toHaveValue('Unsaved title');
    expect(authoringApi.updateDraft).not.toHaveBeenCalled();
  });

  it('keeps both scoring branches in JSON until the author resolves the conflict', async () => {
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-visibility'));
    const raw = JSON.stringify({ ...config, subtasks: [{ id: 'a', points: 100, cases: config.cases }] });
    fireEvent.change(screen.getByTestId('problem-config-json-editor'), { target: { value: raw } });
    expect(screen.getAllByText(/不能同时配置平铺测试点与子任务/).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByTestId('coding-tab-judge'));
    expect(screen.getByRole('button', { name: '平铺测试点' })).toBeDisabled();
    fireEvent.click(screen.getByTestId('coding-tab-visibility'));
    expect(screen.getByTestId('problem-config-json-editor')).toHaveValue(raw);
  });

  it('commits repeated removals with the original file positions and draft version', async () => {
    const cases = [1, 2, 3, 4].map((n) => ({ id: String(n), input: `cases/${n}.in`, output: `cases/${n}.out`, points: n }));
    const files = cases.flatMap((row) => [row.input, row.output]).map((path) => ({ ...dataset.files[0], path }));
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: { ...config, cases } } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue({ ...dataset, files });
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    fireEvent.click(screen.getAllByRole('button', { name: '移除' })[1]);
    fireEvent.click(screen.getAllByRole('button', { name: '移除' })[0]);
    expect(screen.getAllByLabelText('用例标识').map((el) => el.getAttribute('value'))).toEqual(['1', '2']);
    fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({
      expected_draft_version: 2, dataset_case_sources: [3, 4], dataset_files: [],
      draft_config: { ...config, cases: [{ ...cases[0], points: 3 }, { ...cases[1], points: 4 }] },
    })));
  });

  it('keeps unreadable files linked and lets another case open independently', async () => {
    const savedConfig = { ...config, cases: [
      { id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 50 },
      { id: '2', input: 'cases/2.in', output: 'cases/2.out', points: 50 },
    ] };
    const files = ['cases/1.in', 'cases/1.out', 'cases/2.in', 'cases/2.out'].map((path) =>
      ({ path, size_bytes: 1, mode: '0644', sha256: path }));
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...problem, draft_config: savedConfig } });
    vi.mocked(authoringApi.getDatasetSummary).mockResolvedValue({ ...dataset, files });
    vi.mocked(authoringApi.readDatasetFile).mockImplementation(async (_id, path) => {
      if (path === 'cases/1.in') throw new Error('file too large');
      return { content_base64: btoa(path.endsWith('.in') ? 'readable input' : 'readable output') };
    });
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    fireEvent.click(await screen.findByTestId('coding-tab-judge'));
    const modes = screen.getAllByLabelText('测试点数据模式');
    fireEvent.change(modes[0], { target: { value: 'direct' } });
    expect(await screen.findByText('file too large')).toBeInTheDocument();
    expect(modes[0]).toHaveValue('path');
    fireEvent.change(modes[1], { target: { value: 'direct' } });
    expect(await screen.findByLabelText('直接填写输入数据')).toHaveValue('readable input');
  });
});

describe('objective authoring workbench integration', () => {
  const objectiveProblem = {
    id: 'p-obj-1',
    title: 'Untitled Problem',
    slug: null,
    visibility: 'private' as const,
    plugin_id: 'builtin.objective',
    plugin_version: '1.0.0',
    statement_md: '',
    draft_config: {
      kind: 'single_choice',
      points: 2,
      options: [
        { option_id: 'opt_a', content_md: '' },
        { option_id: 'opt_b', content_md: '' },
        { option_id: 'opt_c', content_md: '' },
        { option_id: 'opt_d', content_md: '' },
      ],
      answer_key: 'opt_a',
      explanation_md: '',
      show_explanation_in_practice: false,
    },
    draft_version: 1,
    draft_dataset_digest: null,
    created_by: 'u1',
    created_at: '',
    updated_at: '',
  };

  it('guards unsaved work, defers to text controls and IME, then releases navigation after saving', async () => {
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: objectiveProblem });
    vi.mocked(authoringApi.updateDraft).mockResolvedValue({ problem: { ...objectiveProblem, title: 'New stem', statement_md: 'New stem', draft_version: 2 } });
    const router = createMemoryRouter([
      { path: '/authoring/problems/:problemId', element: <UnsavedChangesProvider><ProblemAuthoringPage /></UnsavedChangesProvider> },
      { path: '/authoring/problems', element: <div>List</div> },
    ], { initialEntries: ['/authoring/problems/p-obj-1'] });
    render(<LocaleProvider><RouterProvider router={router} /></LocaleProvider>);
    const stem = await screen.findByTestId('objective-stem-input');
    fireEvent.change(stem, { target: { value: 'New stem' } });
    fireEvent.keyDown(stem, { key: 's', ctrlKey: true });
    fireEvent.keyDown(window, { key: 's', ctrlKey: true, isComposing: true });
    expect(authoringApi.updateDraft).not.toHaveBeenCalled();
    const back = screen.getByRole('link', { name: /返回列表/ });
    fireEvent.click(back);
    expect(await screen.findByRole('alertdialog')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '取消' }));
    expect(stem).toHaveValue('New stem');
    fireEvent.keyDown(window, { key: 's', metaKey: true });
    expect(await screen.findByText('草稿已保存')).toBeVisible();
    const leave = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(leave);
    expect(leave.defaultPrevented).toBe(false);
  });

  it('guards unapplied inline properties on navigation, cancel and draft save', async () => {
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: objectiveProblem });
    const router = createMemoryRouter([
      { path: '/authoring/problems/:problemId', element: <UnsavedChangesProvider><ProblemAuthoringPage /></UnsavedChangesProvider> },
      { path: '/authoring/problems', element: <div>List</div> },
    ], { initialEntries: ['/authoring/problems/p-obj-1'] });
    render(<LocaleProvider><RouterProvider router={router} /></LocaleProvider>);
    const properties = await screen.findByRole('button', { name: '题目属性' });
    const save = screen.getByRole('button', { name: '保存草稿' });
    fireEvent.click(properties);
    const code = screen.getByRole('textbox', { name: '短标识' });
    expect(code).toHaveFocus();
    expect(properties).toHaveAttribute('aria-expanded', 'true');
    fireEvent.change(code, { target: { value: 'DraftCode' } });
    expect(save).toBeDisabled();
    fireEvent.keyDown(window, { key: 's', ctrlKey: true });
    expect(authoringApi.updateDraft).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('link', { name: /返回列表/ }));
    expect(await screen.findByRole('alertdialog')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '取消' }));
    expect(code).toHaveValue('DraftCode');
    fireEvent.click(screen.getByRole('button', { name: '取消' }));
    expect(screen.getByRole('alertdialog')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '放弃修改' }));
    expect(properties).toHaveAttribute('aria-expanded', 'false');
    await waitFor(() => expect(properties).toHaveFocus());
    expect(save).toBeEnabled();
    fireEvent.click(properties);
    expect(screen.getByRole('textbox', { name: '短标识' })).toHaveValue('');
    fireEvent.change(screen.getByRole('combobox', { name: '可见性' }), { target: { value: 'public' } });
    fireEvent.click(screen.getByRole('button', { name: '应用' }));
    expect(properties).toHaveFocus();
    fireEvent.click(save);
    expect(await screen.findByText('草稿已保存')).toBeVisible();
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('p-obj-1', expect.objectContaining({ visibility: 'public' }));
  });

  it('allows an unfinished objective stem in a saved draft, but not at publication', async () => {
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: objectiveProblem });
    vi.mocked(authoringApi.updateDraft).mockResolvedValue({ problem: { ...objectiveProblem, draft_version: 2 } });
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p-obj-1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    const stem = await screen.findByTestId('objective-stem-input');
    fireEvent.change(stem, { target: { value: '   ' } });
    expect(screen.getByTestId('objective-stem-required')).toHaveTextContent('填写题干');
    expect(screen.getByTestId('publish-revision-btn')).toBeDisabled();
    fireEvent.keyDown(window, { key: 's', ctrlKey: true });
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalledWith('p-obj-1',
      expect.objectContaining({ statement_md: '   ' })));
    fireEvent.change(stem, { target: { value: 'Which language runs in browsers?' } });
    expect(screen.queryByTestId('objective-stem-required')).not.toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId('publish-revision-btn')).toBeEnabled());
  });

  it('does not let the parent save shortcut overwrite a group being edited', async () => {
    const group = { ...problem, problem_kind: 'group' as const, plugin_id: '', plugin_version: '',
      draft_config: {}, group_members: [], title: 'Previous group title' };
    const saved = { ...group, title: 'Edited group title', draft_version: 4 };
    vi.mocked(authoringApi.getProblem).mockResolvedValueOnce({ problem: group }).mockResolvedValue({ problem: saved });
    vi.mocked(authoringApi.updateDraft).mockResolvedValue({ problem: { ...saved, draft_version: 3 } });
    vi.mocked(authoringApi.replaceGroupMembers).mockResolvedValue({ problem: saved });
    render(<LocaleProvider><MemoryRouter initialEntries={['/authoring/problems/p1']}><Routes>
      <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
    </Routes></MemoryRouter></LocaleProvider>);
    const title = await screen.findByTestId('group-title-input');
    fireEvent.change(title, { target: { value: 'Edited group title' } });
    fireEvent.keyDown(window, { key: 's', ctrlKey: true });
    expect(await screen.findByText('题组与成员已保存。')).toBeVisible();
    expect(authoringApi.updateDraft).toHaveBeenCalledTimes(1);
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({ title: saved.title }));
    expect(title).toHaveValue('Edited group title');
  });

  it('hides Dataset Workspace, supports Ctrl+S save, and restores local draft recovery', async () => {
    vi.mocked(problemsApi.list).mockResolvedValue({ problems: [objectiveProblem] });
    vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: objectiveProblem });
    vi.mocked(authoringApi.updateDraft).mockResolvedValue({
      problem: { ...objectiveProblem, draft_version: 2 },
    });

    const view = render(
      <LocaleProvider>
        <MemoryRouter initialEntries={['/authoring/problems/p-obj-1']}>
          <Routes>
            <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
          </Routes>
        </MemoryRouter>
      </LocaleProvider>,
    );

    expect(await screen.findByTestId('objective-authoring-workbench')).toBeInTheDocument();
    expect(screen.queryByTestId('authoring-workbench-3col')).not.toBeInTheDocument();
    expect(screen.queryByText('数据包清单摘要')).not.toBeInTheDocument();

    fireEvent.change(screen.getByTestId('objective-stem-input'), {
      target: { value: 'Which language runs in browsers?' },
    });
    expect(screen.getByTestId('objective-title-input')).toHaveValue('Which language runs in browsers?');

    // Unmount and remount to verify localStorage recovery before saving
    view.unmount();
    render(
      <LocaleProvider>
        <MemoryRouter initialEntries={['/authoring/problems/p-obj-1']}>
          <Routes>
            <Route path="/authoring/problems/:problemId" element={<ProblemAuthoringPage />} />
          </Routes>
        </MemoryRouter>
      </LocaleProvider>,
    );

    expect(await screen.findByTestId('objective-stem-input')).toHaveValue(
      'Which language runs in browsers?',
    );
    expect(screen.getByText('已恢复此浏览器中未保存的草稿修改。')).toBeInTheDocument();

    // Press Ctrl+S to save draft
    fireEvent.keyDown(window, { key: 's', ctrlKey: true });
    await waitFor(() =>
      expect(authoringApi.updateDraft).toHaveBeenCalledWith(
        'p-obj-1',
        expect.objectContaining({
          title: 'Which language runs in browsers?',
          statement_md: 'Which language runs in browsers?',
          expected_draft_version: 1,
        }),
      ),
    );
  });
});
