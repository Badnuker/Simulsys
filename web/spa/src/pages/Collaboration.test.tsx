import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createMemoryRouter, MemoryRouter, RouterProvider, useLocation, type MemoryRouterProps } from 'react-router-dom';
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

function openApp(initialEntries: MemoryRouterProps['initialEntries'], request: (url: URL, init?: RequestInit) => Response | undefined, editor = false) {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(String(input), 'https://school.test');
    const result = request(url, init);
    if (result) return result;
    switch (url.pathname) {
      case '/api/v1/auth/me':
      case '/api/v1/auth/login': return response({ user: student });
      case '/api/v1/auth/config': return response({ self_registration_enabled: false });
      case '/api/v1/tokens': return response({ api_tokens: [] });
      case '/api/v1/home/management':
      case '/api/v1/home/teaching': return response({ assessments: [] });
      case '/api/v1/home/maintenance': return response({ problems: [] });
      default: return response({ error: { code: 'NOT_FOUND', message: 'missing' } }, 404);
    }
  });
  if (editor) {
    // Dirty sheets use the data router's navigation blocker.
    const router = createMemoryRouter([{ path: '*', element: <App /> }], { initialEntries });
    render(<RouterProvider router={router} />);
  } else render(<MemoryRouter initialEntries={initialEntries}><App /><Location /></MemoryRouter>);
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
  expect(screen.getByLabelText('Address').textContent).toBe('/');
  expect(screen.getByRole('heading', { name: '工作台' })).toBeVisible();
});
it('keeps timed attempts first and leaves real tasks usable when a section needs retry', async () => {
  let offline = true;
  openApp(['/'], url => {
    switch (url.pathname) {
      case '/api/v1/home/assessments': return response({
        assessments: [
          { ...assessment, started: true, duration_seconds: 600, deadline: '2030-05-08T15:30:00Z' },
          { id: 'homework', title: 'Weekly set', started: false, deadline: '2030-05-08T15:00:00Z' },
        ]
      });
      case '/api/v1/home/practice': return response({ problems: [{ id: 'wave', title: 'Waves', slug: 'P2012' }] });
      case '/api/v1/home/feedback': return offline ? response({}, 503) : response({
        feedback: [{
          title: 'Signals', id: 'attempt', problem_id: 'signal', created_at: '2026-01-01T15:00:00Z',
          effective_verdict: 'SelfCheck', scored_portion: { earned: 0, maximum: 7, self_check: 3 },
        }]
      });
      case '/api/v1/assessments/alpha': return response({ assessment, items: [], my_roles: ['participant'] });
    }
  });
  const main = within(await screen.findByRole('main'));
  const exam = await main.findByRole('link', { name: 'Lab seminar' });
  expect(within(screen.getByRole('complementary')).getAllByRole('link')[0]).toHaveAccessibleName('工作台');
  expect(main.getAllByRole('row').slice(0, 2).map(row => within(row).getByRole('link').textContent))
    .toEqual(['Lab seminar', 'Weekly set']);
  expect(main.getByRole('link', { name: 'Waves' })).toHaveAttribute('href', '/problems/wave');
  offline = false;
  await userEvent.click(within(main.getByRole('alert')).getByRole('button', { name: '重试' }));
  const result = await main.findByRole('link', { name: 'Signals' });
  expect(result).toHaveAttribute('href', '/problems/signal?tab=report&submissionId=attempt');
  expect(main.getByText('0 / 7', { exact: false })).toBeVisible();
  await userEvent.click(exam);
  expect(await main.findByRole('heading', { name: 'Lab seminar' })).toBeVisible();
  const crumbs = within(screen.getByRole('navigation', { name: '面包屑' }));
  expect(crumbs.getByRole('link', { name: '测评活动' })).toHaveAttribute('href', '/assessments');
  expect(crumbs.getByText('Lab seminar')).toBeVisible();
});

