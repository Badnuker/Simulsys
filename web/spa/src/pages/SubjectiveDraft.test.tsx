import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import { authoringApi } from '../api/authoring';
import { ApiError } from '../api/client';
import { LocaleProvider } from '../contexts/LocaleContext';
import { deferred } from '../test/deferred-response';
import type { PublishRevisionResponse } from '../types/api';
import { ProblemAuthoringPage } from './ProblemAuthoringPage';

vi.mock('../contexts/AuthContext', () => ({ useAuth: () => ({ user: { id: 'maintainer' } }) }));
vi.mock('../api/problems', () => ({ problemsApi: { list: async () => ({ problems: [] }) } }));
vi.mock('../api/authoring', () => ({ authoringApi: {
  listPlugins: async () => ({ plugins: [] }), getDatasetSummary: async () => null,
  listRevisions: async () => ({ revisions: [] }), listMaintainers: async () => ({ maintainers: [] }),
  getProblem: vi.fn(), updateDraft: vi.fn(), publishRevision: vi.fn(),
} }));

const draft = {
  id: 'essay', title: 'Proof', statement_md: 'Explain.', visibility: 'private' as const,
  plugin_id: 'builtin.subjective', plugin_version: '1.0.0', draft_version: 2,
  draft_config: { answer_mode: 'online', manual_grading: { mode: 'holistic', max_points: 10 } },
  created_at: '', updated_at: '',
};

beforeEach(() => {
  localStorage.clear();
  vi.resetAllMocks();
  vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: draft });
});

async function openDraft() {
  const router = createMemoryRouter([{ path: '/authoring/problems/:problemId', element: <ProblemAuthoringPage /> }],
    { initialEntries: ['/authoring/problems/essay'] });
  const view = render(<LocaleProvider><RouterProvider router={router} /></LocaleProvider>);
  const stem = await within(view.container).findByRole('textbox', { name: '题干' });
  return { ...view, stem, edit: (value: string) => fireEvent.change(stem, { target: { value } }) };
}

it('restores title focus and closes inline properties without exiting fullscreen or interrupting composition', async () => {
  const editor = await openDraft();
  fireEvent.click(screen.getByRole('button', { name: '工作台全屏' }));
  const title = screen.getByRole('textbox', { name: '题目标题' });
  fireEvent.click(screen.getByRole('button', { name: '恢复自动标题' }));
  expect(title).toHaveValue('Explain.');
  expect(title).toHaveFocus();
  editor.edit('New stem');
  expect(title).toHaveValue('New stem');
  const properties = screen.getByRole('button', { name: '题目属性' });
  fireEvent.click(properties);
  const code = screen.getByRole('textbox', { name: '短标识' });
  fireEvent.keyDown(code, { key: 'Escape', isComposing: true });
  expect(code).toHaveFocus();
  fireEvent.keyDown(code, { key: 'Escape' });
  expect(properties).toHaveFocus();
  expect(screen.getByRole('button', { name: '退出工作台全屏' })).toBeVisible();
});

it('restores keyboard focus after cancelling or confirming a rubric clear', async () => {
  const user = userEvent.setup();
  await openDraft();
  await user.click(screen.getByRole('tab', { name: '答案与评分' }));
  await user.selectOptions(screen.getByRole('combobox', { name: '评分方式' }), 'analytic');
  await user.click(screen.getByRole('checkbox', { name: /启用评分档位/ }));
  for (const subject of ['档位', '评分项']) {
    const clear = screen.getByRole('button', { name: `清空${subject}` });
    clear.focus();
    await user.keyboard('{Enter}{Escape}');
    await waitFor(() => expect(clear).toHaveFocus());
    await user.keyboard('{Enter}');
    await user.tab();
    await user.keyboard('{Enter}');
    await waitFor(() => expect(screen.getByRole('button', { name: `新增${subject}` })).toHaveFocus());
    expect(screen.queryByRole('textbox', { name: `${subject}名称` })).not.toBeInTheDocument();
  }
});

function confirmPublish() {
  fireEvent.click(screen.getByRole('button', { name: '校验并发布版本' }));
  fireEvent.click(screen.getByRole('button', { name: '保存并发布' }));
}

it('keeps input made during the pre-publication save, restores it against the new version and requires a new review', async () => {
  const save = deferred<{ problem: typeof draft }>();
  vi.mocked(authoringApi.updateDraft).mockReturnValueOnce(save.promise);
  const editor = await openDraft();
  editor.edit('First');
  confirmPublish();
  editor.edit('Newer');
  const saved = { ...draft, statement_md: 'First', draft_version: 3 };
  save.resolve({ problem: saved });
  expect(await screen.findByText(/草稿已变化，请重新核对/)).toBeVisible();
  expect(authoringApi.publishRevision).not.toHaveBeenCalled();
  expect(editor.stem).toHaveValue('Newer');
  editor.unmount();
  vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: saved });
  const reopened = await openDraft();
  expect(reopened.stem).toHaveValue('Newer');
  vi.mocked(authoringApi.updateDraft).mockResolvedValue({ problem: { ...saved, statement_md: 'Newer', draft_version: 4 } });
  vi.mocked(authoringApi.publishRevision).mockRejectedValue(new Error('offline'));
  confirmPublish();
  expect(await screen.findByText('offline')).toBeVisible();
  expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('essay', expect.objectContaining({ expected_draft_version: 3, statement_md: 'Newer' }));
  expect(authoringApi.publishRevision).toHaveBeenCalledWith('essay', 4);
  expect(reopened.stem).toHaveValue('Newer');
});

