import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import type { PluginListItem, ProblemAuthoringDetail } from '../../types/api';
import { deferredResponse } from '../../test/deferred-response';
import { ProblemGroupWorkbench } from './ProblemGroupWorkbench';
import { useGroupPreview, type EditableMember } from './useGroupPreview';

const simulator: PluginListItem = {
  id: 'simulator', plugin_id: 'thirdparty.sim_slots', version: '1.0.0', major_version: 1,
  plugin_api_version: 'v1', execution_mode: 'staged_dag', enabled: true,
  supports_inline_group_authoring: false, created_at: '2026-06-01', updated_at: '2026-06-01',
  manifest: { problem_config_schema: { properties: { prompt: { 'x-student-visible': true } } } },
};

function member(id: string, config: Record<string, unknown>, overrides: Partial<EditableMember> = {}): EditableMember {
  return {
    member_id: id, localKey: id, ordinal: 1, points: 1, source_problem_id: `source-${id}`,
    source_plugin_id: 'builtin.objective', source_plugin_version: '1.0.0',
    source_title: `Title ${id}`, source_statement_md: `Stem ${id}`, source_draft_config: config,
    source_visibility: 'private', source_visibility_scope: 'group_private', pinned_revision_no: 0,
    has_upstream_update: false, needs_inline_publish: true, ...overrides,
  };
}

function librarySlot(pin: string) {
  return member('slot', { prompt: { notes: 'Private draft' } }, {
    source_plugin_id: simulator.plugin_id, source_visibility_scope: 'library',
    source_statement_md: undefined, pinned_source_revision_id: pin, pinned_revision_no: 1,
  });
}

function slotRevision(id: string, projected?: Record<string, unknown>) {
  return Response.json({
    revision: {
      id, problem_id: 'source-slot', plugin_id: simulator.plugin_id, plugin_version: '1.0.0',
      title: 'Simulator', statement_md: `Stem ${id}`, revision_no: 1, created_at: '2026-06-01',
      problem_config: { prompt: { text: id, notes: 'Private grading notes' } },
      public_problem_config: projected,
    }
  });
}

function servePreview(revision?: (path: string) => Response | Promise<Response>) {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (url) => {
    const path = String(url);
    if (path === '/data/v1/uploads/attachment-limits') return Response.json({ count: 2, file_bytes: 10, total_bytes: 12 });
    if (path.startsWith('/api/v1/plugins/')) {
      const id = path.split('/')[4];
      return Response.json({
        plugin_id: id, requested_version: '1.0.0', resolved_version: '1.0.0', display_name: id,
        execution_mode: 'single_shot', answer_payload_schema: { type: 'object' },
        ...(id === simulator.plugin_id
          ? { ui_slots: { answer_input: { entry: 'answer.html', mode: 'replace' } } }
          : { ui_schema: { answer_input: id === 'builtin.subjective'
            ? { widget: 'markdown_editor', attachments_widget: 'attachment_uploader' }
            : { widget: 'form', layout: 'objective_item' } } }),
      });
    }
    if (revision && path.startsWith('/api/v1/problems/')) return revision(path);
    return new Response(null, { status: 404 });
  });
}

function renderGroup(members: EditableMember[]) {
  const detail: ProblemAuthoringDetail = {
    id: 'g', slug: null, title: 'Exam', statement_md: '', visibility: 'private',
    problem_kind: 'group', visibility_scope: 'library', plugin_id: '', plugin_version: '',
    draft_version: 1, latest_revision_id: null, group_members: members, is_maintainer: true,
    created_at: '2026-06-01', updated_at: '2026-06-01',
  };
  render(
    <ThemeProvider><LocaleProvider><MemoryRouter>
      <ProblemGroupWorkbench detail={detail} plugins={[simulator]} onReload={vi.fn()} />
    </MemoryRouter></LocaleProvider></ThemeProvider>,
  );
}

