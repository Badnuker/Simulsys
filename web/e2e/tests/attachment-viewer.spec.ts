import { randomUUID } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { unzipSync } from 'fflate';
import { expect, loginViaUI, reviewQueueEntry, test } from '../support/stack';

test('reviewer reads the submitted pages and downloads the originals without losing unsubmitted marks', async ({ page, browser, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const student = `viewer_${randomUUID().slice(0, 8)}`;
  const password = 'ViewerPass123!';
  const csrf = (await page.context().cookies()).find(c => c.name === 'simulsys_csrf')!;
  async function post(path: string, data: object) {
    const response = await page.request.post(`${stack.baseUrl}/api/v1/${path}`, {
      data, headers: { 'X-CSRF-Token': csrf.value },
    });
    expect(response.status(), await response.text()).toBe(201);
    return response.json();
  }
  await post('admin/users/import', { users: [{ username: student, password, display_name: student, email: `${student}@example.org`, global_role: 'student' }] });
  const { problem } = await post('problems', {
    title: 'Field notes', statement_md: 'Upload your illustrated report.', plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
    draft_config: { answer_mode: 'file', max_attachments: 4, manual_grading: { mode: 'holistic', max_points: 10 } },
  });
  await post(`problems/${problem.id}/publish`, {});
  const { assessment } = await post('assessments', {
    title: student, access_mode: 'public', starts_at: new Date(Date.now() - 60000), ends_at: new Date(Date.now() + 3600000),
    duration_seconds: 3600, late_policy: 'reject', cooldown_seconds: 0, scoring_aggregation: 'best_score',
    during_assessment: 'full_feedback', after_assessment: 'full_feedback',
  });
  await post(`assessments/${assessment.id}/items`, { problem_id: problem.id, ordinal: 1, max_points: 10 });
  const exam = await browser.newPage();
  try {
    await exam.goto('data:text/html,<h1>North</h1><h1 style="break-before:page">South</h1>');
    const files = [
      { name: 'north.png', mimeType: 'image/png', buffer: await exam.getByText('North').screenshot() },
      { name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Field notes') },
      { name: 'south.png', mimeType: 'image/png', buffer: await exam.getByText('South').screenshot() },
      { name: 'report.pdf', mimeType: 'application/pdf', buffer: await exam.pdf() },
    ];
    await loginViaUI(exam, stack.baseUrl, student, password);
    await exam.goto(`${stack.baseUrl}/assessments/${assessment.id}`);
    await exam.getByTestId('start-attempt-btn').click();
    await expect(exam.getByTestId('start-attempt-btn')).not.toBeVisible();
    await expect(exam.getByTestId('attachment-file-input')).toBeEnabled();
    await exam.getByTestId('attachment-file-input').setInputFiles(files);
    await expect(exam.getByTestId('widget-attachment-uploader')).toContainText('report.pdf');
    const submitted = exam.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await exam.getByTestId('assessment-submit-btn').click();
    const { submission } = await (await submitted).json();
    await expect(exam.getByTestId('report-status-value')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
    await page.goto(`${stack.baseUrl}/review?assessmentId=${assessment.id}`);
    await reviewQueueEntry(page, submission.id).click();
    const score = page.getByRole('spinbutton');
    const comment = page.getByRole('textbox', { name: /公开评语|Public Comment/ });
    await score.fill('8.25');
    await comment.fill('Check the figures');
    const north = page.getByRole('button', { name: /north.png/ });
    await expect(north).toBeVisible();
    await expect.poll(() => north.locator('img').evaluate(img => img instanceof HTMLImageElement && img.naturalWidth > 0)).toBe(true);
    await north.scrollIntoViewIfNeeded();
    const position = await north.boundingBox();
    await north.click();
    const viewer = page.getByRole('dialog');
    const image = viewer.getByRole('img', { name: 'north.png' });
    await expect(image).toBeVisible();
    const width = (await image.boundingBox())!.width;
    await viewer.getByRole('button', { name: /放大|Zoom in/ }).click();
    await expect.poll(async () => (await image.boundingBox())!.width).toBeGreaterThan(width);
    await viewer.getByRole('button', { name: /旋转|Rotate/ }).click();
    await expect.poll(async () => (await image.boundingBox())!.height).toBeGreaterThan(width);
    const next = viewer.getByRole('button', { name: /下一个附件|Next attachment/ });
    await next.click();
    await expect(viewer.getByRole('img', { name: 'south.png' })).toBeVisible();
    await next.click();
    await expect(viewer.getByRole('img', { name: /report.pdf.*1.*2/ })).toBeVisible();
    await viewer.getByRole('button', { name: /下一页|Next page/ }).click();
    await expect(viewer.getByRole('img', { name: /report.pdf.*2.*2/ })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(viewer).not.toBeVisible();
    await expect(north).toBeFocused();
    expect(await north.boundingBox()).toEqual(position);
    await expect(score).toHaveValue('8.25');
    await expect(comment).toHaveValue('Check the figures');
    const notes = page.getByRole('link', { name: 'notes.txt' });
    await expect(page.getByRole('listitem').filter({ has: notes })).toContainText(/text\/plain.*11 B/);
    const single = page.waitForEvent('download');
    await notes.click();
    expect(await readFile(await (await single).path())).toEqual(files[1].buffer);
    const archive = page.waitForEvent('download');
    await page.getByRole('link', { name: /打包下载|Download all/ }).click();
    const zip = await archive;
    expect(zip.suggestedFilename()).toBe('attachments.zip');
    const contents = unzipSync(await readFile(await zip.path()));
    expect(Object.keys(contents)).toHaveLength(files.length);
    for (const file of files) {
      const name = Object.keys(contents).find(entry => entry.endsWith(file.name));
      expect(name).toBeDefined();
      expect(Buffer.from(contents[name!])).toEqual(file.buffer);
    }
    await exam.setViewportSize({ width: 390, height: 760 });
    await exam.getByRole('button', { name: /report.pdf/ }).click();
    await expect(exam.getByRole('dialog').getByRole('img', { name: /report.pdf.*1.*2/ })).toBeVisible();
    await exam.getByRole('button', { name: /关闭预览|Close preview/ }).click();
    await expect(exam.getByRole('dialog')).not.toBeVisible();
  } finally {
    await exam.close();
  }
});
