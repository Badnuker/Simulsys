import { randomUUID } from 'node:crypto';
import { clearAnswer } from '../support/solve';
import type { APIRequestContext, Browser, BrowserContext, Locator, Page } from '@playwright/test';
import {
  buildTarArchive,
  expect,
  loginViaUI,
  logoutViaUI,
  reviewQueueEntry,
  startTimedAttempt,
  test,
  type StackInfo,
} from '../support/stack';
import { createNetworkGate } from '../support/network-gate';

interface ApiActor {
  context: BrowserContext;
  request: APIRequestContext;
  headers: Record<string, string>;
}

interface UiActor {
  context: BrowserContext;
  page: Page;
}

const PASSWORD = 'MatrixPass123!';

function unique(prefix: string): string {
  return `${prefix}_${randomUUID().slice(0, 8)}`;
}

async function csrfHeadersFromPage(page: Page, baseUrl: string): Promise<Record<string, string>> {
  const csrf = (await page.context().cookies(baseUrl)).find((cookie) => cookie.name === 'simulsys_csrf');
  if (!csrf) throw new Error('simulsys_csrf cookie not found after login');
  return { 'X-CSRF-Token': csrf.value };
}

async function apiLogin(
  browser: Browser,
  stack: StackInfo,
  username: string,
  password: string,
): Promise<ApiActor> {
  const context = await browser.newContext({ baseURL: stack.baseUrl });
  const response = await context.request.post('/api/v1/auth/login', { data: { username, password } });
  expect(response.status()).toBe(200);
  const body = await response.json() as { csrf_token: string };
  return { context, request: context.request, headers: { 'X-CSRF-Token': body.csrf_token } };
}

async function uiLogin(
  browser: Browser,
  stack: StackInfo,
  username: string,
  password: string,
): Promise<UiActor> {
  const context = await browser.newContext({ baseURL: stack.baseUrl });
  const page = await context.newPage();
  await loginViaUI(page, stack.baseUrl, username, password);
  return { context, page };
}

async function importUsers(
  admin: ApiActor,
  stack: StackInfo,
  users: Array<{ username: string; global_role: 'student' | 'instructor' }>,
): Promise<Record<string, string>> {
  const response = await admin.request.post('/api/v1/admin/users/import', {
    headers: admin.headers,
    data: {
      users: users.map((user) => ({
        ...user,
        password: PASSWORD,
        display_name: user.username,
        email: `${user.username}@simulsys.local`,
      })),
    },
  });
  const text = await response.text();
  expect(response.status(), text).toBe(201);
  const body = JSON.parse(text) as { users: Array<{ id: string; username: string }> };
  return Object.fromEntries(body.users.map((user) => [user.username, user.id]));
}

async function createProblem(actor: ApiActor, data: Record<string, unknown>): Promise<string> {
  const response = await actor.request.post('/api/v1/problems', { headers: actor.headers, data });
  const text = await response.text();
  expect(response.status(), text).toBe(201);
  const body = JSON.parse(text) as { problem: { id: string } };
  return body.problem.id;
}

async function publishProblem(actor: ApiActor, problemId: string): Promise<string> {
  let response = await actor.request.post(`/api/v1/problems/${problemId}/publish`, {
    headers: actor.headers,
  });
  let text = await response.text();
  if (response.status() === 503) {
    await expect.poll(async () => {
      response = await actor.request.post(`/api/v1/problems/${problemId}/publish`, {
        headers: actor.headers,
      });
      text = await response.text();
      return response.status();
    }, { timeout: 60_000, intervals: [100, 250, 500, 1000] }).toBe(201);
  }
  expect(response.status(), text).toBe(201);
  const body = JSON.parse(text) as { revision: { id: string } };
  return body.revision.id;
}

interface ObjectiveKindCase {
  kind: 'single_choice' | 'multi_choice' | 'true_false' | 'fill_blank';
  statement: string;
  config: Record<string, unknown>;
}

const objectiveKindCases: readonly ObjectiveKindCase[] = [
  {
    kind: 'single_choice',
    statement: 'Pick the second option.',
    config: {
      kind: 'single_choice',
      points: 10,
      options: [
        { option_id: 'opt_a', content_md: 'First' },
        { option_id: 'opt_b', content_md: 'Second' },
        { option_id: 'opt_c', content_md: 'Third' },
      ],
      answer_key: 'opt_b',
    },
  },
  {
    kind: 'multi_choice',
    statement: 'Select both prime numbers.',
    config: {
      kind: 'multi_choice',
      points: 10,
      options: [
        { option_id: 'opt_a', content_md: '2' },
        { option_id: 'opt_b', content_md: '3' },
        { option_id: 'opt_c', content_md: '4' },
      ],
      answer_key: ['opt_a', 'opt_b'],
    },
  },
  {
    kind: 'true_false',
    statement: 'The sky is blue during a clear day.',
    config: { kind: 'true_false', points: 10, answer_key: true },
  },
  {
    kind: 'fill_blank',
    statement: 'The sum 2 + 2 equals {{b1}}.',
    config: {
      kind: 'fill_blank',
      points: 10,
      blanks: [{ blank_id: 'b1', label: 'Sum', accepted_answers: ['4'] }],
    },
  },
];

async function answerObjective(page: Page, kind: ObjectiveKindCase['kind']): Promise<void> {
  if (kind === 'single_choice') {
    await page.getByTestId('objective-option-opt_b').getByRole('radio').check();
  } else if (kind === 'multi_choice') {
    await page.getByTestId('objective-option-opt_a').getByRole('checkbox').check();
    await page.getByTestId('objective-option-opt_b').getByRole('checkbox').check();
  } else if (kind === 'true_false') {
    await page.getByTestId('objective-tf-true').getByRole('radio').check();
  } else {
    await page.getByTestId('objective-blank-b1').getByRole('textbox').fill('4');
  }
}

function objectiveAnswerLocators(page: Page, kind: ObjectiveKindCase['kind']): Locator[] {
  if (kind === 'single_choice') {
    return [page.getByTestId('objective-option-opt_b').getByRole('radio')];
  }
  if (kind === 'multi_choice') {
    return [
      page.getByTestId('objective-option-opt_a').getByRole('checkbox'),
      page.getByTestId('objective-option-opt_b').getByRole('checkbox'),
    ];
  }
  if (kind === 'true_false') {
    return [page.getByTestId('objective-tf-true').getByRole('radio')];
  }
  return [page.getByTestId('objective-blank-b1').getByRole('textbox')];
}

async function expectObjectiveAnswered(page: Page, kind: ObjectiveKindCase['kind']): Promise<void> {
  if (kind === 'fill_blank') {
    await expect(page.getByTestId('objective-blank-b1').getByRole('textbox')).toHaveValue('4');
    return;
  }
  for (const locator of objectiveAnswerLocators(page, kind)) {
    await expect(locator).toBeChecked();
  }
}

async function expectObjectiveCleared(page: Page, kind: ObjectiveKindCase['kind']): Promise<void> {
  if (kind === 'fill_blank') {
    await expect(page.getByTestId('objective-blank-b1').getByRole('textbox')).toHaveValue('');
    return;
  }
  for (const locator of objectiveAnswerLocators(page, kind)) {
    await expect(locator).not.toBeChecked();
  }
}

async function createAssessment(
  actor: ApiActor,
  title: string,
  extra: Record<string, unknown> = {},
): Promise<string> {
  const now = Date.now();
  const response = await actor.request.post('/api/v1/assessments', {
    headers: actor.headers,
    data: {
      title,
      access_mode: 'public',
      starts_at: new Date(now - 60_000).toISOString(),
      ends_at: new Date(now + 3_600_000).toISOString(),
      duration_seconds: 3600,
      late_policy: 'reject',
      cooldown_seconds: 0,
      scoring_aggregation: 'best_score',
      during_assessment: 'full_feedback',
      after_assessment: 'full_feedback',
      ...extra,
    },
  });
  const text = await response.text();
  expect(response.status(), text).toBe(201);
  const body = JSON.parse(text) as { assessment: { id: string } };
  return body.assessment.id;
}

async function addAssessmentItem(
  actor: ApiActor,
  assessmentId: string,
  problemId: string,
  maxPoints = 100,
): Promise<string> {
  const response = await actor.request.post(`/api/v1/assessments/${assessmentId}/items`, {
    headers: actor.headers,
    data: { problem_id: problemId, ordinal: 1, max_points: maxPoints },
  });
  const text = await response.text();
  expect(response.status(), text).toBe(201);
  const body = JSON.parse(text) as { item: { id: string } };
  return body.item.id;
}

test.describe('Lifecycle and role access matrix', () => {
  test('draft -> collaborator publication -> replacement -> archive keeps access, pins, and report rights honest', async ({ browser, stack }) => {
    const suffix = randomUUID().slice(0, 8);
    const creatorName = `mx_creator_${suffix}`;
    const collaboratorName = `mx_collab_${suffix}`;
    const studentName = `mx_student_${suffix}`;
    const outsiderName = `mx_outsider_${suffix}`;
    const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
    const contexts: BrowserContext[] = [admin.context];
    try {
      const userIds = await importUsers(admin, stack, [
        { username: creatorName, global_role: 'instructor' },
        { username: collaboratorName, global_role: 'instructor' },
        { username: studentName, global_role: 'student' },
        { username: outsiderName, global_role: 'instructor' },
      ]);
      const creator = await apiLogin(browser, stack, creatorName, PASSWORD);
      const collaborator = await apiLogin(browser, stack, collaboratorName, PASSWORD);
      const student = await apiLogin(browser, stack, studentName, PASSWORD);
      const outsider = await apiLogin(browser, stack, outsiderName, PASSWORD);
      contexts.push(creator.context, collaborator.context, student.context, outsider.context);

      const title = `Lifecycle ${suffix}`;
      const problemId = await createProblem(creator, {
        title,
        statement_md: 'Original private prompt.',
        visibility: 'private',
        plugin_id: 'builtin.objective',
        plugin_version: '1.0.0',
        draft_config: {
          kind: 'single_choice',
          points: 10,
          options: [
            { option_id: 'opt_a', content_md: 'Alpha' },
            { option_id: 'opt_b', content_md: 'Beta' },
          ],
          answer_key: 'opt_b',
          explanation_md: 'SECRET_ORIGINAL_EXPLANATION',
        },
      });

      const problemUrl = `${stack.baseUrl}/api/v1/problems/${problemId}`;
      expect((await student.request.get(problemUrl)).status()).toBe(403);
      expect((await student.request.get(`${problemUrl}?view=solve`)).status()).toBe(403);
      expect((await outsider.request.get(problemUrl)).status()).toBe(403);
      expect((await collaborator.request.get(problemUrl)).status()).toBe(403);

      const unpublishedSolve = await creator.request.get(`${problemUrl}?view=solve`);
      expect(unpublishedSolve.status()).toBe(404);
      const unpublishedBody = await unpublishedSolve.json() as { error: { code: string } };
      expect(unpublishedBody.error.code).toBe('NO_PUBLISHED_REVISION');
      const creatorDraft = await creator.request.get(problemUrl);
      expect(creatorDraft.status()).toBe(200);
      const creatorDraftBody = await creatorDraft.json() as {
        problem: { draft_config: { answer_key: string } };
      };
      expect(creatorDraftBody.problem.draft_config.answer_key).toBe('opt_b');

      const grant = await creator.request.post(`${problemUrl}/maintainers`, {
        headers: creator.headers,
        data: { user_id: userIds[collaboratorName] },
      });
      expect(grant.status(), await grant.text()).toBe(201);
      expect((await collaborator.request.get(problemUrl)).status()).toBe(200);

      const edited = await collaborator.request.patch(problemUrl, {
        headers: collaborator.headers,
        data: { title: `${title} v1`, statement_md: 'Collaborated prompt.', visibility: 'public' },
      });
      expect(edited.status(), await edited.text()).toBe(200);
      const rev1 = await publishProblem(collaborator, problemId);

      const solve1 = await student.request.get(`${problemUrl}?view=solve`);
      expect(solve1.status()).toBe(200);
      const solve1Text = await solve1.text();
      expect(solve1Text).not.toMatch(
        /answer_key|explanation_md|draft_config|SECRET_ORIGINAL_EXPLANATION/,
      );
      const solve1Body = JSON.parse(solve1Text) as {
        problem: { latest_revision_id: string; latest_revision: { id: string; public_problem_config: { kind: string } } };
      };
      expect(solve1Body.problem.latest_revision.id).toBe(rev1);
      expect(solve1Body.problem.latest_revision.public_problem_config.kind).toBe('single_choice');

      const outsiderPatch = await outsider.request.patch(problemUrl, {
        headers: outsider.headers,
        data: { title: 'Hijacked' },
      });
      expect(outsiderPatch.status()).toBe(403);

      const submitted = await student.request.post(`${problemUrl}/submissions`, {
        headers: student.headers,
        data: {
          problem_revision_id: rev1,
          answer_payload: { schema_version: '1', content: { selected_option_id: 'opt_b' } },
        },
      });
      const submittedText = await submitted.text();
      expect(submitted.status(), submittedText).toBe(201);
      const submissionBody = JSON.parse(submittedText) as {
        submission: { id: string; problem_revision_id: string };
        evaluation: { id: string };
      };
      expect(submissionBody.submission.problem_revision_id).toBe(rev1);
      await expect.poll(async () => {
        const response = await student.request.get(
          `${stack.baseUrl}/api/v1/evaluations/${submissionBody.evaluation.id}`,
        );
        expect(response.status()).toBe(200);
        const body = await response.json() as { evaluation: { status: string } };
        return body.evaluation.status;
      }, { timeout: 30_000 }).toBe('Completed');

      const replacement = await creator.request.patch(problemUrl, {
        headers: creator.headers,
        data: {
          title: `${title} v2`,
          statement_md: 'Replacement prompt.',
          draft_config: {
            kind: 'single_choice',
            points: 10,
            options: [
              { option_id: 'opt_a', content_md: 'New Alpha' },
              { option_id: 'opt_b', content_md: 'New Beta' },
            ],
            answer_key: 'opt_a',
            explanation_md: 'SECRET_REPLACEMENT_EXPLANATION',
          },
        },
      });
      expect(replacement.status(), await replacement.text()).toBe(200);
      const rev2 = await publishProblem(creator, problemId);
      expect(rev2).not.toBe(rev1);

      const solve2 = await student.request.get(`${problemUrl}?view=solve`);
      const solve2Text = await solve2.text();
      expect(solve2.status()).toBe(200);
      expect(solve2Text).not.toMatch(/SECRET_|answer_key|draft_config/);
      const solve2Body = JSON.parse(solve2Text) as {
        problem: { latest_revision_id: string; latest_revision: { title: string; statement_md: string } };
      };
      expect(solve2Body.problem.latest_revision_id).toBe(rev2);
      expect(solve2Body.problem.latest_revision.title).toBe(`${title} v2`);
      expect(solve2Body.problem.latest_revision.statement_md).toBe('Replacement prompt.');

      const pinnedSubmission = await student.request.get(
        `${stack.baseUrl}/api/v1/submissions/${submissionBody.submission.id}`,
      );
      expect(pinnedSubmission.status()).toBe(200);
      const pinnedBody = await pinnedSubmission.json() as {
        submission: { problem_revision_id: string; answer_payload: { content: { selected_option_id: string } } };
      };
      expect(pinnedBody.submission.problem_revision_id).toBe(rev1);
      expect(pinnedBody.submission.answer_payload.content.selected_option_id).toBe('opt_b');

      expect((await collaborator.request.post(
        `${problemUrl}/revisions/${rev1}/archive`,
        { headers: collaborator.headers },
      )).status()).toBe(200);

      expect((await student.request.get(`${problemUrl}/revisions/${rev1}?view=solve`)).status()).toBe(404);
      expect((await student.request.get(`${problemUrl}/revisions/${rev1}`)).status()).toBe(404);
      expect((await student.request.get(
        `${stack.baseUrl}/api/v1/submissions/${submissionBody.submission.id}`,
      )).status()).toBe(200);
      const evaluations = await student.request.get(
        `${stack.baseUrl}/api/v1/submissions/${submissionBody.submission.id}/evaluations`,
      );
      expect(evaluations.status()).toBe(200);
      const evaluationsBody = await evaluations.json() as { evaluations: Array<{ id: string }> };
      expect(evaluationsBody.evaluations)
        .toEqual(expect.arrayContaining([expect.objectContaining({ id: submissionBody.evaluation.id })]));

      const solveAfterArchive = await student.request.get(`${problemUrl}?view=solve`);
      expect(solveAfterArchive.status()).toBe(200);
      const solveAfterArchiveBody = await solveAfterArchive.json() as {
        problem: { latest_revision_id: string };
      };
      expect(solveAfterArchiveBody.problem.latest_revision_id).toBe(rev2);
    } finally {
      for (const context of contexts) await context.close();
    }
  });
});

