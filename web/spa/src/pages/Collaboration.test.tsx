import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, useLocation, type MemoryRouterProps } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { App } from '../App';
import { clearCsrfToken } from '../api/client';

const student = { id: 'ta', username: 'student', display_name: 'TA', global_role: 'student' };
const assessment = { id: 'alpha', title: 'Lab seminar', starts_at: '2026-01-01', ends_at: '2026-12-31' };

function response(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } });
}

function Location() {
  const { pathname, search, hash } = useLocation();
  return <output aria-label="Address">{pathname + search + hash}</output>;
}

function openApp(initialEntries: MemoryRouterProps['initialEntries'], request: (url: URL) => Response | undefined) {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(String(input), 'https://school.test');
    const result = request(url);
    if (result) return result;
    switch (url.pathname) {
      case '/api/v1/auth/me':
      case '/api/v1/auth/login': return response({ user: student });
      case '/api/v1/auth/config': return response({ self_registration_enabled: false });
      case '/api/v1/tokens': return response({ api_tokens: [] });
      default: return response({ error: { code: 'NOT_FOUND', message: 'missing' } }, 404);
    }
  });
  render(<MemoryRouter initialEntries={initialEntries}><App /><Location /></MemoryRouter>);
}

afterEach(() => {
  vi.restoreAllMocks();
  clearCsrfToken();
});

it.each([
  ['/authoring/assessments/alpha', true, true],
  ['/authoring/assessments', false, true],
  ['/review', false, false],
] as const)('refuses unavailable collaboration targets at %s with a safe exit', async (path, manage, review) => {
  openApp([path], url => {
    if (url.pathname === '/api/v1/assessments/collaboration') return response({ manage, review });
    if (url.pathname === '/api/v1/assessments/alpha') return response({ assessment, my_roles: ['grader'], items: [] });
  });
  await screen.findByRole('heading', { name: '页面不可用' });
  expect(screen.queryByText('Lab seminar')).not.toBeInTheDocument();
  const sidebar = within(screen.getByRole('complementary'));
  expect(!!sidebar.queryByRole('link', { name: '人工评阅' })).toBe(review);
  expect(!!sidebar.queryByRole('link', { name: '活动管理' })).toBe(manage);
  await userEvent.click(screen.getByRole('link', { name: '返回首页' }));
  expect(screen.getByLabelText('Address')).toHaveTextContent('/profile');
});
async function signIn() {
  const user = userEvent.setup();
  await user.type(await screen.findByLabelText('用户名或邮箱'), 'student');
  await user.type(screen.getByLabelText('密码'), 'StrongPass123!');
  await user.click(screen.getByRole('button', { name: '登录' }));
}

