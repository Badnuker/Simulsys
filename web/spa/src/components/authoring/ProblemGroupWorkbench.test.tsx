import { fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { authoringApi, type PromoteGroupMemberResponse } from '../../api/authoring';
import { problemsApi } from '../../api/problems';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import { AuthoringProblemsPage } from '../../pages/AuthoringProblemsPage';
import { ProblemsPage } from '../../pages/ProblemsPage';
import type { GroupDraftMemberView, PluginListItem, PluginUIDescriptor, ProblemAuthoringDetail, ProblemSummary } from '../../types/api';
import { ProblemGroupWorkbench } from './ProblemGroupWorkbench';
import { deferred } from '../../test/deferred-response';
import { useGroupPreview } from './useGroupPreview';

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
    practice: vi.fn(),
    getRevision: vi.fn(),
    getPluginUIDescriptor: vi.fn(),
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

const choiceConfig = {
  kind: 'single_choice',
  points: 5,
  options: [
    { option_id: 'alpha', content_md: '**Alpha**' },
    { option_id: 'beta', content_md: 'Beta' },
  ],
  answer_key: 'alpha',
  explanation_md: 'Private rationale',
};

function inline(id: string, config: Record<string, unknown>, overrides: Partial<GroupDraftMemberView> = {}): GroupDraftMemberView {
  return {
    member_id: id, source_problem_id: `source-${id}`, ordinal: 1, points: 10,
    source_plugin_id: 'builtin.objective', source_plugin_version: '1.0.0',
    source_title: `Title ${id}`, source_statement_md: `Stem ${id}`,
    source_visibility: 'private', source_visibility_scope: 'group_private',
    source_draft_config: config, source_draft_version: 3, pinned_revision_no: 0,
    has_upstream_update: false, needs_inline_publish: true, ...overrides,
  };
}

function workbench(members: GroupDraftMemberView[], plugins = MOCK_PLUGINS) {
  return (
    <ThemeProvider>
      <LocaleProvider>
        <MemoryRouter>
          <ProblemGroupWorkbench detail={{ ...MOCK_GROUP_DETAIL, group_members: members }}
            plugins={plugins} onReload={vi.fn().mockResolvedValue(undefined)} />
        </MemoryRouter>
      </LocaleProvider>
    </ThemeProvider>
  );
}

describe('ProblemGroupWorkbench & Library Integration', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(problemsApi.list).mockResolvedValue({ problems: MOCK_LIBRARY_PROBLEMS });
    vi.mocked(problemsApi.getRevision).mockImplementation(async (problem, id) => {
      const revision = MOCK_LIBRARY_PROBLEMS.find((p) => p.id === problem)?.latest_revision;
      if (!revision || revision.id !== id) throw new Error('Revision unavailable');
      return { revision: { ...revision, problem_config: problem === 'p-obj-1' ? choiceConfig : { allowed_languages: ['cpp'] } } };
    });
    vi.mocked(problemsApi.getPluginUIDescriptor).mockImplementation(async (id, version): Promise<PluginUIDescriptor> => ({
      plugin_id: id, requested_version: version, resolved_version: version, display_name: id,
      execution_mode: 'single_shot', answer_payload_schema: { type: 'object' },
      ui_schema: {
        answer_input: id === 'builtin.subjective'
          ? { widget: 'markdown_editor', attachments_widget: 'attachment_uploader' }
          : { widget: 'form', layout: 'objective_item' }
      },
    }));
    vi.mocked(authoringApi.listPlugins).mockResolvedValue({ plugins: MOCK_PLUGINS });
    vi.mocked(authoringApi.updateDraft).mockResolvedValue({
      problem: { ...MOCK_GROUP_DETAIL, draft_version: 2 },
    } as never);
    vi.mocked(authoringApi.replaceGroupMembers).mockResolvedValue({
      problem: { ...MOCK_GROUP_DETAIL, draft_version: 3 },
    });
    vi.mocked(authoringApi.publishRevision).mockResolvedValue({
      draft_version: 4,
      slug: 'G1000',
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

  it('retries with the committed metadata version after the member save fails', async () => {
    const user = userEvent.setup();
    vi.mocked(authoringApi.replaceGroupMembers).mockRejectedValueOnce(new Error('offline'));
    render(workbench([]));
    const title = screen.getByTestId('group-title-input');
    fireEvent.change(title, { target: { value: 'Material' } });
    await user.click(screen.getByTestId('group-save-btn'));
    expect(await screen.findByRole('alert')).toHaveTextContent('offline');
    expect(title).toHaveValue('Material');
    await user.click(screen.getByTestId('group-save-btn'));
    expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('group-1', expect.objectContaining({
      title: 'Material', expected_draft_version: 2,
    }));
  });

  it('returns to the opener on Escape and a remaining control after removing a member', async () => {
    const user = userEvent.setup();
    render(workbench([inline('one', choiceConfig), inline('two', choiceConfig)]));
    const remove = screen.getByTestId('member-remove-0');
    remove.focus();
    await user.keyboard('{Enter}{Escape}');
    await waitFor(() => expect(remove).toHaveFocus());
    for (const target of [screen.getByTestId('member-points-input-1'), screen.getByTestId('open-library-picker-btn')]) {
      screen.getByTestId('member-remove-0').focus();
      await user.keyboard('{Enter}');
      const confirm = within(screen.getByRole('alertdialog')).getByRole('button', { name: '移除' });
      await user.tab();
      expect(confirm).toHaveFocus();
      await user.keyboard('{Enter}');
      await waitFor(() => expect(target).toHaveFocus());
    }
    expect(screen.queryByTestId('group-member-list')).not.toBeInTheDocument();
  });

  it('protects pending group properties from trial and publish until applied with Enter', async () => {
    const user = userEvent.setup();
    render(workbench([inline('one', choiceConfig)]));
    const properties = screen.getByRole('button', { name: '题目属性' });
    await user.click(properties);
    await user.keyboard('G1234');
    expect(screen.getByTestId('group-try-open')).toBeDisabled();
    expect(screen.getByTestId('group-publish-btn')).toBeDisabled();
    await user.click(properties);
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '取消' }));
    const code = screen.getByRole('textbox', { name: '短标识' });
    expect(code).toHaveValue('G1234');
    await user.click(code);
    await user.keyboard('{Enter}');
    expect(properties).toHaveFocus();
    expect(screen.getByTestId('group-try-open')).toBeEnabled();
    await user.click(screen.getByTestId('group-save-btn'));
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('group-1', expect.objectContaining({ slug: 'G1234' }));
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

    await user.click(screen.getByRole('button', { name: '题目属性' }));
    await user.type(screen.getByRole('textbox', { name: '短标识' }), 'G2381');
    await user.selectOptions(screen.getByRole('combobox', { name: '可见性' }), 'public');
    await user.click(screen.getByRole('button', { name: '应用' }));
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
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: /保存并发布|Save & Publish/ }));
    await waitFor(() => {
      expect(authoringApi.updateDraft).toHaveBeenCalledWith('group-1', expect.objectContaining({
        slug: 'G2381', visibility: 'public',
      }));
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
      expect(authoringApi.publishRevision).toHaveBeenCalledWith('group-1', 3, {});
    });
  });

  it('previews a just-picked revision and unsaved material without saving, even with two independent copies of the same source', async () => {
    const user = userEvent.setup();
    render(workbench([]));
    await user.click(screen.getByTestId('toggle-shared-material-btn'));
    await user.type(screen.getByTestId('group-shared-material-input'), 'Trial **material**');
    for (let i = 0; i < 2; i++) {
      await user.click(screen.getByTestId('open-library-picker-btn'));
      await user.click(screen.getByTestId('picker-item-p-obj-1'));
      await user.click(screen.getByTestId('picker-confirm-btn'));
    }
    const quick = screen.getByTestId('group-preview-panel');
    expect(within(quick).getAllByText('Q1 stem')).toHaveLength(2);
    expect(within(quick).getAllByText('Alpha')[0].tagName).toBe('STRONG');
    expect(quick).not.toHaveTextContent('Private rationale');
    expect(problemsApi.getRevision).toHaveBeenCalledWith('p-obj-1', 'rev-obj-1');
    const storage = Object.entries(localStorage);
    const scroll = vi.fn();
    vi.stubGlobal('scrollTo', scroll);
    vi.stubGlobal('scrollY', 241);
    try {
      await user.click(screen.getByTestId('group-try-open'));
      expect(scroll).toHaveBeenCalledWith({ top: 0 });
      vi.stubGlobal('scrollY', 0);
      expect(screen.getByTestId('group-shared-material')).toHaveTextContent('Trial material');
      const first = (await screen.findAllByTestId('objective-option-alpha'))[0];
      await user.click(first);
      await user.click(screen.getAllByTestId('objective-option-beta')[1]);
      expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('2 / 2');
      expect(screen.queryByTestId('group-submit-btn')).not.toBeInTheDocument();
      fireEvent.keyDown(window, { ctrlKey: true, key: 's' });
      await user.click(screen.getByTestId('preview-simulate-shuffle-items'));
      await user.click(screen.getByTestId('preview-simulate-shuffle-options'));
      await user.click(screen.getByTestId('preview-reroll-shuffle-btn'));
      await user.click(screen.getByTestId('group-try-grade'));
      expect(await screen.findByTestId('group-try-score')).toHaveTextContent('10 / 20');
      expect(screen.getAllByTestId('objective-grade-score').map((el) => el.textContent)).toEqual(
        expect.arrayContaining([expect.stringMatching(/^10 \/ 10/), expect.stringMatching(/^0 \/ 10/)]),
      );
      await user.click(screen.getByTestId('group-try-close'));
      expect(scroll).toHaveBeenLastCalledWith({ top: 241 });
    } finally {
      vi.unstubAllGlobals();
    }
    expect(screen.getByTestId('group-shared-material-input')).toHaveValue('Trial **material**');
    await user.click(screen.getByTestId('preview-simulate-shuffle-items'));
    await user.click(screen.getByTestId('member-move-up-1'));
    await user.click(screen.getByTestId('group-try-open'));
    expect(within(screen.getAllByTestId('objective-option-beta')[0]).getByRole('radio')).toBeChecked();
    expect(within(screen.getAllByTestId('objective-option-alpha')[1]).getByRole('radio')).toBeChecked();
    await user.click(screen.getByTestId('group-try-clear'));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '取消' }));
    expect(within(screen.getAllByTestId('objective-option-alpha')[1]).getByRole('radio')).toBeChecked();
    await user.click(screen.getByTestId('group-try-clear'));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '重置整组试做与评分' }));
    expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('0 / 2');
    expect(authoringApi.updateDraft).not.toHaveBeenCalled();
    expect(authoringApi.replaceGroupMembers).not.toHaveBeenCalled();
    expect(authoringApi.publishRevision).not.toHaveBeenCalled();
    expect(Object.entries(localStorage)).toEqual(storage);
  });

  it('combines authorized objective credit and a manually reviewed partial answer at the assigned weights', async () => {
    const user = userEvent.setup();
    const subjective = {
      ...MOCK_PLUGINS[0], plugin_id: 'builtin.subjective',
      manifest: {
        problem_config_schema: {
          properties: {
            min_words: { 'x-student-visible': true }, max_words: { 'x-student-visible': true },
            answer_mode: { 'x-student-visible': true },
          }
        }
      },
    };
    const publicConfig = { kind: 'true_false' };
    vi.mocked(problemsApi.getRevision).mockResolvedValue({
      revision: {
        id: 'pinned', problem_id: 'source-locked', revision_no: 2, title: 'Pinned title', statement_md: 'Pinned stem',
        plugin_id: 'builtin.objective', plugin_version: '1.0.0', public_problem_config: publicConfig, created_at: '2026-06-01',
      }
    });
    render(workbench([
      inline('one', choiceConfig, { points: 20 }),
      inline('many', {
        kind: 'multi_choice', partial_credit_mode: 'proportional', answer_key: ['x', 'y'],
        options: [{ option_id: 'x', content_md: 'X' }, { option_id: 'y', content_md: 'Y' }],
      }),
      inline('boolean', { kind: 'true_false', answer_key: false }, { points: 20 }),
      inline('fill', {
        kind: 'fill_blank', blanks: [
          { blank_id: 'left', accepted_answers: ['hidden answer'] },
          { blank_id: 'right', accepted_answers: ['secret answer'] },
        ],
      }, { source_statement_md: 'Two blanks: {{left}} and {{right}}.' }),
      inline('essay', { min_words: 5, max_words: 25, answer_mode: 'mixed', manual_grading: { mode: 'holistic', max_points: 10, reference_answer_md: 'Private notes' } }, {
        source_plugin_id: 'builtin.subjective', points: 20,
      }),
      inline('locked', { ...publicConfig, answer_key: false, explanation_md: 'Unrelated draft' }, {
        source_visibility_scope: 'library', source_public_config: publicConfig, points: 20,
        pinned_source_revision_id: 'pinned', latest_source_revision_id: 'newer', pinned_revision_no: 2,
        source_statement_md: 'Pinned stem', pinned_revision_title: 'Pinned title',
      }),
    ], [...MOCK_PLUGINS, subjective]));
    const quick = screen.getByTestId('preview-member-fill');
    expect(quick.querySelectorAll('.fb-static-slot')).toHaveLength(2);
    expect(quick).not.toHaveTextContent('{{left}}');
    expect(screen.getByTestId('group-preview-panel')).not.toHaveTextContent(/hidden answer|secret answer|Private notes|Unrelated draft/);
    await user.click(screen.getByTestId('group-try-open'));
    expect(screen.getByTestId('group-solver-heterogeneous')).toBeInTheDocument();
    await user.click(await screen.findByTestId('objective-option-alpha'));
    await user.click(screen.getByTestId('objective-option-x'));
    await user.click(within(screen.getByTestId('group-member-section-boolean')).getByTestId('objective-tf-false'));
    await user.type(within(screen.getByTestId('objective-blank-left')).getByRole('textbox'), 'hidden answer');
    await user.type(screen.getByTestId('markdown-editor-textarea'), 'My essay');
    expect(screen.getByTestId('markdown-word-count')).toHaveTextContent('5–25');
    expect(screen.getByTestId('attachment-file-input')).toBeInTheDocument();
    expect(screen.getByTestId('group-try-view')).not.toHaveTextContent(/secret answer|Private notes|Private rationale|Unrelated draft/);
    await user.click(screen.getByTestId('group-try-grade'));
    expect(await screen.findByTestId('group-try-score')).toHaveTextContent('50 / 60');
    expect(screen.getByTestId('group-try-pending')).toHaveTextContent(/1.*20/);
    expect(screen.getByTestId('group-try-skipped')).toHaveTextContent(/1.*20/);
    expect(screen.getAllByTestId('objective-grade-card')).toHaveLength(4);
    expect(screen.getByTestId('objective-report-blank-right')).toHaveTextContent('secret answer');
    expect(screen.getByTestId('objective-report-explanation')).toHaveTextContent('Private rationale');
    const essay = within(screen.getByTestId('group-member-section-essay'));
    expect(essay.getByText('Private notes')).toBeVisible();
    expect(screen.getByTestId('group-try-view')).not.toHaveTextContent('Unrelated draft');
    fireEvent.change(essay.getByRole('spinbutton'), { target: { value: '8' } });
    expect(screen.getByTestId('group-try-score')).toHaveTextContent('66 / 80');
    expect(screen.queryByTestId('group-try-pending')).toBeNull();
    expect(problemsApi.getRevision).toHaveBeenCalledWith('source-locked', 'pinned');
    await user.click(screen.getByTestId('group-try-solve'));
    expect(screen.getByTestId('markdown-editor-textarea')).toHaveValue('My essay');
    expect(screen.queryByTestId('objective-grade-card')).not.toBeInTheDocument();
  });

  it('retains unsaved inline edits and regrades a changed key, but invalidates only the changed question when option content changes', async () => {
    const user = userEvent.setup();
    render(workbench([inline('one', choiceConfig), inline('two', { kind: 'true_false', answer_key: true })]));
    await user.click(screen.getByTestId('member-edit-inline-0'));
    fireEvent.change(screen.getByTestId('inline-editor-stem-one'), { target: { value: 'Edited **stem**' } });
    expect(screen.getByTestId('preview-member-one')).toHaveTextContent('Edited stem');
    await user.click(screen.getByTestId('group-try-open'));
    expect(screen.getByTestId('group-try-view')).toHaveTextContent('Edited stem');
    await user.click(await screen.findByTestId('objective-option-alpha'));
    await user.click(screen.getByTestId('objective-tf-true'));
    await user.click(screen.getByTestId('group-try-close'));
    expect(screen.getByTestId('inline-editor-stem-one')).toHaveValue('Edited **stem**');
    fireEvent.change(screen.getByTestId('member-points-input-0'), { target: { value: '30' } });
    await user.click(within(screen.getByTestId('inline-member-editor-one')).getAllByRole('radio')[1]);
    fireEvent.change(screen.getByDisplayValue('Private rationale'), { target: { value: 'New rationale' } });
    await user.click(screen.getByTestId('member-edit-inline-0'));
    await user.click(screen.getByTestId('group-publish-btn'));
    expect(screen.getByTestId('group-error-alert')).toHaveTextContent('1');
    expect(authoringApi.updateDraft).not.toHaveBeenCalled();
    expect(authoringApi.publishRevision).not.toHaveBeenCalled();
    await user.click(screen.getByTestId('group-try-open'));
    expect(within(screen.getByTestId('objective-option-alpha')).getByRole('radio')).toBeChecked();
    await user.click(screen.getByTestId('group-try-grade'));
    expect(screen.getByTestId('group-try-score')).toHaveTextContent('10 / 40');
    expect(screen.getByTestId('objective-ref-option-beta')).toBeInTheDocument();
    expect(screen.getByTestId('objective-report-explanation')).toHaveTextContent('New rationale');
    await user.click(screen.getByTestId('group-try-close'));
    fireEvent.change(screen.getByTestId('inline-option-one-alpha'), { target: { value: 'New option' } });
    await user.click(screen.getByTestId('group-try-open'));
    expect(screen.getByTestId('group-try-reset')).toHaveTextContent('1');
    expect(within(screen.getByTestId('objective-option-alpha')).getByRole('radio')).not.toBeChecked();
    expect(within(screen.getByTestId('objective-tf-true')).getByRole('radio')).toBeChecked();
  });

  it('saves independent members out of order and cancels only the selected essay', async () => {
    const user = userEvent.setup();
    const config = { auto_title: true, answer_mode: 'online', manual_grading: { mode: 'holistic', max_points: 10 } };
    const essays = ['first', 'second'].map(id => inline(id, config, { source_plugin_id: 'builtin.subjective' }));
    const saved = { ...MOCK_LIBRARY_PROBLEMS[0], draft_config: config, draft_version: 4 };
    const pending = deferred<{ problem: typeof saved }>();
    vi.mocked(authoringApi.updateDraft).mockReturnValueOnce(pending.promise)
      .mockResolvedValueOnce({ problem: { ...saved, title: 'Second answer', statement_md: 'Second answer' } });
    render(workbench(essays));
    const stem = () => screen.getByRole('textbox', { name: /^(题干|Question stem)$/ });
    await user.click(screen.getByTestId('member-edit-inline-0'));
    fireEvent.change(stem(), { target: { value: 'First answer' } });
    await user.click(screen.getByTestId('inline-editor-save-first'));
    fireEvent.change(stem(), { target: { value: 'Still writing' } });
    await user.click(screen.getByTestId('member-edit-inline-1'));
    fireEvent.change(stem(), { target: { value: 'Second answer' } });
    await user.click(screen.getByTestId('inline-editor-save-second'));
    await waitFor(() => expect(screen.queryByTestId('inline-member-editor-second')).not.toBeInTheDocument());
    pending.resolve({ problem: { ...saved, title: 'First answer', statement_md: 'First answer' } });
    await user.click(screen.getByTestId('member-edit-inline-1'));
    fireEvent.change(stem(), { target: { value: 'Discard me' } });
    await user.click(screen.getByRole('button', { name: /^(取消|Cancel)$/ }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '放弃修改' }));
    expect(screen.getByTestId('preview-member-second')).toHaveTextContent('Second answer');
    await user.click(screen.getByTestId('group-save-btn'));
    expect(stem()).toHaveValue('Still writing');
    expect(screen.getByRole('textbox', { name: /^(题目标题|Title)$/i })).toHaveValue('Still writing');
    await user.click(screen.getByTestId('inline-editor-save-first'));
    expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('source-first', expect.objectContaining({
      expected_draft_version: 4, title: 'Still writing', statement_md: 'Still writing',
    }));
  });

  it('keeps newer edits across preview and resaves them against the completed child PATCH', async () => {
    const user = userEvent.setup();
    const saved = {
      ...MOCK_LIBRARY_PROBLEMS[0], id: 'source-one', title: 'Title one', statement_md: 'Submitted stem',
      draft_config: choiceConfig, draft_version: 7,
    };
    const pendingSave = deferred<{ problem: typeof saved }>();
    vi.mocked(authoringApi.updateDraft)
      .mockReturnValueOnce(pendingSave.promise)
      .mockResolvedValueOnce({
        problem: {
          ...saved, statement_md: 'Newer stem', draft_config: { ...choiceConfig, answer_key: 'beta' }, draft_version: 8,
        }
      });
    render(workbench([inline('one', choiceConfig), inline('two', { kind: 'true_false', answer_key: true })]));
    await user.click(screen.getByTestId('member-edit-inline-0'));
    fireEvent.change(screen.getByTestId('inline-editor-stem-one'), { target: { value: 'Submitted stem' } });
    await user.click(screen.getByTestId('inline-editor-save-one'));
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('source-one', expect.objectContaining({
      statement_md: 'Submitted stem', expected_draft_version: 3,
    }));

    await user.click(screen.getByTestId('group-try-open'));
    expect(screen.getByTestId('group-try-view')).toHaveTextContent('Submitted stem');
    await user.click(screen.getByTestId('group-try-close'));
    expect(screen.getByTestId('inline-editor-stem-one')).toBeEnabled();
    fireEvent.change(screen.getByTestId('inline-editor-stem-one'), { target: { value: 'Newer stem' } });
    await user.click(within(screen.getByTestId('inline-member-editor-one')).getAllByRole('radio')[1]);
    await user.click(screen.getByTestId('member-move-up-1'));
    await user.click(screen.getByTestId('member-edit-inline-0'));
    fireEvent.change(screen.getByTestId('inline-editor-stem-two'), { target: { value: 'Other unsaved stem' } });
    expect(screen.getByTestId('inline-editor-save-two')).toBeEnabled();
    await user.click(screen.getByTestId('member-edit-inline-1'));
    expect(screen.getByTestId('inline-editor-save-one')).toBeDisabled();
    expect(authoringApi.updateDraft).toHaveBeenCalledTimes(1);

    pendingSave.resolve({ problem: saved });
    await waitFor(() => expect(screen.getByTestId('inline-editor-save-one')).toBeEnabled());
    expect(within(screen.getByTestId('group-member-card-1')).getByTestId('inline-editor-stem-one')).toHaveValue('Newer stem');
    expect(screen.getByTestId('preview-member-one')).toHaveTextContent('Newer stem');
    expect(screen.getByTestId('preview-member-two')).toHaveTextContent('Other unsaved stem');
    await user.click(screen.getByTestId('inline-editor-save-one'));
    expect(authoringApi.updateDraft).toHaveBeenLastCalledWith('source-one', expect.objectContaining({
      statement_md: 'Newer stem', expected_draft_version: 7, draft_config: { ...choiceConfig, answer_key: 'beta' },
    }));
    expect(screen.queryByTestId('inline-member-editor-one')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('group-save-btn'));
    expect(screen.getByTestId('inline-editor-stem-two')).toHaveValue('Other unsaved stem');
    expect(authoringApi.replaceGroupMembers).not.toHaveBeenCalled();
  });

  it.each([
    { config: {} },
    { config: { points: 5, options: [{ option_id: 'unfinished', note: 'Keep this' }], custom: { enabled: true } } },
  ])('edits only the explanation of an incomplete objective draft: $config', async ({ config }) => {
    const user = userEvent.setup();
    render(workbench([inline('empty', config)]));
    await user.click(screen.getByTestId('member-edit-inline-0'));
    const editor = within(screen.getByTestId('inline-member-editor-empty'));
    expect(editor.getByText(/请先选择客观题题型|Select an objective question type/)).toBeVisible();
    expect(editor.queryByRole('radio')).not.toBeInTheDocument();
    await user.type(editor.getByRole('textbox', { name: /题目解析|Explanation/ }), 'Rationale');
    await user.click(editor.getByTestId('inline-editor-save-empty'));
    expect(vi.mocked(authoringApi.updateDraft).mock.calls[0][1].draft_config).toStrictEqual({
      ...config, explanation_md: 'Rationale',
    });
  });

  it('initializes single choice only when selected explicitly on a blank draft', async () => {
    const user = userEvent.setup();
    render(workbench([inline('empty', {})]));
    await user.click(screen.getByTestId('member-edit-inline-0'));
    const editor = within(screen.getByTestId('inline-member-editor-empty'));
    await user.type(editor.getByRole('textbox', { name: /题目解析|Explanation/ }), 'Rationale');
    await user.click(editor.getByRole('button', { name: /单选题|Single Choice/, pressed: false }));
    expect(editor.getByRole('button', { name: /单选题|Single Choice/, pressed: true })).toBeVisible();
    expect(editor.getAllByRole('radio')[0]).toBeEnabled();
    await user.click(editor.getByTestId('inline-editor-save-empty'));
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('source-empty', expect.objectContaining({
      draft_config: expect.objectContaining({ kind: 'single_choice', explanation_md: 'Rationale' }),
    }));
  });

  it('synchronizes typed, repeated and removed blanks without inventing a default blank or grading incomplete keys', async () => {
    const user = userEvent.setup();
    render(workbench([inline('fill', { kind: 'fill_blank' }, { source_statement_md: '' })]));
    await user.click(screen.getByTestId('member-edit-inline-0'));
    expect(screen.queryByTestId(/inline-blank-fill-/)).not.toBeInTheDocument();
    const stem = screen.getByTestId('inline-editor-stem-fill');
    fireEvent.change(stem, { target: { value: 'A {{x}} B {{y}} C {{x}}' } });
    expect(screen.getAllByTestId(/inline-blank-fill-/)).toHaveLength(2);
    fireEvent.change(stem, { target: { value: 'A {{x}} B {{x}}' } });
    expect(screen.queryByTestId('inline-blank-fill-y')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('group-try-open'));
    await user.type(within(await screen.findByTestId('objective-blank-x')).getByRole('textbox'), 'second');
    await user.click(screen.getByTestId('group-try-grade'));
    expect(screen.queryByTestId('group-try-score')).not.toBeInTheDocument();
    expect(screen.getByTestId('group-try-skipped')).toHaveTextContent(/1.*10/);
    await user.click(screen.getByTestId('group-try-close'));
    await user.type(screen.getByTestId('inline-blank-fill-x'), 'first | second');
    await user.click(screen.getByTestId('group-try-open'));
    await user.click(screen.getByTestId('group-try-grade'));
    expect(screen.getByTestId('group-try-score')).toHaveTextContent('10 / 10');
    await user.click(screen.getByTestId('group-try-close'));
    await user.click(screen.getByTestId('inline-insert-blank-fill'));
    expect(screen.getByTestId('inline-blank-fill-blank_1')).toBeInTheDocument();
    await user.click(screen.getByTestId('inline-editor-save-fill'));
    expect(authoringApi.updateDraft).toHaveBeenCalledWith('source-fill', expect.objectContaining({
      expected_draft_version: 3,
      draft_config: expect.objectContaining({
        blanks: expect.arrayContaining([
          expect.objectContaining({ blank_id: 'x', accepted_answers: ['first', 'second'] }),
          expect.objectContaining({ blank_id: 'blank_1', accepted_answers: [] }),
        ])
      }),
    }));
  });

  it('isolates pinned plugin content from its private config and lazy-loads the real sandboxed slot', async () => {
    const user = userEvent.setup();
    const plugin = {
      ...MOCK_PLUGINS[1], plugin_id: 'thirdparty.sim_slots',
      manifest: { problem_config_schema: { properties: { prompt: { 'x-student-visible': true } } } },
    };
    const slot = inline('custom', {}, {
      source_plugin_id: plugin.plugin_id, source_visibility_scope: 'library', source_statement_md: undefined,
      pinned_source_revision_id: 'frozen', latest_source_revision_id: 'newer',
    });
    vi.mocked(problemsApi.getRevision).mockResolvedValue({
      revision: {
        problem_id: 'source-custom', id: 'frozen', revision_no: 1, title: 'Slot', statement_md: 'Frozen prompt',
        plugin_id: plugin.plugin_id, plugin_version: '1.0.0', created_at: '2026-06-01',
        public_problem_config: { prompt: 'Visible' },
        problem_config: { prompt: 'Private prompt', grading_notes: 'Private' },
      }
    });
    vi.mocked(problemsApi.getPluginUIDescriptor).mockResolvedValue({
      plugin_id: plugin.plugin_id, requested_version: '1.0.0', resolved_version: '1.0.0',
      execution_mode: 'staged_dag', display_name: 'Simulator', answer_payload_schema: { type: 'object' },
      ui_slots: { answer_input: { entry: 'answer.html', mode: 'replace' } },
    });
    const sources = [{ ...slot, localKey: 'custom' }, {
      ...inline('fill', {
        kind: 'fill_blank', explanation_md: 'Secret', blanks: [{ blank_id: 'x', accepted_answers: ['Secret'], extra_key: 'Secret' }],
      }), localKey: 'fill'
    }];
    const projected = renderHook(() => useGroupPreview('g', sources, [plugin], 'edit'), { wrapper: LocaleProvider });
    await waitFor(() => expect(projected.result.current.questions[0].public_problem_config).toEqual({ prompt: 'Visible' }));
    expect(projected.result.current.questions[0]).not.toHaveProperty('problem_config');
    expect(projected.result.current.questions[1].public_problem_config).toEqual({
      kind: 'fill_blank', points: 10, blanks: [{ blank_id: 'x' }],
    });
    projected.unmount();
    render(workbench([slot], [plugin]));
    expect(await screen.findByText('Frozen prompt')).toBeInTheDocument();
    await user.click(screen.getByTestId('group-try-open'));
    expect(await screen.findByTestId('toggle-member-custom')).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByTestId('plugin-slot-iframe-answer_input')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('toggle-member-custom'));
    expect(screen.getByTestId('plugin-slot-iframe-answer_input')).toHaveAttribute('sandbox', 'allow-scripts');
    expect(screen.getByTestId('group-try-view')).toHaveTextContent('Frozen prompt');
  });

  it('distinguishes incomplete inline stems from legacy published items and retries only a failed descriptor', async () => {
    const user = userEvent.setup();
    vi.mocked(problemsApi.getPluginUIDescriptor).mockRejectedValueOnce(new Error('Temporary failure'));
    render(workbench([
      inline('unfinished', choiceConfig, { source_statement_md: '  ' }),
      inline('legacy', {}, {
        source_visibility_scope: 'library', pinned_source_revision_id: 'legacy-pin',
        pinned_revision_title: 'Legacy title', source_statement_md: '',
        source_public_config: { kind: 'true_false' },
      }),
    ]));
    await user.click(screen.getByTestId('group-try-open'));
    const retry = await screen.findByTestId('retry-member-legacy');
    expect(screen.queryByTestId('retry-member-unfinished')).not.toBeInTheDocument();
    expect(screen.getByTestId('group-try-view')).not.toHaveTextContent('selected_option_id');
    await user.click(retry);
    expect(await screen.findByTestId('objective-tf-false')).toBeInTheDocument();
    expect(screen.getByTestId('group-member-card-legacy')).toHaveTextContent('Legacy title');
    expect(screen.queryByTestId('objective-option-alpha')).not.toBeInTheDocument();
  });

  it('retries a failed pinned revision in place and invalidates only that answer on a version change', async () => {
    const user = userEvent.setup();
    const local = inline('local', { kind: 'true_false', answer_key: false });
    const library = inline('bank', {}, {
      source_visibility_scope: 'library', source_problem_id: 'p-obj-1',
      pinned_source_revision_id: 'rev-obj-1', latest_source_revision_id: 'rev-obj-2',
    });
    vi.mocked(problemsApi.getRevision).mockRejectedValueOnce(new Error('No network'));
    const view = render(workbench([library, local]));
    await user.click(screen.getByTestId('group-try-open'));
    await user.click(await screen.findByTestId('objective-tf-false'));
    expect(screen.getByTestId('group-try-view')).not.toHaveTextContent('selected_option_id');
    await user.click(screen.getByTestId('retry-member-bank'));
    await user.click(await screen.findByTestId('objective-option-alpha'));
    await user.click(screen.getByTestId('group-try-close'));
    view.rerender(workbench([{
      ...library, pinned_source_revision_id: 'rev-obj-2', source_statement_md: 'Q1 stem',
      source_public_config: { kind: 'single_choice', options: [...choiceConfig.options].reverse() },
    }, local]));
    await user.click(screen.getByTestId('group-try-open'));
    expect(screen.getByTestId('group-try-reset')).toHaveTextContent('1');
    expect(within(screen.getByTestId('objective-option-alpha')).getByRole('radio')).not.toBeChecked();
    expect(within(screen.getByTestId('objective-tf-false')).getByRole('radio')).toBeChecked();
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
    vi.mocked(problemsApi.practice).mockResolvedValue({
      types: { group: '' }, total: 1,
      problems: [{ ...MOCK_LIBRARY_PROBLEMS[2], status: 'Unsubmitted', attempts: 0 }],
    });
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

    await user.keyboard('{Escape}');
    const discard = await screen.findByRole('alertdialog');
    await user.click(within(discard).getByRole('button', { name: '取消' }));
    expect(textarea).toHaveValue('1. What is 2+2?\nA. 3\nB. 4');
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

  it('locks the batch and group through library promotion and the reload after a partial failure', async () => {
    const user = userEvent.setup();
    const promotion = deferred<PromoteGroupMemberResponse>();
    const refresh = deferred<void>();
    const onReload = vi.fn(() => refresh.promise);
    const detail = { ...MOCK_GROUP_DETAIL, group_members: [inline('one', choiceConfig)] };
    vi.mocked(authoringApi.createInlineGroupMembers).mockResolvedValueOnce({
      problem: { ...detail, draft_version: 2 }, created_member_ids: ['a', 'b', 'c'],
    });
    vi.mocked(authoringApi.promoteGroupMember)
      .mockResolvedValueOnce({ problem: { ...detail, draft_version: 3 }, promoted_problem: { ...detail, id: 'source-a' } })
      .mockReturnValueOnce(promotion.promise);
    render(<LocaleProvider><MemoryRouter>
      <ProblemGroupWorkbench detail={detail} plugins={MOCK_PLUGINS} onReload={onReload} />
    </MemoryRouter></LocaleProvider>);
    await user.click(screen.getByTestId('toggle-shared-material-btn'));
    const opener = screen.getByTestId('open-batch-import-btn');
    await user.click(opener);
    await user.click(screen.getByTestId('batch-import-fill-sample'));
    await user.click(screen.getByTestId('batch-import-mode-bank'));
    await user.click(screen.getByTestId('batch-import-confirm-btn'));
    await waitFor(() => expect(authoringApi.promoteGroupMember).toHaveBeenLastCalledWith('group-1', 'b',
      expect.objectContaining({ expected_draft_version: 3 })));
    const locked = async () => {
      await user.keyboard('{Escape}{Control>}s{/Control}');
      expect(screen.getByRole('dialog')).toHaveAttribute('aria-busy', 'true');
      expect(screen.getByTestId('batch-import-textarea')).toBeDisabled();
      for (const id of ['group-title-input', 'group-shared-material-input', 'member-points-input-0']) {
        expect(screen.getByTestId(id).closest('[inert]')).not.toBeNull();
      }
      expect(authoringApi.updateDraft).not.toHaveBeenCalled();
    };
    await locked();
    promotion.reject(new Error('promotion offline'));
    await waitFor(() => expect(onReload).toHaveBeenCalledTimes(1));
    await locked();
    refresh.resolve();
    expect(await screen.findByRole('alert')).toHaveTextContent('promotion offline');
    expect(authoringApi.promoteGroupMember).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(opener).toHaveFocus());
    await user.type(screen.getByTestId('group-title-input'), ' edited');
    expect(screen.getByTestId('group-title-input')).toHaveValue('Midterm Composite Set edited');
  });

  it('keeps the group edits and pasted batch when the prerequisite member save fails', async () => {
    const user = userEvent.setup();
    vi.mocked(authoringApi.replaceGroupMembers).mockRejectedValueOnce(new Error('offline'));
    render(workbench([inline('one', choiceConfig)]));
    await user.type(screen.getByTestId('group-title-input'), ' edited');
    await user.click(screen.getByTestId('open-batch-import-btn'));
    await user.click(screen.getByTestId('batch-import-fill-sample'));
    await user.click(screen.getByTestId('batch-import-mode-bank'));
    await user.click(screen.getByTestId('batch-import-confirm-btn'));
    expect(await screen.findByRole('alert')).toHaveTextContent('offline');
    expect(screen.getByTestId('batch-import-textarea')).toBeEnabled();
    expect(screen.getByTestId('batch-import-mode-bank')).toBeChecked();
    expect(screen.getByTestId('batch-import-confirm-btn')).toBeEnabled();
    expect(authoringApi.createInlineGroupMembers).not.toHaveBeenCalled();
    await user.keyboard('{Escape}');
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '放弃修改' }));
    expect(screen.getByTestId('group-title-input')).toHaveValue('Midterm Composite Set edited');
    const leave = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(leave);
    expect(leave.defaultPrevented).toBe(true);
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