it('keeps student work ahead of grading and management, recovering the teaching queue independently', async () => {
  let offline = true;
  openApp(['/'], url => {
    switch (url.pathname) {
      case '/api/v1/home/assessments': return response({
        assessments: [
          { ...assessment, started: true, duration_seconds: 600, deadline: '2030-05-08T15:30:00Z' },
        ]
      });
      case '/api/v1/home/practice': return response({ problems: [] });
      case '/api/v1/home/feedback': return response({ feedback: [] });
      case '/api/v1/assessments/collaboration': return response({ manage: true, review: true });
      case '/api/v1/home/management': return response({
        assessments: [
          { id: 'design', title: 'Course design', recent_at: '2026-05-02T09:00:00Z' },
        ]
      });
      case '/api/v1/home/teaching': return offline ? response({}, 503) : response({
        assessments: [
          { id: 'lab', title: 'Lab reports', manage: false, pending: 3 },
          { id: 'design', title: 'Course design', manage: true, pending: 0 },
        ]
      });
    }
  });
  const main = within(await screen.findByRole('main'));
  const exam = await main.findByRole('link', { name: 'Lab seminar' });
  const teaching = within(await main.findByRole('region', { name: '待评阅列表' }));
  const management = within(await main.findByRole('region', { name: '最近管理的活动' }));
  const design = await management.findByRole('link', { name: 'Course design' });
  expect(design).toHaveAttribute('href', '/authoring/assessments/design');
  expect(management.getAllByRole('link')).toEqual([design]);
  offline = false;
  await userEvent.click(await teaching.findByRole('button', { name: '重试' }));
  const lab = await teaching.findByRole('link', { name: 'Lab reports' });
  expect(lab).toHaveAttribute('href', '/review?assessmentId=lab');
  expect(teaching.getByText('3 份待评阅')).toBeVisible();
  expect(teaching.queryByText('Course design')).not.toBeInTheDocument();
  expect(teaching.getAllByRole('link')).toEqual([lab]);
  expect(management.queryByText('Lab reports')).not.toBeInTheDocument();
  expect(main.queryByText('0 份待评阅')).not.toBeInTheDocument();
  expect(main.queryByRole('button', { name: '新建测评活动' })).not.toBeInTheDocument();
  expect(main.getAllByRole('row')[0]).toContainElement(exam);
  expect(main.queryByRole('link', { name: '管理题目' })).not.toBeInTheDocument();
  expect(main.queryByRole('link', { name: '全局评阅' })).not.toBeInTheDocument();
});

it('recovers management independently of reviews and rechecks access when opening an activity', async () => {
  let offline = true;
  openApp(['/'], url => {
    switch (url.pathname) {
      case '/api/v1/home/assessments': return response({ assessments: [] });
      case '/api/v1/home/practice': return response({ problems: [] });
      case '/api/v1/home/feedback': return response({ feedback: [] });
      case '/api/v1/assessments/collaboration': return response({ manage: true, review: true });
      case '/api/v1/home/management': return offline ? response({}, 503) : response({
        assessments: [
          { ...assessment, recent_at: '2026-05-02T09:00:00Z' },
        ]
      });
      case '/api/v1/assessments/alpha': return response({ assessment, my_roles: ['grader'], items: [] });
    }
  });
  const main = within(await screen.findByRole('main'));
  const management = within(await main.findByRole('region', { name: '最近管理的活动' }));
  offline = false;
  await userEvent.click(await management.findByRole('button', { name: '重试' }));
  await management.findByRole('link', { name: assessment.title });
  expect(main.queryByRole('region', { name: '待评阅列表' })).not.toBeInTheDocument();
  await userEvent.click(management.getByRole('row'));
  expect(screen.getByLabelText('Address')).toHaveTextContent('/authoring/assessments/alpha');
  expect(await screen.findByRole('heading', { name: '页面不可用' })).toBeVisible();
  expect(screen.queryByText(assessment.title)).not.toBeInTheDocument();
});

