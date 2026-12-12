import {
  ActionError,
  apiAction,
  ENGINE_DOWN,
  retryNetwork,
  REPLAY,
  RETRY_STANDARD,
} from "./index.js";
import type { ActionErrorLike, ApiErrorInfo, ApiErrorDecision } from "./index.js";

import {
  mcpState,
  type Server,
  updateConfiguredEntry,
  removeConfiguredEntry,
  insertConfiguredEntry,
} from "../mcp-state.js";
import { decodeRegistrySearchFailure, decodeRegistrySearchResult } from "../wire/decoders.gen.js";
import type {
  IdentityProvider,
  RegistrySearchFailure,
  RegistrySearchResult,
} from "../wire/types.gen.js";
import { seg } from "../path-segment.js";
import { pressAgainReplays } from "./press-again.js";

/** Base path for MCP API endpoints. */
export const MCP_API = "/api/mcp";

/** One validation failure attributed to its wire field (`internal/mcp.fieldError`). The server
 *  accumulates across checks, so one response carries every bad field. */
export interface ValidationField {
  field: string;
  message: string;
}

/** Narrow a `fields` array off a 400 body. Server-controlled input, so every
 *  entry is shape-checked rather than cast. */
function readValidationFields(body: unknown): ValidationField[] {
  if (typeof body !== "object" || body === null || !("fields" in body)) {
    return [];
  }
  const raw: unknown = body.fields;
  if (!Array.isArray(raw)) {
    return [];
  }
  const out: ValidationField[] = [];
  for (const entry of raw) {
    if (typeof entry !== "object" || entry === null) {
      continue;
    }
    const e = entry as { field?: unknown; message?: unknown };
    if (typeof e.field === "string" && typeof e.message === "string") {
      out.push({ field: e.field, message: e.message });
    }
  }
  return out;
}

/** Recovers a 400's per-field breakdown onto the error's `cause`, so the form can mark inputs;
 *  the dispatch still fails. */
function decodeValidationError<T>(info: ApiErrorInfo): ApiErrorDecision<T> | undefined {
  if (info.status !== 400) {
    return undefined;
  }
  const fields = readValidationFields(info.body);
  if (fields.length === 0) {
    return undefined;
  }
  return {
    kind: "error",
    error: new ActionError(info.message, { status: info.status, cause: fields }),
  };
}

/** Reads the field breakdown back off a failed dispatch's error. Empty for
 *  every other failure. */
export function validationFieldsOf(err: { cause?: unknown } | undefined): ValidationField[] {
  const raw = err?.cause;
  if (!Array.isArray(raw)) {
    return [];
  }
  return raw.filter((f): f is ValidationField => {
    if (typeof f !== "object" || f === null) {
      return false;
    }
    const c = f as { field?: unknown; message?: unknown };
    return typeof c.field === "string" && typeof c.message === "string";
  });
}

interface ToggleArgs {
  id: string;
  enabled: boolean;
}

/** reactive keeps a write's optimistic change when it may have run, so the list is read again for the truth. */
function rereadIfMayHaveRun(err: ActionErrorLike): void {
  if (err.mayHaveRun === true) {
    mcpState.refetchServers();
  }
}

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const toggleServer = apiAction<ToggleArgs, void, Server>({
  name: "mcp.toggle_server",
  effect: "write",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  idempotencyKey: true,
  scope: (args) => "mcp:" + args.id,
  request: ({ id, enabled }) => ({
    method: "PATCH",
    path: `${MCP_API}/${seg(id)}`,
    body: { enabled },
    replay: REPLAY,
  }),
  optimistic: ({ id, enabled }) => {
    return updateConfiguredEntry(id, { enabled });
  },
  rollback: (_args, op) => {
    if (op !== undefined) {
      updateConfiguredEntry(op.id, { enabled: op.enabled });
    }
  },
  onError: rereadIfMayHaveRun,
  error: "Could not toggle integration",
});

interface DeleteArgs {
  id: string;
}

