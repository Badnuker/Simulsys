import { buildTarArchive, expect, loginViaUI, test } from '../support/stack';

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64');

test('a group author can repair an incomplete private essay, check disclosure and publish two distinct snapshots', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  await page.goto(`${stack.baseUrl}/authoring/problems`);
  await page.getByTestId('authoring-new-problem-btn').click();
  await page.getByTestId('quick-create-problem-group').click();
  await page.getByTestId('group-title-input').fill('Laboratory report');
  await page.getByRole('button', { name: /题目属性|Problem properties/ }).click();
  await page.getByRole('combobox', { name: /^(可见性|Visibility)$/ }).selectOption('public');
  await page.getByRole('button', { name: /^(应用|Apply)$/ }).click();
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
  await title.fill('Reaction');
  const restore = page.getByRole('button', { name: /恢复自动标题|Restore automatic title/ });
  const titleBox = (await title.boundingBox())!;
  const restoreBox = (await restore.boundingBox())!;
  expect(restoreBox.y).toBeCloseTo(titleBox.y, 0);
  expect(restoreBox.height).toBeCloseTo(titleBox.height, 0);
  await restore.click();
  await expect(title).toHaveValue('Explain the reaction.');
  await expect(title).toBeFocused();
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

  const status = page.getByTestId('group-publish-status');
  await expect(status).toContainText('v2');
  const draftTitle = page.getByTestId('group-title-input');
  await draftTitle.fill('Unsaved title');
  await page.getByRole('button', { name: /版本历史|Revisions/ }).click();
  const remove = async (version: number) => {
    await page.getByRole('article').filter({ hasText: `v${version} (` })
      .getByRole('button', { name: /删除未引用版本|Delete Unreferenced/ }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: /删除未引用版本|Delete Unreferenced/ }).click();
  };
  await remove(2);
  await expect(status).toContainText('v1', { timeout: 3000 });
  await expect(draftTitle).toHaveValue('Unsaved title');
  await remove(1);
  await expect(status).toHaveText(/未发布草稿|Unpublished Draft/);
  await page.getByRole('dialog').getByRole('button', { name: /关闭|Close/ }).click();
  await page.getByRole('button', { name: /^(更多|More)$/ }).click();
  await expect(page.getByRole('menuitem', { name: /删除草稿|Delete Draft/ })).toBeVisible();
  await expect(draftTitle).toHaveValue('Unsaved title');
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

