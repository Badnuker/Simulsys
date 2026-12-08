import { act, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { EvaluationView } from '../types/api';
import { useEvaluationLiveStream } from './useEvaluationLiveStream';

class MockEventSource {
  static instances: MockEventSource[] = [];
  readonly url: string;
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent<string>) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  closed = false;
  private listeners = new Map<string, Array<(ev: MessageEvent<string>) => void>>();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, cb: (ev: MessageEvent<string>) => void) {
    const list = this.listeners.get(type) ?? [];
    list.push(cb);
    this.listeners.set(type, list);
  }

  emit(type: string, payload: unknown) {
    const ev = { data: JSON.stringify(payload) } as MessageEvent<string>;
    for (const cb of this.listeners.get(type) ?? []) {
      cb(ev);
    }
  }

  triggerError() {
    this.onerror?.(new Event('error'));
  }

  close() {
    this.closed = true;
  }
}

function Harness({ evalId }: { evalId: string }) {
  const { evaluation, connectionMode } = useEvaluationLiveStream({
    evaluationId: evalId,
    pollIntervalMs: 40,
  });
  return (
    <div>
      <span data-testid="mode">{connectionMode}</span>
      <span data-testid="status">{evaluation?.status ?? 'none'}</span>
      <span data-testid="cases">
        {evaluation?.live_progress
          ? `${evaluation.live_progress.completed_cases}/${evaluation.live_progress.total_cases}`
          : '-'}
      </span>
      <span data-testid="verdict">{evaluation?.verdict ?? '-'}</span>
    </div>
  );
}

describe('useEvaluationLiveStream (SSE + polling fallback)', () => {
  const origEventSource = globalThis.EventSource;

  afterEach(() => {
    MockEventSource.instances = [];
    globalThis.EventSource = origEventSource;
    vi.restoreAllMocks();
  });

  it('streams live SSE progress updates and closes cleanly upon terminal evaluation status', async () => {
    globalThis.EventSource = MockEventSource as unknown as typeof EventSource;

    render(<Harness evalId="eval-sse-1" />);
    expect(MockEventSource.instances).toHaveLength(1);
    const es = MockEventSource.instances[0];
    expect(es.url).toBe('/api/v1/evaluations/eval-sse-1/events');

    const runningEval: EvaluationView = {
      id: 'eval-sse-1',
      submission_id: 'sub-1',
      eval_seq: 1,
      trigger_kind: 'initial',
      status: 'Running',
      live_progress: {
        completed_cases: 2,
        total_cases: 5,
        updated_at: '2026-01-01T00:00:01Z',
      },
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:01Z',
    };

    act(() => {
      es.emit('evaluation', { evaluation: runningEval });
    });

    expect(screen.getByTestId('mode')).toHaveTextContent('sse');
    expect(screen.getByTestId('status')).toHaveTextContent('Running');
    expect(screen.getByTestId('cases')).toHaveTextContent('2/5');
    expect(es.closed).toBe(false);

    const doneEval: EvaluationView = {
      ...runningEval,
      status: 'Completed',
      verdict: 'Accepted',
      live_progress: null,
    };

    act(() => {
      es.emit('evaluation', { evaluation: doneEval });
    });

    expect(screen.getByTestId('status')).toHaveTextContent('Completed');
    expect(screen.getByTestId('verdict')).toHaveTextContent('Accepted');
    expect(screen.getByTestId('mode')).toHaveTextContent('closed');
    expect(es.closed).toBe(true);
  });

  it('automatically falls back to short-polling on SSE disconnect until terminal state', async () => {
    globalThis.EventSource = MockEventSource as unknown as typeof EventSource;

    let pollCount = 0;
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => {
      pollCount += 1;
      const ev: EvaluationView =
        pollCount === 1
          ? {
              id: 'eval-fb-1',
              submission_id: 'sub-2',
              eval_seq: 1,
              trigger_kind: 'initial',
              status: 'Running',
              live_progress: {
                completed_cases: 1,
                total_cases: 2,
                updated_at: '2026-01-01T00:00:02Z',
              },
              created_at: '2026-01-01T00:00:00Z',
              updated_at: '2026-01-01T00:00:02Z',
            }
          : {
              id: 'eval-fb-1',
              submission_id: 'sub-2',
              eval_seq: 1,
              trigger_kind: 'initial',
              status: 'Completed',
              verdict: 'Accepted',
              created_at: '2026-01-01T00:00:00Z',
              updated_at: '2026-01-01T00:00:04Z',
            };
      return new Response(JSON.stringify({ evaluation: ev }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    render(<Harness evalId="eval-fb-1" />);
    const es = MockEventSource.instances[0];

    act(() => {
      es.triggerError();
    });

    expect(es.closed).toBe(true);
    await waitFor(() => {
      expect(screen.getByTestId('status')).toHaveTextContent('Completed');
    });
    expect(screen.getByTestId('verdict')).toHaveTextContent('Accepted');
    expect(screen.getByTestId('mode')).toHaveTextContent('closed');
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/evaluations/eval-fb-1',
      expect.objectContaining({ method: 'GET' }),
    );
    expect(pollCount).toBe(2);
  });
});
