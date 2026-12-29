import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';

export interface ActiveCountdown {
  timed: boolean;
  assessmentId: string;
  assessmentTitle?: string;
  effectiveDeadline: string;
}

interface CountdownContextValue {
  active: ActiveCountdown | null;
  remainingMs: number | null;
  expired: boolean;
  formatted: string | null;
  setActiveCountdown: (next: ActiveCountdown | null) => void;
  clearCountdown: () => void;
}

const NOOP_CONTEXT: CountdownContextValue = {
  active: null,
  remainingMs: null,
  expired: false,
  formatted: null,
  setActiveCountdown: () => {},
  clearCountdown: () => {},
};

const CountdownContext = createContext<CountdownContextValue>(NOOP_CONTEXT);

export function formatRemainingDuration(ms: number): string {
  const clamped = Math.max(0, Math.floor(ms / 1000));
  const days = Math.floor(clamped / 86400);
  const hours = Math.floor((clamped % 86400) / 3600);
  const minutes = Math.floor((clamped % 3600) / 60);
  const seconds = clamped % 60;
  const hh = String(hours).padStart(2, '0');
  const mm = String(minutes).padStart(2, '0');
  const ss = String(seconds).padStart(2, '0');
  return days > 0 ? `${days}d ${hh}:${mm}:${ss}` : `${hh}:${mm}:${ss}`;
}

export function CountdownProvider({ children }: { children: ReactNode }) {
  const [active, setActive] = useState<ActiveCountdown | null>(null);
  const [nowMs, setNowMs] = useState<number>(() => Date.now());

  const setActiveCountdown = useCallback((next: ActiveCountdown | null) => {
    setActive(next);
    setNowMs(Date.now());
  }, []);

  const clearCountdown = useCallback(() => {
    setActive(null);
  }, []);

  useEffect(() => {
    if (!active) {
      return;
    }
    setNowMs(Date.now());
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 1000);
    return () => window.clearInterval(timer);
  }, [active]);

  const value = useMemo<CountdownContextValue>(() => {
    if (!active) {
      return {
        active: null,
        remainingMs: null,
        expired: false,
        formatted: null,
        setActiveCountdown,
        clearCountdown,
      };
    }
    const targetMs = Date.parse(active.effectiveDeadline);
    if (Number.isNaN(targetMs)) {
      return {
        active,
        remainingMs: null,
        expired: false,
        formatted: null,
        setActiveCountdown,
        clearCountdown,
      };
    }
    const remainingMs = Math.max(0, targetMs - nowMs);
    return {
      active,
      remainingMs,
      expired: remainingMs <= 0,
      formatted: formatRemainingDuration(remainingMs),
      setActiveCountdown,
      clearCountdown,
    };
  }, [active, nowMs, setActiveCountdown, clearCountdown]);

  return <CountdownContext.Provider value={value}>{children}</CountdownContext.Provider>;
}

export function useCountdown(): CountdownContextValue {
  return useContext(CountdownContext);
}
