import type { ErrorEnvelope } from '../types/api';
import { startLatencyRequest } from '../utils/latencyDiagnostics';

const CSRF_COOKIE_NAME = 'simulsys_csrf';
const CSRF_HEADER_NAME = 'X-CSRF-Token';
const MUTATING_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

let inMemoryCsrfToken: string | null = null;
let unauthorizedHandler: (() => void) | null = null;

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: unknown;
  readonly requestId: string;

  constructor(status: number, code: string, message: string, details?: unknown, requestId = '') {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.details = details;
    this.requestId = requestId;
  }
}

export function setCsrfToken(token: string | null | undefined): void {
  inMemoryCsrfToken = token && token.trim() ? token.trim() : null;
}

export function clearCsrfToken(): void {
  inMemoryCsrfToken = null;
}

export function getCsrfToken(): string | null {
  if (inMemoryCsrfToken) {
    return inMemoryCsrfToken;
  }
  return readCookie(CSRF_COOKIE_NAME);
}

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

function readCookie(name: string): string | null {
  if (typeof document === 'undefined' || !document.cookie) {
    return null;
  }
  const prefix = `${name}=`;
  for (const part of document.cookie.split(';')) {
    const trimmed = part.trim();
    if (trimmed.startsWith(prefix)) {
      const raw = trimmed.slice(prefix.length);
      if (!raw) {
        return null;
      }
      try {
        return decodeURIComponent(raw);
      } catch {
        return raw;
      }
    }
  }
  return null;
}

export interface RequestOptions {
  headers?: HeadersInit;
  signal?: AbortSignal;
  suppressUnauthorizedRedirect?: boolean;
}

function classifyRequestFailure(err: unknown, signal?: AbortSignal): { canceled: boolean; error: string } {
  const name = typeof err === 'object' && err !== null && 'name' in err && typeof err.name === 'string'
    ? err.name
    : '';
  if (name === 'TimeoutError') return { canceled: true, error: 'TIMEOUT' };
  if (name === 'AbortError' || signal?.aborted) return { canceled: true, error: 'ABORTED' };
  return { canceled: false, error: 'NETWORK_ERROR' };
}

async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  options: RequestOptions = {},
): Promise<T> {
  const upperMethod = method.toUpperCase();
  const headers = new Headers(options.headers);
  headers.set('Accept', 'application/json');

  let encodedBody: BodyInit | undefined;
  if (body !== undefined) {
    if (body instanceof FormData || body instanceof Blob || body instanceof ArrayBuffer) {
      encodedBody = body;
    } else {
      headers.set('Content-Type', 'application/json');
      encodedBody = JSON.stringify(body);
    }
  }

  if (MUTATING_METHODS.has(upperMethod)) {
    const csrf = getCsrfToken();
    if (csrf) {
      headers.set(CSRF_HEADER_NAME, csrf);
    }
  }

  const tracker = startLatencyRequest(upperMethod, path);
  const fetchStartedAt = typeof performance !== 'undefined' ? performance.now() : Date.now();
  let response: Response;
  try {
    response = await fetch(path, {
      method: upperMethod,
      credentials: 'include',
      headers,
      body: encodedBody,
      signal: options.signal,
    });
  } catch (err) {
    const failure = classifyRequestFailure(err, options.signal);
    tracker.complete({
      status: null,
      ok: false,
      requestIdHeader: null,
      serverTimingHeader: null,
      error: failure.error,
      canceled: failure.canceled,
      fetchStartedAt,
    });
    throw err;
  }

  const requestIdHeader = response.headers.get('X-Request-Id');
  const serverTimingHeader = response.headers.get('Server-Timing');
  let recorded = false;
  const finish = (error: string | null, canceled = false) => {
    if (recorded) return;
    recorded = true;
    const effectiveError = error ?? (response.ok ? null : 'HTTP_ERROR');
    tracker.complete({
      status: response.status,
      ok: response.ok && effectiveError === null && !canceled,
      requestIdHeader,
      serverTimingHeader,
      error: effectiveError,
      canceled,
      fetchStartedAt,
    });
  };

  try {
    if (!response.ok) {
      let code = 'HTTP_ERROR';
      let message = response.statusText || `HTTP ${response.status}`;
      let details: unknown;
      let requestId = response.headers.get('X-Request-Id') || '';

      const contentType = response.headers.get('Content-Type') || '';
      if (contentType.includes('application/json')) {
        try {
          const envelope = (await response.json()) as ErrorEnvelope;
          if (envelope?.error?.code) {
            code = envelope.error.code;
          }
          if (envelope?.error?.message) {
            message = envelope.error.message;
          }
          if (envelope?.error?.details !== undefined) {
            details = envelope.error.details;
          }
          if (envelope?.request_id) {
            requestId = envelope.request_id;
          }
        } catch {
          // Keep HTTP fallback message if JSON parsing fails.
        }
      }

      if (
        response.status === 401 &&
        !options.suppressUnauthorizedRedirect &&
        !path.startsWith('/api/v1/auth/login') &&
        !path.startsWith('/api/v1/auth/change-password') &&
        !path.startsWith('/api/v1/auth/me')
      ) {
        unauthorizedHandler?.();
      }

      throw new ApiError(response.status, code, message, details, requestId);
    }

    if (response.status === 204) {
      finish(null);
      return undefined as T;
    }

    const contentType = response.headers.get('Content-Type') || '';
    if (contentType.includes('application/json')) {
      const data = (await response.json()) as T;
      finish(null);
      return data;
    }
    const text = (await response.text()) as unknown as T;
    finish(null);
    return text;
  } catch (err) {
    if (err instanceof ApiError) {
      finish('HTTP_ERROR', false);
    } else {
      const failure = classifyRequestFailure(err, options.signal);
      finish(failure.canceled ? failure.error : 'RESPONSE_ERROR', failure.canceled);
    }
    throw err;
  }
}

export const apiClient = {
  get: <T>(path: string, options?: RequestOptions) => request<T>('GET', path, undefined, options),
  post: <T>(path: string, body?: unknown, options?: RequestOptions) =>
    request<T>('POST', path, body, options),
  put: <T>(path: string, body?: unknown, options?: RequestOptions) =>
    request<T>('PUT', path, body, options),
  patch: <T>(path: string, body?: unknown, options?: RequestOptions) =>
    request<T>('PATCH', path, body, options),
  delete: <T>(path: string, options?: RequestOptions) =>
    request<T>('DELETE', path, undefined, options),
};
