// Every statement about a chat's own turn, the composer's `thinking` latch, the one clock that stamps them and the
// void line a frame-delivery gap draws (redesign note "Bot turn liveness"). The state is this module's own, keyed by
// chat id, so no row write can carry, drop or forge it and no other module can name it: only `store.ts` imports past
// the clock (`turn-liveness.node.test.ts`). A statement is valid when its stamp is at or after the line; the newest
// valid one wins.

import { type Signal, signal, touch } from "@cplieger/reactive";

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

/** What one chat's row states: kept while the row is in the store (`forgetRow`). */
interface RowState {
  /** The newest page's `live`. */
  page?: Statement;
  /** Each resident turn's seat: the stamp of the frame or read that brought it in, open as of then. */
  readonly seats: Map<string, number>;
  /** The composer's latch and the stamp of its latest write. */
  thinking: boolean;
  thinkingAt: number;
}

interface Handshake {
  /** The chats the latest stated handshake named busy. */
  readonly busy: ReadonlySet<string>;
  /** That handshake's stamp; 0 before one. */
  readonly statedAt: number;
  /** Statements stamped before it are void. */
  readonly line: number;
}

const shared = signal<Handshake>({ busy: new Set(), statedAt: 0, line: 0 });
const rows = new Map<string, RowState>();
/** The newest frame statement per chat: an entry's busy, a settling close's or an idle edge's idle. Kept whether or not
 *  the chat has a row. */
const frames = new Map<string, Statement>();
/** Per chat, bumped on every change a reader of that chat can see. */
const moved = new Map<string, Signal<number>>();

function row(id: string): RowState {
  let r = rows.get(id);
  if (r === undefined) {
    r = { seats: new Map(), thinking: false, thinkingAt: 0 };
    rows.set(id, r);
  }
  return r;
}

function movedOf(id: string): Signal<number> {
  let m = moved.get(id);
  if (m === undefined) {
    m = signal(0);
    moved.set(id, m);
  }
  return m;
}

function notify(id: string): void {
  movedOf(id).value++;
}

/** The turns of a chat the Bot row counts seats for: its resident turns with no close. `store.ts` binds it, so the
 *  write snapshot reads the same set `botTurnLive` passes. */
let openTurnsOf: (id: string) => Iterable<string> = () => [];

/** Bind the open-turn set the write snapshot reads; `store.ts` binds its own, untracked. */
export function bindOpenTurns(of: (id: string) => Iterable<string>): void {
  openTurnsOf = of;
}

/** The newest valid statement on `id` among its frame's, its page's, the stated handshake's and the seats of
 *  `openTurns`, and which one it is; untracked. */
function newestOf(
  id: string,
  openTurns: Iterable<string>,
): { source: string; said: Statement } | undefined {
  const hs = shared.peek();
  const r = rows.get(id);
  let newest: { source: string; said: Statement } | undefined;
  const consider = (source: string, said: Statement | undefined): void => {
    if (
      said !== undefined &&
      said.at >= hs.line &&
      (newest === undefined || said.at > newest.said.at)
    ) {
      newest = { source, said };
    }
  };
  consider("frame", frames.get(id));
  consider("page", r?.page);
  if (hs.statedAt !== 0) {
    consider("handshake", { busy: hs.busy.has(id), at: hs.statedAt });
  }
  for (const turn of openTurns) {
    const at = r?.seats.get(turn);
    if (at !== undefined) {
      consider(`seat ${turn}`, { busy: true, at });
    }
  }
  return newest;
}

/** What `id`'s readers read, through their own computation: the Bot row's newest valid statement over the bound
 *  open turns (which one and what it says), the page's `live` as `pageSaysLive` reads it, and the latch. */
function snapshot(id: string): string {
  const newest = newestOf(id, openTurnsOf(id));
  const r = rows.get(id);
  const said = newest === undefined ? "none" : `${newest.source}:${String(newest.said.busy)}`;
  return `${said}|${String(r?.page?.busy === true)}|${String(r?.thinking === true)}`;
}

/** Apply one mutation of `id`'s statements or latch, and notify its readers when what they read changed: the one door
 *  every mutation goes through. */
function write(id: string, apply: () => void): void {
  const before = snapshot(id);
  apply();
  if (snapshot(id) !== before) {
    notify(id);
  }
}

/** A `connected` frame. A stated busy set states every chat's own turn, busy or not; an unstated one states nothing. */
export function noteHandshake(stated: boolean, ids: Iterable<string>): void {
  if (stated) {
    shared.value = { ...shared.peek(), busy: new Set(ids), statedAt: statementStamp() };
  }
}

/** A frame stating chat `id`'s own turn busy (an entry of it) or idle (its last close, the server's idle edge). */
export function noteFrame(id: string, busy: boolean): void {
  const at = statementStamp();
  if (at < shared.peek().line) {
    return;
  }
  const held = frames.get(id);
  if (held !== undefined && held.at > at) {
    return;
  }
  write(id, () => frames.set(id, { busy, at }));
}

/** The newest page's statement on `id`, stamped at its GET's start; `undefined` withdraws the page's own statement.
 *  A statement older than the one held changes nothing. */
export function notePage(id: string, busy: boolean | undefined, at: number): void {
  const r = row(id);
  const held = r.page;
  if (held !== undefined && held.at > at) {
    return;
  }
  write(id, () => {
    if (busy === undefined) {
      delete r.page;
    } else {
      r.page = { busy, at };
    }
  });
}

