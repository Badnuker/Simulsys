import { expect, loginViaUI, test } from '../support/stack';

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64');

test('a group author can repair an incomplete private essay, check disclosure and publish two distinct snapshots', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.goto(`${stack.baseUrl}/authoring/problems`);
  await page.getByTestId('authoring-new-problem-btn').click();
  await page.getByTestId('quick-create-problem-group').click();
  await page.getByTestId('group-title-input').fill('Laboratory report');
  await page.getByTestId('group-visibility-select').selectOption('public');
  const save = page.getByRole('button', { name: /保存行内子题|Save Inline Item/ });
  await page.getByTestId('create-inline-btn-builtin.objective').click();
  await page.getByPlaceholder(/在此输入题干|Enter question stem/i).fill('Water is a compound.');
  await page.getByRole('button', { name: /判断题|True.*False/i }).click();
  await page.getByRole('button', { name: /^(正确|True)$/ }).click();
  await save.click();
  await expect(save).toBeHidden();

  await page.getByTestId('create-inline-btn-builtin.subjective').click();
  const stem = page.getByRole('textbox', { name: /^(题干|Question stem)$/ });
  await stem.fill('Explain the reaction.');
  const title = page.getByRole('textbox', { name: /^(题目标题|Title)$/i });
  await expect(title).toHaveValue('Explain the reaction.');
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: /插入图片|Insert image/ }).click();
  await (await chooser).setFiles({ name: 'reaction.png', mimeType: 'image/png', buffer: png });
  const preview = page.getByTestId('group-preview-panel');
  await expect(preview.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await page.getByRole('tab', { name: /作答设置|Answer settings/ }).click();
  await page.getByRole('radio', { name: /在线作答与附件|Online answer and attachments/ }).check();
  await page.getByRole('combobox', { name: /必填规则|Required answers/ }).selectOption('both');
  const single = page.getByRole('spinbutton', { name: /单文件上限|Per-file limit/ });
  await single.fill('100');
  await page.getByRole('button', { name: /展开完整编辑|Expand editor/ }).click();
  await expect(single).toHaveValue('100');
  await page.getByRole('button', { name: /超出平台|exceeds the platform/i }).click();
  await expect(single).toBeFocused();
  await single.fill('1');
  await page.getByRole('tab', { name: /答案与评分|Answers and grading/ }).click();
  await page.getByRole('textbox', { name: /参考答案|Reference answer/ }).fill('Private example');
  await page.getByRole('combobox', { name: /评分方式|Scoring mode/ }).selectOption('analytic');
  await page.getByRole('combobox', { name: /作答时公开|Show while answering/ }).selectOption('names');
  await page.getByRole('button', { name: /返回紧凑编辑|Compact editor/ }).click();
  await save.click();
  await expect(save).toBeHidden();
  await page.reload();
  const publish = page.getByTestId('group-publish-btn');
  await publish.click();
  const name = page.getByRole('textbox', { name: /评分项名称|Item name/ });
  await expect(name).toBeFocused();
  await name.fill('Reaction mechanism');
  await expect(preview).toContainText('Reaction mechanism');
  await expect(preview).not.toContainText('Private example');
  await page.getByTestId('member-edit-inline-1').click();
  await publish.click();
  await expect(save).toBeFocused();
  await page.getByTestId('group-try-open').click();
  const trial = page.getByTestId('group-try-view');
  await expect(trial).toContainText('Reaction mechanism');
  await expect(trial).not.toContainText('Private example');
  await page.getByTestId('group-try-close').click();
  await save.click();
  await expect(save).toBeHidden();

  const dialog = page.getByRole('dialog');
  async function freeze() {
    const response = page.waitForResponse(r => r.url().endsWith('/publish') && r.request().method() === 'POST');
    await dialog.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
    const result = await response;
    expect(result.status(), await result.text()).toBe(201);
    return (await result.json()).revision;
  }
  await publish.click();
  await expect(dialog).toContainText(/在线作答和附件都必填|Both online answer and files required/);
  await expect(dialog).toContainText(/分项评分 · 10 分|Analytic scoring · 10/);
  await expect(dialog).toContainText(/可能透露解题要点|may reveal solution clues/);
  await dialog.getByRole('button', { name: /返回第 2 题|Go to question 2/ }).click();
  await expect(stem).toHaveValue(/Explain the reaction/);
  await publish.click();
  const first = await freeze();
  await expect(page.getByTestId('group-publish-status')).toContainText('1');
  await page.getByTestId('member-edit-inline-1').click();
  await stem.fill('Compare the reaction rates.');
  await save.click();
  await expect(save).toBeHidden();
  await page.getByTestId('member-move-up-1').click();
  await page.getByTestId('member-points-input-0').fill('17');
  await publish.click();
  const second = await freeze();
  expect(second.group_members[0]).toMatchObject({ title: 'Compare the reaction rates.', points: 17 });
  const old = await page.request.get(`${stack.baseUrl}/api/v1/problems/${first.problem_id}/revisions/${first.id}?view=solve`);
  expect(old.status()).toBe(200);
  const members = (await old.json()).revision.group_members;
  expect(members[0].statement_md).toBe('Water is a compound.');
  expect(members[1]).toMatchObject({ title: 'Explain the reaction.', points: 5, public_problem_config: {
    mixed_requirement: 'both', max_attachment_mb: 1, manual_grading: { rubric: [{ label: 'Reaction mechanism' }] },
  } });
  expect(members[1].child_problem_revision_id).not.toBe(second.group_members[0].child_problem_revision_id);
  expect(JSON.stringify(members)).not.toMatch(/Private example|max_points/);
});

