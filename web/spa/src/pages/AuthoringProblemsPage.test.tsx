import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { LocaleProvider } from '../contexts/LocaleContext';
import { AuthoringProblemsPage } from './AuthoringProblemsPage';
import type { ListProblemsResponse, PluginListItem, ProblemSummary } from '../types/api';

describe('AuthoringProblemsPage', () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  const mockProblems: ProblemSummary[] = [
    {
      id: 'prob-1',
      slug: 'P1000',
      title: 'Two Sum Problem',
      statement_md: '# Two Sum',
      visibility: 'public',
      plugin_id: 'plugin.oi_coding',
      plugin_version: '1.0.0',
      latest_revision_id: 'rev-1',
      latest_revision: {
        id: 'rev-1',
        problem_id: 'prob-1',
        revision_no: 2,
        title: 'Two Sum Problem',
        statement_md: '# Two Sum',
        plugin_id: 'plugin.oi_coding',
        plugin_version: '1.0.0',
        problem_config: {},
        created_at: '2026-05-01T00:00:00Z',
      },
      is_maintainer: true,
      created_at: '2026-05-01T00:00:00Z',
      updated_at: '2026-05-02T12:00:00Z',
    },
    {
      id: 'prob-2',
      slug: 'P1001',
      title: 'Math Single Choice',
      statement_md: '# What is 2+2?',
      visibility: 'private',
      plugin_id: 'builtin.objective',
      plugin_version: '1.0.0',
      latest_revision: null,
      is_maintainer: true,
      created_at: '2026-05-03T00:00:00Z',
      updated_at: '2026-05-03T10:00:00Z',
    },
    {
      id: 'prob-3',
      slug: 'P1002',
      title: 'Explain QuickSort',
      statement_md: '# QuickSort Essay',
      visibility: 'public',
      plugin_id: 'builtin.subjective',
      plugin_version: '1.0.0',
      latest_revision: null,
      is_maintainer: true,
      created_at: '2026-05-04T00:00:00Z',
      updated_at: '2026-05-04T10:00:00Z',
    },
  ];

  const mockPlugins: PluginListItem[] = [
    {
      id: 'plg-1',
      plugin_id: 'plugin.oi_coding',
      version: '1.0.0',
      major_version: 1,
      plugin_api_version: 'v1',
      execution_mode: 'staged_dag',
      enabled: true,
      manifest: { display_name: 'test' },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    },
    {
      id: 'plg-2',
      plugin_id: 'builtin.objective',
      version: '1.0.0',
      major_version: 1,
      plugin_api_version: 'v1',
      execution_mode: 'single_shot',
      enabled: true,
      manifest: { display_name: 'test' },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    },
    {
      id: 'plg-3',
      plugin_id: 'builtin.subjective',
      version: '1.0.0',
      major_version: 1,
      plugin_api_version: 'v1',
      execution_mode: 'single_shot',
      enabled: true,
      manifest: { display_name: 'test' },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    },
  ];

  beforeEach(() => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : '';
      if (url.endsWith('/api/v1/problems')) {
        return new Response(JSON.stringify({ problems: mockProblems } satisfies ListProblemsResponse), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/plugins?enabled=true')) {
        return new Response(JSON.stringify({ plugins: mockPlugins }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    });
  });

  it('excludes public problems without authoring access', async () => {
    vi.mocked(globalThis.fetch).mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith('/api/v1/problems')) {
        const { is_maintainer: _ignored, ...publicProblem } = mockProblems[0];
        return new Response(JSON.stringify({ problems: [mockProblems[1], { ...publicProblem, title: 'Public only' }] }), {
          status: 200, headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ plugins: mockPlugins }), {
        status: 200, headers: { 'Content-Type': 'application/json' },
      });
    });
    render(<MemoryRouter><LocaleProvider><AuthoringProblemsPage /></LocaleProvider></MemoryRouter>);
    await screen.findByText('Math Single Choice');
    expect(screen.queryByText('Public only')).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Math Single Choice' })).toHaveAttribute('href', '/authoring/problems/prob-2');
  });

  it('confirms the appropriate draft action and sends the observed revision', async () => {
    const user = userEvent.setup();

    const fetchMock = vi.mocked(globalThis.fetch);
    let problems = mockProblems;
    fetchMock.mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : '';
      if (url.includes('/draft/discard')) {
        const deleted = url.includes('/prob-3/');
        if (deleted) problems = problems.filter(problem => problem.id !== 'prob-3');
        return Response.json({ deleted });
      }
      if (url.endsWith('/api/v1/problems')) {
        return Response.json({ problems });
      }
      return new Response(JSON.stringify({ plugins: mockPlugins }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    render(<MemoryRouter><LocaleProvider><AuthoringProblemsPage /></LocaleProvider></MemoryRouter>);
    await screen.findByText('Two Sum Problem');
    await user.click(screen.getByRole('button', { name: '放弃草稿修改' }));
    expect(screen.getByRole('alertdialog')).toHaveTextContent('还原至最新发布版本');
    await user.keyboard('{Escape}');
    expect(fetchMock.mock.calls.some(([url]) => String(url).includes('/draft/discard'))).toBe(false);
    await user.click(screen.getByRole('button', { name: '放弃草稿修改' }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: '放弃草稿修改' }));
    await waitFor(() => expect(fetchMock.mock.calls.some(([url, init]) =>
      String(url).includes('/prob-1/draft/discard') &&
      JSON.parse(String(init?.body)).latest_revision_id === 'rev-1',
    )).toBe(true));
    const remove = within(screen.getByRole('row', { name: /Explain QuickSort/ })).getByRole('button', { name: '删除草稿' });
    remove.focus();
    await user.keyboard('{Enter}{Escape}');
    await waitFor(() => expect(remove).toHaveFocus());
    await user.keyboard('{Enter}');
    expect(screen.getByRole('alertdialog')).toHaveTextContent('永久删除');
    await user.tab();
    await user.keyboard('{Enter}');
    await waitFor(() => expect(screen.getByRole('searchbox')).toHaveFocus());
    expect(screen.queryByText('Explain QuickSort')).not.toBeInTheDocument();
    expect(screen.getByText('Math Single Choice')).toBeVisible();
  });

  it('opens the editor from a passive cell and orders rows by last edit', async () => {
    render(
      <MemoryRouter initialEntries={['/authoring/problems']}>
        <LocaleProvider>
          <Routes>
            <Route path="/authoring/problems" element={<AuthoringProblemsPage />} />
            <Route path="/authoring/problems/prob-1" element={<div>Editing Two Sum</div>} />
          </Routes>
        </LocaleProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('Two Sum Problem')).toBeInTheDocument();
    });

    expect(screen.getByText('P1000')).toBeInTheDocument();
    expect(screen.getByText('Math Single Choice')).toBeInTheDocument();
    expect(screen.getByText('Explain QuickSort')).toBeInTheDocument();

    // Badges
    expect(screen.getByText(/v2/)).toBeInTheDocument();
    expect(screen.getAllByText('未发布草稿').length).toBe(2);

    expect(screen.getAllByRole('link').map(a => a.textContent)).toEqual([
      'Explain QuickSort', 'Math Single Choice', 'Two Sum Problem',
    ]);
    await userEvent.click(screen.getByText('P1000'));
    expect(screen.getByText('Editing Two Sum')).toBeVisible();
  });

  it('keeps archived revisions separate from published problems', async () => {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ problems: [{ ...mockProblems[0],
      latest_revision: { ...mockProblems[0].latest_revision, archived_at: '2026-05-03T12:00:00Z' },
    }, mockProblems[1]] }));
    const user = userEvent.setup();
    render(<MemoryRouter><LocaleProvider><AuthoringProblemsPage /></LocaleProvider></MemoryRouter>);
    await screen.findByText('已归档 v2');
    const status = screen.getByRole('combobox', { name: '状态' });
    await user.selectOptions(status, 'published');
    expect(screen.queryByText('Two Sum Problem')).not.toBeInTheDocument();
    await user.selectOptions(status, 'archived');
    expect(screen.getByText('Two Sum Problem')).toBeVisible();
    expect(screen.queryByText('Math Single Choice')).not.toBeInTheDocument();
  });

  it('filters problems by search keyword, question type, and publish status', async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={['/authoring/problems']}>
        <LocaleProvider>
          <Routes>
            <Route path="/authoring/problems" element={<AuthoringProblemsPage />} />
          </Routes>
        </LocaleProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('Two Sum Problem')).toBeInTheDocument();
    });

    // Search by title or code
    const searchInput = screen.getByTestId('authoring-problems-search');
    await user.type(searchInput, 'P1001');
    expect(screen.queryByText('Two Sum Problem')).not.toBeInTheDocument();
    expect(screen.getByText('Math Single Choice')).toBeInTheDocument();

    await user.clear(searchInput);
    expect(screen.getByText('Two Sum Problem')).toBeInTheDocument();

    // Filter by question type via quick filter tabs
    const filterTabs = screen.getByTestId('authoring-type-filter-tabs');
    expect(filterTabs).toBeInTheDocument();
    await user.click(screen.getByTestId('authoring-type-tab-plugin.oi_coding'));
    expect(screen.getByText('Two Sum Problem')).toBeInTheDocument();
    expect(screen.queryByText('Math Single Choice')).not.toBeInTheDocument();

    // Filter by publish status
    await user.click(screen.getByTestId('authoring-type-tab-all'));
    const statusSelect = screen.getByTestId('authoring-problems-status-filter');
    await user.selectOptions(statusSelect, 'published');
    expect(screen.getByText('Two Sum Problem')).toBeInTheDocument();
    expect(screen.queryByText('Math Single Choice')).not.toBeInTheDocument();
  });

  it('dynamically renders third-party Plugin Manifest cards in New Problem modal and filter tabs', async () => {
    const thirdPartyPlugin: PluginListItem = {
      id: 'plg-4',
      plugin_id: 'plugin.verilog_sim',
      version: '2.1.0',
      major_version: 2,
      plugin_api_version: 'v1',
      execution_mode: 'staged_dag',
      enabled: true,
      manifest: {
        display_name: 'Verilog Simulation',
        description: 'RTL synthesis and waveform grading',
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    };
    const thirdPartyProblem: ProblemSummary = {
      id: 'prob-4',
      slug: 'P1009',
      title: '4-bit Counter RTL',
      statement_md: '# Counter',
      visibility: 'private',
      plugin_id: 'plugin.verilog_sim',
      plugin_version: '2.1.0',
      latest_revision: null,
      is_maintainer: true,
      created_at: '2026-05-05T00:00:00Z',
      updated_at: '2026-05-05T10:00:00Z',
    };

    let createdPayload: unknown = null;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : '';
      if (url.endsWith('/api/v1/problems') && init?.method === 'POST') {
        createdPayload = JSON.parse(String(init.body));
        return new Response(
          JSON.stringify({
            problem: {
              id: 'prob-verilog-new',
              slug: null,
              title: 'Untitled Problem',
              visibility: 'private',
              plugin_id: 'plugin.verilog_sim',
              plugin_version: '2.1.0',
            },
          }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.endsWith('/api/v1/problems')) {
        return new Response(JSON.stringify({ problems: [...mockProblems, thirdPartyProblem] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/plugins?enabled=true')) {
        return new Response(JSON.stringify({ plugins: [...mockPlugins, thirdPartyPlugin] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    });

    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={['/authoring/problems']}>
        <LocaleProvider>
          <Routes>
            <Route path="/authoring/problems" element={<AuthoringProblemsPage />} />
            <Route path="/authoring/problems/:problemId" element={<div data-testid="workbench-page">Workbench</div>} />
          </Routes>
        </LocaleProvider>
      </MemoryRouter>,
    );

    await screen.findByText('4-bit Counter RTL');

    // Colored type icon badge sits right next to the Problem Code
    expect(screen.getByTestId('problem-code-cell-prob-4')).toHaveTextContent('P1009');
    expect(screen.getByTestId('problem-code-cell-prob-4')).toHaveTextContent('Verilog Simulation');

    // Third-party plugin appears in quick filter tabs
    await user.click(screen.getByTestId('authoring-type-tab-plugin.verilog_sim'));
    expect(screen.getByText('4-bit Counter RTL')).toBeInTheDocument();
    expect(screen.queryByText('Two Sum Problem')).not.toBeInTheDocument();

    // Open New Problem card modal and verify third-party manifest title & description appear
    await user.click(screen.getByTestId('authoring-new-problem-btn'));
    expect(screen.getByText('RTL synthesis and waveform grading')).toBeInTheDocument();
    await user.click(screen.getByTestId('quick-create-card-plugin.verilog_sim'));

    await waitFor(() => {
      expect(screen.getByTestId('workbench-page')).toBeInTheDocument();
    });
    expect(createdPayload).toMatchObject({
      plugin_id: 'plugin.verilog_sim',
      plugin_version: '2.1.0',
    });
  });

  it.each([
    [/OI \/ 交互编程题/i, 'plugin.oi_coding'],
    [/客观题/i, 'builtin.objective'],
    [/空白主观题/i, 'builtin.subjective'],
  ])('quick-creates %s with its registered plugin', async (option, pluginId) => {
    let createdPayload: unknown = null;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : '';
      if (url.endsWith('/api/v1/problems') && init?.method === 'POST') {
        createdPayload = JSON.parse(String(init.body));
        return new Response(
          JSON.stringify({
            problem: {
              id: 'prob-new',
              slug: 'P1003',
              title: 'Untitled Problem',
              visibility: 'private',
              plugin_id: 'plugin.oi_coding',
              plugin_version: '1.0.0',
            },
          }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.endsWith('/api/v1/problems')) {
        return new Response(JSON.stringify({ problems: mockProblems }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/plugins?enabled=true')) {
        return new Response(JSON.stringify({ plugins: mockPlugins }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    });

    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={['/authoring/problems']}>
        <LocaleProvider>
          <Routes>
            <Route path="/authoring/problems" element={<AuthoringProblemsPage />} />
            <Route path="/authoring/problems/:problemId" element={<div data-testid="workbench-page">Workbench</div>} />
          </Routes>
        </LocaleProvider>
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByText('Two Sum Problem')).toBeInTheDocument();
    });

    const newBtn = screen.getByRole('button', { name: /\+ 新建题目/i });
    await user.click(newBtn);

    expect(screen.getByRole('heading', { level: 2, name: '新建题目' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /OI \/ 交互编程题/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /客观题/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /空白主观题/i })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: option }));

    await waitFor(() => {
      expect(screen.getByTestId('workbench-page')).toBeInTheDocument();
    });

    expect(createdPayload).toMatchObject({
      plugin_id: pluginId,
    });
  });
});
