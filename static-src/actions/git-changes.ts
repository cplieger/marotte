// Git Changes tab actions. The server answers HTTP 200 for both outcomes; failures surface beside
// the pressed control, so no action toasts one.

import {
  apiAction,
  ActionError,
  hasErrorString,
  retryNetwork,
  REPLAY,
  RETRY_STANDARD,
} from "./index.js";

import type { GitPullResult } from "../git-types.js";

interface GitRepoArgs {
  repo: string;
}

interface GitRepoFilesArgs extends GitRepoArgs {
  files: string[];
}

/** A whole-tree action's args: the snapshot of the status the page rendered, which the server checks against the
 *  tree before it acts (internal/git/claims.go). */
interface GitClaimArgs extends GitRepoArgs {
  snapshot: string;
}

/** Result envelope of every /api/git mutation. decodeGitResult throws on the error arm, so a
 *  RESOLVED dispatch is a genuine success. */
interface GitCmdResult {
  output?: string;
}

function liftOutput(parsed: unknown): GitCmdResult {
  if (typeof parsed === "object" && parsed !== null && "output" in parsed) {
    const out = (parsed as { output?: unknown }).output;
    if (typeof out === "string") {
      return { output: out };
    }
  }
  return {};
}

/** The message a failed /api/git envelope carries: the kind, plus `detail` when supplied. */
function errorMessage(data: { error: string }): string {
  const detail = (data as { detail?: unknown }).detail;
  return typeof detail === "string" && detail !== "" ? `${data.error}: ${detail}` : data.error;
}

/** git's words on a failed command, kept as the error's cause: reactive words the failure's message itself once the
 *  command may have run, as a 2xx it could not decode does. */
class GitSaid {
  constructor(readonly words: string) {}
}

/** What git said about a failed /api/git command, or undefined for any other failure. */
export function gitSaid(err: { readonly cause?: unknown }): string | undefined {
  return err.cause instanceof GitSaid ? err.cause.words : undefined;
}

/** Decodes the /api/git 200-with-error envelope (internal/git/helpers.go writeCmdResult) into an
 *  ActionError with code "git", never retried: the command may have had side effects. Shared with
 *  git-branch.ts. */
export function decodeGitResult(data: unknown): GitCmdResult {
  if (hasErrorString(data) && data.error !== "") {
    const words = errorMessage(data);
    throw new ActionError(words, { code: "git", cause: new GitSaid(words) });
  }
  return liftOutput(data);
}

/** Stage files (used for both "stage all" and single-file stage). */
export const stage = apiAction<GitRepoFilesArgs, GitCmdResult>({
  name: "git.stage",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  idempotencyKey: true,
  request: (args) => ({ method: "POST", path: "/api/git/stage", body: args, replay: REPLAY }),
  decode: decodeGitResult,
  error: false,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});

/** Discard files (used for both "discard all" and single-file discard). */
export const discard = apiAction<GitRepoFilesArgs & GitClaimArgs, GitCmdResult>({
  name: "git.discard",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  request: (args) => ({ method: "POST", path: "/api/git/discard", body: args }),
  decode: decodeGitResult,
  error: false,
  // Not retryable: a timed-out discard may have succeeded server-side.
});

export const unstage = apiAction<GitRepoFilesArgs, GitCmdResult>({
  name: "git.unstage",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  idempotencyKey: true,
  request: (args) => ({ method: "POST", path: "/api/git/unstage", body: args, replay: REPLAY }),
  decode: decodeGitResult,
  error: false,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});

export const pull = apiAction<GitClaimArgs, GitCmdResult>({
  name: "git.pull",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  request: (args) => ({ method: "POST", path: "/api/git/pull", body: args }),
  decode: decodeGitResult,
  success: (args) => (args.repo !== "" ? `Pulled ${args.repo}` : "Pulled"),
  error: false,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
});

/** The pull-all response's per-repo rows. A missing or non-array `repos` is a FAILURE, not
 *  "nothing to pull"; narrowed field by field from unknown, since a cast would make the checks dead. */
function decodePullAll(data: unknown): GitPullResult[] {
  const rec = data as Record<string, unknown> | null;
  const repos = rec?.["repos"];
  if (!Array.isArray(repos)) {
    throw new ActionError("unexpected response", { code: "decode" });
  }
  const out: GitPullResult[] = [];
  for (const raw of repos as unknown[]) {
    const e = raw as Record<string, unknown>;
    const repo = e["repo"];
    const verdict = e["verdict"];
    if (typeof repo !== "string" || typeof verdict !== "string") {
      throw new ActionError("unexpected response", { code: "decode" });
    }
    const reason = e["reason"];
    const detail = e["detail"];
    out.push({
      repo,
      verdict,
      ...(typeof reason === "string" ? { reason } : {}),
      ...(typeof detail === "string" ? { detail } : {}),
    });
  }
  return out;
}

/** The dashboard's status after fetching every repository's remotes. A POST, since a fetch writes refs and reaches
 *  the network: a link or a redirect can make a GET. `dedupe` collapses a second press. */
export const fetchAll = apiAction<Record<string, never>, { repos: unknown[] }>({
  name: "git.fetch_all",
  effect: "write",
  dedupe: true,
  request: () => ({ method: "POST", path: "/api/git/status-all" }),
  decode: decodeStatusAll,
  success: false,
  error: false,
});

function decodeStatusAll(data: unknown): { repos: unknown[] } {
  const repos = (data as Record<string, unknown> | null)?.["repos"];
  if (!Array.isArray(repos)) {
    throw new ActionError("unexpected response", { code: "decode" });
  }
  return { repos };
}

/** Fast-forwards every repo where safe and reports the rest, in one request: the safety judgement
 *  must be atomic with the pull. `dedupe` collapses a second press; no retry, Refresh recovers. */
export const pullAll = apiAction<{ snapshots: Record<string, string> }, GitPullResult[]>({
  name: "git.pull_all",
  effect: "write",
  dedupe: true,
  request: (args) => ({ method: "POST", path: "/api/git/pull-all", body: args }),
  decode: decodePullAll,
  // The caller says the outcome: a pass every stale claim refused is no success.
  success: false,
  error: false,
});

export const push = apiAction<GitRepoArgs, GitCmdResult>({
  name: "git.push",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  request: (args) => ({ method: "POST", path: "/api/git/push", body: args }),
  decode: decodeGitResult,
  success: (args) => (args.repo !== "" ? `Pushed ${args.repo}` : "Pushed"),
  error: false,
  // Not retryable: a timed-out push may have succeeded server-side.
});

export const stash = apiAction<GitClaimArgs, GitCmdResult>({
  name: "git.stash",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  request: (args) => ({ method: "POST", path: "/api/git/stash", body: args }),
  decode: decodeGitResult,
  error: false,
  idempotencyKey: true,
  // Idempotent server-side via Idempotency-Key; left non-retryable.
});

export const stashPop = apiAction<GitRepoArgs & { stash: string }, GitCmdResult>({
  name: "git.stash_pop",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  request: (args) => ({ method: "POST", path: "/api/git/stash-pop", body: args }),
  decode: decodeGitResult,
  error: false,
  idempotencyKey: true,
  // Idempotent server-side via Idempotency-Key; left non-retryable.
});

export const commit = apiAction<GitClaimArgs & { message: string }, GitCmdResult>({
  name: "git.commit",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  request: (args) => ({ method: "POST", path: "/api/git/commit", body: args }),
  decode: decodeGitResult,
  success: "Committed",
  error: false,
  idempotencyKey: true,
  // Not retryable: a timed-out commit may have succeeded; a retry duplicates it.
});
