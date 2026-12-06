// Per-call and per-turn SILENCE: the wall clock at which this client last applied a frame for a tool call or for a
// chat's own turn, and the words a card states about it. OBSERVABILITY, NEVER A BOUND: it cancels and orders nothing,
// and reads NO entry `ts`. No per-call cancel either: ACP's cancel verb is turn-scoped.

import { signal, touch } from "@cplieger/reactive";
import { toolCallSigKey } from "./store-signals.js";

/** Past this much silence a card STATES the fact. Minutes, because the reader's
 *  question is whether a call is doing slow work or will never answer, and a
 *  threshold in seconds fires on every ordinary compile. */
export const SILENCE_THRESHOLD_MS = 120_000;

/** The marker is worded in whole MINUTES, so a coarser tick than the run card's own 1s clock costs
 *  nothing a reader can see. */
const SILENCE_TICK_MS = 15_000;

/** Keyed `toolCallSigKey(chat, call)`, as the card's signal is: a backend-authored tool call id is
 *  not unique across chats. */
const lastActivity = new Map<string, number>();

/** Keyed by chat id: a chat has at most one own turn open, and `turn_opened` restamps it. */
const lastTurnActivity = new Map<string, number>();
/** The turn each turn clock was seeded for, so a replacement turn never inherits its predecessor's stamp. */
const turnOfClock = new Map<string, string>();

/** Bumped by the ticker below. A reader inside an effect subscribes by reading
 *  it, which is what makes the marker APPEAR on a call that has gone quiet with
 *  no frame left to repaint its card. */
const tick = signal(0);

/** Bumped when a turn frame ends a silence past the threshold, so a turn line leaves on that frame rather than at the
 *  next tick. Only then: a bump per streamed chunk would rerun every reader per chunk. */
const turnSpoke = signal(0);

let timer: ReturnType<typeof setInterval> | undefined;

function tracked(): boolean {
  return lastActivity.size > 0 || lastTurnActivity.size > 0;
}

/** ONE interval for every tracked call and turn, and it exists only while at least one is
 *  tracked, so an idle transcript costs nothing. */
function ensureTicker(): void {
  if (timer !== undefined) {
    return;
  }
  timer = setInterval(() => {
    if (!tracked()) {
      stopTicker();
      return;
    }
    tick.value = tick.peek() + 1;
  }, SILENCE_TICK_MS);
}

function stopTicker(): void {
  if (timer === undefined) {
    return;
  }
  clearInterval(timer);
  timer = undefined;
}

function stopTickerIfIdle(): void {
  if (!tracked()) {
    stopTicker();
  }
}

/** Record that this client APPLIED a frame for a call: the live create, and every folded
 *  `tool_progress` (`store.ts` `applyToolProgress`). */
export function noteToolActivity(chatID: string, toolID: string, now = Date.now()): void {
  lastActivity.set(toolCallSigKey(chatID, toolID), now);
  ensureTicker();
}

/** How long this call has been silent, or undefined when this client has applied
 *  no frame for it at all. TRACKED: it reads the ticker, so a caller inside an
 *  effect repaints while the call stays quiet. */
export function silenceMsFor(chatID: string, toolID: string, now = Date.now()): number | undefined {
  // Subscribe-only read, through the library's own helper (`run-store.ts`'s
  // `liveRunsForChat` spells it the same way). Without it the marker could only
  // appear on a frame, which is exactly the frame a silent call does not send.
  touch(tick);
  const at = lastActivity.get(toolCallSigKey(chatID, toolID));
  return at === undefined ? undefined : now - at;
}

/** Start the chat's turn clock: `turn_opened`, which restamps any clock a still-open turn holds. */
export function startTurnSilence(chatID: string, now = Date.now()): void {
  const prev = lastTurnActivity.get(chatID);
  lastTurnActivity.set(chatID, now);
  ensureTicker();
  if (prev !== undefined && now - prev >= SILENCE_THRESHOLD_MS) {
    turnSpoke.value = turnSpoke.peek() + 1;
  }
}

/** Record that this client APPLIED a frame of the chat's own turn (`handlers/entries.ts`); a run step's frames are
 *  not the chat's. Restamps a running clock only, so a frame landing after the settling close (a background job's
 *  end) leaves no clock, and no ticker, behind. */
export function noteTurnActivity(chatID: string, now = Date.now()): void {
  if (lastTurnActivity.has(chatID)) {
    startTurnSilence(chatID, now);
  }
}

/** Start the chat's turn clock at a view's build of a running turn it did not watch open (a reload, a second device),
 *  so the figure is a lower bound. Never moves a held stamp, or every repaint would reset the count. */
export function seedTurnActivity(chatID: string, turnID: string, now = Date.now()): void {
  const held = turnOfClock.get(chatID);
  if (!lastTurnActivity.has(chatID) || (held !== undefined && held !== turnID)) {
    startTurnSilence(chatID, now);
  }
  turnOfClock.set(chatID, turnID);
}

/** Drop every turn clock: across a stream gap the server may have produced output this client never applied, so a
 *  held stamp would overstate the silence. The reconciled view's build seeds a fresh one. */
export function forgetAllTurnSilence(): void {
  lastTurnActivity.clear();
  turnOfClock.clear();
  stopTickerIfIdle();
}

/** How long the chat's own turn has been silent, or undefined when it holds no stamp. TRACKED, as `silenceMsFor`, and
 *  on a frame that ends a silence past the threshold. */
export function turnSilenceMsFor(chatID: string, now = Date.now()): number | undefined {
  touch(tick);
  touch(turnSpoke);
  const at = lastTurnActivity.get(chatID);
  return at === undefined ? undefined : now - at;
}

/** The silence in whole minutes, as both lines word it. */
export function silenceMinutes(ms: number): string {
  const mins = Math.max(1, Math.floor(ms / 60_000));
  return `${String(mins)} ${mins === 1 ? "minute" : "minutes"}`;
}

/** The marker's words: the FACT and never a verdict. A call doing slow work and
 *  one that will never answer read the same here, because this client cannot tell
 *  them apart and a guess would be wrong half the time. */
export function silenceLabel(ms: number): string {
  return `no output for ${silenceMinutes(ms)}`;
}

/** Stop tracking one call: its own settle, which is the one event that says no
 *  further frame is coming. */
export function forgetToolSilence(chatID: string, toolID: string): void {
  lastActivity.delete(toolCallSigKey(chatID, toolID));
  stopTickerIfIdle();
}

/** Stop tracking the chat's turn: its settling close, or the chat's delete. */
export function forgetTurnSilence(chatID: string): void {
  lastTurnActivity.delete(chatID);
  turnOfClock.delete(chatID);
  stopTickerIfIdle();
}

/** Drop every stamp and the ticker with them: full teardown, and the tests' own
 *  reset between cases. */
export function clearSilence(): void {
  lastActivity.clear();
  lastTurnActivity.clear();
  turnOfClock.clear();
  stopTicker();
}