// No auto-retry: a timed-out DELETE may have succeeded; a retry would 404 and roll back wrongly.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const deleteServer = apiAction<DeleteArgs, void, [Server, number]>({
  name: "mcp.delete_server",
  effect: "write",
  dedupe: (args) => `mcp.delete:${args.id}`,
  scope: (args) => "mcp:" + args.id,
  request: ({ id }) => ({
    method: "DELETE",
    path: `${MCP_API}/${seg(id)}`,
  }),
  optimistic: ({ id }) => {
    return removeConfiguredEntry(id);
  },
  rollback: (_args, op) => {
    if (op !== undefined) {
      const [entry, atIndex] = op;
      insertConfiguredEntry(entry, atIndex);
    }
  },
  onError: rereadIfMayHaveRun,
  error: "Could not remove integration",
});

export const openEdit = apiAction<string, Server>({
  name: "mcp.open_edit",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  dedupe: (id) => id,
  request: (id) => ({
    method: "GET",
    path: `${MCP_API}/${seg(id)}`,
  }),
  error: "Could not load integration details",
});

interface SaveArgs {
  /** Empty string for create, non-empty for update. */
  id: string;
  body: Partial<Server>;
}

export const saveServer = apiAction<SaveArgs, Server>({
  name: "mcp.save_server",
  effect: "write",
  // A typed env or header value is a plaintext secret until the server masks it.
  sensitive: true,
  ...pressAgainReplays<SaveArgs>(),
  scope: (args) => "mcp:" + args.id,
  // An update replaces the server's config; the form's next press resends a create that may have run.
  request: ({ id, body }) =>
    id === ""
      ? { method: "POST", path: MCP_API, body }
      : { method: "PUT", path: `${MCP_API}/${seg(id)}`, body, replay: REPLAY },
  decodeError: decodeValidationError,
  error: false,
});

// The server owns the translation from the publisher's shape (internal/mcp/paste.go); this posts
// the parsed JSON unchanged.

/** No "updated": an entry naming a configured server either matches its spec or fails the paste. */
interface ImportResult {
  outcome: "created" | "unchanged";
}

/** What the import says about one pasted key (`internal/mcp.importNote`), in the paste's key order. */
export interface ImportNote {
  /** The server the key sits on, absent at the top level. */
  server?: string;
  /** The key's path ("oauth.scopes"), or the pasted name a renaming is about. */
  key: string;
  text: string;
}

/** Per-entry outcomes plus a note on each pasted key marotte did not take as written. */
export interface ImportServersResult {
  results: ImportResult[];
  notes: ImportNote[];
}

/** Narrow the import's 200 body; server-controlled, so each entry is shape-checked. Exported for its test. */
export function decodeImportResult(body: unknown): ImportServersResult {
  const o = typeof body === "object" && body !== null ? (body as Record<string, unknown>) : {};
  const results: ImportResult[] = [];
  for (const r of Array.isArray(o["results"]) ? (o["results"] as unknown[]) : []) {
    const outcome =
      typeof r === "object" && r !== null ? (r as { outcome?: unknown }).outcome : undefined;
    if (outcome === "created" || outcome === "unchanged") {
      results.push({ outcome });
    }
  }
  const notes: ImportNote[] = [];
  for (const n of Array.isArray(o["notes"]) ? (o["notes"] as unknown[]) : []) {
    if (typeof n !== "object" || n === null) {
      continue;
    }
    const { server, key, text } = n as { server?: unknown; key?: unknown; text?: unknown };
    if (typeof key !== "string" || typeof text !== "string") {
      continue;
    }
    notes.push(typeof server === "string" && server !== "" ? { server, key, text } : { key, text });
  }
  return { results, notes };
}

export const importServers = apiAction<Record<string, unknown>, ImportServersResult>({
  name: "mcp.import_servers",
  effect: "write",
  // A pasted block can carry env and header secrets.
  sensitive: true,
  ...pressAgainReplays<Record<string, unknown>>(),
  request: (block) => ({
    method: "POST",
    path: `${MCP_API}/import`,
    body: block,
  }),
  decode: decodeImportResult,
  decodeError: decodeValidationError,
  success: (_args, res) => summariseImport(res),
  // Rendered inline beside the textarea, not as a toast.
  error: false,
});

