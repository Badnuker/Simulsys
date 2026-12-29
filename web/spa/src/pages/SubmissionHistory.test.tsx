import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../contexts/LocaleContext';
import { ThemeProvider } from '../contexts/ThemeContext';
import { deferredResponse } from '../test/deferred-response';
import type { EvaluationView, SubmissionView } from '../types/api';
import { ProblemDetailPage } from './ProblemDetailPage';
import { SubmissionsPage } from './SubmissionsPage';

vi.mock('../contexts/AuthContext', () => ({
  useOptionalAuth: () => ({ user: { id: 'viewer', global_role: 'instructor' } }),
}));

const date = '2026-03-01T12:00:00Z';
const submission: SubmissionView = {
  id: 'previous', user_id: 'viewer', problem_id: 'quiz', problem_revision_id: 'first',
  active_evaluation_id: 'rejudge', effective_status: 'Completed', effective_verdict: 'Accepted',
  effective_normalized_score: 1, is_late: false, late_penalty_ratio: 0, rejudge_in_progress: false,
  has_review_record: false, late_waived: false, created_at: date,
};
const evaluation: EvaluationView = {
  id: 'rejudge', submission_id: submission.id, eval_seq: 2, trigger_kind: 'single_rejudge',
  status: 'Completed', verdict: 'Accepted', effective_normalized_score: 1,
  report: { verdict: 'Accepted', normalized_score: 1, summary: 'Accepted on rejudge' },
  created_at: date, updated_at: date,
};
const latest = {
  id: 'second', problem_id: 'quiz', title: 'New publication', revision_no: 2,
  plugin_id: 'builtin.subjective', plugin_version: '2.0.0', statement_md: 'Explain why.',
  public_problem_config: { answer_mode: 'online', min_words: 1 }, created_at: date,
};
const currentProblem = {
  id: 'quiz', latest_revision_id: latest.id, latest_revision: latest, ui_descriptors: [],
};

function json(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } });
}

function archived() {
  return json({ error: { code: 'NO_PUBLISHED_REVISION', message: 'No practice revision' } }, 404);
}

function openPage(entry: string, respond: (url: string) => Response | Promise<Response>) {
  window.localStorage.setItem('simulsys.locale', 'en-US');
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => respond(String(input)));
  render(
    <ThemeProvider>
      <LocaleProvider>
        <MemoryRouter initialEntries={[entry]}>
          <Routes>
            <Route path="/problems/:problemId" element={<ProblemDetailPage />} />
            <Route path="/submissions" element={<SubmissionsPage />} />
          </Routes>
        </MemoryRouter>
      </LocaleProvider>
    </ThemeProvider>,
  );
}

