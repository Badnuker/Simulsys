import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { authoringApi } from '../../api/authoring';
import { problemsApi } from '../../api/problems';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { AuthoringProblemsPage } from '../../pages/AuthoringProblemsPage';
import type { PluginListItem, ProblemAuthoringDetail, ProblemSummary } from '../../types/api';
import { ProblemGroupWorkbench } from './ProblemGroupWorkbench';

vi.mock('../../api/authoring', () => ({
  authoringApi: {
    listPlugins: vi.fn(),
    createProblem: vi.fn(),
    updateDraft: vi.fn(),
    replaceGroupMembers: vi.fn(),
    appendGroupMembers: vi.fn(),
    publishRevision: vi.fn(),
    discardDraft: vi.fn(),
  },
}));

vi.mock('../../api/problems', () => ({
  problemsApi: {
    list: vi.fn(),
  },
}));

const MOCK_PLUGINS: PluginListItem[] = [
  {
    id: 'pl-1',
    plugin_id: 'builtin.objective',
    version: '1.0.0',
    major_version: 1,
    plugin_api_version: 'v1',
    execution_mode: 'single_shot',
    enabled: true,
    manifest: { display_name: 'Objective' },
    created_at: '2026-06-01T00:00:00Z',
    updated_at: '2026-06-01T00:00:00Z',
  },
  {
    id: 'pl-2',
    plugin_id: 'plugin.oi_coding',
    version: '1.0.0',
    major_version: 1,
    plugin_api_version: 'v1',
    execution_mode: 'staged_dag',
    enabled: true,
    manifest: { display_name: 'OI Coding' },
    created_at: '2026-06-01T00:00:00Z',
    updated_at: '2026-06-01T00:00:00Z',
  },
];

const MOCK_LIBRARY_PROBLEMS: ProblemSummary[] = [
  {
    id: 'p-obj-1',
    slug: 'P1000',
    title: 'Single Choice Q1',
    statement_md: 'Q1 stem',
    visibility: 'public',
    problem_kind: 'atomic',
    visibility_scope: 'library',
    plugin_id: 'builtin.objective',
    plugin_version: '1.0.0',
    latest_revision_id: 'rev-obj-1',
    latest_revision: {
      id: 'rev-obj-1',
      problem_id: 'p-obj-1',
      revision_no: 1,
      title: 'Single Choice Q1',
      statement_md: 'Q1 stem',
      plugin_id: 'builtin.objective',
      plugin_version: '1.0.0',
      created_at: '2026-06-01T00:00:00Z',
    },
    is_maintainer: true,
    created_at: '2026-06-01T00:00:00Z',
    updated_at: '2026-06-01T00:00:00Z',
  },
  {
    id: 'p-oi-1',
    slug: 'P1001',
    title: 'A+B Coding',
    statement_md: 'Sum two integers',
    visibility: 'private',
    problem_kind: 'atomic',
    visibility_scope: 'library',
    plugin_id: 'plugin.oi_coding',
    plugin_version: '1.0.0',
    latest_revision_id: 'rev-oi-1',
    latest_revision: {
      id: 'rev-oi-1',
      problem_id: 'p-oi-1',
      revision_no: 2,
      title: 'A+B Coding',
      statement_md: 'Sum two integers',
      plugin_id: 'plugin.oi_coding',
      plugin_version: '1.0.0',
      created_at: '2026-06-01T00:00:00Z',
    },
    is_maintainer: true,
    created_at: '2026-06-01T00:00:00Z',
    updated_at: '2026-06-01T00:00:00Z',
  },
  {
    id: 'p-other-group',
    slug: 'G1000',
    title: 'Another Group (Must Be Filtered Out)',
    statement_md: '',
    visibility: 'public',
    problem_kind: 'group',
    visibility_scope: 'library',
    plugin_id: '',
    plugin_version: '',
    latest_revision_id: 'rev-group-other',
    group_summary: {
      member_count: 2,
      total_points: 30,
      plugin_breakdown: [
        { plugin_id: 'builtin.objective', count: 1 },
        { plugin_id: 'plugin.oi_coding', count: 1 },
      ],
    },
    is_maintainer: true,
    created_at: '2026-06-01T00:00:00Z',
    updated_at: '2026-06-01T00:00:00Z',
  },
];

const MOCK_GROUP_DETAIL: ProblemAuthoringDetail = {
  id: 'group-1',
  slug: null,
  title: 'Midterm Composite Set',
  statement_md: '',
  visibility: 'private',
  problem_kind: 'group',
  visibility_scope: 'library',
  plugin_id: '',
  plugin_version: '',
  draft_version: 1,
  latest_revision_id: null,
  group_members: [],
  group_summary: { member_count: 0, total_points: 0, plugin_breakdown: [] },
  is_maintainer: true,
  created_at: '2026-06-01T00:00:00Z',
  updated_at: '2026-06-01T00:00:00Z',
};

