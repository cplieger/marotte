// Every REST-style call goes through here: each helper collapses failure to
// `null` and logs it once. The POST /api/command
// envelope is transport.ts's — a different contract, deliberately not shared.

import {
  createFetch,
  type ApiErr,
  type ApiResult as FetchResult,
  type RequestOptions,
} from "@cplieger/reactive/fetch";

import { flushFrames } from "./frame-dispatch.js";
import { sentWrite } from "./pending-writes.js";
import { readSignal, readsStopped } from "./read-gate.js";
import { epochFetch } from "./server-epoch.js";

export type { Decoder } from "./wire/validators.gen.js";
import type { Decoder } from "./wire/validators.gen.js";

// No baseUrl or prepareHeaders: paths are same-origin and the server checks Origin instead
// of a CSRF token (internal/server/security.go). An ISOLATED instance, so nothing else can
// mutate the module-global default.
const fx = createFetch({ credentials: "same-origin", fetchFn: epochFetch });

/** Every read's answer resolves after the frames that arrived before it applied, so its caller
 *  writes the stores in arrival order. */
async function answered<T>(p: Promise<T>): Promise<T> {
  const r = await p;
  flushFrames();
  return r;
}

/** Every read's answer once reads stop (read-gate.ts), unsent: `cancelled`, which logApiError
 *  leaves silent. A read in flight then is aborted to the same answer. */
const STOPPED: ApiErr = {
  ok: false,
  status: 0,
  error: "reads stopped: the page must reload",
  code: "cancelled",
};

function getRaw<T>(path: string, opts: RequestOptions<T>): Promise<FetchResult<T>> {
  return readsStopped()
    ? Promise.resolve(STOPPED)
    : fx.apiGetRaw<T>(path, { ...opts, signal: readSignal(opts.signal) });
}

/** Build fetch RequestOptions, attaching `signal` only when defined —
 *  exactOptionalPropertyTypes forbids an explicit `signal: undefined`. */
function reqOpts<T>(base: RequestOptions<T>, signal: AbortSignal | undefined): RequestOptions<T> {
  return signal ? { ...base, signal } : base;
}

/** A deliberate caller abort is expected and stays silent; every other failure gets one line. */
function logApiError(r: ApiErr, method: string, path: string): void {
  if (r.status === 0) {
    if (r.code === "cancelled") {
      return;
    }
    console.warn("api: fetch failed", method, path, r.error);
    return;
  }
  if (r.code === "decode") {
    console.error("api: decode failed:", method, path, r.error);
    return;
  }
  console.warn("api: non-ok", method, path, r.status, r.error);
}

/** Collapse an envelope to `data | null`, logging failures centrally. An empty
 *  body (`undefined`) becomes null; a JSON `null` / `0` / `false` / `""` is real
 *  data and passes through. */
function collapse<T>(r: FetchResult<T>, method: string, path: string): T | null {
  if (r.ok) {
    return r.data ?? null;
  }
  logApiError(r, method, path);
  return null;
}

/** GET `path` and return parsed JSON, or null on failure. */
export async function apiGet<T>(path: string, signal?: AbortSignal): Promise<T | null> {
  return collapse(await answered(getRaw<T>(path, reqOpts({}, signal))), "GET", path);
}

/** POST `body` as JSON to `path`, return parsed JSON response or null. */
export async function apiPost<T>(
  path: string,
  body?: unknown,
  signal?: AbortSignal,
): Promise<T | null> {
  return collapse(
    await answered(sentWrite(fx.apiPostRaw<T>(path, body, reqOpts({}, signal)))),
    "POST",
    path,
  );
}

/** A failure a caller has to distinguish rather than collapse. `error` is the
 *  server's own "error" field, or "" when the body carried none. */