describe('Historical submission reports', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
  });

  it('does not restore withdrawn grades when an earlier filtered request arrives late', async () => {
    const user = userEvent.setup();
    const delayed = deferredResponse();
    let first = true;
    openPage('/submissions', (url) => {
      if (!url.startsWith('/api/v1/submissions?')) return json({ problems: [] });
      if (first) {
        first = false;
        return delayed.response;
      }
      return json({ submissions: [{ ...submission, effective_verdict: null, effective_normalized_score: null }] });
    });
    await user.selectOptions(screen.getByTestId('submissions-status-filter'), 'Completed');
    const history = await screen.findByTestId('submissions-table');
    expect(history).toHaveTextContent('Hidden');
    await act(async () => delayed.json({ submissions: [submission], next_cursor: 'previous' }));
    expect(history).toHaveTextContent('Hidden');
    expect(history).not.toHaveTextContent('Accepted');
    expect(screen.queryByRole('button', { name: 'Load More' })).not.toBeInTheDocument();
  });
  it('counts a real zero in the scored portion without scoring self-check members', async () => {
    openPage('/submissions', (url) => url.startsWith('/api/v1/submissions?') ? json({
      submissions: [
        {
          ...submission, effective_verdict: 'SelfCheck', effective_normalized_score: null,
          scored_portion: { earned: 0, maximum: 30, self_check: 70 }
        },
        { ...submission, id: 'essay', effective_verdict: 'SelfCheck', effective_normalized_score: null },
      ]
    }) : json({ problems: [] }));
    const row = (await screen.findByTitle('previous')).closest('tr')!;
    expect(row).toHaveTextContent('Scored portion 0 / 30');
    expect(row).toHaveTextContent('Self-check coverage 70');
    expect(row).not.toHaveTextContent('0%');
    expect(screen.getByTitle('essay').closest('tr')).toHaveTextContent('Not scored');
  });
  it('opens an archived result and its authorized artifact from My Submissions without access to the paper', async () => {
    const user = userEvent.setup();
    const digest = 'a'.repeat(64);
    openPage('/submissions', (url) => {
      if (url === '/api/v1/problems?view=solve') return json({ problems: [] });
      if (url === '/api/v1/problems/quiz?view=solve') return archived();
      if (url.startsWith('/api/v1/submissions?')) return json({ submissions: [submission] });
      if (url === '/api/v1/submissions/previous') return json({ submission });
      if (url === '/api/v1/evaluations/rejudge') return json({
        evaluation: {
          ...evaluation, report: { ...evaluation.report, artifacts: [{ name: 'log.txt', size_bytes: 17, sha256: digest }] },
        }
      });
      return json({}, 404);
    });
    const row = (await screen.findByRole('link', { name: /View Report/i })).closest('tr')!;
    await user.click(within(row).getByRole('cell', { name: '100%' }));
    expect(await screen.findByText('Accepted on rejudge')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute('href', `/data/v1/submissions/previous/artifacts/${digest}`);
    await waitFor(() => expect(screen.getByTestId('subtab-solve')).toBeDisabled());
    expect(screen.queryByRole('button', { name: 'Resubmit' })).not.toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('paginates archived history and opens a submission with no active evaluation using its own latest run', async () => {
    const user = userEvent.setup();
    openPage('/submissions', (url) => {
      if (url === '/api/v1/problems?view=solve') return json({ problems: [{ id: 'quiz', title: 'Archived quiz' }] });
      if (url === '/api/v1/problems/quiz?view=solve') return archived();
      if (url.startsWith('/api/v1/submissions?')) return url.includes('after=newer')
        ? json({ submissions: [{ ...submission, active_evaluation_id: null }] })
        : json({ submissions: [{ ...submission, id: 'newer', active_evaluation_id: 'other' }], next_cursor: 'newer' });
      if (url === '/api/v1/submissions/previous/evaluations') return json({ evaluations: [evaluation] });
      if (url === '/api/v1/evaluations/rejudge') return json({ evaluation });
      return json({}, 404);
    });
    await user.click(await screen.findByRole('link', { name: 'Archived quiz' }));
    await user.click(await screen.findByRole('button', { name: /Load More/i }));
    const row = (await screen.findByTitle('previous')).closest('tr')!;
    await user.click(within(row).getByRole('cell', { name: '100%' }));
    expect(await screen.findByText('Accepted on rejudge')).toBeInTheDocument();
    expect(screen.getByTestId('report-score-value')).toHaveTextContent('100%');
  });

  it('shows an off-page submission and its publication while the latest practice request is still pending', async () => {
    const pending = deferredResponse();
    openPage('/problems/quiz?tab=report&submissionId=previous', (url) => {
      if (url === '/api/v1/problems/quiz?view=solve') return pending.response;
      if (url.startsWith('/api/v1/submissions?')) return json({
        submissions: [
          { ...submission, id: 'newer', active_evaluation_id: 'other', problem_revision_id: 'second' },
        ]
      });
      if (url === '/api/v1/submissions/previous') return json({ submission });
      if (url === '/api/v1/evaluations/rejudge') return json({ evaluation });
      if (url === '/api/v1/problems/quiz/revisions/first?view=solve') return json({
        revision: {
          ...latest, id: 'first', title: 'Submitted publication', revision_no: 1, plugin_version: '1.0.0',
        }
      });
      return json({}, 404);
    });
    try {
      expect(await screen.findByText('Accepted on rejudge')).toBeInTheDocument();
      expect(await screen.findByRole('heading', { name: 'Submitted publication' })).toBeInTheDocument();
    } finally {
      pending.json({ problem: currentProblem });
    }
    await screen.findByRole('button', { name: 'Back to Solve' });
    expect(screen.getByText('Revision 1')).toBeVisible();
    expect(screen.queryByText(/builtin\.subjective/)).not.toBeInTheDocument();
    expect(screen.queryByText('New publication')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Resubmit' })).not.toBeInTheDocument();
  });

  it('removes an inaccessible report on refresh and retries without reusing the old grade', async () => {
    const user = userEvent.setup();
    let access = true;
    openPage('/problems/quiz?tab=report&submissionId=previous', (url) => {
      if (url === '/api/v1/problems/quiz?view=solve') return archived();
      if (url === '/api/v1/submissions/previous') return json({ submission });
      if (url === '/api/v1/evaluations/rejudge') return access ? json({ evaluation }) : json({}, 403);
      return json({}, 404);
    });
    await screen.findByText('Accepted on rejudge');
    access = false;
    await user.click(screen.getByRole('button', { name: 'Refresh' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Grade report not found or access denied.');
    expect(screen.queryByText('Accepted on rejudge')).not.toBeInTheDocument();
    expect(screen.queryByText('100%')).not.toBeInTheDocument();
    access = true;
    await user.click(screen.getByRole('button', { name: /Retry/i }));
    expect(await screen.findByText('Accepted on rejudge')).toBeVisible();
  });
  it('keeps newly withdrawn feedback hidden when a stale report refresh finishes', async () => {
    const user = userEvent.setup();
    const delayed = deferredResponse();
    let request = 0;
    openPage('/problems/quiz?tab=report&submissionId=previous', (url) => {
      if (url === '/api/v1/problems/quiz?view=solve') return archived();
      if (url.startsWith('/api/v1/submissions?')) return json({ submissions: [submission] });
      if (url === '/api/v1/submissions/previous') return json({ submission });
      if (url === '/api/v1/evaluations/rejudge') {
        request++;
        if (request === 1) return json({ evaluation });
        if (request === 2) return delayed.response;
        return json({ evaluation: { ...evaluation, verdict: null, effective_normalized_score: null, report: null } });
      }
      return json({}, 404);
    });
    await screen.findByText('Accepted on rejudge');
    const refresh = screen.getByRole('button', { name: 'Refresh' });
    await user.click(refresh);
    await user.click(refresh);
    await screen.findByText(/hidden by the active assessment/);
    await act(async () => delayed.json({ evaluation }));
    expect(screen.queryByText('Accepted on rejudge')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('subtab-submissions'));
    expect(screen.getByTestId('subpage-submissions')).toHaveTextContent('Hidden');
    expect(screen.getByTestId('subpage-submissions')).not.toHaveTextContent('100%');
  });
  it('opens an older run from the active report without attributing current points to it', async () => {
    const user = userEvent.setup();
    const active = {
      ...evaluation, active_evaluation_id: evaluation.id, effective_points: 17,
      effective_normalized_score: 0.85, has_review_record: true,
      report: {
        verdict: 'Accepted', normalized_score: 0.85, raw_score: 100, raw_max_score: 100,
        score_overridden_by: 'review', review_comment: 'Allow for rounding'
      }
    };
    const original = {
      ...evaluation, id: 'first-run', active_evaluation_id: evaluation.id,
      eval_seq: 1, trigger_kind: 'initial', verdict: 'WrongAnswer', effective_normalized_score: 0,
      report: { verdict: 'WrongAnswer', normalized_score: 0, summary: 'Before correction' }
    };
    openPage('/problems/quiz?tab=report&submissionId=previous', (url) => {
      if (url === '/api/v1/problems/quiz?view=solve') return archived();
      if (url === '/api/v1/submissions/previous') return json({ submission });
      if (url === '/api/v1/submissions/previous/evaluations') return json({ evaluations: [active, original] });
      if (url === '/api/v1/evaluations/rejudge') return json({ evaluation: active });
      if (url === '/api/v1/evaluations/first-run') return json({ evaluation: original });
      return json({}, 404);
    });
    expect(await screen.findByText('Allow for rounding')).toBeVisible();
    expect(screen.getByTestId('report-score-value')).toHaveTextContent('85%');
    expect(screen.getByTestId('report-score-value')).not.toHaveTextContent('100 / 100');
    expect(screen.getByText('17 pts')).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Run history' }));
    await user.click(await screen.findByRole('link', { name: /#1.*Wrong Answer/i }));
    await screen.findByText('Before correction');
    expect(screen.getByTestId('report-score-value')).toHaveTextContent('0%');
    expect(screen.queryByText('17 pts')).not.toBeInTheDocument();
    await user.click(screen.getByRole('link', { name: 'View active result' }));
    expect(await screen.findByText('Allow for rounding')).toBeVisible();
  });
  it('uses frozen group member metadata and keeps the active rejudge intact when refreshing an earlier run', async () => {
    const user = userEvent.setup();
    const member = {
      member_id: 'essay', ordinal: 1, points: 10, child_problem_id: 'child', child_problem_revision_id: 'c1',
      title: 'Original essay', plugin_id: 'builtin.subjective', plugin_version: '1.0.0',
      statement_md: 'Explain.', public_problem_config: { answer_mode: 'online', min_words: 1 },
    };
    const group = { ...latest, problem_kind: 'group', plugin_id: '', plugin_version: '' };
    let refreshed = false;
    openPage('/problems/quiz?tab=report&submissionId=previous&evaluationId=original', (url) => {
      if (url === '/api/v1/problems/quiz?view=solve') return json({
        problem: {
          ...currentProblem, is_maintainer: true, latest_revision: {
            ...group, group_members: [{ ...member, title: 'Replacement essay', plugin_version: '2.0.0', child_problem_revision_id: 'c2' }],
          },
        }
      });
      if (url === '/api/v1/problems/quiz/revisions/first?view=solve') return json({
        revision: {
          ...group, id: 'first', title: 'Original paper', revision_no: 1, group_members: [member],
        }
      });
      if (url === '/api/v1/plugins/builtin.subjective/ui-descriptor?version=1.0.0') return json({
        plugin_id: member.plugin_id, requested_version: '1.0.0', resolved_version: '1.0.1', display_name: 'Pinned essay viewer',
      });
      if (url.startsWith('/api/v1/submissions?')) return json({ submissions: [submission] });
      if (url === '/api/v1/submissions/previous') return json({ submission });
      if (url === '/api/v1/evaluations/original') return json({
        evaluation: {
          ...evaluation, id: 'original', eval_seq: 1, trigger_kind: 'initial', verdict: 'Partial', effective_normalized_score: 0.5,
          report: { verdict: 'Partial', normalized_score: 0.5, summary: refreshed ? 'Updated comments' : 'Original comments' },
          member_evaluations: [{ ...member, evaluation_id: 'member-run', status: 'Completed', verdict: 'Partial', earned_points: 5 }],
        }
      });
      if (url === '/api/v1/evaluations/rejudge') return json({ evaluation });
      return json({}, 404);
    });
    expect(await screen.findByText('Pinned essay viewer')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Original paper' })).toBeInTheDocument();
    expect(screen.getByTestId('group-member-pill-essay')).toHaveTextContent('Original essay: 5/10');
    expect(screen.queryByTestId('rejudge-member-btn-essay')).not.toBeInTheDocument();
    expect(screen.queryByTestId('review-member-btn-essay')).not.toBeInTheDocument();
    expect(screen.getByTestId('report-score-value')).toHaveTextContent('50%');
    expect(screen.queryByRole('button', { name: 'Resubmit' })).not.toBeInTheDocument();
    refreshed = true;
    await user.click(screen.getByRole('button', { name: 'Refresh' }));
    await screen.findByText('Updated comments');
    await user.click(screen.getByTestId('subtab-submissions'));
    const history = screen.getByTestId('subpage-submissions');
    expect(history).toHaveTextContent('Accepted');
    expect(history).toHaveTextContent('100%');
    const report = within(history).getByRole('link', { name: /View Report/i });
    expect(report).toHaveAttribute('href', '/problems/quiz?tab=report&submissionId=previous&evaluationId=rejudge');
    await user.click(report);
    expect(await screen.findByText('Accepted on rejudge')).toBeInTheDocument();
    await user.click(screen.getByTestId('subtab-solve'));
    expect(screen.getByRole('heading', { name: 'New publication' })).toBeInTheDocument();
  });

  it('does not grant assessment review or practice resubmission from a problem maintainer role', async () => {
    const member = {
      member_id: 'private', ordinal: 1, points: 5, title: 'Essay', child_problem_revision_id: 'c1',
      plugin_id: 'builtin.subjective', plugin_version: '1.0.0', public_problem_config: { answer_mode: 'online', min_words: 1 },
    };
    const exam = {
      ...submission, assessment_id: 'exam', assessment_item_id: 'item', problem_revision_id: latest.id,
      effective_verdict: null, effective_normalized_score: null
    };
    openPage('/problems/quiz?tab=report&submissionId=previous', (url) => {
      if (url === '/api/v1/problems/quiz?view=solve') return json({
        problem: {
          ...currentProblem, is_maintainer: true, latest_revision: {
            ...latest, problem_kind: 'group', plugin_id: '', plugin_version: '', group_members: [member],
          },
        }
      });
      if (url.startsWith('/api/v1/submissions?')) return json({ submissions: [exam] });
      if (url === '/api/v1/submissions/previous') return json({ submission: exam });
      if (url === '/api/v1/evaluations/rejudge') return json({
        evaluation: {
          ...evaluation, report: null, verdict: null, effective_normalized_score: null,
          member_evaluations: [{ ...member, evaluation_id: 'member-run', status: 'Completed' }],
        }
      });
      return json({}, 403);
    });
    await screen.findByRole('button', { name: 'Back to Solve' });
    expect(await screen.findByTestId('group-member-redacted-private')).toBeInTheDocument();
    expect(screen.queryByTestId('review-member-btn-private')).not.toBeInTheDocument();
    expect(screen.queryByTestId('rejudge-member-btn-private')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Resubmit' })).not.toBeInTheDocument();
  });

  it.each(['missing submission', 'forbidden submission', 'forbidden evaluation', 'different problem', 'different submission'])(
    'does not use an unrelated current result when the linked report is unavailable: %s', async (scenario) => {
      openPage('/problems/quiz?tab=report&submissionId=previous&evaluationId=rejudge', (url) => {
        if (url === '/api/v1/problems/quiz?view=solve') return json({ problem: currentProblem });
        if (url.startsWith('/api/v1/submissions?')) return json({
          submissions: [
            { ...submission, id: 'current', active_evaluation_id: 'current-eval', problem_revision_id: 'second' },
          ]
        });
        if (url === '/api/v1/submissions/previous') {
          if (scenario === 'missing submission') return json({}, 404);
          if (scenario === 'forbidden submission') return json({}, 403);
          return json({ submission: { ...submission, problem_id: scenario === 'different problem' ? 'private' : 'quiz' } });
        }
        if (url === '/api/v1/evaluations/rejudge' && scenario === 'forbidden evaluation') return json({}, 403);
        if (url.startsWith('/api/v1/evaluations/')) return json({
          evaluation: {
            ...evaluation, submission_id: scenario === 'different submission' ? 'current' : 'previous',
          }
        });
        return json({}, 404);
      });
      expect(await screen.findByRole('alert')).toHaveTextContent('Grade report not found or access denied.');
      expect(screen.queryByTestId('widget-grade-report')).not.toBeInTheDocument();
      expect(screen.queryByRole('button', { name: 'Resubmit' })).not.toBeInTheDocument();
      expect(screen.getByTestId('subtab-report')).not.toHaveTextContent('Accepted');
    },
  );
});