test('review uses the pinned library version and rejects a concurrent edit of the private member', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const token = (await page.context().cookies(stack.baseUrl)).find(c => c.name === 'simulsys_csrf')!;
  const headers = { 'X-CSRF-Token': token.value };
  const problems = stack.baseUrl + '/api/v1/problems';
  const library = await page.request.post(problems, { headers, data: {
    title: 'Pinned essay', statement_md: 'Read the case study.', visibility: 'private',
    plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
    draft_config: { answer_mode: 'online', min_words: 25, manual_grading: {
      mode: 'analytic', rubric_visibility: 'names', rubric: [{ id: 'step', label: 'Case interpretation', max_points: 8 }],
    } },
  } });
  expect(library.status(), await library.text()).toBe(201);
  const { problem: source } = await library.json();
  const sourceURL = problems + '/' + source.id;
  const published = await page.request.post(sourceURL + '/publish', { headers });
  expect(published.status(), await published.text()).toBe(201);
  await page.goto(stack.baseUrl + '/authoring/problems');
  await page.getByTestId('authoring-new-problem-btn').click();
  await page.getByTestId('quick-create-problem-group').click();
  await page.getByTestId('group-title-input').fill('Source versions');
  await page.getByTestId('open-library-picker-btn').click();
  await page.getByTestId('picker-item-' + source.id).click();
  await page.getByTestId('picker-confirm-btn').click();
  const created = page.waitForResponse(r => r.url().endsWith('/group/inline-members'));
  await page.getByTestId('create-inline-btn-builtin.subjective').click();
  const { problem: group } = await (await created).json();
  const childURL = problems + '/' + group.group_members[1].source_problem_id;
  const stem = page.getByRole('textbox', { name: /^(题干|Question stem)$/ });
  await stem.fill('Original response');
  await stem.press('ControlOrMeta+s');
  await expect(stem).toBeHidden();
  const newer = await page.request.patch(sourceURL, { headers, data: { title: 'Later edition', statement_md: 'Replacement case' } });
  expect(newer.status()).toBe(200);
  expect((await page.request.post(sourceURL + '/publish', { headers })).status()).toBe(201);
  await page.reload();
  await page.getByTestId('group-try-open').click();
  const trial = page.getByTestId('group-try-view');
  await expect(trial).toContainText('Read the case study.');
  await expect(trial).not.toContainText('Replacement case');
  await page.getByTestId('group-try-close').click();
  await page.getByTestId('group-publish-btn').click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('Pinned essay');
  await expect(dialog).not.toContainText('Later edition');
  await expect(dialog).toContainText('Case interpretation');
  await expect(dialog).toContainText('25');
  await expect(dialog).toContainText(/可能透露解题要点|may reveal solution clues/);
  const concurrent = await page.request.patch(childURL, { headers, data: { statement_md: 'Another author changed this' } });
  expect(concurrent.status()).toBe(200);
  const rejected = page.waitForResponse(r => r.url().endsWith('/publish'));
  await dialog.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
  expect((await rejected).status()).toBe(409);
  await expect(page.getByTestId('group-error-alert')).toContainText(/服务器草稿已更新|server draft/i);
  await page.reload();
  await expect(page.getByTestId('group-preview-panel')).toContainText('Another author changed this');
  await page.getByTestId('group-publish-btn').click();
  const accepted = page.waitForResponse(r => r.url().endsWith('/publish'));
  await dialog.getByRole('button', { name: /保存并发布|Save & Publish/ }).click();
  const revision = (await (await accepted).json()).revision;
  expect(revision.group_members[0].child_problem_revision_id).toBe((await published.json()).revision.id);
  expect((await (await page.request.get(sourceURL)).json()).problem.title).toBe('Later edition');
});
