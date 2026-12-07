import { render, screen, waitFor } from '@testing-library/react';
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

function renderProfile() {
  render(
    <MemoryRouter initialEntries={['/profile']}>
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
        expires_at: '2027-01-01T00:00:00Z',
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
          expires_at: '2027-06-01T00:00:00Z',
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

    // Existing token rendered
    await screen.findByText('Existing CLI Token');
    expect(screen.getByText('sim_pat_exist1')).toBeInTheDocument();

    // Create a new PAT
    await user.type(screen.getByLabelText('令牌名称'), 'CI Grading Bot');
    await user.click(screen.getByLabelText(/problems:read/));
    await user.click(screen.getByLabelText(/submissions:write/));
    await user.click(screen.getByRole('button', { name: '创建令牌' }));

    // One-time plaintext token is displayed
    await screen.findByText('sim_pat_new999_full_plaintext_secret_once');
    expect(screen.getByText('CI Grading Bot')).toBeInTheDocument();

    // Verify CSRF header on POST /api/v1/tokens
    const postCall = fetchSpy.mock.calls.find(
      ([url, init]) => url === '/api/v1/tokens' && init?.method === 'POST',
    );
    expect(postCall).toBeDefined();
    expect(new Headers(postCall?.[1]?.headers).get('X-CSRF-Token')).toBe('csrf-profile-777');

    // Revoke the existing token via inline confirmation
    const revokeBtns = screen.getAllByRole('button', { name: '吊销' });
    await user.click(revokeBtns[revokeBtns.length - 1]);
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
      if (url === '/api/v1/tokens' && method === 'GET') {
        return jsonRes({ api_tokens: [] });
      }
      if (url === '/api/v1/auth/change-password' && method === 'POST') {
        return jsonRes({ status: 'password_changed' });
      }
      if (url === '/api/v1/auth/config') {
        return jsonRes({ self_registration_enabled: false });
      }
      return jsonRes({}, 404);
    });

    renderProfile();

    await screen.findByText('修改登录密码');
    await user.type(screen.getByLabelText('当前密码'), 'OldPass123!');
    await user.type(screen.getByLabelText('新密码'), 'NewStrongPass456!');
    await user.type(screen.getByLabelText('确认新密码'), 'NewStrongPass456!');
    await user.click(screen.getByRole('button', { name: '更新密码' }));

    await screen.findByText('密码已更新，所有旧会话已失效，请使用新密码重新登录。');
    const pwCall = fetchSpy.mock.calls.find(
      ([url, init]) => url === '/api/v1/auth/change-password' && init?.method === 'POST',
    );
    expect(pwCall).toBeDefined();
    expect(new Headers(pwCall?.[1]?.headers).get('X-CSRF-Token')).toBe('csrf-pw-888');
  });
});
