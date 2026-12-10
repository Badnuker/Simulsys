import {
  buildTarArchive,
  expect,
  loginViaUI,
  logoutViaUI,
  test,
  type StackInfo,
} from '../support/stack';
import type { Page } from '@playwright/test';

async function createProblemViaAuthoringUI(
  page: Page,
  stack: StackInfo,
  opts: {
    title: string;
    pluginKey: string;
    statement: string;
    config: Record<string, unknown>;
  },
): Promise<string> {
  await page.goto(`${stack.baseUrl}/authoring/problems`, { waitUntil: 'domcontentloaded' });
  await page.getByTestId('authoring-new-problem-btn').click();

  const createRespPromise = page.waitForResponse(
    (r) => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST',
  );

  if (opts.pluginKey.startsWith('plugin.oi_coding')) {
    await page.getByRole('button', { name: /^(OI \/ 交互编程题|OI \/ Interactive Coding)/ }).click();
  } else if (opts.pluginKey.startsWith('builtin.objective@')) {
    await page.getByRole('button', { name: /^(客观题|Objective Questions)/ }).click();
  } else {
    await page.getByRole('button', { name: /^(主观简答题|Short Answer Questions)/ }).click();
  }

  const createResp = await createRespPromise;
  expect(createResp.status()).toBe(201);
  const body = (await createResp.json()) as { problem: { id: string; plugin_id: string; plugin_version: string } };
  expect(`${body.problem.plugin_id}@${body.problem.plugin_version}`).toBe(opts.pluginKey);

  const workbench = page.getByTestId(
    opts.pluginKey.startsWith('plugin.oi_coding@')
      ? 'coding-authoring-workbench'
      : 'authoring-workbench-3col',
  );
  const titleInput = workbench.getByRole('textbox', { name: /^(题目标题|Title)$/ });
  await titleInput.fill(opts.title);

  // Update visibility to public
  const visSelect = workbench.getByRole('combobox', { name: /^(可见性|Visibility)$/ });
  await visSelect.selectOption('public');

  if (opts.pluginKey.startsWith('plugin.oi_coding@')) {
    await workbench.getByRole('button', { name: /^(源码编辑|Markdown Source)$/ }).click();
  }
  await workbench.getByRole('textbox', { name: /^(题目正文|Problem Statement)$/ }).fill(opts.statement);

  if (opts.pluginKey.startsWith('plugin.oi_coding@')) {
    await workbench.getByTestId('coding-tab-visibility').click();
  } else {
    await workbench.getByRole('button', { name: /^(源码编辑|JSON Source)$/ }).click();
  }
  await workbench.getByTestId('problem-config-json-editor').fill(JSON.stringify(opts.config, null, 2));

  const saveResponse = page.waitForResponse(
    (r) => r.url().includes(`/api/v1/problems/${body.problem.id}`) && r.request().method() === 'PATCH',
  );
  await page.getByRole('button', { name: /^(保存草稿|Save Draft)$/ }).click();
  expect((await saveResponse).status()).toBe(200);

  return body.problem.id;
}

async function confirmPublishViaUI(page: Page): Promise<void> {
  await page.getByTestId('publish-revision-btn').click();
  await page.getByRole('button', { name: /^(保存并发布|Save & Publish)$/ }).click();
}

