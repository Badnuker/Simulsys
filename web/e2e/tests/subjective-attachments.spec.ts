import { randomUUID } from 'node:crypto';
import { expect, loginViaUI, reviewQueueEntry, startTimedAttempt, test } from '../support/stack';
import { createNetworkGate } from '../support/network-gate';

test('subjective attachments: preserve inactive settings, submit a file and download it in review', async ({ page, browser, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const student = 'files_' + randomUUID().slice(0, 8);
  const password = 'FilesPass123!';
  const csrf = (await page.context().cookies()).find(c => c.name === 'simulsys_csrf')!;
  async function create(path: string, data: object) {
    const response = await page.request.post(stack.baseUrl + '/api/v1/' + path, {
      data, headers: { 'X-CSRF-Token': csrf.value },
    });
    expect(response.status(), await response.text()).toBe(201);
    return response.json();
  }
  await create('admin/users/import', { users: [{ username: student, password, email: student + '@example.org', display_name: student, global_role: 'student' }] });
  await page.goto(stack.baseUrl + '/authoring/problems');
  await page.getByTestId('authoring-new-problem-btn').click();
  const created = page.waitForResponse(r => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST');
  await page.getByTestId('quick-create-card-builtin.subjective').click();
  const { problem } = await (await created).json();
  await page.getByRole('textbox', { name: /^(题干|Question stem)$/ }).fill('Submit your plans.');
  const settings = page.getByRole('tab', { name: /作答设置|Answer settings/ });
  await settings.click();
  const mixed = page.getByRole('radio', { name: /在线作答与附件|Online answer and attachments/ });
  await expect(mixed).toBeVisible({ timeout: 4000 });
  await mixed.check();
  await page.getByRole('combobox', { name: /必填规则|Required answers/ }).selectOption('both');
  await page.getByRole('button', { name: /^(文档|Documents)$/ }).click();
  await page.getByRole('button', { name: /移除 .docx|Remove .docx/ }).click();
  await page.getByRole('textbox', { name: /自定义扩展名|Custom extension/ }).fill('dwg');
  await page.getByRole('button', { name: /添加类型|Add type/ }).click();
  const single = page.getByRole('spinbutton', { name: /单文件上限|Per-file limit/ });
  await single.fill('100');
  await page.getByRole('tab', { name: /题目内容|Problem content/ }).click();
  await page.getByRole('button', { name: /超出平台|exceeds the platform/i }).click();
  await expect(single).toBeFocused();
  await expect(page.getByTestId('publish-revision-btn')).toBeDisabled();
  await page.getByRole('radio', { name: /^(在线作答|Online answer)$/ }).check();
  await expect(single).not.toBeVisible();
  const saved = page.waitForResponse(r => r.url().endsWith('/problems/' + problem.id) && r.request().method() === 'PATCH');
  await page.getByRole('button', { name: /保存草稿|Save Draft/i }).click();
  expect((await saved).status()).toBe(200);
  await page.reload();
  await settings.click();
  await mixed.check();
  await expect(single).toHaveValue('100');
  await expect(page.getByRole('combobox', { name: /必填规则|Required answers/ })).toHaveValue('both');
  await page.getByRole('radio', { name: /仅上传文件|Files only/ }).check();
  await single.fill('1');
  await page.getByRole('spinbutton', { name: /附件数量上限|File count limit/ }).fill('2');
  await page.getByRole('spinbutton', { name: /附件总大小|Total size limit/ }).fill('1');
  await page.getByTestId('publish-revision-btn').click();
  const summary = page.getByRole('dialog');
  await expect(summary).toContainText('.dwg');
  await expect(summary).not.toContainText(/在线作答和附件都必填|Both online answer and files required/);
  const published = page.waitForResponse(r => r.url().endsWith('/publish'));
  await page.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
  expect((await published).status()).toBe(201);
  const { assessment } = await create('assessments', {
    title: student, access_mode: 'public', starts_at: new Date(Date.now() - 60000), ends_at: new Date(Date.now() + 3600000),
    duration_seconds: 3600, late_policy: 'reject', cooldown_seconds: 0, scoring_aggregation: 'best_score',
    during_assessment: 'full_feedback', after_assessment: 'full_feedback',
  });
  for (const ordinal of [1, 2]) {
    await create('assessments/' + assessment.id + '/items', { problem_id: problem.id, ordinal, max_points: 10 });
  }
  const exam = await browser.newPage();
  try {
    await loginViaUI(exam, stack.baseUrl, student, password);
    await exam.clock.install();
    await exam.goto(stack.baseUrl + '/assessments/' + assessment.id);
    await startTimedAttempt(exam);
    const uploader = exam.getByTestId('widget-attachment-uploader');
    await expect(uploader).toContainText('.dwg');
    await expect(uploader).not.toContainText('.docx');
    await expect(uploader).toContainText('1.00 MiB');
    await expect(exam.getByTestId('markdown-editor-textarea')).toHaveCount(0);
    const input = exam.getByTestId('attachment-file-input');
    const file = { name: 'plan.DWG', mimeType: 'application/octet-stream', buffer: Buffer.from('drawing') };
    const error = exam.getByTestId('attachment-error');
    await input.setInputFiles({ ...file, name: 'plan.docx' });
    await expect(error).toContainText(/文件类型|File type/);
    await input.setInputFiles({ ...file, buffer: Buffer.alloc(1048577) });
    await expect(error).toContainText(/单文件|single-file/);
    const gate = await createNetworkGate(exam, url => url.pathname.endsWith('/uploads/attachments'), { times: 1 });
    try {
      const dataTransfer = await exam.evaluateHandle(() => {
        const data = new DataTransfer();
        data.items.add(new File(['old drawing'], 'old.dwg'));
        return data;
      });
      await uploader.dispatchEvent('drop', { dataTransfer });
      await gate.waitForRequest();
      await exam.getByRole('button', { name: /#2/ }).click();
      await expect(input).toBeEnabled();
      const arrived = exam.waitForResponse(r => r.url().endsWith('/uploads/attachments'));
      await gate.release();
      expect((await arrived).ok()).toBeTruthy();
      await expect(uploader).not.toContainText('old.dwg');
    } finally { await gate.dispose(); }
    await input.setInputFiles(file);
    await expect(uploader).toContainText(file.name);
    await input.setInputFiles({ ...file, name: 'second.pdf', buffer: Buffer.alloc(1048576) });
    await expect(error).toContainText(/总大小|total size/);
    await uploader.getByRole('button', { name: /移除|Remove/ }).click();
    await input.setInputFiles(file);
    await expect(uploader).toContainText(file.name);
    const submitted = exam.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await exam.getByTestId('assessment-submit-btn').click();
    const { submission } = await (await submitted).json();
    await expect(exam.getByTestId('report-status-value')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
    await page.goto(stack.baseUrl + '/review?assessmentId=' + assessment.id);
    await reviewQueueEntry(page, submission.id).click();
    const link = page.getByRole('link', { name: file.name });
    const download = page.waitForEvent('download');
    await link.click();
    expect(await (await download).failure()).toBeNull();
    await exam.getByRole('button', { name: /^#1 / }).click();
    await input.setInputFiles({ ...file, name: 'deadline.dwg' });
    await expect(uploader).toContainText('deadline.dwg');
    await exam.getByRole('button', { name: /^#2 / }).click();
    await expect(uploader).toContainText(file.name);
    await exam.clock.fastForward(3600000);
    await expect(exam.getByText(/已自动提交 1|Automatically submitted 1/)).toBeVisible();
    const history = await page.request.get(`${stack.baseUrl}/api/v1/assessments/${assessment.id}/submissions`);
    const { submissions } = await history.json();
    expect(submissions).toHaveLength(2);
    expect(submissions.find((s: { id: string }) => s.id !== submission.id).answer_payload).toMatchObject({
      content: {}, attachments: [{ name: 'deadline.dwg', size_bytes: file.buffer.length }],
    });
  } finally { await exam.close(); }
});

test('mixed practice: incomplete answers stay editable and the submitted files are available for self-check', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const csrf = (await page.context().cookies()).find(c => c.name === 'simulsys_csrf')!;
  const headers = { 'X-CSRF-Token': csrf.value };
  const created = await page.request.post(stack.baseUrl + '/api/v1/problems', {
    headers, data: {
      title: 'Draw two triangles', statement_md: 'Upload your diagrams and explain their differences.',
      visibility: 'public', plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
      draft_config: {
        answer_mode: 'mixed', mixed_requirement: 'both', max_attachments: 2,
        manual_grading: { mode: 'holistic', max_points: 10 }
      },
    }
  });
  expect(created.status()).toBe(201);
  const { problem } = await created.json();
  const published = await page.request.post(stack.baseUrl + '/api/v1/problems/' + problem.id + '/publish', { headers });
  expect(published.status()).toBe(201);
  await page.goto(stack.baseUrl + '/problems/' + problem.id);
  const text = page.getByTestId('markdown-editor-textarea');
  await text.fill('One triangle has a right angle.');
  const submit = page.getByTestId('submit-answer-button');
  await submit.click();
  await expect(page.getByText(/请上传附件|Attach a file/).first()).toBeVisible();
  const uploader = page.getByTestId('widget-attachment-uploader');
  await expect(uploader).toContainText('50.00 MiB');
  const input = page.getByTestId('attachment-file-input');
  const files = ['first.pdf', 'second.pdf', 'third.pdf'].map(name => ({ name, mimeType: 'application/pdf', buffer: Buffer.from(name) }));
  await input.setInputFiles(files);
  await expect(page.getByTestId('attachment-error')).toContainText(/数量|count/);
  await input.setInputFiles(files.slice(0, 2));
  await expect(uploader).toContainText('second.pdf');
  await expect(text).toHaveValue('One triangle has a right angle.');
  await submit.click();
  const answer = page.getByRole('region', { name: /我的作答|My answer/ });
  await expect(answer).toContainText('One triangle has a right angle.');
  await expect(answer.getByRole('link', { name: 'first.pdf' })).toBeVisible();
  await expect(answer.getByRole('link', { name: 'second.pdf' })).toBeVisible();
});