it('lets a student maintain a shared group but not create problems, and rechecks a stale dashboard link', async () => {
  let revoked = false;
  const shared = { id: 'proofs', title: 'Proof set', slug: 'G2000', updated_at: '2026-02-05T08:00:00Z' };
  openApp(['/'], url => {
    switch (url.pathname) {
      case '/api/v1/home/assessments': return response({ assessments: [] });
      case '/api/v1/home/practice': return response({ problems: [] });
      case '/api/v1/home/feedback': return response({ feedback: [] });
      case '/api/v1/home/maintenance': return response({ problems: [shared] });
      case '/api/v1/problems/proofs': return response({
        problem: revoked ? shared : {
          ...shared, draft_version: 1, visibility_scope: 'library', is_maintainer: true, problem_kind: 'group',
        }
      });
      case '/api/v1/problems/proofs/revisions': return response({ revisions: [] });
      case '/api/v1/plugins': return response({ plugins: [] });
    }
  });
  const main = within(await screen.findByRole('main'));
  await userEvent.click(await main.findByRole('link', { name: 'Proof set' }));
  expect(await main.findByRole('button', { name: '保存题组' })).toBeVisible();
  expect(main.queryByRole('button', { name: /新建/ })).not.toBeInTheDocument();
  expect(document.querySelector('a[href="/authoring/problems"]')).toBeNull();
  await userEvent.click(main.getByRole('link', { name: /工作台/ }));
  const stale = await main.findByRole('link', { name: 'Proof set' });
  revoked = true;
  await userEvent.click(stale);
  expect(await main.findByRole('heading', { name: '页面不可用' })).toBeVisible();
  expect(main.queryByRole('button', { name: '保存题组' })).not.toBeInTheDocument();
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
      return response({
        assessment, my_roles: ['participant'], items: [
          { id: 'first', assessment_id: 'alpha', ordinal: 1, max_points: 10, problem_id: 'p', problem_revision_id: 'r1' },
          { id: 'A+B', assessment_id: 'alpha', ordinal: 2, max_points: 20, problem_id: 'p', problem_revision_id: 'r2' },
        ]
      });
    }
    if (url.pathname === '/api/v1/assessments/alpha/items/A%2BB/revision') return response({
      revision: {
        id: 'r2', problem_id: 'p', title: 'Second paper', statement_md: 'Second question', plugin_id: '', plugin_version: '',
      }
    });
    if (url.pathname === '/api/v1/submissions') return response({ submissions: [] });
  });
  await signIn();
  await screen.findByRole('heading', { name: 'Lab seminar' });
  expect(screen.getByLabelText('Address')).toHaveTextContent(path);
  expect(await screen.findByRole('heading', { name: 'Second paper' })).toBeVisible();
  expect(screen.getByRole('button', { name: /^#2 / })).toHaveAttribute('aria-current', 'step');
});

it('only previews a restricted assessment when a former participant still grades it', async () => {
  openApp(['/assessments/alpha'], url => {
    if (url.pathname === '/api/v1/assessments/alpha') return response({
      assessment: { ...assessment, access_mode: 'roster_only', duration_seconds: 600 },
      my_roles: ['grader'],
      my_attempt: { id: 'old', assessment_id: 'alpha', user_id: student.id, effective_deadline: '2099-01-01T12:00:00Z' },
      items: [{ id: 'q', assessment_id: 'alpha', problem_id: 'p', problem_revision_id: 'r', ordinal: 1, max_points: 10 }],
    });
    if (url.pathname === '/api/v1/assessments/alpha/items/q/revision') return response({
      revision: {
        id: 'r', problem_id: 'p', title: 'Question', statement_md: 'Read only',
        plugin_id: 'builtin.objective', plugin_version: '1.0.0', public_problem_config: { kind: 'true_false' },
      }
    });
    if (url.pathname === '/api/v1/submissions') return response({ submissions: [] });
  });
  expect(await screen.findByRole('heading', { name: 'Question' })).toBeVisible();
  expect(screen.getByText('仅参加本场的考生可提交')).toBeVisible();
  expect(screen.queryByTestId('assessment-submit-btn')).toBeNull();
  expect(screen.queryByTestId('start-attempt-btn')).toBeNull();
  expect(screen.getByRole('button', { name: '快速查找' })).toBeVisible();
});

it.each(['start', 'submit'])('rechecks participation after rejected %s and keeps a grader in preview', async action => {
  let revoked = false;
  openApp(['/assessments/alpha'], (url, init) => {
    if (url.pathname === '/api/v1/assessments/alpha') return response({
      assessment: { ...assessment, access_mode: 'roster_only' },
      my_roles: revoked ? ['grader'] : ['grader', 'participant'],
      my_attempt: action === 'start' ? null : { id: 'att', assessment_id: 'alpha', user_id: student.id, effective_deadline: '2099-01-01T12:00:00Z' },
      items: [1, 2].map(i => ({ id: `q${i}`, assessment_id: 'alpha', problem_id: `p${i}`, problem_revision_id: `r${i}`, ordinal: i, max_points: 10 })),
    });
    if (url.pathname.endsWith('/q1/revision')) return response({
      revision: {
        id: 'r1', problem_id: 'p1', title: 'Question', statement_md: 'True?',
        plugin_id: 'builtin.objective', plugin_version: '1.0.0', public_problem_config: { kind: 'true_false' },
      }
    });
    if (url.pathname.endsWith('/q2/revision')) return response({ error: { message: 'Offline question' } }, 503);
    if (url.pathname.startsWith('/api/v1/plugins/')) return response({
      plugin_id: 'builtin.objective', requested_version: '1.0.0', resolved_version: '1.0.0',
      ui_schema: { answer_input: { widget: 'form', layout: 'objective_item', workspace_layout: 'inline_sheet' } },
    });
    if (url.pathname === '/api/v1/submissions') return response({ submissions: [] });
    if (url.pathname.endsWith(action === 'start' ? '/attempts' : '/q1/submissions') && init?.method === 'POST') {
      revoked = true;
      return response({ error: { code: 'FORBIDDEN', message: 'Not admitted' } }, 403);
    }
  });
  const user = userEvent.setup();
  await user.click(await screen.findByTestId('objective-tf-true'));
  await user.click(screen.getByRole('button', { name: '下一题' }));
  await screen.findByText(/Offline question/);
  await user.click(screen.getByTestId(action === 'start' ? 'start-attempt-btn' : 'assessment-submit-btn'));
  expect(await screen.findByText('仅参加本场的考生可提交')).toBeVisible();
  expect(screen.queryByTestId('assessment-submit-btn')).toBeNull();
});

it.each([{ text: 'Historical essay' }, { source_code: 'print(42)' }])('replays the submitted answer from an assessment link: %o', async content => {
  openApp(['/assessments/alpha?itemId=q&tab=report&submissionId=paper&evaluationId=run'], url => {
    switch (url.pathname) {
      case '/api/v1/assessments/alpha': return response({
        assessment, my_roles: ['participant'], items: [
          { id: 'q', assessment_id: 'alpha', ordinal: 1, max_points: 10, problem_id: 'p', problem_revision_id: 'r' },
        ]
      });
      case '/api/v1/assessments/alpha/items/q/revision': return response({
        revision: {
          id: 'r', problem_id: 'p', title: 'Optics', statement_md: 'First question', plugin_id: '', plugin_version: '',
        }
      });
      case '/api/v1/submissions': return response({ submissions: [] });
      case '/api/v1/submissions/paper': return response({
        submission: {
          id: 'paper', user_id: student.id, problem_id: 'p', problem_revision_id: 'r', assessment_id: 'alpha',
          assessment_item_id: 'q', active_evaluation_id: 'run', answer_payload: { content },
        }
      });
      case '/api/v1/evaluations/run': return response({ evaluation: { id: 'run', submission_id: 'paper', status: 'Completed' } });
    }
  });
  expect(await screen.findByRole('region', { name: '我的作答' })).toHaveTextContent(Object.values(content)[0]);
});

it('does not substitute the first assessment item for an unavailable deep link', async () => {
  openApp(['/assessments/alpha?itemId=absent'], url => {
    if (url.pathname === '/api/v1/assessments/alpha') return response({
      assessment, items: [
        { id: 'first', assessment_id: 'alpha', ordinal: 1, max_points: 10, problem_id: 'p', problem_revision_id: 'r1' },
      ]
    });
  });
  expect(await screen.findByRole('heading', { name: '页面不可用' })).toBeVisible();
  expect(screen.queryByRole('button', { name: /^#1 / })).not.toBeInTheDocument();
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
    const submission = {
      id: paper, user_id: 'author', assessment_id: paper === 'paper' ? 'alpha' : 'beta',
      assessment_item_id: 'item', active_evaluation_id: 'run'
    };
    switch (url.pathname) {
      case '/api/v1/assessments/collaboration': return response({ manage: false, review: true });
      case '/api/v1/assessments': return response({ assessments: [{ ...assessment, my_roles: ['grader'] }] });
      case '/api/v1/assessments/alpha': return response({ assessment, items: [], my_roles: ['grader'] });
      case '/api/v1/assessments/beta': return response({ assessment: { id: 'beta' }, items: [], my_roles: [] });
      case '/api/v1/submissions': return response({ submissions: [] });
      case '/api/v1/submissions/' + paper: return response({ submission });
      case '/api/v1/evaluations/run': return response({
        evaluation: {
          id: 'run', submission_id: paper,
          member_evaluations: [{ member_id: 'm1', title: 'Private essay', status: 'AwaitingReview' }]
        }
      });
      case '/api/v1/evaluations/run/reviews': return response({ reviews: [] });
      case '/api/v1/assessments/alpha/items/item/revision': return response({ revision: {} });
    }
  });
  await screen.findByRole('heading', { name: '页面不可用' });
  expect(screen.queryByText(/Private essay/)).not.toBeInTheDocument();
  expect(screen.getByLabelText('Address')).toHaveTextContent(link);
  await userEvent.click(within(screen.getByRole('complementary')).getByRole('link', { name: '人工评阅' }));
  expect(await screen.findByRole('heading', { name: '人工评阅工作台' })).toBeVisible();
  await waitFor(() => expect(screen.getByRole('combobox', { name: '选择测评活动' })).toHaveDisplayValue('Lab seminar'));
});
it('a student manager stages item changes, can cancel discard and retry the exact edit without starting an attempt', async () => {
  const changes: unknown[] = [];
  const item = {
    id: 'q', assessment_id: 'alpha', problem_id: 'p', problem_revision_id: 'r', ordinal: 1, max_points: 20,
    policy_overrides: { shuffle_items: true, cooldown_seconds: 30 }
  };
  openApp(['/authoring/assessments/alpha'], (url, init) => {
    switch (url.pathname) {
      case '/api/v1/assessments/collaboration': return response({ manage: true, review: true });
      case '/api/v1/assessments/alpha': return response({ assessment, my_roles: ['manager'], items: [item] });
      case '/api/v1/problems': return response({ problems: [{ id: 'p', latest_revision_id: 'r', title: 'Optics' }] });
      case '/api/v1/assessments/alpha/items/q': {
        const body = JSON.parse(String(init?.body));
        changes.push(body);
        return changes.length === 1 ? response({ error: { message: 'Offline' } }, 500) : response({ item: { ...item, ...body } });
      }
    }
  }, true);
  const user = userEvent.setup();
  const open = await screen.findByRole('button', { name: 'Optics' });
  expect(screen.queryByTestId('start-attempt-btn')).not.toBeInTheDocument();
  await user.click(screen.getByRole('cell', { name: '20' }));
  const select = screen.getByRole('combobox', { name: '打乱题组成员顺序' });
  await user.selectOptions(select, 'inherit');
  await user.keyboard('{Escape}');
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: '取消' }));
  expect(select).toHaveValue('inherit');
  expect(changes).toEqual([]);
  await user.keyboard('{Control>}s{/Control}');
  expect(await screen.findByRole('alert')).toHaveTextContent('Offline');
  await user.click(screen.getByRole('button', { name: '保存题项' }));
  expect(changes).toEqual([{ policy_overrides: { cooldown_seconds: 30 } }, { policy_overrides: { cooldown_seconds: 30 } }]);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  await waitFor(() => expect(open).toHaveFocus());
});

