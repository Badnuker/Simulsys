import { clearAnswer } from '../support/solve';
import { randomUUID } from 'node:crypto';
import type { Page } from '@playwright/test';
import { expect, loginViaUI, reviewQueueEntry, startTimedAttempt, test } from '../support/stack';
import { createNetworkGate } from '../support/network-gate';

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64');

async function dropImage(page: Page, editor = page.getByTestId('markdown-editor-textarea')) {
  const transfer = await page.evaluateHandle(bytes => {
    const data = new DataTransfer();
    data.items.add(new File([new Uint8Array(bytes)], 'diagram.png', { type: 'image/png' }));
    return data;
  }, [...png]);
  await editor.dispatchEvent('drop', { dataTransfer: transfer });
}

test('group files stay with each member across clears, switching, review and self-check', async ({ page, browser, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const username = `portfolio_${randomUUID().slice(0, 8)}`;
  const password = 'PortfolioPass123!';
  const csrf = (await page.context().cookies()).find(c => c.name === 'simulsys_csrf')!;
  async function create(path: string, data: object) {
    const response = await page.request.post(stack.baseUrl + '/api/v1/' + path, { data, headers: { 'X-CSRF-Token': csrf.value } });
    expect(response.status(), await response.text()).toBe(201);
    return response.json();
  }
  await create('admin/users/import', { users: [{ username, password, display_name: username, email: username + '@example.org', global_role: 'student' }] });
  const { problem } = await create('problems', { title: username, visibility: 'public', problem_kind: 'group', statement_md: 'Portfolio' });
  const items = [
    { member_id: 'essay', settings: { answer_mode: 'online', min_words: 2 } },
    { member_id: 'pdf', settings: { answer_mode: 'file', allowed_extensions: ['.pdf'], max_attachments: 1 } },
    { member_id: 'photos', settings: { answer_mode: 'file', allowed_extensions: ['.png'], max_attachments: 3 } },
  ].map(({ member_id, settings }) => ({
    member_id, title: member_id, statement_md: `Submit ${member_id}.`, points: 10,
    plugin_id: 'builtin.subjective', plugin_version: '1.0.0', draft_config: { ...settings, manual_grading: { mode: 'holistic', max_points: 10 } }
  }));
  await create(`problems/${problem.id}/group/inline-members`, { items });
  await create(`problems/${problem.id}/publish`, {});
  const { assessment } = await create('assessments', {
    title: username, access_mode: 'public', starts_at: new Date(Date.now() - 60000), ends_at: new Date(Date.now() + 3600000),
    duration_seconds: 3600, late_policy: 'reject', cooldown_seconds: 0, scoring_aggregation: 'best_score',
    during_assessment: 'full_feedback', after_assessment: 'full_feedback',
  });
  for (const ordinal of [1, 2]) await create('assessments/' + assessment.id + '/items', { problem_id: problem.id, ordinal, max_points: 30 });
  const exam = await browser.newPage();
  const member = (id: string) => exam.getByTestId(`group-member-section-${id}`);
  const report = (id: string) => exam.getByTestId(`group-member-report-${id}`);
  const text = member('essay').getByTestId('markdown-editor-textarea');
  const pdf = member('pdf').getByTestId('attachment-file-input');
  const file = { name: 'paper.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.7') };
  const pictures = ['one.png', 'two.png', 'three.png'].map(name => ({ name, mimeType: 'image/png', buffer: png }));
  async function answer(assessmentItem = false) {
    const progress = exam.getByTestId(assessmentItem ? 'assessment-answer-sheet-progress' : 'group-answer-sheet-progress');
    await expect(progress).toContainText(assessmentItem ? '0 / 6' : '0 / 3');
    await expect(member('essay').getByTestId('attachment-file-input')).toHaveCount(0);
    await dropImage(exam, text);
    await expect(exam.getByTestId('group-member-progress-essay')).toBeVisible();
    await text.press('End');
    await text.pressSequentially(' My explanation');
    await expect(progress).toContainText(assessmentItem ? '1 / 6' : '1 / 3');
    if (!assessmentItem) {
      await exam.getByTestId('group-submit-btn').click();
      await expect(member('pdf').getByRole('alert')).toContainText(/请上传附件|Attach a file/, { timeout: 2500 });
      await expect(member('pdf').getByRole('button', { name: /选择并上传文件|Choose & Upload File/ })).toBeFocused();
    }
    await pdf.setInputFiles(file);
    await expect(progress).toContainText(assessmentItem ? '2 / 6' : '2 / 3');
    await expect(member('photos')).not.toContainText(file.name);
    await member('photos').getByTestId('attachment-file-input').setInputFiles(pictures);
    await expect(progress).toContainText(assessmentItem ? '3 / 6' : '3 / 3');
    await clearAnswer(exam, 'pdf');
    await expect(progress).toContainText(assessmentItem ? '2 / 6' : '2 / 3');
    await exam.reload();
    if (assessmentItem) await exam.getByRole('button', { name: /^#2 / }).click();
    await expect(progress).toContainText(assessmentItem ? '2 / 6' : '2 / 3');
    await expect(member('essay').getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await expect(member('pdf')).not.toContainText(file.name);
    await expect(member('photos')).toContainText('three.png');
    await expect(pdf).toBeEnabled();
    await pdf.setInputFiles(file);
    await expect(progress).toContainText(assessmentItem ? '3 / 6' : '3 / 3');
    await exam.getByTestId('group-submit-btn').click();
    await expect(report('pdf').getByRole('link', { name: file.name })).toBeVisible();
    await expect(report('photos')).not.toContainText(file.name);
    await expect(report('essay').getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await expect(report('photos').getByRole('link', { name: 'three.png' })).toBeVisible();
  }
  try {
    await loginViaUI(exam, stack.baseUrl, username, password);
    await exam.goto(stack.baseUrl + '/problems/' + problem.id);
    await answer();
    await exam.clock.install();
    await exam.goto(stack.baseUrl + '/assessments/' + assessment.id);
    const attempt = await createNetworkGate(exam, url => url.pathname.endsWith('/attempts'), { times: 1 });
    try {
      await exam.getByTestId('start-attempt-btn').click();
      await attempt.waitForRequest();
      await expect(pdf).toBeDisabled();
      await attempt.release();
      await expect(pdf).toBeEnabled();
    } finally { await attempt.dispose(); }
    const gate = await createNetworkGate(exam, url => url.pathname.endsWith('/uploads/attachments'), { times: 1 });
    try {
      await pdf.setInputFiles(file);
      await gate.waitForRequest();
      await exam.getByRole('button', { name: /^#2 / }).click();
      await expect(pdf).toBeEnabled();
      const arrived = exam.waitForResponse(r => r.url().includes('/uploads/attachments'));
      await gate.release();
      expect((await arrived).ok()).toBeTruthy();
    } finally { await gate.dispose(); }
    const submitted = exam.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await answer(true);
    const { submission } = await (await submitted).json();
    await page.goto(stack.baseUrl + '/review?assessmentId=' + assessment.id);
    await reviewQueueEntry(page, submission.id).click();
    await page.getByTestId('review-member-tab-essay').click();
    await expect(page.getByRole('img', { name: /正文图片|Inline image/ })).toHaveJSProperty('naturalWidth', 1);
    await expect(page.getByRole('link', { name: file.name })).toHaveCount(0);
    await page.getByTestId('review-member-tab-pdf').click();
    await expect(page.getByRole('link', { name: file.name })).toBeVisible();
    await expect(page.getByRole('link', { name: 'one.png' })).toHaveCount(0);
    await page.getByTestId('review-member-tab-photos').click();
    await expect(page.getByRole('link', { name: file.name })).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'one.png' })).toBeVisible();
    const archive = page.getByRole('link', { name: /打包|ZIP/i });
    expect((await page.request.get(stack.baseUrl + await archive.getAttribute('href'))).status()).toBe(200);

    // Hand in the inactive item’s file-only draft without resubmitting the other item.
    await exam.getByRole('button', { name: /^#1 / }).click();
    await expect(exam.getByTestId('assessment-answer-sheet-progress')).toContainText('3 / 6');
    await expect(pdf).toBeEnabled();
    await pdf.setInputFiles({ ...file, name: 'deadline.pdf' });
    await expect(member('pdf')).toContainText('deadline.pdf');
    await exam.getByRole('button', { name: /^#2 / }).click();
    await expect(member('pdf')).toContainText('paper.pdf');
    const scheduled = exam.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await exam.clock.fastForward(3600000);
    const automatic = await scheduled;
    expect(automatic.status()).toBe(201);
    const { submission: saved } = await automatic.json();
    await page.reload();
    await reviewQueueEntry(page, saved.id).click();
    await page.getByTestId('review-member-tab-pdf').click();
    await expect(page.getByRole('link', { name: 'deadline.pdf' })).toBeVisible();
    await expect(page.getByRole('link', { name: file.name })).toHaveCount(0);
  } finally { await exam.close(); }
});

test('inline images leave the required PDF slot free and survive hand-in, review and history', async ({ page, browser, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const username = `drawing_${randomUUID().slice(0, 8)}`;
  const password = 'DrawingPass123!';
  const csrf = (await page.context().cookies()).find(c => c.name === 'simulsys_csrf')!;
  async function create(path: string, data: object) {
    const response = await page.request.post(stack.baseUrl + '/api/v1/' + path, { data, headers: { 'X-CSRF-Token': csrf.value } });
    expect(response.status(), await response.text()).toBe(201);
    return response.json();
  }
  await create('admin/users/import', { users: [{ username, password, display_name: username, email: username + '@example.org', global_role: 'student' }] });
  await page.goto(stack.baseUrl + '/authoring/problems');
  await page.getByTestId('authoring-new-problem-btn').click();
  const created = page.waitForResponse(r => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST');
  await page.getByTestId('quick-create-card-builtin.subjective').click();
  const { problem } = await (await created).json();
  await page.getByRole('textbox', { name: /^(题干|Question stem)$/ }).fill('Draw a diagram and attach your report.');
  await page.getByRole('tab', { name: /作答设置|Answer settings/ }).click();
  await page.getByRole('radio', { name: /在线作答与附件|Online answer and attachments/ }).check();
  const images = page.getByRole('checkbox', { name: /允许正文图片|Allow inline images/ });
  await expect(images).toBeChecked({ timeout: 3000 });
  await images.uncheck();
  await expect(page.getByRole('region', { name: /考生预览|Student preview/ })).toContainText(/不允许正文图片|Inline images are disabled/);
  await images.check();
  await page.getByRole('combobox', { name: /必填规则|Required answers/ }).selectOption('both');
  await page.getByRole('spinbutton', { name: /附件数量上限|File count limit/ }).fill('1');
  await page.getByRole('spinbutton', { name: /附件总大小|Total size limit/ }).fill('1');
  await page.getByRole('textbox', { name: /自定义扩展名|Custom extension/ }).fill('pdf');
  await page.getByRole('button', { name: /添加类型|Add type/ }).click();
  await page.getByTestId('publish-revision-btn').click();
  const published = page.waitForResponse(r => r.url().endsWith('/publish'));
  await page.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
  expect((await published).status()).toBe(201);
  const { assessment } = await create('assessments', {
    title: username, access_mode: 'public', starts_at: new Date(Date.now() - 60000), ends_at: new Date(Date.now() + 3600000),
    duration_seconds: 3600, late_policy: 'reject', cooldown_seconds: 0, scoring_aggregation: 'best_score',
    during_assessment: 'full_feedback', after_assessment: 'full_feedback',
  });
  for (const ordinal of [1, 2]) await create('assessments/' + assessment.id + '/items', { problem_id: problem.id, ordinal, max_points: 10 });
  const exam = await browser.newPage();
  try {
    await loginViaUI(exam, stack.baseUrl, username, password);
    await exam.clock.install();
    await exam.goto(stack.baseUrl + '/assessments/' + assessment.id);
    await startTimedAttempt(exam);
    const text = exam.getByTestId('markdown-editor-textarea');
    const preview = exam.getByTestId('markdown-editor-preview');
    const gate = await createNetworkGate(exam, url => url.pathname.endsWith('/uploads/attachments'), { times: 1 });
    try {
      await dropImage(exam);
      await gate.waitForRequest();
      await exam.getByRole('button', { name: /^#2 / }).click();
      await text.fill('Work in progress');
      const arrived = exam.waitForResponse(r => r.url().includes('/uploads/attachments'));
      await gate.release();
      expect((await arrived).ok()).toBeTruthy();
      await expect(text).toHaveValue('Work in progress');
    } finally { await gate.dispose(); }
    await text.clear();
    await exam.context().grantPermissions(['clipboard-read', 'clipboard-write']);
    await exam.evaluate(async bytes => {
      const image = new Blob([new Uint8Array(bytes)], { type: 'image/png' });
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': image })]);
    }, [...png]);
    await text.press('ControlOrMeta+v');
    await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await expect(exam.getByTestId('markdown-word-count')).toContainText(': 0');
    await expect(exam.getByTestId('widget-markdown-editor')).toContainText(/请上传附件|Attach a file/);
    await exam.getByTestId('attachment-file-input').setInputFiles({ name: 'report.pdf', mimeType: 'application/pdf', buffer: Buffer.alloc(1048576, '%PDF-1.7\n') });
    await expect(exam.getByTestId('widget-attachment-uploader')).toContainText('report.pdf');
    const submitted = exam.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await exam.getByTestId('assessment-submit-btn').click();
    const { submission } = await (await submitted).json();
    await expect(exam.getByTestId('report-status-value')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
    await expect(exam.getByTestId('subpage-report').getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await page.goto(stack.baseUrl + '/review?assessmentId=' + assessment.id);
    await reviewQueueEntry(page, submission.id).click();
    await expect(page.getByRole('link', { name: 'report.pdf' })).toBeVisible();
    await expect(page.getByRole('img', { name: /正文图片|Inline image/ })).toHaveJSProperty('naturalWidth', 1);
    await exam.getByRole('button', { name: /^#1 / }).click();
    await expect(text).toHaveValue('');
    await dropImage(exam);
    await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await exam.getByRole('button', { name: /^#2 / }).click();
    await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await expect(exam.getByTestId('widget-attachment-uploader')).toContainText('report.pdf');
    await exam.clock.fastForward(3600000);
    await expect(exam.getByText(/已自动提交 1|Automatically submitted 1/)).toBeVisible();
    await exam.getByTestId('subtab-submissions').click();
    await exam.getByRole('link', { name: /查看报告 #2|View Report #2/ }).click();
    await expect(exam.getByTestId('subpage-report').getByRole('img')).toHaveJSProperty('naturalWidth', 1);
    await expect(exam.getByTestId('subpage-report').getByRole('link', { name: 'report.pdf' })).toBeVisible();
    await expect.poll(async () => {
      const result = await page.request.get(`${stack.baseUrl}/api/v1/assessments/${assessment.id}/submissions`);
      return (await result.json()).submissions.map((s: { effective_status: string }) => s.effective_status);
    }).toEqual(['AwaitingReview', 'AwaitingReview']);
    await page.reload();
    const history = await page.request.get(`${stack.baseUrl}/api/v1/assessments/${assessment.id}/submissions`);
    const { submissions } = await history.json();
    const automatic = submissions.find((s: { id: string }) => s.id !== submission.id);
    await reviewQueueEntry(page, automatic.id).click();
    await expect(page.getByRole('img', { name: /正文图片|Inline image/ })).toHaveJSProperty('naturalWidth', 1);
    await expect(page.getByText(/请上传附件|Attach a file/)).toBeVisible();
  } finally { await exam.close(); }
});

test('image-only practice restores the draft, clears, self-checks and never fetches external images', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const csrf = (await page.context().cookies()).find(c => c.name === 'simulsys_csrf')!;
  const headers = { 'X-CSRF-Token': csrf.value };
  const external: string[] = [];
  await page.route('https://example.org/**', route => { external.push(route.request().url()); return route.abort(); });
  async function open(config: object) {
    const created = await page.request.post(stack.baseUrl + '/api/v1/problems', {
      headers, data: {
        title: 'Draw a figure', statement_md: 'Draw a figure', visibility: 'public', plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
        draft_config: { answer_mode: 'online', manual_grading: { mode: 'holistic', max_points: 10 }, ...config },
      }
    });
    expect(created.status()).toBe(201);
    const { problem } = await created.json();
    const published = await page.request.post(stack.baseUrl + '/api/v1/problems/' + problem.id + '/publish', { headers });
    expect(published.status()).toBe(201);
    await page.goto(stack.baseUrl + '/problems/' + problem.id);
  }
  await open({});
  const text = page.getByTestId('markdown-editor-textarea');
  const preview = page.getByTestId('markdown-editor-preview');
  const submit = page.getByTestId('submit-answer-button');
  const gate = await createNetworkGate(page, url => url.pathname.endsWith('/uploads/attachments'), { times: 1 });
  try {
    await dropImage(page);
    await gate.waitForRequest();
    await clearAnswer(page);
    const arrived = page.waitForResponse(r => r.url().includes('/uploads/attachments'));
    await gate.release();
    expect((await arrived).ok()).toBeTruthy();
    await expect(text).toHaveValue('');
  } finally { await gate.dispose(); }
  await dropImage(page);
  await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await page.reload();
  await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await text.clear();
  await expect(preview.getByRole('img')).toHaveCount(0);
  await submit.click();
  await expect(text).toBeFocused();
  await dropImage(page);
  await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  const reference = await text.inputValue();
  await submit.click();
  const own = page.getByRole('region', { name: /我的作答|My answer/ });
  await expect(own.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await page.reload();
  await expect(own.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await open({ allow_inline_images: false });
  await expect(page.getByTestId('widget-markdown-editor')).toContainText(/不允许正文图片|Inline images are disabled/);
  await dropImage(page);
  await text.fill(reference + '\n![disabled](https://example.org/diagram.png)\n<img src="https://example.org/raw.png">');
  await expect(preview).toContainText(/图片不可用|Image unavailable/);
  await expect(preview.getByRole('img')).toHaveCount(0);
  await submit.click();
  await expect(text).toBeFocused();
  await text.press('End');
  await text.press('Enter');
  await text.pressSequentially('[read more](https://example.org/info)');
  await expect(preview.getByRole('link', { name: 'read more' })).toHaveAttribute('href', 'https://example.org/info');
  await submit.click();
  await expect(own.getByRole('link', { name: 'read more' })).toBeVisible();
  await expect(own.getByRole('img')).toHaveCount(0);
  expect(external).toEqual([]);
});
