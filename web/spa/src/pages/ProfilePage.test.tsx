import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../api/client';
import { AppRoutes } from '../App';
import { AuthProvider } from '../contexts/AuthContext';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';
import type { APIToken } from '../types/api';

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderProfile(path = '/profile') {
  render(
    <MemoryRouter initialEntries={[path]}>
      <ThemeProvider>
        <LocaleProvider>
          <AuthProvider>
            <AppRoutes />
          </AuthProvider>
        </LocaleProvider>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

describe('ProfilePage (Change Password & PAT Lifecycle)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    clearCsrfToken();
  });

  it('lists PATs, creates a new PAT with X-CSRF-Token displaying one-time plaintext, and revokes a PAT', async () => {
    const user = userEvent.setup();
    const tokens: APIToken[] = [
      {
        id: 'tok-existing',
        name: 'Existing CLI Token',
        token_prefix: 'sim_pat_exist1',
        scopes: ['problems:read'],
        expires_at: '2099-01-01T00:00:00Z',
        created_at: '2026-06-01T10:00:00Z',
      },
    ];

    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/v1/auth/me') {
        return jsonRes({
          user: {
            id: 'u-inst',
            username: 'prof_chen',
            email: 'chen@example.edu',
            display_name: 'Prof. Chen',
            global_role: 'instructor',
            is_active: true,
          },
          principal_type: 'human_session',
          csrf_token: 'csrf-profile-777',
        });
      }
      if (url === '/api/v1/tokens' && method === 'GET') {
        return jsonRes({ api_tokens: tokens });
      }
      if (url === '/api/v1/tokens' && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}'));
        const created: APIToken = {
          id: 'tok-new-1',
          name: body.name,
          token_prefix: 'sim_pat_new999',
          scopes: body.scopes,
          expires_at: '2099-06-01T00:00:00Z',
          created_at: '2026-12-07T10:00:00Z',
        };
        tokens.unshift(created);
        return jsonRes(
          {
            token: 'sim_pat_new999_full_plaintext_secret_once',
            api_token: created,
          },
          201,
        );
      }
      if (url === '/api/v1/tokens/tok-existing' && method === 'DELETE') {
        const target = tokens.find((t) => t.id === 'tok-existing');
        if (target) {
          target.revoked_at = '2026-12-07T10:05:00Z';
        }
        return jsonRes({ status: 'revoked' });
      }
      return jsonRes({}, 404);
    });

    renderProfile();
    expect(await screen.findByText('chen@example.edu')).toBeVisible();
    expect(screen.queryByLabelText('当前密码')).toBeNull();
    expect(screen.queryByLabelText('主题')).toBeNull();
    expect(fetchSpy.mock.calls.some(([url]) => url === '/api/v1/tokens')).toBe(false);
    await user.click(screen.getByRole('button', { name: /账号菜单/ }));
    await user.click(screen.getByRole('menuitem', { name: 'API 令牌' }));
    expect(screen.queryByText('chen@example.edu')).toBeNull();
    expect(within(screen.getByRole('navigation', { name: '个人中心' })).getByRole('link', { name: 'API 令牌' }))
      .toHaveAttribute('aria-current', 'page');
    const crumbs = within(screen.getByRole('navigation', { name: '面包屑' }));
    expect(crumbs.getByRole('link', { name: '个人中心' })).toHaveAttribute('href', '/profile');
    expect(crumbs.getByText('API 令牌')).toHaveAttribute('aria-current', 'page');

    // Existing token rendered
    await screen.findByText('Existing CLI Token');
    expect(screen.getByText('sim_pat_exist1')).toBeInTheDocument();

    const issue = screen.getByRole('button', { name: '签发新令牌' });
    await user.click(issue);
    await user.type(screen.getByLabelText('令牌名称'), 'CI Grading Bot');
    await user.keyboard('{Escape}');
    const discard = await screen.findByRole('alertdialog');
    await waitFor(() => expect(within(discard).getByRole('button', { name: '取消' })).toHaveFocus());
    await user.keyboard('{Escape}');
    expect(screen.getByLabelText('令牌名称')).toHaveValue('CI Grading Bot');
    expect(screen.queryByRole('checkbox', { name: /admin/ })).not.toBeInTheDocument();
    await user.click(screen.getByLabelText(/problems:read/));
    await user.click(screen.getByLabelText(/submissions:write/));
    await user.click(screen.getByRole('button', { name: '创建令牌' }));

    // One-time plaintext token is displayed
    await screen.findByDisplayValue('sim_pat_new999_full_plaintext_secret_once');
    await user.click(screen.getByRole('button', { name: '关闭' }));
    await waitFor(() => expect(issue).toHaveFocus());
    expect(screen.queryByDisplayValue('sim_pat_new999_full_plaintext_secret_once')).not.toBeInTheDocument();
    expect(screen.getByText('CI Grading Bot')).toBeInTheDocument();

    // Verify CSRF header on POST /api/v1/tokens
    const postCall = fetchSpy.mock.calls.find(
      ([url, init]) => url === '/api/v1/tokens' && init?.method === 'POST',
    );
    expect(postCall).toBeDefined();
    expect(new Headers(postCall?.[1]?.headers).get('X-CSRF-Token')).toBe('csrf-profile-777');

    const revoke = within(screen.getByRole('row', { name: /Existing CLI Token/ })).getByRole('button', { name: '吊销' });
    await user.click(revoke);
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('Existing CLI Token');
    await user.click(screen.getByRole('button', { name: '取消' }));
    await waitFor(() => expect(revoke).toHaveFocus());
    expect(fetchSpy.mock.calls.some(([, init]) => init?.method === 'DELETE')).toBe(false);
    await user.click(revoke);
    await user.click(screen.getByRole('button', { name: '确认吊销' }));

    await waitFor(() => {
      const delCall = fetchSpy.mock.calls.find(
        ([url, init]) => url === '/api/v1/tokens/tok-existing' && init?.method === 'DELETE',
      );
      expect(delCall).toBeDefined();
      expect(new Headers(delCall?.[1]?.headers).get('X-CSRF-Token')).toBe('csrf-profile-777');
    });
    await screen.findByText('已吊销');
  });

  it('retries a failed token list, guards dirty preferences and applies only explicit saves', async () => {
    const user = userEvent.setup();
    let attempts = 0;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async url => {
      if (url === '/api/v1/auth/me') {
        return jsonRes({ user: { id: 'student', username: 'student', global_role: 'student', is_active: true } });
      }
      if (url === '/api/v1/tokens') {
        if (!attempts++) throw new TypeError('offline');
        return jsonRes({ api_tokens: [] });
      }
      return jsonRes({}, 404);
    });
    renderProfile('/profile/tokens');
    expect(await screen.findByRole('alert')).toHaveTextContent('未能加载令牌列表');
    expect(screen.queryByText('尚未创建任何个人 API 令牌。')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '重试' }));
    await screen.findByText('尚未创建任何个人 API 令牌。');
    await user.click(screen.getByRole('link', { name: '偏好设置' }));
    expect(screen.queryByText('尚未创建任何个人 API 令牌。')).toBeNull();
    expect(screen.getByRole('button', { name: '保存偏好' })).toBeDisabled();
    await user.selectOptions(screen.getByLabelText('主题'), 'dark');
    await user.click(screen.getByRole('button', { name: '取消' }));
    await user.click(screen.getByRole('button', { name: '放弃修改' }));
    expect(screen.getByLabelText('主题')).toHaveValue('light');
    expect(document.documentElement.dataset.theme).toBe('light');
    await user.selectOptions(screen.getByLabelText('主题'), 'dark');
    await user.selectOptions(screen.getByLabelText('界面语言'), 'en-US');
    await user.click(screen.getByRole('button', { name: '保存偏好' }));
    expect(await screen.findByRole('status')).toHaveTextContent('Preferences updated');
    expect(screen.getByRole('button', { name: 'Save preferences' })).toBeDisabled();
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(document.documentElement.lang).toBe('en-US');
    await user.selectOptions(screen.getByLabelText('Language'), 'zh-CN');
    await user.click(screen.getByTestId('theme-toggle'));
    expect(screen.getByLabelText('Theme')).toHaveValue('light');
    expect(screen.getByLabelText('Language')).toHaveValue('zh-CN');
    expect(document.documentElement.lang).toBe('en-US');
  });
  it('changes password with X-CSRF-Token and redirects to /login with confirmation banner', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();

      if (url === '/api/v1/auth/me') {
        return jsonRes({
          user: {
            id: 'u-stu',
            username: 'bob',
            email: 'bob@example.edu',
            display_name: 'Bob',
            global_role: 'student',
            is_active: true,
          },
          principal_type: 'human_session',
          csrf_token: 'csrf-pw-888',
        });
      }
      if (url === '/api/v1/auth/change-password' && method === 'POST') {
        return jsonRes({ status: 'password_changed' });
      }
      if (url === '/api/v1/auth/config') {
        return jsonRes({ self_registration_enabled: false });
      }
      return jsonRes({}, 404);
    });

    renderProfile('/profile/security');
    await user.type(await screen.findByLabelText('当前密码'), 'OldPass123!');
    await user.type(screen.getByLabelText('新密码'), 'NewStrongPass456!');
    await user.type(screen.getByLabelText('确认新密码'), 'NewStrongPass456!');
    await user.click(screen.getByRole('button', { name: '更新密码' }));
    const confirm = await screen.findByRole('alertdialog');
    expect(confirm).toHaveTextContent('当前及历史登录会话将立即失效');
    await user.click(within(confirm).getByRole('button', { name: '更新密码' }));

    await screen.findByText('密码已更新，所有旧会话已失效，请使用新密码重新登录。');
    const pwCall = fetchSpy.mock.calls.find(
      ([url, init]) => url === '/api/v1/auth/change-password' && init?.method === 'POST',
    );
    expect(pwCall).toBeDefined();
    expect(new Headers(pwCall?.[1]?.headers).get('X-CSRF-Token')).toBe('csrf-pw-888');
  });
});
