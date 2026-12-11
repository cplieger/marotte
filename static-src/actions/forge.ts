// Forge auth panel actions. The batch operations (clone_all, delete_all) live in forge-auth.ts.

import {
  apiAction,
  defineAction,
  retryNetwork,
  REPLAY,
  RETRY_STANDARD,
  ActionError,
  classifyFetchError,
  type ActionOutcome,
} from "./index.js";

import {
  decodeDetection,
  decodeLoginResult,
  decodeOwnerScopes,
  decodeProbeResult,
  decodeRepoList,
} from "../wire/decoders.gen.js";
import type {
  Detection,
  DeviceFlowResponse,
  ForgeKind,
  LoginResult,
  OwnerScopes,
  ProbeResult,
  RepoList,
} from "../wire/types.gen.js";
import { seg } from "../path-segment.js";
import { epochFetch } from "../server-epoch.js";
import { pressAgainReplays } from "./press-again.js";

/** internal/forges/http.go writeMutationError's 503 while the records file or the credential store cannot be used,
 *  answered before the mutation changes anything. */
const NOTHING_CHANGED = ["connection_unusable"];

/** The per-connection fields a token connect and a device-grant start carry
 *  beside the credential. An unset field is absent, so the server's default
 *  applies. */
export interface ConnectionOptions {
  web_base_url?: string;
  proxy?: string;
  private_addresses?: boolean;
  plaintext_http?: boolean;
  ca_pem?: string;
  client_cert_pem?: string;
  client_key_pem?: string;
}

/** The two families with a device grant. */
export type DeviceKind = Extract<ForgeKind, "github" | "gitlab">;

interface StartDeviceFlowArgs {
  kind: DeviceKind;
  host: string;
  /** Empty on the public instance, which signs in with Marotte's own application. */
  clientId: string;
  options: ConnectionOptions;
}

interface CancelDeviceFlowArgs {
  kind: DeviceKind;
  grantId: string;
}

interface CloneArgs {
  url: string;
  /** Live progress lines from git's own stream, for a button label. */
  onProgress?: (line: string) => void;
}

interface DeleteLocalArgs {
  repoName: string;
  /** The token of the local-work inventory the confirm showed; the server refuses another. */
  token: string;
}

interface ConnectionArgs {
  forgeId: string;
}

/** Start a device grant. Error toast suppressed: the callsite renders the
 *  refusal inline. */
export const startDeviceFlow = apiAction<StartDeviceFlowArgs, DeviceFlowResponse>({
  name: "forge.start_device_flow",
  effect: "write",
  dedupe: true,
  retryable: retryNetwork,
  request: ({ kind, host, clientId, options }) => ({
    method: "POST",
    path: `/api/forges/oauth/${kind}/start`,
    body: { host, ...(clientId === "" ? {} : { client_id: clientId }), ...options },
    noEffect: NOTHING_CHANGED,
  }),
  error: false,
});

/** Withdraw a started grant from polling. Retryable: the server answers 204
 *  whether or not it still holds the grant. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no result
export const cancelDeviceFlow = apiAction<CancelDeviceFlowArgs, void>({
  name: "forge.cancel_device_flow",
  effect: "write",
  retryable: retryNetwork,
  request: ({ kind, grantId }) => ({
    method: "POST",
    path: `/api/forges/oauth/${kind}/cancel`,
    body: { grant_id: grantId },
  }),
  error: false,
});

/** Sign out of a forge account (delete the token). Replayed under its key after a lost answer: a second sign-out is
 *  harmless. Error toast suppressed: the account row renders the refusal. Dispatch it through signOutOf. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const signOut = apiAction<ConnectionArgs, void>({
  name: "forge.sign_out",
  effect: "write",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  idempotencyKey: true,
  request: ({ forgeId }) => ({
    method: "DELETE",
    path: `/api/forges/${seg(forgeId)}`,
    replay: REPLAY,
    noEffect: NOTHING_CHANGED,
  }),
  error: false,
});

/** internal/forges/mutations.go codeCleanupPending: signed out, with a stored credential still to be deleted. */
const CLEANUP_PENDING = "sign_out_cleanup_pending";

/** The wait before a repeated sign-out, RETRY_STANDARD's first delay. */
const PENDING_REPEAT_MS = 300;

