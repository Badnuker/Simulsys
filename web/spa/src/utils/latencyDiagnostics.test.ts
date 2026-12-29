import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { apiClient, clearCsrfToken, setUnauthorizedHandler } from '../api/client';
import {
  LATENCY_RECORD_LIMIT,
  markNavigationFailed,
  markNavigationInteractive,
  notePaperSource,
  observeNavigation,
  resetLatencyDiagnostics,
  startLatencyRequest,
  type ApiLatencyRecord,
  type NavigationLatencyRecord,
} from './latencyDiagnostics';

const REQUEST_UUID = '0194a7b0-6b9a-7c2e-8d3f-1234567890ab';

function resourceEntry(
  name: string,
  start: number,
  overrides: Partial<PerformanceResourceTiming> & { serverTiming?: PerformanceServerTiming[] } = {},
): PerformanceResourceTiming {
  return {
    name,
    entryType: 'resource',
    startTime: start,
    duration: 18,
    fetchStart: start,
    requestStart: start + 2,
    responseStart: start + 12,
    responseEnd: start + 18,
    ...overrides,
  } as unknown as PerformanceResourceTiming;
}

function jsonResponse(body: unknown, headers: Record<string, string> = {}, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8', ...headers },
  });
}

function apiRecords(): ApiLatencyRecord[] {
  return window.simulsysLatency().filter((record): record is ApiLatencyRecord => record.kind === 'api');
}

function navRecords(): NavigationLatencyRecord[] {
  return window.simulsysLatency().filter(
    (record): record is NavigationLatencyRecord => record.kind === 'navigation',
  );
}

