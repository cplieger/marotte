// What the latest stated handshake said about each chat's own turn, kept off the chat's row: the list rebuild, the
// boot snapshot and a reconcile replace or clear rows, and none of them is evidence about a turn. Only the evidence
// below moves a fact.

import { signal, touch } from "@cplieger/reactive";

const busy = signal<ReadonlySet<string>>(new Set());
/** Whether the current connection's handshake stated its busy set; a reconcile keeps only a stated set. */
let statedOnThisConnection = false;

/** A `connected` frame: a stated busy set replaces every fact, an unstated one marks them as another connection's. */
export function noteHandshake(stated: boolean, ids: Iterable<string>): void {
  statedOnThisConnection = stated;
  if (stated) {
    busy.value = new Set(ids);
  }
}

/** A full reconcile: the facts go unless this connection's handshake stated them. */
export function reconcileHandshakeBusy(): void {
  if (!statedOnThisConnection && busy.peek().size > 0) {
    busy.value = new Set();
  }
}

/** `id`'s own turn closed, a newest-page read stated its liveness, or the chat was deleted: its fact is over. */
export function settleHandshakeBusy(id: string): void {
  if (busy.peek().has(id)) {
    const next = new Set(busy.peek());
    next.delete(id);
    busy.value = next;
  }
}

/** Whether the handshake named `id` busy and nothing has settled it since; a tracked read. */
export function handshakeBusy(id: string): boolean {
  touch(busy);
  return busy.peek().has(id);
}
