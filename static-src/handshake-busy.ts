// The client's one clock for statements about a chat's own turn, and what stated handshakes said, kept off the rows.
// A statement is valid when its stamp is at or after the void line a reconcile drew, and the newer valid statement
// wins.

import { signal, touch } from "@cplieger/reactive";

let clock = 0;
/** The arrival stamp of the frame whose handler is running (`asOf`), else null. */
let applying: number | null = null;

/** A fresh stamp: a frame's when the adapter receives it, a page read's when its GET starts. */
export function stamp(): number {
  return ++clock;
}

/** Run a frame's handler with every statement it makes stamped `at`, the frame's arrival. */
export function asOf<T>(at: number, apply: () => T): T {
  const outer = applying;
  applying = at;
  try {
    return apply();
  } finally {
    applying = outer;
  }
}

/** The stamp a statement made now carries: the running frame's arrival, else a fresh one. */
export function statementStamp(): number {
  return applying ?? stamp();
}

interface State {
  /** The chats the latest stated handshake named busy. */
  readonly busy: ReadonlySet<string>;
  /** That handshake's stamp; 0 before one. */
  readonly statedAt: number;
  /** Statements stamped before it are void. */
  readonly line: number;
}

const state = signal<State>({ busy: new Set(), statedAt: 0, line: 0 });
/** The latest `connected` frame's stamp. */
let connectedAt = 0;

/** A `connected` frame. A stated busy set states every chat's own turn, busy or not; an unstated one states nothing. */
export function noteHandshake(stated: boolean, ids: Iterable<string>): void {
  const at = statementStamp();
  connectedAt = at;
  if (stated) {
    state.value = { ...state.peek(), busy: new Set(ids), statedAt: at };
  }
}

/** A reconcile: void every statement older than the latest `connected` frame when `keepsConnection` (the
 *  SharedWorker hello run of that frame's connection, reaching the tab after it), else every statement older than
 *  now. Answers the line. */
export function voidBefore(keepsConnection = false): number {
  const line = keepsConnection && connectedAt > 0 ? connectedAt : stamp();
  if (line > state.peek().line) {
    state.value = { ...state.peek(), line };
  }
  return state.peek().line;
}

/** The void line; a tracked read. */
export function voidLine(): number {
  touch(state);
  return state.peek().line;
}

/** `id` was deleted, so no later row of the id inherits what the handshake said of it. */
export function forgetHandshakeChat(id: string): void {
  if (state.peek().busy.has(id)) {
    const busy = new Set(state.peek().busy);
    busy.delete(id);
    state.value = { ...state.peek(), busy };
  }
}

/** The latest stated handshake's word on `id`'s own turn and its stamp, or undefined when none is valid; a tracked
 *  read. */
export function handshakeStatement(
  id: string,
): { readonly busy: boolean; readonly at: number } | undefined {
  touch(state);
  const s = state.peek();
  return s.statedAt === 0 || s.statedAt < s.line
    ? undefined
    : { busy: s.busy.has(id), at: s.statedAt };
}

/** Whether a valid stated handshake named `id` busy; a tracked read. */
export function handshakeBusy(id: string): boolean {
  return handshakeStatement(id)?.busy === true;
}