describe('Problem Group student and grading previews', () => {
  beforeEach(() => { window.localStorage.setItem('simulsys.locale', 'en-US'); });
  afterEach(() => {
    vi.restoreAllMocks();
    window.localStorage.removeItem('simulsys.locale');
  });

  it.each(['multi_choice', 'fill_blank'])('sums three one-third credits before rounding with a final %s', async (last) => {
    const user = userEvent.setup();
    servePreview();
    const choice = {
      kind: 'multi_choice', partial_credit_mode: 'proportional', answer_key: ['a', 'b', 'c'],
      options: ['a', 'b', 'c'].map((option_id) => ({ option_id, content_md: `Choice ${option_id}` })),
    };
    renderGroup([
      member('one', choice), member('two', choice),
      last === 'multi_choice' ? member('three', choice) : member('fill', {
        kind: 'fill_blank', blanks: [
          { blank_id: 'left', label: 'First blank', weight: 1, accepted_answers: ['yes'] },
          { blank_id: 'right', weight: 2, accepted_answers: ['no'] },
        ]
      }, { source_statement_md: 'Complete {{left}} and {{right}}.' }),
    ]);
    await user.click(screen.getByTestId('group-try-open'));
    for (const option of await screen.findAllByTestId('objective-option-a')) await user.click(option);
    if (last === 'fill_blank') {
      fireEvent.change(screen.getByRole('textbox', { name: 'First blank' }), { target: { value: 'yes' } });
    }
    await user.click(screen.getByTestId('group-try-grade'));
    expect(screen.getByTestId('group-try-score')).toHaveTextContent('1 / 3');
    const scores = screen.getAllByTestId('objective-grade-score');
    expect(scores).toHaveLength(3);
    for (const score of scores) expect(score).toHaveTextContent('0.3333 / 1');
    if (last === 'fill_blank') {
      expect(screen.getByTestId('objective-report-blank-left')).toHaveTextContent('0.3333 / 0.3333');
    }
  });

  it('keeps code and math literal, with an editable fallback for an old blank mentioned only in code', async () => {
    const user = userEvent.setup();
    servePreview();
    renderGroup([member('fill', {
      kind: 'fill_blank', blanks: [
        { blank_id: 'live', label: 'Live', accepted_answers: ['x'] },
        { blank_id: 'old', label: 'Old', accepted_answers: ['y'] },
      ]
    }, { source_statement_md: '`{{old}}` $x_{{i}}$ **{{live}}**\n\n~~~\n{{live}}\n~~~\n\n$$a_{{old}}$$' })]);
    const quick = screen.getByTestId('preview-member-fill');
    expect(quick.querySelectorAll('.fb-static-slot')).toHaveLength(2);
    expect(quick.querySelector('code')).toHaveTextContent('{{old}}');
    expect(quick.querySelector('pre')).toHaveTextContent('{{live}}');
    expect(quick.querySelectorAll('.katex')).toHaveLength(2);
    await user.click(screen.getByTestId('group-try-open'));
    const stem = await screen.findByTestId('fill-blank-inline-stem');
    expect(within(stem).getAllByRole('textbox')).toHaveLength(1);
    await user.type(within(stem).getByRole('textbox', { name: 'Live' }), 'x');
    await user.type(screen.getByRole('textbox', { name: 'Old' }), 'y');
    await user.click(screen.getByTestId('group-try-grade'));
    expect(screen.getByTestId('group-try-score')).toHaveTextContent('1 / 1');
  });

  it('describes invalid choices and blanks rather than exposing broken answer controls', async () => {
    const user = userEvent.setup();
    servePreview();
    renderGroup([
      member('choice', {
        kind: 'single_choice', options: [
          { option_id: 'a', content_md: 'A' }, { option_id: 'b', content_md: '   ' },
        ]
      }),
      member('fill', { kind: 'fill_blank', blanks: [{ blank_id: 'a' }, { blank_id: 'a' }] }, {
        source_statement_md: 'Answer {{a}}',
      }),
    ]);
    expect(screen.getByTestId('preview-member-choice')).toHaveTextContent(/each with content and a unique ID/);
    expect(screen.getByTestId('preview-member-fill')).toHaveTextContent(/check that the blanks match the stem/);
    await user.click(screen.getByTestId('group-try-open'));
    expect(await screen.findByText(/each with content and a unique ID/)).toBeInTheDocument();
    expect(screen.getByText(/check that the blanks match the stem/)).toBeInTheDocument();
    expect(screen.queryByTestId('widget-objective-item')).not.toBeInTheDocument();
  });

  it('uses only the server solve projection and never substitutes an older deferred library revision', async () => {
    const delayed = deferredResponse();
    servePreview((path) => {
      if (path === '/api/v1/problems/source-slot/revisions/older?view=solve') return delayed.response;
      if (path === '/api/v1/problems/source-slot/revisions/newer?view=solve') {
        return slotRevision('newer', { prompt: { text: 'New prompt' } });
      }
      return slotRevision('newer');
    });
    const copy = { ...librarySlot('older'), localKey: 'copy', member_id: 'copy' };
    const view = renderHook((first) => useGroupPreview('g', [first, copy], [simulator], 'edit'), {
      wrapper: LocaleProvider, initialProps: librarySlot('older'),
    });
    expect(view.result.current.questions[0].public_problem_config).toBeUndefined();
    view.rerender(librarySlot('newer'));
    await waitFor(() => expect(view.result.current.questions[0].public_problem_config).toEqual({ prompt: { text: 'New prompt' } }));
    await act(async () => { delayed.resolve(slotRevision('older', { prompt: { text: 'Old prompt' } })); });
    await waitFor(() => expect(view.result.current.loading).toBe(false));
    expect(view.result.current.questions.map((q) => q.public_problem_config)).toEqual([
      { prompt: { text: 'New prompt' } }, { prompt: { text: 'Old prompt' } },
    ]);
    expect(view.result.current.references.size).toBe(0);
  });

  it('blocks a library plugin when an owner response supplies raw configuration but no projection', async () => {
    const user = userEvent.setup();
    servePreview(() => slotRevision('pin'));
    renderGroup([librarySlot('pin')]);
    await user.click(screen.getByTestId('group-try-open'));
    expect(await screen.findByText(/Could not load the pinned problem revision/)).toBeInTheDocument();
    expect(screen.queryByTestId('toggle-member-slot')).not.toBeInTheDocument();
    expect(screen.queryByTestId('plugin-slot-iframe-answer_input')).not.toBeInTheDocument();
  });

  it('shares only platform quotas between copies of a pinned essay and never borrows private draft rules', async () => {
    const user = userEvent.setup();
    const source = member('first', { manual_grading: { mode: 'holistic', max_points: 10, grading_notes_md: 'Other draft' } }, {
      source_plugin_id: 'builtin.subjective', source_visibility_scope: 'library', pinned_source_revision_id: 'pinned',
      source_public_config: { answer_mode: 'file', max_attachments: 2 },
    });
    servePreview(() => Response.json({ revision: {
      id: 'pinned', problem_id: source.source_problem_id, plugin_id: source.source_plugin_id,
      plugin_version: source.source_plugin_version, statement_md: 'Stem first', public_problem_config: source.source_public_config,
    } }));
    renderGroup([source, { ...source, localKey: 'second', member_id: 'second' }]);
    await user.click(screen.getByTestId('group-try-open'));
    const first = within(screen.getByTestId('group-member-section-first'));
    const second = within(screen.getByTestId('group-member-section-second'));
    const input = await first.findByTestId('attachment-file-input');
    await user.upload(input, new File(['12345678'], 'one.pdf'));
    const other = second.getByTestId('attachment-file-input');
    await user.upload(other, new File(['12345'], 'over.pdf'));
    expect(second.getByRole('alert')).toHaveTextContent(/4 B|group file limit/i);
    expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('1 / 2');
    await user.upload(other, new File(['1234'], 'two.pdf'));
    expect(screen.getByTestId('group-answer-sheet-progress')).toHaveTextContent('2 / 2');
    await user.upload(input, new File(['1'], 'extra.pdf'));
    expect(first.getByRole('alert')).toHaveTextContent(/count|group file limit/i);
    await user.click(first.getByRole('button', { name: 'Reset this question' }));
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Reset this question' }));
    expect(second.getByTestId('uploaded-attachment-0')).toHaveTextContent('two.pdf');
    await user.upload(other, new File(['12345678'], 'fits.pdf'));
    expect(second.getByTestId('uploaded-attachment-1')).toHaveTextContent('fits.pdf');
    await user.click(screen.getByTestId('group-try-grade'));
    expect(await second.findByText(/cannot view the grading rules/i)).toBeVisible();
    expect(screen.getByTestId('group-try-view')).not.toHaveTextContent('Other draft');
    expect(screen.queryByTestId('group-try-score')).toBeNull();
  });

  it('does not use an unrelated draft to grade a deferred, then unauthorized objective revision', async () => {
    const user = userEvent.setup();
    const delayed = deferredResponse();
    servePreview(() => delayed.response);
    renderGroup([
      member('local', { kind: 'true_false', answer_key: true }),
      member('pinned', { kind: 'true_false', answer_key: true, explanation_md: 'Unrelated key' }, {
        source_visibility_scope: 'library', source_public_config: { kind: 'true_false' },
        pinned_source_revision_id: 'pin', pinned_revision_no: 1, source_statement_md: '', points: 2,
      }),
    ]);
    await user.click(screen.getByTestId('group-try-open'));
    for (const choice of await screen.findAllByTestId('objective-tf-true')) await user.click(choice);
    await user.click(screen.getByTestId('group-try-grade'));
    expect(screen.queryByTestId('group-try-score')).not.toBeInTheDocument();
    await act(async () => { delayed.resolve(new Response(null, { status: 403 })); });
    expect(await screen.findByTestId('group-try-score')).toHaveTextContent('1 / 1');
    expect(screen.getByTestId('group-try-skipped')).toHaveTextContent(/1.*2 points/);
    expect(screen.getByTestId('group-member-card-pinned')).toHaveTextContent(/Could not load the answer key/);
    expect(screen.getByTestId('group-try-view')).not.toHaveTextContent('Unrelated key');
  });
});