/** One sentence naming what landed; the notes themselves are listed under the paste box. Exported for its test. */
export function summariseImport(res: ImportServersResult | null): string {
  const results = res?.results ?? [];
  const created = results.filter((r) => r.outcome === "created").length;
  const unchanged = results.length - created;
  const parts: string[] = [];
  if (created > 0) {
    parts.push(`Connected ${created} integration${created === 1 ? "" : "s"}`);
  }
  if (unchanged > 0) {
    parts.push(`${unchanged} already configured`);
  }
  if (parts.length === 0) {
    parts.push("Nothing to connect");
  }
  const notes = res?.notes.length ?? 0;
  if (notes > 0) {
    parts.push(
      notes === 1 ? "1 key was not taken as pasted" : `${notes} keys were not taken as pasted`,
    );
  }
  return parts.join(". ") + ".";
}

interface SearchRegistryArgs {
  q: string;
}

/** Narrow a 502 body through the generated decoder. An unclassified body (an off-shape 502, a
 *  proxy's error page) reads as no classification rather than failing the error branch. */
function readRegistryFailure(body: unknown): RegistrySearchFailure | undefined {
  try {
    return decodeRegistrySearchFailure(body);
  } catch {
    return undefined;
  }
}

/** Carries the 502's classification onto the error's `cause`, so the panel can say whether to
 *  wait and for how long. The dispatch still fails. */
function decodeRegistryFailure<T>(info: ApiErrorInfo): ApiErrorDecision<T> | undefined {
  const failure = readRegistryFailure(info.body);
  if (failure === undefined) {
    return undefined;
  }
  return {
    kind: "error",
    error: new ActionError(info.message, { status: info.status, cause: failure }),
  };
}

/** Reads the classification back off a failed dispatch's error. Undefined for
 *  a failure the server never classified (a network error, a timeout). */
export function registryFailureOf(
  err: { cause?: unknown } | undefined,
): RegistrySearchFailure | undefined {
  return readRegistryFailure(err?.cause);
}

// No retry, alone among the MCP actions: the registry refuses connections after a burst, so a
// retry waits out every upstream timeout in series. The panel's Retry button covers it.
export const searchRegistry = apiAction<SearchRegistryArgs, RegistrySearchResult>({
  name: "mcp.search_registry",
  effect: "read",
  dedupe: (args) => args.q,
  request: ({ q }) => ({
    method: "GET",
    path: `${MCP_API}/registry/search?q=${encodeURIComponent(q)}&limit=20`,
  }),
  decode: decodeRegistrySearchResult,
  decodeError: decodeRegistryFailure,
  error: false,
});

// One reset on the agent engine: 204 once taken, 503 while the engine is down, 502 when it refused.
// The refreshed status arrives via SSE and a /api/mcp/status refetch, so no optimistic state.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no result
export const reconnectServer = apiAction<{ server: string }, void>({
  name: "mcp.reconnect_server",
  effect: "write",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  scope: (args) => "mcp-reconnect:" + args.server,
  request: ({ server }) => ({
    method: "POST",
    path: `${MCP_API}/reconnect`,
    body: { server },
    ...ENGINE_DOWN,
  }),
  error: "Could not reconnect integration",
});

// Starts kiro-cli's explicit sign-in, which discards the server's stored credentials: 202 once queued, 409 when the
// server is not waiting for sign-in or its sign-in is already in progress. The consent page arrives as an mcp_status row.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no result
export const signInServer = apiAction<{ server: string }, void>({
  name: "mcp.sign_in",
  effect: "write",
  // NO retry: a second sign-in discards the credentials the first one is creating.
  scope: (args) => "mcp-sign-in:" + args.server,
  request: ({ server }) => ({
    method: "POST",
    path: `${MCP_API}/sign-in`,
    body: { server },
    ...ENGINE_DOWN,
  }),
  error: "Could not start the sign-in",
});

// Rescues a sign-in whose redirect landed on the wrong machine: KAS binds its OAuth listener on
// the CONTAINER's localhost, so a remote browser is sent to its own. The user pastes the dead
// address and the server replays it inward (`internal/agent/mcp_oauth_relay.go`).