test.describe('Objective practice matrix', () => {
  for (const testCase of objectiveKindCases) {
    test(`${testCase.kind}: reload restores, explicit clear survives reload, and resubmission grades`, async ({ browser, stack }) => {
      const suffix = randomUUID().slice(0, 8);
      const studentName = `mx_obj_${suffix}`;
      const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
      await importUsers(admin, stack, [{ username: studentName, global_role: 'student' }]);
      const student = await uiLogin(browser, stack, studentName, PASSWORD);
      const contexts: BrowserContext[] = [admin.context, student.context];
      try {
        const problemId = await createProblem(admin, {
          title: `Objective ${testCase.kind} ${suffix}`,
          statement_md: testCase.statement,
          visibility: 'public',
          plugin_id: 'builtin.objective',
          plugin_version: '1.0.0',
          draft_config: testCase.config,
        });
        await publishProblem(admin, problemId);

        await student.page.goto(`${stack.baseUrl}/problems/${problemId}`, { waitUntil: 'domcontentloaded' });
        await expect(student.page.getByTestId('solve-layout-inline-sheet')).toBeVisible();
        await answerObjective(student.page, testCase.kind);
        await expectObjectiveAnswered(student.page, testCase.kind);

        await student.page.reload({ waitUntil: 'domcontentloaded' });
        await expect(student.page.getByTestId('widget-objective-item')).toBeVisible();
        await expectObjectiveAnswered(student.page, testCase.kind);

        await clearAnswer(student.page);
        await expectObjectiveCleared(student.page, testCase.kind);
        await student.page.reload({ waitUntil: 'domcontentloaded' });
        await expect(student.page.getByTestId('widget-objective-item')).toBeVisible();
        await expectObjectiveCleared(student.page, testCase.kind);

        await answerObjective(student.page, testCase.kind);
        await expect(student.page.getByTestId('submit-answer-button')).toBeEnabled();
        await student.page.getByTestId('submit-answer-button').click();
        await expect(student.page.getByTestId('subpage-report')).toBeVisible();
        await expect(student.page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
          timeout: 30_000,
        });
        await expect(student.page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);
      } finally {
        for (const context of contexts) await context.close();
      }
    });
  }
});

async function adjustCodingWorkspace(page: Page, problemId: string) {
  await page.setViewportSize({ width: 1440, height: 1050 });
  await page.goto('/problems/' + problemId, { waitUntil: 'domcontentloaded' });
  const editor = page.getByTestId('codemirror-container');
  const input = editor.getByRole('textbox');
  const separator = page.getByRole('separator', { name: /题面宽度|Statement width/ });
  await input.fill('int main() { return 42; }');
  await expect(page.getByTestId('submit-answer-button')).toBeInViewport({ ratio: 1 });
  await expect.poll(async () => (await editor.boundingBox())!.height).toBeGreaterThan(500);
  const before = (await editor.boundingBox())!.width;
  const grip = (await separator.boundingBox())!;
  await page.mouse.move(grip.x + grip.width / 2, grip.y + grip.height / 2);
  await page.mouse.down();
  await page.mouse.move(grip.x + 100, grip.y + grip.height / 2, { steps: 4 });
  await page.mouse.up();
  await expect.poll(async () => (await editor.boundingBox())!.width).toBeLessThan(before - 60);
  await expect(input).toBeFocused();
  const saved = (await separator.getAttribute('aria-valuenow'))!;
  await test.info().attach('coding-practice', { body: await page.screenshot(), contentType: 'image/png' });
  await page.getByRole('button', { name: '专注模式' }).click();
  await expect(page.getByTestId('account-menu')).toBeHidden();
  await expect(page.getByTestId('theme-toggle')).toBeHidden();
  expect(await page.evaluate(() => document.fullscreenElement === null)).toBe(true);
  await expect(input).toContainText('return 42;');
  await expect(separator).toHaveAttribute('aria-valuenow', saved);
  await expect(page.getByTestId('submit-answer-button')).toBeInViewport({ ratio: 1 });
  await input.press('Escape');
  const exit = page.getByRole('button', { name: '退出专注' });
  await expect(exit).toBeVisible();
  await exit.press('Escape');

  await input.focus();
  await page.setViewportSize({ width: 1000, height: 700 });
  await expect(separator).toBeHidden();
  await expect(input).toBeFocused();
  await expect(input).toContainText('return 42;');
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(1000);
  await page.setViewportSize({ width: 1120, height: 700 });
  await expect(separator).toBeVisible();
  const rail = page.getByRole('complementary', { name: 'Simulsys' });
  const label = rail.getByText('学习与作答');
  const splitX = (await separator.boundingBox())!.x;
  await rail.hover();
  await expect(label).toBeVisible();
  expect((await separator.boundingBox())!.x).toEqual(splitX);
  await editor.hover();
  await expect(label).toBeHidden();
  await expect(input).toBeFocused();
  await page.getByTestId('theme-toggle').click();
  await page.getByTestId('locale-toggle').click();
  await page.setViewportSize({ width: 1440, height: 720 });
  await expect(separator).toHaveAttribute('aria-valuenow', saved);
  await expect(page.getByTestId('submit-answer-button')).toBeInViewport({ ratio: 1 });
  await expect(input).toContainText('return 42;');
  await page.getByRole('checkbox', { name: 'Wrap lines' }).check();
  const line = '// ' + 'abcdefghij'.repeat(30);
  await input.fill(line);
  await expect.poll(async () => (await input.boundingBox())!.width).toBeLessThanOrEqual((await editor.boundingBox())!.width);
  await input.fill('int main() { return 42; }\n' + '// comment\n'.repeat(90));
  await expect(page.getByTestId('submit-answer-button')).toBeInViewport({ ratio: 1 });
  await expect(input).toBeFocused();
  return saved;
}

test.describe('Assessment entry type matrix', () => {
  for (const kind of ['code', 'plugin'] as const) {
    test(`${kind}: student starts an attempt, submits inside the assessment, and sees the report`, async ({ browser, stack }) => {
      const suffix = randomUUID().slice(0, 8);
      const studentName = `mx_assess_${suffix}`;
      const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
      await importUsers(admin, stack, [{ username: studentName, global_role: 'student' }]);
      const student = await uiLogin(browser, stack, studentName, PASSWORD);
      const contexts: BrowserContext[] = [admin.context, student.context];
      try {
        let problemId: string;
        if (kind === 'code') {
          problemId = await createProblem(admin, {
            title: `Assessment code ${suffix}`,
            statement_md: 'Print the single input token.',
            visibility: 'public',
            plugin_id: 'plugin.oi_coding',
            plugin_version: '1.0.0',
            draft_config: {
              judge_mode: 'standard',
              allowed_languages: ['cpp'],
              time_limit_ms: 1000,
              memory_limit_mb: 256,
              cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100, visibility: 'public' }],
            },
          });
          const upload = await admin.request.post(
            `${stack.baseUrl}/api/v1/problems/${problemId}/dataset?expected_draft_version=1`,
            {
              headers: { ...admin.headers, 'Content-Type': 'application/x-tar' },
              data: buildTarArchive({
                'dataset.json': '{"cases":[{"points":100}]}',
                'cases/1.in': 'hello\n',
                'cases/1.out': 'hello\n',
              }),
            },
          );
          expect(upload.status(), await upload.text()).toBe(201);
        } else {
          problemId = await createProblem(admin, {
            title: `Assessment plugin ${suffix}`,
            statement_md: 'Answer through the sandboxed plugin slot.',
            visibility: 'public',
            plugin_id: 'plugin.reference_slots',
            plugin_version: '1.0.0',
            draft_config: { prompt_note: 'Assessment plugin answer', max_points: 100 },
          });
        }
        await publishProblem(admin, problemId);
        const assessmentId = await createAssessment(admin, `Assessment ${kind} ${suffix}`);
        await addAssessmentItem(admin, assessmentId, problemId);
        const savedWidth = kind === 'code' ? await adjustCodingWorkspace(student.page, problemId) : null;


        await student.page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, {
          waitUntil: 'domcontentloaded',
        });
        const startResponse = student.page.waitForResponse(
          (response) => response.url().includes('/attempts') && response.request().method() === 'POST',
        );
        await student.page.getByTestId('start-attempt-btn').click();
        expect((await startResponse).status()).toBe(201);
        await expect(student.page.getByTestId('solve-layout-split')).toBeVisible();

        const separator = student.page.getByRole('separator', { name: /题面宽度|Statement width/ });
        if (kind === 'code') {
          await expect(separator).toHaveAttribute('aria-valuenow', savedWidth!);
          await expect(student.page.getByRole('checkbox', { name: 'Wrap lines' })).toBeChecked();
          await student.page.getByTestId('code-editor-language-select').selectOption('cpp');
          const editor = student.page.getByTestId('codemirror-container').locator('.cm-content');
          await editor.click();
          await editor.fill('int main() { return 0; }');
          await student.page.setViewportSize({ width: 1120, height: 700 });
          await expect(separator).toBeHidden();
          const panes = student.page.getByTestId('solve-layout-split').locator(':scope > section');
          const statement = (await panes.first().boundingBox())!;
          expect(statement.width).toBeGreaterThanOrEqual(360);
          expect((await panes.last().boundingBox())!.y).toBeGreaterThanOrEqual(statement.y + statement.height);
          await expect(editor).toBeFocused();
          await student.page.setViewportSize({ width: 1440, height: 720 });
          await expect(separator).toHaveAttribute('aria-valuenow', savedWidth!);
          await separator.press('Home');
          expect((await panes.first().boundingBox())!.width).toBeGreaterThanOrEqual(360);
          expect((await panes.last().boundingBox())!.width).toBeGreaterThanOrEqual(420);
          const min = await separator.getAttribute('aria-valuemin');
          await expect(separator).toHaveAttribute('aria-valuenow', min!);
          await expect(editor).toContainText('return 0;');
          await expect(student.page.getByTestId('assessment-submit-btn')).toBeInViewport({ ratio: 1 });
          await test.info().attach('coding-assessment', { body: await student.page.screenshot(), contentType: 'image/png' });
        } else {
          const frame = student.page.frameLocator('[data-testid="plugin-slot-iframe-answer_input"]');
          await frame.getByTestId('ref-answer-textarea').fill('Answered inside the assessment.');
          await separator.press('ArrowLeft');
          await expect(frame.getByTestId('ref-answer-textarea')).toHaveValue('Answered inside the assessment.');
          // Wait for the debounced sandbox change to reach the host before submitting.
          await expect.poll(() => student.page.evaluate(() =>
            Object.values(localStorage).some((value) => value.includes('Answered inside the assessment.')),
          )).toBe(true);
        }

        await expect(student.page.getByTestId('topbar-countdown-slot')).toBeVisible();
        await student.page.getByRole('button', { name: /专注模式|Focus mode/ }).click();
        await expect(student.page.getByRole('timer')).toBeInViewport();
        await expect(student.page.getByRole('heading', { name: `Assessment ${kind} ${suffix}`, exact: true })).toHaveCount(1);
        await expect(student.page.getByTestId('account-menu')).toBeHidden();
        if (kind === 'code') {
          await expect(student.page.getByTestId('public-constraints-panel')).toContainText('256 MB');
          await expect(student.page.getByTestId('codemirror-container')).toContainText('return 0;');
          await test.info().attach('focus-exam', { body: await student.page.screenshot(), contentType: 'image/png' });
        } else {
          const frame = student.page.frameLocator('[data-testid="plugin-slot-iframe-answer_input"]');
          await expect(frame.getByTestId('ref-answer-textarea')).toHaveValue('Answered inside the assessment.');
        }
        await expect(student.page.getByTestId('assessment-submit-btn')).toBeEnabled();
        await student.page.getByTestId('assessment-submit-btn').click();
        await expect(student.page.getByTestId('subpage-report')).toBeVisible();
        await expect(student.page.getByTestId('account-menu')).toBeVisible();
        await expect(student.page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
          timeout: 30_000,
        });
        await expect(student.page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);
        if (kind === 'code') {
          const frame = student.page.frameLocator('[data-testid="plugin-slot-iframe-report_viewer"]');
          const cases = frame.getByTestId('oi-standard-compact');
          await cases.locator('summary').press('Enter');
          await expect(cases.getByRole('row').filter({ hasText: 'Accepted' }).first()).toBeVisible();
          await expect(student.page.getByTestId('report-stages')).toHaveCount(0);
        }
      } finally {
        for (const context of contexts) await context.close();
      }
    });
  }
});

