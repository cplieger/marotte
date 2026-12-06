// Liveness statements for fixtures, each at a revision above every one stated or minted before, in the held epoch:
// what the server's frames and pages would carry.
import { _nextRevForTest, gapCount, noteHandshake, noteRevision } from "../turn-liveness.js";
import type { LiveRev } from "../wire/types.gen.js";

let last = 0;

/** A revision above every one this tab has seen and every one this helper minted. */
export function nextRev(): LiveRev {
  const held = _nextRevForTest();
  last = Math.max(held.n, last + 1);
  return { epoch: held.epoch, n: last };
}

/** The revision and gap count of a page read now: `setTurnOpen(id, live, ...newerPage())`. */
export function newerPage(): readonly [LiveRev, number] {
  return [nextRev(), gapCount()];
}

/** A `connected` handshake naming `busy` busy, every other chat idle when `stated`. */
export function handshake(busy: readonly string[], stated = true): void {
  const rows = busy.map((chat) => ({ chat, live: true, live_rev: nextRev() }));
  noteHandshake(stated, rows, nextRev(), []);
}

/** The registry's `turn_opened` (busy) or `turn_idle` (idle) for `id`. */
export function stateLive(id: string, busy: boolean): void {
  noteRevision(id, busy, nextRev());
}
