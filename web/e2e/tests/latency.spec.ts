import { randomUUID } from 'node:crypto';
import type { Page } from '@playwright/test';
import { createNetworkGate } from '../support/network-gate';
import { expect, loginViaUI, test, type StackInfo } from '../support/stack';

interface ApiLatencyRecord {
  kind: 'api';
  seq: number;
  nav_seq: number | null;
  ts: number;
  page: 'practice' | 'assessment' | 'list' | 'other';
  method: string;
  route: string;
  status: number | null;
  ok: boolean;
  request_id: string | null;
  duration_ms: number;
  queue_ms: number | null;
  ttfb_ms: number | null;
  response_ms: number | null;
  resource_timing: 'resource' | 'unavailable';
  server_timing_source: 'header' | 'performance' | 'unavailable';
  server_app_ms: number | null;
  server_db_ms: number | null;
  server_pool_ms: number | null;
  canceled: boolean;
  error: string | null;
}

interface NavigationLatencyRecord {
  kind: 'navigation';
  seq: number;
  nav_seq: number;
  ts: number;
  page: 'practice' | 'assessment' | 'list' | 'other';
  initial: boolean;
  status: 'pending' | 'ready' | 'failed' | 'abandoned';
  paper_cached: boolean | null;
  interactive_ms: number | null;
  request_count: number;
  failed_request_count: number;
  canceled_request_count: number;
}

type LatencyRecord = ApiLatencyRecord | NavigationLatencyRecord;

declare global {
  interface Window {
    simulsysLatency: () => LatencyRecord[];
  }
}

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

async function csrfHeaders(page: Page, baseUrl: string) {
  const csrf = (await page.context().cookies(baseUrl)).find((cookie) => cookie.name === 'simulsys_csrf');
  if (!csrf) throw new Error('simulsys_csrf cookie not found after login');
  return { 'X-CSRF-Token': csrf.value };
}

async function readDiagnostics(page: Page): Promise<LatencyRecord[]> {
  return page.evaluate(() => window.simulsysLatency());
}

async function createPublishedObjective(page: Page, stack: StackInfo, title: string, statement: string) {
  const headers = await csrfHeaders(page, stack.baseUrl);
  const created = await page.request.post(`${stack.baseUrl}/api/v1/problems`, {
    headers,
    data: {
      title,
      statement_md: statement,
      visibility: 'public',
      plugin_id: 'builtin.objective',
      plugin_version: '1.0.0',
      draft_config: {
        kind: 'single_choice',
        options: [
          { option_id: 'opt_1', content_md: 'Paris' },
          { option_id: 'opt_2', content_md: 'Lyon' },
        ],
        answer_key: 'opt_1',
      },
    },
  });
  expect(created.status(), await created.text()).toBe(201);
  const { problem } = (await created.json()) as { problem: { id: string } };
  const published = await page.request.post(`${stack.baseUrl}/api/v1/problems/${problem.id}/publish`, { headers });
  expect(published.status(), await published.text()).toBe(201);
  return { id: problem.id, headers };
}