it('links the authorized item report, but never opens the report of a different item', async () => {
  const sub = {
    id: 'paper', user_id: student.id, problem_id: 'p', problem_revision_id: 'r', assessment_id: 'alpha',
    assessment_item_id: 'q', active_evaluation_id: 'run', effective_status: 'Completed'
  };
  openApp(['/assessments/alpha'], url => {
    switch (url.pathname) {
      case '/api/v1/assessments/alpha': return response({
        assessment, my_roles: ['participant'], items: [
          { id: 'q', assessment_id: 'alpha', ordinal: 1, max_points: 10, problem_id: 'p', problem_revision_id: 'r' },
        ]
      });
      case '/api/v1/assessments/alpha/items/q/revision': return response({
        revision: {
          id: 'r', problem_id: 'p', title: 'Optics', statement_md: 'First question', plugin_id: '', plugin_version: '',
        }
      });
      case '/api/v1/submissions': return response({ submissions: [sub, { ...sub, id: 'hidden', active_evaluation_id: null }] });
      case '/api/v1/submissions/paper': return response({ submission: { ...sub, assessment_item_id: 'other' } });
      case '/api/v1/evaluations/run': return response({
        evaluation: {
          id: 'run', submission_id: 'paper',
          status: 'Completed', verdict: 'Accepted', report: { summary: 'Private result' }
        }
      });
    }
  });
  const user = userEvent.setup();
  await user.click(await screen.findByTestId('subtab-submissions'));
  const history = within(await screen.findByTestId('subpage-submissions'));
  const report = await history.findByRole('link', { name: /查看报告/ });
  expect(report).toHaveTextContent('paper');
  expect(history.getByText('hidden').closest('a')).toBeNull();
  await user.click(report);
  expect(await screen.findByText(/未找到该评测报告/)).toBeVisible();
  expect(screen.queryByText('Private result')).not.toBeInTheDocument();
});

