import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { createMemoryRouter, MemoryRouter, Route, RouterProvider, Routes, useNavigate } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../api/client';
import { UnsavedChangesProvider } from '../components/ui/Dialog';
import { AuthProvider } from '../contexts/AuthContext';
import { CountdownProvider } from '../contexts/CountdownContext';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';
import { deferredResponse } from '../test/deferred-response';
import type { AnswerPayload } from '../types/api';
import { AssessmentDetailPage } from './AssessmentDetailPage';
import { useSolveWorkspace } from './useSolveWorkspace';

const boolean = { plugin_id: 'builtin.objective', plugin_version: '1.0.0', statement_md: 'True?', public_problem_config: { kind: 'true_false' } };
const blanks = { ...boolean, statement_md: '{{a}} {{b}}', public_problem_config: { kind: 'fill_blank', blanks: [{ blank_id: 'a' }, { blank_id: 'b' }] } };
const group = { problem_kind: 'group', statement_md: '', group_members: [
  { ...boolean, member_id: 'check', ordinal: 1, title: 'Check', points: 1 },
  { ...blanks, member_id: 'fill', ordinal: 2, title: 'Fill', points: 1 },
] };
const upload = { plugin_id: 'builtin.subjective', plugin_version: '1.0.0', statement_md: 'Attach proof.', public_problem_config: { answer_mode: 'mixed' } };
const truth = { boolean_answer: true };
const partial = { blank_answers: { a: 'first' } };
const answer = (content: Record<string, unknown>): AnswerPayload => ({ schema_version: '1', content });

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  clearCsrfToken();
  localStorage.clear();
});

function paper(questions: object[], started = true) {
  const deadline = new Date(Date.now() + 60_000).toISOString();
  const attempt = { id: 'current', user_id: 'student', assessment_id: 'exam', effective_deadline: deadline };
  const items = questions.map((question, index) => ({
    id: `i${index}`, ordinal: index + 1, assessment_id: 'exam', problem_id: `p${index}`, problem_revision_id: `r${index}`,
    member_count: 'group_members' in question && Array.isArray(question.group_members) ? question.group_members.length : undefined, max_points: 2,
  }));
  const posts: { item: number; payload: AnswerPayload }[] = [];
  const previous = new Map<number, AnswerPayload>();
  const progress = vi.fn(async () => Response.json({ attempt_id: attempt.id, answered: {} }));
  const histories = new Map<number, () => Promise<Response>>();
  const requests = new Map<number, () => Promise<Response>>();
  const attachment = deferredResponse();
  let revoked = false;
  const row = (index: number, payload: AnswerPayload) => ({
    id: `submission-${index}`, user_id: 'student', assessment_id: 'exam', assessment_attempt_id: 'current',
    assessment_item_id: `i${index}`, problem_id: `p${index}`, problem_revision_id: `r${index}`, answer_payload: payload,
  });
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(String(input), 'https://example.org');
    if (url.pathname === '/api/v1/auth/me') return Response.json({ user: { id: 'student', global_role: 'student' }, csrf_token: 'test' });
    if (url.pathname === '/api/v1/assessments/exam') return Response.json({
      assessment: { id: 'exam', title: 'Exam', access_mode: revoked ? 'private' : 'public', ends_at: deadline }, items,
      my_roles: revoked ? [] : ['participant'], my_attempt: started ? attempt : null,
    });
    if (url.pathname === '/api/v1/assessments/exam/progress') return progress();
    if (url.pathname.endsWith('/attempts')) {
      started = true;
      return Response.json({ attempt });
    }
    const match = url.pathname.match(/\/items\/i(\d+)\/(revision|submissions)$/);
    if (match) {
      const index = Number(match[1]);
      if (match[2] === 'revision') return Response.json({ revision: {
        ...questions[index], title: `Question ${index}`, id: `r${index}`, problem_id: `p${index}`,
      } });
      const payload = JSON.parse(String(init?.body)).answer_payload;
      posts.push({ item: index, payload });
      const request = requests.get(index);
      if (request) return request();
      previous.set(index, payload);
      return Response.json({ submission: row(index, payload) });
    }
    if (url.pathname.startsWith('/api/v1/plugins/builtin.objective/')) return Response.json({
      plugin_id: 'builtin.objective', requested_version: '1.0.0', resolved_version: '1.0.0',
      ui_schema: { answer_input: { widget: 'form', layout: 'objective_item', workspace_layout: 'inline_sheet' } },
    });
    if (url.pathname.startsWith('/api/v1/plugins/plugin.oi_coding/')) return Response.json({
      plugin_id: 'plugin.oi_coding', requested_version: '1.0.0', resolved_version: '1.0.0',
      answer_payload_schema: { type: 'object', properties: { source_code: { type: 'string', minLength: 1 } } },
      ui_schema: { answer_input: { widget: 'code_editor' } },
    });
    if (url.pathname.startsWith('/api/v1/plugins/builtin.subjective/')) return Response.json({
      plugin_id: 'builtin.subjective', requested_version: '1.0.0', resolved_version: '1.0.0',
      ui_schema: { answer_input: { widget: 'markdown_editor', attachments_widget: 'attachment_uploader' } },
    });
    if (url.pathname === '/data/v1/uploads/attachment-limits') return Response.json({ count: 5, file_bytes: 1024, total_bytes: 1024 });
    if (url.pathname.endsWith('/uploads/attachments')) return attachment.response;
    if (url.pathname === '/api/v1/submissions') {
      const problem = url.searchParams.get('problem_id');
      const history = problem && histories.get(Number(problem.slice(1)));
      if (history) return history();
      return Response.json({ submissions: Array.from(previous, ([index, payload]) => row(index, payload)) });
    }
    return Response.json({}, { status: 404 });
  });
  function mount() {
    return render(<MemoryRouter initialEntries={['/assessments/exam']}><ThemeProvider><LocaleProvider>
      <AuthProvider><CountdownProvider><Routes>
        <Route path="/assessments/:assessmentId" element={<AssessmentDetailPage />} />
      </Routes></CountdownProvider></AuthProvider>
    </LocaleProvider></ThemeProvider></MemoryRouter>);
  }
  function draft(index: number, edits: object) {
    localStorage.setItem(`simulsys.answer_draft.v2:assessment:exam:item:i${index}:rev:r${index}:user:student:current`, JSON.stringify(edits));
  }
  return { mount, draft, posts, previous, histories, requests, attachment, attempt, progress, revoke: () => { revoked = true; } };
}