describe('ProblemGroupWorkbench & Library Integration', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(problemsApi.list).mockResolvedValue({ problems: MOCK_LIBRARY_PROBLEMS });
    vi.mocked(authoringApi.listPlugins).mockResolvedValue({ plugins: MOCK_PLUGINS });
    vi.mocked(authoringApi.updateDraft).mockResolvedValue({
      problem: { ...MOCK_GROUP_DETAIL, draft_version: 2 },
    } as never);
    vi.mocked(authoringApi.replaceGroupMembers).mockResolvedValue({
      problem: { ...MOCK_GROUP_DETAIL, draft_version: 3 },
    });
    vi.mocked(authoringApi.publishRevision).mockResolvedValue({
      revision: {
        id: 'rev-g-1',
        problem_id: 'group-1',
        revision_no: 1,
        title: 'Midterm Composite Set',
        statement_md: '',
        plugin_id: '',
        plugin_version: '',
        problem_config: {},
        published_by: 'u1',
        created_at: '2026-06-01T00:00:00Z',
      },
      validation_request_id: '',
    });
  });

  it('picks published atomic problems (auto-filtering other groups), supports reorder, batch scoring, save, and publish', async () => {
    const user = userEvent.setup();
    const onReload = vi.fn().mockResolvedValue(undefined);

    render(
      <LocaleProvider>
        <MemoryRouter>
          <ProblemGroupWorkbench
            detail={MOCK_GROUP_DETAIL}
            plugins={MOCK_PLUGINS}
            onReload={onReload}
          />
        </MemoryRouter>
      </LocaleProvider>,
    );

    // Open library picker drawer
    await user.click(screen.getByTestId('open-library-picker-btn'));
    expect(await screen.findByTestId('group-library-picker-drawer')).toBeInTheDocument();

    // Atomic problems are visible, while other Problem Groups are strictly filtered out!
    expect(screen.getByTestId('picker-item-p-obj-1')).toBeInTheDocument();
    expect(screen.getByTestId('picker-item-p-oi-1')).toBeInTheDocument();
    expect(screen.queryByTestId('picker-item-p-other-group')).not.toBeInTheDocument();

    // Select both and add
    await user.click(screen.getByTestId('picker-item-p-obj-1'));
    await user.click(screen.getByTestId('picker-item-p-oi-1'));
    await user.click(screen.getByTestId('picker-confirm-btn'));

    // Header reflects 2 items and 20 points (10 + 10)
    expect(screen.getByTestId('group-header-member-count').textContent).toContain('2');
    expect(screen.getByTestId('group-header-total-points').textContent).toContain('20');

    // Reorder: move second item up
    await user.click(screen.getByTestId('member-move-up-1'));
    expect(screen.getByTestId('group-member-card-0').textContent).toContain('A+B Coding');
    expect(screen.getByTestId('group-member-card-1').textContent).toContain('Single Choice Q1');

    // Batch distribute total points to 100 -> 50 + 50
    const targetInput = screen.getByTestId('batch-target-total-input');
    await user.clear(targetInput);
    await user.type(targetInput, '100');
    await user.click(screen.getByTestId('apply-even-total-btn'));
    expect(screen.getByTestId('group-header-total-points').textContent).toContain('100');

    // Save & publish
    await user.click(screen.getByTestId('group-publish-btn'));
    await waitFor(() => {
      expect(authoringApi.replaceGroupMembers).toHaveBeenCalledWith(
        'group-1',
        expect.objectContaining({
          expected_draft_version: 2,
          members: [
            expect.objectContaining({ source_problem_id: 'p-oi-1', points: 50 }),
            expect.objectContaining({ source_problem_id: 'p-obj-1', points: 50 }),
          ],
        }),
      );
      expect(authoringApi.publishRevision).toHaveBeenCalledWith('group-1', 3);
    });
  });

  it('lists Problem Groups with member count & plugin breakdown badges and creates a new Problem Group from AuthoringProblemsPage', async () => {
    const user = userEvent.setup();
    vi.mocked(authoringApi.createProblem).mockResolvedValue({
      problem: { ...MOCK_GROUP_DETAIL, id: 'new-group-99' },
    });

    render(
      <LocaleProvider>
        <MemoryRouter initialEntries={['/authoring/problems']}>
          <Routes>
            <Route path="/authoring/problems" element={<AuthoringProblemsPage />} />
            <Route path="/authoring/problems/:problemId" element={<div data-testid="navigated-workbench" />} />
          </Routes>
        </MemoryRouter>
      </LocaleProvider>,
    );

    // Wait for table and check Problem Group summary badge
    expect(await screen.findByTestId('group-summary-p-other-group')).toBeInTheDocument();

    // Filter to Problem Groups only
    await user.click(screen.getByTestId('authoring-type-tab-problem_group'));
    expect(screen.getByText('Another Group (Must Be Filtered Out)')).toBeInTheDocument();
    expect(screen.queryByText('Single Choice Q1')).not.toBeInTheDocument();

    // Open quick-create modal and click Problem Group
    await user.click(screen.getByTestId('authoring-new-problem-btn'));
    await user.click(screen.getByTestId('quick-create-problem-group'));

    await waitFor(() => {
      expect(authoringApi.createProblem).toHaveBeenCalledWith({
        problem_kind: 'group',
        visibility: 'private',
      });
      expect(screen.getByTestId('navigated-workbench')).toBeInTheDocument();
    });
  });
});
