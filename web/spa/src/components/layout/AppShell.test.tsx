import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../../api/client';
import { AuthProvider } from '../../contexts/AuthContext';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import type { GlobalRole } from '../../types/api';
import { AppShell } from './AppShell';
import { ResourceCrumb } from './ResourceCrumb';

function mockMeFetch(role: GlobalRole) {
  return vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = typeof input === 'string' ? input : input.toString();
    if (url === '/api/v1/auth/me') {
      return new Response(
        JSON.stringify({
          user: {
            id: 'u-1',
            username: `${role}_user`,
            email: `${role}@example.edu`,
            display_name: `${role} Display`,
            global_role: role,
            is_active: true,
          },
          principal_type: 'human_session',
          csrf_token: 'csrf-shell-token',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url === '/api/v1/auth/logout') {
      return new Response(JSON.stringify({ status: 'logged_out' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    return new Response(JSON.stringify({ error: { code: 'NOT_FOUND', message: 'not found' } }), {
      status: 404,
      headers: { 'Content-Type': 'application/json' },
    });
  });
}

function renderShell(role: GlobalRole, review = false, path = '/', resource?: string) {
  const fetchSpy = mockMeFetch(role);
  render(
    <MemoryRouter initialEntries={[path]}>
      <ThemeProvider>
        <LocaleProvider>
          <AuthProvider>
            <AppShell collaboration={{ manage: false, review }}>
              {resource && <ResourceCrumb label={resource} />}
              <div>workspace-content</div>
            </AppShell>
          </AuthProvider>
        </LocaleProvider>
      </ThemeProvider>
    </MemoryRouter>,
  );
  return fetchSpy;
}

describe('AppShell (Variant A role-adaptive sidebar & topbar utilities)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    clearCsrfToken();
  });

  it('shows only Learning & Solving nav group for student role', async () => {
    renderShell('student');

    const sidebar = await screen.findByRole('complementary');
    expect(within(sidebar).getByText('学习与作答')).toBeInTheDocument();
    expect(within(sidebar).queryByText('题库与评阅')).not.toBeInTheDocument();
    expect(within(sidebar).queryByText('系统运维')).not.toBeInTheDocument();
    expect(within(sidebar).queryByRole('link', { name: '个人中心' })).not.toBeInTheDocument();
  });

  it('shows just the dashboard at home and lets a reader follow the trail back from a collection', async () => {
    const user = userEvent.setup();
    renderShell('student');
    const trail = await screen.findByRole('navigation', { name: '面包屑' });
    expect(trail).toHaveTextContent(/^工作台$/);
    expect(within(trail).queryByRole('link')).toBeNull();
    await user.click(screen.getByRole('link', { name: '题库' }));
    expect(trail).toHaveTextContent(/^工作台题库$/);
    await user.click(within(trail).getByRole('link', { name: '工作台' }));
    expect(trail).toHaveTextContent(/^工作台$/);
  });

  it.each(['student', 'instructor'] as const)('links only accessible parents of a shared problem for a %s', async role => {
    renderShell(role, false, '/authoring/problems/shared', 'G2000');
    const trail = within(await screen.findByRole('navigation', { name: '面包屑' }));
    expect(trail.getByRole('link', { name: '工作台' })).toHaveAttribute('href', '/');
    expect(trail.getByText('G2000')).toHaveAttribute('aria-current', 'page');
    const parent = trail.queryByRole('link', { name: '题目编排' });
    if (role === 'student') expect(parent).toBeNull();
    else expect(parent).toHaveAttribute('href', '/authoring/problems');
  });

  it('opens account actions by keyboard and returns focus on Escape', async () => {
    const user = userEvent.setup();
    renderShell('student');
    const avatar = await screen.findByRole('button', { name: /账号菜单/ });
    avatar.focus();
    await user.keyboard('{Enter}');
    const menu = await screen.findByRole('menu');
    expect(within(menu).getByText('考生')).toBeVisible();
    expect(within(menu).getByRole('menuitem', { name: '个人资料' })).toHaveFocus();
    await user.keyboard('{ArrowDown}');
    expect(within(menu).getByRole('menuitem', { name: '账号安全' })).toHaveFocus();
    await user.keyboard('{Escape}');
    await waitFor(() => expect(avatar).toHaveFocus());
  });

  it('shows Learning & Authoring nav groups (but not Operations) for instructor role', async () => {
    renderShell('instructor');

    const sidebar = await screen.findByRole('complementary');
    expect(within(sidebar).getByText('学习与作答')).toBeInTheDocument();
    expect(within(sidebar).getByText('题库与评阅')).toBeInTheDocument();
    expect(within(sidebar).queryByText('系统运维')).not.toBeInTheDocument();
    expect(within(sidebar).getByRole('link', { name: '活动管理' })).toBeInTheDocument();
    expect(within(sidebar).queryByRole('link', { name: '人工评阅' })).not.toBeInTheDocument();
  });

  it.each(['student', 'instructor'] as const)('shows review to an authorized %s', async role => {
    renderShell(role, true);
    const sidebar = await screen.findByRole('complementary');
    expect(within(sidebar).getByRole('link', { name: '人工评阅' })).toHaveAttribute('href', '/review');
    if (role === 'student') expect(within(sidebar).queryByRole('link', { name: '活动管理' })).not.toBeInTheDocument();
  });

  it('keeps the session on a failed logout and lets the user cancel or retry', async () => {
    const user = userEvent.setup();
    const fetch = renderShell('student');
    const avatar = await screen.findByRole('button', { name: /账号菜单/ });
    fetch.mockRejectedValueOnce(new TypeError('offline'));
    await user.click(avatar);
    await user.click(screen.getByRole('menuitem', { name: '退出登录' }));
    await user.click(screen.getByRole('button', { name: '退出登录' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('未能退出登录');
    await user.keyboard('{Escape}');
    await waitFor(() => expect(avatar).toHaveFocus());
    expect(screen.getByText('workspace-content')).toBeVisible();
    await user.click(avatar);
    await user.click(screen.getByRole('menuitem', { name: '退出登录' }));
    await user.click(screen.getByRole('button', { name: '退出登录' }));
    await waitFor(() => expect(avatar).not.toBeInTheDocument());
  });
  it('shows all three nav groups for admin role', async () => {
    renderShell('admin');

    const sidebar = await screen.findByRole('complementary');
    expect(within(sidebar).getByText('学习与作答')).toBeInTheDocument();
    expect(within(sidebar).getByText('题库与评阅')).toBeInTheDocument();
    expect(within(sidebar).getByText('系统运维')).toBeInTheDocument();
    expect(within(sidebar).getByRole('link', { name: '运维监控' })).toBeInTheDocument();
    expect(within(sidebar).getByRole('link', { name: '故障排障' })).toBeInTheDocument();
  });

  it('toggles Light/Dark theme, switches zh-CN/en-US pure monolingual UI, renders reserved countdown slot, and logs out with X-CSRF-Token', async () => {
    const user = userEvent.setup();
    const fetchSpy = renderShell('admin');

    const sidebar = await screen.findByRole('complementary');
    expect(within(sidebar).getByText('系统运维')).toBeInTheDocument();
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(document.documentElement.lang).toBe('zh-CN');

    // Reserved assessment countdown slot exists
    expect(screen.getByTestId('topbar-countdown-slot')).toBeInTheDocument();

    // Toggle theme Light -> Dark
    const themeBtn = screen.getByTestId('theme-toggle');
    await user.click(themeBtn);
    expect(document.documentElement.dataset.theme).toBe('dark');

    // Toggle locale zh-CN -> en-US
    const localeBtn = screen.getByTestId('locale-toggle');
    await user.click(localeBtn);
    expect(document.documentElement.lang).toBe('en-US');
    expect(within(sidebar).getByText('Learning & Solving')).toBeInTheDocument();
    expect(within(sidebar).getByText('Authoring & Grading')).toBeInTheDocument();
    expect(within(sidebar).getByText('System Operations')).toBeInTheDocument();
    expect(within(sidebar).queryByText('系统运维')).not.toBeInTheDocument();

    // Logout sends POST /api/v1/auth/logout with X-CSRF-Token
    await user.click(screen.getByRole('button', { name: /Account menu/ }));
    await user.click(screen.getByRole('menuitem', { name: 'Sign Out' }));
    const confirm = await screen.findByRole('alertdialog');
    await user.click(within(confirm).getByRole('button', { name: 'Sign Out' }));

    await waitFor(() => {
      const logoutCall = fetchSpy.mock.calls.find(([url]) => url === '/api/v1/auth/logout');
      expect(logoutCall).toBeDefined();
      const headers = new Headers(logoutCall?.[1]?.headers);
      expect(headers.get('X-CSRF-Token')).toBe('csrf-shell-token');
    });
  });
});
