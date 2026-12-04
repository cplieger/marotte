// The client's one clock for statements about a chat's own turn, the statements kept off the rows (stated
// handshakes and frames, by chat id whether or not the chat has a row), and the void line a frame-delivery gap
// draws. A statement is valid when its stamp is at or after the line; the newest valid one wins.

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

/** One statement about a chat's own turn. */
export interface Statement {
  readonly busy: boolean;
  readonly at: number;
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
/** The newest frame statement per chat id. A stamp that moves with no change of `busy` is written in place: every
 *  reader comparing it is notified by the other statement's own write. */
const frames = new Map<string, { busy: boolean; at: number }>();
const framesMoved = signal(0);

/** A `connected` frame. A stated busy set states every chat's own turn, busy or not; an unstated one states nothing. */
export function noteHandshake(stated: boolean, ids: Iterable<string>): void {
  if (stated) {
    state.value = { ...state.peek(), busy: new Set(ids), statedAt: statementStamp() };
  }
}

/** A frame stating `id`'s own turn busy (an entry of it) or idle (its last close, the server's idle edge). */
export function noteFrame(id: string, busy: boolean): void {
  const at = statementStamp();
  if (at < state.peek().line) {
    return;
  }
  const held = frames.get(id);
  if (held !== undefined && held.at > at) {
    return;
  }
  if (held?.busy === busy) {
    held.at = at;
    return;
  }
  frames.set(id, { busy, at });
  framesMoved.value++;
}

/** A gap in this tab's frame delivery: every statement stamped before `at` (now when omitted) is void. Answers the
 *  line, which never moves back. */
export function drawGap(at = stamp()): number {
  if (at > state.peek().line) {
    state.value = { ...state.peek(), line: at };
  }
  return state.peek().line;
}

/** The void line; a tracked read. */
export function voidLine(): number {
  touch(state);
  return state.peek().line;
}

/** `id` was deleted, so no later row of the id inherits what was said of it. */
export function forgetChat(id: string): void {
  if (frames.delete(id)) {
    framesMoved.value++;
  }
  if (state.peek().busy.has(id)) {
    const busy = new Set(state.peek().busy);
    busy.delete(id);
    state.value = { ...state.peek(), busy };
  }
}

/** The valid stated handshake's word on `id`, or undefined; a tracked read. */
export function handshakeStatement(id: string): Statement | undefined {
  touch(state);
  const s = state.peek();
  return s.statedAt === 0 || s.statedAt < s.line
    ? undefined
    : { busy: s.busy.has(id), at: s.statedAt };
}

/** The valid newest frame statement on `id`, or undefined; a tracked read. */
export function frameStatement(id: string): Statement | undefined {
  touch(state);
  touch(framesMoved);
  const held = frames.get(id);
  return held === undefined || held.at < state.peek().line
    ? undefined
    : { busy: held.busy, at: held.at };
}

/** Reset the clock-free state, for tests that boot more than once. */
// deadset:ignore DS1102 -- test seam: resets the handshake, frame statements and void line
export function _resetForTest(): void {
  frames.clear();
  framesMoved.value++;
  state.value = { busy: new Set(), statedAt: 0, line: 0 };
}
