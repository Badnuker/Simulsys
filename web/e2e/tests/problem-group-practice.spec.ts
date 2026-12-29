import { randomUUID } from 'node:crypto';
import { clearAnswer } from '../support/solve';
import type { Locator, Page } from '@playwright/test';
import { createNetworkGate } from '../support/network-gate';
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
  const enter = row.getByRole('link', { name: title, exact: true });
  const back = page.locator('aside nav a[href="/problems"]');
  await expect(enter).toBeVisible();
  const detailGate = await createNetworkGate(page, `${url}?view=solve`, { times: 1 });
  const listingGate = await createNetworkGate(page, (target) =>
    target.pathname === '/api/v1/problems' || target.pathname === '/api/v1/submissions');
  const loading = detailGate.waitForRequest(0);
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
    await detailGate.releaseAll();
    await listingGate.releaseAll();
    await detailGate.dispose();
    await listingGate.dispose();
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
  await row.getByRole('link', { name: title, exact: true }).click();
  const sheet = page.getByTestId('group-solver-pure-objective');
  await controls(sheet).atlantic.check();
  await expect(sheet.getByTestId('group-submit-btn')).toBeEnabled();
  const replacement = title + ' revised';
  expect((await page.request.patch(url, { headers, data: { title: replacement, statement_md: 'Updated map' } })).status()).toBe(200);
  expect((await page.request.post(`${url}/publish`, { headers })).status()).toBe(201);
  await page.locator('aside nav a[href="/problems"]').click();
  const enter = row.getByRole('link', { name: replacement, exact: true });
  await expect(enter).toBeVisible();
  const detail = `${url}?view=solve`;
  const gate = await createNetworkGate(page, detail, { times: 1 });
  const refresh = gate.waitForRequest(0);
  try {
    await enter.click();
    await refresh;
    await expect(page.getByText(sharedMaterial, { exact: true })).toHaveCount(0);
    await expect(sheet).toHaveCount(0);
  } finally {
    await gate.releaseAll();
    await gate.dispose();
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
  await page.getByRole('dialog').getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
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

  await page.setViewportSize({ width: 1120, height: 680 });
  await page.locator('aside nav a[href="/problems"]').click();
  const catalog = page.getByTestId('problems-table');
  const row = catalog.getByRole('row').filter({ hasText: title });
  await expect(row.getByText('10 / 20', { exact: true })).toHaveCount(2);
  await expect(row).not.toContainText(/builtin\.|rev-|plugin\./);
  await page.getByRole('combobox', { name: /练习进度|Practice progress/ }).selectOption('Accepted');
  await expect(page.getByText(/没有符合条件的题目|No problems match these filters/)).toBeVisible();
  await page.getByRole('combobox', { name: /练习进度|Practice progress/ }).selectOption('Partial');
  await expect(row).toContainText(/部分通过|Partial/);
  await page.getByTestId('problems-search-input').fill(title);
  await page.getByRole('combobox', { name: /题型|Problem type/ }).selectOption('group');
  await expect(row).toBeVisible();
  await testInfo.attach('practice-catalog-1120', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }), contentType: 'image/png',
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByTestId('theme-toggle').click();
  await page.getByTestId('locale-toggle').click();
  await expect(catalog.getByRole('columnheader', { name: 'Best score' })).toBeVisible();
  await expect(row).toContainText('Partial');
  await testInfo.attach('practice-catalog-1440', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }), contentType: 'image/png',
  });
  const scoreCell = row.getByRole('cell').last();
  await scoreCell.selectText();
  await scoreCell.dispatchEvent('click');
  await expect(catalog).toBeVisible();
  await catalog.getByRole('columnheader', { name: 'Best score' }).click();
  const newTab = page.context().waitForEvent('page');
  await scoreCell.click({ modifiers: ['Control'] });
  const popup = await newTab;
  await expect(popup.getByTestId('group-solver-pure-objective')).toBeVisible();
  await popup.close();
  await scoreCell.click();
  await expect(paper).toBeVisible({ timeout: 3000 });
  await page.goBack();
  const titleLink = row.getByRole('link', { name: title, exact: true });
  await titleLink.focus();
  await page.keyboard.press('Enter');
  await expect(paper).toBeVisible();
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
  const adminHeaders = await csrfHeaders(page, stack.baseUrl);
  const library = await page.request.post(`${stack.baseUrl}/api/v1/problems`, {
    headers: adminHeaders,
    data: {
      title: 'Public library item', statement_md: 'Find the additive identity.', visibility: 'public',
      plugin_id: 'builtin.objective', plugin_version: '1.0.0',
      draft_config: {
        kind: 'single_choice', options: options('Zero', 'One'), answer_key: 'opt_1',
        explanation_md: 'Private identity proof',
      },
    },
  });
  expect(library.status()).toBe(201);
  const sourceId = (await library.json()).problem.id;
  const publishSource = await page.request.post(`${stack.baseUrl}/api/v1/problems/${sourceId}/publish`, { headers: adminHeaders });
  expect(publishSource.status()).toBe(201);
  await logoutViaUI(page);

  await loginViaUI(page, stack.baseUrl, creator, password);
  const { url, headers, title, firstSourceId } = await createDraft(page, stack, `Practice ${suffix}`);
  // A public source can be tried without granting its answer or including it in the simulated score.
  await page.getByTestId('open-library-picker-btn').click();
  await page.getByTestId(`picker-item-${sourceId}`).click();
  await page.getByTestId('picker-confirm-btn').click();
  await page.getByTestId('group-try-open').click();
  const trial = page.getByTestId('group-try-view');
  const publicItem = trial.locator('[data-testid^="group-member-card-"]').filter({ hasText: 'Find the additive identity.' });
  await publicItem.getByRole('radio', { name: /Zero/ }).check();
  await trial.getByTestId('group-try-grade').click();
  await expect(trial.getByTestId('group-try-score')).toContainText(/\/\s*20\b/);
  await expect(publicItem).toBeVisible();
  await expect(publicItem.getByTestId('objective-grade-card')).toHaveCount(0);
  await expect(trial).not.toContainText('Private identity proof');
  await trial.getByTestId('group-try-close').click();
  await page.reload({ waitUntil: 'domcontentloaded' });
  await expect(page.getByTestId('group-member-card-4')).toBeVisible();
  await expect(page.getByTestId('group-member-card-5')).toHaveCount(0);
  const grant = await page.request.post(`${url}/maintainers`, {
    headers, data: { user_id: users.find((u) => u.username === maintainer)!.id },
  });
  expect(grant.status(), await grant.text()).toBe(201);
  const publish = page.waitForResponse((r) => r.url() === `${url}/publish` && r.request().method() === 'POST');
  await page.getByTestId('group-publish-btn').click();
  await page.getByRole('dialog').getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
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
  await clearAnswer(page, 'ocean');
  await clearAnswer(page, 'capitals');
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

