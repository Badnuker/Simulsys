import { useCallback, useEffect, useRef, useState } from 'react';
import { ApiError } from '../api/client';
import { submissionsApi } from '../api/submissions';
import type { EvaluationView } from '../types/api';
import { isTerminalEvaluationStatus } from '../utils/format';

export type LiveConnectionMode = 'idle' | 'connecting' | 'sse' | 'polling' | 'closed';

export interface UseEvaluationLiveStreamOptions {
  evaluationId: string | null;
  initialEvaluation?: EvaluationView | null;
  pollIntervalMs?: number;
  onUpdate?: (evaluation: EvaluationView) => void;
}

export interface UseEvaluationLiveStreamResult {
  evaluation: EvaluationView | null;
  connectionMode: LiveConnectionMode;
  error: 'report.unavailable' | 'common.unknownError' | null;
  refresh: () => Promise<EvaluationView | undefined>;
}

/**
 * Tracks an Evaluation in real time via authenticated SSE (`GET /api/v1/evaluations/{id}/events`),
 * closing automatically on terminal statuses and seamlessly falling back to short-polling if
 * EventSource disconnects or is unavailable.
 */
export function useEvaluationLiveStream({
  evaluationId,
  initialEvaluation = null,
  pollIntervalMs = 1500,
  onUpdate,
}: UseEvaluationLiveStreamOptions): UseEvaluationLiveStreamResult {
  const [evaluation, setEvaluation] = useState<EvaluationView | null>(() =>
    initialEvaluation && initialEvaluation.id === evaluationId ? initialEvaluation : null,
  );
  const [connectionMode, setConnectionMode] = useState<LiveConnectionMode>('idle');
  const [error, setError] = useState<UseEvaluationLiveStreamResult['error']>(null);

  const pending = useRef<AbortController | null>(null);
  const onUpdateRef = useRef(onUpdate);
  onUpdateRef.current = onUpdate;

  const applyEvaluation = useCallback((next: EvaluationView) => {
    pending.current?.abort();
    pending.current = null;
    setEvaluation(next);
    setError(null);
    onUpdateRef.current?.(next);
  }, []);

  const refresh = useCallback(async () => {
    if (!evaluationId) return;
    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    const { signal } = controller;
    try {
      const { evaluation: next } = await submissionsApi.getEvaluation(evaluationId, signal);
      if (signal.aborted) return;
      applyEvaluation(next);
      if (isTerminalEvaluationStatus(next.status)) setConnectionMode('closed');
      return next;
    } catch (err) {
      if (signal.aborted) return;
      const unavailable = err instanceof ApiError && (err.status === 403 || err.status === 404);
      if (unavailable) setEvaluation(null);
      setError(unavailable ? 'report.unavailable' : 'common.unknownError');
    } finally {
      if (pending.current === controller) pending.current = null;
    }
  }, [applyEvaluation, evaluationId]);

  useEffect(() => {
    if (!evaluationId) {
      setEvaluation(null);
      setConnectionMode('idle');
      setError(null);
      return;
    }

    setError(null);
    let cancelled = false;
    let eventSource: EventSource | null = null;
    let pollTimer: ReturnType<typeof setTimeout> | null = null;
    let terminalReached = false;

    if (initialEvaluation && initialEvaluation.id === evaluationId) {
      applyEvaluation(initialEvaluation);
      if (isTerminalEvaluationStatus(initialEvaluation.status)) {
        terminalReached = true;
        setConnectionMode('closed');
        setError(null);
        // A synchronous submission may have completed without a full detail read.
        if (!initialEvaluation.report && !initialEvaluation.active_evaluation_id && initialEvaluation.status === 'Completed') {
          void refresh();
        }
        return () => pending.current?.abort();
      }
    } else {
      setEvaluation(null);
    }

    const cleanup = () => {
      cancelled = true;
      pending.current?.abort();
      if (eventSource) {
        eventSource.close();
        eventSource = null;
      }
      if (pollTimer !== null) {
        clearTimeout(pollTimer);
        pollTimer = null;
      }
    };

    const startPolling = () => {
      if (cancelled || terminalReached) {
        return;
      }
      if (eventSource) {
        eventSource.close();
        eventSource = null;
      }
      setConnectionMode('polling');

      const pollOnce = async () => {
        if (cancelled || terminalReached) {
          return;
        }
        const next = pending.current ? undefined : await refresh();
        if (next && isTerminalEvaluationStatus(next.status)) terminalReached = true;
        if (!cancelled && !terminalReached) {
          pollTimer = setTimeout(() => {
            void pollOnce();
          }, pollIntervalMs);
        }
      };

      void pollOnce();
    };

    if (typeof EventSource === 'undefined') {
      startPolling();
      return cleanup;
    }

    setConnectionMode('connecting');
    setError(null);

    try {
      const url = submissionsApi.getEvaluationEventsUrl(evaluationId);
      eventSource = new EventSource(url, { withCredentials: true });
    } catch {
      startPolling();
      return cleanup;
    }

    const handleFrame = (rawData: string) => {
      if (cancelled || !rawData) {
        return;
      }
      try {
        const parsed = JSON.parse(rawData) as { evaluation?: EvaluationView };
        if (!parsed.evaluation) {
          return;
        }
        applyEvaluation(parsed.evaluation);
        if (isTerminalEvaluationStatus(parsed.evaluation.status)) {
          terminalReached = true;
          setConnectionMode('closed');
          if (eventSource) {
            eventSource.close();
            eventSource = null;
          }
        } else {
          setConnectionMode('sse');
        }
      } catch {
        // Ignore malformed SSE frames and keep listening.
      }
    };

    eventSource.onopen = () => {
      if (!cancelled && !terminalReached) {
        setConnectionMode('sse');
      }
    };

    eventSource.addEventListener('evaluation', (ev) => {
      handleFrame((ev as MessageEvent<string>).data);
    });

    eventSource.onmessage = (ev) => {
      handleFrame(ev.data);
    };

    eventSource.onerror = () => {
      if (cancelled || terminalReached) {
        return;
      }
      startPolling();
    };

    return cleanup;
  }, [applyEvaluation, evaluationId, initialEvaluation, pollIntervalMs, refresh]);

  return {
    evaluation,
    connectionMode,
    error,
    refresh,
  };
}
