import { createNetworkGate } from '../support/network-gate';
import { expect, loginViaUI, logoutViaUI, test } from '../support/stack';

test('avatar actions, guarded edits and personal tokens across desktop themes', async ({ page, stack }, info) => {
  await page.setViewportSize({ width: 1120, height: 640 });
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const avatar = page.getByRole('button', { name: /账号菜单/ });
  await avatar.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('menuitem', { name: '个人资料' })).toBeFocused();
  await expect(page.getByRole('menu')).toContainText('管理员');
  await page.screenshot({ path: info.outputPath('avatar-light-zh.png') });
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('menuitem', { name: '账号安全' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/profile#security$/);
  await expect(page.locator('#security')).toBeFocused();
  await page.getByRole('button', { name: '修改登录密码' }).click();
  await page.getByLabel('当前密码').fill('incorrect');
  await page.goBack();
  const discard = page.getByRole('alertdialog', { name: '放弃未保存的修改？' });
  await expect(discard.getByRole('button', { name: '取消' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.getByLabel('当前密码')).toBeFocused();
  await expect(page.getByLabel('当前密码')).toHaveValue('incorrect');
  await page.mouse.click(80, 120);
  await discard.getByRole('button', { name: '放弃修改' }).click();
  await expect(page.getByRole('button', { name: '修改登录密码' })).toBeFocused();

  await page.getByRole('button', { name: '展开侧边栏' }).click();
  await avatar.click();
  await page.getByRole('menuitem', { name: '偏好设置' }).click();
  await page.getByRole('button', { name: '偏好设置' }).click();
  await expect(page.getByRole('button', { name: '保存偏好' })).toBeDisabled();
  await page.getByRole('combobox', { name: '主题' }).selectOption('dark');
  await page.getByRole('combobox', { name: '界面语言' }).selectOption('en-US');
  await page.getByRole('button', { name: '保存偏好' }).click();
  await expect(page.getByRole('status')).toHaveText('Preferences updated.');
  await expect(page.getByRole('button', { name: 'Preferences' })).toBeFocused();
  await page.setViewportSize({ width: 1440, height: 850 });
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.getByRole('button', { name: /Account menu/ }).click();
  await page.getByRole('menuitem', { name: 'API tokens' }).click();
  await expect(page.locator('#tokens')).toBeFocused();
  await page.screenshot({ path: info.outputPath('account-dark-en.png') });
  const issue = page.getByRole('button', { name: 'Issue New Token' });
  await issue.click();
  await page.getByLabel('Token Name').fill('CLI desktop');
  await page.getByRole('checkbox', { name: /problems:read/ }).check();
  const gate = await createNetworkGate(page, '**/api/v1/tokens', { times: 1 });
  try {
    await page.getByRole('button', { name: 'Create Token' }).click();
    const pending = await gate.waitForRequest();
    await expect(page.getByRole('button', { name: 'Creating...' })).toBeDisabled();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog')).toBeVisible();
    await pending.abort();
    await expect(page.getByRole('alert')).toBeVisible();
    await expect(page.getByLabel('Token Name')).toHaveValue('CLI desktop');
  } finally {
    await gate.dispose();
  }
  await page.getByRole('button', { name: 'Create Token' }).click();
  await expect(page.getByRole('dialog', { name: 'Save your new API token now' })).toBeVisible();
  await page.getByRole('button', { name: 'Dismiss' }).click();
  await expect(issue).toBeFocused();
  const row = page.getByRole('row', { name: /CLI desktop/ });
  await row.getByRole('button', { name: 'Revoke' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Confirm Revoke' }).click();
  await expect(row).toContainText('Revoked');
  await logoutViaUI(page);
  await page.goto(`${stack.baseUrl}/profile`);
  await expect(page.getByRole('textbox', { name: /Username/ })).toBeVisible();
});

test('changing a password handles rejection and cancellation before ending the session', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.goto(`${stack.baseUrl}/admin/users`);
  await page.getByTestId('open-user-import').click();
  await page.getByTestId('batch-import-textarea').fill([
    'username,email,display_name,password,global_role',
    'account_student,account_student@simulsys.local,Student,FirstPass123!,student',
  ].join('\n'));
  await page.locator('form button[type="submit"]').click();
  await expect(page.locator('table')).toContainText('account_student');
  await logoutViaUI(page);
  await loginViaUI(page, stack.baseUrl, 'account_student', 'FirstPass123!');
  await page.getByRole('button', { name: /账号菜单/ }).click();
  await page.getByRole('menuitem', { name: '账号安全' }).click();
  await page.getByRole('button', { name: '修改登录密码' }).click();
  const form = page.getByRole('dialog');
  const current = form.getByLabel('当前密码');
  await expect(current).toBeFocused();
  await page.keyboard.press('Shift+Tab');
  await expect(form.getByRole('button', { name: '更新密码' })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(current).toBeFocused();
  await current.fill('WrongPass123!');
  await form.getByLabel('新密码', { exact: true }).fill('UpdatedPass123!');
  await form.getByLabel('确认新密码').fill('UpdatedPass123!');
  const submit = form.getByRole('button', { name: '更新密码' });
  const confirm = page.getByRole('alertdialog').getByRole('button', { name: '更新密码' });
  await submit.click();
  await confirm.click();
  await expect(form.getByRole('alert')).toContainText('当前密码不正确');
  await current.fill('FirstPass123!');
  await submit.click();
  await page.getByRole('alertdialog').getByRole('button', { name: '取消' }).click();
  await expect(submit).toBeFocused();
  await submit.click();
  await confirm.click();
  await expect(page.getByRole('status')).toContainText('密码已更新');
  await loginViaUI(page, stack.baseUrl, 'account_student', 'UpdatedPass123!');
  await expect(page.getByRole('button', { name: /账号菜单/ })).toBeVisible();
});