interface ApiResult<T> {
  ok: boolean;
  status: number;
  data: T | null;
  error: string;
  /** Parsed body of a FAILED response whose detail sits outside the "error"
   *  key (/healthz's 503 `reasons`). Undefined on success and on a non-JSON
   *  body. Server-controlled, at `error`'s trust level. */
  body?: unknown;
  /** A failure's machine code: the server's "code" field, or the transport's own
   *  (`network`, `timeout`, `cancelled`, …) at status 0. Read it with the status. */
  code?: string;
}

/**
 * The ONE mapping onto `ApiResult`, shared by the two OrError helpers. `data` is dropped
 * on failure: a body the transport rejected is not for reading.
 */
function toApiResult<T>(r: FetchResult<T>): ApiResult<T> {
  if (r.ok) {
    return { ok: true, status: r.status, data: r.data ?? null, error: "" };
  }
  const out: ApiResult<T> = {
    ok: false,
    status: r.status,
    data: null,
    error: r.error,
    body: r.body,
  };
  if (r.code !== undefined) {
    out.code = r.code;
  }
  return out;
}

/**
 * GET `path` and validate it with `decoder`; null on non-2xx, network error or decoder
 * failure. `timeoutMs` overrides the 30s default: a signal cannot extend it (shorter wins).
 */
export async function apiGetTyped<T>(
  path: string,
  decoder: Decoder<T>,
  signal?: AbortSignal,
  timeoutMs?: number,
): Promise<T | null> {
  const base: RequestOptions<T> = timeoutMs === undefined ? { decoder } : { decoder, timeoutMs };
  return collapse(await answered(getRaw<T>(path, reqOpts(base, signal))), "GET", path);
}

/**
 * `apiGetTyped`'s OrError twin, for a caller that must tell an ANSWER (a 404) from no
 * answer (5xx, network, abort). A rejected decoder lands on the failure side with the real
 * 2xx status. Logs nothing: an expected status is not a fault.
 */
export async function apiGetTypedOrError<T>(
  path: string,
  decoder: Decoder<T>,
  signal?: AbortSignal,
): Promise<ApiResult<T>> {
  return toApiResult(await answered(getRaw<T>(path, reqOpts({ decoder }, signal))));
}

/** A conditional GET's answer. `status` is 0 on a transport failure or an abort,
 *  304 when the validator matched (no body), and the real status otherwise;
 *  `etag` is the response's validator, "" when it carried none. */
export interface ConditionalGet<T> {
  status: number;
  data: T | null;
  etag: string;
}

/**
 * GET `path` with `If-None-Match: etag` (omitted when ""), decoding a 2xx body. A 304 and
 * a 404 are not logged; every other failure is, like `apiGetTyped`'s.
 */
export async function apiGetConditional<T>(
  path: string,
  etag: string,
  decoder: Decoder<T>,
  signal?: AbortSignal,
): Promise<ConditionalGet<T>> {
  const base: RequestOptions<T> =
    etag === "" ? { decoder } : { decoder, headers: { "If-None-Match": etag } };
  const r = await answered(getRaw<T>(path, reqOpts(base, signal)));
  const tag = r.headers?.get("ETag") ?? "";
  if (r.ok) {
    return { status: r.status, data: r.data ?? null, etag: tag };
  }
  if (r.status !== 304 && r.status !== 404) {
    logApiError(r, "GET", path);
  }
  return { status: r.status, data: null, etag: tag };
}

/** POST `body` as JSON with `keepalive`, so it still reaches the server after the page closes. Settles once the
 *  answer is read; nothing reads its value, and a failure is logged. */
export async function apiPostKeepalive(
  path: string,
  body: unknown,
  headers?: Record<string, string>,
): Promise<void> {
  const opts: RequestOptions =
    headers === undefined ? { keepalive: true } : { keepalive: true, headers };
  collapse(await fx.apiPostRaw(path, body, opts), "POST", path);
}

/** POST variant of apiGetTyped: validates the 2xx response body via the
 *  provided decoder, returning null on non-2xx / network / decode failure. */
