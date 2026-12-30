import { randomUUID } from 'node:crypto';
import type { Page } from '@playwright/test';
import { expect, loginViaUI, reviewQueueEntry, startTimedAttempt, test, type StackInfo } from '../support/stack';
import { createNetworkGate } from '../support/network-gate';

const template = '## 起因\n\n## 结论';

async function teacherSession(page: Page, stack: StackInfo) {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const csrf = (await page.context().cookies(stack.baseUrl)).find(c => c.name === 'simulsys_csrf');
  async function post(path: string, data: unknown) {
    const result = await page.request.post(`${stack.baseUrl}/api/v1/${path}`, {
      headers: { 'X-CSRF-Token': csrf!.value }, data,
    });
    expect(result.status(), await result.text()).toBe(201);
    return result.json();
  }
  const username = `words_${randomUUID().slice(0, 8)}`;
  const password = 'CountWords123!';
  await post('admin/users/import', {
    users: [{
      username, password, display_name: username, global_role: 'student', email: `${username}@simulsys.local`,
    }]
  });
  return { post, username, password };
}

interface Teacher {
  post: (path: string, data: unknown) => Promise<{ assessment: { id: string } }>;
}

const essay = {
  title: 'Explain the handshake', statement_md: 'How is a connection established?',
  plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
  draft_config: {
    answer_mode: 'online', min_words: 5, max_words: 5, answer_template_md: template,
    answer_instructions_md: 'Describe each step.', manual_grading: { mode: 'holistic', max_points: 10 },
  },
};

async function examFor({ post }: Teacher, problemIds: string[], during: 'full_feedback' | 'score_and_verdict_only' = 'full_feedback') {
  const now = Date.now();
  const { assessment } = await post('assessments', {
    title: 'Networks', access_mode: 'public', starts_at: new Date(now - 60000).toISOString(),
    ends_at: new Date(now + 7200000).toISOString(), duration_seconds: 3600, late_policy: 'reject',
    cooldown_seconds: 0, scoring_aggregation: 'best_score', during_assessment: during, after_assessment: 'full_feedback',
  });
  for (const [index, problemId] of problemIds.entries()) {
    await post(`assessments/${assessment.id}/items`, { problem_id: problemId, ordinal: index + 1, max_points: 10 });
  }
  return assessment.id;
}