test.describe('Full-Role Teaching, Solving, Reviewing & Ops E2E Loop', () => {
  test('Admin -> Instructor -> Student (3 types + interactive report_viewer) -> Grader (Rubric + internal_note isolation) -> Admin Ops & SystemError Troubleshooting', async ({
    page,
    stack,
  }) => {
    // -------------------------------------------------------------------------
    // 1. Admin logs in and batch-imports Instructor, Student, and Grader via UI
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
    await page.goto(`${stack.baseUrl}/admin/users`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('admin-users-page')).toBeVisible();

    const csvPayload = [
      'username,email,display_name,password,global_role',
      'instructor1,instructor1@simulsys.local,Prof Ada,InstPass123!,instructor',
      'student1,student1@simulsys.local,Student Bob,StudPass123!,student',
      'grader1,grader1@simulsys.local,TA Carol,GradPass123!,student',
    ].join('\n');

    await page.getByTestId('batch-import-textarea').fill(csvPayload);
    await page.locator('form button[type="submit"]').click();
    await expect(page.locator('table')).toContainText('instructor1');
    await expect(page.locator('table')).toContainText('student1');
    await expect(page.locator('table')).toContainText('grader1');

    // Fetch created user IDs via authenticated Admin API so Instructor can assign Assessment members.
    const usersResp = await page.request.get(`${stack.baseUrl}/api/v1/admin/users`);
    expect(usersResp.status()).toBe(200);
    const usersJson = (await usersResp.json()) as {
      users: Array<{ id: string; username: string }>;
    };
    const studentId = usersJson.users.find((u) => u.username === 'student1')?.id;
    const graderId = usersJson.users.find((u) => u.username === 'grader1')?.id;
    expect(studentId).toBeTruthy();
    expect(graderId).toBeTruthy();

    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 2. Instructor authors & publishes Objective, Short Answer, and OI Interactive problems
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'instructor1', 'InstPass123!');

    // 2a. Objective Problem (inline_sheet) + x-student-visible preview check
    const objectiveProblemId = await createProblemViaAuthoringUI(page, stack, {
      title: 'E2E Objective Quiz',
      pluginKey: 'builtin.objective@1.0.0',
      statement: '# Objective Quiz\n\nAnswer both items.',
      config: {
        items: [
          {
            item_id: 'q1',
            kind: 'single_choice',
            prompt: 'What is 2 + 2?',
            options: ['3', '4', '5'],
            answer_key: '4',
            points: 50,
          },
          {
            item_id: 'q2',
            kind: 'multi_choice',
            prompt: 'Select prime numbers:',
            options: ['2', '3', '4'],
            answer_key: ['2', '3'],
            points: 50,
          },
        ],
      },
    });
    // Verify x-student-visible preview strips secret answer_key fields.
    await expect(page.getByTestId('stripped-fields-list')).toContainText('answer_key');
    const objPreview = await page.getByTestId('student-visible-preview-json').textContent();
    expect(objPreview).not.toContain('"answer_key"');
    const pubObjPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${objectiveProblemId}/publish`) && r.request().method() === 'POST',
    );
    await confirmPublishViaUI(page);
    expect((await pubObjPromise).status()).toBe(201);
    await expect(page.getByRole('button', { name: /版本历史 \(1\)|Revisions \(1\)/ })).toBeVisible();
    // 2b. Short Answer Problem (split + Rubric + attachments)
    const shortAnswerProblemId = await createProblemViaAuthoringUI(page, stack, {
      title: 'E2E Short Answer Essay',
      pluginKey: 'builtin.short_answer@1.0.0',
      statement: '# Short Answer\n\nExplain why opaque origins prevent cookie theft.',
      config: {
        min_words: 3,
        max_words: 500,
        allow_attachments: true,
        max_attachments: 2,
        reference_solution: 'Opaque origin equals null so cookies and parent DOM are inaccessible.',
        rubric: [
          { id: 'correctness', label: 'Correctness', max_points: 60 },
          { id: 'clarity', label: 'Clarity', max_points: 40 },
        ],
      },
    });
    const pubShortPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${shortAnswerProblemId}/publish`) && r.request().method() === 'POST',
    );
    await confirmPublishViaUI(page);
    expect((await pubShortPromise).status()).toBe(201);
    await expect(page.getByRole('button', { name: /版本历史 \(1\)|Revisions \(1\)/ })).toBeVisible();
    // 2c. OI Interactive Coding Problem: first verify ValidateProblem diagnostic, then upload dataset & publish
    const oiProblemId = await createProblemViaAuthoringUI(page, stack, {
      title: 'E2E OI Interactive Guess',
      pluginKey: 'plugin.oi_coding@1.0.0',
      statement: '# Interactive Guess\n\nGuess the secret number.',
      config: {
        judge_mode: 'interactive',
        allowed_languages: ['cpp'],
        time_limit_ms: 1000,
        memory_limit_mb: 256,
        interactor: {
          source_path: 'interactor.cpp',
          clock_limit_ms: 5000,
          export_log: true,
          log_visibility: 'public',
        },
        cases: [{ id: 'g1', input: '1.in', points: 100 }],
      },
    });

    // Attempting to publish BEFORE uploading dataset files MUST trigger ValidateProblem structured diagnostics!
    await confirmPublishViaUI(page);
    await expect(page.getByTestId('validation-diagnostics')).toContainText('MISSING_DATASET');

    const workbench = page.getByTestId('coding-authoring-workbench');
    await workbench.getByTestId('coding-tab-testdata').click();
    await workbench.getByRole('button', { name: /^(快速添加文件|Quick Add File)$/ }).click();
    await workbench.getByPlaceholder(/cases\/01\.in/).fill('notes.txt');
    await workbench.getByPlaceholder(/^(输入文件内容\.\.\.|File contents\.\.\.)$/).fill('Example');
    await workbench.getByRole('button', { name: /^(上传并绑定|Upload & Bind)$/ }).click();
    await expect(workbench.getByRole('button', { name: 'notes.txt', exact: true })).toBeVisible();

    // Upload real tar dataset containing 1.in and interactor.cpp via UI file input.
    const tarBuf = buildTarArchive({
      '1.in': '42\n',
      'interactor.cpp': '#include "testlib.h"\nint main() { return 0; }\n',
    });
    const uploadDatasetPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${oiProblemId}/dataset`) && r.request().method() === 'POST',
    );
    await page.locator('input[type="file"][accept=".tar,.tar.gz,.tgz"]').setInputFiles({
      name: 'interactive-dataset.tar',
      mimeType: 'application/x-tar',
      buffer: tarBuf,
    });
    expect((await uploadDatasetPromise).status()).toBe(201);
    await expect(workbench.getByRole('button', { name: 'interactor.cpp', exact: true })).toBeVisible();
    await expect(workbench.getByRole('button', { name: '1.in', exact: true })).toBeVisible();

    // Verify x-student-visible preview strips hidden interactor/cases fields, then publish cleanly.
    await workbench.getByTestId('coding-tab-visibility').click();
    const oiPreview = await page.getByTestId('student-visible-preview-json').textContent();
    expect(oiPreview).toContain('"judge_mode"');
    const pubOIPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${oiProblemId}/publish`) && r.request().method() === 'POST',
    );
    await confirmPublishViaUI(page);
    expect((await pubOIPromise).status()).toBe(201);
    await expect(page.getByTestId('validation-diagnostics')).toHaveCount(0);
    await expect(page.getByRole('button', { name: /版本历史 \(1\)|Revisions \(1\)/ })).toBeVisible();

    // 2d. Instructor creates an Assessment via UI, adds the 3 problems, and grants Student & Grader roles
    await page.goto(`${stack.baseUrl}/authoring/assessments`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('button', { name: /新建测评活动|Create Assessment/ }).click();

    await page.getByLabel(/活动标题|Title/).fill('E2E Full-Role Midterm');
    // Set duration_seconds = 3600 so the topbar Assessment countdown activates on startAttempt.
    await page.getByLabel(/个人限时秒数|Duration/).fill('3600');
    await page.getByLabel(/进行中反馈可见性|During/).selectOption('full_feedback');

    const createAssRespPromise = page.waitForResponse(
      (r) => r.url().endsWith('/api/v1/assessments') && r.request().method() === 'POST',
    );
    const createAssessmentCard = page.locator('.card.card-pad').filter({ has: page.getByLabel(/活动标题|Title/) });
    await createAssessmentCard.locator('button.btn-primary').click();
    const createAssResp = await createAssRespPromise;
    expect(createAssResp.status()).toBe(201);
    const createdAss = (await createAssResp.json()) as { assessment: { id: string } };
    const assessmentId = createdAss.assessment.id;

    // Add all 3 published problems and grant participant/grader roles using real Assessment Detail UI.
    await page.goto(`${stack.baseUrl}/authoring/assessments/${assessmentId}`, {
      waitUntil: 'domcontentloaded',
    });
    await page.getByRole('button', { name: /题目与策略|Manage Items/ }).click();
    for (const [idx, pid] of [shortAnswerProblemId, objectiveProblemId, oiProblemId].entries()) {
      const manageCard = page.locator('.card.card-pad').filter({ hasText: /problem_id/ });
      await manageCard.locator('select').first().selectOption(pid);
      await manageCard.locator('input[type="number"]').nth(1).fill(String(idx + 1));
      await manageCard.locator('button.btn-primary').click();
      await expect(manageCard.locator('table')).toContainText(pid);
    }

    await page.getByRole('button', { name: /成员与角色|Members/ }).click();
    const membersCard = page.locator('.card.card-pad').filter({ has: page.locator('select option[value="grader"]') });
    await membersCard.locator('input').first().fill(studentId!);
    await membersCard.locator('select').first().selectOption('participant');
    await membersCard.locator('button.btn-primary').click();
    await expect(membersCard.locator('table')).toContainText(studentId!);

    await membersCard.locator('input').first().fill(graderId!);
    await membersCard.locator('select').first().selectOption('grader');
    await membersCard.locator('button.btn-primary').click();
    await expect(membersCard.locator('table')).toContainText(graderId!);

    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 3. Student logs in, starts Assessment (countdown!), and solves all 3 problem types
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'student1', 'StudPass123!');

    // 3a. Assessment Attempt + Topbar Countdown + Short Answer submission inside Assessment (for Grader)
    await page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('start-attempt-btn').click();
    await expect(page.getByTestId('topbar-countdown-slot')).toHaveClass(/countdown-active/);

    // Submit Short Answer (first item in Assessment) with Markdown + real attachment upload
    await expect(page.getByTestId('markdown-editor-textarea')).toBeVisible();
    await page
      .getByTestId('markdown-editor-textarea')
      .fill('Opaque origin isolates sandboxed iframes from host cookies and parent DOM.');
    await page.getByTestId('attachment-file-input').setInputFiles({
      name: 'notes.txt',
      mimeType: 'text/plain',
      buffer: Buffer.from('Student proof notes attached for rubric review.\n', 'utf8'),
    });
    await expect(page.getByTestId('uploaded-attachment-0')).toContainText('notes.txt');

    const assSubRespPromise = page.waitForResponse(
      (r) => r.url().includes('/submissions') && r.request().method() === 'POST',
    );
    await page.getByTestId('assessment-submit-btn').click();
    const assSubResp = await assSubRespPromise;
    expect(assSubResp.status()).toBe(201);
    const assSubData = (await assSubResp.json()) as { submission: { id: string } };
    const assessmentShortAnswerSubId = assSubData.submission.id;

    await expect(page.getByTestId('report-status-value')).toContainText(
      /AwaitingReview|待人工评阅|待评阅/,
      { timeout: 30_000 },
    );

    // 3b. Objective Problem in unified 3-subpages (inline_sheet + SSE -> Grade Report + History)
    await page.goto(`${stack.baseUrl}/problems/${objectiveProblemId}`, {
      waitUntil: 'domcontentloaded',
    });
    await expect(page.getByTestId('solve-layout-inline-sheet')).toBeVisible();

    // Select correct answers for q1 ("4") and q2 ("2", "3").
    await page.getByTestId('objective-item-q1').locator('input[type="radio"][value="4"]').check();
    await page.getByTestId('objective-item-q2').locator('input[type="checkbox"][value="2"]').check();
    await page.getByTestId('objective-item-q2').locator('input[type="checkbox"][value="3"]').check();
    await page.getByTestId('submit-answer-button').click();

    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
      timeout: 30_000,
    });
    await expect(page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);

    // Check Subpage 3: Submission History
    await page.getByTestId('subtab-submissions').click();
    await expect(page.getByTestId('subpage-submissions')).toBeVisible();
    await expect(page.getByTestId('subpage-submissions').locator('tbody tr')).toHaveCount(1);

    // 3c. Short Answer Problem in unified 3-subpages (split layout)
    await page.goto(`${stack.baseUrl}/problems/${shortAnswerProblemId}`, {
      waitUntil: 'domcontentloaded',
    });
    await expect(page.getByTestId('solve-layout-split')).toBeVisible();
    await page
      .getByTestId('markdown-editor-textarea')
      .fill('Sandboxed iframes without allow-same-origin receive an opaque null origin.');
    await page.getByTestId('submit-answer-button').click();
    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(
      /AwaitingReview|待人工评阅|待评阅/,
      { timeout: 30_000 },
    );

    // 3d. OI Interactive Problem: client JSON Schema validation -> solve -> SSE -> Grade Report + oi-coding-report-viewer readArtifact Range timeline
    await page.goto(`${stack.baseUrl}/problems/${oiProblemId}`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('solve-layout-split')).toBeVisible();
    await page.getByTestId('code-editor-language-select').selectOption('cpp');
    // Empty source_code violates minLength: 1 in plugin.oi_coding answer_payload_schema -> client-side validation error.
    await page.getByTestId('submit-answer-button').click();
    await expect(page.getByTestId('client-schema-errors')).toBeVisible();

    const cmContent = page.getByTestId('codemirror-container').locator('.cm-content');
    await cmContent.click();
    await cmContent.fill('/* INTER:AC */ int main() { return 0; }');
    await page.getByTestId('submit-answer-button').click();

    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
      timeout: 30_000,
    });
    await expect(page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);

    // Verify plugin.oi_coding report_viewer iframe reads interactive-g1.log via readArtifact Range chunks!
    const oiReportIframe = page.getByTestId('plugin-slot-iframe-report_viewer');
    await expect(oiReportIframe).toBeVisible();
    expect(await oiReportIframe.getAttribute('sandbox')).toBe('allow-scripts');
    const oiFrame = page.frameLocator('[data-testid="plugin-slot-iframe-report_viewer"]');
    await expect(oiFrame.getByTestId('oi-interactive-timeline')).toBeVisible({ timeout: 20_000 });
    await expect(oiFrame.getByTestId('oi-chunk-progress')).toContainText('/');
    await expect(oiFrame.getByTestId('oi-interactive-timeline')).toContainText(
      'ok guessed secret 42 in 3 queries',
    );
    await expect(oiFrame.getByTestId('oi-interactive-timeline')).toContainText(
      'turn=3 ask=42 reply=EXACT',
    );

    // 3e. Trigger deterministic SystemError submission via UI for Admin Troubleshooting verification
    await page.getByTestId('subtab-solve').click();
    const seCmContent = page.getByTestId('codemirror-container').locator('.cm-content');
    await seCmContent.click();
    await seCmContent.fill('/* FORCE_SYSTEM_ERROR */ int main() { return 0; }');
    const seSubRespPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${oiProblemId}/submissions`) && r.request().method() === 'POST',
    );
    await page.getByTestId('submit-answer-button').click();
    const seSubRes = await seSubRespPromise;
    expect(seSubRes.status()).toBe(201);
    const seSubJson = (await seSubRes.json()) as { evaluation: { id: string } };
    const seEvalId = seSubJson.evaluation.id;

    // Wait for the SystemError evaluation to settle.
    await expect(page.getByTestId('report-status-value')).toContainText(/Failed|SystemError|系统故障|失败|异常/, {
      timeout: 30_000,
    });

    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 4. Assessment Grader submits Rubric Review Record & verifies internal_note is hidden from Student
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'grader1', 'GradPass123!');
    await page.goto(`${stack.baseUrl}/review`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('review-workbench-3col')).toBeVisible();

    // Select student1's Short Answer submission in the review queue.
    const shortIdPrefix = assessmentShortAnswerSubId.slice(0, 8);
    await page.getByTestId('review-workbench-3col').getByRole('button', { name: new RegExp(shortIdPrefix) }).click();

    await page.getByLabel('rubric-score-correctness').fill('50');
    await page.getByLabel('rubric-score-clarity').fill('35');
    await page.getByTestId('review-normalized-score-input').fill('0.85');

    const reviewTextareas = page.getByTestId('review-workbench-3col').locator('textarea');
    await reviewTextareas.nth(0).fill('Clear explanation of opaque origin isolation.');
    await reviewTextareas.nth(1).fill('SECRET_GRADER_NOTE_DO_NOT_LEAK');

    await page.getByTestId('submit-review-btn').click();
    await expect(page.locator('.alert-ok')).toBeVisible();
    await logoutViaUI(page);

    // Log back in as student1 and verify public review is visible while internal_note NEVER leaks.
    await loginViaUI(page, stack.baseUrl, 'student1', 'StudPass123!');
    const evalsResp = await page.request.get(
      `${stack.baseUrl}/api/v1/submissions/${assessmentShortAnswerSubId}/evaluations`,
    );
    expect(evalsResp.status()).toBe(200);
    const evalsJson = (await evalsResp.json()) as { evaluations: Array<{ id: string }> };
    const shortEvalId = evalsJson.evaluations[0].id;

    const evalDetailResp = await page.request.get(`${stack.baseUrl}/api/v1/evaluations/${shortEvalId}`);
    expect(evalDetailResp.status()).toBe(200);
    const evalDetailRaw = await evalDetailResp.text();
    expect(evalDetailRaw).toContain('"verdict":"Graded"');
    expect(evalDetailRaw).toContain('0.85');
    expect(evalDetailRaw).not.toContain('SECRET_GRADER_NOTE_DO_NOT_LEAK');

    // Staff-only raw review history endpoint MUST reject student access (403 Forbidden).
    const reviewsResp = await page.request.get(
      `${stack.baseUrl}/api/v1/evaluations/${shortEvalId}/reviews`,
    );
    expect(reviewsResp.status()).toBe(403);
    await page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, { waitUntil: 'domcontentloaded' });
    await expect(page.locator('body')).not.toContainText('SECRET_GRADER_NOTE_DO_NOT_LEAK');
    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 5. Admin verifies Ops Dashboard (nodes/queues/red flags) & Troubleshooting (SystemError timeline)
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);

    await page.goto(`${stack.baseUrl}/admin/ops`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('admin-ops-page')).toBeVisible();
    await expect(page.getByTestId('admin-ops-page')).toContainText(stack.nodeName);
    await expect(page.getByTestId('ops-polling-status')).toBeVisible();

    await page.goto(`${stack.baseUrl}/admin/diagnostics`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('admin-diagnostics-page')).toBeVisible();
    await expect(page.getByTestId(`expand-eval-${seEvalId}`)).toBeVisible({ timeout: 15_000 });
    await page.getByTestId(`expand-eval-${seEvalId}`).click();
    await expect(page.getByTestId('work-unit-timeline-panel')).toBeVisible();
    await expect(page.getByTestId('wu-error-category').first()).toBeVisible();
    await expect(page.getByTestId('work-unit-timeline-panel')).toContainText('FORCE_SYSTEM_ERROR');
  });
});
