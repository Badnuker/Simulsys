import { act, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../contexts/LocaleContext';
import { deferredResponse } from '../test/deferred-response';
import { ProblemsPage } from './ProblemsPage';

function openCatalog() {
  window.localStorage.setItem('simulsys.locale', 'en-US');
  render(<LocaleProvider><MemoryRouter><ProblemsPage /></MemoryRouter></LocaleProvider>);
}

afterEach(() => {
  vi.restoreAllMocks();
  window.localStorage.clear();
});

const quiz = {
  id: 'quiz', slug: 'P1001', title: 'A new quiz', plugin_id: 'builtin.objective', problem_kind: 'atomic',
  status: 'Partial', attempts: 2, latest: 60, best: 100, maximum: 100, best_maximum: 100,
};
const types = { 'builtin.objective': 'Objective', group: '', 'plugin.task': 'Logic' };

it('distinguishes latest and best, scored portions and unscored practice without technical fields', async () => {
  vi.spyOn(globalThis, 'fetch').mockResolvedValue(Response.json({ total: 4, types, problems: [
    quiz,
    { id: 'set', slug: 'G1000', title: 'Portfolio', problem_kind: 'group', status: 'Mixed',
      latest: 0, maximum: 40, best: 30, best_maximum: 40, self_check_points: 60 },
    { id: 'writing', title: 'Essay', plugin_id: 'builtin.subjective', status: 'SelfCheck' },
    { id: 'puzzle', title: 'Puzzle', plugin_id: 'plugin.task', status: 'Previous' },
  ] }));
  openCatalog();
  const table = await screen.findByRole('table');
  expect(table).not.toHaveTextContent(/builtin\.|plugin\.|rev-|visibility/i);
  expect(within(table).getByRole('link', { name: quiz.title })).toHaveAttribute('href', '/problems/quiz');
  expect(within(table).getByRole('row', { name: /A new quiz/ })).toHaveTextContent(/Partial.*60.*100/);
  const mixed = within(table).getByRole('row', { name: /Portfolio/ });
  expect(mixed).toHaveTextContent(/Scored portion/i);
  expect(mixed).toHaveTextContent(/self-check.*60/i);
  expect(mixed).toHaveTextContent(/0 \/ 40.*30 \/ 40/);
  const essay = within(table).getByRole('row', { name: /Essay/ });
  expect(essay).toHaveTextContent('Self-check');
  expect(essay).not.toHaveTextContent(/0|Awaiting Review/);
  expect(within(table).getByRole('row', { name: /Puzzle/ })).toHaveTextContent(/Logic.*Previous revision/i);
});

it('keeps combined filters through retry, ignores delayed pages and clears an empty search', async () => {
  const user = userEvent.setup();
  const late = deferredResponse();
  let failed = false;
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const params = new URL(String(input), 'http://localhost').searchParams;
    if (params.has('offset')) return late.response;
    if (params.get('status') === 'Partial' && params.get('type') === 'builtin.objective') {
      if (!failed) {
        failed = true;
        return Response.json({ error: { message: 'Temporary failure' } }, { status: 503 });
      }
      if (params.get('q') === 'P999') return Response.json({ problems: [], total: 0, types });
      return Response.json({ problems: [quiz], total: 1, types });
    }
    return Response.json({ problems: [{ ...quiz, title: 'Catalog' }], total: 26, types });
  });
  openCatalog();
  await user.click(await screen.findByRole('button', { name: 'Next page' }));
  await user.selectOptions(screen.getByRole('combobox', { name: 'Problem type' }), 'builtin.objective');
  await user.selectOptions(screen.getByRole('combobox', { name: 'Practice progress' }), 'Partial');
  expect(await screen.findByRole('alert')).toHaveTextContent('Temporary failure');
  expect(screen.queryByText(/No problems/)).toBeNull();
  await user.click(screen.getByRole('button', { name: /Retry/i }));
  await screen.findByRole('link', { name: quiz.title });
  await act(async () => late.json({ problems: [{ ...quiz, title: 'Delayed' }], total: 26, types }));
  expect(screen.getByRole('link', { name: quiz.title })).toBeVisible();
  const search = screen.getByRole('searchbox');
  await user.type(search, 'P999');
  await screen.findByText('No problems match these filters.');
  await user.click(screen.getByRole('button', { name: 'Clear filters' }));
  expect(search).toHaveValue('');
  expect(await screen.findByRole('link', { name: 'Catalog' })).toBeVisible();
});
