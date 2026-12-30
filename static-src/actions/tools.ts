// Tools engine actions (Settings -> Tools). Each mutation enqueues a job and answers 202;
// progress streams over tool_job_changed / tool_job_output, so no long requests or retry hazards.

import {
  apiAction,
  defineAction,
  ActionError,
  classifyFetchError,
  withTimeout,
  retryNetwork,
  REPLAY,
  RETRY_STANDARD,
  IDEMPOTENCY_HEADER,
} from "./index.js";
import type { ActionContext } from "./index.js";
import type {
  CatalogInfo,
  Inventory,
  JobResponse,
  JobsResponse,
  SearchResponse,
} from "../types.js";

import { RATE_LIMITED } from "../tool-rate-limit.js";
import { decodeJobResponse } from "../wire/decoders.gen.js";
import { seg } from "../path-segment.js";
import { epochFetch } from "../server-epoch.js";
import { pressAgainReplays } from "./press-again.js";

/** POST /api/tools fields. Only the name is required; the server fills the rest from the catalog. */
export interface CreateToolRequest {
  name: string;
  source?: string;
}

/** The code an /api/tools answer carries while the tools engine is down; a retry cannot change it. */
export const TOOLS_UNAVAILABLE = "tools_unavailable";

/** The 502s a create answers when its latest-version lookup failed: a retry can clear the first, never the second. */
const TOOL_UPSTREAM_FAILED = "tool_upstream_failed";
const TOOL_UPSTREAM_REFUSED = "tool_upstream_refused";

/** marotte's words for a create's failed version lookup, whose engine text names only the request that failed. */
function upstreamWords(code: string | undefined): string | undefined {
  switch (code) {
    case TOOL_UPSTREAM_FAILED:
      return "the tool's registry failed or sent an answer marotte could not read. Try again later.";
    case TOOL_UPSTREAM_REFUSED:
      return "the tool's registry refused the request, and trying again will not help. Check the tool's source and version.";
    default:
      return undefined;
  }
}

/** The codes a tools write answers having changed nothing: the engine is down (internal/server/tools_api.go), or
 *  toolbelt's httpapi refused before its manifest write committed (a GitHub rate limit, a full or closing job queue,
 *  a failed version lookup). An earlier copy can cause each, so each proves only that this copy ran nothing. */
const RAN_NOTHING = [
  TOOLS_UNAVAILABLE,
  RATE_LIMITED,
  "tool_queue_full",
  "tool_shutting_down",
  TOOL_UPSTREAM_FAILED,
  TOOL_UPSTREAM_REFUSED,
];
const NOTHING_RAN = { noEffect: RAN_NOTHING, preLookup: RAN_NOTHING };

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const loadTools = apiAction<void, Inventory>({
  name: "tools.load",
  effect: "read",
  retryable: (err) => err.code !== TOOLS_UNAVAILABLE && retryNetwork(err),
  retry: RETRY_STANDARD,
  dedupe: true,
  request: () => ({ method: "GET", path: "/api/tools" }),
  error: false,
});

/** The caller reports a failure itself: a GitHub rate limit gets its own notice.
 *  That 503 keeps its body as the error's cause, because the body says whether
 *  the refused request carried a token. A failed version lookup carries marotte's words. */
export const createTool = apiAction<CreateToolRequest, JobResponse>({
  name: "tools.create",
  effect: "write",
  scope: "tools",
  ...pressAgainReplays<CreateToolRequest>(),
  request: (body) => ({ method: "POST", path: "/api/tools", body, ...NOTHING_RAN }),
  decode: (data) => decodeJobResponse(data),
  decodeError: (info) => {
    if (info.status === 503 && info.code === RATE_LIMITED) {
      return {
        kind: "error",
        error: new ActionError(info.message, {
          status: info.status,
          code: info.code,
          cause: info.body,
        }),
      };
    }
    const words = upstreamWords(info.code);
    return words === undefined || info.code === undefined
      ? undefined
      : { kind: "error", error: new ActionError(words, { status: info.status, code: info.code }) };
  },
  error: false,
});

export const installTool = apiAction<{ name: string }, JobResponse>({
  name: "tools.install",
  effect: "write",
  scope: "tools",
  idempotencyKey: true,
  request: ({ name }) => ({
    method: "POST",
    path: `/api/tools/${seg(name)}/install`,
    body: {},
    ...NOTHING_RAN,
  }),
  decode: (data) => decodeJobResponse(data),
  error: "Could not start install",
});

export const updateTools = apiAction<{ names?: string[] } | undefined, JobResponse>({
  name: "tools.update",
  effect: "write",
  scope: "tools",
  idempotencyKey: true,
  request: (body) => ({
    method: "POST",
    path: "/api/tools/update",
    body: body ?? {},
    ...NOTHING_RAN,
  }),
  decode: (data) => decodeJobResponse(data),
  error: "Could not start update",
});

