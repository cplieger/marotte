// A change made through kiro-cli that has not answered yet may still land, so its failure text says so and the
// changed event of its list or chat settles it. internal/agent/engine_mutation.go and
// internal/command/engine_change.go own the server side.

// From the library, not ./index.js: many tests replace ./index.js with a partial mock.
import { retryNetwork, type ActionErrorLike } from "@cplieger/reactive/actions";

import { failureText } from "./server-sentence.js";

/** The code of the server's 504 for a change kiro-cli has not answered yet. */
const STILL_APPLYING = "still_applying";

/** True when the change may still land: the server answered still_applying, or the browser stopped waiting first. */
export function mayStillApply(err: ActionErrorLike): boolean {
  return err.code === STILL_APPLYING || err.code === "timeout";
}

/** `retryNetwork` minus a still_applying answer: the first attempt may still land, and a 5xx frees the
 *  Idempotency-Key slot, so a retry would apply the change a second time. */
export function retryUnlessStill(err: ActionErrorLike): boolean {
  return err.code !== STILL_APPLYING && retryNetwork(err);
}

/** An `error` spec: "Still <doing>" while the change may land, else {@link failureText}'s words after `failed`. `shows`
 *  names what repaints when it lands. */
export function stillOr(
  doing: string,
  failed: string,
  shows: "list" | "chat" = "list",
): (args: unknown, err: ActionErrorLike) => string {
  return (_args, err) =>
    mayStillApply(err)
      ? `Still ${doing}; the ${shows} updates when it lands`
      : failureText(err, failed);
}

/** A session change's `optimistic` and `rollback`, with the rollback also run on a still_applying answer. reactive
 *  keeps a write's optimistic state when the write may have run; the server answers still_applying before the
 *  change lands and broadcasts a late success, so the chat shows its confirmed value until that
 *  broadcast. Spread into the definition; the op is found again through the dispatch's args. */
export function rolledBackWhileStill<TArgs extends { readonly chatID: string }, TOp>(
  optimistic: (args: TArgs) => TOp | undefined,
  rollback: (args: TArgs, op: TOp | undefined) => void,
): {
  optimistic: (args: TArgs) => TOp | undefined;
  rollback: (args: TArgs, op: TOp | undefined) => void;
  onError: (err: ActionErrorLike, args: TArgs) => void;
} {
  const ops = new WeakMap<TArgs, TOp>();
  // A notification's Retry resends a structuredClone of the args without calling `optimistic`, so the op of a change
  // that may have run is kept for that resend under the args' content (plain data). One per chat: a newer change of
  // the chat replaces the value that op would restore, so an older Retry must not roll back over it.
  const kept = new Map<string, { key: string; op: TOp }>();
  const keptOp = (args: TArgs, key: string): TOp | undefined => {
    const entry = kept.get(args.chatID);
    return entry?.key === key ? entry.op : undefined;
  };
  return {
    optimistic: (args) => {
      kept.delete(args.chatID);
      const op = optimistic(args);
      if (op !== undefined) {
        ops.set(args, op);
      }
      return op;
    },
    rollback: (args, op) => {
      ops.delete(args);
      if (keptOp(args, JSON.stringify(args)) !== undefined) {
        kept.delete(args.chatID);
      }
      rollback(args, op);
    },
    // reactive calls rollback before onError, so a failure it rolled back finds no op here.
    onError: (err, args) => {
      const key = JSON.stringify(args);
      const op = ops.get(args) ?? keptOp(args, key);
      ops.delete(args);
      if (op === undefined) {
        return;
      }
      kept.delete(args.chatID);
      if (err.code === STILL_APPLYING) {
        rollback(args, op);
      } else if (err.mayHaveRun === true) {
        kept.set(args.chatID, { key, op });
      }
    },
  };
}