test('one answer sheet submits changed items and retries only the failed item', async ({ page, browser, stack }) => {
  const teacher = await teacherSession(page, stack);
  const { problem } = await teacher.post('problems', {
    title: 'Boolean signals', statement_md: 'Is the signal high?', visibility: 'public',
    plugin_id: 'builtin.objective', plugin_version: '1.0.0', draft_config: { kind: 'true_false', answer_key: true },
  });
  await teacher.post(`problems/${problem.id}/publish`, {});
  const id = await examFor(teacher, [problem.id, problem.id, problem.id], 'score_and_verdict_only');
  await page.goto(`${stack.baseUrl}/assessments/${id}`);
  await expect(page.getByTestId('objective-tf-true').getByRole('radio')).toBeDisabled();
  await expect(page.getByTestId('assessment-submit-btn')).toHaveCount(0);
  await expect(page.getByTestId('start-attempt-btn')).toHaveCount(0);
  const student = await browser.newPage({ viewport: { width: 1120, height: 780 } });
  try {
    await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
    await student.goto(`${stack.baseUrl}/assessments/${id}`);
    await expect(student.getByRole('complementary', { name: /答题卡与提交|Answer Sheet/ }).getByTestId('start-attempt-btn')).toBeVisible();
    await startTimedAttempt(student);
    const next = student.getByRole('button', { name: /下一题|Next/ });
    const prev = student.getByRole('button', { name: /上一题|Previous/ });
    await expect(prev).toBeDisabled();
    await student.getByTestId('objective-tf-true').click();
    await next.click();
    await student.getByTestId('objective-tf-false').click();
    await next.click();
    await expect(next).toBeDisabled();
    await prev.click();
    await expect(student.getByTestId('objective-tf-false').getByRole('radio')).toBeChecked();
    await student.reload();
    const sheet = student.getByRole('complementary', { name: /答题卡与提交|Answer Sheet/ });
    await expect(sheet).toContainText('2 / 3');
    const answered = sheet.getByRole('button', { name: /^#1 / });
    await expect(answered).toHaveAccessibleName(/已答|Answered/i);
    expect(await answered.evaluate(button => getComputedStyle(button, '::after').content)).not.toBe('none');
    const submit = sheet.getByTestId('assessment-submit-btn');
    await submit.click();
    await expect(student.getByRole('dialog')).toContainText('#1, #2');
    const gate = await createNetworkGate(student, '**/items/*/submissions');
    try {
      await student.getByRole('dialog').getByRole('button', { name: /提交作答|Submit answers/i }).click();
      const first = await gate.waitForRequest(0);
      await gate.fulfill(0, { status: 503, json: { error: { code: 'TRANSIENT_INFRA_ERROR', message: 'Try again' } } });
      await gate.release(1);
      await expect(student.getByRole('alert')).toContainText('Try again');
      expect(gate.requests).toHaveLength(2);
      await submit.click();
      expect((await gate.waitForRequest(2)).url).toBe(first.url);
      await gate.release(2);
      await expect(student.getByTestId('subtab-report')).toHaveAttribute('aria-pressed', 'true');
      expect(gate.requests).toHaveLength(3);
    } finally { await gate.dispose(); }
    await student.getByTestId('subtab-submissions').click();
    await expect(student.getByTestId('subpage-submissions').getByRole('link')).toHaveCount(2);
    const history = student.getByTestId('subpage-submissions');
    await history.getByRole('combobox').selectOption({ label: '#2' });
    await expect(history.getByRole('link')).toHaveCount(1);
    const tab = student.context().waitForEvent('page');
    await history.getByRole('link').click({ modifiers: ['ControlOrMeta'] });
    const report = await tab;
    await expect(report.getByRole('region', { name: /我的作答|My answer/ })).toContainText(/错误|False/);
    await expect(report.getByTestId('objective-grade-card')).toHaveCount(0);
    await report.close();
    await student.getByTestId('subtab-report').click();
    const summary = student.getByTestId('assessment-summary');
    await expect(summary).toContainText(/尚未提交|Not submitted/);
    await expect(summary.getByRole('table')).toHaveCount(0);
    await expect(async () => {
      await summary.getByRole('button', { name: /刷新|Refresh/ }).click();
      await expect(summary).toContainText(/已计分 2|Scored 2/, { timeout: 600 });
    }).toPass({ timeout: 8000 });
    await summary.locator('summary').first().click();
    await expect(summary.getByRole('heading', { name: 'Boolean signals' })).toBeVisible();
    await expect(summary.getByRole('region', { name: /我的作答|My answer/ })).toContainText(/正确|True/);
  } finally { await student.close(); }
});
test('deadline handles a switched pre-start draft and keeps a failed hand-in after reload', async ({ page, browser, stack }) => {
  const teacher = await teacherSession(page, stack);
  const { problem } = await teacher.post('problems', { ...essay, visibility: 'public' });
  await teacher.post(`problems/${problem.id}/publish`, {});
  const assessmentId = await examFor(teacher, [problem.id, problem.id]);
  const student = await browser.newPage();
  try {
    await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
    await student.clock.install();
    await student.goto(`${stack.baseUrl}/assessments/${assessmentId}`);
    const answer = student.getByTestId('markdown-editor-textarea');
    await answer.fill('unsent proof');
    await student.getByRole('button', { name: /^#2 / }).click();
    await expect(answer).toHaveValue(template);
    const restored = student.waitForResponse(r => r.url().endsWith('/revision?view=solve') && r.request().method() === 'GET');
    await student.getByTestId('start-attempt-btn').click();
    await restored;
    await expect(student.getByTestId('assessment-submit-btn')).toBeEnabled();
    const gate = await createNetworkGate(student, url => url.pathname.endsWith('/submissions') && url.pathname.includes('/items/'));
    try {
      await student.clock.fastForward(3600000);
      await gate.abort(0);
      await expect(student.getByRole('alert').filter({ hasText: /第 1 题自动提交失败|failed for items 1/ })).toBeVisible();
    } finally {
      await gate.dispose();
    }
    await student.reload();
    await expect(student.getByTestId('markdown-editor-preview')).toContainText('unsent proof');
    await expect(student.getByTestId('assessment-submit-btn')).toBeDisabled();
  } finally {
    await student.close();
  }
});

for (const history of ['delayed', 'failed']) {
  test(`deadline with ${history} history on a switched group never loses inherited answers or files`, async ({ page, browser, stack }) => {
    const teacher = await teacherSession(page, stack);
    const { problem } = await teacher.post('problems', {
      title: 'Portfolio', statement_md: 'Explain the experiment.', visibility: 'public', problem_kind: 'group',
    });
    await teacher.post(`problems/${problem.id}/group/inline-members`, {
      items: [
        { ...essay, member_id: 'edit', points: 5 },
        { ...essay, member_id: 'retain', points: 5, draft_config: { ...essay.draft_config, answer_mode: 'mixed' } },
      ]
    });
    await teacher.post(`problems/${problem.id}/publish`, {});
    const assessmentId = await examFor(teacher, [problem.id, problem.id]);
    const student = await browser.newPage();
    const answers = student.getByTestId('markdown-editor-textarea');
    try {
      await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
      await student.clock.install();
      await student.goto(`${stack.baseUrl}/assessments/${assessmentId}`);
      await startTimedAttempt(student);
      await answers.first().fill('original five word answer here');
      await answers.last().fill('retain these five words please');
      const file = student.getByTestId('attachment-file-input');
      await expect(file).toBeEnabled();
      await file.setInputFiles({ name: 'proof.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.7') });
      await expect(student.getByTestId('uploaded-attachment-0')).toContainText('proof.pdf');
      await expect(answers.last()).toHaveValue('retain these five words please');
      await student.getByTestId('group-submit-btn').click();
      await expect(student.getByTestId('subpage-report')).toBeVisible();

      // Start the history read near the deadline; advancing a full hour with
      // it in flight would expire the request's own timeout as well.
      await student.clock.fastForward(3590000);
      const gate = await createNetworkGate(student, url => url.pathname === '/api/v1/submissions', { times: 1 });
      try {
        await student.reload();
        const held = await gate.waitForRequest();
        await answers.first().fill('revised');
        await student.getByRole('button', { name: /^#2 / }).click();
        await expect(answers.first()).toHaveValue(template);
        await student.clock.fastForward(10000);
        if (history === 'failed') {
          await held.abort();
          await expect(student.getByRole('alert').filter({ hasText: /第 1 题自动提交失败|failed for items 1/ })).toBeVisible({ timeout: 4000 });
        } else {
          await held.release();
          await expect(student.getByText(/已自动提交 1|Automatically submitted 1/)).toBeVisible({ timeout: 4000 });
        }
      } finally { await gate.dispose(); }
      const result = await page.request.get(`${stack.baseUrl}/api/v1/assessments/${assessmentId}/submissions`);
      const { submissions } = await result.json();
      expect(submissions).toHaveLength(history === 'failed' ? 1 : 2);
      if (history === 'delayed') expect(submissions).toContainEqual(expect.objectContaining({
        answer_payload: expect.objectContaining({
          content: { edit: { text: 'revised' }, retain: { text: 'retain these five words please' } },
          attachments: [expect.objectContaining({ member_id: 'retain', name: 'proof.pdf' })],
        }),
      }));
      await student.reload();
      const previews = student.getByTestId('markdown-editor-preview');
      await expect(previews.first()).toContainText('revised');
      await expect(previews.last()).toContainText('retain these five words please');
      await expect(student.getByTestId('uploaded-attachment-0')).toContainText('proof.pdf');
    } finally { await student.close(); }
  });
}

test('deadline retires unsaved answers only after successful submission', async ({ page, browser, stack }) => {
  const teacher = await teacherSession(page, stack);
  const { problem } = await teacher.post('problems', { ...essay, visibility: 'public' });
  await teacher.post(`problems/${problem.id}/publish`, {});
  const assessmentId = await examFor(teacher, [problem.id, problem.id]);
  const student = await browser.newPage();
  try {
    await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
    await student.clock.install();
    await student.goto(`${stack.baseUrl}/assessments/${assessmentId}`);
    await startTimedAttempt(student);
    const answer = student.getByTestId('markdown-editor-textarea');
    await answer.fill('earlier draft');
    await student.evaluate(() => {
      Storage.prototype.setItem = () => { throw new DOMException('Quota exceeded', 'QuotaExceededError'); };
    });
    await answer.fill('first final answer');
    await student.getByRole('button', { name: /^#2 / }).click();
    await answer.fill('second final answer');
    const failure = student.getByText(/本地草稿保存失败|Draft not saved locally/);
    await expect(failure).toBeVisible();
    await student.clock.fastForward(3600000);
    await expect(student.getByText(/已自动提交 2|Automatically submitted 2/)).toBeVisible();
    await expect(student.getByTestId('markdown-editor-preview')).toContainText('second final answer');
    await expect(failure).toBeHidden({ timeout: 2000 });
    await student.getByRole('button', { name: /^#1 / }).click();
    await expect(student.getByTestId('markdown-editor-preview')).toContainText('first final answer');
    await expect(failure).toBeHidden();
    await student.getByRole('button', { name: /^#2 / }).click();
    await student.getByTestId('subtab-submissions').click();
    const tab = student.context().waitForEvent('page');
    await student.getByRole('link', { name: /查看报告 #2|View Report #2/ }).click({ modifiers: ['ControlOrMeta'] });
    const report = await tab;
    await expect(report.getByRole('button', { name: /^#2 / })).toHaveAttribute('aria-current', 'step');
    await expect(report.getByTestId('report-status-value')).toContainText(/待评阅|待人工评阅|Awaiting Review/);
    await report.close();
    await student.getByRole('complementary').getByRole('link', { name: /工作台|Dashboard/ }).click();
    await expect(student).not.toHaveURL(/assessments/);
  } finally { await student.close(); }
});

test('manual hand-in confirms gaps; expiry submits active and switched drafts without repeating prior submissions', async ({ page, browser, stack }) => {
  const teacher = await teacherSession(page, stack);
  const { problem } = await teacher.post('problems', { ...essay, visibility: 'public' });
  await teacher.post(`problems/${problem.id}/publish`, {});
  const assessmentId = await examFor(teacher, [problem.id, problem.id, problem.id]);
  const student = await browser.newPage();
  try {
    await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
    await student.clock.install();
    await student.goto(`${stack.baseUrl}/assessments/${assessmentId}`);
    await startTimedAttempt(student);
    const answer = student.getByTestId('markdown-editor-textarea');
    const submit = student.getByTestId('assessment-submit-btn');
    await expect(answer).toHaveValue(template);
    await answer.fill('too short');
    await student.getByRole('button', { name: /专注模式|Focus mode/ }).click();
    await submit.click();
    const dialog = student.getByRole('dialog');
    await expect(dialog).toBeVisible();
    await student.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    await expect(student.getByRole('timer')).toBeVisible();
    await submit.click();
    await expect(dialog).toContainText(/未达到最少字数|Below the minimum/);
    await dialog.getByRole('button', { name: /继续作答|Continue editing/i }).click();
    await expect(answer).toHaveValue('too short');
    await submit.click();
    await dialog.getByRole('button', { name: /仍然提交|Submit anyway/i }).click();
    await expect(student.getByTestId('report-status-value')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
    const second = student.getByRole('button', { name: /^#2 / });
    const third = student.getByRole('button', { name: /^#3 / });
    await second.click();
    await answer.fill('switched');
    await third.click();
    await answer.fill('this answer has six separate words');
    await second.click();
    await expect(answer).toHaveValue('switched');
    await expect(submit).toBeEnabled();
    await student.clock.fastForward(3600000);
    await expect(student.getByText(/已自动提交 2|Automatically submitted 2/)).toBeVisible({ timeout: 5000 });
    await expect(submit).toBeDisabled();
    await expect.poll(async () => {
      const result = await page.request.get(`${stack.baseUrl}/api/v1/assessments/${assessmentId}/submissions`);
      const { submissions } = await result.json();
      return submissions?.map((s: { effective_status: string }) => s.effective_status);
    }).toEqual(['AwaitingReview', 'AwaitingReview', 'AwaitingReview']);
    await page.goto(`${stack.baseUrl}/review?assessmentId=${assessmentId}`);
    const queue = await page.request.get(`${stack.baseUrl}/api/v1/assessments/${assessmentId}/submissions`);
    const { submissions } = await queue.json();
    expect(submissions.map((row: { answer_payload: { content: { text: string } } }) => row.answer_payload.content.text).sort())
      .toEqual(['switched', 'this answer has six separate words', 'too short']);
    for (const row of submissions) {
      await reviewQueueEntry(page, row.id).click();
      await expect(page.getByText(row.answer_payload.content.text, { exact: true })).toBeVisible();
    }
  } finally {
    await student.close();
  }
});

test('mixed hand-in confirms short text and missing attachments together', async ({ page, browser, stack }) => {
  const teacher = await teacherSession(page, stack);
  const { problem } = await teacher.post('problems', {
    ...essay, visibility: 'public', draft_config: { ...essay.draft_config, answer_mode: 'mixed', mixed_requirement: 'both' },
  });
  await teacher.post(`problems/${problem.id}/publish`, {});
  const assessmentId = await examFor(teacher, [problem.id]);
  const student = await browser.newPage();
  try {
    await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
    await student.goto(`${stack.baseUrl}/assessments/${assessmentId}`);
    await startTimedAttempt(student);
    const answer = student.getByTestId('markdown-editor-textarea');
    await expect(answer).toHaveValue(template);
    await answer.fill(`${template}\nTCP`);
    await student.getByTestId('assessment-submit-btn').click();
    const dialog = student.getByRole('dialog');
    await expect(dialog).toContainText(/未达到最少字数|Below the minimum/);
    await expect(dialog).toContainText(/请上传附件|Attach a file/);
    await dialog.getByRole('button', { name: /仍然提交|Submit anyway/i }).click();
    await expect(student.getByTestId('report-status-value')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
  } finally {
    await student.close();
  }
});
test('group flags leave completeness intact; practice locates issues and exams keep partial text for review', async ({ page, browser, stack }) => {
  const teacher = await teacherSession(page, stack);
  const { problem } = await teacher.post('problems', {
    title: 'Network set', statement_md: 'Use diagrams where useful.', visibility: 'public', problem_kind: 'group',
  });
  await teacher.post(`problems/${problem.id}/group/inline-members`, {
    expected_draft_version: 1,
    items: ['a', 'b', 'c'].map(id => ({ ...essay, member_id: id, points: 10, title: `Part ${id}` })),
  });
  await teacher.post(`problems/${problem.id}/publish`, {});
  const assessmentId = await examFor(teacher, [problem.id]);
  const student = await browser.newPage();
  const answers = student.getByTestId('markdown-editor-textarea');
  const groupSubmit = student.getByTestId('group-submit-btn');
  const submit = () => student.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
  try {
    await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
    await student.goto(`${stack.baseUrl}/problems/${problem.id}`);
    await expect(answers.first()).toHaveValue(template);
    await answers.nth(1).fill('TCP');
    await answers.nth(2).fill('计算机网络');
    await student.getByTestId('flag-member-b').click();
    await expect(student.getByTestId('member-nav-btn-a')).toHaveAccessibleName(/未作答|Unanswered/);
    await expect(student.getByTestId('member-nav-btn-b')).toHaveAccessibleName(/部分作答|Partly answered/);
    await expect(student.getByTestId('member-nav-btn-c')).toHaveAccessibleName(/已完成|Complete/);
    await expect(student.getByTestId('group-answer-sheet-progress')).toHaveText('1 / 3');
    await groupSubmit.click();
    await expect(answers.first()).toBeFocused();
    await answers.first().fill('TCP 三次握手');
    await groupSubmit.click();
    await expect(answers.nth(1)).toBeFocused();
    await answers.nth(1).fill('TCP 三次握手');
    const practice = submit();
    await groupSubmit.click();
    expect((await practice).status()).toBe(201);
    await student.goto(`${stack.baseUrl}/assessments/${assessmentId}`);
    await startTimedAttempt(student);
    await answers.nth(1).fill('TCP');
    await answers.nth(2).fill('计算机网络');
    await groupSubmit.click();
    const modal = student.getByRole('dialog');
    await expect(modal).toContainText(/未作答|Unanswered/);
    await expect(modal).toContainText(/未达到最少字数|Below the minimum/);
    const exam = submit();
    await student.getByTestId('group-confirm-submit-btn').click();
    const { submission } = await (await exam).json();
    await expect(student.getByTestId('subpage-report')).toContainText(/AwaitingReview|待人工评阅|待评阅/);
    await page.goto(`${stack.baseUrl}/review?assessmentId=${assessmentId}`);
    await reviewQueueEntry(page, submission.id).click();
    await page.getByTestId('review-member-tab-b').click();
    await expect(page.getByText('TCP', { exact: true })).toBeVisible();
    await expect(page.getByText(/未达到最少字数|Below the minimum/)).toBeVisible();
    const mark = page.getByRole('spinbutton', { name: /整体得分|Holistic score/ });
    await mark.fill('0');
    await page.getByTestId('review-member-tab-c').click();
    await expect(page.getByText('计算机网络', { exact: true })).toBeVisible();
    await expect(mark).toHaveValue('');
    await mark.fill('9.5');
    await page.reload();
    await expect(mark).toHaveValue('9.5');
    await page.getByTestId('review-member-tab-b').click();
    await expect(mark).toHaveValue('0');
    await page.getByTestId('review-member-tab-a').click();
    await expect(page.getByTestId('review-member-tab-a')).toContainText(/已完成|Completed/);
  } finally {
    await student.close();
  }
});

test('editable template and bilingual word limits agree in preview and free practice', async ({ page, browser, stack }) => {
  const teacher = await teacherSession(page, stack);
  await page.goto(`${stack.baseUrl}/authoring/problems`);
  await page.getByTestId('authoring-new-problem-btn').click();
  const created = page.waitForResponse(r => r.url().endsWith('/api/v1/problems') && r.request().method() === 'POST');
  await page.getByTestId('quick-create-card-builtin.subjective').click();
  const { problem } = await (await created).json();
  await page.getByRole('textbox', { name: /^(题干|Question stem)$/ }).fill('Explain the handshake.');
  await page.getByText(/^(题目属性|Problem properties)$/).click();
  await page.getByRole('combobox', { name: /可见性|Visibility/ }).selectOption('public');
  await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();
  await page.getByRole('tab', { name: /作答设置|Answer settings/ }).click();
  const instructions = page.getByRole('textbox', { name: /作答要求|Answer instructions/ });
  await expect(instructions).toBeHidden();
  await page.getByText(/^(作答要求|Answer instructions)$/).first().click({ timeout: 3000 });
  await instructions.fill('Discuss **TCP**.');
  await page.getByRole('textbox', { name: /作答模板|Answer template/ }).fill(template);
  const min = page.getByRole('spinbutton', { name: /最少字数|Minimum words/ });
  const max = page.getByRole('spinbutton', { name: /最多字数|Maximum words/ });
  const publish = page.getByTestId('publish-revision-btn');
  for (const invalid of ['0', '-1', '1.5']) {
    await min.fill(invalid);
    await expect(publish).toBeDisabled();
  }
  await min.fill('5');
  await max.fill('4');
  await expect(publish).toBeDisabled();
  await page.getByRole('tab', { name: /题目内容|Problem content/ }).click();
  await page.getByRole('button', { name: /最多字数|Maximum words/ }).click();
  await expect(max).toBeFocused();
  await max.fill('5');
  const editor = page.getByTestId('markdown-editor-textarea');
  const counter = page.getByTestId('markdown-word-count');
  await expect(editor).toHaveValue(template);
  for (const [text, count] of [
    [template, 0], ['## 起因\n \n## 结论', 0], ['## 结论', 0], ['', 0], ['**，** ！', 0],
    ['## 结论\n\n## 起因', 2], ['论因结起', 2], ['因起结论', 1],
    ['计算机网络', 5], ['Computer Network', 2], ['TCP 三次握手', 5], ['2026', 1], ['**加粗文字**', 4],
    ['## 起因\nTCP 三次握手\n## 结论', 5], ['## 起因\n[加粗文字](/docs)\n## 结论', 4],
    ['## 起因\n`TCP` 三次握手\n## 结论\n/assets/question.png', 5], ['1. **加粗文字**', 4],
  ] as const) {
    await editor.fill(text);
    await expect(counter).toContainText(`: ${count} (5–5)`);
  }
  const published = page.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
  await publish.click();
  await expect(page.getByRole('dialog')).toContainText('5 – 5');
  await expect(page.getByRole('dialog')).toContainText(/作答模板|Answer template/);
  await page.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
  expect((await published).status()).toBe(201);
  const student = await browser.newPage();
  try {
    await loginViaUI(student, stack.baseUrl, teacher.username, teacher.password);
    await student.goto(`${stack.baseUrl}/problems/${problem.id}`);
    const answer = student.getByTestId('markdown-editor-textarea');
    const submit = student.getByTestId('submit-answer-button');
    await expect(student.getByText('Discuss TCP.')).toBeVisible();
    await expect(answer).toHaveValue(template);
    for (const text of [template, '## 结论', 'one word', '计算机网络课']) {
      await answer.fill(text);
      await submit.click();
      await expect(answer).toBeFocused();
    }
    await student.reload();
    await expect(answer).toHaveValue('计算机网络课');
    const restore = student.getByRole('button', { name: /恢复模板|Restore template/ });
    await restore.click();
    const confirmation = student.getByRole('alertdialog');
    await expect(confirmation.getByRole('button', { name: /取消|Cancel/ })).toBeFocused({ timeout: 2000 });
    await student.keyboard.press('Escape');
    await expect(restore).toBeFocused();
    await expect(answer).toHaveValue('计算机网络课');
    await restore.click();
    await confirmation.getByRole('button', { name: /恢复模板|Restore template/ }).click();
    await expect(answer).toHaveValue(template);
    await answer.fill(`${template}\nTCP 三次握手`);
    const submitted = student.waitForResponse(r => r.url().endsWith('/submissions') && r.request().method() === 'POST');
    await submit.click();
    expect((await submitted).status()).toBe(201);
    await student.getByRole('button', { name: /再次练习|Practice again/ }).click();
    await expect(answer).toHaveValue(template);
  } finally {
    await student.close();
  }
});
