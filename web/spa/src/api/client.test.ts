import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError, apiClient, clearCsrfToken, setCsrfToken, setUnauthorizedHandler } from './client';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });
}

describe('apiClient', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    clearCsrfToken();
    setUnauthorizedHandler(null);
  });

  it('always includes credentials and omits X-CSRF-Token on safe GET requests', async () => {
    setCsrfToken('csrf-token-123');
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse({ self_registration_enabled: true }),
    );

    const data = await apiClient.get<{ self_registration_enabled: boolean }>('/api/v1/auth/config');

    expect(data.self_registration_enabled).toBe(true);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0];
    expect(url).toBe('/api/v1/auth/config');
    expect(init?.credentials).toBe('include');
    const headers = new Headers(init?.headers);
    expect(headers.get('X-CSRF-Token')).toBeNull();
  });

  it('attaches X-CSRF-Token on POST, PUT, PATCH, and DELETE requests', async () => {
    setCsrfToken('csrf-mem-xyz');
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({ ok: true }));

    await apiClient.post('/api/v1/tokens', { name: 'cli' });
    await apiClient.put('/api/v1/items/1', { title: 'a' });
    await apiClient.patch('/api/v1/admin/settings', { self_registration_enabled: false });
    await apiClient.delete('/api/v1/tokens/tok-1');

    expect(fetchSpy).toHaveBeenCalledTimes(4);
    for (const call of fetchSpy.mock.calls) {
      const init = call[1];
      expect(init?.credentials).toBe('include');
      const headers = new Headers(init?.headers);
      expect(headers.get('X-CSRF-Token')).toBe('csrf-mem-xyz');
    }
  });

  it('falls back to reading simulsys_csrf cookie when in-memory token is unset', async () => {
    clearCsrfToken();
    document.cookie = 'simulsys_csrf=cookie-csrf-999; path=/';
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse({ status: 'logged_out' }));

    await apiClient.post('/api/v1/auth/logout');

    const headers = new Headers(fetchSpy.mock.calls[0][1]?.headers);
    expect(headers.get('X-CSRF-Token')).toBe('cookie-csrf-999');
  });

  it('parses structured ErrorEnvelope into ApiError with code, status, details, and requestId', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse(
        {
          error: {
            code: 'RATE_LIMITED',
            message: 'too many login attempts',
            details: { retry_after_seconds: 15 },
          },
          request_id: 'req-0192',
        },
        429,
      ),
    );

    let caught: unknown;
    try {
      await apiClient.post('/api/v1/auth/login', { username: 'alice', password: 'bad' });
    } catch (err) {
      caught = err;
    }

    expect(caught).toBeInstanceOf(ApiError);
    const apiErr = caught as ApiError;
    expect(apiErr.status).toBe(429);
    expect(apiErr.code).toBe('RATE_LIMITED');
    expect(apiErr.message).toBe('too many login attempts');
    expect(apiErr.requestId).toBe('req-0192');
    expect(apiErr.details).toEqual({ retry_after_seconds: 15 });
  });

  it('notifies unauthorized handler on 401 for non-auth endpoints unless suppressed', async () => {
    const onUnauthorized = vi.fn();
    setUnauthorizedHandler(onUnauthorized);

    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      jsonResponse(
        { error: { code: 'UNAUTHORIZED', message: 'invalid session' }, request_id: 'req-401' },
        401,
      ),
    );

    await expect(apiClient.get('/api/v1/tokens')).rejects.toBeInstanceOf(ApiError);
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });
});
