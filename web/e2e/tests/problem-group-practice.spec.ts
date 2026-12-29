import { randomUUID } from 'node:crypto';
import type { Locator, Page, Route } from '@playwright/test';
import { expect, loginViaUI, logoutViaUI, test, type StackInfo } from '../support/stack';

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

function controls(sheet: Locator) {
  const card = (id: string) => sheet.getByTestId(`group-member-card-${id}`);
  return {
    atlantic: card('ocean').getByRole('radio', { name: /Atlantic/ }),
    pacific: card('ocean').getByRole('radio', { name: /Pacific/ }),
    mars: card('planet').getByRole('radio', { name: /Mars/ }),
    falseAnswer: card('fact').getByTestId('objective-tf-false').getByRole('radio'),
    two: card('primes').getByTestId('objective-option-opt_1').getByRole('checkbox'),
    three: card('primes').getByTestId('objective-option-opt_2').getByRole('checkbox'),
    france: card('capitals').getByTestId('objective-blank-france').getByRole('textbox'),
  };
}

async function answerSheet(sheet: Locator, ocean: 'atlantic' | 'pacific') {
  const fields = controls(sheet);
  await fields[ocean].check();
  await fields.mars.check();
  await expect(fields[ocean]).toBeChecked();
  await expect(fields.mars).toBeChecked();
  await fields.falseAnswer.check();
  await fields.two.check();
  await fields.three.check();
  await fields.three.uncheck();
  await expect(fields.two).toBeChecked();
  await fields.france.fill('Paris');
  await expect(sheet.getByTestId('group-member-progress-capitals')).toContainText(/1\s*\/\s*3/);
  await expect(sheet.getByTestId('group-answer-sheet-progress')).toHaveText('4 / 5');
}

test('Reopening a group does not wait for an old route, catalog refresh or submission history', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const { url, headers, title } = await createDraft(page, stack, 'Return to this group', items.slice(0, 2));
  expect((await page.request.post(`${url}/publish`, { headers })).status()).toBe(201);
  await page.goto(`${stack.baseUrl}/problems`);
  const catalog = page.getByTestId('problems-table');
  const row = catalog.getByRole('row').filter({ hasText: title });
  const enter = row.locator('a.btn-primary');
  const back = page.locator('aside nav a[href="/problems"]');
  await expect(enter).toBeVisible();
  const gate = Promise.withResolvers<void>();
  const loading = page.waitForRequest(`${url}?view=solve`);
  const hold = async (route: Route) => {
    await gate.promise;
    await route.continue();
  };
  await page.route(/\/api\/v1\/problems(\?.*)?$/, hold);
  await page.route(/\/api\/v1\/submissions\?/, hold);
  await page.route(`${url}?view=solve`, hold, { times: 1 });
  try {
    await enter.click();
    await loading;
    await back.click();
    await expect(enter).toBeVisible({ timeout: 2000 });
    for (let i = 0; i < 3; i++) {
      await enter.click();
      const sheet = page.getByTestId('group-solver-pure-objective');
      await expect(sheet).toBeVisible({ timeout: 2000 });
      const atlantic = controls(sheet).atlantic;
      if (i === 0) await atlantic.check();
      await expect(atlantic).toBeChecked();
      if (i !== 2) await back.click();
    }
  } finally {
    gate.resolve();
  }
  await expect(page.getByTestId('group-submit-btn')).toBeEnabled();
  await expect(controls(page.getByTestId('group-solver-pure-objective')).atlantic).toBeChecked();
  await back.click();
  await expect(enter).toBeVisible();
});