describe('latency diagnostics', () => {
  beforeEach(() => {
    resetLatencyDiagnostics();
    clearCsrfToken();
    setUnauthorizedHandler(null);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('records API timings, server metrics and validated request UUID without leaking raw requests', async () => {
    observeNavigation('/problems/problem-secret-id');
    const entries: PerformanceResourceTiming[] = [];
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? new URL(input, location.href).href
        : input instanceof URL ? input.href : input.url;
      entries.push(resourceEntry(url, performance.now()));
      return jsonResponse({ problems: [] }, {
        'X-Request-Id': REQUEST_UUID,
        'Server-Timing': 'app;dur=8.5, db;dur="3.25", pool;dur=1.0, cache;dur=99',
      });
    });
    vi.spyOn(performance, 'getEntriesByName').mockImplementation((name: string) =>
      entries.filter((entry) => entry.name === name) as unknown as PerformanceEntry[],
    );

    await apiClient.get('/api/v1/problems/problem-secret-id?view=solve&user=alice');

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [record] = apiRecords();
    expect(record).toMatchObject({
      kind: 'api',
      page: 'practice',
      method: 'GET',
      route: '/api/v1/problems/:id',
      status: 200,
      ok: true,
      request_id: REQUEST_UUID,
      queue_ms: 2,
      ttfb_ms: 10,
      response_ms: 6,
      resource_timing: 'resource',
      server_timing_source: 'header',
      server_app_ms: 8.5,
      server_db_ms: 3.25,
      server_pool_ms: 1,
      canceled: false,
      error: null,
    });
    expect(record.duration_ms).toBeGreaterThanOrEqual(0);
    expect(record.nav_seq).toBe(navRecords()[0].seq);
    expect(navRecords()[0].request_count).toBe(1);
    expect(navRecords()[0].failed_request_count).toBe(0);

    const snapshot = window.simulsysLatency();
    expect(JSON.parse(JSON.stringify(snapshot))).toEqual(snapshot);
    const serialized = JSON.stringify(snapshot);
    expect(serialized).not.toContain('problem-secret-id');
    expect(serialized).not.toContain('view=solve');
    expect(serialized).not.toContain('user=alice');
    expect(serialized).not.toContain('http://');
    expect(serialized).not.toContain(REQUEST_UUID.toUpperCase());
    expect(serialized).not.toContain('startTime');
    expect(serialized).not.toContain('fetchStart');
  });

  it('falls back to PerformanceServerTiming and marks missing timings unavailable', async () => {
    const entries: PerformanceResourceTiming[] = [];
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementationOnce(async (input) => {
      const url = typeof input === 'string' ? new URL(input, location.href).href
        : input instanceof URL ? input.href : input.url;
      entries.push(resourceEntry(url, performance.now(), {
        serverTiming: [
          { name: 'app', duration: 14.5, description: '' },
          { name: 'db', duration: 2, description: '' },
        ] as PerformanceServerTiming[],
      }));
      return jsonResponse({ assessment: {} }, { 'X-Request-Id': 'req-not-a-uuid-secret' });
    });
    vi.spyOn(performance, 'getEntriesByName').mockImplementation((name: string) =>
      entries.filter((entry) => entry.name === name) as unknown as PerformanceEntry[],
    );
    observeNavigation('/assessments/assessment-secret-id');

    await apiClient.get('/api/v1/assessments/assessment-secret-id');
    let [record] = apiRecords();
    expect(record.server_timing_source).toBe('performance');
    expect(record.server_app_ms).toBe(14.5);
    expect(record.server_db_ms).toBe(2);
    expect(record.server_pool_ms).toBeNull();
    expect(record.request_id).toBeNull();
    expect(record.page).toBe('assessment');
    expect(JSON.stringify(record)).not.toContain('req-not-a-uuid-secret');

    observeNavigation('/assessments');
    vi.spyOn(performance, 'getEntriesByName').mockReturnValue([]);
    fetchSpy.mockResolvedValueOnce(jsonResponse({ assessments: [] }));
    await apiClient.get('/api/v1/assessments?limit=20');
    const records = apiRecords();
    record = records[records.length - 1];
    expect(record.route).toBe('/api/v1/assessments');
    expect(record.page).toBe('list');
    expect(record.resource_timing).toBe('unavailable');
    expect(record.server_timing_source).toBe('unavailable');
    expect(record.queue_ms).toBeNull();
    expect(record.ttfb_ms).toBeNull();
    expect(record.response_ms).toBeNull();
    expect(record.server_app_ms).toBeNull();
    expect(record.server_db_ms).toBeNull();
    expect(record.server_pool_ms).toBeNull();
    expect(record.duration_ms).toBeGreaterThanOrEqual(0);
  });

  it('records cancellation, timeout and network/http failures with safe codes only', async () => {
    observeNavigation('/problems');
    vi.spyOn(performance, 'getEntriesByName').mockReturnValue([]);
    const fetchSpy = vi.spyOn(globalThis, 'fetch');

    fetchSpy.mockRejectedValueOnce(new DOMException('secret-abort-detail', 'AbortError'));
    await expect(apiClient.get('/api/v1/submissions')).rejects.toThrow('secret-abort-detail');

    fetchSpy.mockRejectedValueOnce(new DOMException('secret-timeout-detail', 'TimeoutError'));
    await expect(apiClient.get('/api/v1/submissions')).rejects.toThrow('secret-timeout-detail');

    fetchSpy.mockRejectedValueOnce(new Error('secret-network-detail'));
    await expect(apiClient.get('/api/v1/submissions')).rejects.toThrow('secret-network-detail');

    fetchSpy.mockResolvedValueOnce(jsonResponse({
      error: { code: 'SECRET_SERVER_CODE', message: 'secret-server-message' },
      request_id: REQUEST_UUID,
    }, {}, 503));
    await expect(apiClient.get('/api/v1/submissions')).rejects.toMatchObject({ status: 503 });

    fetchSpy.mockResolvedValueOnce(new Response('not-json', {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    }));
    await expect(apiClient.get('/api/v1/submissions')).rejects.toThrow(SyntaxError);

    const records = apiRecords();
    expect(records).toHaveLength(5);
    expect(records[0]).toMatchObject({ canceled: true, error: 'ABORTED', status: null, ok: false });
    expect(records[1]).toMatchObject({ canceled: true, error: 'TIMEOUT', status: null, ok: false });
    expect(records[2]).toMatchObject({ canceled: false, error: 'NETWORK_ERROR', status: null, ok: false });
    expect(records[3]).toMatchObject({ canceled: false, error: 'HTTP_ERROR', status: 503, ok: false });
    expect(records[4]).toMatchObject({ canceled: false, error: 'RESPONSE_ERROR', status: 200, ok: false });
    const serialized = JSON.stringify(window.simulsysLatency());
    for (const secret of ['secret-abort-detail', 'secret-timeout-detail', 'secret-network-detail',
      'secret-server-message', 'SECRET_SERVER_CODE']) {
      expect(serialized).not.toContain(secret);
    }
    const nav = navRecords()[0];
    expect(nav.request_count).toBe(5);
    expect(nav.canceled_request_count).toBe(2);
    expect(nav.failed_request_count).toBe(3);
  });

  it('rolls over the bounded ring buffer and returns detached snapshots', () => {
    for (let i = 0; i < LATENCY_RECORD_LIMIT + 50; i++) {
      const tracker = startLatencyRequest('get', `/api/v1/problems/problem-${i}/dataset/file?token=secret-${i}`);
      tracker.complete({
        status: 200,
        ok: true,
        requestIdHeader: null,
        serverTimingHeader: null,
        error: null,
        canceled: false,
      });
    }
    const snapshot = window.simulsysLatency();
    expect(snapshot).toHaveLength(LATENCY_RECORD_LIMIT);
    expect(snapshot[0].seq).toBe(51);
    expect(snapshot[snapshot.length - 1].seq).toBe(LATENCY_RECORD_LIMIT + 50);
    expect(JSON.stringify(snapshot)).not.toContain('problem-');
    expect(JSON.stringify(snapshot)).not.toContain('token=secret');

    snapshot.pop();
    expect(window.simulsysLatency()).toHaveLength(LATENCY_RECORD_LIMIT);
    expect(window.simulsysLatency().every((record) => JSON.parse(JSON.stringify(record)) !== null)).toBe(true);
  });

  it('tracks navigation lifecycle per page category and cached vs fresh paper', () => {
    observeNavigation('/problems');
    observeNavigation('/problems');
    expect(navRecords()).toHaveLength(1);
    expect(navRecords()[0]).toMatchObject({ page: 'list', initial: true, status: 'pending', interactive_ms: null });
    markNavigationInteractive();
    expect(navRecords()[0]).toMatchObject({ status: 'ready', paper_cached: null });
    expect(navRecords()[0].interactive_ms).toBeGreaterThanOrEqual(0);

    observeNavigation('/problems/problem-secret-id');
    expect(navRecords()).toHaveLength(2);
    expect(navRecords()[1]).toMatchObject({ page: 'practice', initial: false, status: 'pending', paper_cached: null });
    notePaperSource(false);
    markNavigationInteractive();
    expect(navRecords()[1]).toMatchObject({ status: 'ready', paper_cached: false });

    observeNavigation('/problems/other-secret-id');
    expect(navRecords()[1].status).toBe('ready');
    expect(navRecords()[2]).toMatchObject({ page: 'practice', status: 'pending' });
    notePaperSource(true);
    notePaperSource(false);
    markNavigationInteractive();
    expect(navRecords()[2]).toMatchObject({ status: 'ready', paper_cached: true });
    expect(navRecords()[2].interactive_ms).toBeGreaterThanOrEqual(0);

    observeNavigation('/problems/third-secret-id');
    expect(navRecords()[3]).toMatchObject({ page: 'practice', status: 'pending' });
    observeNavigation('/assessments/assessment-secret-id');
    expect(navRecords()[3].status).toBe('abandoned');
    expect(navRecords()[4]).toMatchObject({ page: 'assessment', status: 'pending', paper_cached: null });
    markNavigationFailed();
    expect(navRecords()[4]).toMatchObject({ status: 'failed', interactive_ms: null });
    markNavigationInteractive();
    expect(navRecords()[4]).toMatchObject({ status: 'ready', interactive_ms: expect.any(Number) });

    const serialized = JSON.stringify(window.simulsysLatency());
    expect(serialized).not.toContain('problem-secret-id');
    expect(serialized).not.toContain('other-secret-id');
    expect(serialized).not.toContain('third-secret-id');
    expect(serialized).not.toContain('assessment-secret-id');
    expect(serialized).not.toContain('/problems/');
    expect(window.simulsysLatency()[0].kind).toBe('navigation');
  });
});
