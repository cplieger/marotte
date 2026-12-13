// The spec-approval action RECORDS a human sign-off of one phase against the exact version read;
// nothing enforces phase order. The command carries no chat id on purpose: a spec is workspace-global.

import { transportAction, type ActionOutcome } from "./index.js";
import { failureText, inDoubt } from "./server-sentence.js";

interface ApproveSpecPhaseArgs {
  /** The workspace-relative spec directory, the tab's own ref. */
  dir: string;
  /** One of `requirements` | `design` | `tasks`. */
  phase: string;
  /** The sha256 the reader reviewed. The server's compare-and-swap precondition,
   *  not a value it trusts: a mismatch is refused rather than recorded. */
  hash: string;
}

/** internal/command's reasons for an approval that recorded nothing; a codeless 500 may have recorded it. */
const NOT_RECORDED = [
  "approvals_unavailable",
  "spec_unreadable",
  "approvals_unread",
  "approval_not_recorded",
] as const;

/** approveSpecPhase records a human sign-off on one phase of one spec. A refusal's `reason` is its
 *  code, so `doc_changed` (the page re-reads) is told from a plain failure. `scope` per SPEC keeps
 *  two phases' read-backs in click order. `idempotencyKey: true` mints one key per dispatch, so a
 *  repeat reaches the server instead of replaying a cached success. `error: false`: the page's
 *  status row is the surface, worded by {@link approvalStatus}. */
export const approveSpecPhase = transportAction<ApproveSpecPhaseArgs>({
  name: "spec.approve_phase",
  noEffect: NOT_RECORDED,
  preLookup: NOT_RECORDED,
  effect: "write",
  networkMode: "always",
  scope: ({ dir }) => `spec-approve:${dir}`,
  idempotencyKey: true,
  error: false,
  command: ({ dir, phase, hash }) => ({
    type: "approve_spec_phase",
    payload: { dir, phase, hash },
  }),
});

/** The spec page's status row after an approval of `phase` settled as `out`: "" when nothing is owed. */
export function approvalStatus(phase: string, out: ActionOutcome<unknown>): string {
  if (out.status === "error") {
    return out.error.code === "doc_changed"
      ? `${phase} changed since you read it. Reload before approving`
      : failureText(out.error, "The approval could not be recorded");
  }
  if (out.status === "cancelled") {
    return out.mayHaveRun === true
      ? inDoubt(out, "The approval was cancelled")
      : "The approval was cancelled before it ran";
  }
  return "";
}