test('A replacement publication never restores the old paper or its selections', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const { url, title, headers } = await createDraft(page, stack, 'Publication change', items.slice(0, 2));
  expect((await page.request.post(`${url}/publish`, { headers })).status()).toBe(201);
  await page.goto(`${stack.baseUrl}/problems`);
  const row = page.getByTestId('problems-table').getByRole('row').filter({ hasText: title });
  const enter = row.locator('a.btn-primary');
  await enter.click();
  const sheet = page.getByTestId('group-solver-pure-objective');
  await controls(sheet).atlantic.check();
  await expect(sheet.getByTestId('group-submit-btn')).toBeEnabled();
  expect((await page.request.patch(url, { headers, data: { statement_md: 'Updated map' } })).status()).toBe(200);
  expect((await page.request.post(`${url}/publish`, { headers })).status()).toBe(201);
  await page.locator('aside nav a[href="/problems"]').click();
  await expect(row).toContainText('rev-2');
  const refresh = page.waitForRequest(`${url}?view=solve`);
  const gate = Promise.withResolvers<void>();
  await page.route(`${url}?view=solve`, async (r) => {
    await gate.promise;
    await r.continue();
  }, { times: 1 });
  try {
    await enter.click();
    await refresh;
    await expect(page.getByText(sharedMaterial, { exact: true })).toHaveCount(0);
    await expect(sheet).toHaveCount(0);
  } finally {
    gate.resolve();
  }
  await expect(sheet.getByTestId('group-shared-material')).toContainText('Updated map');
  await expect(controls(sheet).atlantic).not.toBeChecked();
});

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