/** `turn` of `id` was seated by evidence stamped `at`; a seat only moves forward. */
export function noteSeat(id: string, turn: string, at: number): void {
  const r = row(id);
  if (at > (r.seats.get(turn) ?? 0)) {
    write(id, () => r.seats.set(turn, at));
  }
}

/** Write `id`'s `thinking` stamped `at`. An older write than the one held, or a `true` stamped before the line,
 *  changes nothing; a reaffirmation moves only the stamp; a `true` withdraws a page statement not newer than it.
 *  Answers whether the value changed. */
export function noteThinking(id: string, v: boolean, at: number): boolean {
  const r = row(id);
  if (r.thinkingAt > at || (v && at < shared.peek().line)) {
    return false;
  }
  r.thinkingAt = at;
  if (r.thinking === v) {
    return false;
  }
  write(id, () => {
    r.thinking = v;
    if (v && r.page !== undefined && r.page.at <= at) {
      delete r.page;
    }
  });
  return true;
}

/** `id`'s `thinking`; a tracked read. */
export function thinkingOf(id: string): boolean {
  touch(movedOf(id));
  return rows.get(id)?.thinking ?? false;
}

/** `id`'s `thinking`, untracked. */
export function latched(id: string): boolean {
  return rows.get(id)?.thinking ?? false;
}

/** Whether `id`'s `thinking` is latched and stamped before `at`. */
export function thinkingBefore(id: string, at: number): boolean {
  const r = rows.get(id);
  return r !== undefined && r.thinking && r.thinkingAt < at;
}

/** Whether a statement stamped `at` may clear `id`'s `thinking`: no newer write latched it. */
export function thinkingOlderThan(id: string, at: number): boolean {
  return (rows.get(id)?.thinkingAt ?? 0) < at;
}

/** A gap in this tab's frame delivery: every statement stamped before `at` (now when omitted) is void. Answers the
 *  line, which never moves back. */
export function drawGap(at = stamp()): number {
  if (at > shared.peek().line) {
    shared.value = { ...shared.peek(), line: at };
  }
  return shared.peek().line;
}

/** `turn` of `id` closed or left the window: its seat states nothing more. */
export function dropSeat(id: string, turn: string): void {
  const seats = rows.get(id)?.seats;
  if (seats?.has(turn) === true) {
    write(id, () => seats.delete(turn));
  }
}

/** `id`'s row left the store: what the row stated (its page, seats and latch) goes with it. */
export function forgetRow(id: string): void {
  if (rows.has(id)) {
    write(id, () => rows.delete(id));
  }
}

/** Chat `id` was deleted, so no later row of the id inherits what anything said of it. */
export function forgetChat(id: string): void {
  write(id, () => {
    rows.delete(id);
    frames.delete(id);
    if (shared.peek().busy.has(id)) {
      const busy = new Set(shared.peek().busy);
      busy.delete(id);
      shared.value = { ...shared.peek(), busy };
    }
  });
}

/** Whether a drawn gap voided every statement on chat `id`: something was said of its own turn, and none of it is
 *  valid now. A chat nothing was ever said of (a boot's) is not one. */
export function voidedByGap(id: string): boolean {
  const hs = shared.peek();
  const r = rows.get(id);
  const open = [...openTurnsOf(id)];
  const said: (number | undefined)[] = [
    frames.get(id)?.at,
    r?.page?.at,
    hs.statedAt === 0 ? undefined : hs.statedAt,
    ...open.map((turn) => r?.seats.get(turn)),
  ];
  return newestOf(id, open) === undefined && said.some((at) => at !== undefined && at < hs.line);
}

/** The newest valid statement on chat `id` among its frames', the stated handshake's, its page's and the seats of
 *  `openTurns`; a tracked read. */
export function newestStatement(id: string, openTurns: Iterable<string>): Statement | undefined {
  touch(shared);
  touch(movedOf(id));
  return newestOf(id, openTurns)?.said;
}

/** Whether `id`'s page statement says live, void or not: the chat dot's read (dev's gap rule); a tracked read. */
export function pageSaysLive(id: string): boolean {
  touch(movedOf(id));
  return rows.get(id)?.page?.busy === true;
}

/** Reset every statement, latch and the line, for tests that boot more than once. */
// deadset:ignore DS1102 -- test seam: resets every chat's statements and latch, the handshake and the void line
export function _resetForTest(): void {
  rows.clear();
  frames.clear();
  for (const m of moved.values()) {
    m.value++;
  }
  shared.value = { busy: new Set(), statedAt: 0, line: 0 };
}

/** `id`'s page statement, void or not: what a test reads where a row once held `turn_open`. */
// deadset:ignore DS1102 -- test seam: reads a chat's page statement
export function _pageForTest(id: string): boolean | undefined {
  return rows.get(id)?.page?.busy;
}

/** Replace what a fixture row states with `seed`, each stamped now: `thinking` latched, the page's `live`, each `open`
 *  turn seated. */
// deadset:ignore DS1102 -- test seam: seeds a fixture row's statements and latch
export function _seedForTest(
  id: string,
  seed: {
    readonly thinking?: boolean;
    readonly turnOpen?: boolean;
    readonly open?: readonly string[];
  },
): void {
  rows.delete(id);
  const r = row(id);
  const at = stamp();
  if (seed.thinking !== undefined) {
    r.thinking = seed.thinking;
    r.thinkingAt = at;
  }
  if (seed.turnOpen !== undefined) {
    r.page = { busy: seed.turnOpen, at };
  }
  for (const turn of seed.open ?? []) {
    r.seats.set(turn, at);
  }
  notify(id);
}