test('Full group preview grades unsaved edits through shuffle and returns without saving or submitting', async ({
  page, stack,
}) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await createDraft(page, stack, 'Preview before publishing');
  const writes: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (request.method() !== 'GET' && /\/problems\b|\/submissions\b|\/uploads\b/.test(path)) {
      writes.push(`${request.method()} ${path}`);
    }
  });

  const material = page.getByTestId('group-shared-material-input');
  const points = page.getByTestId('member-points-input-0');
  const stem = page.getByTestId('inline-editor-stem-ocean');
  await material.fill('Unsaved shared passage');
  await points.fill('4');
  await page.getByTestId('member-edit-inline-0').click();
  await stem.fill('Which ocean borders Chile?');
  await page.getByTestId('inline-member-editor-ocean').getByRole('radio').first().check();
  await page.getByTestId('group-try-open').click();
  const view = page.getByTestId('group-try-view');
  const sheet = view.getByTestId('group-solver-pure-objective');
  const ocean = sheet.getByTestId('group-member-card-ocean');
  await expect(sheet.getByTestId('group-shared-material')).toContainText('Unsaved shared passage');
  await expect(ocean).toContainText('Which ocean borders Chile?');
  await expect(ocean).not.toContainText(oceanStem);
  await expect(view.getByTestId('group-submit-btn')).toHaveCount(0);
  await expect(sheet).not.toContainText(rawFields);
  await answerSheet(sheet, 'pacific');

  // Any one shuffle may legitimately leave a particular list in canonical order.
  const order = () => sheet.locator('[data-testid^="group-member-card-"], [data-testid^="objective-option-"]')
    .evaluateAll((nodes) => nodes.map((node) => node.getAttribute('data-testid')));
  const original = await order();
  await view.getByTestId('preview-simulate-shuffle-items').check();
  await view.getByTestId('preview-simulate-shuffle-options').check();
  const shuffled = await order();
  await view.getByTestId('preview-reroll-shuffle-btn').click();
  await expect(controls(sheet).pacific).toBeChecked();
  await expect(controls(sheet).france).toHaveValue('Paris');
  expect([shuffled, await order()]).not.toEqual([original, original]);

  await page.getByTestId('group-try-grade').click();
  await expect(ocean.getByTestId('objective-ref-option-opt_1')).toBeVisible();
  await expect(ocean.getByTestId('objective-grade-score')).toContainText('4 / 4');
  await expect(sheet.getByTestId('group-member-card-capitals').getByTestId('objective-grade-score'))
    .toContainText('2.5 / 10');
  await expect(page.getByTestId('group-try-score')).toContainText(/12\.50*\s*\/\s*22/);
  await page.getByTestId('group-try-solve').click();
  await expect(controls(sheet).pacific).toBeChecked();
  await page.getByTestId('group-try-close').click();
  await expect(material).toHaveValue('Unsaved shared passage');
  await expect(points).toHaveValue('4');
  await expect(stem).toHaveValue('Which ocean borders Chile?');

  // Changes to scoring regrade the same selections. Changing a stem resets only that item.
  await points.fill('5');
  await page.getByTestId('inline-member-editor-ocean').getByRole('radio').nth(1).check();
  await page.getByTestId('group-try-open').click();
  await expect(controls(sheet).pacific).toBeChecked();
  await page.getByTestId('group-try-grade').click();
  await expect(page.getByTestId('group-try-score')).toContainText(/8\.50*\s*\/\s*23/);
  await page.getByTestId('group-try-close').click();
  await stem.fill(oceanStem);
  await page.getByTestId('group-try-open').click();
  await page.getByTestId('group-try-solve').click();
  await expect(controls(sheet).pacific).not.toBeChecked();
  await expect(controls(sheet).france).toHaveValue('Paris');
  await expect(controls(sheet).mars).toBeChecked();
  await page.getByTestId('group-try-clear').click();
  await page.getByRole('alertdialog').getByRole('button', { name: /重置整组试做与评分|Reset all answers and scores/ }).click();
  await expect(sheet.getByTestId('group-answer-sheet-progress')).toHaveText('0 / 5');
  await expect(controls(sheet).france).toHaveValue('');
  await page.getByTestId('group-try-close').click();
  expect(writes).toEqual([]);
});
