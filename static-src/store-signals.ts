// Per-entity streaming signal maps — generic registry for reactive per-ID signals that bypass the
// global reconcile loop.

import type { ToolCall } from "./types.js";
import { SignalMap, type Signal } from "@cplieger/reactive";
import { join } from "@cplieger/keyenc";
import { isToolDone } from "./tool-schema.js";

/** One per-entry streaming write: the open entry's accumulated text plus the growth this write
 *  carries, so a consumer can append `delta` instead of re-deriving the tail from an ever-longer
 *  `full`. INVARIANT: the pair is meaningful only under @cplieger/reactive's synchronous flush
 *  contract — a write re-runs every subscribed effect before the setter returns, so a consumer
 *  observes one value per delta with none skipped. */
interface EntrySignalValue {
  readonly full: string;
  readonly delta: string;
}

/** The STREAMING signal, one per OPEN entry, keyed `(turn, entryID)`: `openEntry` mints it,
 *  `applyDelta` writes it, `sealEntry` retires it. The entry's kind is on the entry, so text and
 *  thinking share one map — a subscriber addresses the entry it mounted and needs no second
 *  question about what is in it. */
export const entryTextSigs = new SignalMap<EntrySignalValue>();

/** The COARSE signal, one per `(turn, lane)`, a version bumped on every open, delta, seal and
 *  laned append in that lane. It is what a surface that is not the entry's own bubble subscribes
 *  to — the subagent tail, a delegate's detached page — in place of the whole chat's transcript
 *  version. */
export const laneSigs = new SignalMap<number>();

/** Per-(chat, turn, tool-call-id) signal. A tool call id is unique only within its turn, and a
 *  `tool_progress` frame arrives for whatever chat sent it — a background chat's data lands
 *  unconditionally and only the repaint is gated. */
export const toolCallSigs = new SignalMap<ToolCall>();

/** Key for `toolCallSigs`. Through keyenc rather than a template literal because a chat id is
 *  opaque hex while a tool call id is arbitrary text, so a separator the id may contain must not
 *  be able to shift the boundary. */
export function toolCallSigKey(chatID: string, turnID: string, toolID: string): string {
  return join(chatID, turnID, toolID);
}

/** A running call's folded value per chat, keyed `(turn, call)`, from its first applied
 *  `tool_progress` to its result, its turn's drop or its chat's exit (`store.ts`). A card's signal
 *  dies with its last card, and no read serves a running call's live state, so without this a
 *  card mounting later paints the bare create. */
const runningToolCalls = new Map<string, Map<string, ToolCall>>();

export function holdRunningToolCall(chatID: string, turnID: string, call: ToolCall): void {
  const calls = runningToolCalls.get(chatID) ?? new Map<string, ToolCall>();
  runningToolCalls.set(chatID, calls);
  calls.set(join(turnID, call.id), call);
}

export function runningToolCall(
  chatID: string,
  turnID: string,
  toolID: string,
): ToolCall | undefined {
  return runningToolCalls.get(chatID)?.get(join(turnID, toolID));
}

export function forgetRunningToolCall(chatID: string, turnID: string, toolID: string): void {
  const calls = runningToolCalls.get(chatID);
  calls?.delete(join(turnID, toolID));
  if (calls?.size === 0) {
    runningToolCalls.delete(chatID);
  }
}

export function forgetRunningToolCalls(chatID: string): void {
  runningToolCalls.delete(chatID);
}

/** One source's statement of a tool call's input. A create or result says what its copy lacks:
 *  `preview`, a page preview that may have dropped members (`has_full`, the bulk read restores
 *  them), and `cut`, cut strings no read restores (`truncated.input_bytes`: the disk's cut, or the
 *  boot snapshot's, which a page read replaces). A frame's input and the bulk read's are whole. */
export type ToolInputNote =
  | {
      readonly from: "create" | "result";
      readonly input: unknown;
      readonly preview: boolean;
      readonly cut: boolean;
    }
  | { readonly from: "frame" | "bulk"; readonly input: unknown };

/** A tool call's input as the store holds it, with what it lacks; whole when neither `preview`
 *  nor `cut`. `revised`: a frame or the call's result replaced the create's input. */
export interface ToolInputRecord {
  readonly input: unknown;
  readonly preview: boolean;
  readonly cut: boolean;
  readonly revised: boolean;
}

/** Per chat, keyed `(turn, call)`. Outlives the call's signal and running value, so a later read
 *  of the call's preview cannot present a whole input as the preview, or the preview as whole;
 *  dropped with the window (`store.ts` `clearEntrySignals`) or the chat. */