it.each(['guest', 'expired'])('restores the exact assessment link for a %s session', async mode => {
  let authenticated = mode !== 'guest';
  const path = '/assessments/alpha?itemId=A%2BB&tab=solve#question-2';
  openApp([path], url => {
    if (url.pathname === '/api/v1/auth/me' && !authenticated) return response({ error: { code: 'UNAUTHORIZED' } }, 401);
    if (url.pathname === '/api/v1/auth/login') authenticated = true;
    if (url.pathname === '/api/v1/assessments/collaboration') return response({ manage: false, review: false });
    if (url.pathname === '/api/v1/assessments/alpha') {
      if (mode === 'expired' && authenticated) {
        authenticated = false;
        mode = 'restored';
        return response({ error: { code: 'UNAUTHORIZED' } }, 401);
      }
      return response({ assessment, items: [], my_roles: ['participant'] });
    }
  });
  await signIn();
  await screen.findByRole('heading', { name: 'Lab seminar' });
  expect(screen.getByLabelText('Address')).toHaveTextContent(path);
});
it.each([
  'https://elsewhere.invalid', '//elsewhere.invalid', '/\\elsewhere.invalid', '/%2felsewhere.invalid',
  '/missing/path', '/Login/?next=/review', '/register#step', '/a/../login',
])('does not follow an invalid return link: %s', async from => {
  openApp([{ pathname: '/login', state: { from } }], () => undefined);
  await screen.findByRole('heading', { name: '页面不可用' });
  expect(screen.getByRole('link', { name: '返回首页' })).toHaveAttribute('href', '/');
  expect(screen.getByLabelText('Address')).not.toHaveTextContent('elsewhere');
});
it.each([
  ['beta', 'other', 'm1'],
  ['alpha', 'other', 'm1'],
  ['alpha', 'paper', 'missing'],
])('does not substitute a different paper or member for %s/%s/%s', async (activity, paper, member) => {
  const link = '/review?assessmentId=' + activity + '&submissionId=' + paper + '&memberId=' + member + '#marks';
  openApp([link], url => {
    const submission = { id: paper, user_id: 'author', assessment_id: paper === 'paper' ? 'alpha' : 'beta',
      assessment_item_id: 'item', active_evaluation_id: 'run' };
    switch (url.pathname) {
      case '/api/v1/assessments/collaboration': return response({ manage: false, review: true });
      case '/api/v1/assessments': return response({ assessments: [{ ...assessment, my_roles: ['grader'] }] });
      case '/api/v1/assessments/alpha': return response({ assessment, items: [], my_roles: ['grader'] });
      case '/api/v1/assessments/beta': return response({ assessment: { id: 'beta' }, items: [], my_roles: [] });
      case '/api/v1/submissions': return response({ submissions: [] });
      case '/api/v1/submissions/' + paper: return response({ submission });
      case '/api/v1/evaluations/run': return response({ evaluation: { id: 'run', submission_id: paper,
        member_evaluations: [{ member_id: 'm1', title: 'Private essay', status: 'AwaitingReview' }] } });
      case '/api/v1/evaluations/run/reviews': return response({ reviews: [] });
      case '/api/v1/assessments/alpha/items/item/revision': return response({ revision: {} });
    }
  });
  await screen.findByRole('heading', { name: '页面不可用' });
  expect(screen.queryByText(/Private essay/)).not.toBeInTheDocument();
  expect(screen.getByLabelText('Address')).toHaveTextContent(link);
});
it('drops the open management workspace when the server revokes access between tabs', async () => {
  openApp(['/authoring/assessments/alpha'], url => {
    switch (url.pathname) {
      case '/api/v1/assessments/collaboration': return response({ manage: true, review: true });
      case '/api/v1/assessments/alpha': return response({ assessment, my_roles: ['manager'], items: [] });
      case '/api/v1/problems': return response({ problems: [] });
      case '/api/v1/assessments/alpha/members': return response({ error: { code: 'FORBIDDEN', message: 'revoked' } }, 403);
    }
  });
  await userEvent.click(await screen.findByRole('button', { name: '成员与角色' }));
  await screen.findByRole('heading', { name: '页面不可用' });
  expect(screen.queryByText('Lab seminar')).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: '授予角色' })).not.toBeInTheDocument();
});
it('a student manager can enter only their managed activities without creation or problem authoring', async () => {
  openApp(['/authoring/assessments'], url => {
    if (url.pathname === '/api/v1/assessments/collaboration') return response({ manage: true, review: true });
    if (url.pathname === '/api/v1/assessments') return response({ assessments: url.searchParams.get('view') === 'manage'
      ? [{ ...assessment, my_roles: ['manager'] }] : [{ ...assessment, title: 'Public exam' }] });
  });
  await screen.findByText('Lab seminar');
  const sidebar = within(screen.getByRole('complementary'));
  expect(sidebar.getByRole('link', { name: '活动管理' })).toHaveAttribute('href', '/authoring/assessments');
  expect(sidebar.getByRole('link', { name: '人工评阅' })).toHaveAttribute('href', '/review');
  expect(sidebar.queryByRole('link', { name: '题目编排' })).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: '新建测评活动' })).not.toBeInTheDocument();
  expect(screen.getByRole('link', { name: '进入活动' })).toHaveAttribute('href', '/authoring/assessments/alpha');
});
