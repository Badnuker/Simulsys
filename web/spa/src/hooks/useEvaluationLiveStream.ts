import { useCallback, useEffect, useRef, useState } from 'react';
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
  error: string | null;
  refresh: () => Promise<void>;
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
  const [error, setError] = useState<string | null>(null);

  const onUpdateRef = useRef(onUpdate);
  onUpdateRef.current = onUpdate;

  const applyEvaluation = useCallback((next: EvaluationView) => {
    setEvaluation(next);
    setError(null);
    onUpdateRef.current?.(next);
  }, []);

  const refresh = useCallback(async () => {
    if (!evaluationId) {
      return;
    }
    try {
      const res = await submissionsApi.getEvaluation(evaluationId);
      applyEvaluation(res.evaluation);
      if (isTerminalEvaluationStatus(res.evaluation.status)) {
        setConnectionMode('closed');
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load evaluation');
    }
  }, [applyEvaluation, evaluationId]);

  useEffect(() => {
    if (!evaluationId) {
      setEvaluation(null);
      setConnectionMode('idle');
      setError(null);
      return;
    }

    let cancelled = false;
    let eventSource: EventSource | null = null;
    let pollTimer: ReturnType<typeof setTimeout> | null = null;
    let terminalReached = false;

    if (initialEvaluation && initialEvaluation.id === evaluationId) {
      setEvaluation(initialEvaluation);
      if (isTerminalEvaluationStatus(initialEvaluation.status)) {
        terminalReached = true;
        setConnectionMode('closed');
        setError(null);
        // Fetch once to ensure complete report/redacted details if initial payload omitted report.
        if (!initialEvaluation.report && initialEvaluation.status === 'Completed') {
          void submissionsApi
            .getEvaluation(evaluationId)
            .then((res) => {
              if (!cancelled) {
                applyEvaluation(res.evaluation);
              }
            })
            .catch(() => {});
        }
        return () => {
          cancelled = true;
        };
      }
    } else {
      setEvaluation(null);
    }

    const cleanup = () => {
      cancelled = true;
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
        try {
          const res = await submissionsApi.getEvaluation(evaluationId);
          if (cancelled) {
            return;
          }
          applyEvaluation(res.evaluation);
          if (isTerminalEvaluationStatus(res.evaluation.status)) {
            terminalReached = true;
            setConnectionMode('closed');
            return;
          }
        } catch (err) {
          if (!cancelled) {
            setError(err instanceof Error ? err.message : 'Failed to poll evaluation');
          }
        }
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
  }, [applyEvaluation, evaluationId, initialEvaluation, pollIntervalMs]);

  return {
    evaluation,
    connectionMode,
    error,
    refresh,
  };
}
