// Every statement about a chat's own turn, ordered by the server's revision, and the composer's `thinking` latch with
// the clock that stamps it. The state is this module's own, keyed by chat
// id, so no row write can carry, drop or forge it: only `store.ts` imports past the clock
// (`turn-liveness.node.test.ts`). Within one epoch the highest revision wins; a gap leaves every chat owed until a
// stated handshake, a page read after the gap or the chat's delete.

import { type Signal, signal, touch } from "@cplieger/reactive";

import type { BusyChat, LiveRev } from "./wire/types.gen.js";

let clock = 0;
/** The arrival stamp of the frame whose handler is running (`asOf`), else null. */
let applying: number | null = null;

/** A fresh stamp for the `thinking` latch: a frame's when the adapter receives it, a page read's when its GET starts. */
export function stamp(): number {
  return ++clock;
}

/** Run a frame's handler with every latch write it makes stamped `at`, the frame's arrival. */
export function asOf<T>(at: number, apply: () => T): T {
  const outer = applying;
  applying = at;
  try {
    return apply();
  } finally {
    applying = outer;
  }
}

/** The stamp a latch write made now carries: the running frame's arrival, else a fresh one. */
export function statementStamp(): number {
  return applying ?? stamp();
}

interface Winner {
  readonly n: number;
  readonly busy: boolean;
}

interface Latch {
  thinking: boolean;
  at: number;
}

/** The held epoch: the newest handshake's, or before one the first page's. */
let epoch: string | undefined;
/** The newest stated handshake's `busy_rev.n`: a chat with no winner was idle there. */
let floor = 0;
let gaps = 0;
/** Latch writes stamped before it are void: the newest gap's arrival. */
let line = 0;
const winners = new Map<string, Winner>();
const owedSet = new Set<string>();
const latches = new Map<string, Latch>();
/** Per chat, bumped on every change a reader of that chat can see. */
const moved = new Map<string, Signal<number>>();

function movedOf(id: string): Signal<number> {
  let m = moved.get(id);
  if (m === undefined) {
    m = signal(0);
    moved.set(id, m);
  }
  return m;
}

function winnerOf(id: string): Winner {
  return winners.get(id) ?? { n: floor, busy: false };
}

function snapshot(id: string): string {
  return `${String(winnerOf(id).busy)}|${String(owedSet.has(id))}|${String(latches.get(id)?.thinking === true)}`;
}

/** Apply one mutation of `id`'s state and notify its readers when what they read changed: the one door every mutation
 *  goes through. */
function write(id: string, apply: () => void): void {
  const before = snapshot(id);
  apply();
  if (snapshot(id) !== before) {
    movedOf(id).value++;
  }
}

/** Whether `rev` belongs to the held epoch, adopting it when none is held. */
function inEpoch(rev: LiveRev): boolean {
  epoch ??= rev.epoch;
  if (rev.epoch !== epoch) {
    return false;
  }
  return true;
}

/** Apply `{rev, busy}` to `id` by the max rule. */
function apply(id: string, busy: boolean, rev: LiveRev): void {
  if (!inEpoch(rev) || rev.n <= winnerOf(id).n) {
    return;
  }
  write(id, () => winners.set(id, { n: rev.n, busy }));
}

/** Owe every chat with a winner, a latch or a row in `rows` a restatement. */
function oweAll(rows: Iterable<string>): void {
  for (const id of new Set([...winners.keys(), ...latches.keys(), ...rows])) {
    write(id, () => owedSet.add(id));
  }
}

/** A `connected` frame. A new epoch drops every winner and obligation and is a gap for `rows`; a stated handshake then
 *  states every chat (each row of `busy`, every other idle at `busyRev`) and discharges every obligation. */
export function noteHandshake(
  stated: boolean,
  busy: readonly BusyChat[],
  busyRev: LiveRev,
  rows: Iterable<string>,
): void {
  if (epoch !== undefined && busyRev.epoch !== epoch) {
    for (const id of new Set([...winners.keys(), ...owedSet])) {
      write(id, () => {
        winners.delete(id);
        owedSet.delete(id);
      });
    }
    floor = 0;
    gaps++;
    oweAll(rows);
  }
  epoch = busyRev.epoch;
  if (!stated) {
    return;
  }
  const listed = new Map(busy.map((b) => [b.chat, b]));
  for (const id of new Set([...winners.keys(), ...owedSet, ...listed.keys()])) {
    const b = listed.get(id);
    write(id, () => {
      owedSet.delete(id);
      const said =
        b === undefined ? { n: busyRev.n, busy: false } : { n: b.live_rev.n, busy: b.live };
      if (said.n > winnerOf(id).n) {
        winners.set(id, said);
      }
    });
  }
  floor = Math.max(floor, busyRev.n);
}

