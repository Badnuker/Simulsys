import { randomUUID } from 'node:crypto';
import { expect, loginViaUI, test } from '../support/stack';

const starters = [
  { label: /空白主观题|Blank subjective problem/, mode: 'online' },
  { label: /手写解答题|Handwritten solution/, mode: 'mixed' },
  { label: /实验报告题|Lab report/, mode: 'report' },
  { label: /文件提交题|File submission/, mode: 'file' },
] as const;

for (const { label, mode } of starters) {
  test(`subjective templates: ${mode} draft survives reopening and works in practice`, async ({ page, browser, stack }) => {
    const { baseUrl } = stack;
    const suffix = randomUUID().slice(0, 8);
    const teacher = `teacher_${suffix}`;
    const student = `student_${suffix}`;
    const password = 'TemplatesPass123!';
    const admin = await browser.newContext({ baseURL: baseUrl });
    try {
      const login = await admin.request.post('/api/v1/auth/login', { data: { username: stack.adminUser, password: stack.adminPass } });
      expect(login.status()).toBe(200);
      const imported = await admin.request.post('/api/v1/admin/users/import', {
        headers: { 'X-CSRF-Token': (await login.json()).csrf_token },
        data: { users: [{ username: teacher, global_role: 'instructor' }, { username: student, global_role: 'student' }]
          .map(user => ({ ...user, password, display_name: user.username, email: `${user.username}@example.org` })) },
      });
      expect(imported.status(), await imported.text()).toBe(201);
    } finally { await admin.close(); }

    await loginViaUI(page, baseUrl, teacher, password);
    await page.goto(`${baseUrl}/authoring/problems`);
    await page.getByTestId('authoring-new-problem-btn').click();
    const starter = page.getByRole('button', { name: label });
    await expect(starter).toBeVisible({ timeout: 4000 });
    const created = page.waitForResponse(r => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST');
    await starter.click();
    const { problem } = await (await created).json();
    expect(problem.plugin_id).toBe('builtin.subjective');
    const stem = page.getByRole('textbox', { name: /^(题干|Question stem)$/ });
    await stem.fill('Explain the observed result.');
    await page.getByText(/^(题目属性|Problem properties)$/).click();
    await page.getByRole('combobox', { name: /可见性|Visibility/ }).selectOption('public');
    await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();
    const saved = page.waitForResponse(r => r.url().endsWith(`/problems/${problem.id}`) && r.request().method() === 'PATCH');
    await page.getByRole('button', { name: /保存草稿|Save draft/i }).click();
    expect((await saved).status()).toBe(200);
    await page.reload();
    await expect(stem).toHaveValue('Explain the observed result.');
    await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
    if (mode === 'report') {
      await expect(page.getByRole('combobox', { name: /评分方式|Scoring mode/ })).toHaveValue('analytic');
      await expect(page.getByRole('combobox', { name: /作答时公开|Show while answering/ })).toHaveValue('hidden');
      const items = page.getByRole('textbox', { name: /评分项名称|Item name/ });
      await expect(items.first()).toHaveValue('实验方法');
      await expect(items.nth(1)).toHaveValue('实验结果');
      await expect(items.nth(2)).toHaveValue('分析与结论');
    } else {
      await expect(page.getByRole('spinbutton', { name: /整体满分|Holistic maximum/ })).toHaveValue('10');
    }
    await page.getByTestId('publish-revision-btn').click();
    const published = page.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
    await page.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
    expect((await published).status()).toBe(201);

    const practice = await browser.newPage();
    try {
      await loginViaUI(practice, baseUrl, student, password);
      await practice.goto(`${baseUrl}/problems/${problem.id}`);
      const text = practice.getByTestId('markdown-editor-textarea');
      const uploader = practice.getByTestId('widget-attachment-uploader');
      const submit = practice.getByTestId('submit-answer-button');
      const answer = practice.getByRole('region', { name: /我的作答|My answer/ });
      if (mode === 'mixed' || mode === 'file') {
        await expect(uploader).toBeVisible();
        if (mode === 'file') await expect(text).toHaveCount(0);
        else await expect(text).toHaveValue('');
        await submit.click();
        const required = mode === 'mixed' ? /请填写答案或上传附件|Enter an answer or attach a file/ : /请上传附件|Attach a file/;
        await expect(practice.getByText(required).first()).toBeVisible();
        await practice.getByTestId('attachment-file-input').setInputFiles({
          name: 'solution.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.7\nsolution'),
        });
        await expect(uploader).toContainText('solution.pdf');
        await submit.click();
        await expect(answer.getByRole('link', { name: 'solution.pdf' })).toBeVisible();
        if (mode === 'file') return;
        await practice.getByRole('button', { name: /再次练习|Practice again/ }).click();
        await expect(uploader).not.toContainText('solution.pdf');
      } else {
        if (mode === 'report') {
          await expect(text).toHaveValue(/## 实验方法\s+## 实验结果\s+## 分析与结论/);
          await submit.click();
          await expect(text).toBeFocused();
        } else {
          await expect(text).toHaveValue('');
        }
        await expect(uploader).toHaveCount(0);
      }
      await text.fill('The current increased.');
      await submit.click();
      await expect(answer).toContainText('The current increased.');
    } finally { await practice.close(); }
  });
}

test('editing an English lab report leaves the next starter and the first draft independent', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.getByTestId('locale-toggle').click();
  const template = page.getByRole('textbox', { name: /Answer template/ });
  const grading = page.getByRole('tab', { name: /Answers and grading/ });
  const item = page.getByRole('textbox', { name: /Item name/ }).first();
  async function startReport() {
    await page.goto(`${stack.baseUrl}/authoring/problems`);
    await page.getByTestId('authoring-new-problem-btn').click();
    await page.getByRole('button', { name: /Lab report/ }).click();
    await page.getByRole('tab', { name: /Answer settings/ }).click();
    await expect(template).toHaveValue(/## Method\s+## Results\s+## Analysis and conclusion/);
  }
  await startReport();
  const first = page.url();
  await template.fill('## Apparatus');
  await grading.click();
  await item.fill('Circuit design');
  const saved = page.waitForResponse(r => r.url().includes('/api/v1/problems/') && r.request().method() === 'PATCH');
  await page.getByRole('button', { name: /Save draft/i }).click();
  expect((await saved).status()).toBe(200);
  await startReport();
  await grading.click();
  await expect(item).toHaveValue('Method');
  await page.goto(first);
  await grading.click();
  await expect(item).toHaveValue('Circuit design');
  await page.getByRole('tab', { name: /Answer settings/ }).click();
  await expect(template).toHaveValue('## Apparatus');
});
