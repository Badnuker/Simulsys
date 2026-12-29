import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { authoringApi } from '../../api/authoring';
import { problemsApi } from '../../api/problems';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { AuthoringProblemsPage } from '../../pages/AuthoringProblemsPage';
import { ProblemsPage } from '../../pages/ProblemsPage';
import type { PluginListItem, ProblemAuthoringDetail, ProblemSummary } from '../../types/api';
import { ProblemGroupWorkbench } from './ProblemGroupWorkbench';

vi.mock('../../api/authoring', () => ({
  authoringApi: {
    listPlugins: vi.fn(),
    createProblem: vi.fn(),
    updateDraft: vi.fn(),
    replaceGroupMembers: vi.fn(),
    appendGroupMembers: vi.fn(),
    createInlineGroupMembers: vi.fn(),
    promoteGroupMember: vi.fn(),
    syncGroupMembers: vi.fn(),
    publishRevision: vi.fn(),
    discardDraft: vi.fn(),
  },
}));

vi.mock('../../api/problems', () => ({
  problemsApi: {
    list: vi.fn(),
    listForSolve: vi.fn(),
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
    supports_inline_group_authoring: true,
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
    supports_inline_group_authoring: false,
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

  it('supports declarative inline authoring, inline edit, promote to bank, and upstream revision sync', async () => {
    const user = userEvent.setup();
    const onReload = vi.fn().mockResolvedValue(undefined);
    const detailWithInlineAndOutdated: ProblemAuthoringDetail = {
      ...MOCK_GROUP_DETAIL,
      draft_version: 5,
      group_members: [
        {
          member_id: 'm_inline_1',
          ordinal: 1,
          points: 10,
          source_problem_id: 'p-inline-1',
          source_title: 'Inline Objective Q1',
          source_statement_md: 'Old stem',
          source_draft_config: {
            kind: 'single_choice',
            points: 10,
            options: [
              { option_id: 'opt_a', content_md: 'A1' },
              { option_id: 'opt_b', content_md: 'B1' },
            ],
            answer_key: 'opt_a',
          },
          source_draft_version: 1,
          source_visibility: 'private',
          source_visibility_scope: 'group_private',
          source_plugin_id: 'builtin.objective',
          source_plugin_version: '1.0.0',
          pinned_revision_no: 0,
          has_upstream_update: false,
          needs_inline_publish: true,
        },
        {
          member_id: 'm_lib_1',
          ordinal: 2,
          points: 20,
          source_problem_id: 'p-oi-1',
          source_slug: 'P1001',
          source_title: 'A+B Coding',
          source_visibility: 'private',
          source_visibility_scope: 'library',
          source_plugin_id: 'plugin.oi_coding',
          source_plugin_version: '1.0.0',
          pinned_source_revision_id: 'rev-oi-1',
          pinned_revision_no: 1,
          latest_source_revision_id: 'rev-oi-2',
          latest_revision_no: 2,
          has_upstream_update: true,
          upstream_changes: ['title', 'statement'],
          upstream_diff: {
            pinned_title: 'A+B Coding',
            latest_title: 'A+B Coding v2',
            pinned_statement_md: 'Compute A + B.',
            latest_statement_md: 'Compute A + B modulo 10^9+7.',
            config_changed: true,
          },
        },
      ],
    };

    vi.mocked(authoringApi.updateDraft).mockResolvedValue({
      problem: { ...MOCK_GROUP_DETAIL, id: 'p-inline-1', draft_version: 2 },
    });
    vi.mocked(authoringApi.promoteGroupMember).mockResolvedValue({
      problem: { ...detailWithInlineAndOutdated, draft_version: 6 },
      promoted_problem: { ...MOCK_GROUP_DETAIL, id: 'p-inline-1', slug: 'P1010' },
    });
    vi.mocked(authoringApi.syncGroupMembers).mockResolvedValue({
      problem: { ...detailWithInlineAndOutdated, draft_version: 6 },
      synced_count: 1,
    });

    render(
      <LocaleProvider>
        <MemoryRouter>
          <ProblemGroupWorkbench
            detail={detailWithInlineAndOutdated}
            plugins={MOCK_PLUGINS}
            onReload={onReload}
          />
        </MemoryRouter>
      </LocaleProvider>,
    );

    // Declarative inline button: shown for builtin.objective (true), NOT shown for plugin.oi_coding (false)
    expect(screen.getByTestId('create-inline-btn-builtin.objective')).toBeInTheDocument();
    expect(screen.queryByTestId('create-inline-btn-plugin.oi_coding')).not.toBeInTheDocument();

    // Expand inline editor, update stem, save
    await user.click(screen.getByTestId('member-edit-inline-0'));
    const stemInput = screen.getByTestId('inline-editor-stem-m_inline_1');
    await user.clear(stemInput);
    await user.type(stemInput, 'Updated inline stem');
    await user.click(screen.getByTestId('inline-editor-save-m_inline_1'));

    await waitFor(() => {
      expect(authoringApi.updateDraft).toHaveBeenCalledWith(
        'p-inline-1',
        expect.objectContaining({
          statement_md: 'Updated inline stem',
          expected_draft_version: 1,
        }),
      );
    });

    // Promote inline member to bank
    await user.click(screen.getByTestId('member-promote-0'));
    await waitFor(() => {
      expect(authoringApi.promoteGroupMember).toHaveBeenCalledWith(
        'group-1',
        'm_inline_1',
        expect.objectContaining({ expected_draft_version: 5 }),
      );
    });

    // Upstream update banner, diff inspection panel, and single-member sync
    expect(screen.getByTestId('group-upstream-update-banner')).toBeInTheDocument();
    expect(screen.getByTestId('member-upstream-badge-1')).toHaveTextContent('v1 -> v2');
    await user.click(screen.getByTestId('member-inspect-diff-1'));
    const diffPanel = screen.getByTestId('member-upstream-diff-1');
    expect(diffPanel).toHaveTextContent('A+B Coding');
    expect(diffPanel).toHaveTextContent('A+B Coding v2');
    expect(diffPanel).toHaveTextContent('Compute A + B.');
    expect(diffPanel).toHaveTextContent('Compute A + B modulo 10^9+7.');
    expect(screen.getByTestId('member-upstream-diff-config-1')).toBeInTheDocument();
    await user.click(screen.getByTestId('member-sync-btn-1'));
    await waitFor(() => {
      expect(authoringApi.syncGroupMembers).toHaveBeenCalledWith('group-1', {
        expected_draft_version: 5,
        member_ids: ['m_lib_1'],
      });
    });

    // Sync All button
    await user.click(screen.getByTestId('group-sync-all-btn'));
    await waitFor(() => {
      expect(authoringApi.syncGroupMembers).toHaveBeenCalledWith('group-1', {
        expected_draft_version: 5,
        member_ids: undefined,
      });
    });
  });

  it('renders Problem Group member_count and plugin_breakdown badges on student ProblemsPage', async () => {
    vi.mocked(problemsApi.listForSolve).mockResolvedValue({ problems: MOCK_LIBRARY_PROBLEMS });
    render(
      <LocaleProvider>
        <MemoryRouter initialEntries={['/problems']}>
          <Routes>
            <Route path="/problems" element={<ProblemsPage />} />
          </Routes>
        </MemoryRouter>
      </LocaleProvider>,
    );

    expect(await screen.findByTestId('group-summary-p-other-group')).toBeInTheDocument();
    expect(screen.getByTestId('group-breakdown-p-other-group-builtin.objective')).toHaveTextContent('1');
  });

  it('parses pasted objective text in Smart Batch Import modal, highlights issues for inline fix, and batch-creates inline items', async () => {
    const user = userEvent.setup();
    const onReload = vi.fn().mockResolvedValue(undefined);
    vi.mocked(authoringApi.createInlineGroupMembers).mockResolvedValue({
      problem: { ...MOCK_GROUP_DETAIL, draft_version: 2 },
      created_member_ids: ['m_batch_1'],
    });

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

    await user.click(screen.getByTestId('open-batch-import-btn'));
    expect(screen.getByTestId('smart-batch-import-modal')).toBeInTheDocument();

    const textarea = screen.getByTestId('batch-import-textarea');
    await user.type(textarea, '1. What is 2+2?\nA. 3\nB. 4');

    // Missing answer issue highlighted and confirm button disabled
    expect(screen.getByTestId('batch-item-issue-0-missing_answer')).toBeInTheDocument();
    expect(screen.getByTestId('batch-import-confirm-btn')).toBeDisabled();

    // Fix answer inline by clicking option B
    await user.click(screen.getByTestId('batch-item-opt-0-opt_b'));
    expect(screen.queryByTestId('batch-item-issue-0-missing_answer')).not.toBeInTheDocument();
    expect(screen.getByTestId('batch-import-confirm-btn')).toBeEnabled();

    await user.click(screen.getByTestId('batch-import-confirm-btn'));
    await waitFor(() => {
      expect(authoringApi.createInlineGroupMembers).toHaveBeenCalledWith(
        'group-1',
        expect.objectContaining({
          expected_draft_version: 1,
          items: [
            expect.objectContaining({
              plugin_id: 'builtin.objective',
              statement_md: 'What is 2+2?',
              draft_config: expect.objectContaining({
                kind: 'single_choice',
                answer_key: 'opt_b',
              }),
            }),
          ],
        }),
      );
      expect(onReload).toHaveBeenCalled();
    });
  });

  it('supports simulating item and option shuffling in the right-hand preview panel while pinning shared material and keeping true_false fixed', async () => {
    const user = userEvent.setup();
    const onReload = vi.fn().mockResolvedValue(undefined);

    const detailWithMembers: ProblemAuthoringDetail = {
      ...MOCK_GROUP_DETAIL,
      statement_md: 'Shared Passage Header',
      group_members: [
        {
          member_id: 'm_1',
          ordinal: 1,
          points: 10,
          source_problem_id: 'p-1',
          source_title: 'Q1 Single',
          source_visibility: 'private',
          source_visibility_scope: 'group_private',
          source_plugin_id: 'builtin.objective',
          source_plugin_version: '1.0.0',
          source_draft_config: {
            kind: 'single_choice',
            options: [
              { option_id: 'o1', content_md: 'Alpha' },
              { option_id: 'o2', content_md: 'Beta' },
              { option_id: 'o3', content_md: 'Gamma' },
              { option_id: 'o4', content_md: 'Delta' },
            ],
            answer_key: 'o1',
          },
          pinned_revision_no: 1,
          has_upstream_update: false,
        },
        {
          member_id: 'm_2',
          ordinal: 2,
          points: 10,
          source_problem_id: 'p-2',
          source_title: 'Q2 TrueFalse',
          source_visibility: 'private',
          source_visibility_scope: 'group_private',
          source_plugin_id: 'builtin.objective',
          source_plugin_version: '1.0.0',
          source_draft_config: { kind: 'true_false', answer_key: true },
          pinned_revision_no: 1,
          has_upstream_update: false,
        },
        {
          member_id: 'm_3',
          ordinal: 3,
          points: 10,
          source_problem_id: 'p-3',
          source_title: 'Q3 Choice',
          source_visibility: 'public',
          source_visibility_scope: 'library',
          source_plugin_id: 'builtin.objective',
          source_plugin_version: '1.0.0',
          source_public_config: {
            kind: 'single_choice',
            options: [
              { option_id: 'x1', content_md: 'One' },
              { option_id: 'x2', content_md: 'Two' },
              { option_id: 'x3', content_md: 'Three' },
            ],
          },
          pinned_revision_no: 1,
          has_upstream_update: false,
        },
        {
          member_id: 'm_4',
          ordinal: 4,
          points: 10,
          source_problem_id: 'p-4',
          source_title: 'Q4 Coding',
          source_visibility: 'public',
          source_visibility_scope: 'library',
          source_plugin_id: 'plugin.oi_coding',
          source_plugin_version: '1.0.0',
          pinned_revision_no: 1,
          has_upstream_update: false,
        },
      ],
    };

    render(
      <LocaleProvider>
        <MemoryRouter>
          <ProblemGroupWorkbench
            detail={detailWithMembers}
            plugins={MOCK_PLUGINS}
            onReload={onReload}
          />
        </MemoryRouter>
      </LocaleProvider>,
    );

    const previewPanel = screen.getByTestId('group-preview-panel');
    expect(previewPanel).toBeInTheDocument();
    expect(screen.getByTestId('preview-shared-material')).toHaveTextContent('Shared Passage Header');

    const getPreviewMemberOrder = () =>
      Array.from(screen.getByTestId('preview-member-list').children).map((el) =>
        el.getAttribute('data-testid'),
      );
    const getPreviewQ1Options = () =>
      Array.from(screen.getByTestId('preview-options-m_1').children).map((el) =>
        el.getAttribute('data-testid'),
      );

    expect(getPreviewMemberOrder()).toEqual([
      'preview-member-m_1',
      'preview-member-m_2',
      'preview-member-m_3',
      'preview-member-m_4',
    ]);
    expect(getPreviewQ1Options()).toEqual([
      'preview-option-o1',
      'preview-option-o2',
      'preview-option-o3',
      'preview-option-o4',
    ]);

    // Toggle both simulated shuffle checkboxes
    await user.click(screen.getByTestId('preview-simulate-shuffle-items'));
    await user.click(screen.getByTestId('preview-simulate-shuffle-options'));
    expect(screen.getByTestId('preview-reroll-shuffle-btn')).toBeInTheDocument();

    // Shared material stays pinned above member list
    expect(screen.getByTestId('preview-shared-material')).toHaveTextContent('Shared Passage Header');
    // True/False member never renders shuffled options
    expect(screen.queryByTestId('preview-options-m_2')).not.toBeInTheDocument();

    // Re-rolling seed changes permutation across attempts without altering the main authoring list
    const seenMemberOrders = new Set<string>([getPreviewMemberOrder().join(',')]);
    const seenOptionOrders = new Set<string>([getPreviewQ1Options().join(',')]);
    for (let i = 0; i < 6; i++) {
      await user.click(screen.getByTestId('preview-reroll-shuffle-btn'));
      seenMemberOrders.add(getPreviewMemberOrder().join(','));
      seenOptionOrders.add(getPreviewQ1Options().join(','));
    }
    expect(seenMemberOrders.size).toBeGreaterThan(1);
    expect(seenOptionOrders.size).toBeGreaterThan(1);

    // Authoring member cards remain in canonical order
    expect(screen.getByTestId('group-member-card-0')).toHaveTextContent('Q1 Single');
    expect(screen.getByTestId('group-member-card-1')).toHaveTextContent('Q2 TrueFalse');
  });
});
