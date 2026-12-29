import { randomUUID } from 'node:crypto';
import { expect, loginViaUI, test } from '../support/stack';
import { createNetworkGate } from '../support/network-gate';

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64');

test('subjective images: a teacher controls disclosure and students retain the archived image-only question', async ({ browser, page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const csrf = (await page.context().cookies(stack.baseUrl)).find(cookie => cookie.name === 'simulsys_csrf')!;
  const username = `figure_${randomUUID().slice(0, 8)}`;
  const password = 'PracticePass123!';
  const users = await page.request.post(`${stack.baseUrl}/api/v1/admin/users/import`, {
    headers: { 'X-CSRF-Token': csrf.value },
    data: { users: [{ username, password, display_name: username, email: `${username}@simulsys.local`, global_role: 'student' }] },
  });
  expect(users.status()).toBe(201);
  await page.goto(`${stack.baseUrl}/authoring/problems`);
  await page.getByTestId('authoring-new-problem-btn').click();
  const created = page.waitForResponse(r => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST');
  await page.getByTestId('quick-create-card-builtin.subjective').click();
  const { problem } = await (await created).json();
  await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
  await page.getByRole('checkbox', { name: /自由练习提交后公开参考答案|Show the reference answer after practice/ }).check();
  const reference = page.getByRole('textbox', { name: /参考答案|Reference answer/ });
  const notes = page.getByRole('textbox', { name: /整体给分说明|Overall grading notes/ });
  const insert = page.getByRole('button', { name: /插入图片|Insert image/ }).first();
  await expect(insert).toBeVisible({ timeout: 4000 });
  const chooser = page.waitForEvent('filechooser');
  await insert.click();
  await (await chooser).setFiles({ name: 'figure.png', mimeType: 'image/png', buffer: png });
  await expect(reference).toHaveValue(/!\[.*\]\(problem-image:/);
  const transfer = await page.evaluateHandle(bytes => {
    const data = new DataTransfer();
    data.items.add(new File([new Uint8Array(bytes)], 'notes.png', { type: 'image/png' }));
    return data;
  }, [...png]);
  await notes.dispatchEvent('drop', { dataTransfer: transfer });
  await expect(notes).toHaveValue(/problem-image:/);
  await notes.press('End');
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.evaluate(async bytes => {
    const image = new Blob([new Uint8Array(bytes)], { type: 'image/png' });
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': image })]);
  }, [...png]);
  await notes.press('ControlOrMeta+v');
  await expect(notes).toHaveValue(/problem-image:.*problem-image:/s);
  await page.getByRole('tab', { name: /模拟评阅|Mock review/ }).click();
  const privateImages = page.getByRole('region', { name: /模拟评阅|Mock review/ }).getByRole('img');
  await expect(privateImages).toHaveCount(3);
  await expect(privateImages.first()).toHaveJSProperty('naturalWidth', 1);
  await expect(privateImages.last()).toHaveJSProperty('naturalWidth', 1);
  await page.getByRole('tab', { name: /考生预览|Student preview/ }).click();
  await expect(page.getByRole('region', { name: /考生预览|Student preview/ }).getByRole('img')).toHaveCount(0);
  await reference.selectText();
  await reference.press('ControlOrMeta+c');
  await page.getByRole('tab', { name: /题目内容|Problem content/ }).click();
  const stem = page.getByRole('textbox', { name: /^(题干|Question stem)$/ });
  const publish = page.getByTestId('publish-revision-btn');
  await stem.press('ControlOrMeta+v');
  await expect(page.getByRole('alertdialog')).toContainText(/考生|students/i);
  await page.getByRole('alertdialog').getByRole('button', { name: /取消|Cancel/i }).click({ timeout: 3000 });
  await expect(stem).toHaveValue('');
  await page.getByRole('button', { name: /复用图片|Reuse image/ }).click();
  await page.getByRole('button', { name: /figure.png/ }).click();
  await expect(page.getByRole('alertdialog')).toContainText(/考生|students/i);
  await page.getByRole('alertdialog').getByRole('button', { name: /公开图片|Share image/i }).click({ timeout: 3000 });
  await expect(stem).toHaveValue(/problem-image:/);
  const preview = page.getByRole('region', { name: /考生预览|Student preview/ });
  await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await stem.press('ControlOrMeta+a');
  await stem.press('Backspace');
  await expect(preview.getByRole('img')).toHaveCount(0);
  await stem.press('ControlOrMeta+z');
  await expect(page.getByRole('alertdialog')).toContainText(/考生|students/i);
  await page.getByRole('alertdialog').getByRole('button', { name: /公开图片|Share image/i }).click({ timeout: 3000 });
  await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await expect(publish).toBeDisabled();
  await page.getByRole('textbox', { name: /^(题目标题|Title)$/ }).fill('Diagram only');
  await page.getByText(/题目属性|Problem properties/).click();
  await page.getByRole('combobox', { name: /可见性|Visibility/i }).selectOption('public');
  await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();
  await publish.click();
  const published = page.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
  await page.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
  const publication = await published;
  expect(publication.status()).toBe(201);
  const { revision } = await publication.json();
  const learner = await browser.newPage();
  try {
    await loginViaUI(learner, stack.baseUrl, username, password);
    await learner.goto(`${stack.baseUrl}/problems/${problem.id}`);
    await expect(learner.getByTestId('solve-layout-split').getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await learner.getByTestId('markdown-editor-textarea').fill('My explanation');
    await learner.getByTestId('submit-answer-button').click();
    await expect(learner.getByTestId('report-verdict-value')).toHaveText(/自主对照|Self-check/);
    const archive = await page.request.post(`${stack.baseUrl}/api/v1/problems/${problem.id}/revisions/${revision.id}/archive`, {
      headers: { 'X-CSRF-Token': csrf.value },
    });
    expect(archive.status()).toBe(200);
    await learner.reload();
    const reference = learner.getByRole('region', { name: /参考答案|Reference answer/ });
    await expect(reference.getByRole('img')).toHaveJSProperty('naturalWidth', 1, { timeout: 4000 });
    await learner.getByText(/^(查看原题|Show original question)$/).click();
    await expect(learner.getByTestId('subpage-report').getByRole('img')).toHaveCount(2);
    await expect(learner.getByTestId('subpage-report').getByRole('img').first()).toHaveJSProperty('naturalWidth', 1);
  } finally {
    await learner.close();
  }
});

test('subjective images: replacing text cancels a late upload and cutting a private image retains the warning', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.goto(`${stack.baseUrl}/authoring/problems`);
  await page.getByTestId('authoring-new-problem-btn').click();
  await page.getByTestId('quick-create-card-builtin.subjective').click();
  const stem = page.getByRole('textbox', { name: /^(题干|Question stem)$/ });
  const insert = async () => {
    const chooser = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: /插入图片|Insert image/ }).first().click();
    await (await chooser).setFiles({ name: 'proof.png', mimeType: 'image/png', buffer: png });
  };
  const gate = await createNetworkGate(page, url => url.pathname.endsWith('/images'), { times: 1 });
  try {
    await insert();
    const upload = await gate.waitForRequest(0);
    await stem.fill('Replaced');
    await upload.release();
    await upload.waitForCancellation();
    await expect(stem).toHaveValue('Replaced');
  } finally {
    await gate.dispose();
  }
  await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
  await insert();
  const reference = page.getByRole('textbox', { name: /参考答案|Reference answer/ });
  await expect(reference).toHaveValue(/problem-image:/);
  await reference.selectText();
  await reference.press('ControlOrMeta+x');
  await expect(reference).toHaveValue('');
  await page.getByRole('tab', { name: /题目内容|Problem content/ }).click();
  await stem.press('ControlOrMeta+v');
  await expect(page.getByRole('alertdialog')).toContainText(/考生|students/i);
  await page.getByRole('alertdialog').getByRole('button', { name: /取消|Cancel/i }).click({ timeout: 3000 });
  await expect(stem).toHaveValue('Replaced');

  await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
  await page.getByRole('combobox', { name: /评分方式|Scoring mode/ }).selectOption('analytic');
  await page.getByRole('button', { name: /展开说明|Show notes/ }).click();
  const itemNotes = page.getByRole('textbox', { name: /分项给分说明|Item grading notes/ });
  await itemNotes.press('ControlOrMeta+v');
  await expect(itemNotes).toHaveValue(/problem-image:/);
  await page.getByRole('tab', { name: /作答设置|Answer settings/ }).click();
  await page.locator('summary').filter({ hasText: /作答要求|Answer instructions/ }).click();
  const instructions = page.getByRole('textbox', { name: /作答要求|Answer instructions/ });
  const template = page.getByRole('textbox', { name: /作答模板|Answer template/ });
  for (const field of [instructions, template]) {
    await field.press('ControlOrMeta+v');
    await expect(page.getByRole('alertdialog')).toContainText(/考生|students/i);
    await page.getByRole('alertdialog').getByRole('button', { name: /取消|Cancel/i }).click({ timeout: 3000 });
    await expect(field).toHaveValue('');
  }
  await instructions.press('ControlOrMeta+v');
  await expect(page.getByRole('alertdialog')).toContainText(/考生|students/i);
  await page.getByRole('alertdialog').getByRole('button', { name: /公开图片|Share image/i }).click({ timeout: 3000 });
  await expect(page.getByRole('region', { name: /考生预览|Student preview/ }).getByRole('img')).toHaveJSProperty('naturalWidth', 1);
});
