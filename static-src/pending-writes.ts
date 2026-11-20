// Writes this page holds queued (a debounce) or has sent with no answer yet. A reload cuts a
// request off mid-flight, and the unload hooks' sends do not outlive the page, so page-reload.ts
// sends the queued ones and waits for every answer before any reload. A leaf, so the senders can
// register without importing page-reload.ts's actions graph.

import { signal } from "@cplieger/reactive";

const unanswered = signal(0);
const flushes = new Set<() => void>();
const failures = new Set<() => void>();

/** `request`, counted as a write until it settles. An answer with `ok` false, other than a
 *  cancelled one, and a rejection other than an abort report a failed write. */
export async function sentWrite<T>(request: Promise<T>): Promise<T> {
  unanswered.value++;
  try {
    const answer = await request;
    if (refused(answer)) {
      writeFailed();
    }
    return answer;
  } catch (e) {
    if (!(e instanceof DOMException && e.name === "AbortError")) {
      writeFailed();
    }
    throw e;
  } finally {
    unanswered.value--;
  }
}

// A fetch Response, or reactive's fetch envelope, whose `code` "cancelled" is the caller's abort.
function refused(answer: unknown): boolean {
  if (typeof answer !== "object" || answer === null || !("ok" in answer) || answer.ok !== false) {
    return false;
  }
  return !("code" in answer && answer.code === "cancelled");
}

/** Report a write the server did not take, to every `onWriteFailed` listener. */
export function writeFailed(): void {
  for (const fn of [...failures]) {
    fn();
  }
}

/** Call `fn` on each failed write until the returned release runs. */
export function onWriteFailed(fn: () => void): () => void {
  failures.add(fn);
  return () => {
    failures.delete(fn);
  };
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
