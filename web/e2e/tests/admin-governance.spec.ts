import { createNetworkGate } from '../support/network-gate';
import { expect, loginViaUI, test } from '../support/stack';

test('desktop admin safeguards changes and recovers without losing the operational context', async ({ page, stack }, info) => {
  await page.setViewportSize({ width: 1120, height: 640 });
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.goto(stack.baseUrl + '/admin/ops');
  const node = page.getByRole('button', { name: stack.nodeName });
  await expect(node).toBeVisible();
  await page.screenshot({ path: info.outputPath('alpha-11-ops-zh.png'), fullPage: true });
  await node.press('Enter');
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('最近心跳');
  await page.keyboard.press('Escape');
  await expect(node).toBeFocused();
  await page.getByRole('link', { name: '管理节点与插件' }).click();
  const revoke = page.getByRole('button', { name: '吊销凭据' });
  await revoke.press('Enter');
  const confirmation = page.getByRole('alertdialog');
  await expect(confirmation).toContainText(stack.nodeName);
  await expect(confirmation.getByRole('button', { name: '取消' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(revoke).toBeFocused();
  await page.getByTestId('admin-tab-plugins').click();
  await expect(page).toHaveURL(/admin\/plugins$/);
  await page.getByRole('button', { name: '注册 JSON 清单' }).click();
  await dialog.getByRole('textbox').fill('{"version":"1.0.0"}');
  await page.goBack();
  await expect(confirmation).toContainText('放弃未保存的修改');
  await page.keyboard.press('Escape');
  await expect(dialog.getByRole('textbox')).toHaveValue('{"version":"1.0.0"}');
  await page.mouse.click(70, 125);
  await confirmation.getByRole('button', { name: '放弃修改' }).click();
  await expect(dialog).toBeHidden();

  await page.goto(stack.baseUrl + '/admin/users');
  await page.getByTestId('open-user-import').click();
  const csv = [
    'username,email,display_name,password,global_role',
    'lab_assistant,lab_assistant@example.org,Lab Assistant,TestOnly123!,student',
  ].join('\n');
  await dialog.getByRole('textbox').fill(csv);
  const gate = await createNetworkGate(page, '**/api/v1/admin/users/import', { times: 1 });
  const submit = dialog.getByRole('button', { name: '执行批量导入' });
  await submit.click();
  await gate.abort();
  await expect(dialog.getByRole('alert')).toBeVisible();
  await expect(dialog.getByRole('textbox')).toHaveValue(csv);
  await gate.dispose();
  await submit.click();
  await expect(page.getByRole('status')).toContainText('1');
  const role = page.getByRole('combobox', { name: /lab_assistant/ });
  await role.selectOption('instructor');
  await expect(confirmation).toContainText('lab_assistant');
  await page.keyboard.press('Escape');
  await expect(role).toHaveValue('student');
  await expect(role).toBeFocused();
  await role.selectOption('instructor');
  await confirmation.getByRole('button', { name: '确认变更' }).click();
  await expect(role).toHaveValue('instructor');
  await page.reload();
  await expect(role).toHaveValue('instructor');

  await page.setViewportSize({ width: 1440, height: 850 });
  await page.getByTestId('theme-toggle').click();
  await page.getByTestId('locale-toggle').click();
  await page.goto(stack.baseUrl + '/admin/audit');
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  const action = page.getByRole('button', { name: 'user.batch_imported' }).first();
  await action.press('Enter');
  await expect(dialog).toContainText('Metadata');
  await page.screenshot({ path: info.outputPath('alpha-11-audit-en.png') });
  await page.keyboard.press('Escape');
  await expect(action).toBeFocused();
  await page.getByRole('button', { name: 'Export logs' }).press('Enter');
  const download = page.waitForEvent('download');
  await page.getByRole('menuitem', { name: 'Export CSV' }).press('Enter');
  expect((await download).suggestedFilename()).toBe('audit-logs.csv');
});
