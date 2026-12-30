// Git PRs tab actions. generate() (AI PR description) stays inline: its error surfaces in the dialog.

import {
  apiAction,
  defineAction,
  ActionError,
  retryNetwork,
  REPLAY,
  RETRY_STANDARD,
} from "./index.js";
import type { ApiErrorInfo } from "./index.js";

import type { ForgeKind } from "../forge-types.js";
import {
  decodeCapabilities,
  decodeInventoryRefresh,
  decodeMergeResult,
  decodeMergeStatus,
  decodePR,
  decodePRChanged,
  decodeRepoAffordances,
} from "../wire/decoders.gen.js";
import type {
  Capabilities,
  InventoryRefresh,
  MergeResult,
  MergeStatus,
  PR,
  PRChanged,
  PRStack,
  RepoAffordances,
} from "../wire/types.gen.js";
import { isSegment, seg } from "../path-segment.js";
import { apiPostKeepalive } from "../api-client.js";
import { pressAgainReplays } from "./press-again.js";

export interface PRArgs {
  forge_id: string;
  /** The repository's id: the segment the route takes. */
  repo_id: string;
  /** The sign-in the row was read through: once somebody else signed in there, the server refuses. */
  account: string;
  /** owner and name build the action's scope. */
  owner: string;
  name: string;
  pr_number: number;
}

/** Args pinned to the head commit the row was rendered from, so the forge refuses a moved branch;
 *  the check chip is that commit's folded state. An empty pin leaves a re-run unpinned; a merge
 *  refuses it. */
interface PinnedPRArgs extends PRArgs {
  head_sha: string;
}

/** The merge the reader confirmed, with the values of the row they saw: the forge refuses one that moved since. The
 *  dialog's merge strategy is the repository's own spelling, "" where a queue decides it, and the forge kind decides
 *  how that choice is sent. */
interface MergePRArgs extends PinnedPRArgs {
  /** The repository's own number at its site. */
  repo_forge_id: number;
  target_branch: string;
  merge_path: string;
  stack?: PRStack | undefined;
  forge_kind: ForgeKind;
  strategy: string;
}

/** GitHub and the Gitea family name the strategy the dialog chose, so the merge never rests on
 *  the repository's default.
 *  GitLab refuses any strategy and merges by the project's own method, so its choice is an intent:
 *  squash, or that method without squashing. */
function mergeBody(args: MergePRArgs, auto: boolean): Record<string, unknown> {
  return {
    ...mergeChoice(args),
    head_sha: args.head_sha,
    target_branch: args.target_branch,
    repo_forge_id: args.repo_forge_id,
    merge_path: args.merge_path,
    ...(args.stack === undefined ? {} : { stack: args.stack }),
    ...(auto ? { auto: true, latest_head: armTakesLaterPushes(args.forge_kind) } : {}),
  };
}

/** Whether an armed auto-merge also merges what is pushed after it: GitLab takes the arm back, the others do not
 *  promise it. */
export function armTakesLaterPushes(kind: ForgeKind): boolean {
  return kind !== "gitlab";
}

function mergeChoice(args: MergePRArgs): Record<string, string> {
  if (args.strategy === "") {
    return { intent: "default" };
  }
  if (args.forge_kind !== "gitlab") {
    return { intent: "default", strategy: args.strategy };
  }
  return { intent: args.strategy === "squash" ? "squash" : "no_squash" };
}

function prPath(args: PRArgs, action: string, query: Record<string, string> = {}): string {
  return `/api/forges/${seg(args.forge_id)}/repos/${seg(args.repo_id)}/prs/${args.pr_number}/${action}?${new URLSearchParams({ account: args.account, ...query }).toString()}`;
}

/** Merge a pull request with the chosen method, pinned to the row's head commit. No optimistic
 *  removal (an accepted merge is still open) and no toast (the row renders the refusal). */
export const mergePR = apiAction<MergePRArgs, MergeResult>({
  name: "git.merge_pr",
  effect: "write",
  scope: (args) => "git:" + args.forge_id + ":" + args.owner + "/" + args.name,
  dedupe: true,
  request: (args) => ({
    method: "POST",
    path: prPath(args, "merge"),
    body: mergeBody(args, false),
  }),
  decode: (data) => decodeMergeResult(data),
  decodeError: keepRefusalBody,
  error: false,
  // Not retryable: a timed-out merge may have succeeded. The head pin makes a retry fail closed
  // against a moved head, but not safe.
});

/** The 400 internal/forges mergeRequestOf answers for a body that does not say what to merge,
 *  before any forge call. */
const MERGE_INVALID = "merge_invalid";

/** Arm the forge's own auto-merge, with the merge method as mergePR. Not optimistic: arming does
 *  not merge, so the row stays and re-renders as armed. No toast. */