/** Sign out of `forgeId`, repeating a sign-out whose credential delete is pending, as a repeat finishes it. signOut's
 *  replay ends at an answer the server sent, and once the rows are read the account's row is gone, so no person could. */
export async function signOutOf(forgeId: string): Promise<ActionOutcome<void>> {
  let o = await signOut.dispatch({ forgeId }).outcome;
  for (
    let i = 0;
    i < RETRY_STANDARD.count && o.status === "error" && o.error.code === CLEANUP_PENDING;
    i++
  ) {
    await new Promise((r) => setTimeout(r, PENDING_REPEAT_MS));
    o = await signOut.dispatch({ forgeId }).outcome;
  }
  return o;
}

/** Check the account behind a connection; the answer is the row as the check left it. A 409 carries `check_busy` or
 *  `reconnect_required` in its ActionError's code. Error toast suppressed: the account row renders the outcome. */
export const probeForge = apiAction<ConnectionArgs, ProbeResult>({
  name: "forge.probe",
  effect: "read",
  retryable: retryNetwork,
  request: ({ forgeId }) => ({
    method: "POST",
    path: `/api/forges/${seg(forgeId)}/probe`,
    body: {},
    noEffect: NOTHING_CHANGED,
  }),
  decode: (data) => decodeProbeResult(data),
  error: false,
});

interface RepoPageArgs {
  forgeId: string;
  after: string;
}

/** Read the page of a connection's repositories after the one that named
 *  `after`. Error toast suppressed: the repository list renders the refusal. */
export const listRepoPage = apiAction<RepoPageArgs, RepoList>({
  name: "forge.list_repo_page",
  effect: "read",
  dedupe: true,
  retryable: retryNetwork,
  request: ({ forgeId, after }) => ({
    method: "GET",
    path: `/api/forges/${seg(forgeId)}/repos?${new URLSearchParams({ after }).toString()}`,
  }),
  decode: (data) => decodeRepoList(data),
  error: false,
});

interface SetOwnersArgs {
  forgeId: string;
  owners: readonly string[];
}

/** Replace a connection's owner scopes with the whole list. Error toast
 *  suppressed: the owners form renders the refusal. */
export const setOwners = apiAction<SetOwnersArgs, OwnerScopes>({
  name: "forge.set_owners",
  effect: "write",
  retryable: retryNetwork,
  request: ({ forgeId, owners }) => ({
    method: "PUT",
    path: `/api/forges/${seg(forgeId)}/owners`,
    body: { owners },
    noEffect: NOTHING_CHANGED,
  }),
  decode: (data) => decodeOwnerScopes(data),
  error: false,
});

/** How long the clone may go with nothing streamed before the client gives up. NOT a bound on the
 *  clone: each git progress line resets it, so it fires only on a dead stream (the abort cancels
 *  the request, whose context kills the git subprocess). */
const CLONE_STALL_TIMEOUT_MS = 3 * 60_000;

/** One line of the clone's NDJSON stream: progress while git transfers,
 *  then a final output/error envelope. */
interface CloneStreamLine {
  progress?: string;
  output?: string;
  error?: string;
}

/** Clone a single repo into the workspace; callers toast. A raw fetch over the NDJSON progress
 *  stream, because apiAction expects one JSON body on a fixed 30s timeout. Each chunk re-arms the
 *  stall timer. NOT retryable: a partial destination makes a retry report "already exists". */