/** The 409 a disable answers when enabled tools need the row: the force-confirm flow's question. */
const TOOL_HAS_DEPENDENTS = "tool_has_dependents";
/** The 409 a remove answers when the row, or a dependent the cascade would take, is essential. */
const TOOL_ESSENTIAL = "tool_essential";

/** PATCH result: the 409 tool_has_dependents envelope resolves as a success payload for the
 *  force-confirm flow. */
interface PatchToolResult {
  code?: string;
  dependents?: string[];
}

/** PATCH fields. `disabled` false→true uninstalls (may 409 with dependents unless force),
 *  true→false installs; a version change reinstalls. */
export const patchTool = apiAction<
  {
    name: string;
    version?: string;
    pin?: boolean;
    disabled?: boolean;
    /** The tools that need this one and that the reader said yes to. */
    force?: readonly string[];
    description?: string;
    install?: string;
    uninstall?: string;
  },
  PatchToolResult
>({
  name: "tools.patch",
  effect: "write",
  scope: "tools",
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  // Sets fields to values, so a second apply finds the row already holding them.
  request: ({ name, ...body }) => ({
    method: "PATCH",
    path: `/api/tools/${seg(name)}`,
    body,
    replay: REPLAY,
    ...NOTHING_RAN,
  }),
  decode: (data) => data ?? {},
  decodeError: (info) =>
    info.status === 409 && info.code === TOOL_HAS_DEPENDENTS
      ? { kind: "success", value: info.body ?? {} }
      : undefined,
  error: "Could not update tool",
});

/** DELETE result: the 409 tool_has_dependents and tool_essential envelopes resolve as a success
 *  payload for the cascade confirm and the essential notice. `tool` is the row refused, and
 *  `dependent` the essential tool a cascade would have taken with it. */
interface DeleteToolResult {
  code?: string;
  dependents?: string[];
  tool?: string;
  dependent?: string;
}

const DELETE_TIMEOUT_MS = 30_000;

export const deleteTool = apiAction<{ name: string; force?: readonly string[] }, DeleteToolResult>({
  name: "tools.delete",
  effect: "write",
  scope: "tools",
  idempotencyKey: true,
  request: ({ name, force }) => {
    const query =
      force === undefined ? "" : `?${new URLSearchParams({ force: force.join(",") }).toString()}`;
    return {
      method: "DELETE",
      path: `/api/tools/${seg(name)}${query}`,
      ...NOTHING_RAN,
    };
  },
  // Callers never see undefined on an empty-body 2xx.
  decode: (data) => data ?? {},
  decodeError: (info) =>
    info.status === 409 && (info.code === TOOL_HAS_DEPENDENTS || info.code === TOOL_ESSENTIAL)
      ? { kind: "success", value: info.body ?? {} }
      : undefined,
  error: "Could not remove tool",
});

const TOOL_EXISTS = "tool_exists";
const TOOL_DISABLED = "tool_disabled";

interface EnsureAnswer {
  status: number;
  ok: boolean;
  body: unknown;
}

function envelopeField(body: unknown, key: "code" | "error"): string | undefined {
  if (typeof body !== "object" || body === null) {
    return undefined;
  }
  const v: unknown = (body as Record<string, unknown>)[key];
  return typeof v === "string" && v !== "" ? v : undefined;
}

// Install-by-name for a feature banner: create from the catalog, else (re)install. error: false:
// banners render their own progress and errors.
async function runEnsure(
  args: { name: string },
  signal: AbortSignal,
  ctx?: ActionContext,
): Promise<JobResponse> {
  // Before the create POST, so a name the fallback paths would refuse sends nothing.
  const toolSeg = seg(args.name);
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  if (ctx?.idempotencyKey !== undefined) {
    headers[IDEMPOTENCY_HEADER] = ctx.idempotencyKey;
  }
  const send = async (method: string, path: string, body: unknown): Promise<EnsureAnswer> => {
    let res: Response;
    try {
      res = await epochFetch(path, {
        method,
        headers,
        body: JSON.stringify(body),
        signal: withTimeout(signal, DELETE_TIMEOUT_MS),
      });
    } catch (e) {
      throw classifyFetchError(e, signal);
    }
    let parsed: unknown;
    try {
      parsed = await res.json();
    } catch {
      parsed = undefined;
    }
    return { status: res.status, ok: res.ok, body: parsed };
  };
  // An already-manifested name -> plain install; a disabled template -> enable (PATCH).
  let answer = await send("POST", "/api/tools", { name: args.name });
  if (envelopeField(answer.body, "code") === TOOL_EXISTS) {
    answer = await send("POST", `/api/tools/${toolSeg}/install`, {});
  }
  if (envelopeField(answer.body, "code") === TOOL_DISABLED) {
    answer = await send("PATCH", `/api/tools/${toolSeg}`, { disabled: false });
  }
  if (!answer.ok) {
    const code = envelopeField(answer.body, "code");
    const message =
      upstreamWords(code) ?? envelopeField(answer.body, "error") ?? `HTTP ${String(answer.status)}`;
    throw new ActionError(message, {
      status: answer.status,
      ...(code !== undefined && { code }),
      // The rate limit's body says whether the refused request carried a token, as createTool's does.
      ...(code === RATE_LIMITED && { cause: answer.body }),
    });
  }
  return decodeJobResponse(answer.body);
}

