// Typed input only this page holds, by the surface holding it: a reload would drop it, so
// page-reload.ts drops no hold the person did not consent to. unsaved.node.test.ts keeps the list
// of surfaces total.

import { computed, signal, touch } from "@cplieger/reactive";

type TextField = HTMLInputElement | HTMLTextAreaElement;

/** One surface's held input. Compared by identity: two surfaces can share an owner name. */
export interface Hold {
  readonly owner: string;
  readonly isUnsaved: () => boolean;
  /** False once nothing can bring the hold's fields back to the page. */
  readonly alive: () => boolean;
}

const holds = signal<readonly Hold[]>([]);
// Bumped on every input and change event, so a predicate that reads a field's DOM value is asked
// again as the person types.
const typed = signal(0);
let listening = false;

const sameItems = <T>(a: readonly T[], b: readonly T[]): boolean =>
  a.length === b.length && a.every((x, i) => x === b[i]);

const held = computed<readonly Hold[]>(
  () => {
    touch(typed);
    return holds.value.filter((h) => h.isUnsaved());
  },
  { equals: sameItems },
);

const owners = computed<readonly string[]>(() => held.value.map((h) => h.owner), {
  equals: sameItems,
});

function register(hold: Hold): () => void {
  if (!listening) {
    listening = true;
    // A field that commits on change (a number box, a select) moves its owner's state then.
    for (const type of ["input", "change"]) {
      document.addEventListener(type, recheckUnsaved, { capture: true });
    }
  }
  // A repaint can drop a form without running its close path; its hold goes with the next one.
  holds.value = [...holds.peek().filter((h) => h.alive()), hold];
  return () => {
    if (holds.peek().includes(hold)) {
      holds.value = holds.peek().filter((h) => h !== hold);
    }
  };
}

/**
 * Hold the page while `isUnsaved()` is true. `owner` is what the discard dialog names ("unsaved
 * edits to a.txt"). The predicate is asked again when a signal it reads changes, on every input
 * and change event, and on `recheckUnsaved()`. Returns the release, for the surface's close; a
 * second call is a no-op.
 */
export function holdUnsaved(owner: string, isUnsaved: () => boolean): () => void {
  return register({ owner, isUnsaved, alive: () => true });
}

/**
 * Hold the page while any of `fields` is on the page and differs from the value it has now, for a
 * form whose text is sent only on submit. Call it once the fields hold their opening values. The
 * hold ends with the release, or once the fields are collected.
 */
export function holdFields(owner: string, fields: readonly TextField[]): () => void {
  // Weak, so a form dropped without its close path is collected and its hold goes with it.
  const refs = fields.map((f) => [new WeakRef(f), f.value] as const);
  return register({
    owner,
    isUnsaved: () =>
      refs.some(([ref, opened]) => {
        const f = ref.deref();
        return f !== undefined && f.isConnected && f.value !== opened;
      }),
    alive: () => refs.some(([ref]) => ref.deref() !== undefined),
  });
}

/**
 * Hold the page while `root` is on the page and `isUnsaved()` is true, for a form with no close
 * path of its own. Put `root` on the page in the task that calls this, or before it. The hold ends
 * once `root` has left the page.
 */
export function holdOnPage(owner: string, root: Element, isUnsaved: () => boolean): void {
  // Ended by presence, not collection: the caller's predicate can keep `root` reachable.
  let shown = false;
  let left = false;
  const onPage = (): boolean => {
    if (root.isConnected) {
      shown = true;
    } else if (shown) {
      left = true;
    }
    return !left && root.isConnected;
  };
  register({
    owner,
    isUnsaved: () => onPage() && isUnsaved(),
    alive: () => onPage() || !shown,
  });
  queueMicrotask(onPage);
}

/** Ask every predicate again, for a field changed by code or removed from the page, which fires
 *  no input event. Drops the holds that have ended. */
export function recheckUnsaved(): void {
  const held = holds.peek();
  if (!held.every((h) => h.alive())) {
    holds.value = held.filter((h) => h.alive());
  }
  typed.value++;
}

/** The holds holding input now, in the order they registered. Reactive. */
export function unsavedHolds(): readonly Hold[] {
  return held.value;
}

/** The owners holding input now, in the order they registered. Reactive. */
export function unsavedOwners(): readonly string[] {
  return owners.value;
}

// deadset:ignore DS1102 -- test seam: drops every registered hold
export function _resetForTest(): void {
  holds.value = [];
}