async function submit() {
  const button = await screen.findByTestId('assessment-submit-btn');
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
}

it('skips cleared initial groups at expiry but preserves an explicit clear of a submitted group', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const exam = paper([group, group, group]);
  exam.previous.set(2, answer({ check: truth }));
  for (const index of [1, 2]) exam.draft(index, { group: { answers: { check: {} }, flagged: [] } });
  exam.mount();
  const blank = within(await screen.findByTestId('objective-blank-a')).getByRole('textbox');
  fireEvent.change(blank, { target: { value: 'first' } });
  fireEvent.change(blank, { target: { value: '' } });
  await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
  expect(await screen.findByText(/已自动提交 1/)).toBeVisible();
  expect(exam.posts).toMatchObject([{ item: 2, payload: { content: {} } }]);
});

it('rejects blank source both on the current paper and in an unvisited draft before sending ready siblings', async () => {
  const code = { plugin_id: 'plugin.oi_coding', plugin_version: '1.0.0', statement_md: 'Code', public_problem_config: { allowed_languages: ['cpp'] } };
  const exam = paper([code, code, boolean]);
  for (const index of [0, 1]) {
    exam.previous.set(index, answer({ language: 'cpp', source_code: 'int main() {}' }));
    exam.draft(index, { content: { language: 'cpp', source_code: '  ' } });
  }
  exam.draft(2, { content: truth });
  exam.mount();
  await submit();
  await screen.findByText(/第 1, 2 题未提交/);
  expect(exam.posts.map(post => post.item)).toEqual([2]);
});

