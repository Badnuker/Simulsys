import type { EvaluationStatus, Verdict } from '../types/api';

export function isTerminalEvaluationStatus(status: EvaluationStatus | string | undefined): boolean {
  return (
    status === 'Completed' ||
    status === 'Failed' ||
    status === 'Canceled' ||
    status === 'AwaitingReview'
  );
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) {
    return '0 B';
  }
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  const kb = bytes / 1024;
  if (kb < 1024) {
    return `${kb.toFixed(1)} KiB`;
  }
  const mb = kb / 1024;
  return `${mb.toFixed(2)} MiB`;
}

export function formatDateTime(iso: string | null | undefined, locale: 'zh-CN' | 'en-US'): string {
  if (!iso) {
    return '-';
  }
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso;
  }
  return d.toLocaleString(locale, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

export function formatNormalizedScore(score: number | null | undefined): string {
  if (score === null || score === undefined || !Number.isFinite(score)) {
    return '-';
  }
  return `${Math.round(score * 1000) / 10}%`;
}

export function verdictBadgeClass(
  verdict?: Verdict | string | null,
  status?: EvaluationStatus | string | null,
): string {
  if (status === 'Pending' || status === 'Running') {
    return 'badge badge-accent';
  }
  if (status === 'AwaitingReview') {
    return 'badge badge-purple';
  }
  if (status === 'Canceled') {
    return 'badge';
  }
  switch (verdict) {
    case 'Accepted':
    case 'Graded':
      return 'badge badge-ok';
    case 'Partial':
      return 'badge badge-warn';
    case 'WrongAnswer':
    case 'CompileError':
    case 'TimeLimitExceeded':
    case 'MemoryLimitExceeded':
    case 'OutputLimitExceeded':
    case 'RuntimeError':
    case 'SystemError':
      return 'badge badge-err';
    default:
      return 'badge';
  }
}

export function resolvePathValue(obj: unknown, dotPath: string): unknown {
  if (!obj || typeof obj !== 'object' || !dotPath) {
    return undefined;
  }
  const parts = dotPath.split('.').filter(Boolean);
  let cur: unknown = obj;
  for (const part of parts) {
    if (cur && typeof cur === 'object' && part in (cur as Record<string, unknown>)) {
      cur = (cur as Record<string, unknown>)[part];
    } else {
      return undefined;
    }
  }
  return cur;
}