const toolInputs = new Map<string, Map<string, ToolInputRecord>>();

export function isWholeInput(r: ToolInputRecord): boolean {
  return !r.preview && !r.cut;
}

/** Merge one source's input into the call's record. A create never replaces a whole input or a
 *  revision; a frame always does; a result does unless it is partial over a whole revision; the
 *  bulk read only fills a preview, keeping its cut, since it serves the persisted bytes. */
export function noteToolInput(
  chatID: string,
  turnID: string,
  toolID: string,
  note: ToolInputNote,
): void {
  const key = join(turnID, toolID);
  const held = toolInputs.get(chatID)?.get(key);
  const next = mergeToolInput(held, note);
  if (next !== undefined && (held === undefined || !sameRecord(held, next))) {
    keepToolInput(chatID, key, next);
  }
}

function keepToolInput(chatID: string, key: string, rec: ToolInputRecord): void {
  const calls = toolInputs.get(chatID) ?? new Map<string, ToolInputRecord>();
  toolInputs.set(chatID, calls);
  calls.set(key, rec);
}

function mergeToolInput(
  held: ToolInputRecord | undefined,
  note: ToolInputNote,
): ToolInputRecord | undefined {
  switch (note.from) {
    case "frame":
      return { input: note.input, preview: false, cut: false, revised: true };
    case "bulk":
      return held?.preview === true ? { ...held, input: note.input, preview: false } : held;
    case "create":
      if (held !== undefined && (held.revised || isWholeInput(held))) {
        return held;
      }
      return { input: note.input, preview: note.preview, cut: note.cut, revised: false };
    case "result":
      if (held?.revised === true && isWholeInput(held) && (note.preview || note.cut)) {
        return held;
      }
      return { input: note.input, preview: note.preview, cut: note.cut, revised: true };
  }
}

/** By value: a re-read decodes a fresh input, and an unchanged record stays the same object, which
 *  is what a reader keys its one bulk read on (`permission.ts` `bindToolInput`). */
function sameRecord(a: ToolInputRecord, b: ToolInputRecord): boolean {
  return (
    a.preview === b.preview &&
    a.cut === b.cut &&
    a.revised === b.revised &&
    (a.input === b.input || JSON.stringify(a.input) === JSON.stringify(b.input))
  );
}

export function toolInputRecord(
  chatID: string,
  turnID: string,
  toolID: string,
): ToolInputRecord | undefined {
  return toolInputs.get(chatID)?.get(join(turnID, toolID));
}

/** The note a create or result's own marks make. */
export function inputNoteOf(
  from: "create" | "result",
  payload: {
    readonly input?: unknown;
    readonly has_full?: boolean;
    readonly truncated?: { readonly input_bytes?: number };
  },
): Extract<ToolInputNote, { readonly preview: boolean }> {
  return {
    from,
    input: payload.input,
    preview: payload.has_full === true,
    cut: payload.truncated?.input_bytes !== undefined,
  };
}

/** The call's record; a call no source noted (a boot snapshot row) is noted from its own marks
 *  first, so a later bulk read has a preview to fill. */
export function toolInputOf(chatID: string, turnID: string, call: ToolCall): ToolInputRecord {
  const held = toolInputRecord(chatID, turnID, call.id);
  if (held !== undefined) {
    return held;
  }
  const own = inputNoteOf("create", call);
  const rec = { input: call.input, preview: own.preview, cut: own.cut, revised: false };
  keepToolInput(chatID, join(turnID, call.id), rec);
  return rec;
}

export function forgetToolInput(chatID: string, turnID: string, toolID: string): void {
  const calls = toolInputs.get(chatID);
  calls?.delete(join(turnID, toolID));
  if (calls?.size === 0) {
    toolInputs.delete(chatID);
  }
}

export function forgetToolInputs(chatID: string): void {
  toolInputs.delete(chatID);
}

/** A mount seeds from the running value over `initial` (the entry's create) unless `initial`
 *  carries the call's result, which is the settled value. */
export function ensureToolCallSig(
  chatID: string,
  turnID: string,
  toolID: string,
  initial: ToolCall,
): Signal<ToolCall> {
  const running = runningToolCall(chatID, turnID, toolID);
  const seed = running !== undefined && !isToolDone(initial.status) ? running : initial;
  return toolCallSigs.ensure(toolCallSigKey(chatID, turnID, toolID), seed);
}

