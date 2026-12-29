export interface DeferredOptions {
  /** The fetch AbortSignal associated with the held response, if any. */
  signal?: AbortSignal;
  /** Reject the held promise with AbortError when the signal aborts. Defaults to true. */
  rejectOnAbort?: boolean;
}

export interface Deferred<T> {
  readonly promise: Promise<T>;
  readonly settled: boolean;
  readonly cancelled: boolean;
  resolve(value: T | Promise<T>): void;
  reject(reason?: unknown): void;
  waitForCancellation(): Promise<void>;
}

export interface DeferredResponse extends Deferred<Response> {
  readonly response: Promise<Response>;
  /** Resolves the deferred with a JSON Response. */
  json(body: unknown, init?: ResponseInit): void;
  /** Rejects the deferred like a failed fetch() network request. */
  fail(message?: string): void;
  /** Rejects the deferred with a DOMException AbortError. */
  abort(reason?: string): void;
}

function abortError(reason = 'The operation was aborted.'): unknown {
  return typeof DOMException === 'function'
    ? new DOMException(reason, 'AbortError')
    : Object.assign(new Error(reason), { name: 'AbortError' });
}

function jsonResponse(body: unknown, init: ResponseInit = {}): Response {
  const headers = new Headers(init.headers);
  if (!headers.has('Content-Type')) headers.set('Content-Type', 'application/json');
  return new Response(JSON.stringify(body), { ...init, headers });
}

function deferredValue<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

class DeferredImpl<T> implements Deferred<T> {
  readonly promise: Promise<T>;
  settled = false;
  cancelled = false;
  private readonly value: ReturnType<typeof deferredValue<T>>;
  private readonly cancellation = deferredValue<void>();
  private detachAbort?: () => void;

  constructor(options: DeferredOptions = {}) {
    this.value = deferredValue<T>();
    this.promise = this.value.promise;
    const signal = options.signal;
    if (signal) {
      const onAbort = () => {
        if (this.settled) return;
        this.cancelled = true;
        this.cancellation.resolve();
        if (options.rejectOnAbort !== false) this.abortValue();
        else this.detach();
      };
      if (signal.aborted) onAbort();
      else {
        signal.addEventListener('abort', onAbort, { once: true });
        this.detachAbort = () => signal.removeEventListener('abort', onAbort);
      }
    }
  }

  protected abortValue(): void {
    this.settleReject(abortError());
  }

  resolve(value: T | Promise<T>): void {
    if (this.settled) return;
    this.settled = true;
    this.detach();
    this.value.resolve(value);
  }

  reject(reason: unknown = new Error('Request failed')): void {
    this.settleReject(reason);
  }

  waitForCancellation(): Promise<void> {
    return this.cancellation.promise;
  }

  protected settleReject(reason: unknown): void {
    if (this.settled) return;
    this.settled = true;
    this.detach();
    this.value.reject(reason);
  }

  protected markCancelled(): void {
    this.cancelled = true;
    this.cancellation.resolve();
  }

  private detach(): void {
    this.detachAbort?.();
    this.detachAbort = undefined;
  }
}

class DeferredResponseImpl extends DeferredImpl<Response> implements DeferredResponse {
  get response(): Promise<Response> {
    return this.promise;
  }

  json(body: unknown, init?: ResponseInit): void {
    this.resolve(jsonResponse(body, init));
  }

  fail(message = 'Failed to fetch'): void {
    this.reject(new TypeError(message));
  }

  abort(reason?: string): void {
    this.markCancelled();
    this.reject(abortError(reason));
  }
}

/** Creates a manually controlled promise for mock/UI tests. */
export function deferred<T>(options: DeferredOptions = {}): Deferred<T> {
  return new DeferredImpl<T>(options);
}

/**
 * Creates a held fetch Response. Hold it by returning `response` from a fetch mock,
 * then resolve/json/fail/reject/abort it in whatever order the test needs. Passing the
 * fetch init.signal records client cancellation and rejects with AbortError by default.
 */
export function deferredResponse(options: DeferredOptions = {}): DeferredResponse {
  return new DeferredResponseImpl(options);
}
