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

function renderShell(role: GlobalRole) {
  const fetchSpy = mockMeFetch(role);
  render(
    <MemoryRouter initialEntries={['/profile']}>
      <ThemeProvider>
        <LocaleProvider>
          <AuthProvider>
            <AppShell>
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
    expect(within(sidebar).getByRole('link', { name: '个人中心' })).toBeInTheDocument();
  });

  it('shows Learning & Authoring nav groups (but not Operations) for instructor role', async () => {
    renderShell('instructor');

    const sidebar = await screen.findByRole('complementary');
    expect(within(sidebar).getByText('学习与作答')).toBeInTheDocument();
    expect(within(sidebar).getByText('题库与评阅')).toBeInTheDocument();
    expect(within(sidebar).queryByText('系统运维')).not.toBeInTheDocument();
    expect(within(sidebar).getByRole('link', { name: '人工评阅' })).toBeInTheDocument();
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
    const logoutBtn = screen.getByTestId('logout-button');
    await user.click(logoutBtn);

    await waitFor(() => {
      const logoutCall = fetchSpy.mock.calls.find(([url]) => url === '/api/v1/auth/logout');
      expect(logoutCall).toBeDefined();
      const headers = new Headers(logoutCall?.[1]?.headers);
      expect(headers.get('X-CSRF-Token')).toBe('csrf-shell-token');
    });
  });
});