test('subjective authoring: stem only, automatic titles and responsive preview', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.goto(`${stack.baseUrl}/authoring/problems`);
  await page.getByTestId('authoring-new-problem-btn').click();
  await page.getByTestId('quick-create-card-builtin.subjective').click();
  const stem = page.getByRole('textbox', { name: /^(题干|Question stem)$/ });
  const title = page.getByRole('textbox', { name: /^(题目标题|Title)$/ });
  const publish = page.getByTestId('publish-revision-btn');
  await expect(stem).toBeVisible({ timeout: 5000 });
  await expect(page.getByTestId('problem-config-json-editor')).toHaveCount(0);
  async function publishDraft() {
    const published = page.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
    await publish.click();
    await page.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
    expect((await published).status()).toBe(201);
    await expect(publish).toBeEnabled();
  }
  await stem.fill('Explain osmosis.');
  await publishDraft();
  await expect(title).toHaveValue('Explain osmosis.');
  await stem.fill('  ');
  await expect(publish).toBeDisabled();
  await stem.fill('$$a^2 + b^2 = c^2$$');
  await expect(title).toHaveValue('');
  await expect(publish).toBeDisabled();
  await title.fill('Pythagoras');
  await publishDraft();
  await page.reload();
  await expect(title).toHaveValue('Pythagoras');
  await stem.fill('![Diagram](/images/a.png)\n\n**Describe** the [diagram](https://example.org).\n\nSecond paragraph');
  await expect(title).toHaveValue('Pythagoras');
  await page.getByRole('button', { name: /恢复自动标题|Restore automatic title/ }).click();
  await expect(title).toHaveValue('Describe the diagram.');
  await stem.fill('Explain **photosynthesis**.');
  await expect(title).toHaveValue('Explain photosynthesis.');
  await page.getByRole('button', { name: /工作台全屏|Full screen workspace/ }).click();
  await page.getByRole('button', { name: /退出工作台全屏|Exit full screen workspace/ }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: /考生预览|Student preview/ }).click();
  await expect(page.getByText('photosynthesis', { exact: true })).toBeVisible();
  await expect(stem).not.toBeVisible();
  await page.getByRole('button', { name: /编辑题目|Edit problem/ }).click();
  await expect(stem).toHaveValue('Explain **photosynthesis**.');
  await publishDraft();
  await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
  await expect(page.getByRole('spinbutton', { name: /整体满分|Holistic maximum/ })).toHaveValue('10');
});

