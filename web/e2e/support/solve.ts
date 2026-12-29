import type { Page } from '@playwright/test';

export async function clearAnswer(page: Page, member?: string) {
  const name = /清空作答|Clear answer/;
  await page.getByTestId(member ? 'more-member-' + member : 'more-answer').click();
  await page.getByRole('menuitem', { name }).click();
  await page.getByRole('alertdialog').getByRole('button', { name }).click();
}
