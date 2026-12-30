import {
  buildTarArchive,
  expect,
  loginViaUI,
  logoutViaUI,
  reviewQueueEntry,
  test,
  type StackInfo,
} from '../support/stack';
import type { Page, Request } from '@playwright/test';
import { createNetworkGate } from '../support/network-gate';

async function getCsrfToken(page: Page, baseUrl: string): Promise<string> {
  const cookies = await page.context().cookies(baseUrl);
  const csrf = cookies.find((c) => c.name === 'simulsys_csrf');
  if (!csrf) {
    throw new Error('simulsys_csrf cookie not found after login');
  }
  return csrf.value;
}

async function confirmPublishViaUI(page: Page): Promise<void> {
  await page.getByTestId('publish-revision-btn').click();
  await page.getByRole('button', { name: /^(保存并发布|Save & Publish)$/ }).click();
}

test.describe('Problem Group, 4-Kind Objective, Assessment Shuffling & Security Full-Stack E2E', () => {
  test('Teacher authors 4-kind objectives + heterogeneous Problem Group (library + inline + promote + batch import + OI + reference_slots + sync + G1000+) -> Shuffled Assessment -> Multi-student solving & isolation -> Grader member review -> Post-close full feedback report', async ({
    page,
    stack,
  }, testInfo) => {
    test.setTimeout(180_000);

    // -------------------------------------------------------------------------
    // 1. Admin imports Instructor, Grader, and 4 Students
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
    await page.goto(`${stack.baseUrl}/admin/users`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('admin-users-page')).toBeVisible();

    const csvPayload = [
      'username,email,display_name,password,global_role',
      'inst_pg,inst_pg@simulsys.local,Prof Group,InstPass123!,instructor',
      'grader_pg,grader_pg@simulsys.local,TA Group,GradPass123!,student',
      'stu_pg1,stu_pg1@simulsys.local,Stu One,StudPass123!,student',
      'stu_pg2,stu_pg2@simulsys.local,Stu Two,StudPass123!,student',
      'stu_pg3,stu_pg3@simulsys.local,Stu Three,StudPass123!,student',
      'stu_pg4,stu_pg4@simulsys.local,Stu Four,StudPass123!,student',
    ].join('\n');

    await page.getByTestId('open-user-import').click();
    await page.getByTestId('batch-import-textarea').fill(csvPayload);
    await page.locator('form button[type="submit"]').click();
    await expect(page.locator('table')).toContainText('inst_pg');
    await expect(page.locator('table')).toContainText('stu_pg4');

    const usersResp = await page.request.get(`${stack.baseUrl}/api/v1/admin/users`);
    expect(usersResp.status()).toBe(200);
    const usersJson = (await usersResp.json()) as {
      users: Array<{ id: string; username: string }>;
    };
    const graderId = usersJson.users.find((u) => u.username === 'grader_pg')?.id;
    expect(graderId).toBeTruthy();
    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 2. Instructor creates 4-kind Objective Problems (including a private source),
    //    OI Coding Problem, and third-party plugin.reference_slots Problem
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'inst_pg', 'InstPass123!');
    const instCsrf = await getCsrfToken(page, stack.baseUrl);

    // 2a. Verify New Problem dialog dynamically lists plugin.reference_slots and create Private Single Choice via native ObjectiveProblemWorkbench
    await page.goto(`${stack.baseUrl}/authoring/problems`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('authoring-new-problem-btn').click();
    await expect(page.getByTestId('quick-create-card-plugin.reference_slots')).toBeVisible();

    const createSinglePromise = page.waitForResponse(
      (r) => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST',
    );
    await page.getByTestId('quick-create-card-builtin.objective').click();
    const singleProbId = (
      (await (await createSinglePromise).json()) as { problem: { id: string } }
    ).problem.id;

    const objWb = page.getByTestId('objective-authoring-workbench');
    await expect(objWb).toBeVisible();
    await objWb.getByTestId('objective-title-input').fill('Private Single Choice Q');
    await objWb.getByTestId('objective-stem-input').fill('Which protocol is stateless?');
    await objWb.getByTestId('objective-option-input-opt_a').fill('TCP');
    await objWb.getByTestId('objective-option-input-opt_b').fill('HTTP');
    await objWb.getByTestId('objective-option-input-opt_c').fill('SSH');
    await objWb.getByTestId('objective-option-input-opt_d').fill('FTP');
    await objWb.getByTestId('objective-add-option-btn').click();
    const fifthOptInput = objWb.locator('[data-testid^="objective-option-input-"]').nth(4);
    await fifthOptInput.fill('Telnet');
    await objWb.getByTestId('objective-answer-toggle-opt_b').click();
    await objWb.getByTestId('objective-explanation-toggle').click();
    await objWb
      .getByTestId('objective-explanation-input')
      .fill('EXPLANATION_SECRET_HTTP_IS_STATELESS');
    // Keep visibility as private (default) to verify context-inherited access + direct URL rejection!
    const pubSinglePromise = page.waitForResponse(
      (r) =>
        r.url().includes(`/api/v1/problems/${singleProbId}/publish`) &&
        r.request().method() === 'POST',
    );
    await confirmPublishViaUI(page);
    expect((await pubSinglePromise).status()).toBe(201);

    // 2b. Create Multi Choice, True/False, and Fill-in-the-Blank objective problems + Reference Slots problem via authenticated API (fast setup, verified through UI authoring/solving)
    const createAndPublish = async (body: Record<string, unknown>): Promise<string> => {
      const cr = await page.request.post(`${stack.baseUrl}/api/v1/problems`, {
        headers: { 'X-CSRF-Token': instCsrf },
        data: body,
      });
      expect(cr.status(), await cr.text()).toBe(201);
      const pid = ((await cr.json()) as { problem: { id: string } }).problem.id;
      const pr = await page.request.post(`${stack.baseUrl}/api/v1/problems/${pid}/publish`, {
        headers: { 'X-CSRF-Token': instCsrf },
      });
      expect(pr.status(), await pr.text()).toBe(201);
      return pid;
    };

    const multiProbId = await createAndPublish({
      title: 'Multi Choice Primes',
      statement_md: 'Select all prime numbers.',
      visibility: 'public',
      plugin_id: 'builtin.objective',
      plugin_version: '1.0.0',
      draft_config: {
        kind: 'multi_choice',
        partial_credit_mode: 'half_credit',
        options: [
          { option_id: 'm_a', content_md: '2' },
          { option_id: 'm_b', content_md: '3' },
          { option_id: 'm_c', content_md: '4' },
          { option_id: 'm_d', content_md: '6' },
          { option_id: 'm_e', content_md: '9' },
        ],
        answer_key: ['m_a', 'm_b'],
        explanation_md: '2 and 3 are prime.',
      },
    });

    const tfProbId = await createAndPublish({
      title: 'True False Fact',
      statement_md: 'PostgreSQL supports ACID transactions.',
      visibility: 'public',
      plugin_id: 'builtin.objective',
      plugin_version: '1.0.0',
      draft_config: {
        kind: 'true_false',
        answer_key: true,
        explanation_md: 'PostgreSQL is fully ACID compliant.',
      },
    });

    const fillProbId = await createAndPublish({
      title: 'Fill Blank Capital',
      statement_md: 'The primary systems language of Simulsys Panel is {{b1}}.',
      visibility: 'public',
      plugin_id: 'builtin.objective',
      plugin_version: '1.0.0',
      draft_config: {
        kind: 'fill_blank',
        blanks: [
          {
            blank_id: 'b1',
            label: 'Language',
            accepted_answers: ['Go', 'Golang'],
            case_insensitive: true,
            trim_whitespace: true,
          },
        ],
      },
    });

    const refSlotsProbId = await createAndPublish({
      title: 'Third-Party Custom Slot Task',
      statement_md: '# Custom Slot\n\nEnter a value in the sandboxed third-party widget.',
      visibility: 'public',
      plugin_id: 'plugin.reference_slots',
      plugin_version: '1.0.0',
      draft_config: {
        prompt_note: 'Custom slot inside Problem Group',
        max_points: 100,
      },
    });

    // 2c. Create & publish OI Coding problem with dataset
    const oiCreateResp = await page.request.post(`${stack.baseUrl}/api/v1/problems`, {
      headers: { 'X-CSRF-Token': instCsrf },
      data: {
        title: 'OI Group Coding Task',
        statement_md: '# A+B\n\nRead two ints and output sum.',
        visibility: 'public',
        plugin_id: 'plugin.oi_coding',
        plugin_version: '1.0.0',
        draft_config: {
          judge_mode: 'standard',
          allowed_languages: ['cpp'],
          time_limit_ms: 1000,
          memory_limit_mb: 256,
          cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
        },
      },
    });
    expect(oiCreateResp.status()).toBe(201);
    const oiProbId = ((await oiCreateResp.json()) as { problem: { id: string } }).problem.id;
    const oiTar = buildTarArchive({
      'dataset.json': '{"cases":[{"points":100}]}',
      'cases/1.in': '1 2\n',
      'cases/1.out': '3\n',
    });
    const dsUploadResp = await page.request.post(
      `${stack.baseUrl}/api/v1/problems/${oiProbId}/dataset?expected_draft_version=1`,
      {
        headers: {
          'X-CSRF-Token': instCsrf,
          'Content-Type': 'application/x-tar',
        },
        data: oiTar,
      },
    );
    expect(dsUploadResp.status(), await dsUploadResp.text()).toBe(201);
    let oiPubResp = await page.request.post(
      `${stack.baseUrl}/api/v1/problems/${oiProbId}/publish`,
      { headers: { 'X-CSRF-Token': instCsrf } },
    );
    await expect.poll(async () => {
      if (oiPubResp.status() !== 503) return oiPubResp.status();
      oiPubResp = await page.request.post(
        `${stack.baseUrl}/api/v1/problems/${oiProbId}/publish`,
        { headers: { 'X-CSRF-Token': instCsrf } },
      );
      return oiPubResp.status();
    }, { timeout: 60_000, intervals: [100, 250, 500, 1000] }).toBe(201);
    expect(oiPubResp.status(), await oiPubResp.text()).toBe(201);

    // -------------------------------------------------------------------------
    // 3. Instructor creates Problem Group via UI:
    //    library multi-select + inline create & promote + smart batch paste import +
    //    batch scoring + upstream update sync + simulated shuffle preview + G1000+ publish
    // -------------------------------------------------------------------------
    await page.goto(`${stack.baseUrl}/authoring/problems`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('authoring-new-problem-btn').click();
    const createGrpPromise = page.waitForResponse(
      (r) => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST',
    );
    await page.getByTestId('quick-create-problem-group').click();
    const createGrpResp = await createGrpPromise;
    expect(createGrpResp.status()).toBe(201);
    const groupId = ((await createGrpResp.json()) as { problem: { id: string } }).problem.id;

    const grpWb = page.getByTestId('problem-group-workbench');
    await expect(grpWb).toBeVisible();
    await grpWb.getByTestId('group-title-input').fill('Comprehensive Mixed Exam Group');
    await grpWb.getByRole('button', { name: /题目属性|Problem properties/ }).click();
    await page.getByRole('combobox', { name: /^(可见性|Visibility)$/ }).selectOption('public');
    await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();
    await grpWb.getByTestId('toggle-shared-material-btn').click();
    await grpWb
      .getByTestId('group-shared-material-input')
      .fill('## Shared Exam Passage\nAlways pinned at top.');

    // 3a. Multi-select library picker (4 objective + OI + third-party reference_slots)
    await grpWb.getByTestId('open-library-picker-btn').click();
    const picker = page.getByTestId('group-library-picker-drawer');
    await expect(picker).toBeVisible();
    for (const pid of [singleProbId, multiProbId, tfProbId, fillProbId, oiProbId, refSlotsProbId]) {
      await picker.getByTestId(`picker-item-${pid}`).click();
    }
    await picker.getByTestId('picker-confirm-btn').click();
    await expect(grpWb.locator('[data-testid^="group-member-card-"]')).toHaveCount(6);

    // Save the picked library members first so server draft_version is up to date before inline mutations
    const savePickedPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${groupId}/group/members`) && r.request().method() === 'PUT',
    );
    await grpWb.getByTestId('group-save-btn').click();
    expect((await savePickedPromise).status()).toBe(200);

    // 3b. Inline create a group_private Subjective Problem member and edit it inline
    const inlineSaPromise = page.waitForResponse(
      (r) =>
        r.url().includes(`/api/v1/problems/${groupId}/group/inline-members`) &&
        r.request().method() === 'POST',
    );
    await grpWb.getByTestId('create-inline-btn-builtin.subjective').click();
    const inlineSaRes = await inlineSaPromise;
    expect(inlineSaRes.status()).toBe(201);
    const inlineSaJson = (await inlineSaRes.json()) as {
      created_member_ids: string[];
      problem: { group_members: Array<{ member_id: string; source_problem_id: string }> };
    };
    const inlineSaMemberId = inlineSaJson.created_member_ids[0];
    const inlineSaProblemId = inlineSaJson.problem.group_members.find(
      (m) => m.member_id === inlineSaMemberId,
    )?.source_problem_id;
    expect(inlineSaProblemId).toBeTruthy();

    // Inline editor opens automatically on creation
    const essayEditor = grpWb.getByTestId(`inline-member-editor-${inlineSaMemberId}`);
    await essayEditor.getByRole('textbox', { name: /^(题目标题|Title)$/i }).fill('Inline Short Essay');
    await essayEditor.getByRole('textbox', { name: /^(题干|Question stem)$/ }).fill('Explain deterministic shuffling in one sentence.');
    await essayEditor.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
    await essayEditor.getByRole('textbox', { name: /参考答案|Reference answer/i }).fill('Seeded by attempt ID for stability.');
    const saveInlinePromise = page.waitForResponse(
      (r) =>
        r.url().includes(`/api/v1/problems/${inlineSaProblemId}`) &&
        r.request().method() === 'PATCH',
    );
    await grpWb.getByTestId(`inline-editor-save-${inlineSaMemberId}`).click();
    expect((await saveInlinePromise).status()).toBe(200);

    // 3c. Inline create an objective member and Promote it to Problem Bank
    const inlineObjPromise = page.waitForResponse(
      (r) =>
        r.url().includes(`/api/v1/problems/${groupId}/group/inline-members`) &&
        r.request().method() === 'POST',
    );
    await grpWb.getByTestId('create-inline-btn-builtin.objective').click();
    const inlineObjRes = await inlineObjPromise;
    expect(inlineObjRes.status()).toBe(201);
    const { created_member_ids: [inlineObjId] } = (await inlineObjRes.json()) as {
      created_member_ids: string[];
    };
    const inlineObj = grpWb.getByTestId(`inline-member-editor-${inlineObjId}`);
    await inlineObj.getByTestId(`inline-editor-title-${inlineObjId}`).fill('Byte Size');
    await inlineObj.getByTestId(`inline-editor-stem-${inlineObjId}`).fill('One byte contains eight bits.');
    await inlineObj.getByRole('button', { name: /^(判断题|True \/ False)$/ }).click();
    await inlineObj.getByRole('button', { name: /^(正确|True)$/ }).click();
    await inlineObj.getByTestId(`inline-editor-save-${inlineObjId}`).click();
    await expect(inlineObj).toHaveCount(0);
    await expect(grpWb.getByTestId('group-member-card-7')).toContainText('Byte Size');

    const promotePromise = page.waitForResponse(
      (r) => r.url().includes('/promote') && r.request().method() === 'POST',
    );
    await grpWb.getByTestId('member-promote-7').click();
    expect((await promotePromise).status()).toBe(200);

    // 3d. Smart Batch Paste Import modal
    await grpWb.getByTestId('open-batch-import-btn').click();
    const batchModal = page.getByTestId('smart-batch-import-modal');
    await expect(batchModal).toBeVisible();
    await batchModal
      .getByTestId('batch-import-textarea')
      .fill('1. What is 3 * 3?\nA. 6\nB. 9\nC. 12\n答案: B\n解析: 3 times 3 is 9.');
    await expect(batchModal.getByTestId('batch-import-confirm-btn')).toBeEnabled();
    const batchRespPromise = page.waitForResponse(
      (r) =>
        r.url().includes(`/api/v1/problems/${groupId}/group/inline-members`) &&
        r.request().method() === 'POST',
    );
    await batchModal.getByTestId('batch-import-confirm-btn').click();
    expect((await batchRespPromise).status()).toBe(201);

    // 3e. Batch scoring (distribute total 90 points evenly across 9 members) + Save
    await grpWb.getByTestId('batch-target-total-input').fill('90');
    await grpWb.getByTestId('apply-even-total-btn').click();
    await expect(grpWb.getByTestId('group-header-total-points')).toContainText('90');
    const saveScoredPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${groupId}/group/members`) && r.request().method() === 'PUT',
    );
    await grpWb.getByTestId('group-save-btn').click();
    expect((await saveScoredPromise).status()).toBe(200);

    // 3f. Upstream source update & sync (publish v2 of True/False problem, reload group, sync!)
    const patchTf = await page.request.patch(`${stack.baseUrl}/api/v1/problems/${tfProbId}`, {
      headers: { 'X-CSRF-Token': instCsrf },
      data: {
        title: 'True False Fact (v2)',
        statement_md: 'PostgreSQL supports full ACID transactions (updated).',
      },
    });
    expect(patchTf.status()).toBe(200);
    const pubTfV2 = await page.request.post(
      `${stack.baseUrl}/api/v1/problems/${tfProbId}/publish`,
      { headers: { 'X-CSRF-Token': instCsrf } },
    );
    expect(pubTfV2.status()).toBe(201);

    await page.reload({ waitUntil: 'domcontentloaded' });
    await expect(grpWb.getByTestId('group-upstream-update-banner')).toBeVisible();
    const syncPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${groupId}/group/members/sync`) && r.request().method() === 'POST',
    );
    await grpWb.getByTestId('group-sync-all-btn').click();
    expect((await syncPromise).status()).toBe(200);
    await expect(grpWb.getByTestId('group-upstream-update-banner')).toHaveCount(0);

    // 3g. Verify right-hand preview panel simulated shuffle toggles
    await expect(grpWb.getByTestId('group-preview-panel')).toBeVisible();
    await grpWb.getByTestId('preview-simulate-shuffle-items').check();
    await grpWb.getByTestId('preview-simulate-shuffle-options').check();
    await expect(grpWb.getByTestId('preview-reroll-shuffle-btn')).toBeVisible();
    await expect(grpWb.getByTestId('preview-shared-material')).toContainText('Shared Exam Passage');

    // Trial inputs use the real native and sandboxed controls, without a file upload or evaluation.
    const previewWrites: string[] = [];
    const recordPreviewWrite = (request: Request) => {
      if (request.method() === 'POST' && /\/(uploads|submissions)\b/.test(new URL(request.url()).pathname)) {
        previewWrites.push(request.url());
      }
    };
    page.on('request', recordPreviewWrite);
    await page.getByTestId('group-try-open').click();
    const trial = page.getByTestId('group-try-view');
    const trialMember = (title: string) => trial.locator('[data-testid^="group-member-section-"]').filter({ hasText: title });
    await trialMember('Which protocol is stateless?').getByTestId('objective-option-opt_b').getByRole('radio').check();
    await trial.getByTestId('markdown-editor-textarea').fill('Try answering the essay.');
    const trialCode = trialMember('OI Group Coding Task');
    await trialCode.locator('[data-testid^="toggle-member-"]').click();
    await trialCode.getByTestId('codemirror-container').locator('.cm-content').fill('int main() {}');
    const trialCustom = trialMember('Third-Party Custom Slot Task');
    await trialCustom.locator('[data-testid^="toggle-member-"]').click();
    const trialFrame = trialCustom.frameLocator('[data-testid="plugin-slot-iframe-answer_input"]');
    await trialFrame.getByTestId('ref-answer-textarea').fill('Local preview only');
    await trialCustom.locator('[data-testid^="clear-member-"]').click();
    await expect(trialFrame.getByTestId('ref-answer-textarea')).toHaveValue('');
    await trialFrame.getByTestId('ref-upload-blob-btn').click();
    await expect(trialFrame.getByTestId('ref-upload-error')).toBeVisible();
    await trial.getByTestId('group-try-grade').click();
    await expect(trial.getByTestId('group-try-score')).toContainText(/10(?:\.0+)?\s*\/\s*60/);
    await trial.getByTestId('group-try-close').click();
    page.off('request', recordPreviewWrite);
    expect(previewWrites).toEqual([]);

    // 3h. Publish Problem Group and verify G1000+ Problem Code
    const pubGrpPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${groupId}/publish`) && r.request().method() === 'POST',
    );
    await grpWb.getByTestId('group-publish-btn').click();
    await page.getByRole('dialog').getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
    const pubGrpResp = await pubGrpPromise;
    expect(pubGrpResp.status()).toBe(201);
    const pubGrpJson = (await pubGrpResp.json()) as { problem?: { slug?: string } };
    if (pubGrpJson.problem?.slug) {
      expect(pubGrpJson.problem.slug).toMatch(/^G\d{4,}$/);
    } else {
      const grpDetailResp = await page.request.get(`${stack.baseUrl}/api/v1/problems/${groupId}`);
      const grpDetail = (await grpDetailResp.json()) as { problem: { slug?: string } };
      expect(grpDetail.problem.slug).toMatch(/^G\d{4,}$/);
    }

    // -------------------------------------------------------------------------
    // 4. Instructor creates Assessment with shuffle_items & shuffle_options ON,
    //    during_assessment = score_and_verdict_only, after_assessment = full_feedback
    // -------------------------------------------------------------------------
    await page.goto(`${stack.baseUrl}/authoring/assessments`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('button', { name: /新建测评活动|Create Assessment/ }).click();
    await page.getByLabel(/活动标题|Title/).fill('Shuffled Problem Group Exam');
    await page.getByLabel(/进行中反馈可见性|During/).selectOption('score_and_verdict_only');
    await page.getByLabel(/结束后反馈可见性|After/).selectOption('full_feedback');
    await page.getByTestId('assessment-create-shuffle-items').check();
    await page.getByTestId('assessment-create-shuffle-options').check();

    const createAssPromise = page.waitForResponse(
      (r) => r.url().endsWith('/api/v1/assessments') && r.request().method() === 'POST',
    );
    await page.getByRole('dialog').getByRole('button', { name: /新建测评活动|New Assessment/ }).click();
    const createAssResp = await createAssPromise;
    expect(createAssResp.status()).toBe(201);
    const assessmentId = (
      (await createAssResp.json()) as { assessment: { id: string } }
    ).assessment.id;

    // Attach the Problem Group and grant Grader role
    await page.goto(`${stack.baseUrl}/authoring/assessments/${assessmentId}`, {
      waitUntil: 'domcontentloaded',
    });
    await page.getByRole('button', { name: /题目与策略|Manage Items/ }).click();
    await page.getByRole('button', { name: /添加题目|Add Item/ }).click();
    const dialog = page.getByRole('dialog');
    await dialog.getByRole('combobox').first().selectOption(groupId);
    await dialog.getByRole('button', { name: /添加题目|Add Item/ }).click();
    await expect(page.getByTitle(groupId, { exact: true })).toBeVisible();

    await page.getByRole('button', { name: /成员与角色|Members/ }).click();
    await page.getByRole('button', { name: /授予角色|Grant Role/ }).click();
    await dialog.getByLabel(/用户编号|User ID/).fill(graderId!);
    await dialog.getByRole('combobox').selectOption('grader');
    await dialog.getByRole('button', { name: /授予角色|Grant Role/ }).click();
    await expect(page.getByRole('table')).toContainText(graderId!);

    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 5. Multiple students log in, start attempts, verify cross-student shuffling,
    //    reload stability, out-of-context isolation, and heterogeneous submission
    // -------------------------------------------------------------------------
    const readRenderedMemberOrder = async (): Promise<string[]> => {
      const sections = page.locator('[data-testid^="group-member-section-"]');
      const count = await sections.count();
      const ids: string[] = [];
      for (let i = 0; i < count; i++) {
        const tid = await sections.nth(i).getAttribute('data-testid');
        if (tid) ids.push(tid.replace('group-member-section-', ''));
      }
      return ids;
    };

    const readSingleChoiceOptionOrder = async (memberId: string): Promise<string[]> => {
      const section = page.getByTestId(`group-member-section-${memberId}`);
      const opts = section.locator('[data-testid^="objective-option-"]');
      const count = await opts.count();
      const ids: string[] = [];
      for (let i = 0; i < count; i++) {
        const tid = await opts.nth(i).getAttribute('data-testid');
        if (tid) ids.push(tid.replace('objective-option-', ''));
      }
      return ids;
    };

    // Inspect students 2, 3, 4 first to gather cross-student orders
    const observedMemberOrders = new Set<string>();
    const observedOptionOrders = new Set<string>();
    let singleChoiceMemberId = '';

    for (const stuUser of ['stu_pg2', 'stu_pg3', 'stu_pg4']) {
      await loginViaUI(page, stack.baseUrl, stuUser, 'StudPass123!');
      await page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, {
        waitUntil: 'domcontentloaded',
      });
      // Pre-attempt shuffle protection: shuffled item waits cleanly for attempt start without leaking canonical order.
      await expect(page.getByTestId('attempt-required-prompt')).toBeVisible();
      await expect(page.getByTestId('group-solver-heterogeneous')).toHaveCount(0);
      const startAttPromise = page.waitForResponse(
        (r) => r.url().includes('/attempts') && r.request().method() === 'POST',
      );
      const revReloadPromise = page.waitForResponse(
        (r) => r.url().includes('/revision') && r.request().method() === 'GET',
      );
      await page.getByTestId('start-attempt-btn').click();
      expect((await startAttPromise).status()).toBe(201);
      const revReloadResp = await revReloadPromise;
      expect(revReloadResp.status()).toBe(200);
      const revReloadJson = (await revReloadResp.json()) as {
        revision: { group_members: Array<{ member_id: string }> };
      };
      const expectedStuOrder = revReloadJson.revision.group_members.map((m) => m.member_id);
      await expect(page.getByTestId('group-solver-heterogeneous')).toBeVisible();
      await expect(page.getByTestId('group-shared-material')).toContainText('Shared Exam Passage');
      await expect.poll(readRenderedMemberOrder).toEqual(expectedStuOrder);

      const order = await readRenderedMemberOrder();
      expect(order.length).toBe(9);
      observedMemberOrders.add(order.join(','));

      if (!singleChoiceMemberId) {
        const singleSection = page
          .locator('[data-testid^="group-member-section-"]')
          .filter({ hasText: 'Which protocol is stateless?' })
          .first();
        const tid = await singleSection.getAttribute('data-testid');
        singleChoiceMemberId = tid!.replace('group-member-section-', '');
      }
      const optOrder = await readSingleChoiceOptionOrder(singleChoiceMemberId);
      expect(optOrder.length).toBe(5);
      observedOptionOrders.add(optOrder.join(','));
      await logoutViaUI(page);
    }

    // Now Student 1 logs in, verifies reload order stability, isolation, flags, solves, and submits!
    await loginViaUI(page, stack.baseUrl, 'stu_pg1', 'StudPass123!');

    // Security isolation check: direct access to private source problem & group_private inline problem MUST be rejected!
    const privDirectResp = await page.request.get(`${stack.baseUrl}/api/v1/problems/${singleProbId}`);
    expect([403, 404]).toContain(privDirectResp.status());
    const grpPrivDirectResp = await page.request.get(
      `${stack.baseUrl}/api/v1/problems/${inlineSaProblemId}`,
    );
    expect([403, 404]).toContain(grpPrivDirectResp.status());

    await page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, {
      waitUntil: 'domcontentloaded',
    });
    await expect(page.getByTestId('attempt-required-prompt')).toBeVisible();
    await expect(page.getByTestId('group-solver-heterogeneous')).toHaveCount(0);
    const stu1AttPromise = page.waitForResponse(
      (r) => r.url().includes('/attempts') && r.request().method() === 'POST',
    );
    const stu1RevPromise = page.waitForResponse(
      (r) => r.url().includes('/revision') && r.request().method() === 'GET',
    );
    await page.getByTestId('start-attempt-btn').click();
    expect((await stu1AttPromise).status()).toBe(201);
    const stu1RevResp = await stu1RevPromise;
    expect(stu1RevResp.status()).toBe(200);
    const stu1RevJson = (await stu1RevResp.json()) as {
      revision: { group_members: Array<{ member_id: string }> };
    };
    const stu1MemberOrder = stu1RevJson.revision.group_members.map((m) => m.member_id);
    await expect(page.getByTestId('group-solver-heterogeneous')).toBeVisible();
    await expect.poll(readRenderedMemberOrder).toEqual(stu1MemberOrder);

    const stu1OptOrder = await readSingleChoiceOptionOrder(singleChoiceMemberId);
    observedMemberOrders.add(stu1MemberOrder.join(','));
    observedOptionOrders.add(stu1OptOrder.join(','));

    // Cross-student order divergence verified!
    expect(observedMemberOrders.size).toBeGreaterThan(1);
    expect(observedOptionOrders.size).toBeGreaterThan(1);

    // A descriptor outage on reload must block submission, not expose schema fields or
    // prevent working on other members. Retry must preserve both answers and shuffle order.
    const outage = await createNetworkGate(page,
      (url) => url.pathname === '/api/v1/plugins/builtin.objective/ui-descriptor');
    const reloading = page.reload({ waitUntil: 'domcontentloaded' });
    await outage.abort(0);
    await reloading;
    const mixed = page.getByTestId('group-solver-heterogeneous');
    const retry = mixed.getByTestId(`retry-member-${singleChoiceMemberId}`);
    await expect(retry).toBeVisible();
    await expect(page.getByTestId('group-submit-btn')).toBeDisabled();
    await expect(mixed).not.toContainText(/selected_option_ids?|boolean_answer|blank_answers/);
    const essay = mixed.getByTestId(`group-member-section-${inlineSaMemberId}`)
      .getByTestId('markdown-editor-textarea');
    const explanation = 'Deterministic shuffling uses the attempt ID as a seed so reloads stay stable.';
    await essay.fill(explanation);
    await outage.dispose();
    await retry.click();
    await expect(page.getByTestId('group-submit-btn')).toBeEnabled();
    await expect(essay).toHaveValue(explanation);
    await expect(mixed).toContainText('One byte contains eight bits.');
    await expect.poll(readRenderedMemberOrder).toEqual(stu1MemberOrder);
    await expect.poll(() => readSingleChoiceOptionOrder(singleChoiceMemberId)).toEqual(stu1OptOrder);

    // Flag uncertain member & verify flagged state activates
    const flagBtn = page.getByTestId(`flag-member-${singleChoiceMemberId}`);
    await flagBtn.click();
    await expect(flagBtn).toContainText(/已标记不确定|Flagged/);

    // Answer the private Single Choice member (HTTP -> opt_b)
    await page
      .getByTestId(`group-member-section-${singleChoiceMemberId}`)
      .getByTestId('objective-option-opt_b')
      .locator('input[type="radio"]')
      .check();

    // Answer the Multi Choice member (m_a, m_b)
    const multiSection = page
      .locator('[data-testid^="group-member-section-"]')
      .filter({ hasText: 'Select all prime numbers.' })
      .first();
    await multiSection.getByTestId('objective-option-m_a').locator('input[type="checkbox"]').check();
    await multiSection.getByTestId('objective-option-m_b').locator('input[type="checkbox"]').check();

    // Answer the True/False member (verify True/False fixed order)
    const tfSection = page
      .locator('[data-testid^="group-member-section-"]')
      .filter({ hasText: 'PostgreSQL supports full ACID transactions' })
      .first();
    await tfSection.getByTestId('objective-tf-true').click();

    // Answer the Fill-in-the-Blank member
    const fillSection = page
      .locator('[data-testid^="group-member-section-"]')
      .filter({ hasText: 'Simulsys Panel' })
      .first();
    await fillSection.getByTestId('fill-blank-inline-stem').getByRole('textbox').fill('Go');

    // Answer the OI Coding member (lazy-expanded heavy workspace)
    const oiSection = page
      .locator('[data-testid^="group-member-section-"]')
      .filter({ hasText: 'OI Group Coding Task' })
      .first();
    const oiMemberId = (await oiSection.getAttribute('data-testid'))!.replace(
      'group-member-section-',
      '',
    );
    await oiSection.getByTestId(`toggle-member-${oiMemberId}`).click();
    await oiSection.getByTestId('code-editor-language-select').selectOption('cpp');
    const oiCm = oiSection.getByTestId('codemirror-container').locator('.cm-content');
    await oiCm.click();
    await oiCm.fill('/* AC */ int main() { return 0; }');

    // Answer the third-party plugin.reference_slots member (sandboxed iframe!)
    const refSection = page
      .locator('[data-testid^="group-member-section-"]')
      .filter({ hasText: 'Third-Party Custom Slot Task' })
      .first();
    const refMemberId = (await refSection.getAttribute('data-testid'))!.replace(
      'group-member-section-',
      '',
    );
    await refSection.getByTestId(`toggle-member-${refMemberId}`).click();
    const refIframe = refSection.getByTestId('plugin-slot-iframe-answer_input');
    await expect(refIframe).toBeVisible();
    expect(await refIframe.getAttribute('sandbox')).toBe('allow-scripts');
    const refFrame = refSection.frameLocator('[data-testid="plugin-slot-iframe-answer_input"]');
    await expect(refFrame.getByTestId('ref-answer-textarea')).toBeVisible();
    await refFrame.getByTestId('ref-answer-textarea').fill('Solved inside Problem Group!');

    await expect(page.getByTestId('assessment-answer-sheet-progress')).toContainText('7 / 9');
    const card = page.getByRole('complementary', { name: /答题卡与提交|Answer Sheet/i });
    await expect(card.getByRole('progressbar')).toHaveCount(1);
    const groupToggle = card.getByRole('button', { name: /^#1 / });
    await groupToggle.click();
    const firstMember = card.getByRole('button', { name: /^#1\.1 / });
    await expect(firstMember).toBeHidden();
    await groupToggle.click();
    await expect(firstMember).toBeVisible();
    await page.locator('body').press('Control+Home');
    const navButton = page.getByTestId(`member-nav-btn-${inlineSaMemberId}`);
    expect(await navButton.evaluate((button) => button.scrollHeight <= button.clientHeight)).toBe(true);
    await testInfo.attach('mixed-group-solving', {
      body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
      contentType: 'image/png',
    });

    // Submit the heterogeneous Problem Group (confirm unanswered modal for the 2 remaining batch/promoted items)
    const grpSubPromise = page.waitForResponse(
      (r) => r.url().includes('/submissions') && r.request().method() === 'POST',
    );
    await page.getByTestId('group-submit-btn').click();
    await expect(page.getByTestId('group-unanswered-confirm-modal')).toBeVisible();
    await page.getByTestId('group-confirm-submit-btn').click();
    const grpSubResp = await grpSubPromise;
    expect(grpSubResp.status()).toBe(201);
    const grpSubJson = (await grpSubResp.json()) as {
      submission: { id: string };
      evaluation: { id: string };
    };
    const groupSubId = grpSubJson.submission.id;
    const groupEvalId = grpSubJson.evaluation.id;

    // Wait for progressive evaluation to settle into AwaitingReview (fast objective/OI/reference_slots done, subjective awaiting manual review)
    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(
      /AwaitingReview|待人工评阅|待评阅/,
      { timeout: 30_000 },
    );
    await expect(page.getByTestId('group-member-status-pills')).toHaveCount(0);
    const pending = await page.request.get(`${stack.baseUrl}/api/v1/evaluations/${groupEvalId}`);
    expect(pending.status()).toBe(200);
    const { evaluation } = await pending.json();
    expect(evaluation.status).toBe('AwaitingReview');
    expect(evaluation.effective_normalized_score).toBeNull();
    expect(evaluation.auto_normalized_score).toBeNull();
    expect(evaluation.member_evaluations).toBeUndefined();

    // During assessment (score_and_verdict_only): explanation & reference answer MUST be hidden!
    const replay = page.getByTestId('subpage-report');
    await expect(replay.getByText('HTTP', { exact: true })).toBeVisible();
    await expect(replay.getByText('Go', { exact: true })).toBeVisible();
    await expect(replay.getByTestId('objective-grade-card')).toHaveCount(0);
    await expect(page.locator('body')).not.toContainText('EXPLANATION_SECRET_HTTP_IS_STATELESS');
    await expect(page.locator('[data-testid^="objective-ref-option-"]')).toHaveCount(0);

    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 6. Grader reviews the Subjective Problem member of Student 1's Problem Group submission
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'grader_pg', 'GradPass123!');
    await page.goto(`${stack.baseUrl}/review`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('review-workbench-3col')).toBeVisible();

    await reviewQueueEntry(page, groupSubId).click();
    await expect(page.getByTestId('review-group-member-tabs')).toBeVisible();
    await page.getByTestId(`review-member-tab-${inlineSaMemberId}`).click();
    const mark = page.getByRole('spinbutton', { name: /整体得分|Holistic score/ });
    await expect(mark).toHaveValue('');
    await mark.fill('9');
    const reviewTextareas = page.getByTestId('review-workbench-3col').locator('textarea');
    await reviewTextareas.nth(0).fill('Accurate explanation of deterministic seeding.');
    await reviewTextareas.nth(1).fill('INTERNAL_GROUP_NOTE_NEVER_LEAK');
    await page.getByTestId('submit-review-btn').click();
    await expect(page.getByText(/评阅记录已保存|Review Record saved/)).toBeVisible();
    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'stu_pg1', 'StudPass123!');
    const graded = await page.request.get(`${stack.baseUrl}/api/v1/evaluations/${groupEvalId}`);
    expect(graded.status()).toBe(200);
    const total = (await graded.json()).evaluation;
    expect(total.status).toBe('Completed');
    expect(total.effective_normalized_score).toBeGreaterThan(0);
    expect(total.member_evaluations).toBeUndefined();
    expect(JSON.stringify(total)).not.toContain('Accurate explanation');
    await logoutViaUI(page);

    // 7. Instructor closes Assessment (activating after_assessment = full_feedback)
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'inst_pg', 'InstPass123!');
    const closeCsrf = await getCsrfToken(page, stack.baseUrl);
    const closeResp = await page.request.post(
      `${stack.baseUrl}/api/v1/assessments/${assessmentId}/close`,
      { headers: { 'X-CSRF-Token': closeCsrf } },
    );
    expect(closeResp.status()).toBe(204);
    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 8. Student 1 views Grade Report after Assessment close:
    //    - Visual ObjectiveGradeCard shows reference answer + explanation_md
    //    - Report member order matches Student 1's shuffled attempt order
    //    - Internal grader note never leaks
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'stu_pg1', 'StudPass123!');
    const evalAfterResp = await page.request.get(
      `${stack.baseUrl}/api/v1/evaluations/${groupEvalId}`,
    );
    expect(evalAfterResp.status()).toBe(200);
    const evalAfterJson = (await evalAfterResp.json()) as {
      evaluation: {
        status: string;
        member_evaluations: Array<{ member_id: string }>;
      };
    };
    expect(evalAfterJson.evaluation.status).toBe('Completed');
    expect(evalAfterJson.evaluation.member_evaluations.map((m) => m.member_id)).toEqual(
      stu1MemberOrder,
    );
    expect(JSON.stringify(evalAfterJson)).not.toContain('INTERNAL_GROUP_NOTE_NEVER_LEAK');

    // Open Assessment page -> Submissions tab -> View Report in real browser UI
    await page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, {
      waitUntil: 'domcontentloaded',
    });
    await page.getByTestId('subtab-submissions').click();
    await page.getByRole('link', { name: /查看报告|View Report/ }).first().click();
    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('group-report-heterogeneous')).toBeVisible();

    // Verify visual ObjectiveGradeCard displays reference answer & revealed explanation!
    const singleReportCard = page.getByTestId(`group-member-report-${singleChoiceMemberId}`);
    await expect(singleReportCard.getByTestId('objective-grade-card')).toBeVisible();
    await expect(singleReportCard.getByText('HTTP', { exact: true })).toHaveCount(1);
    await expect(singleReportCard.getByTestId('objective-ref-option-opt_b')).toBeVisible();
    await expect(singleReportCard).toContainText('EXPLANATION_SECRET_HTTP_IS_STATELESS');
    await expect(page.locator('body')).not.toContainText('INTERNAL_GROUP_NOTE_NEVER_LEAK');
  });
});
