// Writes this page holds queued (a debounce) or has sent with no answer yet. A reload cuts a
// request off mid-flight, and the unload hooks' sends do not outlive the page, so page-reload.ts
// sends the queued ones and waits for every answer before any reload. A leaf, so the senders can
// register without importing page-reload.ts's actions graph.

import { signal } from "@cplieger/reactive";

const unanswered = signal(0);
const flushes = new Set<() => void>();

/** `request`, counted as a write until it settles. Only a failure of an action declared effect
 *  "write" releases a pending reload (page-reload.ts); a write sent outside one, as the sign-in
 *  flows send theirs, shows its own outcome and is only waited for. */
export async function sentWrite<T>(request: Promise<T>): Promise<T> {
  unanswered.value++;
  try {
    return await request;
  } finally {
    unanswered.value--;
  }
}

/** How many writes sent through `sentWrite` have no answer yet. Reactive. */
export function writesUnanswered(): number {
  return unanswered.value;
}

/** Register `flush`, which sends now a write the page holds queued. Returns the release. */
export function onFlushWrites(flush: () => void): () => void {
  flushes.add(flush);
  return () => {
    flushes.delete(flush);
  };
}

/** Send every queued write now. */
export function flushWrites(): void {
  for (const flush of [...flushes]) {
    flush();
  }
}
