// A background save (the composer's draft and attachment list) shows nothing when the server
// refuses it, so a reload would drop what it carried with no word. A refused save is held as
// unsaved input until a later save of its key starts, and a reload's flush sends it once more.

import { signal } from "@cplieger/reactive";
import type { Action } from "@cplieger/reactive/actions";
import { subscribeByName } from "./actions/index.js";
import { holdUnsaved } from "./unsaved.js";

export interface RefusedSaves {
  /** Send each held save again; one the server refuses again is held again. */
  resend(): void;
  /** Stop holding `key`'s save, for a key whose state the page no longer keeps. */
  forget(key: string): void;
  /** Stop watching, and hold nothing. */
  release(): void;
}

/**
 * Hold the page, as the unsaved input `owner`, while the last save of a key that `action` started
 * is one the server refused. Saves of one key must run in order (one scope), or an older one sent
 * again can land over a newer one.
 */
export function holdRefusedSaves<A, R>(
  action: Action<A, R>,
  owner: string,
  keyOf: (args: A) => string,
): RefusedSaves {
  const held = signal<ReadonlyMap<string, A>>(new Map());
  const update = (change: (m: Map<string, A>) => void): void => {
    const next = new Map(held.peek());
    change(next);
    held.value = next;
  };
  const unwatch = subscribeByName(action.name, (instance) => {
    if (instance.sensitive === true) {
      return;
    }
    const args = instance.args as A;
    if (instance.status === "pending") {
      update((m) => m.delete(keyOf(args)));
    } else if (instance.status === "error") {
      update((m) => m.set(keyOf(args), args));
    }
  });
  const unhold = holdUnsaved(owner, () => held.value.size > 0);
  return {
    resend: () => {
      for (const args of held.peek().values()) {
        void action.dispatch(args);
      }
    },
    forget: (key) => {
      if (held.peek().has(key)) {
        update((m) => m.delete(key));
      }
    },
    release: () => {
      unwatch();
      unhold();
      held.value = new Map();
    },
  };
}
