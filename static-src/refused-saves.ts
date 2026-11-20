// A background save (the composer's draft and attachment list) shows nothing when the server
// refuses it, so a reload would drop what it carried with no word. A refused save is held as
// unsaved input until a later save of its key starts; nothing sends it again.

import { signal } from "@cplieger/reactive";
import type { Action } from "@cplieger/reactive/actions";
import { subscribeByName } from "./actions/index.js";
import { holdUnsaved } from "./unsaved.js";

export interface RefusedSaves {
  /** Stop holding `key`'s save, for a key whose state the page no longer keeps. */
  forget(key: string): void;
  /** Stop watching, and hold nothing. */
  release(): void;
}

/** The noun each watched action's save is named by, by action name. */
const nouns = new Map<string, string>();

/** What a refused save of the action `name` carried ("message draft"), when it is watched. */
export function refusedSaveNoun(name: string): string | undefined {
  return nouns.get(name);
}

/**
 * Hold the page, as the unsaved input "an unsaved `noun`", while the last save of a key that
 * `action` started is one the server refused.
 */
export function holdRefusedSaves<A, R>(
  action: Action<A, R>,
  noun: string,
  keyOf: (args: A) => string,
): RefusedSaves {
  const held = signal<ReadonlySet<string>>(new Set());
  const update = (change: (s: Set<string>) => void): void => {
    const next = new Set(held.peek());
    change(next);
    held.value = next;
  };
  nouns.set(action.name, noun);
  const unwatch = subscribeByName(action.name, (instance) => {
    if (instance.sensitive === true) {
      return;
    }
    const key = keyOf(instance.args as A);
    if (instance.status === "pending") {
      update((s) => s.delete(key));
    } else if (instance.status === "error") {
      update((s) => s.add(key));
    }
  });
  const unhold = holdUnsaved(`an unsaved ${noun}`, () => held.value.size > 0);
  return {
    forget: (key) => {
      if (held.peek().has(key)) {
        update((s) => s.delete(key));
      }
    },
    release: () => {
      unwatch();
      unhold();
      nouns.delete(action.name);
      held.value = new Set();
    },
  };
}