export const armAutoMerge = apiAction<MergePRArgs, MergeResult>({
  name: "git.arm_auto_merge",
  effect: "write",
  scope: (args) => "git:" + args.forge_id + ":" + args.owner + "/" + args.name,
  dedupe: true,
  request: (args) => ({
    method: "POST",
    path: prPath(args, "merge"),
    body: mergeBody(args, true),
    replay: REPLAY,
    noEffect: [MERGE_INVALID],
  }),
  decode: (data) => decodeMergeResult(data),
  decodeError: keepRefusalBody,
  error: false,
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});

/** Close a pull request without merging. No optimistic step and no toast: the
 *  tab holds the close behind its undo window, takes the row off the list as it
 *  sends, and puts it back with the refusal. */
export const closePR = apiAction<PRArgs, PRChanged>({
  name: "git.close_pr",
  effect: "write",
  scope: (args) => "git:" + args.forge_id + ":" + args.owner + "/" + args.name,
  dedupe: true,
  request: (args) => ({ method: "POST", path: prPath(args, "close"), body: {}, replay: REPLAY }),
  decode: (data) => decodePRChanged(data),
  decodeError: keepRefusalBody,
  error: false,
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});

/** Send a held close as the page goes away. The unload cancels an ordinary
 *  request and keeps a keepalive one, and no page is left to show its answer. */
export function sendCloseOnUnload(args: PRArgs): void {
  if (!isSegment(args.forge_id) || !isSegment(args.repo_id)) {
    return;
  }
  void apiPostKeepalive(prPath(args, "close"), {});
}

/** Reopen a closed pull request. No optimistic step (the tab lists open PRs; the requested cycle
 *  brings it back) and no toast. */
export const reopenPR = apiAction<PRArgs>({
  name: "git.reopen_pr",
  effect: "write",
  scope: (args) => "git:" + args.forge_id + ":" + args.owner + "/" + args.name,
  dedupe: true,
  request: (args) => ({ method: "POST", path: prPath(args, "reopen"), body: {}, replay: REPLAY }),
  decodeError: keepRefusalBody,
  error: false,
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});

/** forgeapi's 501 for an instance detection found without the capability, refused with no request sent. */
const CAPABILITY_UNSUPPORTED = "capability_unsupported";

/** Re-run the CI (the failed jobs, or Forgejo's whole run) of the head the row's red chip shows;
 *  the server refuses a moved branch, and unpinned re-runs the live head. Not optimistic, no
 *  toast: an instance that cannot re-run answers `capability_unsupported` with the evidence that
 *  becomes its message. */
export const rerunChecks = apiAction<PinnedPRArgs>({
  name: "git.rerun_checks",
  effect: "write",
  scope: (args) => "git:" + args.forge_id + ":" + args.owner + "/" + args.name,
  dedupe: true,
  request: (args) => ({
    method: "POST",
    path: prPath(args, "rerun", args.head_sha === "" ? {} : { head_sha: args.head_sha }),
    body: {},
    noEffect: [CAPABILITY_UNSUPPORTED],
  }),
  decodeError: (info) => keepRefusalBody(info) ?? capabilityRefusal(info),
  error: false,
  ...pressAgainReplays<PinnedPRArgs>(),
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});

/** A refusal naming a moved repository or a missing permission keeps its body as the
 *  error's cause, since the body says where the repository went or what the token lacks
 *  (git-pr-status.ts `movedRepository`, `refusalWords`). */
function keepRefusalBody(info: ApiErrorInfo): { kind: "error"; error: ActionError } | undefined {
  if (info.code !== "repo_ref_stale" && info.code !== "scope_insufficient") {
    return undefined;
  }
  return {
    kind: "error",
    error: new ActionError(info.message, {
      status: info.status,
      code: info.code,
      cause: info.body,
    }),
  };
}

/** A re-run the instance cannot do, worded by its capability's evidence. */
function capabilityRefusal(info: ApiErrorInfo): { kind: "error"; error: ActionError } | undefined {
  const detail = info.code === CAPABILITY_UNSUPPORTED ? capabilityDetail(info.body) : "";
  if (detail === "") {
    return undefined;
  }
  return {
    kind: "error",
    error: new ActionError(detail, { status: info.status, code: CAPABILITY_UNSUPPORTED }),
  };
}

/** The evidence detail of a refusal body's `capability`, or "". */
function capabilityDetail(body: unknown): string {
  if (typeof body !== "object" || body === null) {
    return "";
  }
  const cap = (body as Record<string, unknown>)["capability"];
  if (typeof cap !== "object" || cap === null) {
    return "";
  }
  const detail = (cap as Record<string, unknown>)["detail"];
  return typeof detail === "string" ? detail : "";
}

/** Read what a connection can do (`GET /api/forges/{id}/capabilities`); the
 *  row's Re-run reads its `rerun_checks`. A failed read answers null and no
 *  toast: the row then offers the press and lets a refusal decide. Not
 *  deduped: an ask after the connection changed must not join a read issued
 *  before it. */
