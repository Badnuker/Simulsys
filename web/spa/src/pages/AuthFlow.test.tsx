import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../api/client';
import { AppRoutes } from '../App';
import { AuthProvider } from '../contexts/AuthContext';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderApp(initialEntries: string[]) {
  render(
    <MemoryRouter initialEntries={initialEntries}>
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

describe('Auth flows (Login & Controlled Self-Registration)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    clearCsrfToken();
  });

  it('hides self-registration link on /login when self_registration_enabled is false', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') {
        return jsonRes({ error: { code: 'UNAUTHORIZED', message: 'auth required' } }, 401);
      }
      if (url === '/api/v1/auth/config') {
        return jsonRes({ self_registration_enabled: false });
      }
      return jsonRes({}, 404);
    });

    renderApp(['/login']);

    await screen.findByRole('heading', { name: '登录账号' });
    await waitFor(() => {
      expect(screen.queryByRole('link', { name: '前往自注册' })).not.toBeInTheDocument();
    });
  });

  it('registers a student and opens actionable empty states on first login', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') {
        return jsonRes({ error: { code: 'UNAUTHORIZED', message: 'auth required' } }, 401);
      }
      if (url === '/api/v1/auth/config') {
        return jsonRes({ self_registration_enabled: true });
      }
      if (url === '/api/v1/auth/login') return jsonRes({ user: { id: 'u-new', username: 'alice', global_role: 'student' } });
      if (url === '/api/v1/home/assessments') return jsonRes({ assessments: [] });
      if (url === '/api/v1/assessments/collaboration') return jsonRes({ manage: false, review: false });
      if (url === '/api/v1/home/practice' || url === '/api/v1/home/maintenance') return jsonRes({ problems: [] });
      if (url === '/api/v1/home/teaching' || url === '/api/v1/home/management') return jsonRes({ assessments: [] });
      if (url === '/api/v1/home/feedback') return jsonRes({ feedback: [] });
      if (url === '/api/v1/auth/register') {
        return jsonRes(
          {
            user: {
              id: 'u-new',
              username: 'alice',
              email: 'alice@example.edu',
              display_name: 'Alice',
              global_role: 'student',
              is_active: true,
            },
          },
          201,
        );
      }
      return jsonRes({}, 404);
    });

    renderApp(['/login']);

    const registerLink = await screen.findByRole('link', { name: '前往自注册' });
    await user.click(registerLink);

    await screen.findByRole('heading', { name: '注册考生账号' });
    await user.type(screen.getByLabelText('用户名'), 'alice');
    await user.type(screen.getByLabelText('邮箱'), 'alice@example.edu');
    await user.type(screen.getByLabelText('显示名称'), 'Alice');
    await user.type(screen.getByLabelText('密码'), 'StrongPass123!');
    await user.type(screen.getByLabelText('确认密码'), 'StrongPass123!');
    await user.click(screen.getByRole('button', { name: '创建账号' }));

    await screen.findByText('账号创建成功，请使用刚注册的凭据登录。');
    expect(fetchSpy).toHaveBeenCalledWith(
      '/api/v1/auth/register',
      expect.objectContaining({ method: 'POST', credentials: 'include' }),
    );
    await user.type(screen.getByLabelText('密码'), 'StrongPass123!');
    await user.click(screen.getByRole('button', { name: '登录' }));
    await screen.findByRole('heading', { name: '工作台' });
    expect(await screen.findByText('暂无待办测评')).toBeVisible();
    expect(screen.getByRole('link', { name: '浏览题库' })).toHaveAttribute('href', '/problems');
    expect(screen.queryByRole('link', { name: '管理题目' })).not.toBeInTheDocument();
  });

  it('offers recovery rather than claiming registration is disabled on a configuration failure', async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(jsonRes({}, 401))
      .mockRejectedValueOnce(new TypeError('offline'))
      .mockResolvedValueOnce(jsonRes({ self_registration_enabled: true }));
    renderApp(['/register']);
    expect(await screen.findByRole('alert')).toHaveTextContent('网络连接异常');
    expect(screen.queryByText('当前未开放自注册')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '重试' }));
    expect(await screen.findByLabelText('用户名')).toBeVisible();
  });
  it('blocks /register form when self_registration_enabled is false', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') {
        return jsonRes({ error: { code: 'UNAUTHORIZED', message: 'auth required' } }, 401);
      }
      if (url === '/api/v1/auth/config') {
        return jsonRes({ self_registration_enabled: false });
      }
      return jsonRes({}, 404);
    });

    renderApp(['/register']);

    await screen.findByText('当前未开放自注册');
    expect(screen.queryByRole('button', { name: '创建账号' })).not.toBeInTheDocument();
  });

  it('opens the dashboard after normal login with staff actions instead of student assignments', async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') {
        return jsonRes({ error: { code: 'UNAUTHORIZED', message: 'auth required' } }, 401);
      }
      if (url === '/api/v1/auth/config') {
        return jsonRes({ self_registration_enabled: false });
      }
      if (url === '/api/v1/auth/login') {
        return jsonRes({
          user: {
            id: 'u-admin',
            username: 'admin',
            email: 'admin@simulsys.local',
            display_name: 'Admin User',
            global_role: 'admin',
            is_active: true,
          },
          csrf_token: 'csrf-from-login',
          expires_at: '2026-12-14T00:00:00Z',
        });
      }
      if (url === '/api/v1/home/practice' || url === '/api/v1/home/maintenance') return jsonRes({ problems: [] });
      if (url === '/api/v1/home/teaching' || url === '/api/v1/home/management') return jsonRes({ assessments: [] });
      if (url === '/api/v1/home/feedback') return jsonRes({ feedback: [] });
      return jsonRes({}, 404);
    });

    renderApp(['/login']);

    await screen.findByRole('heading', { name: '登录账号' });
    await user.type(screen.getByLabelText('用户名或邮箱'), 'admin');
    await user.type(screen.getByLabelText('密码'), 'AdminPass123!');
    await user.click(screen.getByRole('button', { name: '登录' }));

    await screen.findByRole('heading', { name: '工作台' });
    expect(screen.getByRole('link', { name: '管理题目' })).toHaveAttribute('href', '/authoring/problems');
    expect(screen.queryByRole('heading', { name: '待办测评' })).not.toBeInTheDocument();
    expect(await screen.findByText('暂无待评阅的提交')).toBeVisible();
    expect(screen.getByRole('link', { name: '全局评阅' })).toHaveAttribute('href', '/review');
  });
});