it('allows immediate practice report navigation after submitting an answer that could not be saved locally', async () => {
  const target = { problemId: 'practice', userId: 'student' };
  function Practice() {
    const navigate = useNavigate();
    const { workspace } = useSolveWorkspace(target);
    if (!workspace?.canSubmit) return null;
    return <>
      <button onClick={() => workspace.answerProps.onChange(truth)}>Answer</button>
      <button onClick={() => void workspace.submit(() => navigate('#report'))}>Send</button>
    </>;
  }
  vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
    const url = new URL(String(input), 'https://example.org');
    if (url.pathname === '/api/v1/submissions') return Response.json({ submissions: [] });
    if (url.pathname.endsWith('/practice/submissions')) return Response.json({ submission: { id: 'accepted' } });
    return Response.json({ problem: {
      id: 'practice', latest_revision_id: 'revision', latest_revision: { ...boolean, problem_id: 'practice', id: 'revision' },
      ui_descriptors: [{ plugin_id: boolean.plugin_id, requested_version: boolean.plugin_version,
        ui_schema: { answer_input: { widget: 'form', layout: 'objective_item' } } }],
    } });
  });
  const router = createMemoryRouter([
    { path: '/', element: <UnsavedChangesProvider><Practice /></UnsavedChangesProvider> },
  ]);
  render(<LocaleProvider><RouterProvider router={router} /></LocaleProvider>);
  const edit = await screen.findByText('Answer');
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Full', 'QuotaExceededError'); });
  fireEvent.click(edit);
  expect(window.dispatchEvent(new Event('beforeunload', { cancelable: true }))).toBe(false);
  fireEvent.click(screen.getByText('Send'));
  await waitFor(() => expect(router.state.location.hash).toBe('#report'));
});

it('submits the pre-start backup when attempt storage is full and does not resurrect it on reload', async () => {
  const exam = paper([boolean], false);
  const view = exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Full', 'QuotaExceededError'); });
  fireEvent.click(screen.getByTestId('start-attempt-btn'));
  await submit();
  await screen.findByTestId('subpage-report');
  expect(exam.posts).toMatchObject([{ item: 0, payload: { content: truth } }]);
  view.unmount();
  exam.previous.clear();
  exam.mount();
  expect(within(await screen.findByTestId('objective-tf-true')).getByRole('radio')).not.toBeChecked();
  await submit();
  expect(await screen.findByText('暂无改动需要提交')).toBeVisible();
  expect(exam.posts).toHaveLength(1);
});

