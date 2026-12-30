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
import type { Page } from '@playwright/test';
import { createNetworkGate } from '../support/network-gate';
import { clearAnswer } from '../support/solve';
import { gzipSync } from 'node:zlib';
import { readFile } from 'node:fs/promises';

// Revisit from a freshly authorized catalog. A delayed revalidation must not
// hide an existing draft or replace edits made while the network is pending.
async function reopenPractice(page: Page, problemId: string, edit: () => Promise<void>) {
  const back = page.locator('aside nav a[href="/problems"]');
  const enter = page.getByTestId('problems-table').locator(`a[href="/problems/${problemId}"]`);
  const catalog = page.waitForResponse((r) => r.url().includes('/api/v1/problems?view=solve&practice=1'));
  await back.click();
  await (await catalog).finished();
  await expect(enter).toBeVisible();
  const detail = `**/api/v1/problems/${problemId}?view=solve`;
  const gate = await createNetworkGate(page, detail, { times: 1 });
  const refresh = gate.waitForRequest(0);
  try {
    await enter.click();
    await refresh;
    await expect(page.getByTestId('problem-detail-page')).toBeVisible({ timeout: 1500 });
    await edit();
    await expect(page.getByTestId('submit-answer-button')).toBeDisabled();
  } finally {
    await gate.releaseAll();
    await gate.dispose();
  }
  await expect(page.getByTestId('submit-answer-button')).toBeEnabled();
}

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

  const coding = opts.pluginKey.startsWith('plugin.oi_coding@');
  if (coding) {
    await page.getByRole('button', { name: /^(OI \/ 交互编程题|OI \/ Interactive Coding)/ }).click();
  } else {
    await expect(page.getByRole('button', { name: /^(主观简答题|Short Answer)/ })).toHaveCount(0);
    await page.getByRole('button', { name: /^(空白主观题|Blank subjective problem)/ }).click();
  }

  const createResp = await createRespPromise;
  expect(createResp.status()).toBe(201);
  const body = (await createResp.json()) as { problem: { id: string; plugin_id: string; plugin_version: string } };
  expect(`${body.problem.plugin_id}@${body.problem.plugin_version}`).toBe(opts.pluginKey);

  const workbench = coding ? page.getByTestId('coding-authoring-workbench') : page.getByRole('tabpanel');
  const titleInput = workbench.getByRole('textbox', { name: /^(题目标题|Title)$/ });
  await titleInput.fill(opts.title);

  // Update visibility to public
  await workbench.getByRole('button', { name: /题目属性|Problem properties/ }).click();
  await page.getByRole('combobox', { name: /^(可见性|Visibility)$/ }).selectOption('public');
  await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();

  if (coding) {
    await workbench.getByRole('button', { name: /^(源码编辑|Markdown Source)$/ }).click();
    await workbench.getByRole('textbox', { name: /^(题目正文|Problem Statement)$/ }).fill(opts.statement);
    await workbench.getByTestId('coding-tab-visibility').click();
    await workbench.getByTestId('problem-config-json-editor').fill(JSON.stringify(opts.config, null, 2));
  } else {
    await workbench.getByRole('textbox', { name: /^(题干|Question stem)$/ }).fill(opts.statement);
  }

  const saveResponse = page.waitForResponse(
    (r) => r.url().includes(`/api/v1/problems/${body.problem.id}`) && r.request().method() === 'PATCH',
  );
  await page.getByRole('button', { name: /^(保存草稿|Save Draft)$/ }).click();
  const saved = await saveResponse;
  expect(saved.status()).toBe(200);
  if (!coding) {
    // Start from a saved configuration, then author the rubric in the native editor.
    const { problem } = await saved.json();
    const csrf = (await page.context().cookies(stack.baseUrl)).find(cookie => cookie.name === 'simulsys_csrf');
    if (!csrf) throw new Error('Missing CSRF cookie');
    const configured = await page.request.patch(`${stack.baseUrl}/api/v1/problems/${problem.id}`, {
      headers: { 'X-CSRF-Token': csrf.value },
      data: { draft_config: opts.config, expected_draft_version: problem.draft_version },
    });
    expect(configured.status()).toBe(200);
    await page.reload();
    await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
  }
  return body.problem.id;
}

async function confirmPublishViaUI(page: Page): Promise<void> {
  await page.getByTestId('publish-revision-btn').click();
  await page.getByRole('button', { name: /^(保存并发布|Save & Publish)$/ }).click();
}

