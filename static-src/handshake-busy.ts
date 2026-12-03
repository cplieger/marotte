// The client's one clock for statements about a chat's own turn, and what stated handshakes said, kept off the rows.
// A statement is valid when its stamp is at or after the void line a reconcile drew, and the newer valid statement
// wins (the ordering rule in redesign note "Bot turn liveness").

import { signal, touch } from "@cplieger/reactive";

import { versionMap } from "./subject-versions.js";

let clock = 0;

/** The next stamp, taken when a statement's evidence is produced: a frame or handshake at arrival, a page read when
 *  its GET starts. */
export function stamp(): number {
  return ++clock;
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
/** The latest `connected` frame's stamp and the stream epoch bound when it came. */
let connected: { readonly at: number; readonly epoch: string | null } = { at: 0, epoch: null };

/** A `connected` frame. A stated busy set states every chat's own turn, busy or not; an unstated one states nothing. */
export function noteHandshake(stated: boolean, ids: Iterable<string>): void {
  const at = stamp();
  connected = { at, epoch: versionMap().epoch() };
  if (stated) {
    state.value = { ...state.peek(), busy: new Set(ids), statedAt: at };
  }
}

/** A reconcile: void every statement older than the latest `connected` frame when that frame came under the epoch
 *  now bound, its connection's own handshake standing, and otherwise every statement older than now. Answers the
 *  line. */
export function voidBefore(): number {
  const line =
    connected.at > 0 && connected.epoch === versionMap().epoch() ? connected.at : stamp();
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