it('carries unsaved pre-start edits for both current and switched questions into the attempt', async () => {
  const exam = paper([boolean, boolean], false);
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-false'));
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Full', 'QuotaExceededError'); });
  fireEvent.click(screen.getByTestId('objective-tf-true'));
  fireEvent.click(screen.getByRole('button', { name: /^#2 / }));
  fireEvent.click(await screen.findByTestId('objective-tf-false'));
  fireEvent.click(screen.getByTestId('start-attempt-btn'));
  await submit();
  fireEvent.click(await screen.findByTestId('group-confirm-submit-btn'));
  await screen.findByTestId('assessment-summary');
  expect(exam.posts).toMatchObject([
    { item: 0, payload: { content: truth } }, { item: 1, payload: { content: { boolean_answer: false } } },
  ]);
});

it('does not reuse failed pre-start writes when reauthorization returns a different attempt', async () => {
  const exam = paper([boolean], false);
  exam.requests.set(0, async () => {
    exam.attempt.id = 'second';
    return Response.json({}, { status: 403 });
  });
  exam.mount();
  const option = await screen.findByTestId('objective-tf-true');
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Full', 'QuotaExceededError'); });
  fireEvent.click(option);
  fireEvent.click(screen.getByTestId('start-attempt-btn'));
  await submit();
  await waitFor(() => expect(exam.posts).toHaveLength(1));
  await waitFor(() => expect(within(screen.getByTestId('objective-tf-true')).getByRole('radio')).not.toBeChecked());
  await submit();
  expect(await screen.findByText('暂无改动需要提交')).toBeVisible();
  expect(exam.posts).toHaveLength(1);
});

it('treats reordered multiple selections as unchanged for both live and restored group answers', async () => {
  const choice = { ...boolean, public_problem_config: { kind: 'multi_choice', options: [
    { option_id: 'a', content_md: 'A' }, { option_id: 'b', content_md: 'B' },
  ] } };
  const exam = paper([choice, { ...group, group_members: [{ ...choice, member_id: 'pick', ordinal: 1, title: 'Pick', points: 2 }] }]);
  const selection = { selected_option_ids: ['a', 'b'] };
  exam.previous.set(0, answer(selection));
  exam.previous.set(1, answer({ pick: selection }));
  exam.draft(1, { group: { answers: { pick: { selected_option_ids: ['b', 'a'] } } } });
  exam.mount();
  const option = await screen.findByTestId('objective-option-a');
  await waitFor(() => expect(within(option).getByRole('checkbox')).toBeChecked());
  fireEvent.click(option);
  fireEvent.click(option);
  await submit();
  expect(await screen.findByText('暂无改动需要提交')).toBeVisible();
  expect(exam.posts).toHaveLength(0);
});

it('submits saved text after switching away cancels a pending upload', async () => {
  const exam = paper([upload, boolean]);
  exam.mount();
  fireEvent.change(await screen.findByTestId('markdown-editor-textarea'), { target: { value: 'Ready' } });
  const input = screen.getByTestId('attachment-file-input');
  await waitFor(() => expect(input).toBeEnabled());
  fireEvent.change(input, { target: { files: [new File(['x'], 'proof.txt')] } });
  expect(input).toBeDisabled();
  fireEvent.click(screen.getByRole('button', { name: /^#2 / }));
  await screen.findByTestId('objective-tf-true');
  await submit();
  await screen.findByTestId('assessment-summary');
  await act(async () => exam.attachment.json({ sha256: 'abc', size_bytes: 1 }));
  expect(exam.posts).toMatchObject([{ item: 0, payload: { content: { text: 'Ready' }, attachments: [] } }]);
});

it.each(['manual', 'deadline'])('reconciles a lost response with history before a %s retry', async mode => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const exam = paper([boolean]);
  exam.requests.set(0, async () => {
    exam.histories.set(0, async () => Response.json({}, { status: 503 }));
    exam.previous.set(0, exam.posts[0].payload);
    throw new TypeError('Connection lost');
  });
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  await submit();
  await screen.findByText(/第 1 题未提交/);
  exam.histories.delete(0);
  if (mode === 'manual') {
    await submit();
    await screen.findByTestId('subpage-report');
  } else {
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(await screen.findByText(/已自动提交 1/)).toBeVisible();
  }
  expect(exam.posts).toHaveLength(1);
});

it('recovers an accepted submission when its in-flight response is lost at the deadline', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const exam = paper([boolean]);
  const delayed = deferredResponse();
  exam.requests.set(0, () => delayed.response);
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  await submit();
  await waitFor(() => expect(exam.posts).toHaveLength(1));
  exam.previous.set(0, exam.posts[0].payload);
  await act(async () => { await vi.advanceTimersByTimeAsync(60_000); delayed.fail(); });
  await screen.findByTestId('subpage-report');
  expect(exam.posts).toHaveLength(1);
});

it('holds an uncertain retry until history is available and then sends a genuinely missing answer', async () => {
  const exam = paper([boolean]);
  exam.requests.set(0, async () => {
    exam.histories.set(0, async () => Response.json({}, { status: 503 }));
    throw new TypeError('Connection lost');
  });
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  await submit();
  await screen.findByText(/第 1 题未提交/);
  exam.requests.delete(0);
  await submit();
  await screen.findByText(/第 1 题未提交/);
  expect(exam.posts).toHaveLength(1);
  exam.histories.delete(0);
  await submit();
  await screen.findByTestId('subpage-report');
  expect(exam.posts).toHaveLength(2);
});

it('stops editing and deadline submission when participation is revoked during hand-in', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const exam = paper([boolean]);
  exam.requests.set(0, async () => Response.json({ error: { message: 'Denied' } }, { status: 403 }));
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  exam.revoke();
  await submit();
  await waitFor(() => expect(within(screen.getByTestId('objective-tf-true')).getByRole('radio')).toBeDisabled());
  expect(screen.queryByTestId('assessment-submit-btn')).not.toBeInTheDocument();
  await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
  expect(exam.posts).toHaveLength(1);
});

it('excludes reverted live and restored group answers, including inherited files, flags and different object key order', async () => {
  const exam = paper([boolean, { ...group, group_members: [...group.group_members, {
    ...upload, member_id: 'proof', ordinal: 3, title: 'Proof', points: 1,
  }] }]);
  exam.previous.set(0, answer(truth));
  const file = { member_id: 'proof', name: 'proof', sha256: 'abc', size_bytes: 3 };
  exam.previous.set(1, { ...answer({ proof: { text: 'answer' }, fill: { blank_answers: { b: 'x', a: 'y' } }, check: truth }), attachments: [file] });
  exam.draft(1, { group: { answers: { fill: { blank_answers: { a: 'y', b: 'x' } } }, flagged: ['fill'] } });
  exam.mount();
  await waitFor(() => expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('4 / 4'));
  fireEvent.click(screen.getByTestId('objective-tf-false'));
  fireEvent.click(screen.getByTestId('objective-tf-true'));
  await submit();
  expect(await screen.findByText('暂无改动需要提交')).toBeVisible();
  expect(exam.posts).toHaveLength(0);
});

it('skips a re-upload of the same file but submits a replacement with the same name and inherited text', async () => {
  const exam = paper([boolean, upload, upload]);
  const file = { reference_id: 'old', name: 'proof.pdf', sha256: 'abc', size_bytes: 3 };
  for (const index of [1, 2]) {
    exam.previous.set(index, { ...answer({ text: 'proof' }), attachments: [file] });
    exam.draft(index, { attachments: [{ ...file, reference_id: 'new', sha256: index === 1 ? 'abc' : 'def' }] });
  }
  exam.mount();
  await submit();
  await screen.findByTestId('assessment-summary');
  expect(exam.posts).toMatchObject([{ item: 2, payload: { content: { text: 'proof' }, attachments: [{ sha256: 'def' }] } }]);
});

it('restores a submitted paper in one read without loading the other editors or replaying history', async () => {
  const exam = paper([boolean, blanks, group]);
  exam.previous.set(1, answer({ blank_answers: { a: 'a', b: 'b' } }));
  exam.previous.set(2, answer({ check: truth, fill: partial }));
  exam.progress.mockResolvedValueOnce(Response.json({ attempt_id: 'current', answered: { i1: 1, i2: 1 } }));
  exam.mount();
  const progress = await screen.findByTestId('assessment-answer-sheet-progress');
  await waitFor(() => expect(progress).toHaveTextContent('2 / 4'));
  const urls = vi.mocked(fetch).mock.calls.map(([url]) => String(url));
  expect(urls.filter(url => url.includes('/revision?'))).toEqual(['/api/v1/assessments/exam/items/i0/revision?view=solve']);
  expect(urls.filter(url => url.includes('/ui-descriptor'))).toHaveLength(1);
  expect(urls.filter(url => url.includes('/submissions?') && !url.includes('problem_id='))).toEqual([]);
  fireEvent.click(screen.getByRole('button', { name: /^#2 / }));
  await screen.findByTestId('objective-blank-b');
  expect(exam.progress).toHaveBeenCalledTimes(1);
});

it('shows unknown sheet progress on failure and retries without overwriting a live answer', async () => {
  const exam = paper([boolean, group]);
  exam.progress.mockResolvedValueOnce(Response.json({}, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ attempt_id: 'current', answered: { i0: 0, i1: 1 } }));
  exam.mount();
  const warning = await screen.findByRole('alert');
  expect(warning).toHaveTextContent('未能恢复答题卡进度');
  expect(screen.getByRole('button', { name: /^#2 .*进度未知/ })).not.toHaveAttribute('data-filled');
  expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('— / 3');
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  fireEvent.click(within(warning).getByRole('button', { name: '重试' }));
  await waitFor(() => expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('2 / 3'));
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  expect(screen.getByRole('button', { name: /^#1 .*待提交/ })).toHaveAttribute('data-filled', 'true');
});

it('retries only failed saved drafts and keeps the submitted sheet snapshot', async () => {
  const exam = paper([boolean, boolean, group]);
  exam.draft(1, { content: truth });
  exam.draft(2, { group: { answers: { check: truth }, flagged: [] } });
  const history = vi.fn(async () => Response.json({ submissions: [] }));
  exam.histories.set(1, async () => Response.json({}, { status: 503 }));
  exam.histories.set(2, history);
  exam.mount();
  const warning = await screen.findByRole('alert');
  expect(screen.getByRole('button', { name: /^#2 .*进度未知/ })).toBeVisible();
  expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('— / 4');
  const reads = history.mock.calls.length;
  exam.histories.delete(1);
  fireEvent.click(within(warning).getByRole('button', { name: '重试' }));
  await waitFor(() => expect(screen.getByTestId('assessment-answer-sheet-progress')).toHaveTextContent('2 / 4'));
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  expect(screen.getByRole('button', { name: /^#2 .*待提交/ })).toHaveAttribute('data-filled', 'true');
  expect(history).toHaveBeenCalledTimes(reads);
  expect(exam.progress).toHaveBeenCalledTimes(1);
  expect(exam.posts).toEqual([]);
});

it('counts only complete leaves, even when a submitted partial standalone item has not been visited', async () => {
  const exam = paper([group, blanks]);
  exam.previous.set(0, answer({ check: truth, fill: partial }));
  exam.previous.set(1, answer(partial));
  exam.progress.mockResolvedValueOnce(Response.json({ attempt_id: 'current', answered: { i0: 1, i1: 0 } }));
  exam.mount();
  const selected = await screen.findByRole('button', { name: /#2 .*已提交/ });
  const progress = screen.getByTestId('assessment-answer-sheet-progress');
  expect(progress).toHaveTextContent('1 / 3');
  fireEvent.click(selected);
  const second = within(await screen.findByTestId('objective-blank-b')).getByRole('textbox');
  expect(progress).toHaveTextContent('1 / 3');
  fireEvent.change(second, { target: { value: 'second' } });
  expect(progress).toHaveTextContent('2 / 3');
});

it('sends ready answers before a switched history resolves at expiry, including while manual preparation waits', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const exam = paper([boolean, boolean]);
  const delayed = deferredResponse();
  exam.histories.set(0, () => delayed.response);
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  fireEvent.click(screen.getByRole('button', { name: /^#2 / }));
  fireEvent.click(await screen.findByTestId('objective-tf-false'));
  await submit();
  await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
  expect(exam.posts.map(p => p.item)).toEqual([1]);
  await act(async () => { delayed.json({ submissions: [] }); });
  expect(await screen.findByText(/已自动提交 2/)).toBeVisible();
  expect(exam.posts.map(p => p.item)).toEqual([1, 0]);
});

it.each(['switched', 'restored'])('retries failed %s history on a new submit without withholding or repeating ready answers', async mode => {
  const exam = paper([boolean, boolean]);
  const failure = deferredResponse();
  exam.histories.set(1, () => failure.response);
  if (mode === 'restored') exam.draft(1, { content: truth });
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-false'));
  if (mode === 'switched') {
    fireEvent.click(screen.getByRole('button', { name: /^#2 / }));
    fireEvent.click(await screen.findByTestId('objective-tf-true'));
    fireEvent.click(screen.getByRole('button', { name: /^#1 / }));
    await screen.findByTestId('objective-tf-false');
  }
  await submit();
  await act(async () => { failure.fail(); });
  expect(await screen.findByText(/第 2 题未提交/)).toBeVisible();
  expect(exam.posts.map(p => p.item)).toEqual([0]);
  exam.histories.delete(1);
  await submit();
  await screen.findByTestId('assessment-summary');
  expect(exam.posts.map(p => p.item)).toEqual([0, 1]);
});

it('does not send an in-flight manual answer again at the deadline or clear a different tab’s replacement', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const exam = paper([boolean]);
  const delayed = deferredResponse();
  exam.requests.set(0, () => delayed.response);
  const view = exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-true'));
  await submit();
  await waitFor(() => expect(exam.posts).toHaveLength(1));
  exam.draft(0, { content: { boolean_answer: false } });
  await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
  await act(async () => { delayed.json({ submission: { id: 'accepted', assessment_item_id: 'i0' } }); });
  expect(exam.posts).toHaveLength(1);
  view.unmount();
  exam.mount();
  expect(within(await screen.findByTestId('objective-tf-false')).getByRole('radio')).toBeChecked();
});

it('retires an obsolete backup when a revert cannot be saved, rather than submitting it after reload', async () => {
  const exam = paper([boolean]);
  exam.previous.set(0, answer(truth));
  const view = exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-false'));
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('Full', 'QuotaExceededError'); });
  fireEvent.click(screen.getByTestId('objective-tf-true'));
  await submit();
  expect(await screen.findByText('暂无改动需要提交')).toBeVisible();
  view.unmount();
  exam.mount();
  expect(within(await screen.findByTestId('objective-tf-true')).getByRole('radio')).toBeChecked();
  await submit();
  expect(await screen.findByText('暂无改动需要提交')).toBeVisible();
  expect(exam.posts).toHaveLength(0);
});

it('keeps a failed restore visible across confirmation and retries only that item', async () => {
  const exam = paper([boolean, boolean, boolean]);
  const failed = deferredResponse();
  exam.histories.set(2, () => failed.response);
  exam.draft(1, { content: truth });
  exam.draft(2, { content: truth });
  exam.mount();
  fireEvent.click(await screen.findByTestId('objective-tf-false'));
  await submit();
  await act(async () => { failed.fail(); });
  expect(await screen.findByRole('dialog')).toHaveTextContent('#1, #2');
  fireEvent.click(screen.getByTestId('group-confirm-submit-btn'));
  expect(await screen.findByText(/第 3 题未提交/)).toBeVisible();
  expect(exam.posts.map(p => p.item)).toEqual([0, 1]);
  exam.histories.delete(2);
  await submit();
  await screen.findByTestId('assessment-summary');
  expect(exam.posts.map(p => p.item)).toEqual([0, 1, 2]);
});