test('Independent practice reports real request timings and cached re-entry without leaking page data', async ({
  page, stack,
}) => {
  const suffix = randomUUID().slice(0, 8);
  const title = `Latency practice ${suffix}`;
  const statement = `What is the capital of France? ${suffix}`;
  const password = stack.adminPass;
  await loginViaUI(page, stack.baseUrl, stack.adminUser, password);
  const { id: problemId } = await createPublishedObjective(page, stack, title, statement);

  await page.goto(`${stack.baseUrl}/problems`, { waitUntil: 'domcontentloaded' });
  const row = page.getByTestId('problems-table').getByRole('row').filter({ hasText: title });
  const enter = row.getByRole('link', { name: title, exact: true });
  await expect(enter).toBeVisible();

  await expect.poll(async () => {
    const records = await readDiagnostics(page);
    const nav = records.find(
      (record): record is NavigationLatencyRecord => record.kind === 'navigation' &&
        record.page === 'list' && record.status === 'ready',
    );
    const api = records.find(
      (record): record is ApiLatencyRecord => record.kind === 'api' &&
        record.page === 'list' && record.route === '/api/v1/problems' && record.status === 200,
    );
    return Boolean(nav && api);
  }, { message: 'list navigation and catalog request should be recorded' }).toBe(true);

  let records = await readDiagnostics(page);
  const listNav = records.find(
    (record): record is NavigationLatencyRecord => record.kind === 'navigation' &&
      record.page === 'list' && record.status === 'ready',
  );
  const listApi = records.find(
    (record): record is ApiLatencyRecord => record.kind === 'api' &&
      record.page === 'list' && record.route === '/api/v1/problems' && record.status === 200,
  );
  expect(listNav).toMatchObject({ page: 'list', initial: true, status: 'ready', paper_cached: null });
  expect(listNav?.interactive_ms).toEqual(expect.any(Number));
  expect(listApi).toMatchObject({
    route: '/api/v1/problems',
    method: 'GET',
    page: 'list',
    status: 200,
    ok: true,
    nav_seq: listNav?.seq,
    resource_timing: 'resource',
    canceled: false,
    error: null,
  });
  expect(listApi?.request_id).toMatch(UUID_RE);
  expect(listApi?.ttfb_ms).toEqual(expect.any(Number));

  await enter.click();
  const item = page.getByTestId('widget-objective-item');
  await expect(item).toBeVisible();
  await expect(page.getByTestId('objective-option-opt_1').getByRole('radio')).toBeVisible();

  await expect.poll(async () => {
    const current = await readDiagnostics(page);
    return current.some((record) => record.kind === 'navigation' && record.page === 'practice' &&
      record.status === 'ready' && record.initial === false);
  }, { message: 'fresh practice navigation should become interactive' }).toBe(true);

  records = await readDiagnostics(page);
  const freshNav = records.find(
    (record): record is NavigationLatencyRecord => record.kind === 'navigation' &&
      record.page === 'practice' && record.status === 'ready' && record.initial === false,
  );
  expect(freshNav).toMatchObject({ page: 'practice', initial: false, status: 'ready', paper_cached: false });
  expect(freshNav?.interactive_ms).toEqual(expect.any(Number));
  const freshApis = records.filter(
    (record): record is ApiLatencyRecord => record.kind === 'api' && record.nav_seq === freshNav?.seq,
  );
  const detailApi = freshApis.find((record) => record.route === '/api/v1/problems/:id');
  expect(detailApi).toMatchObject({
    route: '/api/v1/problems/:id',
    method: 'GET',
    page: 'practice',
    status: 200,
    ok: true,
    resource_timing: 'resource',
    server_timing_source: 'header',
    server_app_ms: expect.any(Number),
    server_db_ms: expect.any(Number),
    server_pool_ms: expect.any(Number),
  });
  expect(detailApi?.ttfb_ms).toEqual(expect.any(Number));
  expect(detailApi?.response_ms).toEqual(expect.any(Number));
  expect(detailApi?.queue_ms).toEqual(expect.any(Number));
  expect(detailApi?.request_id).toMatch(UUID_RE);

  // Leave practice and wait for the authorized catalog refresh to confirm the recent-paper cache.
  const back = page.locator('aside nav a[href="/problems"]');
  const catalog = page.waitForResponse((response) =>
    response.url().includes('/api/v1/problems?view=solve&practice=1') && response.request().method() === 'GET');
  await back.click();
  await catalog;
  await expect(enter).toBeVisible();
  await expect.poll(async () => {
    const current = await readDiagnostics(page);
    const listNavs = current.filter(
      (record): record is NavigationLatencyRecord => record.kind === 'navigation' && record.page === 'list',
    );
    const latest = listNavs[listNavs.length - 1];
    return Boolean(latest && current.some((record) => record.kind === 'api' &&
      record.nav_seq === latest.seq && record.route === '/api/v1/problems' && record.status === 200));
  }, { message: 'return to list should complete the catalog refresh' }).toBe(true);

  // Hold the authoritative revalidation so only a cached paper can appear immediately.
  const detailUrl = `${stack.baseUrl}/api/v1/problems/${problemId}?view=solve`;
  const gate = await createNetworkGate(page, detailUrl, { times: 1 });
  try {
    await enter.click();
    await gate.waitForRequest();
    await expect(item).toBeVisible({ timeout: 2000 });
    await expect(page.getByTestId('objective-option-opt_1').getByRole('radio')).toBeVisible();

    await expect.poll(async () => {
      const current = await readDiagnostics(page);
      return current.some((record) => record.kind === 'navigation' && record.page === 'practice' &&
        record.status === 'ready' && record.paper_cached === true);
    }, { message: 'cached practice navigation should become interactive before revalidation' }).toBe(true);

    records = await readDiagnostics(page);
    const cachedNav = records.find(
      (record): record is NavigationLatencyRecord => record.kind === 'navigation' &&
        record.page === 'practice' && record.status === 'ready' && record.paper_cached === true,
    );
    expect(cachedNav?.interactive_ms).toEqual(expect.any(Number));
    expect(records.some((record) => record.kind === 'api' &&
      record.nav_seq === cachedNav?.seq && record.route === '/api/v1/problems/:id')).toBe(false);
    const cachedInteractiveMs = cachedNav?.interactive_ms;
    const cachedSeq = cachedNav?.seq;

    await gate.release(0);
    await expect.poll(async () => {
      const current = await readDiagnostics(page);
      return current.some((record) => record.kind === 'api' && record.nav_seq === cachedSeq &&
        record.route === '/api/v1/problems/:id' && record.status === 200);
    }, { message: 'held revalidation should complete after release' }).toBe(true);

    records = await readDiagnostics(page);
    const settledNav = records.find((record) => record.kind === 'navigation' && record.seq === cachedSeq);
    expect(settledNav).toMatchObject({
      paper_cached: true,
      status: 'ready',
      interactive_ms: cachedInteractiveMs,
    });
    await expect(item).toBeVisible();
  } finally {
    await gate.dispose();
  }

  records = await readDiagnostics(page);
  expect(Array.isArray(records)).toBe(true);
  expect(records.every((record) => record.kind === 'api' || record.kind === 'navigation')).toBe(true);
  for (const record of records) {
    if (record.kind !== 'api') continue;
    expect(record.method).toMatch(/^[A-Z]+$/);
    expect(record.route.startsWith('/api/v1/')).toBe(true);
    if (record.status !== null) expect(record.request_id).toMatch(UUID_RE);
  }
  const serialized = JSON.stringify(records);
  for (const secret of [problemId, title, statement, suffix, 'Paris', 'view=solve', 'problem_id',
    'answer_key', password, 'simulsys_csrf', 'http://', 'startTime', 'responseEnd']) {
    expect(serialized).not.toContain(secret);
  }
  const allowedRequestIds = new Set(
    records
      .filter((record): record is ApiLatencyRecord => record.kind === 'api' && record.request_id !== null)
      .map((record) => record.request_id as string),
  );
  for (const match of serialized.match(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/gi) ?? []) {
    expect(allowedRequestIds.has(match.toLowerCase())).toBe(true);
  }
  expect(JSON.parse(JSON.stringify(records))).toEqual(records);
});
