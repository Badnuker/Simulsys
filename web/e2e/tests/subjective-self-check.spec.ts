import { randomUUID } from 'node:crypto';
import { expect, loginViaUI, test } from '../support/stack';

test('free practice compares immutable answers on desktop and mobile without assigning marks', async ({ browser, page, stack }) => {
  const { baseUrl, adminUser, adminPass } = stack;
  const student = `practice_${randomUUID().slice(0, 8)}`;
  const password = 'PracticePass123!';
  const teacher = await browser.newPage();
  try {
    await loginViaUI(teacher, baseUrl, adminUser, adminPass);
    const csrf = (await teacher.context().cookies(baseUrl)).find(cookie => cookie.name === 'simulsys_csrf');
    if (!csrf) throw new Error('Missing CSRF cookie');
    const imported = await teacher.request.post(`${baseUrl}/api/v1/admin/users/import`, {
      headers: { 'X-CSRF-Token': csrf.value },
      data: { users: [{ username: student, password, display_name: student, email: `${student}@simulsys.local`, global_role: 'student' }] },
    });
    expect(imported.status(), await imported.text()).toBe(201);
    await teacher.goto(`${baseUrl}/authoring/problems`);
    await teacher.getByTestId('authoring-new-problem-btn').click();
    const created = teacher.waitForResponse(r => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST');
    await teacher.getByTestId('quick-create-card-builtin.subjective').click();
    const { problem } = await (await created).json();
    await teacher.getByRole('textbox', { name: /^(题干|Question stem)$/ }).fill('Explain how rainbows form.');
    await teacher.getByText(/^(题目属性|Problem properties)$/).click();
    await teacher.getByRole('combobox', { name: /可见性|Visibility/ }).selectOption('public');
    await teacher.getByRole('button', { name: /^(应用|Apply)$/ }).click();
    await teacher.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
    const open = teacher.getByRole('checkbox', { name: /自由练习提交后公开参考答案|Show the reference answer after practice/ });
    await open.check();
    await expect(teacher.getByText(/尚未填写参考答案|No reference answer yet/)).toBeVisible();
    const reference = teacher.getByRole('textbox', { name: /参考答案|Reference answer/ });
    await teacher.getByRole('combobox', { name: /评分方式|Scoring mode/ }).selectOption('analytic');
    await teacher.getByRole('textbox', { name: /评分项名称|Item name/ }).fill('Optical mechanism');
    await teacher.getByRole('combobox', { name: /作答时公开|Show while answering/ }).selectOption('names');
    const publish = async () => {
      const published = teacher.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
      await teacher.getByTestId('publish-revision-btn').click();
      await teacher.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
      expect((await published).status()).toBe(201);
    };
    await publish();
    await loginViaUI(page, baseUrl, student, password);
    const url = `${baseUrl}/problems/${problem.id}`;
    const editor = page.getByTestId('markdown-editor-textarea');
    const submit = async (answer: string) => {
      await editor.fill(answer);
      await page.getByTestId('submit-answer-button').click();
      await expect(page.getByTestId('report-verdict-value')).toHaveText(/自主对照|Self-check/);
      await expect(page.getByTestId('report-status-value')).toHaveText(/已完成|Completed/);
      await expect(page.getByTestId('report-score-value')).toHaveText(/不计分|Not scored/);
      await expect(page.getByTestId('subpage-report')).toContainText(answer);
      await expect(page.getByRole('spinbutton')).toHaveCount(0);
    };
    await page.goto(url);
    await submit('First explanation');
    await expect(page.getByText(/未设置参考答案|No reference answer was provided/)).toBeVisible();
    await reference.fill('Sunlight undergoes **dispersion**.');
    await open.uncheck();
    await publish();
    await page.goto(url);
    await submit('Second explanation');
    await expect(page.getByText(/参考答案暂未开放|The reference answer is not available/)).toBeVisible();
    await expect(page.locator('body')).not.toContainText('dispersion');
    await open.check();
    await publish();
    await page.goto(url);
    await expect(page.locator('body')).not.toContainText('dispersion');
    await submit('Light bends in water');
    const answer = page.getByRole('region', { name: /我的作答|My answer/ });
    const solution = page.getByRole('region', { name: /参考答案|Reference answer/ });
    await expect(solution).toContainText('dispersion');
    await expect(answer).toContainText('Light bends in water');
    expect((await solution.boundingBox())!.x).toBeGreaterThan((await answer.boundingBox())!.x);
    await page.getByText(/^(查看原题|Show original question)$/).click();
    await expect(page.getByTestId('subpage-report').getByRole('listitem').filter({ hasText: 'Optical mechanism' })).toHaveText('Optical mechanism');
    await expect(page.getByText('Explain how rainbows form.', { exact: true }).last()).toBeVisible();
    await page.setViewportSize({ width: 390, height: 844 });
    expect((await solution.boundingBox())!.y).toBeGreaterThan((await answer.boundingBox())!.y);
    await page.getByRole('button', { name: /再次练习|Practice again/ }).click();
    await expect(editor).toHaveValue('');
    await submit('Refraction and reflection');
    await page.getByTestId('subtab-submissions').click();
    const history = page.getByTestId('subpage-submissions').getByRole('row').filter({ hasText: /自主对照|Self-check/ });
    await expect(history).toHaveCount(4);
    await history.nth(1).getByRole('button', { name: /查看报告|View Report/ }).click();
    await page.reload();
    await expect(answer).toContainText('Light bends in water');
    await expect(answer).not.toContainText('Refraction and reflection');
    await expect(solution).toContainText('dispersion');
    await page.goto(`${baseUrl}/submissions`);
    await page.getByTestId('submissions-verdict-filter').selectOption('SelfCheck');
    await expect(page.getByTestId('submissions-table').getByRole('row').filter({ hasText: /不计分|Not scored/ })).toHaveCount(4);
  } finally {
    await teacher.close();
  }
});
