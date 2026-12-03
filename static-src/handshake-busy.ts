// What stated handshakes said about each chat's own turn, kept off the chat's row: the list rebuild, the boot snapshot
// and a reconcile replace or clear rows, and none of them is evidence about a turn. Each fact carries the epoch and
// the statement that made it, so only evidence newer than a fact moves it.

import { signal, touch } from "@cplieger/reactive";

import { versionMap } from "./subject-versions.js";

interface Fact {
  /** The stream epoch bound when the handshake stated it. */
  readonly epoch: string | null;
  /** The statement number (`handshakeMark`) that made it. */
  readonly statement: number;
}

const facts = signal<ReadonlyMap<string, Fact>>(new Map());
let statements = 0;

/** A `connected` frame. A stated busy set replaces every fact; an unstated one is no evidence and changes nothing. */
export function noteHandshake(stated: boolean, ids: Iterable<string>): void {
  if (!stated) {
    return;
  }
  statements++;
  const fact: Fact = { epoch: versionMap().epoch(), statement: statements };
  facts.value = new Map([...ids].map((id) => [id, fact]));
}

/** A full reconcile: a fact stated under another epoch speaks for a server state that is gone, whichever comes
 *  first, the reconcile or the new connection's handshake. */
export function reconcileHandshakeBusy(): void {
  const epoch = versionMap().epoch();
  const held = [...facts.peek()].filter(([, f]) => f.epoch === epoch);
  if (held.length !== facts.peek().size) {
    facts.value = new Map(held);
  }
}

/** The latest statement's number, for a read that settles a fact only when it began after that statement. */
export function handshakeMark(): number {
  return statements;
}

/** `id`'s own turn closed or the chat was deleted, or, with `since`, a newest-page read begun at mark `since` stated
 *  its liveness: the fact is over unless a later handshake stated it. */
export function settleHandshakeBusy(id: string, since = Infinity): void {
  const fact = facts.peek().get(id);
  if (fact === undefined || since < fact.statement) {
    return;
  }
  const next = new Map(facts.peek());
  next.delete(id);
  facts.value = next;
}

/** Whether the handshake named `id` busy and nothing has settled it since; a tracked read. */
export function handshakeBusy(id: string): boolean {
  touch(facts);
  return facts.peek().has(id);
}