test('OI editor preserves pairs across flat and grouped removals', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const id = await createProblemViaAuthoringUI(page, stack, {
    title: 'OI case ordering', pluginKey: 'plugin.oi_coding@1.0.0', statement: 'Ordering',
    config: { judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256 },
  });
  const judge = page.getByTestId('coding-tab-judge');
  const add = page.getByRole('button', { name: /添加测试点/ });
  const modes = page.getByLabel('测试点数据模式');
  const inputs = page.getByLabel('直接填写输入数据');
  const outputs = page.getByLabel('直接填写期望输出');
  const save = async () => {
    const patch = page.waitForResponse((r) => r.url().endsWith(`/api/v1/problems/${id}`) && r.request().method() === 'PATCH');
    const button = page.getByRole('button', { name: '保存草稿', exact: true });
    await button.click();
    expect((await patch).status()).toBe(200);
    await expect(add.first()).toBeEnabled();
    await page.reload();
    await judge.click();
  };
  await page.getByTestId('coding-tab-statement').click();
  const description = page.getByLabel(/题目描述/);
  await description.fill('');
  await description.pressSequentially('Given a tree ');
  await description.press('Enter');
  await description.pressSequentially('  Keep indentation.');
  await expect(description).toHaveValue('Given a tree \n  Keep indentation.');
  await judge.click();
  await expect(modes).toHaveCount(0);
  for (const n of [1, 2, 3]) {
    await add.click();
    await expect(modes.last()).toHaveValue('direct');
    await inputs.last().fill(`input ${n}`);
    await outputs.last().fill(`output ${n}`);
    if (n === 1) {
      await page.getByLabel('分值', { exact: true }).fill('37');
      await page.getByTestId('coding-tab-testdata').click();
      await expect(page.getByRole('textbox', { name: 'dataset.json' })).toHaveValue(/"points": 37/);
      await expect(page.getByRole('button', { name: '导出数据包' })).toBeDisabled();
      await judge.click();
    }
    await expect(page.getByText(/未找到测试输入文件|未找到测试输出文件/)).toHaveCount(0);
    await page.getByRole('button', { name: '保存', exact: true }).click();
    await expect(modes.last()).toHaveValue('path');
  }
  await page.getByRole('button', { name: '移除', exact: true }).nth(1).click();
  await page.getByTestId('coding-tab-testdata').click();
  await page.getByRole('button', { name: 'cases/', exact: true }).click();
  await expect(page.getByRole('button', { name: /^3\.(in|out)$/ })).toHaveCount(0);
  await expect(page.getByText('测试数据已调整，保存草稿后生效。')).toHaveCount(1);
  await page.getByRole('button', { name: '2.in', exact: true }).click();
  await expect(page.getByRole('textbox', { name: 'cases/2.in' })).toHaveValue('input 3');
  await page.getByRole('button', { name: '2.out', exact: true }).click();
  await expect(page.getByRole('textbox', { name: 'cases/2.out' })).toHaveValue('output 3');
  await page.getByLabel('题目标题').fill('Unsaved title survives undo');
  await page.reload();
  await judge.click();
  await expect(modes).toHaveCount(2);
  await page.getByRole('button', { name: '撤销结构调整' }).click();
  await expect(modes).toHaveCount(3);
  await expect(page.getByLabel('题目标题')).toHaveValue('Unsaved title survives undo');
  await page.getByRole('button', { name: '移除', exact: true }).nth(1).click();
  await save();
  await expect(modes).toHaveCount(2);
  await expect(page.getByLabel('输入文件', { exact: true }).last()).toHaveValue('cases/2.in');
  await modes.last().selectOption('direct');
  await expect(inputs).toHaveValue('input 3');
  await expect(outputs).toHaveValue('output 3');
  await page.getByRole('button', { name: '子任务模式' }).click();
  await page.getByRole('button', { name: /新增子任务/ }).click();
  await expect(modes).toHaveCount(2);
  await save();
  await expect(add).toHaveCount(2);
  await add.last().click();
  await inputs.last().fill('four');
  await outputs.last().fill('answer');
  await save();
  await add.first().click();
  await expect(page.getByText('测试数据已调整，保存草稿后生效。')).toBeVisible();
  await page.getByRole('button', { name: '移除', exact: true }).nth(2).click();
  await expect(page.getByText('测试数据已调整，保存草稿后生效。')).toHaveCount(0);
  await page.getByRole('button', { name: '删除子任务' }).first().click();
  await save();
  await expect(modes).toHaveCount(1);
  await expect(page.getByLabel('输入文件', { exact: true })).toHaveValue('cases/1.in');
  await modes.first().selectOption('direct');
  await expect(inputs).toHaveValue('four');
  await expect(outputs).toHaveValue('answer');
  await page.getByRole('button', { name: '移除', exact: true }).click();
  await page.getByTestId('coding-tab-testdata').click();
  await expect(page.getByRole('button', { name: 'cases/', exact: true })).toHaveCount(0);
});

