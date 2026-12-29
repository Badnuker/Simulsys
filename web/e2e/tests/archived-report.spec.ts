import { randomUUID } from 'node:crypto';
import type { Page } from '@playwright/test';
import { expect, loginViaUI, test } from '../support/stack';

async function csrfHeaders(page: Page, baseUrl: string) {
  const csrf = (await page.context().cookies(baseUrl)).find((cookie) => cookie.name === 'simulsys_csrf');
  if (!csrf) throw new Error('simulsys_csrf cookie not found after login');
  return { 'X-CSRF-Token': csrf.value };
}

test('A student can revisit a group report after its only publication is archived', async ({ browser, page, stack }) => {
  const { baseUrl, adminUser, adminPass } = stack;
  const student = `archive_${randomUUID().slice(0, 8)}`;
  const password = 'PracticePass123!';
  const author = await browser.newPage();
  try {
    await loginViaUI(author, baseUrl, adminUser, adminPass);
    const headers = await csrfHeaders(author, baseUrl);
    const imported = await author.request.post(`${baseUrl}/api/v1/admin/users/import`, {
      headers,
      data: { users: [{ username: student, password, display_name: student, email: `${student}@simulsys.local`, global_role: 'student' }] },
    });
    expect(imported.status(), await imported.text()).toBe(201);
    const created = await author.request.post(`${baseUrl}/api/v1/problems`, {
      headers, data: { title: 'Number facts', visibility: 'public', problem_kind: 'group', statement_md: 'True or false?' },
    });
    expect(created.status(), await created.text()).toBe(201);
    const { problem } = (await created.json()) as { problem: { id: string } };
    const url = `${baseUrl}/api/v1/problems/${problem.id}`;
    const items = [
      { member_id: 'even', title: 'Parity', statement_md: 'Two is even.', points: 2, answer: true },
      { member_id: 'prime', title: 'Primes', statement_md: 'Four is prime.', points: 3, answer: false },
    ].map(({ answer, ...item }) => ({
      ...item, plugin_id: 'builtin.objective', plugin_version: '1.0.0', draft_config: { kind: 'true_false', answer_key: answer },
    }));
    const added = await author.request.post(`${url}/group/inline-members`, { headers, data: { items } });
    expect(added.status(), await added.text()).toBe(201);
    const published = await author.request.post(`${url}/publish`, { headers });
    expect(published.status(), await published.text()).toBe(201);
    const { revision } = (await published.json()) as { revision: { id: string } };

    await loginViaUI(page, baseUrl, student, password);
    const submitted = await page.request.post(`${url}/submissions`, {
      headers: await csrfHeaders(page, baseUrl),
      data: {
        problem_revision_id: revision.id,
        answer_payload: { schema_version: '1', content: { even: { boolean_answer: true }, prime: { boolean_answer: true } } },
      },
    });
    expect(submitted.status(), await submitted.text()).toBe(201);
    const { submission, evaluation } = (await submitted.json()) as { submission: { id: string }; evaluation: { id: string } };
    await expect.poll(async () => {
      const result = await page.request.get(`${baseUrl}/api/v1/evaluations/${evaluation.id}`);
      expect(result.status()).toBe(200);
      return (await result.json()).evaluation.status;
    }, { timeout: 30_000 }).toBe('Completed');

    const rejudge = await author.request.post(`${baseUrl}/api/v1/submissions/${submission.id}/rejudge`, { headers, data: {} });
    expect(rejudge.status(), await rejudge.text()).toBe(202);
    const active = (await rejudge.json()).evaluation.id;
    await expect.poll(async () => {
      const result = await page.request.get(`${baseUrl}/api/v1/submissions/${submission.id}`);
      return (await result.json()).submission.active_evaluation_id;
    }).toBe(active);

    const archived = await author.request.post(`${url}/revisions/${revision.id}/archive`, { headers });
    expect(archived.status(), await archived.text()).toBe(200);
    expect((await page.request.get(`${url}/revisions/${revision.id}?view=solve`)).status()).toBe(404);
    await page.goto(`${baseUrl}/submissions`, { waitUntil: 'domcontentloaded' });
    const row = page.getByTestId('submissions-table').getByRole('row').filter({ has: page.getByTitle(submission.id, { exact: true }) });
    await row.getByRole('link', { name: /查看报告|View Report/ }).click();
    await expect(page.getByTestId('group-report-total-points')).toContainText('2 / 5');
    await expect(page.getByTestId('group-member-pill-even')).toContainText('Parity: 2/2');
    await expect(page.getByTestId('group-member-pill-prime')).toContainText('Primes: 0/3');
    await expect(page.getByTestId('subtab-solve')).toBeDisabled();
    await expect(page.getByRole('button', { name: /重新提交|Resubmit/ })).toHaveCount(0);
    await expect(page.getByTestId('rejudge-member-btn-prime')).toHaveCount(0);

    await page.setViewportSize({ width: 1120, height: 700 });
    await page.getByTestId('locale-toggle').click();
    await page.getByTestId('theme-toggle').click();
    await page.getByRole('button', { name: /运行历史|Run history/ }).press('Enter');
    await page.getByRole('link', { name: /#1.*40%/ }).press('Enter');
    await expect(page).toHaveURL(new RegExp('evaluationId=' + evaluation.id));
    await page.getByRole('link', { name: /查看生效结果|View active result/ }).click();
    await expect(page).toHaveURL(new RegExp('evaluationId=' + active));
    await expect(page.getByTestId('group-report-total-points')).toContainText('2 / 5');

    await page.getByTestId('subtab-submissions').click();
    const history = page.getByTestId('subpage-submissions');
    await expect(history.getByTitle(submission.id, { exact: true })).toBeVisible();
    await history.getByRole('button', { name: /查看报告|View Report/ }).click();
    await expect(page.getByTestId('report-score-value')).toContainText('40%');
    await page.reload({ waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('group-report-total-points')).toContainText('2 / 5');
  } finally {
    await author.close();
  }
});