it('refreshes paged submissions with a fresh cursor after rejudging a later row', async () => {
  let rejudged = false;
  openApp(['/authoring/assessments/alpha'], url => {
    const row = { user_id: 'author', assessment_item_id: 'q', active_evaluation_id: 'run', effective_status: 'Completed' };
    switch (url.pathname) {
      case '/api/v1/assessments/collaboration': return response({ manage: true, review: true });
      case '/api/v1/assessments/alpha': return response({ assessment, my_roles: ['manager'], items: [] });
      case '/api/v1/problems': return response({ problems: [] });
      case '/api/v1/assessments/alpha/gradebook': return response({ scores: [] });
      case '/api/v1/assessments/alpha/submissions': {
        const after = url.searchParams.get('after');
        if (!after) return response({ submissions: [{ ...row, id: 'first' }], next_cursor: rejudged ? 'new' : 'old' });
        return response({ submissions: [{ ...row, id: 'later', rejudge_in_progress: after === 'new' }] });
      }
      case '/api/v1/submissions/later/rejudge':
        rejudged = true;
        return response({ evaluation: { id: 'new-run' } });
    }
  }, true);
  const user = userEvent.setup();
  await user.click(await screen.findByRole('button', { name: '成绩册与重测' }));
  const more = () => screen.findByRole('button', { name: '加载更多' });
  await user.click(await more());
  await user.click(within(await screen.findByRole('row', { name: /later/ })).getByRole('button', { name: '单条重测' }));
  await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: '单条重测' }));
  await user.click(await more());
  expect(await screen.findByRole('row', { name: /later/ })).toHaveTextContent('重测中');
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
it('announces another successful creation after the same title notification expires', async () => {
  let created = 0;
  openApp(['/authoring/assessments'], (url, init) => {
    if (url.pathname === '/api/v1/auth/me') return response({ user: { ...student, global_role: 'instructor' } });
    if (url.pathname === '/api/v1/assessments/collaboration') return response({ manage: true, review: true });
    if (url.pathname === '/api/v1/assessments') return init?.method === 'POST'
      ? response({ assessment: { ...assessment, id: String(++created) } }) : response({ assessments: [] });
  }, true);
  const user = userEvent.setup();
  const create = await screen.findByRole('button', { name: '新建测评活动' });
  vi.useFakeTimers({ shouldAdvanceTime: true });
  try {
    for (let i = 0; i < 2; i++) {
      await user.click(create);
      const dialog = within(await screen.findByRole('dialog'));
      await user.type(dialog.getByLabelText('活动标题'), assessment.title);
      await user.click(dialog.getByRole('button', { name: '新建测评活动' }));
      expect(await screen.findByText('已创建「Lab seminar」')).toBeVisible();
      await act(() => { vi.advanceTimersByTime(5100); });
      expect(screen.queryByText('已创建「Lab seminar」')).toBeNull();
    }
  } finally { vi.useRealTimers(); }
});