it('keeps newer edits after shortcut save, warns on leave, and never overwrites a conflicting server draft', async () => {
  const save = deferred<{ problem: typeof draft }>();
  vi.mocked(authoringApi.updateDraft).mockReturnValueOnce(save.promise);
  const editor = await openDraft();
  editor.edit('First');
  expect(authoringApi.updateDraft).not.toHaveBeenCalled();
  fireEvent.keyDown(window, { metaKey: true, key: 's' });
  editor.edit('Still typing');
  save.resolve({ problem: { ...draft, statement_md: 'First', draft_version: 3 } });
  expect(await screen.findByText(/仍有新修改未保存/)).toBeVisible();
  expect(editor.stem).toHaveValue('Still typing');
  const leave = new Event('beforeunload', { cancelable: true });
  window.dispatchEvent(leave);
  expect(leave.defaultPrevented).toBe(true);
  vi.mocked(authoringApi.updateDraft).mockRejectedValueOnce(new ApiError(409, 'DRAFT_VERSION_CONFLICT', 'stale'));
  confirmPublish();
  expect(await screen.findByText(/服务器草稿已更新/)).toBeVisible();
  expect(authoringApi.publishRevision).not.toHaveBeenCalled();
  expect(editor.stem).toHaveValue('Still typing');
  editor.unmount();
  vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: { ...draft, statement_md: 'Remote edit', draft_version: 4 } });
  const reopened = await openDraft();
  expect(reopened.stem).toHaveValue('Remote edit');
  expect(screen.getByRole('button', { name: '下载未保存修改' })).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: '将备份恢复到编辑器' }));
  expect(reopened.stem).toHaveValue('Still typing');
  expect(authoringApi.updateDraft).toHaveBeenCalledTimes(2);
  vi.mocked(authoringApi.updateDraft).mockRejectedValueOnce(new Error('offline'));
  fireEvent.keyDown(window, { ctrlKey: true, key: 's' });
  expect(await screen.findByText('offline')).toBeVisible();
  reopened.unmount();
  expect((await openDraft()).stem).toHaveValue('Still typing');
});

it('does not erase another open editor’s newer backup when an earlier save finishes', async () => {
  const save = deferred<{ problem: typeof draft }>();
  vi.mocked(authoringApi.updateDraft).mockReturnValueOnce(save.promise);
  const first = await openDraft();
  first.edit('First');
  fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
  const second = await openDraft();
  second.edit('From another tab');
  second.unmount();
  const saved = { ...draft, statement_md: 'First', draft_version: 3 };
  save.resolve({ problem: saved });
  expect(await screen.findByText('草稿已保存')).toBeVisible();
  first.unmount();
  vi.mocked(authoringApi.getProblem).mockResolvedValue({ problem: saved });
  const reopened = await openDraft();
  expect(reopened.stem).toHaveValue('First');
  fireEvent.click(screen.getByRole('button', { name: '将备份恢复到编辑器' }));
  expect(reopened.stem).toHaveValue('From another tab');
});

it('uses the assigned code and version without reloading over edits made while publication completes', async () => {
  const publishing = deferred<PublishRevisionResponse>();
  vi.mocked(authoringApi.updateDraft).mockResolvedValue({ problem: { ...draft, draft_version: 3 } });
  vi.mocked(authoringApi.publishRevision).mockReturnValueOnce(publishing.promise);
  const editor = await openDraft();
  confirmPublish();
  await waitFor(() => expect(authoringApi.publishRevision).toHaveBeenCalledWith('essay', 3));
  editor.edit('Next version');
  publishing.resolve({
    revision: { id: 'r1', problem_id: draft.id, title: draft.title, statement_md: draft.statement_md,
      plugin_id: draft.plugin_id, plugin_version: draft.plugin_version, problem_config: draft.draft_config,
      revision_no: 1, published_by: 'maintainer', created_at: '' },
    validation_request_id: 'v1', draft_version: 4, slug: 'P1000',
  });
  expect(await screen.findByText(/已发布不可变版本.*新修改未保存/)).toBeVisible();
  expect(editor.stem).toHaveValue('Next version');
  vi.mocked(authoringApi.updateDraft).mockRejectedValueOnce(new Error('offline'));
  fireEvent.click(screen.getByRole('button', { name: '保存草稿' }));
  expect(await screen.findByText('offline')).toBeVisible();
  expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('essay', expect.objectContaining({
    slug: 'P1000', expected_draft_version: 4, statement_md: 'Next version',
  }));
});
