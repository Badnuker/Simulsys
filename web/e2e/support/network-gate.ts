import type { Page, Request, Route } from '@playwright/test';

export type NetworkGateMatcher = string | RegExp | ((url: URL) => boolean);

export interface GateResponse {
  status?: number;
  headers?: Record<string, string>;
  contentType?: string;
  body?: string | Buffer;
  json?: unknown;
}

export interface HeldRequest {
  readonly index: number;
  readonly url: string;
  readonly method: string;
  readonly request: Request;
  readonly cancelled: boolean;
  readonly settled: boolean;
  readonly error: unknown;
  waitForCancellation(): Promise<void>;
  release(): Promise<void>;
  fulfill(response: GateResponse): Promise<void>;
  abort(errorCode?: string): Promise<void>;
}

export interface NetworkGate {
  readonly requests: readonly HeldRequest[];
  readonly pending: readonly HeldRequest[];
  waitForRequest(index?: number): Promise<HeldRequest>;
  release(index?: number): Promise<void>;
  fulfill(index: number, response: GateResponse): Promise<void>;
  abort(index?: number, errorCode?: string): Promise<void>;
  releaseAll(): Promise<void>;
  abortAll(errorCode?: string): Promise<void>;
  waitForCancellation(index?: number): Promise<void>;
  dispose(): Promise<void>;
}

type Decision =
  | { type: 'continue' }
  | { type: 'fulfill'; response: GateResponse }
  | { type: 'abort'; errorCode?: string };

function fulfillOptions(response: GateResponse) {
  const headers: Record<string, string> = { ...response.headers };
  let body = response.body;
  if (response.json !== undefined) {
    body = JSON.stringify(response.json);
    if (!Object.keys(headers).some((key) => key.toLowerCase() === 'content-type')) {
      headers['Content-Type'] = 'application/json';
    }
  }
  if (response.contentType && !Object.keys(headers).some((key) => key.toLowerCase() === 'content-type')) {
    headers['Content-Type'] = response.contentType;
  }
  return { status: response.status ?? 200, headers, body };
}

class HeldRequestImpl implements HeldRequest {
  settled = false;
  cancelled = false;
  error: unknown;
  private action: Decision | null = null;
  private gateAbort = false;
  private readonly decision = Promise.withResolvers<Decision>();
  readonly handled = Promise.withResolvers<void>();
  private readonly cancellation = Promise.withResolvers<void>();

  readonly index: number;
  readonly route: Route;
  readonly request: Request;

  constructor(index: number, route: Route, request: Request) {
    this.index = index;
    this.route = route;
    this.request = request;
  }

  get url(): string { return this.request.url(); }
  get method(): string { return this.request.method(); }

  waitForCancellation(): Promise<void> {
    return this.cancellation.promise;
  }

  release(): Promise<void> {
    return this.settle({ type: 'continue' });
  }

  fulfill(response: GateResponse): Promise<void> {
    return this.settle({ type: 'fulfill', response });
  }

  abort(errorCode = 'failed'): Promise<void> {
    this.gateAbort = true;
    return this.settle({ type: 'abort', errorCode });
  }

  markCancelled(): void {
    if (this.cancelled) return;
    this.cancelled = true;
    this.cancellation.resolve();
    if (!this.settled) this.settle({ type: 'continue' });
  }

  ignoreFailed(): boolean {
    return this.gateAbort || this.action?.type === 'abort';
  }

  async run(): Promise<void> {
    const decision = await this.decision.promise;
    try {
      if (this.cancelled) return;
      if (decision.type === 'continue') await this.route.continue();
      else if (decision.type === 'fulfill') await this.route.fulfill(fulfillOptions(decision.response));
      else await this.route.abort(decision.errorCode);
    } catch (err) {
      if (this.cancelled || this.request.failure()) this.markCancelled();
      else this.error = err;
    } finally {
      this.handled.resolve();
    }
  }

  private settle(decision: Decision): Promise<void> {
    if (!this.settled) {
      this.settled = true;
      this.action = decision;
      this.decision.resolve(decision);
    }
    return this.handled.promise;
  }
}