export const ensureTool = defineAction<{ name: string }, JobResponse>({
  name: "tools.ensure",
  effect: "write",
  scope: "tools",
  idempotencyKey: true,
  run: runEnsure,
  error: false,
});

/** Whether the engine read the host's package index: three-valued because "no Debian hit" and
 *  "the index could not be consulted" are opposite answers `apt_available` merges. */
type AptState = "unavailable" | "indexing" | "available";

function isAptState(v: unknown): v is AptState {
  return v === "unavailable" || v === "indexing" || v === "available";
}

/** The search reply with its optional fields narrowed. Absent means UNSTATED. */
export interface ToolSearchResponse extends SearchResponse {
  apt_state?: AptState;
  /** How many rows the query matched over the blocks the reply holds, so it is
   *  a denominator for `results.length` whenever it is stated. */
  matched?: number;
}

/** Reads the optional fields off the raw body and VALIDATES them: the wire type's bare-string
 *  `apt_state` would let an invented value reach the renderer's exhaustive switch with no arm. */
function decodeSearch(data: unknown): ToolSearchResponse {
  const o = data as Record<string, unknown>;
  const out: ToolSearchResponse = { ...(data as Omit<SearchResponse, "apt_state">) };
  // Dropped first, or a REFUSED value would survive the spread.
  delete out.apt_state;
  delete out.apt_reason;
  delete out.matched;
  const state = o["apt_state"];
  if (isAptState(state)) {
    out.apt_state = state;
  }
  const reason = o["apt_reason"];
  if (typeof reason === "string" && reason !== "") {
    out.apt_reason = reason;
  }
  const matched = o["matched"];
  if (typeof matched === "number" && Number.isInteger(matched) && matched >= 0) {
    out.matched = matched;
  }
  return out;
}

export const searchTools = apiAction<{ q: string }, ToolSearchResponse>({
  name: "tools.search",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  dedupe: true,
  request: ({ q }) => ({
    method: "GET",
    path: `/api/tools/search?q=${encodeURIComponent(q)}`,
  }),
  decode: decodeSearch,
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const getToolsJobs = apiAction<void, JobsResponse>({
  name: "tools.jobs",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  dedupe: true,
  request: () => ({ method: "GET", path: "/api/tools/jobs" }),
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const getCatalogInfo = apiAction<void, CatalogInfo>({
  name: "tools.catalog_info",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  dedupe: true,
  request: () => ({ method: "GET", path: "/api/tools/catalog" }),
  error: false,
});

/** Enqueue a catalog refresh (fetch, verify, swap); progress streams over the job SSE. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
export const refreshCatalog = apiAction<void, JobResponse>({
  name: "tools.refresh_catalog",
  effect: "write",
  scope: "tools",
  request: () => ({ method: "POST", path: "/api/tools/catalog/refresh", ...NOTHING_RAN }),
  error: "Could not refresh the tool catalog",
});

export const cancelToolJob = apiAction<{ id: string }>({
  name: "tools.cancel_job",
  effect: "write",
  scope: "tools",
  idempotencyKey: true,
  request: ({ id }) => ({
    method: "POST",
    path: `/api/tools/jobs/${seg(id)}/cancel`,
    body: {},
    ...NOTHING_RAN,
  }),
  error: "Could not cancel job",
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const runDiagnostics = apiAction<void, { report?: string; error?: string }>({
  name: "tools.run_diagnostics",
  effect: "read",
  dedupe: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: () => ({ method: "POST", path: "/api/diagnostics", body: {} }),
  error: false,
});

// Which well-known binaries exist on PATH, for the inline "Setting up <feature>..." banners.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type
export const getToolsStatus = apiAction<void, Record<string, boolean>>({
  name: "tools.status",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  dedupe: true,
  request: () => ({ method: "GET", path: "/api/tools/status" }),
  error: false,
});