test('mixed grading preview keeps local answers and reviews by member and excludes coding from the score', async ({ page, stack }) => {
  await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
  const token = (await page.context().cookies(stack.baseUrl)).find(c => c.name === 'simulsys_csrf')!;
  const headers = { 'X-CSRF-Token': token.value };
  const problems = stack.baseUrl + '/api/v1/problems';
  async function create(data: Record<string, unknown>) {
    const response = await page.request.post(problems, { headers, data: { visibility: 'private', ...data } });
    expect(response.status(), await response.text()).toBe(201);
    return (await response.json()).problem.id as string;
  }
  async function publish(id: string) {
    const response = await page.request.post(`${problems}/${id}/publish`, { headers });
    expect(response.status(), await response.text()).toBe(201);
  }
  const frozen = await create({
    title: 'Pinned diagram', statement_md: 'Attach a sketch.', plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
    draft_config: { answer_mode: 'file', manual_grading: { mode: 'analytic', rubric: [
      { id: 'logic', label: 'Original reasoning', max_points: 4 }, { id: 'detail', label: 'Details', max_points: 6 },
    ] } },
  });
  await publish(frozen);
  const coding = await create({
    title: 'Coding challenge', statement_md: 'Add two integers.', plugin_id: 'plugin.oi_coding', plugin_version: '1.0.0',
    draft_config: { judge_mode: 'standard', allowed_languages: ['cpp'], time_limit_ms: 1000, memory_limit_mb: 256,
      cases: [{ id: '1', input: 'cases/1.in', output: 'cases/1.out', points: 100 }] },
  });
  const dataset = await page.request.post(`${problems}/${coding}/dataset?expected_draft_version=1`, {
    headers: { ...headers, 'Content-Type': 'application/x-tar' },
    data: buildTarArchive({ 'dataset.json': '{"cases":[{"points":100}]}', 'cases/1.in': '1 2\n', 'cases/1.out': '3\n' }),
  });
  expect(dataset.status(), await dataset.text()).toBe(201);
  await publish(coding);
  const group = await create({ title: 'Mixed trial', problem_kind: 'group' });
  const inline = await page.request.post(`${problems}/${group}/group/inline-members`, { headers, data: { items: [
    { member_id: 'fact', title: 'Fact', statement_md: 'Is 1 odd?', points: 10, plugin_id: 'builtin.objective',
      plugin_version: '1.0.0', draft_config: { kind: 'true_false', answer_key: true } },
    { member_id: 'proof', title: 'Proof', statement_md: 'Prove it.', points: 5, plugin_id: 'builtin.subjective',
      plugin_version: '1.0.0', draft_config: { answer_mode: 'mixed', min_words: 8, manual_grading: { mode: 'holistic', max_points: 10 } } },
  ] } });
  expect(inline.status(), await inline.text()).toBe(201);
  await page.goto(`${stack.baseUrl}/authoring/problems/${group}`);
  await page.getByTestId('open-library-picker-btn').click();
  for (const id of [frozen, coding]) await page.getByTestId(`picker-item-${id}`).click();
  await page.getByTestId('picker-confirm-btn').click();
  const cards = page.getByTestId(/^group-member-card-/);
  await cards.filter({ hasText: 'Pinned diagram' }).getByRole('spinbutton').fill('25');
  await cards.filter({ hasText: 'Coding challenge' }).getByRole('spinbutton').fill('30');
  const saved = page.waitForResponse(r => r.url().endsWith('/group/members') && r.request().method() === 'PUT');
  await page.getByTestId('group-save-btn').click();
  expect((await saved).status()).toBe(200);
  const revised = await page.request.patch(`${problems}/${frozen}`, { headers, data: {
    statement_md: 'Changed question', draft_config: { answer_mode: 'online', manual_grading: { mode: 'holistic', max_points: 50 } },
  } });
  expect(revised.status(), await revised.text()).toBe(200);
  await publish(frozen);
  await page.reload();
  const writes: string[] = [];
  page.on('request', request => {
    if (!['GET', 'HEAD'].includes(request.method())) writes.push(new URL(request.url()).pathname);
  });
  await page.getByTestId('member-edit-inline-1').click();
  const stem = page.getByRole('textbox', { name: '题干', exact: true });
  await stem.fill('Unsaved proof prompt');
  await page.getByTestId('group-member-card-1').getByRole('button', { name: '试做此题' }).click();
  const trial = page.getByTestId('group-try-view');
  const proof = trial.getByTestId('group-member-section-proof');
  const diagram = trial.getByTestId(/^group-member-section-/).filter({ hasText: 'Pinned diagram' });
  const answer = proof.getByTestId('markdown-editor-textarea');
  await expect(proof).toBeInViewport();
  await expect(proof).toContainText('Unsaved proof prompt');
  await expect(diagram).toContainText('Attach a sketch.');
  await expect(trial).not.toContainText(/Original reasoning|Changed question/);
  await trial.getByTestId('objective-tf-true').getByRole('radio').check();
  await answer.fill('Partial proof');
  await diagram.getByTestId('attachment-file-input').setInputFiles({ name: 'diagram.png', mimeType: 'image/png', buffer: png });
  await trial.getByTestId('group-try-grade').click();
  const score = trial.getByTestId('group-try-score');
  const pending = trial.getByTestId('group-try-pending');
  const next = trial.getByRole('button', { name: '下一道待评主观题' });
  await expect(score).toContainText('10 / 10');
  await expect(pending).toContainText(/2.*30/);
  await expect(trial.getByTestId('group-try-skipped')).toContainText(/1.*30/);
  await expect(trial.getByTestId('group-try-skipped')).toContainText('Coding challenge');
  await next.click();
  const holistic = proof.getByRole('spinbutton');
  await expect(holistic).toBeFocused();
  await holistic.fill('8');
  await proof.getByRole('textbox', { name: /公开评语/ }).fill('Local comment');
  await expect(score).toContainText('14 / 15');
  await next.click();
  const logic = diagram.getByRole('spinbutton', { name: /Original reasoning/ });
  await expect(logic).toBeFocused();
  await expect(diagram).toContainText('diagram.png');
  await expect(proof).not.toContainText('diagram.png');
  await logic.fill('4');
  await expect(pending).toContainText(/1.*25/);
  await diagram.getByRole('spinbutton', { name: /Details/ }).fill('4');
  await expect(score).toContainText('34 / 40');
  await expect(pending).toBeHidden();
  await trial.getByTestId('group-try-close').click();
  await stem.fill('Reworded proof prompt');
  await page.getByRole('tab', { name: /答案与评分/ }).click();
  const maximum = page.getByRole('spinbutton', { name: '整体满分' });
  await maximum.fill('6');
  await page.getByTestId('member-move-up-1').click();
  await page.getByTestId('group-try-open').click();
  await expect(answer).toHaveValue('Partial proof');
  await expect(diagram).toContainText('diagram.png');
  await trial.getByTestId('group-try-grade').click();
  await expect(holistic).toHaveValue('8');
  await expect(proof.getByRole('alert')).toContainText('请在满分范围内给分');
  await expect(score).toContainText('30 / 35');
  await trial.getByTestId('group-try-close').click();
  await page.getByRole('tab', { name: /答案与评分/ }).click();
  await maximum.fill('10');
  await page.getByTestId('group-try-open').click();
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await page.evaluate(async bytes => {
    const image = new Blob([new Uint8Array(bytes)], { type: 'image/png' });
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': image })]);
  }, [...png]);
  await answer.fill('');
  await answer.press('ControlOrMeta+v');
  await expect(proof.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await trial.getByTestId('group-try-grade').click();
  await expect(proof).toContainText('试答已更改');
  await expect(proof.getByRole('img')).toHaveJSProperty('naturalWidth', 1);
  await expect(proof.getByRole('textbox', { name: /公开评语/ })).toHaveValue('Local comment');
  await expect(score).toContainText('30 / 35');
  await proof.getByRole('button', { name: '已复核' }).click();
  await expect(score).toContainText('34 / 40');
  await diagram.getByRole('button', { name: '重置此题' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: '重置此题' }).click();
  await expect(diagram).toContainText('未作答 · 计 0 分');
  await expect(score).toContainText('14 / 40');
  await expect(holistic).toHaveValue('8');
  await trial.getByTestId('group-try-solve').click();
  await expect(diagram).not.toContainText('diagram.png');
  await diagram.getByTestId('attachment-file-input').setInputFiles({ name: 'again.png', mimeType: 'image/png', buffer: png });
  await trial.getByTestId('group-try-grade').click();
  await expect(logic).toHaveValue('');
  await trial.getByTestId('group-try-clear').click();
  await page.getByRole('alertdialog').getByRole('button', { name: /重置整组试做与评分|Reset all answers and scores/ }).click();
  await expect(answer).toHaveValue('');
  await expect(proof.getByRole('img')).toHaveCount(0);
  await expect(trial).not.toContainText('again.png');
  await expect(trial.getByTestId('group-answer-sheet-progress')).toHaveText('0 / 4');
  await trial.getByTestId('group-try-grade').click();
  await expect(score).toContainText('0 / 40');
  expect(writes).toEqual([]);
});
