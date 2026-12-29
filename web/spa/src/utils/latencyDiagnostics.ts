// Bounded, memory-only frontend latency diagnostics. Never upload telemetry and
// never expose raw URLs, paths, queries, body content, credentials or user data.

export const LATENCY_RECORD_LIMIT = 250;

export type LatencyPage = 'practice' | 'assessment' | 'list' | 'other';

export interface ApiLatencyRecord {
  kind: 'api';
  seq: number;
  nav_seq: number | null;
  ts: number;
  page: LatencyPage;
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

export interface NavigationLatencyRecord {
  kind: 'navigation';
  seq: number;
  nav_seq: number;
  ts: number;
  page: LatencyPage;
  initial: boolean;
  status: 'pending' | 'ready' | 'failed' | 'abandoned';
  paper_cached: boolean | null;
  interactive_ms: number | null;
  request_count: number;
  failed_request_count: number;
  canceled_request_count: number;
}

export type LatencyRecord = ApiLatencyRecord | NavigationLatencyRecord;

declare global {
  interface Window {
    simulsysLatency: () => LatencyRecord[];
  }
}

const API_PATH_ALLOWLIST: Record<string, true> = Object.freeze({
  api: true, v1: true, auth: true, config: true, me: true, login: true, logout: true,
  register: true, 'change-password': true, problems: true, assessments: true, submissions: true,
  tokens: true, evaluations: true, 'work-units': true, reviews: true, 'rejudge-batches': true,
  rejudge: true, revision: true, revisions: true, publish: true, dataset: true, data: true,
  files: true, file: true, groups: true, 'inline-members': true, promote: true, sync: true,
  maintainers: true, items: true, members: true, attempt: true, start: true, close: true,
  join: true, gradebook: true, stream: true, events: true, uploads: true, attachments: true,
  download: true, batch: true, rebuild: true, 'validate-publish': true, 'ui-descriptor': true,
  admin: true, ops: true, status: true, nodes: true, 'enrollment-tokens': true, drain: true,
  revoke: true, plugins: true, packages: true, settings: true, users: true, import: true,
  'audit-logs': true, blobs: true, gc: true, diagnostics: true,
});

const SAFE_METHODS: Record<string, true> = Object.freeze({
  GET: true, POST: true, PUT: true, PATCH: true, DELETE: true, HEAD: true, OPTIONS: true,
});
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const FAILURE_CODES: Record<string, true> = {
  ABORTED: true, TIMEOUT: true, NETWORK_ERROR: true, HTTP_ERROR: true, RESPONSE_ERROR: true,
};

const records: LatencyRecord[] = [];
let nextSeq = 1;
let currentNavSeq: number | null = null;
let currentNavStartedAt = 0;
let currentPage: LatencyPage = 'other';
let lastPathname: string | null = null;
let hasObservedNavigation = false;

function now(): number {
  return typeof performance !== 'undefined' && typeof performance.now === 'function'
    ? performance.now()
    : Date.now();
}

function roundMs(value: number): number {
  return Math.round(Math.max(0, value) * 100) / 100;
}

function appendRecord(record: LatencyRecord): void {
  records.push(record);
  if (records.length > LATENCY_RECORD_LIMIT) {
    records.splice(0, records.length - LATENCY_RECORD_LIMIT);
  }
}

function currentNavigation(): NavigationLatencyRecord | null {
  if (currentNavSeq === null) return null;
  for (let i = records.length - 1; i >= 0; i--) {
    const record = records[i];
    if (record.kind === 'navigation' && record.seq === currentNavSeq) return record;
  }
  return null;
}

function classifyLatencyPage(pathname: string): LatencyPage {
  if (pathname === '/problems' || pathname === '/assessments' || pathname === '/authoring/assessments') {
    return 'list';
  }
  if (pathname.startsWith('/problems/')) return 'practice';
  if (pathname.startsWith('/assessments/') || pathname.startsWith('/authoring/assessments/')) {
    return 'assessment';
  }
  return 'other';
}

// Fixed safe route template: query/hash dropped and any segment not on the API
// allowlist becomes ":id", so raw IDs, slugs and titles never reach diagnostics.
function sanitizeApiRoute(path: string): string {
  let pathname = path;
  try {
    pathname = new URL(path, 'http://simulsys.invalid').pathname;
  } catch {
    const cut = path.split(/[?#]/, 1)[0];
    pathname = cut || '';
  }
  const segments = pathname.split('/').filter(Boolean);
  if (segments[0] !== 'api') return '/:unmatched';
  const safe = ['api'];
  for (let i = 1; i < segments.length; i++) {
    const segment = segments[i];
    if (i === 1 && segment === 'v1') {
      safe.push('v1');
    } else if (Object.hasOwn(API_PATH_ALLOWLIST, segment)) {
      safe.push(segment);
    } else {
      safe.push(':id');
    }
  }
  return `/${safe.join('/')}`;
}

function normalizeMethod(method: string): string {
  const upper = method.toUpperCase();
  return Object.hasOwn(SAFE_METHODS, upper) ? upper : 'OTHER';
}

function normalizeRequestId(raw: string | null): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  return UUID_RE.test(trimmed) ? trimmed.toLowerCase() : null;
}

function normalizeErrorCode(raw: string | null, canceled: boolean): string | null {
  if (raw === null) return canceled ? 'ABORTED' : null;
  const upper = raw.toUpperCase();
  return Object.hasOwn(FAILURE_CODES, upper) ? upper : canceled ? 'ABORTED' : 'ERROR';
}

function roundMetric(value: number): number | null {
  return Number.isFinite(value) && value >= 0 ? roundMs(value) : null;
}

function parseServerTimingHeader(header: string | null): {
  recognized: boolean;
  app_ms: number | null;
  db_ms: number | null;
  pool_ms: number | null;
} {
  const values = { recognized: false, app_ms: null as number | null, db_ms: null as number | null, pool_ms: null as number | null };
  if (!header) return values;
  for (const part of header.split(',')) {
    const [rawName, ...params] = part.split(';');
    const name = rawName.trim().toLowerCase();
    if (name !== 'app' && name !== 'db' && name !== 'pool') continue;
    values.recognized = true;
    for (const param of params) {
      const eq = param.indexOf('=');
      if (eq < 0) continue;
      const key = param.slice(0, eq).trim().toLowerCase();
      if (key !== 'dur') continue;
      const rawValue = param.slice(eq + 1).trim().replace(/^"|"$/g, '');
      if (!rawValue) continue;
      const parsed = Number(rawValue);
      const rounded = roundMetric(parsed);
      if (rounded !== null) {
        if (name === 'app') values.app_ms = rounded;
        else if (name === 'db') values.db_ms = rounded;
        else values.pool_ms = rounded;
      }
    }
  }
  return values;
}

function parsePerformanceServerTiming(entry: PerformanceResourceTiming | null): {
  recognized: boolean;
  app_ms: number | null;
  db_ms: number | null;
  pool_ms: number | null;
} {
  const values = { recognized: false, app_ms: null as number | null, db_ms: null as number | null, pool_ms: null as number | null };
  const timing = entry
    ? (entry as PerformanceResourceTiming & { serverTiming?: PerformanceServerTiming[] }).serverTiming
    : undefined;
  if (!Array.isArray(timing)) return values;
  for (const metric of timing) {
    const name = typeof metric?.name === 'string' ? metric.name.trim().toLowerCase() : '';
    if (name !== 'app' && name !== 'db' && name !== 'pool') continue;
    values.recognized = true;
    const rounded = roundMetric(Number(metric.duration));
    if (rounded !== null) {
      if (name === 'app') values.app_ms = rounded;
      else if (name === 'db') values.db_ms = rounded;
      else values.pool_ms = rounded;
    }
  }
  return values;
}

function readServerTiming(header: string | null, entry: PerformanceResourceTiming | null) {
  const fromHeader = parseServerTimingHeader(header);
  if (fromHeader.recognized) {
    return {
      source: 'header' as const,
      app_ms: fromHeader.app_ms,
      db_ms: fromHeader.db_ms,
      pool_ms: fromHeader.pool_ms,
    };
  }
  const fromPerformance = parsePerformanceServerTiming(entry);
  if (fromPerformance.recognized) {
    return {
      source: 'performance' as const,
      app_ms: fromPerformance.app_ms,
      db_ms: fromPerformance.db_ms,
      pool_ms: fromPerformance.pool_ms,
    };
  }
  return {
    source: 'unavailable' as const,
    app_ms: null,
    db_ms: null,
    pool_ms: null,
  };
}

function findResourceEntry(
  url: string | null,
  startedAt: number,
  fetchStartedAt: number,
): PerformanceResourceTiming | null {
  if (!url || typeof performance === 'undefined' || typeof performance.getEntriesByName !== 'function') {
    return null;
  }
  let entries: PerformanceEntry[] = [];
  try {
    entries = performance.getEntriesByName(url, 'resource');
  } catch {
    try {
      entries = performance.getEntriesByName(url);
    } catch {
      return null;
    }
  }
  let best: PerformanceResourceTiming | null = null;
  let bestDelta = Infinity;
  for (const raw of entries) {
    const entry = raw as PerformanceResourceTiming;
    if (entry.startTime < startedAt || (entry.initiatorType && entry.initiatorType !== 'fetch')) continue;
    const delta = Math.abs(entry.startTime - fetchStartedAt);
    if (delta < bestDelta && delta < 1000) {
      best = entry;
      bestDelta = delta;
    }
  }
  return best;
}

function readResourceTiming(entry: PerformanceResourceTiming | null) {
  if (!entry) {
    return { queue_ms: null, ttfb_ms: null, response_ms: null };
  }
  const fetchStart = typeof entry.fetchStart === 'number' && entry.fetchStart > 0 ? entry.fetchStart : null;
  const requestStart = typeof entry.requestStart === 'number' && entry.requestStart > 0 ? entry.requestStart : null;
  const responseStart = typeof entry.responseStart === 'number' && entry.responseStart > 0 ? entry.responseStart : null;
  const responseEnd = typeof entry.responseEnd === 'number' && entry.responseEnd > 0 ? entry.responseEnd : null;
  const queue = requestStart !== null && fetchStart !== null ? roundMs(requestStart - fetchStart) : null;
  const ttfbBase = requestStart ?? fetchStart;
  const ttfb = responseStart !== null && ttfbBase !== null ? roundMs(responseStart - ttfbBase) : null;
  const response = responseStart !== null && responseEnd !== null ? roundMs(responseEnd - responseStart) : null;
  return { queue_ms: queue, ttfb_ms: ttfb, response_ms: response };
}

export interface LatencyRequestCompletion {
  status: number | null;
  ok: boolean;
  requestIdHeader: string | null;
  serverTimingHeader: string | null;
  error: string | null;
  canceled: boolean;
  fetchStartedAt?: number;
}

export interface LatencyRequestTracker {
  complete: (result: LatencyRequestCompletion) => void;
}

export function startLatencyRequest(method: string, path: string): LatencyRequestTracker {
  const startedAt = now();
  const page = currentPage;
  const navSeq = currentNavSeq;
  const route = sanitizeApiRoute(path);
  const safeMethod = normalizeMethod(method);
  let resourceUrl: string | null = null;
  try {
    if (typeof location !== 'undefined' && location.href) {
      resourceUrl = new URL(path, location.href).href;
    }
  } catch {
    resourceUrl = null;
  }
  let completed = false;
  return {
    complete(result) {
      if (completed) return;
      completed = true;
      const finishedAt = now();
      const fetchStartedAt = result.fetchStartedAt ?? startedAt;
      const entry = result.status === null ? null : findResourceEntry(resourceUrl, startedAt, fetchStartedAt);
      const resource = readResourceTiming(entry);
      const server = readServerTiming(result.serverTimingHeader, entry);
      const canceled = result.canceled;
      const error = result.ok && !canceled && result.error === null
        ? null
        : normalizeErrorCode(result.error ?? (canceled ? 'ABORTED' : result.ok ? null : 'HTTP_ERROR'), canceled);
      const record: ApiLatencyRecord = {
        kind: 'api',
        seq: nextSeq++,
        nav_seq: navSeq,
        ts: Date.now(),
        page,
        method: safeMethod,
        route,
        status: typeof result.status === 'number' ? result.status : null,
        ok: result.ok,
        request_id: normalizeRequestId(result.requestIdHeader),
        duration_ms: roundMs(finishedAt - startedAt),
        queue_ms: resource.queue_ms,
        ttfb_ms: resource.ttfb_ms,
        response_ms: resource.response_ms,
        resource_timing: entry ? 'resource' : 'unavailable',
        server_timing_source: server.source,
        server_app_ms: server.app_ms,
        server_db_ms: server.db_ms,
        server_pool_ms: server.pool_ms,
        canceled,
        error,
      };
      appendRecord(record);
      if (navSeq !== null) {
        for (let i = records.length - 1; i >= 0; i--) {
          const nav = records[i];
          if (nav.kind !== 'navigation' || nav.seq !== navSeq) continue;
          nav.request_count += 1;
          if (canceled) nav.canceled_request_count += 1;
          else if (error !== null || !result.ok) nav.failed_request_count += 1;
          break;
        }
      }
    },
  };
}

export function observeNavigation(pathname: string): void {
  if (hasObservedNavigation && lastPathname === pathname) return;
  const initial = !hasObservedNavigation;
  const previous = hasObservedNavigation ? currentNavigation() : null;
  if (previous && previous.status === 'pending') {
    previous.status = 'abandoned';
  }
  const startedAt = initial ? 0 : now();
  const page = classifyLatencyPage(pathname);
  const seq = nextSeq++;
  const record: NavigationLatencyRecord = {
    kind: 'navigation',
    seq,
    nav_seq: seq,
    ts: Date.now(),
    page,
    initial,
    status: 'pending',
    paper_cached: null,
    interactive_ms: null,
    request_count: 0,
    failed_request_count: 0,
    canceled_request_count: 0,
  };
  appendRecord(record);
  currentNavSeq = seq;
  currentNavStartedAt = startedAt;
  currentPage = page;
  lastPathname = pathname;
  hasObservedNavigation = true;
}

export function notePaperSource(cached: boolean): void {
  const nav = currentNavigation();
  if (!nav || nav.status !== 'pending' || nav.paper_cached !== null) return;
  nav.paper_cached = cached;
}

export function markNavigationInteractive(): void {
  const nav = currentNavigation();
  if (!nav || nav.status === 'ready' || nav.status === 'abandoned') return;
  nav.status = 'ready';
  nav.interactive_ms = roundMs(now() - currentNavStartedAt);
}

export function markNavigationFailed(): void {
  const nav = currentNavigation();
  if (!nav || nav.status !== 'pending') return;
  nav.status = 'failed';
}

export function resetLatencyDiagnostics(): void {
  records.length = 0;
  nextSeq = 1;
  currentNavSeq = null;
  currentNavStartedAt = 0;
  currentPage = 'other';
  lastPathname = null;
  hasObservedNavigation = false;
}

export function getLatencySnapshot(): LatencyRecord[] {
  return records.map((record) => ({ ...record }));
}

export function installLatencyDiagnostics(target: Window | undefined = typeof window !== 'undefined' ? window : undefined): void {
  if (!target) return;
  target.simulsysLatency = () => getLatencySnapshot();
}

if (typeof window !== 'undefined') {
  installLatencyDiagnostics(window);
}