it('protects a new assessment on Escape and keeps its policy editable after a failed create', async () => {
  const requests: unknown[] = [];
  openApp(['/authoring/assessments'], (url, init) => {
    if (url.pathname === '/api/v1/auth/me') return response({ user: { ...student, global_role: 'instructor' } });
    if (url.pathname === '/api/v1/assessments/collaboration') return response({ manage: true, review: true });
    if (url.pathname === '/api/v1/assessments') {
      if (init?.method === 'POST') {
        requests.push(JSON.parse(String(init.body)));
        return requests.length === 1 ? response({ error: { message: 'Offline' } }, 500) : response({ assessment });
      }
      return response({ assessments: [] });
    }
  }, true);
  const user = userEvent.setup();
  await user.click(await screen.findByRole('button', { name: '新建测评活动' }));
  const sheet = within(await screen.findByRole('dialog'));
  await user.type(sheet.getByLabelText('活动标题'), assessment.title);
  await user.click(sheet.getByLabelText('打乱选择题选项顺序'));
  await user.keyboard('{Escape}');
  await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: '取消' }));
  const create = sheet.getByRole('button', { name: '新建测评活动' });
  await user.click(create);
  expect(await sheet.findByRole('alert')).toHaveTextContent('Offline');
  expect(sheet.getByLabelText('活动标题')).toHaveValue(assessment.title);
  await user.click(create);
  expect(await screen.findByRole('link', { name: assessment.title })).toHaveAttribute('href', '/authoring/assessments/alpha');
  expect(requests[1]).toMatchObject({ title: assessment.title, shuffle_options: true });
});
it('keeps joining, participation and grading separate for an invited student grader', async () => {
  const writes: string[] = [];
  openApp(['/assessments'], (url, init) => {
    if (init?.method === 'POST') writes.push(url.pathname);
    if (url.pathname === '/api/v1/assessments/collaboration') return response({ manage: false, review: true });
    if (url.pathname === '/api/v1/assessments') return response({
      assessments: [
        { ...assessment, ends_at: '2099-12-31', access_mode: 'invite_code', my_roles: ['grader'] },
      ]
    });
    if (url.pathname === '/api/v1/assessments/alpha/join') return response({ joined: true });
  });
  const user = userEvent.setup();
  const code = await screen.findByRole('textbox', { name: '邀请码' });
  await user.type(code, 'OPTICS');
  await user.click(screen.getByRole('button', { name: '加入活动' }));
  expect(screen.getByLabelText('Address')).toHaveTextContent(/^\/assessments$/);
  expect(await screen.findByText('参与者')).toBeVisible();
  expect(screen.getByRole('link', { name: '进入人工评阅工作台' })).toHaveAttribute('href', '/review?assessmentId=alpha');
  expect(writes).toEqual(['/api/v1/assessments/alpha/join']);
});
it('a student manager can enter only their managed activities without creation or problem authoring', async () => {
  openApp(['/authoring/assessments'], url => {
    if (url.pathname === '/api/v1/assessments/collaboration') return response({ manage: true, review: true });
    if (url.pathname === '/api/v1/assessments') return response({
      assessments: url.searchParams.get('view') === 'manage'
        ? [{ ...assessment, my_roles: ['manager'] }] : [{ ...assessment, title: 'Public exam' }]
    });
  });
  await screen.findByText('Lab seminar');
  const sidebar = within(screen.getByRole('complementary'));
  expect(sidebar.getByRole('link', { name: '活动管理' })).toHaveAttribute('href', '/authoring/assessments');
  expect(sidebar.getByRole('link', { name: '人工评阅' })).toHaveAttribute('href', '/review');
  expect(sidebar.queryByRole('link', { name: '题目编排' })).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: '新建测评活动' })).not.toBeInTheDocument();
  expect(screen.getByRole('link', { name: 'Lab seminar' })).toHaveAttribute('href', '/authoring/assessments/alpha');
  await userEvent.click(screen.getByText('不限时'));
  expect(screen.getByLabelText('Address')).toHaveTextContent('/authoring/assessments/alpha');
});