test('Creator practices from the library; other roles get the same frozen questions and no shared answers', async ({
  page, stack,
}, testInfo) => {
  const suffix = randomUUID().slice(0, 8);
  const creator = `creator_${suffix}`;
  const maintainer = `maint_${suffix}`;
  const student = `student_${suffix}`;
  const password = 'PracticePass123!';
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const imported = await page.request.post(`${stack.baseUrl}/api/v1/admin/users/import`, {
    headers: await csrfHeaders(page, stack.baseUrl),
    data: {
      users: [creator, maintainer, student].map((username) => ({
        username, password, display_name: username, email: `${username}@simulsys.local`,
        global_role: username === student ? 'student' : 'instructor',
      }))
    },
  });
  expect(imported.status(), await imported.text()).toBe(201);
  const { users } = (await imported.json()) as { users: { username: string; id: string }[] };
  await logoutViaUI(page);

  await loginViaUI(page, stack.baseUrl, creator, password);
  const { url, headers, title, firstSourceId } = await createDraft(page, stack, `Practice ${suffix}`);
  const grant = await page.request.post(`${url}/maintainers`, {
    headers, data: { user_id: users.find((u) => u.username === maintainer)!.id },
  });
  expect(grant.status(), await grant.text()).toBe(201);
  const publish = page.waitForResponse((r) => r.url() === `${url}/publish` && r.request().method() === 'POST');
  await page.getByTestId('group-publish-btn').click();
  expect((await publish).status()).toBe(201);

  // Make both the group and the inline source differ from their frozen revisions.
  for (const draftUrl of [url, `${stack.baseUrl}/api/v1/problems/${firstSourceId}`]) {
    const patch = await page.request.patch(draftUrl, {
      headers, data: { statement_md: 'Unpublished replacement text' },
    });
    expect(patch.status(), await patch.text()).toBe(200);
  }

  const sheet = page.getByTestId('group-solver-pure-objective');
  const fields = controls(sheet);
  const progress = sheet.getByTestId('group-answer-sheet-progress');
  async function openFromLibrary(isMaintainer: boolean) {
    await page.goto(`${stack.baseUrl}/problems`, { waitUntil: 'domcontentloaded' });
    const solve = page.waitForResponse((r) => r.url() === `${url}?view=solve` && r.request().method() === 'GET');
    await page.getByTestId('problems-table').getByRole('link', { name: title, exact: true }).click();
    const response = await solve;
    expect(response.status()).toBe(200);
    const { problem } = (await response.json()) as {
      problem: { is_maintainer?: boolean; latest_revision: { id: string } };
    };
    expect(Boolean(problem.is_maintainer)).toBe(isMaintainer);
    expect(JSON.stringify(problem)).not.toMatch(
      /"(answer_key|accepted_answers|explanation_md|draft_config|source_draft_config)"|Private geography explanation|Unpublished replacement text/,
    );
    await expect(sheet.getByTestId('group-shared-material')).toContainText(sharedMaterial);
    await expect(sheet.getByTestId('group-member-card-ocean')).toContainText(oceanStem);
    await expect(sheet.getByTestId('group-member-card-planet')).toContainText('Which planet is the Red Planet?');
    await expect(sheet.getByTestId('group-member-card-fact')).toContainText('Every prime number is odd.');
    await expect(sheet.getByTestId('group-member-card-primes')).toContainText('Select all prime numbers.');
    await expect(sheet.getByTestId('fill-blank-inline-stem').getByRole('textbox')).toHaveCount(3);
    await expect(sheet).not.toContainText(rawFields);
    await expect(fields.atlantic).toBeEnabled();
    await expect(fields.mars).toBeEnabled();
    await expect(fields.falseAnswer).toBeEnabled();
    await expect(fields.two).toBeEnabled();
    await expect(progress).toHaveText('0 / 5');
    return problem.latest_revision;
  }

  const frozen = await openFromLibrary(true);
  await answerSheet(sheet, 'atlantic');
  await sheet.getByTestId('flag-member-capitals').click();
  await page.reload({ waitUntil: 'domcontentloaded' });
  await expect(sheet.getByTestId('group-flagged-count')).toContainText('1');
  await expect(fields.falseAnswer).toBeChecked();
  await expect(fields.france).toHaveValue('Paris');
  await expect(progress).toHaveText('4 / 5');
  await testInfo.attach('pure-group-practice', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });

  await sheet.getByTestId('group-submit-btn').click();
  const confirm = page.getByTestId('group-unanswered-confirm-modal');
  await expect(confirm).toContainText('Capitals');
  await expect(confirm).not.toContainText('Parity');
  const submit = page.waitForResponse((r) => r.url() === `${url}/submissions` && r.request().method() === 'POST');
  await confirm.getByTestId('group-confirm-submit-btn').click();
  const result = await submit;
  expect(result.status()).toBe(201);
  expect(result.request().postDataJSON()).toMatchObject({
    problem_revision_id: frozen.id,
    answer_payload: {
      content: {
        ocean: { selected_option_id: 'opt_2' }, planet: { selected_option_id: 'opt_1' },
        fact: { boolean_answer: false }, primes: { selected_option_ids: ['opt_1'] },
        capitals: { blank_answers: { france: 'Paris' } },
      }
    },
  });
  await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, { timeout: 30_000 });
  // Three full answers (6), one of two correct choices (2), one of four blank weights (2.5).
  await expect(page.getByTestId('group-member-pill-primes')).toContainText('2/4');
  await expect(page.getByTestId('group-member-pill-capitals')).toContainText('2.5/10');
  await expect(page.getByTestId('group-report-total-points')).toContainText('10.5 / 20');

  // Explicit clears must win over the latest submission, without erasing untouched answers.
  await page.getByTestId('subtab-solve').click();
  await expect(fields.atlantic).toBeChecked();
  await sheet.getByTestId('clear-member-ocean').click();
  await sheet.getByTestId('clear-member-capitals').click();
  await page.reload({ waitUntil: 'domcontentloaded' });
  await expect(progress).toHaveText('3 / 5');
  await expect(fields.atlantic).not.toBeChecked();
  await expect(fields.france).toHaveValue('');
  await expect(fields.mars).toBeChecked();
  await expect(fields.falseAnswer).toBeChecked();
  await expect(fields.two).toBeChecked();
  await expect(sheet.getByTestId('flag-member-capitals')).toHaveAttribute('aria-pressed', 'true');
  await sheet.getByTestId('group-submit-btn').click();
  const resubmit = page.waitForResponse((r) => r.url() === `${url}/submissions` && r.request().method() === 'POST');
  await confirm.getByTestId('group-confirm-submit-btn').click();
  const second = await resubmit;
  expect(second.status()).toBe(201);
  expect(second.request().postDataJSON().answer_payload.content).toEqual({
    planet: { selected_option_id: 'opt_1' }, fact: { boolean_answer: false }, primes: { selected_option_ids: ['opt_1'] },
  });
  await expect(page.getByTestId('group-report-total-points')).toHaveText(/^6 \/ 20 (分|pts)$/);

  for (const account of [student, maintainer, stack.adminUser]) {
    await logoutViaUI(page);
    await loginViaUI(page, stack.baseUrl, account, account === stack.adminUser ? stack.adminPass : password);
    expect(await openFromLibrary(account !== student)).toEqual(frozen);
  }
});