test('lab report: author, rehearse, grade and revisit the same mixed group in practice and assessment', async ({ browser, stack }) => {
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const contexts = [admin.context];
  const instructor = unique('lab_teacher');
  const student = unique('lab_student');
  const grader = unique('lab_grader');
  async function signIn(username: string) {
    const actor = await uiLogin(browser, stack, username, PASSWORD);
    contexts.push(actor.context);
    return actor.page;
  }
  try {
    const ids = await importUsers(admin, stack, [
      { username: instructor, global_role: 'instructor' },
      { username: student, global_role: 'student' },
      { username: grader, global_role: 'student' },
    ]);
    const teacher = await signIn(instructor);
    const library = '/authoring/problems';
    const experiment = unique('Resistor');
    const attachment = {
      name: 'readings.png', mimeType: 'image/png', buffer: Buffer.from(
        'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64')
    };
    async function publish(button: string) {
      await teacher.getByTestId(button).click();
      const sent = teacher.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
      await teacher.getByRole('button', { name: '保存并发布' }).click();
      const result = await sent;
      expect(result.status(), await result.text()).toBe(201);
      return (await result.json()).revision;
    }
    // Distinct image content for student instructions, feedback and grader-only notes.
    async function illustrate(field: Locator, name: string, color: number) {
      const image = Buffer.from('R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==', 'base64');
      image[16] = color;
      const transfer = await teacher.evaluateHandle(({ bytes, name }) => {
        const data = new DataTransfer();
        data.items.add(new File([new Uint8Array(bytes)], name, { type: 'image/gif' }));
        return data;
      }, { bytes: [...image], name });
      await field.dispatchEvent('drop', { dataTransfer: transfer });
      await transfer.dispose();
      await expect(field).toHaveValue(/problem-image:/);
    }
    const stem = teacher.getByRole('textbox', { name: '题干', exact: true });
    const settings = teacher.getByRole('tab', { name: /作答设置/ });
    const grading = teacher.getByRole('tab', { name: /答案与评分/ });
    const maximum = teacher.getByRole('spinbutton', { name: /评分项满分/ });
    await teacher.goto(library);
    await teacher.getByTestId('authoring-new-problem-btn').click();
    await teacher.getByRole('button', { name: /实验报告题/ }).click();
    await stem.fill(experiment);
    await settings.click();
    await teacher.locator('summary').filter({ hasText: '作答要求' }).click();
    const instructions = teacher.getByRole('textbox', { name: /作答要求/ });
    await instructions.fill('记录电流。\n');
    await illustrate(instructions, 'circuit.gif', 32);
    const template = teacher.getByRole('textbox', { name: /作答模板/ });
    await expect(template).toHaveValue(/## 实验方法\s+## 实验结果\s+## 分析与结论/);
    await template.fill('## 接线方法\n\n## 实验结果\n\n## 分析与结论\n');
    await illustrate(template, 'table.gif', 64);
    await teacher.getByRole('radio', { name: '在线作答与附件' }).check();
    await teacher.getByRole('combobox', { name: /必填规则/ }).selectOption('both');
    await grading.click();
    for (const [i, value] of ['3', '4', '3'].entries()) await expect(maximum.nth(i)).toHaveValue(value);
    await teacher.getByRole('combobox', { name: /作答时公开/ }).selectOption('names');
    const reference = teacher.getByRole('textbox', { name: /参考答案/ });
    await reference.fill('恒压下电阻加倍，电流减半。\n');
    await illustrate(reference, 'solution.gif', 96);
    await teacher.getByRole('checkbox', { name: /自由练习提交后公开参考答案/ }).check();
    await teacher.getByRole('button', { name: /展开说明/ }).first().click();
    const notes = teacher.getByRole('textbox', { name: /分项给分说明/ });
    await notes.fill('教师专用接线图\n');
    await illustrate(notes, 'private.gif', 128);
    await teacher.getByRole('checkbox', { name: /启用评分档位/ }).first().check();
    await teacher.getByRole('textbox', { name: /判定标准/ }).first().fill('教师专用判定标准');
    await teacher.getByRole('button', { name: /复制档位/ }).click();
    for (const name of [/实验结果/, /分析与结论/]) await teacher.getByRole('checkbox', { name }).check();
    await expect(teacher.getByRole('region', { name: /换算预览/ })).toContainText('1.5 → 2');
    await teacher.getByRole('button', { name: /应用档位/ }).click();
    const source = await publish('publish-revision-btn');

    await teacher.goto(library);
    await teacher.getByTestId('authoring-new-problem-btn').click();
    await teacher.getByTestId('quick-create-problem-group').click();
    await teacher.getByTestId('group-title-input').fill('电学实验');
    await teacher.getByRole('button', { name: /题目属性|Problem properties/ }).click();
    await teacher.getByRole('combobox', { name: /^(可见性|Visibility)$/ }).selectOption('public');
    await teacher.getByRole('button', { name: /^(应用|Apply)$/ }).click();
    await teacher.getByTestId('open-library-picker-btn').click();
    await teacher.getByTestId('picker-item-' + source.problem_id).click();
    await teacher.getByTestId('picker-confirm-btn').click();
    await teacher.getByTestId('member-points-input-0').fill('25');
    const save = teacher.getByRole('button', { name: '保存行内子题' });
    await teacher.getByTestId('create-inline-btn-builtin.objective').click();
    await teacher.getByPlaceholder(/在此输入题干/).fill('电流单位是安培。');
    await teacher.getByRole('button', { name: /判断题/ }).click();
    await teacher.getByRole('button', { name: '正确', exact: true }).click();
    await save.click();
    await expect(save).toBeHidden();
    await teacher.getByTestId('create-inline-btn-builtin.subjective').click();
    await stem.fill('说明误差来源。');
    await settings.click();
    await teacher.getByRole('spinbutton', { name: /最少字数/ }).fill('4');
    await grading.click();
    await reference.fill('仪表内阻带来误差。\n');
    await illustrate(reference, 'meter.gif', 160);
    await teacher.getByRole('combobox', { name: '评分方式' }).selectOption('analytic');
    await teacher.getByRole('button', { name: /粘贴评分项/ }).click();
    await teacher.getByRole('textbox', { name: /表格内容/ }).fill('误差识别\t4\n改进建议\t1');
    await teacher.getByRole('button', { name: /替换评分项/ }).click();
    await teacher.getByRole('alertdialog').getByRole('button', { name: '替换评分项' }).click();
    await expect(maximum.last()).toHaveValue('1');
    await save.click();
    await expect(save).toBeHidden();
    await teacher.getByTestId('member-points-input-1').fill('10');
    await teacher.getByTestId('member-points-input-2').fill('5');
    await teacher.getByTestId('group-try-open').click();
    const trial = teacher.getByTestId('group-try-view');
    const report = trial.getByTestId(/^group-member-section-/).filter({ hasText: experiment });
    await expect(report.getByRole('img', { name: 'circuit.gif' })).toHaveJSProperty('naturalWidth', 1);
    await expect(report.getByTestId('markdown-editor-textarea')).toHaveValue(/接线方法/);
    await report.getByTestId('markdown-editor-textarea').fill('本地试答');
    await report.getByTestId('attachment-file-input').setInputFiles(attachment);
    await trial.getByTestId('objective-tf-true').getByRole('radio').check();
    await trial.getByTestId('markdown-editor-textarea').last().fill('仪表内阻');
    await expect(trial).not.toContainText(/教师专用|电流减半|误差识别/);
    await trial.getByTestId('group-try-grade').click();
    await expect(report).toContainText(attachment.name);
    await expect(report.getByRole('img', { name: 'private.gif' })).toHaveJSProperty('naturalWidth', 1);
    await report.getByRole('button', { name: /^满分 ·/ }).first().click();
    await report.getByRole('button', { name: /部分得分/ }).nth(1).click();
    await report.getByRole('button', { name: /^满分 ·/ }).last().click();
    await expect(trial.getByTestId('group-try-score')).toContainText('30 / 35');
    await trial.getByRole('button', { name: '下一道待评主观题' }).click();
    await trial.getByRole('spinbutton', { name: /误差识别/ }).fill('4');
    await trial.getByRole('spinbutton', { name: /改进建议/ }).fill('0');
    await expect(trial.getByTestId('group-try-score')).toContainText('34 / 40');
    await teacher.getByTestId('group-try-close').click();
    const group = await publish('group-publish-btn');
    const [lab, , reflection] = group.group_members;
    expect(lab.child_problem_revision_id).toBe(source.id);
    const groupURL = `/problems/${group.problem_id}`;
    await teacher.getByTestId('locale-toggle').click();
    await teacher.goto('/authoring/assessments');
    const create = teacher.getByRole('button', { name: 'New Assessment' });
    await create.click();
    await teacher.getByLabel('Title', { exact: true }).fill(experiment);
    await teacher.getByLabel('Personal Duration (seconds)').fill('3600');
    await teacher.getByLabel('During-Assessment Visibility').selectOption('full_feedback');
    const created = teacher.waitForResponse(r => r.url().endsWith('/assessments') && r.request().method() === 'POST');
    await create.last().click();
    const { assessment } = await (await created).json();
    const assessmentURL = `/assessments/${assessment.id}`;
    await teacher.goto('/authoring' + assessmentURL);
    await teacher.getByRole('button', { name: 'Items & Policy' }).click();
    await teacher.getByRole('button', { name: 'Add Item' }).click();
    await teacher.getByRole('combobox', { name: 'Problem', exact: true }).selectOption(group.problem_id);
    await teacher.getByLabel('Max Points').fill('40');
    await teacher.getByRole('button', { name: 'Add Item' }).click();
    await expect(teacher.getByText(/Subjective problems: 2 \(30 points\)/)).toBeVisible();
    await teacher.getByRole('button', { name: 'Members & Roles' }).click();
    await teacher.getByRole('button', { name: 'Grant Role' }).click();
    await teacher.getByLabel('User ID').fill(ids[grader]);
    await teacher.getByRole('combobox').selectOption('grader');
    await teacher.getByRole('dialog').getByRole('button', { name: 'Grant Role' }).click();
    await expect(teacher.getByRole('row').filter({ hasText: ids[grader] })).toContainText('Grader');

    const learner = await signIn(student);
    const banner = learner.getByTestId('group-member-status-pills');
    const feedback = learner.getByTestId('group-member-report-' + lab.member_id);
    const reflectionFeedback = learner.getByTestId('group-member-report-' + reflection.member_id);
    const privateContent = /教师专用|private\.gif|内部评分备注|本地试答/;
    async function submit(formal: boolean) {
      await learner.goto(formal ? assessmentURL : groupURL);
      if (formal) await startTimedAttempt(learner);
      const member = learner.getByTestId('group-member-section-' + lab.member_id);
      await expect(member.getByRole('listitem').filter({ hasText: '实验结果' })).toHaveText('实验结果');
      await expect(member.getByRole('img', { name: 'circuit.gif' })).toHaveJSProperty('naturalWidth', 1);
      await expect(learner.locator('body')).not.toContainText(/电流减半|误差识别|教师专用|本地试答/);
      const text = member.getByTestId('markdown-editor-textarea');
      await expect(text).toHaveValue(/接线方法/);
      await text.press('ControlOrMeta+End');
      await text.pressSequentially(formal ? ' Current fell from 2 A to 1 A.' : ' Practice measurements.');
      await member.getByTestId('attachment-file-input').setInputFiles(attachment);
      await expect(member.getByTestId('widget-attachment-uploader')).toContainText(attachment.name);
      await learner.getByTestId('objective-tf-true').getByRole('radio').check();
      await learner.getByTestId('group-member-section-' + reflection.member_id).getByTestId('markdown-editor-textarea')
        .fill(formal ? '内阻' : '测量存在读数误差');
      const sent = learner.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
      await learner.getByTestId('group-submit-btn').click();
      if (formal) {
        await expect(learner.getByRole('dialog')).toContainText('未达到最少字数');
        await learner.getByRole('button', { name: '确认提交整组' }).click();
      }
      const result = await sent;
      expect(result.status(), await result.text()).toBe(201);
      const { submission, evaluation } = await result.json();
      return { id: submission.id as string, evaluation: evaluation.id as string };
    }
    async function readReport(evaluation: string) {
      const response = await learner.request.get(`/api/v1/evaluations/${evaluation}`);
      expect(response.status()).toBe(200);
      const text = await response.text();
      expect(text).not.toMatch(privateContent);
      expect(text).not.toMatch(/grading_notes_md|internal_note|levels_enabled/);
      return text;
    }
    const practice = await submit(false);
    await expect(banner).toContainText('10 / 10');
    await expect(banner).toContainText(/自主对照范围.*30 分/);
    await expect(feedback).toContainText('Practice measurements.');
    await expect(feedback.getByRole('img', { name: 'solution.gif' })).toHaveJSProperty('naturalWidth', 1);
    await expect(reflectionFeedback).toContainText('参考答案暂未开放');
    await expect(reflectionFeedback).not.toContainText(/误差识别|仪表内阻带来误差/);
    await expect(reflectionFeedback.getByRole('img', { name: 'meter.gif' })).toHaveCount(0);
    await feedback.getByText('查看原题').click();
    await expect(feedback.getByRole('listitem').filter({ hasText: '实验结果' })).toHaveText('实验结果');
    await expect(feedback).not.toContainText(privateContent);
    await expect(feedback.getByRole('img', { name: 'private.gif' })).toHaveCount(0);
    const comparison = await readReport(practice.evaluation);
    expect(comparison).toContain('电流减半');
    expect(comparison).not.toMatch(/误差识别|仪表内阻带来误差|meter\.gif/);
    const submission = await submit(true);
    await expect(banner).toContainText('10 / 10');
    await expect(banner).toContainText('30 分');
    await expect(learner.getByTestId('report-score-value')).not.toContainText(/\d/);
    const reviewer = await signIn(grader);
    await reviewer.goto('/review?assessmentId=' + assessment.id);
    await reviewQueueEntry(reviewer, submission.id).click();
    await expect(reviewQueueEntry(reviewer, practice.id)).toHaveCount(0);
    await reviewer.getByTestId('review-member-tab-' + lab.member_id).click();
    await expect(reviewer.getByRole('img', { name: 'private.gif' })).toHaveJSProperty('naturalWidth', 1);
    const privatePicture = await reviewer.getByRole('img', { name: 'private.gif' }).getAttribute('src');
    expect((await learner.request.get(privatePicture!)).status()).toBe(403);
    await expect(reviewer.getByRole('img', { name: 'table.gif' })).toHaveJSProperty('naturalWidth', 1);
    await expect(reviewer.getByRole('link', { name: attachment.name })).toBeVisible();
    const comment = reviewer.getByRole('textbox', { name: /公开评语/ });
    await reviewer.getByRole('button', { name: '全部满分' }).click();
    await reviewer.getByRole('button', { name: /部分得分/ }).nth(1).click();
    await reviewer.getByRole('textbox', { name: /实验结果/ }).fill('补充误差范围。');
    await comment.fill('接线清楚。');
    await reviewer.getByRole('textbox', { name: /内部备注/ }).fill('内部评分备注');
    await reviewer.getByRole('button', { name: '工作台全屏' }).click();
    await reviewer.reload();
    await expect(reviewer.getByText('已恢复本地评分草稿')).toBeVisible();
    await expect(comment).toHaveValue('接线清楚。');
    await expect(reviewer.getByRole('spinbutton', { name: /实验结果/ })).toHaveValue('2');
    await expect(reviewer.getByText(/20 \/ 25/)).toBeVisible();
    await reviewer.getByRole('button', { name: '提交并继续' }).click();
    await expect(reviewer.getByText(/未达到最少字数/)).toBeVisible();
    await expect(reviewer.getByRole('link', { name: attachment.name })).toHaveCount(0);
    async function reopenReport() {
      await learner.goto(assessmentURL);
      await learner.getByTestId('subtab-submissions').click();
      await learner.getByRole('link', { name: /查看报告/ }).click();
    }
    await reopenReport();
    await expect(banner).toContainText('30 / 35');
    await expect(learner.getByTestId('report-score-value')).not.toContainText(/\d/);
    await reviewer.getByRole('spinbutton', { name: /误差识别/ }).fill('4');
    await reviewer.getByRole('spinbutton', { name: /改进建议/ }).fill('0');
    const reviewed = reviewer.waitForResponse(r => r.url().endsWith('/reviews') && r.request().method() === 'POST');
    await reviewer.getByTestId('submit-review-btn').click();
    expect((await reviewed).ok()).toBe(true);
    await reopenReport();
    await expect(banner).toContainText('34 / 40');
    await expect(learner.getByTestId('report-score-value')).toContainText('85%');
    await expect(feedback).toContainText('补充误差范围。');
    await expect(feedback).toContainText('接线清楚。');
    await expect(feedback).not.toContainText(privateContent);
    await expect(reflectionFeedback).toContainText('仪表内阻带来误差。');
    await expect(reflectionFeedback.getByRole('img', { name: 'meter.gif' })).toHaveJSProperty('naturalWidth', 1);
    await expect(feedback.getByRole('img', { name: 'solution.gif' })).toHaveJSProperty('naturalWidth', 1);
    const results = await readReport(submission.evaluation);
    expect(results).toContain('补充误差范围。');
    expect(results).toContain('仪表内阻带来误差。');
    await reviewer.goto(learner.url());
    const reviewMember = reviewer.getByTestId('review-member-btn-' + lab.member_id);
    await reviewMember.click();
    const overrideScore = reviewer.getByRole('dialog').getByRole('spinbutton');
    await overrideScore.fill('6');
    await reviewer.getByTestId('member-review-submit-btn').click();
    const override = reviewer.getByRole('alertdialog', { name: '事后人工改分' });
    await expect(override).toContainText(submission.id);
    await expect(override).toContainText(lab.member_id);
    await expect(override).toContainText(/内部得分.*6 \/ 10.*换算得分.*15 \/ 25/);
    await reviewer.keyboard.press('Escape');
    await expect(overrideScore).toHaveValue('6');
    await reviewer.keyboard.press('Escape');
    await reviewer.getByRole('alertdialog').getByRole('button', { name: '放弃修改' }).click();
    await expect(reviewMember).toBeFocused();
    await teacher.getByRole('button', { name: 'Gradebook & Rejudge' }).click();
    const record = teacher.getByRole('row').filter({ hasText: ids[student] }).filter({ hasText: '34.00' });
    await expect(record.getByRole('cell').last()).toHaveText('1');
    await teacher.goto('/authoring' + groupURL);
    const draftTitle = teacher.getByTestId('group-title-input');
    await draftTitle.fill('下学期电学实验');
    await teacher.getByRole('button', { name: /Revisions/ }).click();
    await teacher.getByRole('button', { name: 'Archive', exact: true }).click();
    await teacher.getByRole('alertdialog', { name: 'Archive · v1' }).getByRole('button', { name: 'Archive' }).click();
    await expect(teacher.getByText('Archived', { exact: true })).toBeVisible();
    await expect(teacher.getByTestId('group-publish-status')).toHaveText('Archived v1');
    await expect(draftTitle).toHaveValue('下学期电学实验');
    await learner.setViewportSize({ width: 390, height: 844 });
    await learner.goto('/submissions');
    const row = learner.getByTestId('submissions-table').getByRole('row').filter({ has: learner.getByTitle(practice.id, { exact: true }) });
    await row.getByRole('link', { name: '查看报告' }).click();
    await expect(learner.getByTestId('subtab-solve')).toBeDisabled();
    await expect(feedback).toContainText('Practice measurements.');
    await expect(feedback.getByRole('link', { name: attachment.name })).toBeVisible();
    for (const name of ['solution.gif', 'table.gif']) await expect(feedback.getByRole('img', { name })).toHaveJSProperty('naturalWidth', 1);
    await expect(reflectionFeedback).toContainText('参考答案暂未开放');
    await expect(reflectionFeedback.getByRole('img', { name: 'meter.gif' })).toHaveCount(0);
    await expect(feedback).not.toContainText(privateContent);
    await expect(banner).toContainText('10 / 10');
  } finally {
    await Promise.all(contexts.map(context => context.close()));
  }
});

test('staff dashboard: a student can study, grade, manage and maintain only assigned resources', async ({ browser, page, stack }, info) => {
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const contexts = [admin.context];
  const teacher = unique('instructor');
  const ta = unique('assistant');
  const student = unique('learner');
  try {
    const ids = await importUsers(admin, stack, [
      { username: teacher, global_role: 'instructor' },
      { username: ta, global_role: 'student' },
      { username: student, global_role: 'student' },
    ]);
    const owner = await apiLogin(browser, stack, teacher, PASSWORD);
    contexts.push(owner.context);
    const essay = await createProblem(owner, {
      title: '水循环的主要过程', statement_md: '简述水循环的主要过程。', visibility: 'private',
      plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
      draft_config: { answer_mode: 'online', manual_grading: { mode: 'holistic', max_points: 10 } },
    });
    await publishProblem(owner, essay);
    const exam = await createAssessment(owner, '环境科学 · 实验报告');
    const seminar = await createAssessment(owner, '地球科学 · 研讨课');
    const quiz = await createAssessment(owner, '自然地理 · 随堂测验');
    await addAssessmentItem(owner, exam, essay);
    await addAssessmentItem(owner, quiz, essay);
    const draft = await createProblem(owner, {
      title: '地表径流与地下径流', statement_md: '比较两种径流的特点。', visibility: 'private',
      plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
    });
    const maintainers = '/api/v1/problems/' + draft + '/maintainers';
    const grant = await owner.request.post(maintainers, { headers: owner.headers, data: { user_id: ids[ta] } });
    expect(grant.status()).toBe(201);
    for (const [id, role] of [[exam, 'grader'], [seminar, 'manager']]) {
      const res = await owner.request.post('/api/v1/assessments/' + id + '/members', {
        headers: owner.headers, data: { user_id: ids[ta], role },
      });
      expect(res.status()).toBe(201);
    }
    const learner = await uiLogin(browser, stack, student, PASSWORD);
    contexts.push(learner.context);
    await learner.page.goto('/assessments/' + exam);
    await startTimedAttempt(learner.page);
    await learner.page.getByTestId('markdown-editor-textarea').fill('蒸发、凝结、降水与径流。');
    await learner.page.getByTestId('assessment-submit-btn').click();
    await expect(learner.page.getByTestId('report-status-value')).toContainText(/待人工评阅|待评阅/);

    await page.setViewportSize({ width: 1120, height: 640 });
    await loginViaUI(page, stack.baseUrl, ta, PASSWORD);
    await page.goto(stack.baseUrl + '/assessments/' + quiz);
    await startTimedAttempt(page);
    await page.getByRole('complementary').getByRole('link', { name: '工作台' }).click();
    const main = page.getByRole('main');
    await expect(main.getByRole('row').first()).toContainText('自然地理');
    const reviews = main.getByRole('region', { name: '待评阅列表' });
    await expect(reviews.getByRole('row').filter({ hasText: '实验报告' })).toContainText('1 份待评阅');
    await expect(reviews.getByRole('link')).toHaveAttribute('href', '/review?assessmentId=' + exam);
    await expect(reviews).not.toContainText('研讨课');
    await expect(main.getByRole('link', { name: /地表径流/ })).toBeVisible();
    await page.mouse.move(50, 40);
    await page.screenshot({ path: info.outputPath('alpha-07-assistant-zh.png'), animations: 'disabled', fullPage: true });
    await main.getByText('1 份待评阅').click();
    await expect(page.getByText('蒸发、凝结、降水与径流。')).toBeVisible();
    await page.goto(stack.baseUrl);
    await main.getByRole('link', { name: /地表径流/ }).press('Enter');
    await expect(main.getByRole('button', { name: '保存草稿' })).toBeVisible();
    const revoke = await owner.request.delete(maintainers + '/' + ids[ta], { headers: owner.headers });
    expect(revoke.status()).toBe(200);
    await page.reload();
    await expect(main.getByRole('heading', { name: '页面不可用' })).toBeVisible();
    await expect(main.getByText(/地表径流/)).toHaveCount(0);

    const instructor = await owner.context.newPage();
    await instructor.setViewportSize({ width: 1440, height: 850 });
    await instructor.goto('/');
    await instructor.getByTestId('theme-toggle').click();
    await instructor.getByTestId('locale-toggle').click();
    await expect(instructor.getByRole('region', { name: 'Recently edited problems' }).getByRole('row').first()).toContainText('地表径流');
    await expect(instructor.getByRole('link', { name: 'Manage assessments' })).toBeVisible();
    await instructor.mouse.move(50, 40);
    await instructor.screenshot({ path: info.outputPath('alpha-07-teacher-en.png'), animations: 'disabled' });

    const ops = await admin.context.newPage();
    const gate = await createNetworkGate(ops, '**/api/v1/admin/ops/status', { times: 1 });
    await ops.goto('/');
    await gate.abort();
    const alerts = ops.getByRole('region', { name: '当前告警' });
    await expect(alerts.getByRole('alert')).toBeVisible();
    await expect(ops.getByRole('link', { name: '全局评阅' })).toHaveAttribute('href', '/review');
    await expect(ops.getByRole('region', { name: '待评阅列表' })).not.toContainText('环境科学');
    await gate.dispose();
    await alerts.getByRole('button', { name: '重试' }).click();
    await expect(alerts.getByRole('alert')).toHaveCount(0);
    await expect(alerts.getByRole('status')).toHaveCount(0);
    await alerts.getByRole('link', { name: '运维监控' }).click();
    await expect(ops.getByRole('button', { name: stack.nodeName })).toBeVisible();
  } finally {
    await Promise.all(contexts.map(context => context.close()));
  }
});

test('command palette: staff shortcuts open forms without creating resources', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const writes: string[] = [];
  page.on('request', request => {
    if (request.method() === 'POST') writes.push(new URL(request.url()).pathname);
  });
  for (const name of ['新建题目', '新建测评活动']) {
    await page.getByRole('button', { name: '快速查找' }).click();
    await page.getByRole('option', { name }).click();
    const form = page.getByRole('dialog', { name });
    await expect(form).toBeVisible({ timeout: 3000 });
    await page.keyboard.press('Escape');
    await expect(form).toHaveCount(0);
  }
  expect(writes).toEqual([]);
});
test('command palette: authorized recents, account changes and timed attempts', async ({ browser, page, stack }, info) => {
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const student = unique('mx_keys');
  const other = unique('mx_shared');
  try {
    const ids = await importUsers(admin, stack, [student, other].map(username => ({ username, global_role: 'student' })));
    const title = '力学 · 动量守恒';
    const problem = await createProblem(admin, {
      title, statement_md: objectiveKindCases[0].statement, visibility: 'public',
      plugin_id: 'builtin.objective', plugin_version: '1.0.0', draft_config: objectiveKindCases[0].config,
    });
    await publishProblem(admin, problem);
    const exam = await createAssessment(admin, '力学 · 阶段测验');
    const workshopTitle = '力学 · 研讨课';
    const workshop = await createAssessment(admin, workshopTitle, { access_mode: 'roster_only', duration_seconds: null });
    await addAssessmentItem(admin, exam, problem);
    await addAssessmentItem(admin, workshop, problem);
    const members = '/api/v1/assessments/' + workshop + '/members';
    expect((await admin.request.post(members, {
      headers: admin.headers, data: { user_id: ids[student], role: 'participant' },
    })).status()).toBe(201);
    await page.setViewportSize({ width: 1120, height: 640 });
    await loginViaUI(page, stack.baseUrl, student, PASSWORD);
    const field = page.getByRole('combobox');
    const options = page.getByRole('option');
    await page.keyboard.press('Control+k');
    await field.fill('力学');
    await expect(options.filter({ hasText: title })).toBeVisible();
    await page.screenshot({ path: info.outputPath('commands-light-zh.png'), animations: 'disabled' });
    await options.filter({ hasText: title }).click();
    await expect(page.getByRole('heading', { name: title })).toBeVisible();
    await page.keyboard.press('Control+k');
    await field.fill(workshopTitle);
    await expect(options.filter({ hasText: workshopTitle })).toHaveAttribute('aria-selected', 'true');
    await field.press('Enter');
    await expect(page).toHaveURL(`${stack.baseUrl}/assessments/${workshop}`);
    await expect(page.getByTestId('start-attempt-btn')).toBeVisible();
    await startTimedAttempt(page);
    await expect(page.getByRole('button', { name: '快速查找' })).toBeVisible({ timeout: 3000 });
    await page.getByRole('complementary').getByRole('link', { name: '工作台' }).click();
    await expect(page.getByRole('heading', { name: '工作台' })).toBeVisible();
    await page.keyboard.press('Control+k');
    await expect(options.first()).toContainText(workshopTitle);
    await expect(options.nth(1)).toContainText(title);
    await field.press('Escape');
    expect((await admin.request.delete(members + '/' + ids[student] + '?role=participant', { headers: admin.headers })).status()).toBe(204);
    await page.setViewportSize({ width: 1440, height: 850 });
    await page.getByRole('complementary').getByRole('link', { name: '题库' }).click();
    await page.getByTestId('locale-toggle').click();
    await page.getByTestId('theme-toggle').click();
    await page.getByRole('button', { name: 'Quick search' }).click();
    await expect(options.first()).toContainText(title);
    await expect(options.filter({ hasText: workshopTitle })).toHaveCount(0);
    await page.screenshot({ path: info.outputPath('commands-dark-en.png'), animations: 'disabled' });
    await field.press('Escape');
    await logoutViaUI(page);
    await loginViaUI(page, stack.baseUrl, other, PASSWORD);
    await page.keyboard.press('Control+k');
    await expect(page.getByRole('listbox')).toHaveAttribute('aria-busy', 'false');
    await expect(options.filter({ hasText: title })).toHaveCount(0);
    await field.fill('阶段测验');
    await options.filter({ hasText: '阶段测验' }).click();
    await startTimedAttempt(page);
    await expect(page.getByTestId('topbar-countdown-slot')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Quick search' })).toHaveCount(0);
    await page.keyboard.press('Control+k');
    await expect(field).toHaveCount(0);
    const gate = await createNetworkGate(page, url => url.pathname === '/api/v1/assessments/' + exam, { times: 1 });
    try {
      await page.reload();
      const held = await gate.waitForRequest();
      await page.keyboard.press('Control+k');
      await expect(field).toBeFocused();
      await held.release();
      await expect(page.getByTestId('topbar-countdown-slot')).toBeVisible();
      await expect(field).toHaveCount(0);
    } finally {
      await gate.dispose();
    }
    await page.getByRole('complementary').getByRole('link', { name: 'Dashboard' }).click();
    await expect(page.getByRole('button', { name: 'Quick search' })).toBeVisible();
  } finally {
    await admin.context.close();
  }
});

test('desktop practice: recover a catalog search and reopen the same report across lists', async ({ browser, page, stack }, info) => {
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const username = unique('mx_practice');
  try {
    await importUsers(admin, stack, [{ username, global_role: 'student' }]);
    const title = '离散数学 · 素数集合';
    for (const [name, question] of [[title, objectiveKindCases[1]], ['离散数学 · 集合运算', objectiveKindCases[3]]] as const) {
      const problem = await createProblem(admin, {
        title: name, statement_md: question.statement, visibility: 'public',
        plugin_id: 'builtin.objective', plugin_version: '1.0.0', draft_config: question.config,
      });
      await publishProblem(admin, problem);
    }
    await page.setViewportSize({ width: 1120, height: 600 });
    await loginViaUI(page, stack.baseUrl, username, PASSWORD);
    await page.getByRole('link', { name: '浏览题库' }).press('Enter');
    const search = page.getByRole('searchbox');
    const gate = await createNetworkGate(page, url => url.pathname === '/api/v1/problems' && url.searchParams.get('q') === '离散数学', { times: 1 });
    try {
      await search.fill('离散数学');
      await gate.abort();
      await page.getByRole('alert').getByRole('button', { name: '重试' }).click();
    } finally {
      await gate.dispose();
    }
    await expect(search).toHaveValue('离散数学');
    const row = page.getByRole('row').filter({ hasText: title });
    await row.getByRole('cell').last().click();
    await expect(page.getByRole('heading', { name: title })).toBeVisible();
    await answerObjective(page, 'multi_choice');
    const submit = page.getByTestId('submit-answer-button');
    await expect(submit).toBeInViewport();
    await submit.press('Enter');
    const score = page.getByTestId('report-score-value');
    await expect(score).toContainText('100%');
    const report = page.url();
    const main = page.getByRole('main');
    await expect(main).not.toContainText(/builtin\.|plugin\.|rev-\d|staged_dag/, { timeout: 1000 });
    await page.getByRole('link', { name: '返回题库' }).click();
    await expect(row).toContainText('通过');
    await expect(search).toHaveValue('离散数学');
    await expect(page.getByRole('link', { name: '离散数学 · 集合运算' })).toBeVisible();
    await page.mouse.move(20, 20);
    await page.screenshot({ path: info.outputPath('alpha-13-catalog-zh.png'), animations: 'disabled' });
    await row.getByRole('link', { name: title }).press('Enter');
    await page.getByTestId('subtab-submissions').click();
    const history = page.getByTestId('subpage-submissions');
    const link = history.getByRole('link', { name: '查看报告' });
    await expect(link).toHaveAttribute('href', report.slice(stack.baseUrl.length));
    const popup = page.context().waitForEvent('page');
    await history.getByRole('cell', { name: '100%' }).click({ modifiers: ['Control'] });
    const copy = await popup;
    await expect(copy.getByTestId('report-score-value')).toContainText('100%');
    await copy.close();
    await link.press('Enter');
    await expect(page).toHaveURL(report);
    await page.getByTestId('locale-toggle').click();
    await page.getByTestId('theme-toggle').click();
    await expect(page.getByTestId('report-verdict-value')).toHaveText('Accepted');
    await expect(score).toBeInViewport();
    await expect(main).not.toContainText(/builtin\.|plugin\.|rev-\d|staged_dag/);
    await page.setViewportSize({ width: 1440, height: 850 });
    await page.screenshot({ path: info.outputPath('alpha-13-report-en.png'), animations: 'disabled' });
    await page.keyboard.press('Meta+k');
    const query = page.getByRole('dialog').getByRole('combobox');
    await query.fill('My Submissions');
    await expect(page.getByRole('option', { name: 'My Submissions' })).toBeVisible();
    await query.press('Enter');
    const submissions = page.getByTestId('submissions-table');
    await submissions.getByRole('link', { name: title }).click();
    await expect(submit).toBeVisible();
    await page.goBack();
    await submissions.getByRole('cell', { name: '100%' }).click();
    await expect(page).toHaveURL(report);
    await expect(score).toContainText('100%');
  } finally {
    await admin.context.close();
  }
});
test('learner dashboard: resume a timed attempt, hand in and open released feedback', async ({ browser, page, stack }, info) => {
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const username = unique('mx_home');
  try {
    const ids = await importUsers(admin, stack, [{ username, global_role: 'student' }]);
    const problem = await createProblem(admin, {
      title: '电路分析 · 节点电压法', statement_md: objectiveKindCases[0].statement, visibility: 'public',
      plugin_id: 'builtin.objective', plugin_version: '1.0.0', draft_config: objectiveKindCases[0].config,
    });
    await publishProblem(admin, problem);
    const examTitle = '电路基础 · 随堂测验';
    const assignedTitle = '第二周作业 · 线性电路';
    const exam = await createAssessment(admin, examTitle, { duration_seconds: 1800 });
    const assigned = await createAssessment(admin, assignedTitle, { access_mode: 'roster_only', duration_seconds: null });
    for (const id of [exam, assigned]) await addAssessmentItem(admin, id, problem);
    const grant = await admin.request.post('/api/v1/assessments/' + assigned + '/members', {
      headers: admin.headers, data: { user_id: ids[username], role: 'participant' },
    });
    expect(grant.status()).toBe(201);
    await page.setViewportSize({ width: 1120, height: 640 });
    await loginViaUI(page, stack.baseUrl, username, PASSWORD);
    const tasks = page.getByRole('region', { name: '待办测评' });
    await expect(tasks.getByRole('link', { name: assignedTitle })).toBeVisible();
    await expect(tasks.getByText(examTitle)).toHaveCount(0);
    await page.goto(stack.baseUrl + '/problems/' + problem);
    await answerObjective(page, 'single_choice');
    await page.getByTestId('submit-answer-button').click();
    await expect(page.getByTestId('report-verdict-value')).toContainText('通过');
    await page.goto(stack.baseUrl + '/assessments/' + exam);
    await startTimedAttempt(page);
    const dashboard = page.getByRole('complementary').getByRole('link', { name: /工作台|Dashboard/ });
    await dashboard.click();
    await expect(tasks.getByRole('row').first()).toContainText(examTitle);
    await expect(page.getByRole('region', { name: '最近反馈' })).toContainText('100%');
    await expect(page.getByRole('region', { name: '继续练习' })).toContainText('节点电压法');
    await page.mouse.move(520, 520);
    await page.screenshot({ path: info.outputPath('home-light-zh.png'), animations: 'disabled' });
    await page.setViewportSize({ width: 1440, height: 850 });
    await expect(page.getByRole('navigation', { name: '面包屑' })).toHaveText('工作台');
    await page.getByTestId('locale-toggle').click();
    await page.getByTestId('theme-toggle').click();
    await expect(page.getByRole('heading', { name: 'Pending assessments' })).toBeVisible();
    await page.mouse.move(520, 520);
    await page.screenshot({ path: info.outputPath('home-dark-en.png'), animations: 'disabled' });
    await page.getByRole('timer').click();
    await expect(page.getByRole('navigation', { name: 'Breadcrumb' })).toContainText(examTitle);
    await answerObjective(page, 'single_choice');
    await page.getByTestId('assessment-submit-btn').click();
    await expect(page.getByTestId('report-verdict-value')).toContainText('Accepted');
    await dashboard.click();
    await expect(page.getByRole('region', { name: 'Pending assessments' }).getByRole('row')).toHaveCount(1);
    const feedback = page.getByRole('region', { name: 'Recent feedback' });
    await feedback.getByRole('link', { name: examTitle }).click();
    await expect(page.getByTestId('report-verdict-value')).toContainText('Accepted');
  } finally {
    await admin.context.close();
  }
});

test('collaboration links: login restores a specific review member, management stays scoped and revocation wins', async ({ browser, stack }) => {
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const ta = unique('mx_ta');
  const learner = unique('mx_learner');
  const context = await browser.newContext({ baseURL: stack.baseUrl, viewport: { width: 1120, height: 720 } });
  const contexts = [admin.context, context];
  try {
    const ids = await importUsers(admin, stack, [ta, learner].map(username => ({ username, global_role: 'student' })));
    const group = await createProblem(admin, {
      title: unique('Proofs'), statement_md: 'Prove each claim.', visibility: 'public', problem_kind: 'group',
    });
    const inline = await admin.request.post(`/api/v1/problems/${group}/group/inline-members`, {
      headers: admin.headers, data: {
        expected_draft_version: 1, items: ['first', 'second'].map(member_id => ({
          member_id, title: member_id, statement_md: 'Explain the ' + member_id + ' claim.',
          plugin_id: 'builtin.subjective', plugin_version: '1.0.0', points: 50,
          draft_config: { answer_mode: 'online', manual_grading: { mode: 'holistic', max_points: 10 } },
        }))
      },
    });
    expect(inline.status(), await inline.text()).toBe(201);
    await publishProblem(admin, group);
    const exam = await createAssessment(admin, 'Review seminar');
    const managed = await createAssessment(admin, 'Managed seminar');
    await addAssessmentItem(admin, exam, group);
    const members = (id: string) => `/api/v1/assessments/${id}/members`;
    const grant = async (id: string, role: string) => {
      const result = await admin.request.post(members(id), { headers: admin.headers, data: { user_id: ids[ta], role } });
      expect(result.status(), await result.text()).toBe(201);
    };
    await grant(exam, 'grader');
    const student = await uiLogin(browser, stack, learner, PASSWORD);
    contexts.push(student.context);
    await student.page.goto('/assessments/' + exam);
    await startTimedAttempt(student.page);
    for (const id of ['first', 'second']) {
      await student.page.getByTestId('group-member-section-' + id).getByTestId('markdown-editor-textarea').fill('Proof for the ' + id + ' claim');
    }
    const submitted = student.page.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await student.page.getByTestId('group-submit-btn').click();
    const { submission } = await (await submitted).json();
    await expect(student.page.getByTestId('group-member-status-pills')).toBeVisible();

    const page = await context.newPage();
    const target = `/review?assessmentId=${exam}&submissionId=${submission.id}&memberId=second#group-report-member-second`;
    await page.goto(target);
    await page.locator('#login-username').fill(ta);
    await page.locator('#login-password').fill(PASSWORD);
    await page.locator('form button[type="submit"]').click();
    await expect(page.getByTestId('review-target-member-banner')).toContainText('second');
    await expect(page).toHaveURL(stack.baseUrl + target);
    await expect(page.getByText('Proof for the second claim')).toBeVisible();
    await expect(page.getByTestId('group-member-report-second')).toBeInViewport({ timeout: 3000 });
    const sidebar = page.getByRole('complementary');
    await expect(sidebar.getByRole('link', { name: '人工评阅', exact: true })).toBeVisible();
    await expect(sidebar.getByRole('link', { name: '活动管理' })).toHaveCount(0);
    await grant(managed, 'manager');
    await page.goto('/authoring/assessments');
    await expect(page.getByText('Managed seminar')).toBeVisible();
    await expect(page.getByText('Review seminar')).toHaveCount(0);
    await expect(page.getByRole('button', { name: '新建测评活动' })).toHaveCount(0);
    await page.getByRole('link', { name: 'Managed seminar' }).click();
    await expect(page.getByRole('button', { name: '成员与角色' })).toBeVisible();
    await expect(page.getByTestId('start-attempt-btn')).toHaveCount(0);
    const settings = page.getByRole('button', { name: '活动设置' });
    await settings.click();
    const shuffle = page.getByLabel('打乱题组成员顺序');
    await shuffle.check();
    await page.keyboard.press('Escape');
    await page.getByRole('alertdialog').getByRole('button', { name: '取消' }).click();
    await expect(shuffle).toBeChecked();
    await shuffle.press('Control+s');
    await expect(page.getByText('打乱策略已保存')).toBeVisible();
    await expect(settings).toBeFocused();
    await page.reload();
    await settings.click();
    await expect(shuffle).toBeChecked();
    await page.keyboard.press('Escape');
    await page.getByTestId('locale-toggle').click();
    await page.getByTestId('theme-toggle').click();
    await page.getByRole('button', { name: 'Add Item' }).click();
    await page.getByRole('combobox', { name: 'Problem', exact: true }).selectOption(group);
    await page.getByLabel('Max Points').fill('20');
    await page.screenshot({ path: test.info().outputPath('alpha-10-assessment-sheet.png') });
    await page.getByRole('dialog').getByRole('button', { name: 'Add Item' }).click();
    await expect(page.getByRole('button', { name: /Proofs/ })).toBeVisible();
    await page.getByRole('button', { name: 'Close Assessment' }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click();
    await expect(page.getByRole('button', { name: 'Close Assessment' })).toBeFocused();
    await page.getByTestId('locale-toggle').click();
    await page.goto('/authoring/assessments/' + exam);
    await expect(page.getByRole('heading', { name: '页面不可用' })).toBeVisible();
    const revoked = await admin.request.delete(members(exam) + '/' + ids[ta] + '?role=grader', { headers: admin.headers });
    expect(revoked.status()).toBe(204);
    await page.goto(target);
    await expect(page.getByRole('heading', { name: '页面不可用' })).toBeVisible();
    await expect(page.getByText('Proof for the second claim')).toHaveCount(0);
    await page.getByRole('link', { name: '返回首页' }).click();
    await expect(page).toHaveURL(stack.baseUrl + '/');
    await expect(page.getByRole('heading', { name: '工作台' })).toBeVisible();
  } finally {
    await Promise.all(contexts.map(ctx => ctx.close()));
  }
});

test('continuous review: recover a partial rubric, continue after success and stop on a competing review', async ({ browser, stack }) => {
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const contexts = [admin.context];
  const teacher = unique('mx_manager');
  const students = [unique('mx_first'), unique('mx_second')];
  try {
    await importUsers(admin, stack, [
      { username: teacher, global_role: 'instructor' },
      ...students.map(username => ({ username, global_role: 'student' as const })),
    ]);
    const manager = await apiLogin(browser, stack, teacher, PASSWORD);
    contexts.push(manager.context);
    const problem = await createProblem(manager, {
      title: unique('mx_review'), statement_md: 'Explain the water cycle.', visibility: 'public',
      plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
      draft_config: {
        answer_mode: 'online', answer_instructions_md: 'Name each phase.', min_words: 3,
        manual_grading: {
          mode: 'analytic', reference_answer_md: 'Evaporation and condensation.', grading_notes_md: 'Private cycle notes.',
          rubric: [{ id: 'a', label: 'Accuracy', max_points: 4 }, { id: 'b', label: 'Reasoning', max_points: 6 }],
        },
      },
    });
    await publishProblem(manager, problem);
    const assessment = await createAssessment(manager, unique('mx_hydrology'));
    await addAssessmentItem(manager, assessment, problem, 25);
    const answers = ['Rain falls', 'Clouds form and rain falls'];
    const essays: { exam: Page; id: string; run: string }[] = [];
    for (const [index, student] of students.entries()) {
      const learner = await uiLogin(browser, stack, student, PASSWORD);
      contexts.push(learner.context);
      const exam = learner.page;
      await exam.goto(`/assessments/${assessment}`);
      await exam.getByTestId('start-attempt-btn').click();
      await expect(exam.getByTestId('start-attempt-btn')).toHaveCount(0);
      await expect(exam.getByTestId('assessment-submit-btn')).toBeEnabled();
      await exam.getByTestId('markdown-editor-textarea').fill(answers[index]);
      const sent = exam.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
      await exam.getByTestId('assessment-submit-btn').click();
      if (!index) await exam.getByRole('button', { name: /仍然提交|Submit anyway/ }).click();
      const { submission, evaluation } = await (await sent).json();
      await expect(exam.getByTestId('report-status-value')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
      essays.push({ exam, id: submission.id, run: evaluation.id });
    }
    const reviewer = await uiLogin(browser, stack, teacher, PASSWORD);
    contexts.push(reviewer.context);
    const page = reviewer.page;
    const review = `/review?assessmentId=${assessment}`;
    await page.goto(review);
    await reviewQueueEntry(page, essays[0].id).click();
    const answer = page.getByRole('region', { name: /考生作答|Student answer/ });
    await expect(answer.getByText(answers[0], { exact: true })).toBeInViewport();
    await expect(answer.getByText(/未达到最少字数|minimum word count/i)).toBeVisible();
    await expect(answer.getByText('Explain the water cycle.')).not.toBeVisible();
    await expect(answer.getByTestId('widget-grade-report')).not.toBeVisible();
    const question = answer.getByText(/原题与作答要求|Question and requirements/);
    await question.click();
    await expect(answer.getByText('Explain the water cycle.')).toBeVisible();
    await expect(answer.getByText('Name each phase.')).toBeVisible();
    await expect(answer.getByText(/字数要求|Word Limit/)).toContainText('3');
    await question.click();
    await expect(page.getByText('Private cycle notes.')).toBeVisible();
    await expect(page.getByText(/得分: 未评分|Score: Ungraded/)).toBeVisible();
    const first = page.getByRole('spinbutton', { name: /Accuracy/ });
    const second = page.getByRole('spinbutton', { name: /Reasoning/ });
    const comment = page.getByRole('textbox', { name: /公开评语|Public Comment/ });
    const itemComment = page.getByRole('textbox', { name: /Accuracy/ });
    await first.fill('3');
    await first.press('Tab');
    await expect(itemComment).toBeFocused();
    await itemComment.press('Shift+Tab');
    await expect(first).toBeFocused();
    await itemComment.fill('Only rain mentioned.');
    await comment.fill('Explain evaporation.');
    await comment.press('Control+s');
    await expect(page.getByText(/已保存本地评分草稿|Review draft saved locally/)).toBeVisible();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.screenshot({ path: test.info().outputPath('alpha-10-review.png') });
    const resize = page.getByRole('separator', { name: /调整答卷宽度|Resize answer pane/ });
    const originalWidth = await resize.getAttribute('aria-valuenow');
    await resize.press('ArrowRight');
    await expect(resize).not.toHaveAttribute('aria-valuenow', originalWidth!);
    await page.getByRole('button', { name: /工作台全屏|Full screen workspace/ }).click();
    await page.getByRole('button', { name: /退出工作台全屏|Exit full screen workspace/ }).click();
    await expect(comment).toHaveValue('Explain evaporation.');
    await comment.press('Control+Enter');
    await expect(second).toBeFocused();
    await page.reload();
    await expect(first).toHaveValue('3');
    await expect(second).toHaveValue('');
    await expect(comment).toHaveValue('Explain evaporation.');
    await expect(itemComment).toHaveValue('Only rain mentioned.');
    const returnToDraft = page.url();
    await logoutViaUI(page);
    await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
    await page.goto(returnToDraft);
    await expect(first).toHaveValue('');
    await expect(comment).toHaveValue('');
    await logoutViaUI(page);
    await loginViaUI(page, stack.baseUrl, teacher, PASSWORD);
    await page.goto(returnToDraft);
    await expect(first).toHaveValue('3');
    const history = `/api/v1/evaluations/${essays[0].run}/reviews`;
    expect((await (await manager.request.get(history)).json()).reviews ?? []).toEqual([]);
    await reviewQueueEntry(page, essays[1].id).click();
    await expect(page.getByText(answers[1])).toBeVisible();
    await expect(first).toHaveValue('');
    await page.getByRole('button', { name: /全部满分|Full marks for all/ }).click();
    await expect(second).toHaveValue('6');
    await page.getByRole('button', { name: /清空评分|Clear scores/ }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: /清空评分|Clear scores/ }).click();
    await expect(first).toHaveValue('');
    await page.getByRole('button', { name: /全部零分|Zero for all/ }).click();
    await expect(second).toHaveValue('0');
    await comment.fill('Check this answer again.');
    await reviewQueueEntry(page, essays[0].id).click();
    await expect(first).toHaveValue('3');
    await second.fill('0');
    await expect(page.getByText(/7.5 \/ 25/)).toBeVisible();
    const next = page.getByRole('button', { name: /提交并继续|Submit and continue/ });
    const gate = await createNetworkGate(page, url => url.pathname === history, { times: 1 });
    try {
      await next.click();
      await gate.waitForRequest();
      await gate.abort();
      await expect(page.getByRole('alert')).toBeVisible();
      await expect(comment).toHaveValue('Explain evaporation.');
    } finally { await gate.dispose(); }
    await next.click();
    await expect(comment).toHaveValue('Check this answer again.');
    await expect(first).toHaveValue('0');
    const other = await uiLogin(browser, stack, stack.adminUser, stack.adminPass);
    contexts.push(other.context);
    await other.page.goto(review);
    await reviewQueueEntry(other.page, essays[1].id).click();
    await expect(other.page.getByRole('spinbutton', { name: /Accuracy/ })).toHaveValue('');
    await other.page.getByRole('button', { name: /全部满分|Full marks for all/ }).click();
    await other.page.getByRole('textbox', { name: /公开评语|Public Comment/ }).press('Control+Enter');
    await expect(other.page.getByText(/评阅记录已保存|Review Record saved/i)).toBeVisible();
    await next.click();
    await expect(page.getByRole('alert')).toContainText(/评阅冲突|Review conflict/);
    await expect(comment).toHaveValue('Check this answer again.');
    await page.reload();
    await expect(page.getByRole('alert')).toContainText(/评阅冲突|Review conflict/);
    await expect(next).toBeDisabled();
    const exam = essays[0].exam;
    await exam.reload();
    await exam.getByTestId('subtab-submissions').click();
    await exam.getByRole('link', { name: /查看报告|View Report/ }).click();
    await expect(exam.getByTestId('report-score-value')).toContainText('30%');
    await expect(exam.getByTestId('subpage-report')).toContainText('Explain evaporation.');
    await expect(exam.getByTestId('subpage-report')).toContainText('Only rain mentioned.');
    await expect(exam.locator('body')).not.toContainText('Private cycle notes.');

    // Success removed the first draft only. A rejudge must invalidate a new override
    // draft even if nobody else has reviewed this submission in the meantime.
    await page.getByRole('button', { name: /全部提交|All Submissions/ }).click();
    await reviewQueueEntry(page, essays[0].id).click();
    const override = page.getByRole('spinbutton', { name: /修改总分|Override total/ });
    await expect(override).toHaveValue('3');
    await expect(comment).toHaveValue('');
    await override.fill('4');
    await comment.fill('Old override');
    await page.getByTestId('submit-review-btn').click();
    await expect(page.getByRole('alertdialog')).toContainText('4 / 10');
    await page.keyboard.press('Escape');
    await expect(override).toHaveValue('4');
    const gradebook = await reviewer.context.newPage();
    await gradebook.goto('/authoring/assessments/' + assessment);
    await gradebook.getByRole('button', { name: /成绩册与重测|Gradebook & Rejudge/ }).click();
    const paper = gradebook.getByRole('row').filter({ has: gradebook.getByTitle(essays[0].id, { exact: true }) });
    await paper.getByRole('button', { name: /单条重测|^Rejudge$/ }).click();
    const rejudge = gradebook.getByRole('dialog');
    await rejudge.getByRole('checkbox').check();
    await rejudge.getByRole('button', { name: /单条重测|^Rejudge$/ }).click();
    await expect(rejudge.getByRole('alert')).toContainText(/原因|reason/);
    await rejudge.getByRole('textbox').fill('Check the preflight again');
    const submittedRejudge = gradebook.waitForResponse(r => r.url().endsWith('/' + essays[0].id + '/rejudge') && r.request().method() === 'POST');
    await rejudge.getByRole('button', { name: /单条重测|^Rejudge$/ }).click();
    const redo = await submittedRejudge;
    expect(redo.status(), await redo.text()).toBe(202);
    const { evaluation } = await redo.json();
    await expect.poll(async () => (await (await manager.request.get(`/api/v1/evaluations/${evaluation.id}`)).json()).evaluation.status)
      .toBe('AwaitingReview');
    await page.reload();
    await expect(page.getByRole('alert')).toContainText(/评阅冲突|Review conflict/);
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.getByText(answers[0], { exact: true })).toBeVisible();
    await expect(override).toHaveValue('4');
    await expect(comment).toHaveValue('Old override');
    await expect(page.getByTestId('submit-review-btn')).toBeDisabled();
    await page.getByRole('button', { name: /放弃此草稿|Discard this draft/ }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: /放弃修改|Discard changes/ }).click();
    await expect(first).toHaveValue('');
    await expect(comment).toHaveValue('');
  } finally {
    await Promise.all(contexts.map(context => context.close()));
  }
});