export const readCapabilities = apiAction<{ forge_id: string }, Capabilities>({
  name: "git.read_capabilities",
  effect: "read",
  request: (args) => ({
    method: "GET",
    path: `/api/forges/${seg(args.forge_id)}/capabilities`,
  }),
  decode: (data) => decodeCapabilities(data),
  error: false,
});

/** Read what a repository allows (`GET .../affordances`, through the server's
 *  cache); the merge dialog offers its merge strategies. No toast: the dialog
 *  states a failed read. */
export const readAffordances = apiAction<{ forge_id: string; repo_id: string }, RepoAffordances>({
  name: "git.read_affordances",
  effect: "read",
  dedupe: true,
  request: (args) => ({
    method: "GET",
    path: `/api/forges/${seg(args.forge_id)}/repos/${seg(args.repo_id)}/affordances`,
  }),
  decode: (data) => decodeRepoAffordances(data),
  error: false,
});

/** Read a pull request's merge state back (`GET .../prs/{n}/merge`), the read
 *  that follows an accepted or queued merge, with its place in the queue where it waits in one. No toast: the row
 *  follows it. */
export const readMergeStatus = apiAction<
  PRArgs & { repo_forge_id: number; merge_path: string },
  MergeStatus
>({
  name: "git.read_merge_status",
  effect: "read",
  dedupe: true,
  request: (args) => ({
    method: "GET",
    path: prPath(args, "merge", {
      repo_forge_id: String(args.repo_forge_id),
      merge_path: args.merge_path,
    }),
  }),
  decode: (data) => decodeMergeStatus(data),
  error: false,
});

interface CreatePRArgs {
  forge_id: string;
  /** The sign-in the dialog was opened for: it is opened as that one or not at all. */
  account: string;
  repo_id: string;
  owner: string;
  name: string;
  source_branch: string;
  target_branch: string;
  title: string;
  body: string;
  draft: boolean;
}

/** Open a new pull request; the answer is its row. `error: false`: the dialog says the outcome.
 *  NOT retryable: a timed-out create may have opened it, so a retry could duplicate. */
export const createPR = apiAction<CreatePRArgs, PR>({
  name: "git.create_pr",
  effect: "write",
  scope: (args) =>
    "git:" +
    args.forge_id +
    ":" +
    args.owner +
    "/" +
    args.name +
    ":" +
    args.source_branch +
    ">" +
    args.target_branch,
  dedupe: true,
  request: (args) => ({
    method: "POST",
    path: `/api/forges/${seg(args.forge_id)}/repos/${seg(args.repo_id)}/prs?${new URLSearchParams({ account: args.account }).toString()}`,
    body: {
      source_branch: args.source_branch,
      target_branch: args.target_branch,
      title: args.title,
      body: args.body,
      draft: args.draft,
    },
  }),
  decode: (data) => decodePR(data),
  decodeError: keepRefusalBody,
  error: false,
});

/** Ask the poller for a cycle (`POST /api/forges/inventory/refresh`); a cycle in
 *  flight is joined rather than doubled. Its entries arrive as forge_inventory
 *  frames, and the answer names the cycle that serves the ask. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no args
export const requestPRCycle = apiAction<void, InventoryRefresh>({
  name: "git.request_pr_cycle",
  effect: "read",
  dedupe: true,
  request: () => ({ method: "POST", path: "/api/forges/inventory/refresh" }),
  decode: decodeInventoryRefresh,
  error: false,
});

interface WatchArgs {
  watching: boolean;
  /** The stream's SSE-Client tag, which the server's presence table keys on. */
  tag: string;
  /** This page's name, so sibling pages sharing the tag are separate viewers. */
  page: string;
}

/** Tell the server whether this browser profile shows the pull-request list, so
 *  the poller holds its short cycle only while someone looks. No toast: a lost
 *  watch costs the list's cadence, not its contents. */
export const watchPRView = apiAction<WatchArgs>({
  name: "git.watch_prs",
  effect: "read",
  request: (args) => ({
    method: "POST",
    path: "/api/forges/inventory/watch",
    body: { watching: args.watching, page: args.page },
    headers: { "SSE-Client": args.tag },
  }),
  error: false,
});

/** Read every connection's pull requests from the server's inventory, which
 *  costs no forge request; the refresh button asks for a cycle itself. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type arguments for an action with no args and no result
export const refreshPRs = defineAction<void, void>({
  name: "git.refresh_prs",
  effect: "read",
  dedupe: true,
  run: async (_args, signal) => {
    const { refreshPRs } = await import("../git-prs-tab.js");
    try {
      await refreshPRs(signal);
    } catch (e) {
      if (signal.aborted) {
        throw new ActionError("cancelled", { code: "cancelled", cause: e });
      }
      throw new ActionError(e instanceof Error ? e.message : "network error", {
        code: "network",
        cause: e,
      });
    }
  },
  error: "Could not refresh PRs",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});