export async function apiPostTyped<T>(
  path: string,
  body: unknown,
  decoder: Decoder<T>,
  signal?: AbortSignal,
): Promise<T | null> {
  return collapse(
    await answered(sentWrite(fx.apiPostRaw<T>(path, body, reqOpts({ decoder }, signal)))),
    "POST",
    path,
  );
}

/** POST twin of `apiGetTypedOrError`, for a caller that shows the server's refusal sentence itself. Unlogged.
 *  `timeoutMs` overrides the 30s default, as `apiGetTyped`'s does. */
export async function apiPostTypedOrError<T>(
  path: string,
  body: unknown,
  decoder: Decoder<T>,
  signal?: AbortSignal,
  timeoutMs?: number,
): Promise<ApiResult<T>> {
  const base: RequestOptions<T> = timeoutMs === undefined ? { decoder } : { decoder, timeoutMs };
  return toApiResult(
    await answered(sentWrite(fx.apiPostRaw<T>(path, body, reqOpts(base, signal)))),
  );
}

/** A write whose answer carries no body the caller reads, for a caller that tells refusals apart by status and code. Unlogged. */
export async function apiWriteOrError(
  method: "POST" | "PUT" | "DELETE",
  path: string,
  body?: unknown,
  signal?: AbortSignal,
): Promise<ApiResult<unknown>> {
  const opts = reqOpts<unknown>({}, signal);
  const r =
    method === "DELETE"
      ? fx.apiDeleteRaw<unknown>(path, opts)
      : method === "PUT"
        ? fx.apiPutRaw<unknown>(path, body, opts)
        : fx.apiPostRaw<unknown>(path, body, opts);
  return toApiResult(await answered(sentWrite(r)));
}

/** GET variant for a caller to whom a non-2xx body is itself meaningful —
 *  /healthz's 503 `reasons` is the canonical consumer. */
export async function apiGetOrError<T>(path: string, signal?: AbortSignal): Promise<ApiResult<T>> {
  // Unlogged: that consumer polls health, where a 503 is an expected state.
  return toApiResult(await answered(getRaw<T>(path, reqOpts({}, signal))));
}

/** A binary read, by GET or by a POST carrying `body`: the 2xx body whole as a `Blob`, or fetch's
 *  failure envelope; `cancelled` once reads stop, as for a GET. Unlogged: the caller reports the failure. */
export async function apiBlobOrError(
  method: "GET" | "POST",
  path: string,
  body: unknown,
  signal: AbortSignal,
  timeoutMs: number,
): Promise<FetchResult<Blob>> {
  if (readsStopped()) {
    return answered(Promise.resolve(STOPPED));
  }
  return answered(
    fx.requestRaw(method, path, { as: "blob", body, signal: readSignal(signal), timeoutMs }),
  );
}

/** A raw-body POST whose JSON answer the caller reads, under `timeoutMs`; a read, so no pending write,
 *  and `cancelled` once reads stop, as for a GET. Unlogged: the caller reports the failure. */
export async function apiPostRawOrError(
  path: string,
  rawBody: string | ArrayBuffer,
  contentType: string,
  signal: AbortSignal,
  timeoutMs: number,
): Promise<FetchResult<unknown>> {
  if (readsStopped()) {
    return answered(Promise.resolve(STOPPED));
  }
  return answered(
    fx.requestRaw<unknown>("POST", path, {
      rawBody,
      headers: { "Content-Type": contentType },
      signal: readSignal(signal),
      timeoutMs,
    }),
  );
}

/** One AbortController slot: `start()` aborts the previous in-flight request
 *  and returns a fresh signal. */
export class CancellableSlot {
  private ctrl: AbortController | null = null;
  /** Abort any in-flight request and return a fresh signal. */
  start(): AbortSignal {
    this.ctrl?.abort();
    this.ctrl = new AbortController();
    return this.ctrl.signal;
  }
  /** Abort without starting a new request. */
  abort(): void {
    this.ctrl?.abort();
    this.ctrl = null;
  }
}