test('subjective authoring: holistic marks scale from five to twenty-five without disclosing grading notes', async ({ browser, stack }) => {
  const teacher = unique('mx_teacher');
  const student = unique('mx_student');
  const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
  const contexts = [admin.context];
  try {
    await importUsers(admin, stack, [{ username: teacher, global_role: 'instructor' }, { username: student, global_role: 'student' }]);
    const author = await uiLogin(browser, stack, teacher, PASSWORD);
    contexts.push(author.context);
    const page = author.page;
    await page.goto('/authoring/problems');
    await page.getByTestId('authoring-new-problem-btn').click();
    const created = page.waitForResponse(r => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST');
    await page.getByTestId('quick-create-card-builtin.subjective').click();
    const { problem } = await (await created).json();
    await page.getByRole('textbox', { name: /^(题干|Question stem)$/ }).fill('Why do leaves look green?');
    await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
    const maximum = page.getByRole('spinbutton', { name: /整体满分|Holistic maximum/ });
    for (const bad of ['0', '-1', '3.141']) {
      await maximum.fill(bad);
      await expect(page.getByTestId('publish-revision-btn')).toBeDisabled();
    }
    await maximum.fill('5');
    await page.getByRole('textbox', { name: /参考答案|Reference answer/ }).fill('Chlorophyll reflects **green** light.');
    await page.getByRole('textbox', { name: /整体给分说明|Overall grading notes/ }).fill('Private criterion: discuss absorption.');
    const preview = page.getByRole('region', { name: /考生预览|Student preview/ });
    await expect(preview).toContainText('Why do leaves look green?');
    await expect(preview).not.toContainText(/Chlorophyll|Private criterion/);
    await page.getByTestId('publish-revision-btn').click();
    const published = page.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
    await page.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
    expect((await published).status()).toBe(201);
    const instructor = await apiLogin(browser, stack, teacher, PASSWORD);
    contexts.push(instructor.context);
    const assessmentId = await createAssessment(instructor, unique('Biology'));
    await addAssessmentItem(instructor, assessmentId, problem.id, 25);
    await page.goto(`/assessments/${assessmentId}`);
    await page.getByRole('button', { name: /题目与策略|Manage Items/ }).click();
    await expect(page.getByText(/主观题 1 道，共 25 分；可评阅人员 1 人|Subjective problems: 1 \(25 points\). Available reviewers: 1/)).toBeVisible();
    await page.getByRole('button', { name: /安排评阅人|Assign reviewers/ }).click();
    await expect(page.getByText(/测评管理者也可评阅|Assessment managers can review/)).toBeVisible();
    const learner = await uiLogin(browser, stack, student, PASSWORD);
    contexts.push(learner.context);
    const exam = learner.page;
    await exam.goto(`/assessments/${assessmentId}`);
    await startTimedAttempt(exam);
    await exam.getByTestId('markdown-editor-textarea').fill('Green light is reflected.');
    await expect(exam.getByTestId('attachment-file-input')).toHaveCount(0);
    await expect(exam.locator('body')).not.toContainText(/Chlorophyll|Private criterion/);
    const submitted = exam.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await exam.getByTestId('assessment-submit-btn').click();
    const { submission } = await (await submitted).json();
    await expect(exam.getByTestId('report-status-value')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
    await expect(exam.getByTestId('report-score-value')).not.toContainText('0%');
    await page.goto(`/review?assessmentId=${assessmentId}`);
    await reviewQueueEntry(page, submission.id).click();
    await expect(page.getByText('Private criterion: discuss absorption.')).toBeVisible({ timeout: 5000 });
    await expect(page.getByText(/Chlorophyll reflects/)).toBeVisible();
    const score = page.getByRole('spinbutton', { name: /整体得分|Holistic score/ });
    await expect(score).toHaveValue('');
    const save = page.getByTestId('submit-review-btn');
    await expect(save).toBeDisabled();
    await score.fill('5.01');
    await expect(save).toBeDisabled();
    await score.fill('4');
    await page.getByTestId('review-workbench-3col').locator('textarea').first().fill('Good explanation.');
    const reviewed = page.waitForResponse(r => r.url().endsWith('/reviews') && r.request().method() === 'POST');
    await save.click();
    expect((await reviewed).status()).toBe(201);
    await exam.reload();
    await exam.getByTestId('subtab-submissions').click();
    await expect(exam.getByTestId('subpage-submissions')).toContainText('20 / 25');
    const reportLink = exam.getByRole('link', { name: /查看报告|View Report/ });
    const tab = exam.context().waitForEvent('page');
    await reportLink.click({ button: 'middle' });
    const copy = await tab;
    await expect(copy.getByTestId('subpage-report')).toContainText('Good explanation.');
    await expect(copy.locator('body')).not.toContainText('Private criterion');
    await copy.close();
    await reportLink.press('Enter');
    await expect(exam.getByTestId('report-score-value')).toContainText('80%');
    await expect(exam.getByTestId('subpage-report')).toContainText('Good explanation.');
    await expect(exam.getByTestId('subpage-report')).toContainText('Chlorophyll reflects green light.');
    await expect(exam.locator('body')).not.toContainText('Private criterion');
    await exam.reload();
    await expect(exam.getByTestId('subpage-report')).toContainText('Good explanation.');
    await expect(exam.locator('body')).not.toContainText('Private criterion');
    await page.goto('/authoring/assessments/' + assessmentId);
    await page.getByRole('button', { name: /成绩册与重测|Gradebook & Rejudge/ }).click();
    const row = page.getByRole('row').filter({ has: page.getByTitle(submission.id, { exact: true }) });
    const report = page.context().waitForEvent('page');
    await row.getByRole('link', { name: /查看报告|View Report/ }).click({ modifiers: ['ControlOrMeta'] });
    const audit = await report;
    await audit.setViewportSize({ width: 1440, height: 850 });
    await expect(audit).toHaveURL(new RegExp('submissionId=' + submission.id));
    await expect(audit.getByTestId('subpage-report')).toContainText('Good explanation.');
    await expect(audit.getByTestId('report-score-value')).toContainText('80%');
    await audit.screenshot({ path: test.info().outputPath('alpha-16-assessment-report.png'), animations: 'disabled' });
    await expect(row.getByRole('button', { name: /单条重测|^Rejudge$/ })).toBeVisible();
  } finally {
    for (const context of contexts) await context.close();
  }
});

test.describe('Network condition matrix', () => {
  test('late history arrival preserves an in-flight edit and explicit clears survive reload', async ({ browser, stack }) => {
    const suffix = randomUUID().slice(0, 8);
    const studentName = `mx_late_${suffix}`;
    const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
    await importUsers(admin, stack, [{ username: studentName, global_role: 'student' }]);
    const student = await uiLogin(browser, stack, studentName, PASSWORD);
    const contexts: BrowserContext[] = [admin.context, student.context];
    try {
      const problemId = await createProblem(admin, {
        title: `Network late history ${suffix}`,
        statement_md: 'Explain why the late history must not overwrite an edit.',
        visibility: 'public',
        plugin_id: 'builtin.subjective',
        plugin_version: '1.0.0',
        draft_config: { answer_mode: 'online', min_words: 1, max_words: 500, manual_grading: { mode: 'holistic', max_points: 10 } },
      });
      const revisionId = await publishProblem(admin, problemId);
      const headers = await csrfHeadersFromPage(student.page, stack.baseUrl);
      const prior = await student.page.request.post(
        `${stack.baseUrl}/api/v1/problems/${problemId}/submissions`,
        {
          headers,
          data: {
            problem_revision_id: revisionId,
            answer_payload: { schema_version: '1', content: { text: 'Prior server answer' } },
          },
        },
      );
      expect(prior.status(), await prior.text()).toBe(201);

      const gate = await createNetworkGate(
        student.page,
        (url) => url.pathname === '/api/v1/submissions',
      );
      try {
        await student.page.goto(`${stack.baseUrl}/problems/${problemId}`, {
          waitUntil: 'domcontentloaded',
        });
        const editor = student.page.getByTestId('markdown-editor-textarea');
        await expect(editor).toBeVisible();
        await gate.waitForRequest(0);
        await editor.fill('Edited while history is pending');
        await gate.release(0);
        await gate.dispose();
        await expect(editor).toHaveValue('Edited while history is pending');
        await expect(student.page.getByTestId('submit-answer-button')).toBeEnabled();

        await clearAnswer(student.page);
        await student.page.reload({ waitUntil: 'domcontentloaded' });
        await expect(student.page.getByTestId('markdown-editor-textarea')).toHaveValue('');
        await expect(student.page.getByTestId('submit-answer-button')).toBeEnabled();
        await student.page.getByTestId('markdown-editor-textarea').fill('Final answer after clear');
        await student.page.getByTestId('submit-answer-button').click();
        await expect(student.page.getByTestId('subpage-report')).toBeVisible();
        await expect(student.page.getByTestId('report-verdict-value')).toContainText(/自主对照|Self-check/);
        await expect(student.page.getByTestId('subpage-report')).toContainText('Final answer after clear');
      } finally {
        await gate.dispose();
      }
    } finally {
      for (const context of contexts) await context.close();
    }
  });

  for (const failure of ['abort', 'http-503'] as const) {
    test(`assessment submission ${failure}: failure keeps the answer and retry succeeds`, async ({ browser, stack }) => {
      const suffix = randomUUID().slice(0, 8);
      const studentName = `mx_retry_${suffix}`;
      const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
      await importUsers(admin, stack, [{ username: studentName, global_role: 'student' }]);
      const student = await uiLogin(browser, stack, studentName, PASSWORD);
      const contexts: BrowserContext[] = [admin.context, student.context];
      try {
        const problemId = await createProblem(admin, {
          title: `Network retry ${failure} ${suffix}`,
          statement_md: 'Pick Beta.',
          visibility: 'public',
          plugin_id: 'builtin.objective',
          plugin_version: '1.0.0',
          draft_config: {
            kind: 'single_choice',
            points: 10,
            options: [
              { option_id: 'opt_a', content_md: 'Alpha' },
              { option_id: 'opt_b', content_md: 'Beta' },
            ],
            answer_key: 'opt_b',
          },
        });
        await publishProblem(admin, problemId);
        const assessmentId = await createAssessment(admin, `Retry ${failure} ${suffix}`);
        const itemId = await addAssessmentItem(admin, assessmentId, problemId);

        await student.page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, {
          waitUntil: 'domcontentloaded',
        });
        const startResponse = student.page.waitForResponse(
          (response) => response.url().includes('/attempts') && response.request().method() === 'POST',
        );
        await student.page.getByTestId('start-attempt-btn').click();
        expect((await startResponse).status()).toBe(201);
        await expect(student.page.getByTestId('solve-layout-inline-sheet')).toBeVisible();
        await student.page.getByTestId('objective-option-opt_b').getByRole('radio').check();
        await expect(student.page.getByTestId('assessment-answer-sheet-progress')).toContainText('1 / 1');

        const gate = await createNetworkGate(
          student.page,
          (url) => url.pathname === `/api/v1/assessments/${assessmentId}/items/${itemId}/submissions`,
          { times: 1 },
        );
        try {
          await student.page.getByTestId('assessment-submit-btn').click();
          await gate.waitForRequest(0);
          if (failure === 'abort') {
            await gate.abort(0, 'failed');
            await expect(student.page.getByRole('alert').filter({ hasText: /Failed to fetch/ })).toBeVisible();
          } else {
            await gate.fulfill(0, {
              status: 503,
              json: { error: { code: 'TRANSIENT_INFRA_ERROR', message: 'Try again' } },
            });
            await expect(student.page.getByRole('alert').filter({ hasText: /Try again/ })).toBeVisible();
          }
          await gate.dispose();
          await expect(student.page.getByTestId('objective-option-opt_b').getByRole('radio')).toBeChecked();
          await expect(student.page.getByTestId('assessment-answer-sheet-progress')).toContainText('1 / 1');

          const retryResponse = student.page.waitForResponse(
            (response) => response.url().includes('/submissions') && response.request().method() === 'POST',
          );
          await student.page.getByTestId('assessment-submit-btn').click();
          expect((await retryResponse).status()).toBe(201);
          await expect(student.page.getByTestId('subpage-report')).toBeVisible();
          await expect(student.page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
            timeout: 30_000,
          });
          await expect(student.page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);
        } finally {
          await gate.dispose();
        }
      } finally {
        for (const context of contexts) await context.close();
      }
    });
  }

  test('canceling a held navigation aborts the old paper request and a later entry loads cleanly', async ({ browser, stack }) => {
    const suffix = randomUUID().slice(0, 8);
    const studentName = `mx_cancel_${suffix}`;
    const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
    await importUsers(admin, stack, [{ username: studentName, global_role: 'student' }]);
    const student = await uiLogin(browser, stack, studentName, PASSWORD);
    const contexts: BrowserContext[] = [admin.context, student.context];
    try {
      const title = `Network cancel ${suffix}`;
      const problemId = await createProblem(admin, {
        title,
        statement_md: 'Canceled navigation should not keep this paper pending.',
        visibility: 'public',
        plugin_id: 'builtin.objective',
        plugin_version: '1.0.0',
        draft_config: {
          kind: 'true_false',
          points: 10,
          answer_key: true,
        },
      });
      await publishProblem(admin, problemId);

      await student.page.goto(`${stack.baseUrl}/problems`, { waitUntil: 'domcontentloaded' });
      const link = student.page.getByTestId('problems-table').getByRole('link', { name: title, exact: true });
      await expect(link).toBeVisible();
      const gate = await createNetworkGate(
        student.page,
        (url) => url.pathname === `/api/v1/problems/${problemId}` && url.searchParams.get('view') === 'solve',
      );
      try {
        await link.click();
        const held = await gate.waitForRequest(0);
        await student.page.locator('aside nav a[href="/problems"]').click();
        await gate.waitForCancellation(0);
        expect(held.cancelled).toBe(true);
        await expect(student.page.getByTestId('problems-table')).toBeVisible();
        await expect(student.page.getByTestId('problem-detail-page')).toHaveCount(0);
        await gate.dispose();

        await link.click();
        await expect(student.page.getByTestId('problem-detail-page')).toBeVisible();
        await expect(student.page.getByTestId('objective-tf-true')).toBeVisible();
      } finally {
        await gate.dispose();
      }
    } finally {
      for (const context of contexts) await context.close();
    }
  });

  test('group results separate automatic points, self-check and pending assessment marks', async ({ browser, stack }) => {
    const studentName = unique('mx_portion');
    const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
    await importUsers(admin, stack, [{ username: studentName, global_role: 'student' }]);
    const { context, page } = await uiLogin(browser, stack, studentName, PASSWORD);
    try {
      const essay = {
        member_id: 'essay', title: 'Proof', statement_md: 'Explain the rule.',
        plugin_id: 'builtin.subjective', plugin_version: '1.0.0', points: 40,
        draft_config: {
          answer_mode: 'online', show_reference_in_practice: true,
          manual_grading: { mode: 'holistic', max_points: 10, reference_answer_md: 'Worked solution' },
        },
      };
      const automatic = [
        { ...objectiveKindCases[0].config },
        { ...objectiveKindCases[1].config, partial_credit_mode: 'half_credit' },
        {
          kind: 'multi_choice', partial_credit_mode: 'proportional', answer_key: ['a', 'b', 'c', 'd'],
          options: ['a', 'b', 'c', 'd', 'e'].map(option_id => ({ option_id, content_md: option_id })),
        },
      ].map((draft_config, i) => ({
        member_id: `q${i}`, title: `Question ${i}`, statement_md: `Select the right options for question ${i}.`,
        plugin_id: 'builtin.objective', plugin_version: '1.0.0', points: i === 2 ? 40 : 10, draft_config,
      }));
      async function publishGroup(items: Record<string, unknown>[]) {
        const id = await createProblem(admin, {
          title: unique('Portions'), statement_md: 'Read carefully.', visibility: 'public', problem_kind: 'group',
        });
        const inline = await admin.request.post(`/api/v1/problems/${id}/group/inline-members`, {
          headers: admin.headers, data: { expected_draft_version: 1, items },
        });
        expect(inline.status(), await inline.text()).toBe(201);
        await publishProblem(admin, id);
        return id;
      }
      async function answer() {
        await page.getByTestId('group-member-section-q0').getByTestId('objective-option-opt_b').getByRole('radio').check();
        await page.getByTestId('group-member-section-q1').getByTestId('objective-option-opt_a').getByRole('checkbox').check();
      }
      const proof = page.getByTestId('group-member-section-essay').getByTestId('markdown-editor-textarea');
      const submit = page.getByTestId('group-submit-btn');
      const banner = page.getByTestId('group-member-status-pills');
      const mixed = await publishGroup([...automatic, essay]);
      await page.goto(`/problems/${mixed}`);
      await answer();
      for (const option of ['a', 'b', 'c']) {
        await page.getByTestId('group-member-section-q2').getByTestId(`objective-option-${option}`).getByRole('checkbox').check();
      }
      await proof.fill('My own proof');
      await submit.click();
      await expect(banner).toContainText(/自动评测部分|Automatic portion/);
      await expect(banner).toContainText('45 / 60');
      await expect(banner).toContainText(/自主对照范围|Self-check coverage/);
      await expect(banner).toContainText(/40 (分|pts)/);
      await expect(page.getByTestId('subpage-report')).not.toContainText(/(45|75)\s*\/\s*100|75%/);
      await page.reload();
      const comparison = page.getByTestId('group-member-report-essay');
      await expect(comparison).toContainText('My own proof');
      await expect(comparison).toContainText('Worked solution');
      await expect(banner).toContainText('45 / 60');

      const pure = await publishGroup([essay]);
      await page.goto(`/problems/${pure}`);
      await proof.fill('Another attempt');
      await submit.click();
      await expect(comparison).toContainText('Another attempt');
      await expect(page.getByTestId('report-verdict-value')).toContainText(/自主对照|Self-check/);
      await expect(page.getByTestId('report-score-value')).not.toContainText(/\d/);
      await expect(banner).not.toContainText(/40|\d+\s*\/\s*\d+/);

      const exam = await publishGroup([...automatic.slice(0, 2), { ...essay, points: 80 }]);
      const assessment = await createAssessment(admin, unique('Progress'));
      await addAssessmentItem(admin, assessment, exam);
      const attempt = await page.request.post(`/api/v1/assessments/${assessment}/attempts`, {
        headers: await csrfHeadersFromPage(page, stack.baseUrl),
      });
      expect(attempt.status(), await attempt.text()).toBe(201);
      await page.goto(`/assessments/${assessment}`);
      await answer();
      await proof.fill('Please review');
      await submit.click();
      await expect(banner).toContainText('15 / 20');
      await expect(banner).toContainText(/80 (分|pts)/);
      await expect(page.getByTestId('report-score-value')).not.toContainText(/\d/);
    } finally {
      await context.close();
      await admin.context.close();
    }
  });
  test('assessment group renders only after two out-of-order descriptor responses both complete and then grades', async ({ browser, stack }) => {
    const suffix = randomUUID().slice(0, 8);
    const studentName = `mx_order_${suffix}`;
    const admin = await apiLogin(browser, stack, stack.adminUser, stack.adminPass);
    await importUsers(admin, stack, [{ username: studentName, global_role: 'student' }]);
    const student = await uiLogin(browser, stack, studentName, PASSWORD);
    const contexts: BrowserContext[] = [admin.context, student.context];
    try {
      const pluginProblemId = await createProblem(admin, {
        title: `Out of order plugin ${suffix}`,
        statement_md: 'Plugin group member.',
        visibility: 'public',
        plugin_id: 'plugin.reference_slots',
        plugin_version: '1.0.0',
        draft_config: { prompt_note: 'Plugin member answer', max_points: 60 },
      });
      await publishProblem(admin, pluginProblemId);

      const groupId = await createProblem(admin, {
        title: `Out of order group ${suffix}`,
        statement_md: 'Shared group passage.',
        visibility: 'public',
        problem_kind: 'group',
      });
      const inline = await admin.request.post(
        `${stack.baseUrl}/api/v1/problems/${groupId}/group/inline-members`,
        {
          headers: admin.headers,
          data: {
            expected_draft_version: 1,
            items: [{
              member_id: 'obj',
              title: 'Objective member',
              statement_md: 'Pick Beta.',
              plugin_id: 'builtin.objective',
              plugin_version: '1.0.0',
              points: 40,
              draft_config: {
                kind: 'single_choice',
                options: [
                  { option_id: 'opt_a', content_md: 'Alpha' },
                  { option_id: 'opt_b', content_md: 'Beta' },
                ],
                answer_key: 'opt_b',
              },
            }],
          },
        },
      );
      expect(inline.status(), await inline.text()).toBe(201);
      const inlineBody = await inline.json() as { problem: { draft_version: number } };
      const append = await admin.request.post(
        `${stack.baseUrl}/api/v1/problems/${groupId}/group/members`,
        {
          headers: admin.headers,
          data: {
            expected_draft_version: inlineBody.problem.draft_version,
            members: [{ member_id: 'slot', source_problem_id: pluginProblemId, points: 60 }],
          },
        },
      );
      expect(append.status(), await append.text()).toBe(200);
      await publishProblem(admin, groupId);

      const assessmentId = await createAssessment(admin, `Out of order ${suffix}`);
      await addAssessmentItem(admin, assessmentId, groupId);
      const studentHeaders = await csrfHeadersFromPage(student.page, stack.baseUrl);
      const attempt = await student.page.request.post(
        `${stack.baseUrl}/api/v1/assessments/${assessmentId}/attempts`,
        { headers: studentHeaders },
      );
      expect(attempt.status(), await attempt.text()).toBe(201);

      const gate = await createNetworkGate(
        student.page,
        (url) => url.pathname.startsWith('/api/v1/plugins/') && url.pathname.endsWith('/ui-descriptor'),
      );
      try {
        await student.page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, {
          waitUntil: 'domcontentloaded',
        });
        await gate.waitForRequest(1);
        const secondUrl = gate.requests[1].url;
        const secondResponse = student.page.waitForResponse((response) => response.url() === secondUrl);
        await gate.release(1);
        await secondResponse;
        await expect(student.page.getByTestId('group-solver-heterogeneous')).toHaveCount(0);
        await expect(student.page.getByText(/正在加载|Loading/).first()).toBeVisible();

        await gate.release(0);
        await gate.dispose();
        const solver = student.page.getByTestId('group-solver-heterogeneous');
        await expect(solver).toBeVisible();
        const objectiveSection = student.page.getByTestId('group-member-section-obj');
        await objectiveSection.getByTestId('objective-option-opt_b').getByRole('radio').check();
        const slotSection = student.page.getByTestId('group-member-section-slot');
        await slotSection.getByTestId('toggle-member-slot').click();
        const pluginFrame = slotSection.frameLocator('[data-testid="plugin-slot-iframe-answer_input"]');
        await pluginFrame.getByTestId('ref-answer-textarea').fill('Answer after out-of-order descriptors.');
        await expect(student.page.getByTestId('assessment-answer-sheet-progress')).toContainText('2 / 2');
        await student.page.getByTestId('group-submit-btn').click();
        await expect(student.page.getByTestId('subpage-report')).toBeVisible();
        await expect(student.page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
          timeout: 30_000,
        });
        await expect(student.page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);
        await expect(student.page.getByTestId('group-report-total-points')).toContainText('100 / 100');
      } finally {
        await gate.dispose();
      }
    } finally {
      for (const context of contexts) await context.close();
    }
  });
});