class NetworkGateImpl implements NetworkGate {
  readonly requests: HeldRequestImpl[] = [];
  private readonly waiters = new Map<number, Array<(held: HeldRequest) => void>>();
  readonly onRequestFailed = (request: Request) => {
    let held = this.requests.find((entry) => entry.request === request);
    if (!held) {
      const candidates = this.requests.filter((entry) =>
        !entry.settled && entry.url === request.url() && entry.method === request.method());
      if (candidates.length === 1) held = candidates[0];
    }
    if (held && !held.ignoreFailed()) held.markCancelled();
  };
  readonly handler: (route: Route) => Promise<void>;
  private readonly page: Page;
  private readonly matcher: NetworkGateMatcher;

  constructor(page: Page, matcher: NetworkGateMatcher) {
    this.page = page;
    this.matcher = matcher;
    this.handler = (route) => this.handle(route);
  }

  get pending(): readonly HeldRequest[] {
    return this.requests.filter((entry) => !entry.settled);
  }

  async waitForRequest(index = 0): Promise<HeldRequest> {
    const existing = this.requests[index];
    if (existing) return existing;
    const arrival = Promise.withResolvers<HeldRequest>();
    const list = this.waiters.get(index) ?? [];
    list.push(arrival.resolve);
    this.waiters.set(index, list);
    return arrival.promise;
  }

  async release(index?: number): Promise<void> {
    const held = await this.target(index);
    await held.release();
    if (held.error) throw held.error;
  }

  async fulfill(index: number, response: GateResponse): Promise<void> {
    const held = await this.waitForRequest(index);
    await held.fulfill(response);
    if (held.error) throw held.error;
  }

  async abort(index?: number, errorCode?: string): Promise<void> {
    const held = await this.target(index);
    await held.abort(errorCode);
    if (held.error) throw held.error;
  }

  async releaseAll(): Promise<void> {
    const open = this.requests.filter((entry) => !entry.settled);
    await Promise.allSettled(open.map((entry) => entry.release()));
    await Promise.allSettled(this.requests.map((entry) => entry.handled.promise));
  }

  async abortAll(errorCode = 'failed'): Promise<void> {
    const open = this.requests.filter((entry) => !entry.settled);
    await Promise.allSettled(open.map((entry) => entry.abort(errorCode)));
    await Promise.allSettled(this.requests.map((entry) => entry.handled.promise));
  }

  async waitForCancellation(index = 0): Promise<void> {
    const held = await this.waitForRequest(index);
    await held.waitForCancellation();
  }

  async dispose(): Promise<void> {
    await this.page.unroute(this.matcher, this.handler).catch(() => undefined);
    this.page.off('requestfailed', this.onRequestFailed);
    const open = this.requests.filter((entry) => !entry.settled);
    await Promise.allSettled(open.map((entry) => entry.abort('failed')));
    await Promise.allSettled(this.requests.map((entry) => entry.handled.promise));
  }

  register(route: Route): HeldRequestImpl {
    const held = new HeldRequestImpl(this.requests.length, route, route.request());
    this.requests.push(held);
    for (const resolve of this.waiters.get(held.index) ?? []) resolve(held);
    this.waiters.delete(held.index);
    return held;
  }

  private async target(index?: number): Promise<HeldRequestImpl> {
    if (index !== undefined) return await this.waitForRequest(index) as HeldRequestImpl;
    const next = this.requests.find((entry) => !entry.settled);
    if (next) return next;
    return await this.waitForRequest(this.requests.length) as HeldRequestImpl;
  }

  private async handle(route: Route): Promise<void> {
    const held = this.register(route);
    await held.run();
  }
}

/**
 * Holds matching browser requests until the test explicitly releases, fulfills, or
 * aborts them. Requests are indexed by arrival order so tests can complete responses
 * out of order, and client-aborted requests are recorded for cancellation assertions.
 */
export async function createNetworkGate(
  page: Page,
  matcher: NetworkGateMatcher,
  options: { times?: number } = {},
): Promise<NetworkGate> {
  const gate = new NetworkGateImpl(page, matcher);
  page.on('requestfailed', gate.onRequestFailed);
  await page.route(matcher, gate.handler, options.times ? { times: options.times } : undefined);
  return gate;
}
