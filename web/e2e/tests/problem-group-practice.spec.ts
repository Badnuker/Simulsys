import { randomUUID } from 'node:crypto';
import type { Page } from '@playwright/test';
import { expect, loginViaUI, test, type StackInfo } from '../support/stack';

const sharedMaterial = 'Use the map and your knowledge of prime numbers.';
const oceanStem = 'Which ocean borders Portugal?';
const rawFields = /selected_option_ids?|boolean_answer|blank_answers|\{\{\w+\}\}/;

function options(...labels: string[]) {
  return labels.map((content_md, i) => ({ option_id: `opt_${i + 1}`, content_md }));
}

// The single choices intentionally reuse option IDs, just like two items from the editor.
const items = [
  {
    member_id: 'ocean', title: 'Oceans', statement_md: oceanStem, points: 2,
    draft_config: {
      kind: 'single_choice', options: options('Pacific', 'Atlantic', 'Arctic', 'Indian'),
      answer_key: 'opt_2', explanation_md: 'Private geography explanation',
    },
  },
  {
    member_id: 'planet', title: 'Planets', statement_md: 'Which planet is the Red Planet?', points: 2,
    draft_config: {
      kind: 'single_choice', options: options('Mars', 'Venus', 'Saturn', 'Mercury'), answer_key: 'opt_1',
    },
  },
  {
    member_id: 'fact', title: 'Parity', statement_md: 'Every prime number is odd.', points: 2,
    draft_config: { kind: 'true_false', answer_key: false },
  },
  {
    member_id: 'primes', title: 'Primes', statement_md: 'Select all prime numbers.', points: 4,
    draft_config: {
      kind: 'multi_choice', options: options('2', '3', '4', '9'),
      partial_credit_mode: 'proportional', answer_key: ['opt_1', 'opt_2'],
    },
  },
  {
    member_id: 'capitals', title: 'Capitals', points: 10,
    statement_md: 'Name the capitals of France {{france}}, Spain {{spain}} and Italy {{italy}}.',
    draft_config: {
      kind: 'fill_blank',
      blanks: [
        { blank_id: 'france', label: 'France', weight: 1, accepted_answers: ['Paris'] },
        { blank_id: 'spain', label: 'Spain', weight: 1, accepted_answers: ['Madrid'] },
        { blank_id: 'italy', label: 'Italy', weight: 2, accepted_answers: ['Rome'] },
      ],
    },
  },
].map((item) => ({ ...item, plugin_id: 'builtin.objective', plugin_version: '1.0.0' }));

async function csrfHeaders(page: Page, baseUrl: string) {
  const csrf = (await page.context().cookies(baseUrl)).find((c) => c.name === 'simulsys_csrf');
  if (!csrf) throw new Error('simulsys_csrf cookie not found after login');
  return { 'X-CSRF-Token': csrf.value };
}

async function createDraft(page: Page, stack: StackInfo, title: string, questions = items, material = sharedMaterial) {
  const headers = await csrfHeaders(page, stack.baseUrl);
  const created = await page.request.post(`${stack.baseUrl}/api/v1/problems`, {
    headers,
    data: { title, visibility: 'public', problem_kind: 'group', statement_md: material },
  });
  expect(created.status(), await created.text()).toBe(201);
  const { problem: { id } } = (await created.json()) as { problem: { id: string } };
  const url = `${stack.baseUrl}/api/v1/problems/${id}`;
  const added = await page.request.post(`${url}/group/inline-members`, { headers, data: { items: questions } });
  expect(added.status(), await added.text()).toBe(201);
  const { problem } = (await added.json()) as {
    problem: { group_members: { source_problem_id: string }[] };
  };
  await page.goto(`${stack.baseUrl}/authoring/problems/${id}`, { waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId(`group-member-card-${questions.length - 1}`)).toContainText(questions[questions.length - 1].title);
  return { url, title, headers, firstSourceId: problem.group_members[0].source_problem_id };
}

test('A creator opens two identically titled single choices with no shared passage', async ({ page, stack }, testInfo) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const questions = ['first', 'second'].map((member_id) => ({
    ...items[0], member_id, title: '1+1', statement_md: '1+1', points: 10,
    draft_config: { kind: 'single_choice', options: options('0', '1', '2', '3'), answer_key: 'opt_3' },
  }));
  const { url, title } = await createDraft(page, stack, '基础算术练习', questions, '');
  const published = page.waitForResponse((r) => r.url() === `${url}/publish`);
  await page.getByTestId('group-publish-btn').click();
  expect((await published).status()).toBe(201);
  await page.goto(`${stack.baseUrl}/problems`);
  await page.getByTestId('problems-table').getByRole('link', { name: title, exact: true }).click();
  const paper = page.getByTestId('group-solver-pure-objective');
  const first = paper.getByTestId('group-member-card-first');
  const second = paper.getByTestId('group-member-card-second');
  for (const question of [first, second]) {
    await expect(question.getByText('1+1', { exact: true })).toHaveCount(1);
    await expect(question.getByRole('radio')).toHaveCount(4);
    await expect(question).not.toContainText(rawFields);
  }
  const firstAnswer = first.getByRole('radio', { name: /2/ });
  const secondAnswer = second.getByRole('radio', { name: /3/ });
  await firstAnswer.check();
  await secondAnswer.check();
  await expect(firstAnswer).toBeChecked();
  await expect(secondAnswer).toBeChecked();
  await expect(paper.getByTestId('group-answer-sheet-progress')).toHaveText('2 / 2');
  await page.keyboard.press('Control+Home');
  await testInfo.attach('two-single-choices', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }), contentType: 'image/png',
  });
  await paper.getByTestId('group-submit-btn').click();
  await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/);
  await expect(page.getByTestId('group-report-total-points')).toContainText('10 / 20');
});
