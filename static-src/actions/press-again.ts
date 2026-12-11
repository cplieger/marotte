import { newIdempotencyKey } from "@cplieger/reactive/fetch";
import { REPLAY_WINDOW_MS, type ActionErrorLike } from "./index.js";

/** The key and hooks of a keyed create whose form shows its own failure (`error: false`), so no
 *  notification offers Retry: a press whose args equal a press that may have run, inside that
 *  press's replay window, is sent under its key, and the server replays that copy's answer instead
 *  of creating again. A success, a refusal or changed args mint a new key. Spread one per action. */
export function pressAgainReplays<TArgs>(): {
  idempotencyKey: (args: TArgs) => string;
  onSuccess: (result: unknown, args: TArgs) => void;
  onError: (err: ActionErrorLike, args: TArgs) => void;
} {
  const sent = new Map<string, { readonly key: string; readonly until: number }>();
  return {
    idempotencyKey: (args) => {
      const now = Date.now();
      for (const [id, s] of sent) {
        if (s.until <= now) {
          sent.delete(id);
        }
      }
      const id = JSON.stringify(args);
      const prior = sent.get(id);
      if (prior !== undefined) {
        return prior.key;
      }
      // Counted from before the first send, as the server's window starts after it arrives.
      const key = newIdempotencyKey();
      sent.set(id, { key, until: now + REPLAY_WINDOW_MS });
      return key;
    },
    onSuccess: (_result, args) => {
      sent.delete(JSON.stringify(args));
    },
    onError: (err, args) => {
      if (err.mayHaveRun !== true) {
        sent.delete(JSON.stringify(args));
      }
    },
  };
}
