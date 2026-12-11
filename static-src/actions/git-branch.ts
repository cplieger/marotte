import { apiAction, retryNetwork, REPLAY, RETRY_STANDARD, type ActionErrorLike } from "./index.js";
import { decodeGitResult, gitSaid } from "./git-changes.js";
import { inDoubt, serverSentence } from "./server-sentence.js";

import { truncate } from "../strings.js";

interface CheckoutArgs {
  repo: string;
  branch: string;
}

/** The branch-move actions, which every control of the switcher waits on. */
export const BRANCH_MOVES = ["git.checkout_branch", "git.create_branch"] as const;

// Like every git mutation, a failed checkout arrives as HTTP 200 + {"error": …} (writeCmdResult).
const decodeCheckout = (data: unknown): void => {
  decodeGitResult(data);
};

function moveFailure(err: ActionErrorLike, lead: string): string {
  const said = gitSaid(err);
  return said === undefined ? serverSentence(err, lead) : inDoubt(err, `${lead}: ${said}`);
}

/** Check out an existing branch: HEAD is set to a value, so a lost answer is replayed. Optimistic UI
 *  is the caller's, so args stay structuredClone-safe for a Retry. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const checkoutBranch = apiAction<CheckoutArgs, void>({
  name: "git.checkout_branch",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  idempotencyKey: true,
  request: ({ repo, branch }) => ({
    method: "POST",
    path: "/api/git/checkout",
    body: { repo, branch, create: false },
    replay: REPLAY,
  }),
  decode: decodeCheckout,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  error: (args, err) => moveFailure(err, `Could not check out "${truncate(args.branch)}"`),
});

/** Create a branch and check it out. A second apply would find the branch made, so only the
 *  person's Retry resends it (REPLAY with no `retry`). */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const createBranch = apiAction<CheckoutArgs, void>({
  name: "git.create_branch",
  effect: "write",
  scope: (args) => "git:" + args.repo,
  idempotencyKey: true,
  request: ({ repo, branch }) => ({
    method: "POST",
    path: "/api/git/checkout",
    body: { repo, branch, create: true },
    replay: REPLAY,
  }),
  decode: decodeCheckout,
  retryable: retryNetwork,
  error: (args, err) => moveFailure(err, `Could not create "${truncate(args.branch)}"`),
});