/** A revisioned frame on `id` (`turn_opened` busy, `turn_idle` idle). It never discharges an obligation. */
export function noteRevision(id: string, busy: boolean, rev: LiveRev): void {
  apply(id, busy, rev);
}

/** The newest page's `live` on `id` at `rev`, from a GET that started at gap count `gap`: applied by the max rule, and
 *  it discharges `id` when no gap came after its start. */
export function notePage(id: string, live: boolean, rev: LiveRev, gap: number): void {
  if (!inEpoch(rev)) {
    return;
  }
  apply(id, live, rev);
  if (gap === gaps && owedSet.has(id)) {
    write(id, () => owedSet.delete(id));
  }
}

/** A gap in this tab's frame delivery at `at` (now when omitted): every chat with state or a row in `rows` is owed,
 *  and latch writes stamped before `at` are void. Answers the latch's void line, which never moves back. */
export function drawGap(rows: Iterable<string>, at = stamp()): number {
  gaps++;
  oweAll(rows);
  line = Math.max(line, at);
  return line;
}

/** How many gaps this tab has drawn: a page GET records it at its start. */
export function gapCount(): number {
  return gaps;
}

/** Whether `id`'s own turn is in flight: its winner says busy and no gap left it owed; a tracked read. */
export function isLive(id: string): boolean {
  touch(movedOf(id));
  return winnerOf(id).busy && !owedSet.has(id);
}

/** Whether a gap left `id` owed a restatement; a tracked read. */
export function owed(id: string): boolean {
  touch(movedOf(id));
  return owedSet.has(id);
}

/** Every chat owed a restatement, untracked. */
export function owedChats(): string[] {
  return [...owedSet];
}

/** Write `id`'s `thinking` stamped `at`. An older write than the one held, or a `true` stamped before the void line,
 *  changes nothing; a reaffirmation moves only the stamp. Answers whether the value changed. */
export function noteThinking(id: string, v: boolean, at: number): boolean {
  const held = latches.get(id);
  if ((held?.at ?? 0) > at || (v && at < line)) {
    return false;
  }
  const changed = (held?.thinking ?? false) !== v;
  write(id, () => latches.set(id, { thinking: v, at }));
  return changed;
}

/** `id`'s `thinking`; a tracked read. */
export function thinkingOf(id: string): boolean {
  touch(movedOf(id));
  return latches.get(id)?.thinking ?? false;
}

/** `id`'s `thinking`, untracked. */
export function latched(id: string): boolean {
  return latches.get(id)?.thinking ?? false;
}

/** Whether `id`'s `thinking` is latched and stamped before `at`. */
export function thinkingBefore(id: string, at: number): boolean {
  const l = latches.get(id);
  return l !== undefined && l.thinking && l.at < at;
}

/** Whether a statement stamped `at` may clear `id`'s `thinking`: no newer write latched it. */
export function thinkingOlderThan(id: string, at: number): boolean {
  return (latches.get(id)?.at ?? 0) < at;
}

/** `id`'s row left the store (a rollback or a hidden row): its latch goes, its winner and obligation stay. */
export function forgetRow(id: string): void {
  if (latches.has(id)) {
    write(id, () => latches.delete(id));
  }
}

/** Chat `id` was deleted: everything said of it goes, and its readers' signal is released. */
export function forgetChat(id: string): void {
  write(id, () => {
    winners.delete(id);
    owedSet.delete(id);
    latches.delete(id);
  });
  moved.delete(id);
}

/** Reset every chat's state, the epoch, the floor and the gaps, for tests that boot more than once. */
// deadset:ignore DS1102 -- test seam: resets every chat's winner, obligation and latch, the epoch and the gaps
export function _resetForTest(): void {
  if (import.meta.env.MODE !== "test") {
    throw new Error("turn-liveness: reset outside a test instance");
  }
  for (const m of moved.values()) {
    m.value++;
  }
  winners.clear();
  owedSet.clear();
  latches.clear();
  epoch = undefined;
  floor = 0;
  gaps = 0;
  line = 0;
}

/** A revision above the floor and every held winner, in the held epoch (else `test`): what a fixture's next statement
 *  carries. */
// deadset:ignore DS1102 -- test seam: reads the held epoch, the floor and the winners
export function _nextRevForTest(): LiveRev {
  return {
    epoch: epoch ?? "test",
    n: Math.max(floor, ...[...winners.values()].map((w) => w.n)) + 1,
  };
}

/** Seed what a fixture row states through the setters, as a fresh row: `thinking` latched now (clear when omitted),
 *  and the page's `live` at `rev`. */
// deadset:ignore DS1102 -- test seam: seeds a fixture row's page statement and latch
export function _seedForTest(
  id: string,
  seed: { readonly thinking?: boolean; readonly live: boolean; readonly rev: LiveRev },
): void {
  noteThinking(id, seed.thinking ?? false, stamp());
  notePage(id, seed.live, seed.rev, gaps);
}