/** The current value of a tool call's signal, untracked, or undefined when no signal exists. For
 *  derivations that run inside someone ELSE's effect (the delegate footer sums its members on
 *  the invocation's ticks) — reading `.value` there would subscribe that effect to every member. */
export function peekToolCallSig(
  chatID: string,
  turnID: string,
  toolID: string,
): ToolCall | undefined {
  return toolCallSigs.get(toolCallSigKey(chatID, turnID, toolID))?.peek();
}

/** Key for the streaming signal. Both components are upstream text (an entry id is KAS's own
 *  record id), so the separator goes through keyenc. */
export function entryKey(turnID: string, entryID: string): string {
  return join(turnID, entryID);
}

/** Key for the coarse signal. The empty lane is the log's own agent, which is a VALUE rather
 *  than an absence, so it keys like any other. */
export function laneKey(turnID: string, lane: string): string {
  return join(turnID, lane);
}

/** Keys minted per turn across both maps, so a turn's disposal can clear its signals without
 *  enumerating them (SignalMap exposes no key walk). */
const sigKeysByTurn = new Map<string, { entries: Set<string>; lanes: Set<string> }>();

function keysFor(turnID: string): { entries: Set<string>; lanes: Set<string> } {
  let keys = sigKeysByTurn.get(turnID);
  if (keys === undefined) {
    keys = { entries: new Set(), lanes: new Set() };
    sigKeysByTurn.set(turnID, keys);
  }
  return keys;
}

/** Mint or fetch an open entry's streaming signal. `initial` is the text the entry arrived with,
 *  which is already on screen, so the pair carries no growth. */
export function ensureEntryTextSig(
  turnID: string,
  entryID: string,
  initial: string,
): Signal<EntrySignalValue> {
  const key = entryKey(turnID, entryID);
  keysFor(turnID).entries.add(key);
  return entryTextSigs.ensure(key, { full: initial, delta: "" });
}

/** The open entry's streaming signal, or undefined when nothing minted one. */
// deadset:ignore DS1102 -- test seam: observes the open entry streaming signals
export function entryTextSig(
  turnID: string,
  entryID: string,
): Signal<EntrySignalValue> | undefined {
  return entryTextSigs.get(entryKey(turnID, entryID));
}

/** Write one delta into an open entry's signal. Reports whether a cell EXISTS for the entry,
 *  which is a weaker fact than a subscriber: `openEntry` mints one per live stream and a mounted
 *  surface mints its own, so false means only that neither has happened yet. */
export function writeEntryText(
  turnID: string,
  entryID: string,
  full: string,
  delta: string,
): boolean {
  const sig = entryTextSigs.get(entryKey(turnID, entryID));
  if (sig === undefined) {
    return false;
  }
  sig.value = { full, delta };
  return true;
}

/** Retire one entry's streaming signal: the seal is the end of its growth. */
export function clearEntryTextSig(turnID: string, entryID: string): void {
  const key = entryKey(turnID, entryID);
  entryTextSigs.clear(key);
  sigKeysByTurn.get(turnID)?.entries.delete(key);
}

/** Subscribe to a lane's coarse signal. */
export function laneSig(turnID: string, lane: string): Signal<number> {
  const key = laneKey(turnID, lane);
  keysFor(turnID).lanes.add(key);
  return laneSigs.ensure(key, 0);
}

/** Bump a lane's coarse signal. Every open, delta, seal and laned append in the lane goes
 *  through here, so a lane subscriber needs no entry-id lookup. */
export function bumpLane(turnID: string, lane: string): void {
  const key = laneKey(turnID, lane);
  keysFor(turnID).lanes.add(key);
  const sig = laneSigs.ensure(key, 0);
  sig.value = sig.peek() + 1;
}

/** Drop every signal a turn minted, both maps. Without it a signal lives until the last chat
 *  closes, one entry per streamed entry, for the whole page's life. */
export function clearTurnSigs(turnID: string): void {
  const keys = sigKeysByTurn.get(turnID);
  if (keys === undefined) {
    return;
  }
  for (const k of keys.entries) {
    entryTextSigs.clear(k);
  }
  for (const k of keys.lanes) {
    laneSigs.clear(k);
  }
  sigKeysByTurn.delete(turnID);
}

/** Drop every streaming and lane signal between cases; production disposes per turn through
 *  `clearTurnSigs`. */
// deadset:ignore DS1102 -- test seam: resets the streaming and lane signals and the per-turn keys
export function clearAllEntrySigs(): void {
  entryTextSigs.clearAll();
  laneSigs.clearAll();
  sigKeysByTurn.clear();
}