export const cloneRepo = defineAction<CloneArgs, { output?: string; error?: string }>({
  name: "forge.clone_repo",
  effect: "write",
  run: async ({ url, onProgress }, signal) => {
    const ctrl = new AbortController();
    // Cancelling the reader unblocks a pending read() even when the body ignores the signal (test
    // stubs, some polyfills).
    let cancelStream: (() => void) | null = null;
    const die = (): void => {
      ctrl.abort();
      cancelStream?.();
    };
    signal.addEventListener("abort", die);
    let stallTimer = setTimeout(die, CLONE_STALL_TIMEOUT_MS);
    const armStall = (): void => {
      clearTimeout(stallTimer);
      stallTimer = setTimeout(die, CLONE_STALL_TIMEOUT_MS);
    };
    try {
      let r: Response;
      try {
        r = await epochFetch("/api/git/clone", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ url }),
          signal: ctrl.signal,
        });
      } catch (e) {
        throw classifyFetchError(e, signal);
      }
      if (!r.ok) {
        throw new ActionError("Clone failed", { status: r.status });
      }
      if (r.body === null) {
        throw new ActionError("Clone failed: empty response", { status: 0, code: "invalid" });
      }
      const reader = r.body.getReader();
      cancelStream = () => {
        void reader.cancel().catch(() => undefined);
      };
      const decoder = new TextDecoder();
      let buf = "";
      let final: CloneStreamLine | null = null;
      // The final envelope, or null for progress and noise; assigned in this scope for narrowing.
      const takeLine = (line: string): CloneStreamLine | null => {
        if (line === "") {
          return null;
        }
        let obj: CloneStreamLine;
        try {
          obj = JSON.parse(line) as CloneStreamLine;
        } catch {
          return null; // a torn line is a transport artifact, not an envelope
        }
        if (obj.progress !== undefined) {
          onProgress?.(obj.progress);
          return null;
        }
        return obj;
      };
      for (;;) {
        let chunk: ReadableStreamReadResult<Uint8Array>;
        try {
          chunk = await reader.read();
        } catch (e) {
          throw classifyFetchError(e, signal);
        }
        if (chunk.done) {
          break;
        }
        armStall();
        buf += decoder.decode(chunk.value, { stream: true });
        let nl = buf.indexOf("\n");
        while (nl >= 0) {
          final = takeLine(buf.slice(0, nl).trim()) ?? final;
          buf = buf.slice(nl + 1);
          nl = buf.indexOf("\n");
        }
      }
      final = takeLine((buf + decoder.decode()).trim()) ?? final;
      if (final === null) {
        // No verdict: the stream stalled out or the server died mid-clone.
        throw new ActionError("Clone interrupted", { status: 0, code: "network" });
      }
      return final;
    } finally {
      clearTimeout(stallTimer);
      signal.removeEventListener("abort", die);
    }
  },
  error: false,
});

/** Remove a locally-cloned repo from the workspace; callers toast. */
export const deleteLocal = apiAction<DeleteLocalArgs, { status?: string; error?: string }>({
  name: "forge.delete_local",
  effect: "write",
  request: ({ repoName, token }) => ({
    method: "POST",
    path: "/api/git/remove",
    body: { repo: repoName, token },
  }),
  error: false,
  // Not retryable: a timed-out delete may have succeeded server-side.
});

/** internal/forges/mutations.go codeSignInTimedOut. */
const SIGN_IN_TIMED_OUT = "sign_in_timed_out";

interface ConnectPATArgs {
  kind: ForgeKind;
  host: string;
  token: string;
  options: ConnectionOptions;
}

/** Connect a forge account via PAT; the answer names the connection the server saved. The form renders the error
 *  inline, and the person's next press resends a connect that may have run (`pressAgainReplays`). A
 *  `sign_in_timed_out` 504 saved nothing and is not retried: the server's whole sign-in deadline already ran out once. */
export const connectPAT = apiAction<ConnectPATArgs, LoginResult>({
  name: "forge.connect_pat",
  effect: "write",
  ...pressAgainReplays<ConnectPATArgs>(),
  retryable: (e) => retryNetwork(e) && e.code !== SIGN_IN_TIMED_OUT,
  retry: RETRY_STANDARD,
  request: ({ kind, host, token, options }) => ({
    method: "POST",
    path: "/api/forges/login",
    body: { kind, host, token, ...options },
    noEffect: [SIGN_IN_TIMED_OUT, ...NOTHING_CHANGED],
    preLookup: [SIGN_IN_TIMED_OUT],
  }),
  decode: (data) => decodeLoginResult(data),
  error: false,
});

interface DetectArgs {
  host: string;
  token: string;
  options: ConnectionOptions;
}

/** Ask the server at `host` which forge family it runs, with the token the
 *  connect after it sends. Error toast suppressed: the form renders the
 *  refusal, and `family_undetected` is its own sentence there. */
export const detectForge = apiAction<DetectArgs, Detection>({
  name: "forge.detect",
  effect: "read",
  request: ({ host, token, options }) => ({
    method: "POST",
    path: "/api/forges/detect",
    body: { token, ...options, web_base_url: options.web_base_url ?? `https://${host}` },
  }),
  decode: (data) => decodeDetection(data),
  error: false,
});
