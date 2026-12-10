import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { authoringApi } from '../api/authoring';
import { problemsApi } from '../api/problems';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ProblemAuthoringPage } from './ProblemAuthoringPage';

vi.mock('../api/authoring', () => ({ authoringApi: {
  listPlugins: vi.fn(), getProblem: vi.fn(), getDatasetSummary: vi.fn(),
  listRevisions: vi.fn(), listMaintainers: vi.fn(), uploadDatasetFiles: vi.fn(),
  updateDraft: vi.fn(), publishRevision: vi.fn(),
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
  it.each(['save', 'publish'])('synchronizes files before %s using the updated draft version', async (action) => {
    await enterDirectCase();
    if (action === 'save') fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
    else {
      fireEvent.click(screen.getByTestId('publish-revision-btn'));
      fireEvent.click(screen.getByRole('button', { name: '保存并发布' }));
    }
    await waitFor(() => expect(authoringApi.updateDraft).toHaveBeenCalled());
    expect(authoringApi.uploadDatasetFiles).toHaveBeenCalledWith('p1', [
      { path: 'case/01.in', content: 'hello\n', mode: '0644' },
      { path: 'case/01.out', content: 'world\n', mode: '0644' },
    ]);
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('p1', expect.objectContaining({
      expected_draft_version: 3,
      draft_config: expect.objectContaining({ cases: [expect.objectContaining({ input: 'case/01.in', output: 'case/01.out' })] }),
    }));
    if (action === 'publish') await waitFor(() => expect(authoringApi.publishRevision).toHaveBeenCalledWith('p1', 4));
  });

  it('does not save or publish if synchronizing the files fails', async () => {
    vi.mocked(authoringApi.uploadDatasetFiles).mockRejectedValue(new Error('upload failed'));
    await enterDirectCase();
    fireEvent.click(screen.getByTestId('publish-revision-btn'));
    fireEvent.click(screen.getByRole('button', { name: '保存并发布' }));
    expect(await screen.findByText('upload failed')).toBeInTheDocument();
    expect(authoringApi.updateDraft).not.toHaveBeenCalled();
    expect(authoringApi.publishRevision).not.toHaveBeenCalled();
  });
});