export const relayOAuthCallback = apiAction<{ server: string; redirect_url: string }>({
  name: "mcp.relay_oauth_callback",
  effect: "write",
  // The pasted address holds the authorization code.
  sensitive: true,
  // NO retry: an authorization code is single-use, and a replay would spend it twice.
  scope: (args) => "mcp-oauth-relay:" + args.server,
  request: ({ server, redirect_url }) => ({
    method: "POST",
    path: `${MCP_API}/oauth-relay`,
    body: { server, redirect_url },
  }),
  // Shown inline beside the pasted box: every rejection names the wrong part of the address.
  error: false,
});

// A remote server's OAuth client secret for the url, client ID and issuer the form named, handed to kiro-cli and never
// returned: 204 once stored or cleared, 409 when the server now holds another url, client ID or issuer, when marotte has no
// credential store or kiro-cli pins the client to another authorization server, 503 while the engine
// is down. The Stored mark arrives on the server's status row.
const CLIENT_SECRET_API = `${MCP_API}/client-secret`;

export const setClientSecret = apiAction<
  { server: string; url: string; clientId: string; issuer: string; secret: string },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no result
  void
>({
  name: "mcp.set_client_secret",
  effect: "write",
  sensitive: true,
  scope: (args) => "mcp-client-secret:" + args.server,
  request: (body) => ({ method: "PUT", path: CLIENT_SECRET_API, body, ...ENGINE_DOWN }),
  // Shown inline on the server's form, which stays open.
  error: false,
});

export const clearClientSecret = apiAction<
  { server: string; url: string; clientId: string; issuer: string },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no result
  void
>({
  name: "mcp.clear_client_secret",
  effect: "write",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  idempotencyKey: true,
  scope: (args) => "mcp-client-secret:" + args.server,
  request: (body) => ({
    method: "DELETE",
    path: CLIENT_SECRET_API,
    body,
    replay: REPLAY,
    ...ENGINE_DOWN,
  }),
  error: "Could not remove the client secret",
});

// The organization sign-in: marotte's provider record, and kiro-cli's one sign-in per engine.

const IDP_API = `${MCP_API}/identity-provider`;

/** internal/mcp codeSignInNotReset: a provider change refused before it was written. */
const NOT_RESET = { noEffect: ["sign_in_not_reset"], preLookup: ["sign_in_not_reset"] } as const;

export const saveIdentityProvider = apiAction<IdentityProvider, IdentityProvider>({
  name: "mcp.save_identity_provider",
  effect: "write",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  idempotencyKey: true,
  scope: () => "mcp-identity-provider",
  request: (body) => ({ method: "PUT", path: IDP_API, body, replay: REPLAY, ...NOT_RESET }),
  decodeError: decodeValidationError,
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const removeIdentityProvider = apiAction<void, void>({
  name: "mcp.remove_identity_provider",
  effect: "write",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  idempotencyKey: true,
  scope: () => "mcp-identity-provider",
  request: () => ({ method: "DELETE", path: IDP_API, replay: REPLAY, ...NOT_RESET }),
  error: "Could not remove the organization sign-in",
});

// 202 once queued, 409 while one stands. The consent page arrives on the mcp_identity_provider status.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const signInOrganization = apiAction<void, void>({
  name: "mcp.sign_in_organization",
  effect: "write",
  // NO retry: kiro-cli starts a new browser round trip for each one.
  scope: () => "mcp-identity-provider-session",
  request: () => ({ method: "POST", path: `${IDP_API}/sign-in`, ...ENGINE_DOWN }),
  error: "Could not start the organization sign-in",
});

// Also ends a sign-in in progress, so it is the card's Cancel too.
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const signOutOrganization = apiAction<void, void>({
  name: "mcp.sign_out_organization",
  effect: "write",
  scope: () => "mcp-identity-provider-session",
  request: () => ({ method: "POST", path: `${IDP_API}/sign-out`, ...ENGINE_DOWN }),
  error: "Could not sign out of the organization",
});
