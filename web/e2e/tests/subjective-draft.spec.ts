import { expect, loginViaUI, logoutViaUI, test } from '../support/stack';

test('an instructor can resume incomplete work, resolve publishing issues and freeze the reviewed draft', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.goto(`${stack.baseUrl}/admin/users`);
  await page.getByTestId('open-user-import').click();
  await page.getByTestId('batch-import-textarea').fill([
    'username,email,display_name,password,global_role',
    'draft_author,draft_author@simulsys.local,Author,InstPass123!,instructor',
  ].join('\n'));
  await page.locator('form button[type="submit"]').click();
  await expect(page.locator('table')).toContainText('draft_author');
  await logoutViaUI(page);
  await loginViaUI(page, stack.baseUrl, 'draft_author', 'InstPass123!');
  await page.goto(`${stack.baseUrl}/authoring/problems`);
  await page.getByTestId('authoring-new-problem-btn').click();
  await page.getByRole('button', { name: /空白主观题|Blank subjective problem/ }).click();
  const stem = page.getByRole('textbox', { name: '题干', exact: true });
  const title = page.getByRole('textbox', { name: '题目标题', exact: true });
  const maximum = page.getByRole('spinbutton', { name: '整体满分' });
  const publish = page.getByRole('button', { name: '校验并发布版本' });
  const issues = page.getByRole('region', { name: '发布检查' });
  await expect(page.getByRole('tab', { name: '题目内容 (2)' })).toBeVisible();
  await stem.fill('$$x^2=4$$');
  await expect(title).toHaveValue('');
  await page.getByRole('tab', { name: '答案与评分' }).click();
  await maximum.fill('');
  await maximum.blur();
  await page.keyboard.press('Control+s');
  await expect(page.getByText('草稿已保存', { exact: true })).toBeVisible();
  await page.reload();
  await expect(stem).toHaveValue('$$x^2=4$$');
  await expect(page.getByRole('tab', { name: '答案与评分 (1)' })).toBeVisible();
  await expect(publish).toBeDisabled();
  await page.getByRole('button', { name: '考生预览' }).click();
  await issues.getByRole('button', { name: /整体满分/ }).click();
  await expect(maximum).toBeFocused();
  await expect(maximum).toHaveValue('');
  await maximum.fill('2.555');
  await expect(maximum).toHaveAttribute('aria-invalid', 'true');
  await maximum.fill('2.5');
  await expect(issues.getByRole('button', { name: /整体满分/ })).toHaveCount(0);
  await issues.getByRole('button', { name: /题目标题/ }).click();
  await expect(title).toBeFocused();
  await title.fill('Find both roots');
  for (const [field, button] of [['题目标题', '恢复自动标题'], ['Title', 'Restore automatic title']]) {
    const titleBox = (await page.getByRole('textbox', { name: field, exact: true }).boundingBox())!;
    const restoreBox = (await page.getByRole('button', { name: button }).boundingBox())!;
    expect(restoreBox.y).toBeCloseTo(titleBox.y, 0);
    expect(restoreBox.height).toBeCloseTo(titleBox.height, 0);
    await page.getByTestId('locale-toggle').click();
  }
  await page.getByRole('button', { name: '题目属性' }).click();
  await expect(page.getByRole('form', { name: '题目属性' }).getByRole('button', { name: '应用' })).toBeInViewport();
  await page.getByRole('combobox', { name: '可见性' }).selectOption('public');
  await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();
  await expect(issues).toContainText('自由练习未设置参考答案');
  await publish.click();
  const summary = page.getByRole('dialog', { name: '确认发布' });
  await expect(summary).toContainText('在线作答');
  await expect(summary).toContainText('整体评分 · 2.5 分');
  await expect(summary).toContainText('自由练习未设置参考答案');
  await expect(summary).toContainText('给分说明不向考生展示');
  await expect(summary).toContainText('自由练习不公开参考答案');
  await summary.getByRole('button', { name: '保存并发布' }).click();
  await expect(page.getByRole('button', { name: '版本历史 (1)' })).toBeVisible();
  await stem.fill('Different question');
  await page.getByRole('link', { name: /返回列表/ }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: '取消' }).click();
  await expect(stem).toHaveValue('Different question');
  await page.getByRole('button', { name: '保存草稿' }).click();
  await expect(page.getByText('草稿已保存', { exact: true })).toBeVisible();
  await page.reload();
  await expect(title).toHaveValue('Find both roots');
  await expect(stem).toHaveValue('Different question');
  await page.getByRole('tab', { name: '答案与评分' }).click();
  await expect(maximum).toHaveValue('2.5');
});