test('OI archive imports scoring and atomically replaces the old test set', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const id = await createProblemViaAuthoringUI(page, stack, {
    title: 'Dataset descriptor coverage', pluginKey: 'plugin.oi_coding@1.0.0', statement: 'Test data import',
    config: { judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256 },
  });
  const tab = page.getByTestId('coding-tab-testdata');
  const fileInput = page.locator('input[type="file"][accept=".tar,.tar.gz,.tgz,.zip"]');
  const upload = async (files: Record<string, string>, status: number, gzip = false) => {
    await tab.click();
    const response = page.waitForResponse((r) =>
      r.request().method() === 'POST' && r.url().includes(`/api/v1/problems/${id}/dataset?expected_draft_version=`));
    const tar = buildTarArchive(files);
    await fileInput.setInputFiles({
      name: gzip ? 'dataset.tar.gz' : 'dataset.tar',
      mimeType: gzip ? 'application/gzip' : 'application/x-tar',
      buffer: gzip ? gzipSync(tar) : tar,
    });
    await page.getByRole('alertdialog').getByRole('button', { name: /^(导入|Import)$/ }).click();
    expect((await response).status()).toBe(status);
    if (status === 400) {
      await expect(page.getByRole('alertdialog').getByRole('alert')).toBeVisible();
      await page.keyboard.press('Escape');
    }
  };
  await tab.click();
  await page.getByText('数据包格式说明', { exact: true }).click();
  await expect(page.getByText('平铺测试点示例')).toBeVisible();
  await expect(page.getByText('子任务示例')).toBeVisible();
  await upload({
    'dataset.json': '{"cases":[{"points":25},{"points":75}]}',
    'cases/1.in': 'first', 'cases/1.out': 'A',
    'cases/2.in': 'second', 'cases/2.out': 'B',
    'old.txt': 'old helper',
  }, 201);
  await expect(page.getByRole('textbox', { name: 'dataset.json' })).toHaveValue(/"points": 25/);
  await page.getByRole('button', { name: 'cases/', exact: true }).click();
  await expect(page.getByRole('button', { name: /dataset\.json/ })).toHaveCount(0);
  await expect(page.getByRole('textbox', { name: 'dataset.json' })).toHaveCount(0);
  await page.getByRole('button', { name: '根目录', exact: true }).click();
  await expect(page.getByRole('textbox', { name: 'dataset.json' })).toHaveValue(/"points": 25/);
  await page.getByTestId('coding-tab-judge').click();
  await expect(page.getByLabel('分值', { exact: true }).first()).toHaveValue('25');
  await expect(page.getByLabel('分值', { exact: true }).last()).toHaveValue('75');
  await page.getByLabel('时间限制（毫秒）').fill('1800');
  await upload({ 'cases/1.in': 'wrong', 'cases/1.out': 'wrong' }, 400);
  await expect(page.getByRole('button', { name: 'old.txt', exact: true })).toBeVisible();

  await upload({
    'dataset.json': '{"subtasks":[{"id":"single","points":77,"count":1}]}',
    'cases/1.in': 'replacement', 'cases/1.out': 'C',
  }, 201, true);
  await expect(page.getByRole('button', { name: 'old.txt', exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: 'cases/', exact: true }).click();
  await expect(page.getByRole('button', { name: '2.in', exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: '1.in', exact: true }).click();
  const preview = page.getByRole('textbox', { name: 'cases/1.in' });
  await expect(preview).toHaveValue('replacement');
  await expect(preview).toHaveAttribute('readonly', '');
  await page.getByTestId('coding-tab-judge').click();
  await expect(page.getByLabel('时间限制（毫秒）')).toHaveValue('1800');
  await page.getByTestId('coding-tab-visibility').click();
  const config = page.getByTestId('problem-config-json-editor');
  await expect(config).toHaveValue(/"points": 77/);
  await expect(config).toHaveValue(/"id": "single"/);
  await page.reload();
  await page.getByTestId('coding-tab-visibility').click();
  await expect(config).toHaveValue(/"points": 77/);
  await expect(config).toHaveValue(/"time_limit_ms": 1800/);
  await tab.click();
  await expect(page.getByRole('textbox', { name: 'dataset.json' })).toHaveValue(/"count": 1/);
  await test.info().attach('dataset-browser', { body: await page.screenshot(), contentType: 'image/png' });
  const exportFormat = page.getByRole('combobox', { name: '导出格式' });
  await expect(exportFormat).toHaveValue('tar');
  const archives = [];
  for (const format of ['tar', 'zip']) {
    await exportFormat.selectOption(format);
    const downloading = page.waitForEvent('download');
    await page.getByRole('link', { name: '导出数据包' }).click();
    const download = await downloading;
    expect(download.suggestedFilename()).toMatch(new RegExp(`\\.${format}$`));
    const path = await download.path();
    if (!path) throw new Error('Dataset archive download failed');
    archives.push({
      name: download.suggestedFilename(),
      mimeType: format === 'zip' ? 'application/zip' : 'application/x-tar',
      buffer: await readFile(path),
    });
  }
  await page.getByTestId('coding-tab-judge').click();
  await page.getByRole('button', { name: '删除子任务' }).click();
  await tab.click();
  await expect(page.getByRole('textbox', { name: 'dataset.json' })).toHaveValue('{}');

  for (const archive of archives) {
    const reimport = page.waitForResponse((r) =>
      r.request().method() === 'POST' && r.url().includes(`/api/v1/problems/${id}/dataset?expected_draft_version=`));
    await fileInput.setInputFiles(archive);
    await page.getByRole('alertdialog').getByRole('button', { name: /^(导入|Import)$/ }).click();
    expect((await reimport).status()).toBe(201);
    await expect(page.getByRole('textbox', { name: 'dataset.json' })).toHaveValue(/"points": 77/);
  }
  await page.getByRole('button', { name: 'cases/', exact: true }).click();
  await page.getByRole('button', { name: '1.in', exact: true }).click();
  await expect(page.getByRole('textbox', { name: 'cases/1.in' })).toHaveValue('replacement');
  await page.getByTestId('coding-tab-judge').click();
  await page.getByRole('button', { name: /新增子任务/ }).click();
  await page.getByRole('button', { name: /添加测试点/ }).last().click();
  await page.getByLabel('直接填写输入数据').fill('new group input');
  await page.getByLabel('直接填写期望输出').fill('new group output');
  await page.getByRole('button', { name: '保存', exact: true }).click();
  await expect(page.getByLabel('测试点数据模式').last()).toHaveValue('path');

});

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

    await page.getByTestId('open-user-import').click();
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
    // 2. Instructor authors & publishes Objective, Subjective Problem, and OI Interactive problems
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'instructor1', 'InstPass123!');

    // 2a. Objective Problem (native single-item ObjectiveProblemWorkbench)
    await page.goto(`${stack.baseUrl}/authoring/problems`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('authoring-new-problem-btn').click();
    const createObjPromise = page.waitForResponse(
      (r) => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST',
    );
    await page.getByTestId('quick-create-card-builtin.objective').click();
    const createObjResp = await createObjPromise;
    expect(createObjResp.status()).toBe(201);
    const createdObjBody = (await createObjResp.json()) as { problem: { id: string } };
    const objectiveProblemId = createdObjBody.problem.id;

    const objWb = page.getByTestId('objective-authoring-workbench');
    await expect(objWb).toBeVisible();
    await objWb.getByTestId('objective-title-input').fill('E2E Objective Quiz');
    await objWb.getByTestId('objective-stem-input').fill('What is 2 + 2?');
    await objWb.getByTestId('objective-option-input-opt_a').fill('3');
    await objWb.getByTestId('objective-option-input-opt_b').fill('4');
    await objWb.getByTestId('objective-option-input-opt_c').fill('5');
    await objWb.getByTestId('objective-option-input-opt_d').fill('6');
    await objWb.getByTestId('objective-answer-toggle-opt_b').click();
    await objWb.getByTestId('objective-explanation-toggle').click();
    await objWb.getByTestId('objective-explanation-input').fill('2 + 2 equals 4.');
    await objWb.getByTestId('objective-show-explanation-toggle').check();
    await objWb.getByRole('button', { name: /题目属性|Problem properties/ }).click();
    await page.getByRole('combobox', { name: /^(可见性|Visibility)$/ }).selectOption('public');
    await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();

    const pubObjPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${objectiveProblemId}/publish`) && r.request().method() === 'POST',
    );
    await confirmPublishViaUI(page);
    expect((await pubObjPromise).status()).toBe(201);
    await expect(page.getByRole('button', { name: /版本历史 \(1\)|Revisions \(1\)/ })).toBeVisible();
    // 2b. Subjective Problem (split + Rubric + attachments)
    const subjectiveProblemId = await createProblemViaAuthoringUI(page, stack, {
      title: 'E2E Essay',
      pluginKey: 'builtin.subjective@1.0.0',
      statement: '# Subjective Problem\n\nExplain why opaque origins prevent cookie theft.',
      config: {
        min_words: 3,
        max_words: 500,
        answer_mode: 'mixed',
        max_attachments: 2,
        auto_title: false,
        manual_grading: {
          mode: 'analytic',
          rubric_visibility: 'names',
          reference_answer_md: 'Opaque origin equals null so cookies and parent DOM are inaccessible.',
          rubric: [],
        },
      },
    });
    await page.getByRole('button', { name: /粘贴评分项|Paste score items/ }).click();
    await page.getByRole('textbox', { name: /表格内容|Table contents/ }).fill('Correctness\t12\tPrivate **origin** criterion\nClarity\t8');
    await page.getByRole('button', { name: /追加评分项|Append items/ }).click();
    await expect(page.getByRole('textbox', { name: /评分项名称|Item name/ }).first()).toHaveValue('Correctness');
    const enableLevels = page.getByRole('checkbox', { name: /启用评分档位|Enable scoring levels/ });
    await enableLevels.first().check();
    const labels = page.getByRole('textbox', { name: /档位名称|Level name/ });
    const levelScores = page.getByRole('spinbutton', { name: /档位分值|Level score/ });
    await labels.nth(1).fill('Cookie omission');
    await levelScores.nth(1).fill('9');
    await page.getByRole('textbox', { name: /判定标准|Level criteria/ }).nth(1).fill('Check **sandbox flags**');
    await page.getByRole('button', { name: /新增档位|Add level/ }).click();
    await labels.last().fill('DOM omission');
    await levelScores.last().fill('9');
    await enableLevels.last().check();
    await labels.last().fill('Disabled rationale');
    await enableLevels.last().uncheck();
    await page.getByRole('button', { name: /更多操作|More actions/ }).click();
    await page.getByRole('spinbutton', { name: /新总分|New total/ }).fill('100');
    await page.getByRole('radio', { name: /按原比例|Proportional/ }).check();
    await page.getByRole('button', { name: /应用调整|Apply changes/ }).click();
    await expect(levelScores.nth(1)).toHaveValue('45');
    const pubSubjectivePromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${subjectiveProblemId}/publish`) && r.request().method() === 'POST',
    );
    await confirmPublishViaUI(page);
    expect((await pubSubjectivePromise).status()).toBe(201);
    await expect(page.getByRole('button', { name: /版本历史 \(1\)|Revisions \(1\)/ })).toBeVisible();
    await page.goto(`${stack.baseUrl}/authoring/problems`, { waitUntil: 'domcontentloaded' });
    const subjectiveTab = page.getByTestId('authoring-type-tab-builtin.subjective');
    await expect(subjectiveTab).toContainText(/主观题|Subjective Problems/);
    await subjectiveTab.click();
    await expect(page.getByTestId(`problem-code-cell-${subjectiveProblemId}`)).toContainText(/主观题|Subjective Problems/);
    await expect(page.getByTestId(`problem-code-cell-${objectiveProblemId}`)).toHaveCount(0);

    // 2c. OI Interactive Coding Problem: first verify ValidateProblem diagnostic, then upload dataset & publish
    const oiProblemId = await createProblemViaAuthoringUI(page, stack, {
      title: 'E2E OI Interactive Guess',
      pluginKey: 'plugin.oi_coding@1.0.0',
      statement: [
        '# Interactive Guess', '', 'Guess the secret number.', '', '## Sample #1', '',
        '### Sample Input #1', '', '```text', 'HIGHER', 'EXACT', '```', '',
        '### Sample Output #1', '', '```text', '5', '6', '```',
      ].join('\n'),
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
        cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }],
      },
    });

    // Attempting to publish BEFORE uploading dataset files MUST trigger ValidateProblem structured diagnostics!
    await confirmPublishViaUI(page);
    await expect(page.getByTestId('validation-diagnostics')).toContainText('MISSING_DATASET');

    const workbench = page.getByTestId('coding-authoring-workbench');
    await workbench.getByTestId('coding-tab-testdata').click();
    // Upload the descriptor, paired files and the interactor together.
    const tarBuf = buildTarArchive({
      'dataset.json': '{"cases":[{"points":100}]}',
      'cases/1.in': '42\n',
      'cases/1.out': '42\n',
      'interactor.cpp': '#include "testlib.h"\nint main() { return 0; }\n',
    });
    const uploadDatasetPromise = page.waitForResponse(
      (r) => r.url().includes(`/api/v1/problems/${oiProblemId}/dataset`) && r.request().method() === 'POST',
    );
    await page.locator('input[type="file"][accept=".tar,.tar.gz,.tgz,.zip"]').setInputFiles({
      name: 'interactive-dataset.tar',
      mimeType: 'application/x-tar',
      buffer: tarBuf,
    });
    await page.getByRole('alertdialog').getByRole('button', { name: /^(导入|Import)$/ }).click();
    expect((await uploadDatasetPromise).status()).toBe(201);
    await expect(workbench.getByRole('button', { name: 'interactor.cpp', exact: true })).toBeVisible();
    await workbench.getByRole('button', { name: 'cases/', exact: true }).click();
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
    await page.getByRole('dialog').getByRole('button', { name: /新建测评活动|New Assessment/ }).click();
    const createAssResp = await createAssRespPromise;
    expect(createAssResp.status()).toBe(201);
    const createdAss = (await createAssResp.json()) as { assessment: { id: string } };
    const assessmentId = createdAss.assessment.id;

    // Add all 3 published problems and grant participant/grader roles using real Assessment Detail UI.
    await page.goto(`${stack.baseUrl}/authoring/assessments/${assessmentId}`, {
      waitUntil: 'domcontentloaded',
    });
    await page.getByRole('button', { name: /题目与策略|Manage Items/ }).click();
    for (const [idx, pid] of [subjectiveProblemId, objectiveProblemId, oiProblemId].entries()) {
      await page.getByRole('button', { name: /添加题目|Add Item/ }).click();
      const sheet = page.getByRole('dialog');
      await sheet.getByRole('combobox').first().selectOption(pid);
      await sheet.getByLabel(/题号顺序|Ordinal/).fill(String(idx + 1));
      await sheet.getByRole('button', { name: /添加题目|Add Item/ }).click();
      await expect(page.getByTitle(pid, { exact: true })).toBeVisible();
    }

    await page.getByRole('button', { name: /成员与角色|Members/ }).click();
    for (const [id, role] of [[studentId!, 'participant'], [graderId!, 'grader']]) {
      await page.getByRole('button', { name: /授予角色|Grant Role/ }).click();
      const dialog = page.getByRole('dialog');
      await dialog.getByLabel(/用户编号|User ID/).fill(id);
      await dialog.getByRole('combobox').selectOption(role);
      await dialog.getByRole('button', { name: /授予角色|Grant Role/ }).click();
      await expect(page.getByRole('table')).toContainText(id);
    }

    await logoutViaUI(page);

    // -------------------------------------------------------------------------
    // 3. Student logs in, starts Assessment (countdown!), and solves all 3 problem types
    // -------------------------------------------------------------------------
    await loginViaUI(page, stack.baseUrl, 'student1', 'StudPass123!');

    // 3a. Assessment Attempt + Topbar Countdown + Subjective Problem submission inside Assessment (for Grader)
    await page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, { waitUntil: 'domcontentloaded' });
    const firstEssay = page.getByTestId('markdown-editor-textarea');
    await firstEssay.fill('Before starting the assessment');
    await startTimedAttempt(page);
    await expect(firstEssay).toHaveValue('Before starting the assessment');
    await page.reload({ waitUntil: 'domcontentloaded' });
    await expect(firstEssay).toHaveValue('Before starting the assessment');

    // Submit Subjective Problem (first item in Assessment) with Markdown + real attachment upload
    await expect(page.getByRole('listitem').filter({ hasText: 'Correctness' })).toHaveText('Correctness');
    await expect(page.locator('body')).not.toContainText('Private origin criterion');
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
    const assessmentSubjectiveSubId = assSubData.submission.id;

    await expect(page.getByTestId('report-status-value')).toContainText(
      /AwaitingReview|待人工评阅|待评阅/,
      { timeout: 30_000 },
    );

    const assertSamples = async () => {
      const split = page.getByTestId('solve-layout-split');
      await expect(split.getByRole('button', { name: /复制样例输入 #1|Copy Sample Input #1/ })).toBeVisible();
      await expect(split.getByRole('button', { name: /复制样例输出 #1|Copy Sample Output #1/ })).toBeVisible();
      await expect(split.locator('.md-prose pre')).toHaveText(['HIGHER\nEXACT', '5\n6']);
      await expect(split.locator('.md-prose')).not.toContainText('42');
    };
    await page.getByRole('button', { name: /^#3 / }).click();
    await assertSamples();

    // 3b. Objective Problem in unified 3-subpages (inline_sheet + SSE -> visual ObjectiveGradeCard + History)
    await page.goto(`${stack.baseUrl}/problems/${objectiveProblemId}`, {
      waitUntil: 'domcontentloaded',
    });
    await expect(page.getByTestId('solve-layout-inline-sheet')).toBeVisible();
    await expect(page.getByTestId('widget-objective-item')).toBeVisible();

    // Select correct answer ("4" -> opt_b) and submit.
    const optionB = page.getByTestId('objective-option-opt_b').getByRole('radio');
    await page.getByTestId('objective-option-opt_a').getByRole('radio').check();
    await reopenPractice(page, objectiveProblemId, async () => {
      await expect(page.getByTestId('objective-option-opt_a').getByRole('radio')).toBeChecked();
      await optionB.check();
    });
    await expect(optionB).toBeChecked();
    await page.getByTestId('submit-answer-button').click();

    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
      timeout: 30_000,
    });
    await expect(page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);
    await expect(page.getByTestId('objective-grade-card')).toBeVisible();
    await expect(page.getByTestId('objective-grade-card')).toContainText('2 + 2 equals 4.');

    // Check Subpage 3: Submission History
    await page.getByTestId('subtab-submissions').click();
    await expect(page.getByTestId('subpage-submissions')).toBeVisible();
    await expect(page.getByTestId('subpage-submissions').locator('tbody tr')).toHaveCount(1);

    // 3c. Subjective Problem in unified 3-subpages (split layout)
    const solve = page.waitForResponse(r => r.url().endsWith(`/api/v1/problems/${subjectiveProblemId}?view=solve`));
    await page.goto(`${stack.baseUrl}/problems/${subjectiveProblemId}`, {
      waitUntil: 'domcontentloaded',
    });
    await expect(page.getByTestId('solve-layout-split')).toBeVisible();
    await expect(page.getByRole('listitem').filter({ hasText: 'Clarity' })).toHaveText('Clarity');
    const publicProblem = await (await solve).text();
    expect(publicProblem).toContain('Correctness');
    expect(publicProblem).not.toMatch(/grading_notes_md|criteria_md|Private \*\*origin\*\* criterion|Cookie omission|DOM omission|sandbox flags|Disabled rationale/);
    const essay = page.getByTestId('markdown-editor-textarea');
    await essay.fill('Draft essay');
    const response = 'Sandboxed iframes without allow-same-origin receive an opaque null origin.';
    await reopenPractice(page, subjectiveProblemId, async () => {
      await expect(essay).toHaveValue('Draft essay');
      await essay.fill(response);
    });
    await expect(essay).toHaveValue(response);
    await page.getByTestId('attachment-file-input').setInputFiles({
      name: 'draft.txt', mimeType: 'text/plain', buffer: Buffer.from('Trial attachment'),
    });
    const attached = page.getByTestId('uploaded-attachment-0');
    await expect(attached).toContainText('draft.txt');
    await page.reload({ waitUntil: 'domcontentloaded' });
    await expect(attached).toContainText('draft.txt');
    await clearAnswer(page);
    await page.reload({ waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('submit-answer-button')).toBeEnabled();
    await expect(attached).toHaveCount(0);
    await expect(essay).toHaveValue('');
    await essay.fill(response);
    await page.getByTestId('attachment-file-input').setInputFiles({
      name: 'solution.txt', mimeType: 'text/plain', buffer: Buffer.from('My practice notes'),
    });
    await expect(attached).toContainText('solution.txt');
    await page.getByTestId('submit-answer-button').click();
    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-verdict-value')).toContainText(/自主对照|Self-check/);
    const download = page.waitForEvent('download');
    await page.getByRole('link', { name: 'solution.txt' }).click();
    const stream = await (await download).createReadStream();
    let notes = '';
    for await (const chunk of stream) notes += chunk;
    expect(notes).toBe('My practice notes');

    // 3d. OI Interactive Problem: client JSON Schema validation -> solve -> SSE -> Grade Report + oi-coding-report-viewer readArtifact Range timeline
    await page.goto(`${stack.baseUrl}/problems/${oiProblemId}`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('solve-layout-split')).toBeVisible();
    await assertSamples();
    await page.getByTestId('code-editor-language-select').selectOption('cpp');
    // Empty source_code violates minLength: 1 in plugin.oi_coding answer_payload_schema -> client-side validation error.
    await page.getByTestId('submit-answer-button').click();
    await expect(page.getByTestId('client-schema-errors')).toBeVisible();

    const cmContent = page.getByTestId('codemirror-container').locator('.cm-content');
    await cmContent.click();
    await cmContent.fill('int main() {}');
    await reopenPractice(page, oiProblemId, async () => {
      await expect(cmContent).toContainText('int main() {}');
      await cmContent.fill('/* INTER:AC */ int main() { return 0; }');
    });
    await expect(cmContent).toContainText('INTER:AC');
    await page.getByTestId('submit-answer-button').click();

    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
      timeout: 30_000,
    });
    await expect(page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);

    // Verify the report viewer reads the interaction log via readArtifact Range chunks.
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

    // Select student1's Subjective Problem submission in the review queue.
    await reviewQueueEntry(page, assessmentSubjectiveSubId).click();

    await expect(page.getByText(/Private/).filter({ hasText: 'criterion' })).toBeVisible();
    await expect(page.getByText('sandbox flags', { exact: true })).toBeVisible();
    await expect(page.getByText(/Disabled rationale/)).toHaveCount(0);
    const cookie = page.getByRole('button', { name: /Cookie omission/ });
    const dom = page.getByRole('button', { name: /DOM omission/ });
    const correctness = page.getByRole('spinbutton', { name: /Correctness/ });
    await cookie.click();
    await expect(correctness).toHaveValue('45');
    await expect(cookie).toHaveAttribute('aria-pressed', 'true');
    await expect(dom).toHaveAttribute('aria-pressed', 'false');
    await dom.click();
    await page.reload();
    await expect(correctness).toHaveValue('45');
    await expect(cookie).toHaveAttribute('aria-pressed', 'false');
    await expect(dom).toHaveAttribute('aria-pressed', 'true');
    await expect(page.getByRole('textbox', { name: /Correctness/ })).toHaveValue('');
    await correctness.fill('60.01');
    await expect(dom).toHaveAttribute('aria-pressed', 'false');
    await expect(correctness).toHaveAttribute('aria-invalid', 'true');
    await correctness.fill('45');
    await expect(cookie).toHaveAttribute('aria-pressed', 'false');
    await expect(dom).toHaveAttribute('aria-pressed', 'false');
    await correctness.fill('50');
    await expect(page.getByTestId('submit-review-btn')).toBeDisabled();
    await page.getByRole('spinbutton', { name: /Clarity/ }).fill('35');
    await page.getByRole('textbox', { name: /Clarity/ }).fill('Good examples.');

    const reviewTextareas = page.getByTestId('review-workbench-3col').locator('textarea');
    await reviewTextareas.nth(0).fill('Clear explanation of opaque origin isolation.');
    await reviewTextareas.nth(1).fill('SECRET_GRADER_NOTE_DO_NOT_LEAK');

    await page.getByTestId('submit-review-btn').click();
    await expect(page.getByText(/评阅记录已保存|Review Record saved/)).toBeVisible();
    await logoutViaUI(page);

    // Log back in as student1 and verify public review is visible while internal_note NEVER leaks.
    await loginViaUI(page, stack.baseUrl, 'student1', 'StudPass123!');
    const evalsResp = await page.request.get(
      `${stack.baseUrl}/api/v1/submissions/${assessmentSubjectiveSubId}/evaluations`,
    );
    expect(evalsResp.status()).toBe(200);
    const evalsJson = (await evalsResp.json()) as { evaluations: Array<{ id: string }> };
    const subjectiveEvalId = evalsJson.evaluations[0].id;

    const evalDetailResp = await page.request.get(`${stack.baseUrl}/api/v1/evaluations/${subjectiveEvalId}`);
    expect(evalDetailResp.status()).toBe(200);
    const evalDetailRaw = await evalDetailResp.text();
    expect(evalDetailRaw).toContain('"verdict":"Graded"');
    expect(evalDetailRaw).toContain('0.85');
    expect(evalDetailRaw).not.toContain('SECRET_GRADER_NOTE_DO_NOT_LEAK');
    expect(evalDetailRaw).not.toMatch(/Cookie omission|DOM omission|sandbox flags|Disabled rationale|Private \*\*origin\*\* criterion/);

    // Staff-only raw review history endpoint MUST reject student access (403 Forbidden).
    const reviewsResp = await page.request.get(
      `${stack.baseUrl}/api/v1/evaluations/${subjectiveEvalId}/reviews`,
    );
    expect(reviewsResp.status()).toBe(403);
    await page.goto(`${stack.baseUrl}/assessments/${assessmentId}`, { waitUntil: 'domcontentloaded' });
    await page.getByTestId('subtab-submissions').click();
    await page.getByRole('link', { name: /查看报告|View Report/ }).click();
    await expect(page.getByTestId('report-score-value')).toContainText('85%');
    await expect(page.getByTestId('report-score-items')).toContainText('Good examples.');
    await expect(page.getByTestId('subpage-report')).toContainText('Clear explanation of opaque origin isolation.');
    await expect(page.locator('body')).not.toContainText('Private origin criterion');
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
