import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { deferredResponse } from '../../test/deferred-response';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../../api/client';
import { AuthProvider } from '../../contexts/AuthContext';
import { CountdownProvider } from '../../contexts/CountdownContext';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import { AppShell } from './AppShell';

function Workspace() {
  const location = useLocation();
  return <AppShell>
    <div>{location.pathname}</div>
    <input aria-label="Title" />
    <textarea aria-label="Answer" />
    <div contentEditable role="textbox" aria-label="Editor" />
    <div className="cm-editor"><button>Code</button></div>
  </AppShell>;
}

function mount(search?: (path: string) => Promise<Response> | undefined) {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async path => {
    if (path === '/api/v1/auth/me') return Response.json({
      user: { id: 'learner', username: 'learner', global_role: 'student', is_active: true },
      principal_type: 'human_session', csrf_token: 'shell-csrf',
    });
    return search?.(String(path)) ?? Response.json({ user_id: 'learner', collaboration: { review: true, manage: false }, results: [] });
  });
  return render(<MemoryRouter initialEntries={['/profile']}><ThemeProvider><LocaleProvider>
    <AuthProvider><CountdownProvider><Workspace /></CountdownProvider></AuthProvider>
  </LocaleProvider></ThemeProvider></MemoryRouter>);
}

afterEach(() => {
  vi.restoreAllMocks();
  clearCsrfToken();
});

it('keeps the query on a session change, withholds other accounts’ results and supports retry', async () => {
  const user = userEvent.setup();
  let changed = true;
  mount(path => {
    if (!path.endsWith('?q=seminar')) return;
    return Promise.resolve(Response.json(changed ? {
      user_id: 'someone-else', results: [{ kind: 'assessment', id: 'private', title: 'Private seminar' }],
    } : {
      user_id: 'learner', results: [{ kind: 'assessment', id: 'public', title: 'Public seminar' }],
    }));
  });
  await user.click(await screen.findByRole('button', { name: '快速查找' }));
  const field = screen.getByRole('combobox');
  await user.type(field, 'seminar');
  const error = await screen.findByRole('alert');
  expect(screen.queryByText('Private seminar')).toBeNull();
  changed = false;
  await user.click(within(error).getByRole('button', { name: '重试' }));
  expect(await screen.findByRole('option', { name: /Public seminar/ })).toBeVisible();
  expect(field).toHaveValue('seminar');
  expect(field).toHaveFocus();
});
it('opens the account section requested by keyboard rather than the profile overview', async () => {
  const user = userEvent.setup();
  mount();
  await user.click(await screen.findByRole('button', { name: '快速查找' }));
  await user.type(screen.getByRole('combobox'), '偏好设置{Enter}');
  expect(await screen.findByText('/profile/preferences')).toBeVisible();
});
it('keeps the current results through late responses and navigates the chosen resource', async () => {
  const user = userEvent.setup();
  const old = deferredResponse();
  const next = deferredResponse();
  let started = false;
  mount(path => {
    if (path.endsWith('?q=P3')) { started = true; return old.response; }
    if (path.endsWith('?q=P31')) return next.response;
  });
  await user.click(await screen.findByRole('button', { name: '快速查找' }));
  const field = screen.getByRole('combobox');
  await user.type(field, 'P3');
  await waitFor(() => expect(started).toBe(true));
  await user.type(field, '1');
  next.json({ user_id: 'learner', results: [
    { kind: 'problem', title: 'Gravity', slug: 'P3100', id: 'planet' },
    { kind: 'problem', title: 'Friction', slug: 'P3101', id: 'force' },
  ] });
  await screen.findByRole('option', { name: /P3101.*Friction/ });
  await act(async () => {
    old.json({ user_id: 'learner', results: [{ kind: 'assessment', title: 'Stale', id: 'exam' }] });
    await old.response;
  });
  expect(screen.queryByText('Stale')).toBeNull();
  await user.keyboard('{ArrowDown}{Enter}');
  expect(await screen.findByText('/problems/force')).toBeVisible();
});
it('respects editors and IME, returns focus and opens only authorized destinations by keyboard', async () => {
  const user = userEvent.setup();
  mount();
  const opener = await screen.findByRole('button', { name: /账号菜单/ });
  for (const field of [...screen.getAllByRole('textbox'), screen.getByText('Code')]) {
    expect(fireEvent.keyDown(field, { key: 'k', ctrlKey: true })).toBe(true);
  }
  expect(fireEvent.keyDown(opener, { key: 'k', ctrlKey: true, isComposing: true })).toBe(true);
  expect(screen.queryByRole('dialog')).toBeNull();
  opener.focus();
  await user.keyboard('{Control>}k{/Control}');
  const dialog = await screen.findByRole('dialog', { name: '快速查找' });
  const field = within(dialog).getByRole('combobox');
  expect(field).toHaveFocus();
  expect(await within(dialog).findByRole('option', { name: /人工评阅/ })).toBeVisible();
  expect(within(dialog).queryByText(/新建题目|新建测评活动|活动管理/)).toBeNull();
  await user.keyboard('{Escape}');
  await waitFor(() => expect(opener).toHaveFocus());
  await user.keyboard('{Meta>}k{/Meta}');
  const search = await screen.findByRole('combobox');
  await user.type(search, '评阅');
  await screen.findByRole('option', { name: /人工评阅/ });
  fireEvent.keyDown(search, { key: 'Enter', isComposing: true });
  expect(search).toHaveFocus();
  await user.keyboard('{Enter}');
  expect(await screen.findByText('/review')).toBeVisible();
  expect(screen.queryByRole('dialog')).toBeNull();
});
