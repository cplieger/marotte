// Client-side session store. Sessions are an ordered keyed collection; the TURNS a session holds
// are not, because a turn's entries carry per-entry and per-lane streaming signals
// (store-signals.ts) that are finer-grained than a per-chat version signal.

import {
  drawGap,
  forgetChat,
  forgetRow,
  gapCount,
  isLive,
  latched,
  noteHandshake,
  notePage,
  noteRevision,
  noteThinking,
  owed,
  owedChats,
  statementStamp,
  thinkingBefore as latchedBefore,
  thinkingOf,
  thinkingOlderThan as latchOlderThan,
} from "./turn-liveness.js";
import type {
  Session,
  ChatHeader,
  Entry,
  EntryToolCall,
  EntryToolResult,
  OpenEntry,
  ToolProgressPayload,
  TurnState,
  Usage,
  ToolCall,
  CodeReference,
  PendingSteer,
  ToolStatus,
} from "./types.js";
// From the generated wire rather than turns.ts, for one spelling of the enum.
import type { BusyChat, LiveRev, RefusalInfo, RunView, TurnOutcome } from "./wire/types.gen.js";
import type { ClassifiedRunStatus } from "./run-status.js";
// turns.ts is a pure leaf that reaches nothing here, so this edge is one-way.
import { IDLE_RUN, newerRun, runLive } from "./run-order.js";
import { payloadOf } from "./turns.js";
import { inFrameBatch, onBatchClose } from "./frame-dispatch.js";
import { touchTurn } from "./turn-revision.js";
import {
  foldSteerFrame,
  retireSettledSteers,
  steerEntrySettles,
  type SteerFrame,
} from "./steer-rows.js";
import { callIDOfToolResult, toolResultID } from "./entry-ids.js";
import { jobEndFor, jobPaintStatus } from "./job-state.js";
import { deltaIsRedelivery, openIsRedelivery, sealIsRedelivery } from "./open-tails.js";
import { interactionFact } from "./interaction.js";
import { severityOf } from "./turn-severity.js";
import {
  signal,
  computed,
  createCollection,
  batch,
  touch,
  SignalMap,
  type Signal,
} from "@cplieger/reactive";
import { forgetView, viewStale } from "./view-freshness.js";
import {
  bumpLane,
  clearEntryTextSig,
  clearTurnSigs,
  ensureEntryTextSig,
  peekToolCallSig,
  toolCallSigs,
  holdRunningToolCall,
  runningToolCall,
  forgetRunningToolCall,
  forgetRunningToolCalls,
  noteToolInput,
  toolInputRecord,
  inputNoteOf,
  forgetToolInput,
  forgetToolInputs,
  toolCallSigKey,
  writeEntryText,
} from "./store-signals.js";
import { forgetToolSilence, noteToolActivity } from "./silence.js";
import {
  releaseWorkflowTakeUps,
  settleWorkflowMessages,
  turnsInOrder,
} from "./workflow-delivery.js";

// One version signal per chat, so a background chat's stream cannot repaint the visible transcript.
// Every bump carries a RenderCause, declared at the branch that knows what changed; causes merge
// upward per chat until the flush.
const messagesVersionSigs = new SignalMap<number>();

/** What a version bump was FOR — what the renderer may skip. */
export type RenderCause = "chunk" | "tool" | "fact" | "shape" | "load";

/** `load` outranks `shape`: shape's work is contained in load's, while load's REPLAY statement
 *  is not recoverable from the array, so dropping it would animate every row of a reopened
 *  conversation. */
const CAUSE_RANK: Record<RenderCause, number> = {
  chunk: 0,
  tool: 1,
  fact: 2,
  shape: 3,
  load: 4,
};

/** The per-chat cause accumulator. `turnID` survives only while every merged cause is `tool` for
 *  ONE turn — the keyed-update address; two turns escalate to shape. */
const pendingCause = new Map<string, { cause: RenderCause; turnID?: string }>();

/** The cause the chat's CURRENT version was flushed with. Renderer-only read. */
const flushedCause = new Map<string, { cause: RenderCause; turnID?: string }>();

function mergeCause(chatID: string, cause: RenderCause, turnID?: string): void {
  const cur = pendingCause.get(chatID);
  if (cur === undefined) {
    pendingCause.set(chatID, turnID !== undefined ? { cause, turnID } : { cause });
    return;
  }
  if (cause === "tool" && cur.cause === "tool") {
    // Different turns escalate: one keyed update cannot refresh two of them.
    if (cur.turnID !== turnID) {
      pendingCause.set(chatID, { cause: "shape" });
    }
    return;
  }
  if (CAUSE_RANK[cause] > CAUSE_RANK[cur.cause]) {
    pendingCause.set(chatID, turnID !== undefined ? { cause, turnID } : { cause });
  }
}

/** THIS chat's transcript version. A tracked read subscribes to this chat's transcript changes
 *  and nothing else's. */
export function messagesVersionOf(chatID: string): Signal<number> {
  return messagesVersionSigs.ensure(chatID, 0);
}

/** The cause the current version was bumped for; `paint()` reads it untracked right after the
 *  version. A chat switch or an absent record reads as `shape`, the full pass. */
export function renderCauseOf(chatID: string): { cause: RenderCause; turnID?: string } {
  return flushedCause.get(chatID) ?? { cause: "shape" };
}

/** The SYNC path paints the MERGED cause and clears it, so a pending chunk flush never inherits a
 *  later shape. */
function flushCause(chatID: string): void {
  const merged = pendingCause.get(chatID);
  if (merged === undefined) {
    return;
  }
  pendingCause.delete(chatID);
  messagesScheduled.delete(chatID);
  flushedCause.set(chatID, merged);
  const sig = messagesVersionSigs.ensure(chatID, 0);
  sig.value = sig.peek() + 1;
}

/** Bump `chatID`'s transcript version synchronously. List-shape writers use this, in and out of
 *  module; per-delta paths go through `scheduleMessages`. The split is real: a message arriving
 *  must be in the DOM before the frame it was announced in, while a tick's worth of deltas
 *  should collapse into one repaint. */
export function bumpMessages(chatID: string, cause: RenderCause = "shape"): void {
  mergeCause(chatID, cause);
  if (!inFrameBatch()) {
    flushCause(chatID);
  }
}

/** `removeChat` deletes its id here, so a pending flush cannot re-mint the version signal it just
 *  cleared. */
const messagesScheduled = new Set<string>();

/** Coalesce one chat's per-delta bumps into a single repaint per microtask. */
function scheduleMessages(chatID: string, cause: RenderCause, turnID?: string): void {
  mergeCause(chatID, cause, turnID);
  if (inFrameBatch() || messagesScheduled.has(chatID)) {
    return;
  }
  messagesScheduled.add(chatID);
  queueMicrotask(() => {
    if (messagesScheduled.delete(chatID)) {
      flushCause(chatID);
    }
  });
}

// A frame batch defers both bumps to its close, so its one pass paints the merged cause: a chunk
// flushed after a shape would otherwise overwrite `flushedCause` and skip the shape's work.
onBatchClose(() => {
  for (const chatID of [...pendingCause.keys()]) {
    flushCause(chatID);
  }
});

/** The cause an entry's arrival earns, from its LANE alone. */
function entryCause(lane: string | undefined): RenderCause {
  return (lane ?? "") === "" ? "shape" : "chunk";
}

export const MODEL_CONTEXT_SIZES = new Map<string, number>();

export function parseContextSize(description: string): number | undefined {
  const m = /(\d+)\s*[Kk]\s*context/i.exec(description);
  if (m?.[1] !== undefined) {
    return parseInt(m[1], 10) * 1_000;
  }
  const m2 = /(\d+)\s*[Mm]\s*context/i.exec(description);
  if (m2?.[1] !== undefined) {
    return parseInt(m2[1], 10) * 1_000_000;
  }
  if (/\b1M\b/.test(description)) {
    return 1_000_000;
  }
  return undefined;
}

/** Structure ops fire `sessions.ids`; per-session field writes fire `signalFor(id)`. Module-private:
 *  consumers go through the typed accessors below and the `activeSession` computed. */
const sessions = createCollection<Session>((s) => s.id);
// Two chat pointers, equal except in a chat switch's gap and while a non-chat tab shows after a
// closed chat. ACTIVE is the chat the reader is on (a switch's gesture moves it); PAINTED is the
// chat whose transcript is mounted (its activation moves it). Code acting for the reader (send,
// cancel, steers, attachments, the composer) reads the active chat; code reading or writing the
// transcript's DOM reads the painted chat. Mixing them sends to one chat while showing another.
const activeId = signal("");
const paintedId = signal("");
/** Active session, tracking the active id AND the active session's signal, so subscribers
 *  re-render only when that session or which session is active changes. */
export const activeSession = computed<Session | undefined>(() => {
  touch(sessions.ids); // also re-derive on structural changes (add/remove/setAll)
  const id = activeId.value;
  return id === "" ? undefined : sessions.signalFor(id)?.value;
});

export function getSessions(): Session[] {
  return sessions.items();
}
export function getActiveId(): string {
  return activeId.peek();
}
/** The active chat id as a TRACKED read; `getActiveId` is the untracked peek. */
export function watchActiveId(): string {
  return activeId.value;
}
export function getActive(): Session | undefined {
  const id = activeId.peek();
  return id === "" ? undefined : sessions.get(id);
}
export function getPaintedId(): string {
  return paintedId.peek();
}
/** The painted chat id as a TRACKED read; `getPaintedId` is the untracked peek. */
export function watchPaintedId(): string {
  return paintedId.value;
}
export function getPainted(): Session | undefined {
  const id = paintedId.peek();
  return id === "" ? undefined : sessions.get(id);
}
export function get(id: string): Session | undefined {
  return sessions.get(id);
}

/** The chat the store holds on ACP session `acpSessionID`, current or prior, undefined when it holds none. */
export function chatOnSession(acpSessionID: string): Session | undefined {
  return acpSessionID === ""
    ? undefined
    : sessions
        .items()
        .find(
          (s) =>
            s.acp_session_id === acpSessionID ||
            s.prior_acp_session_ids?.includes(acpSessionID) === true,
        );
}

/** One chat's session as a TRACKED read: re-runs on THIS session's field changes and on the
 *  session set's structure changing, never on another session's field churn. */
export function watchSession(id: string): Session | undefined {
  touch(sessions.ids);
  return sessions.signalFor(id)?.value;
}

/** Whether `chatID`'s log already holds a turn this client's prompt opened. */
export function hasMessage(chatID: string, messageID: string): boolean {
  const s = sessions.get(chatID);
  if (s === undefined) {
    return false;
  }
  for (const state of s.turns.values()) {
    const first = state.entries[0];
    if (first !== undefined && payloadOf(first, "turn_open")?.prompt?.id === messageID) {
      return true;
    }
  }
  return false;
}

/** Whether the chat's run order holds a message under this id: the acceptance test for a send whose
 *  answer was lost, which the server keys by that id. */
export function hasQueued(chatID: string, messageID: string): boolean {
  return sessions.get(chatID)?.run?.entries.some((e) => e.id === messageID) ?? false;
}

/** Holds an answer's `run` for `chatID` by the version rule (`newerRun`). */
export function applyRun(chatID: string, run: RunView | undefined): void {
  const before = sessions.get(chatID);
  if (run === undefined || before === undefined) {
    return;
  }
  sessions.update(chatID, (s) => {
    const next = newerRun(s.run, run);
    return next === s.run ? s : { ...s, run: next };
  });
  repaintOnRunLive(chatID, before.run);
}

/** The transcript's cards read `sessionBusy` (Rewind's state), so a run order whose liveness flipped repaints them. */
function repaintOnRunLive(chatID: string, before: RunView | undefined): void {
  const after = sessions.get(chatID)?.run;
  if (runLive(before ?? IDLE_RUN) !== runLive(after ?? IDLE_RUN)) {
    scheduleMessages(chatID, "fact");
  }
}

export function setSessions(v: Session[]): void {
  const kept = new Set(v.map((s) => s.id));
  const held = new Set(sessions.ids.peek());
  batch(() => {
    for (const id of held) {
      if (!kept.has(id)) {
        // A row that leaves takes its latch; what the server said of the chat stays until its delete.
        forgetRow(id);
      }
    }
    sessions.setAll(v);
  });
  // The list is the chat's membership: a chat it does not name holds no pending progress, whether
  // its row just left or never arrived.
  for (const id of [...heldProgress.keys(), ...held]) {
    if (!kept.has(id)) {
      dropPendingProgress(id);
    }
  }
  for (const id of kept) {
    if (!held.has(id)) {
      rereadIfOwed(id);
    }
  }
}

export function setActive(id: string): void {
  if (activeId.peek() === id) {
    return;
  }
  activeId.value = id;
  stampActivity(id);
}

/** Move the painted chat; the messages renderer repaints `#messages` for it. */
export function setPainted(id: string): void {
  if (paintedId.peek() === id) {
    return;
  }
  paintedId.value = id;
  stampActivity(id);
}

// The sweep evicts the message window of a chat nobody can be reading. The session ROW survives
// with its header data, and `residency` is what makes the next activation refetch instead of
// trusting the hole.

/** How often the sweep looks for idle chats. */
export const EVICT_SWEEP_MS = 5 * 60 * 1000;
/** How long a chat must sit without activity before its window is evictable. */
export const EVICT_IDLE_MS = 30 * 60 * 1000;

/** A side table rather than a Session field so a per-chunk stamp never churns the session signal; a
 *  chat with NO entry is treated as active. */
const lastActivity = new Map<string, number>();

function stampActivity(chatID: string): void {
  if (chatID !== "") {
    lastActivity.set(chatID, Date.now());
  }
}

/** Externally-owned reasons a chat must not be evicted, registered by the composition root so
 *  this module stays a leaf (importing tabs.ts or run-store.ts here would invert the dependency
 *  direction). Nothing registered means no external exemption. */
const evictionExemptions: ((chatID: string) => boolean)[] = [];

/** Register one exemption predicate. Returns its unregister. */
export function registerEvictionExemption(fn: (chatID: string) => boolean): () => void {
  evictionExemptions.push(fn);
  return () => {
    const i = evictionExemptions.indexOf(fn);
    if (i >= 0) {
      evictionExemptions.splice(i, 1);
    }
  };
}

/** Five exemptions, each alone decisive: the active or painted chat, a busy chat, a chat with an
 *  EXECUTING run, a parked view, and an open subagent tab projecting the chat. */
function evictable(s: Session, now: number): boolean {
  if (s.turn_order.length === 0) {
    return false; // nothing resident to reclaim
  }
  if (s.id === activeId.peek() || s.id === paintedId.peek()) {
    return false; // the reader's chat, or the mounted one
  }
  if (latched(s.id)) {
    return false; // busy: a live turn is streaming into this window
  }
  const at = lastActivity.get(s.id);
  if (at === undefined || now - at < EVICT_IDLE_MS) {
    return false; // recently active, or never observed — err toward keeping
  }
  return !evictionExemptions.some((fn) => fn(s.id));
}

function sweepEvictions(): void {
  // A hidden tab's clock keeps running but nothing is reclaimed until the reader returns: eviction
  // is for THEIR memory, and a wake-up burst of refetches is the cost avoided. The capability read
  // only skips on a positive "hidden"; a document-less runtime sweeps.
  const hidden = (globalThis as { readonly document?: { readonly hidden?: boolean } }).document
    ?.hidden;
  if (hidden === true) {
    return;
  }
  const now = Date.now();
  for (const s of getSessions()) {
    if (evictable(s, now)) {
      evictChatMessages(s.id);
    }
  }
}

let evictTimer: ReturnType<typeof setInterval> | undefined;

/** Start the sweep. Idempotent; the composition root calls it at boot. */
export function startEvictionSweep(): void {
  evictTimer ??= setInterval(sweepEvictions, EVICT_SWEEP_MS);
}

/** Stop the sweep (tests and symmetric teardown). */
export function stopEvictionSweep(): void {
  if (evictTimer !== undefined) {
    clearInterval(evictTimer);
    evictTimer = undefined;
  }
}

/** Whether older turns exist, for a window whose LEFT EDGE the server has not spoken about: the
 *  record's turn count against what is resident. */
export function derivedHasMore(turnCount: number, residentCount: number): boolean {
  return turnCount > residentCount;
}

/** Covers a chat leaving WHOLE (removal, eviction), where no reconcile ever runs for background
 *  rows, and the turns a newest page drops from the window; the renderer's own dispose covers rows
 *  that unmount, but not the input records, which outlive the signals. */
export function clearEntrySignals(chatID: string, turns: ReadonlyMap<string, TurnState>): void {
  for (const [turnID, state] of turns) {
    clearTurnSigs(turnID);
    for (const e of state.entries) {
      const call = payloadOf(e, "tool_call");
      if (call !== undefined) {
        toolCallSigs.clear(toolCallSigKey(chatID, turnID, call.id));
        forgetRunningToolCall(chatID, turnID, call.id);
        forgetToolInput(chatID, turnID, call.id);
        forgetToolSilence(chatID, call.id);
      }
    }
  }
}

/** Evict a chat's transcript window, keeping the session ROW so header data stays. Everything
 *  keyed by the window goes with it: the turn map and its order, the per-entry signals, and the
 *  chat's version signal. `residency: "evicted"` is what the next activation keys its refetch
 *  on. */
export function evictChatMessages(chatID: string): void {
  const s = get(chatID);
  if (s === undefined) {
    return;
  }
  clearEntrySignals(chatID, s.turns);
  clearLiveTurnFacts(chatID);
  s.turns = new Map();
  s.turn_order = [];
  s.has_more = derivedHasMore(s.turn_count, 0);
  s.residency = "evicted";
  messagesScheduled.delete(chatID);
  pendingCause.delete(chatID);
  flushedCause.delete(chatID);
  messagesVersionSigs.clear(chatID);
  // The held version describes the WINDOW, and the window just went. This is what makes the
  // dispatcher's `viewStale`-only gate equivalent to `transcriptStale`, and what keeps the digest
  // from asking about a transcript nobody holds.
  forgetView("chat", chatID);
}

/** Background ingest on an evicted chat leaves it PARTIAL, so only a successful newest-page load
 *  may claim `loaded` again. Called at every site that pushes a NEW message row into a session. */
function noteResidentMutation(s: Session): void {
  if (s.residency === "evicted") {
    s.residency = "partial";
  }
}

/** The chat kind's refetch gate: a window is trustworthy only if a newest-page load succeeded
 *  and the version map still holds the `chat` subject its answer stamped. */
export function transcriptStale(s: Session): boolean {
  return s.residency !== "loaded" || viewStale("chat", s.id);
}

/** Whether `id`'s `thinking` is latched, untracked. */
export function isThinking(id: string): boolean {
  return latched(id);
}

/** Whether `id`'s `thinking` is latched; a tracked read. */
export function watchThinking(id: string): boolean {
  return thinkingOf(id);
}

/** Is a turn RUNNING as every mid-turn gate reads it: the server's run order has a live turn at its
 *  head, or the transcript holds an open turn its header has not shown yet. `/drop` waives both
 *  (`Session.turn_dropped`). */
export function sessionBusy(s: Session): boolean {
  return s.turn_dropped !== true && (runLive(s.run ?? IDLE_RUN) || turnLive(s));
}

/** `sessionBusy` by id, untracked. */
export function isBusy(id: string): boolean {
  const s = get(id);
  return s !== undefined && sessionBusy(s);
}

/** `sessionBusy` as a TRACKED read. Opening or closing a turn changes the turn map in place and
 *  bumps only the transcript version, so the read subscribes to that too. */
export function watchBusy(id: string): boolean {
  touch(messagesVersionOf(id));
  const s = watchSession(id);
  return s !== undefined && sessionBusy(s);
}

/** `/drop`: the chat reads idle to the composer until a new turn opens (`clearTurnDropped`) or
 *  streams (`setThinking`). */
export function dropTurnLocally(id: string): void {
  if (get(id) === undefined) {
    return;
  }
  setThinking(id, false);
  sessions.update(id, (s) => ({ ...s, turn_dropped: true }));
}

/** A live `turn_opened` ends a `/drop`'s waiver: the new turn is running. */
export function clearTurnDropped(id: string): void {
  if (get(id)?.turn_dropped !== true) {
    return;
  }
  sessions.update(id, (s) => {
    const next = { ...s };
    delete next.turn_dropped;
    return next;
  });
}

/** Whether a chat holds no conversation at all: nothing on the record and nothing resident. Both
 *  halves are load-bearing, which is why this is one predicate. */
export function isEmptyChat(s: Session | undefined): boolean {
  return s === undefined || (s.turn_count === 0 && s.turn_order.length === 0);
}

/** Write the chat's `thinking`, stamped `at` (`turn-liveness.ts` `noteThinking`); a change of value also resets
 *  the working label on a clear, and on a latch clears the declared status and a `/drop`'s waiver. */
export function setThinking(id: string, v: boolean, at = statementStamp()): void {
  if (get(id) === undefined || !noteThinking(id, v, at)) {
    return;
  }
  stampActivity(id);
  sessions.update(id, (s) => {
    const next: Session = { ...s, working_label: v ? s.working_label : "Thinking" };
    if (v) {
      delete next.agent_status;
      delete next.turn_dropped;
    }
    return next;
  });
  // Transcript fact: `thinking` feeds the live-turn derivation the renderer paints from.
  scheduleMessages(id, "fact");
}

/** The newest page's `live` at `rev`, from a GET that started at gap count `gap` (`turn-liveness.ts` `notePage`). */
export function setTurnOpen(id: string, open: boolean, rev: LiveRev, gap: number): void {
  if (get(id) === undefined) {
    return;
  }
  notePage(id, open, rev, gap);
  // Transcript fact: it feeds `turnLive`, which is the projection's liveness input.
  scheduleMessages(id, "fact");
}

/** Is a turn of the chat's OWN running? The server's highest-revision statement (`turn-liveness.ts`), read idle
 *  while a gap leaves it owed. `thinking` IS NOT AN INPUT: it may never outrank the server's statement. */
export function turnLive(s: Session): boolean {
  return isLive(s.id);
}

/** Whether a Bot's own turn is in flight, for its sidebar row: the same statement the chat dot reads. A tracked read. */
export function botTurnLive(s: Session): boolean {
  return isLive(s.id);
}

/** Whether a gap left `id`'s own turn owed a restatement; a tracked read. */
export function livenessOwed(id: string): boolean {
  return owed(id);
}

/** The gap count a page GET records at its start. */
export function livenessGap(): number {
  return gapCount();
}

/** A `turn_opened` frame: busy at `rev`. A log-only carrier (a rewind's) carries no revision and states nothing. */
export function stateTurnOpened(id: string, rev: LiveRev | undefined): void {
  if (rev !== undefined) {
    noteRevision(id, true, rev);
  }
}

/** A `turn_idle` frame: idle at `rev`. */
export function stateTurnIdle(id: string, rev: LiveRev): void {
  noteRevision(id, false, rev);
}

/** A `connected` frame's handshake (`turn-liveness.ts` `noteHandshake`), over every row the store holds. */
export function stateHandshake(stated: boolean, busy: readonly BusyChat[], busyRev: LiveRev): void {
  noteHandshake(stated, busy, busyRev, rowIDs());
}

/** A gap in this tab's frame delivery at `at` (now when omitted): every chat is owed. Answers the latch's void line. */
export function drawLivenessGap(at?: number): number {
  return drawGap(rowIDs(), at);
}

function rowIDs(): readonly string[] {
  return sessions.ids.peek();
}

/** Whether `id`'s `thinking` is latched and older than `line`. */
export function thinkingBefore(id: string, line: number): boolean {
  return latchedBefore(id, line);
}

/** `id` was deleted: no later row of the id inherits what was said of it. */
export function forgetLiveness(id: string): void {
  forgetChat(id);
}

/** Whether a newest page stamped `at` may clear `id`'s `thinking`: no newer statement latched it. */
export function thinkingOlderThan(id: string, at: number): boolean {
  return latchOlderThan(id, at);
}

/** The re-read an owed chat's row owes when it is inserted, injected because this module never fetches. */
let rereadOwed: ((chatID: string) => void) | undefined;

export function registerOwedReread(fn: (chatID: string) => void): void {
  rereadOwed = fn;
}

function rereadIfOwed(id: string): void {
  if (owedChats().includes(id)) {
    rereadOwed?.(id);
  }
}

/** Which chat's log holds this turn, or "" when no resident window does. The digest's
 *  `live_turn` subject is keyed by TURN id (one stamp per open turn), so the chat it belongs to
 *  is this side's to resolve. */
export function chatHoldingTurn(turnID: string): string {
  for (const s of sessions.items()) {
    if (s.turns.has(turnID)) {
      return s.id;
    }
  }
  return "";
}

/** Grade a persisted turn outcome for the dot: `done`, `failed`, or "" for one that grades
 *  neither. `tabStatusFor` is the reader, and the header's `last_turn_outcome` is the one field
 *  it reads, so the verdict has one source. THE HOLLOW RING MEANS THE CHAT HAS NOT INITIATED,
 *  which decides the floor: a chat that has run a turn may never paint `idle`, so only a chat
 *  with no turn and a record with no outcome reach it. */
export function outcomeLatch(outcome: TurnOutcome | undefined): "done" | "failed" | "" {
  // ABSENCE is answered here and never by `severityOf`, which grades OUTCOMES: its default arm
  // reads an unrecognised value as `stopped` so a value the wire adds later cannot read as a turn
  // that worked.
  if (outcome === undefined) {
    return "";
  }
  switch (severityOf(outcome)) {
    case "clean":
    case "stopped":
      return "done";
    case "broken":
      return "failed";
    case "running":
      return "";
  }
}

/** Derive the chat tab's activity-dot state. ONE rule, shared by the store effect and the
 *  turn-lifecycle handlers. Order is precedence. `input` comes only from `pendingAsk` (the dock's
 *  decisions, `hasPendingDecision`), a parameter because
 *  `decision-dock.ts` imports this module; `waiting` only from the chat's own `chat_status`;
 *  `background` from a running job (`chatRunsJob`), a parameter for the same reason. */
export type TabDotState =
  "" | "input" | "failed" | "working" | "background" | "waiting" | "done" | "idle";

export function tabStatusFor(
  s: Session | undefined,
  pendingAsk = false,
  backgroundJob = false,
): TabDotState {
  if (s === undefined) {
    return "";
  }
  if (pendingAsk) {
    return "input";
  }
  const live = turnLive(s);
  // A running reply outranks a job; a job outranks every state that describes a turn already over.
  if (!live && backgroundJob) {
    return "background";
  }
  const latch = outcomeLatch(s.last_turn_outcome);
  if (!live && latch === "failed") {
    return "failed";
  }
  if (live) {
    return "working";
  }
  if (s.agent_status === "waiting_on_user") {
    return "waiting";
  }
  return latch === "done" ? "done" : "idle";
}

/** The same dot vocabulary for a workflow RUN, which has no `Session` behind it. Its own
 *  function rather than a branch in `tabStatusFor` because the two inputs share not one field;
 *  what they share is the OUTPUT vocabulary and precedence. `paused` is `waiting`, stopped and not
 *  finished; a step waiting on a person is `pendingAsk`, which `runPendingAsks` decides. */
export function runStatusFor(
  status: ClassifiedRunStatus | undefined,
  pendingAsk = false,
): TabDotState {
  if (pendingAsk) {
    return "input";
  }
  switch (status) {
    case undefined:
      return "";
    case "running":
      return "working";
    case "paused":
      return "waiting";
    case "failed":
    case "aborted":
      return "failed";
    case "completed":
    case "cancelled":
      return "done";
    case "unknown":
      return "";
  }
}

/** The status a delegate's surfaces paint. A sub-agent kiro-cli runs as its own session is a background job of the
 *  chat's session (the job is the child session itself), so it reads from the job: the job's end on the call, else
 *  the end `chatID`'s log holds, else running. Any other delegate folds in its chat's OWN turn liveness: a delegate's
 *  whole state is then its invocation's `ToolStatus`, so an invocation whose `tool_result` never reached this client
 *  reads `in_progress` for the life of the render unless the dead turn is read too. */
export function delegateStatusFor(
  tc: Pick<ToolCall, "status" | "job">,
  turnLive: boolean,
  chatID: string,
): ToolStatus {
  if (tc.job !== undefined) {
    return jobPaintStatus((tc.job.end ?? jobEndFor(chatID, tc.job.id)?.end)?.status);
  }
  return tc.status === "in_progress" && !turnLive ? "aborted" : tc.status;
}

/** Does `chatID`'s own turn read live to this client? The TRACKED read of the second input
 *  above, so an effect that folds it repaints when a `busy_chats` reconcile moves it. */
export function chatTurnLive(chatID: string): boolean {
  const s = watchSession(chatID);
  return s === undefined || turnLive(s);
}

/** The same dot vocabulary for a SUBAGENT, whose tab is a sub-tab under the chat that dispatched
 *  it. A delegate's whole state is its INVOCATION TOOL CALL's `ToolStatus`, a generated closed
 *  union, so the arms below are exhaustive and need no `default`. `turnLive` is the chat's own
 *  liveness, defaulting to the answer that claims nothing: the fold above is what a stale
 *  spinner needs, and a caller with no session to read must not invent one. */
export function subagentStatusFor(
  tc: Pick<ToolCall, "status" | "job"> | undefined,
  chatID: string,
  turnLive = true,
): TabDotState {
  if (tc === undefined) {
    return "";
  }
  switch (delegateStatusFor(tc, turnLive, chatID)) {
    case "pending":
    case "in_progress":
      return "working";
    // `aborted` joins `completed`: a delegate the reader stopped is over, not broken — the same
    // fold `runStatusFor` already makes for a cancelled run two arms above.
    case "completed":
    case "aborted":
      return "done";
    case "failed":
      return "failed";
  }
}

/** Record the agent-declared activity status for a chat (chat_status SSE, from the KAS
 *  focus_update channel). An empty string clears the field. */
export function setAgentStatus(id: string, status: string): void {
  const s = get(id);
  if (s === undefined) {
    return;
  }
  if ((s.agent_status ?? "") === status) {
    return; // no-op: don't churn the session signal
  }
  sessions.update(id, (prev) => {
    const next: Session = { ...prev };
    if (status === "") {
      delete next.agent_status;
    } else {
      next.agent_status = status;
    }
    return next;
  });
}

export function setWorkingLabel(id: string, label: string): void {
  if (get(id)?.working_label === label) {
    return;
  }
  sessions.update(id, (s) => ({ ...s, working_label: label }));
  scheduleMessages(id, "fact"); // the resume control's fallback label
}

// `session.steers` is what the agent has NOT read: the bottom dock's rows. A row that has left the
// dock is a `steer` ENTRY of the turn it landed in, so this field is the dock and nothing else.

/** Number of steers waiting for the agent, confirmed or still in flight. */
export function steerCount(id: string): number {
  return get(id)?.steers?.length ?? 0;
}

/** Adopt one `steer_queued` frame (`steer-rows.ts` `foldSteerFrame` owns the rules). */
export function recordSteerQueued(id: string, frame: SteerFrame): void {
  const s = get(id);
  if (s === undefined || frame.id === "") {
    return;
  }
  const fold = foldSteerFrame(s.steers ?? [], frame, (steerID) => holdsSteerEntry(s, steerID));
  if (fold === null) {
    return;
  }
  sessions.update(id, (cur) => withSteers(cur, fold.rows));
  if (fold.repaint) {
    scheduleMessages(id, "fact");
  }
}

/** Remove every waiting steer, returning a snapshot to restore from. The optimistic half of
 *  `chat.clear_steers`; a discarded row leaves on the server's `removed` frame and writes no
 *  transcript entry. A chat's rows all come from the server's frames, so none is still on its way. */
export function dropConfirmedSteers(id: string): readonly PendingSteer[] {
  const s = get(id);
  if (s?.steers === undefined) {
    return [];
  }
  const prev = s.steers;
  if (prev.length === 0) {
    return [];
  }
  sessions.update(id, (cur) => withSteers(cur, []));
  scheduleMessages(id, "fact");
  return prev;
}

/** Mark every row the dock holds NOW as sent across a compaction (types.ts
 *  `PendingSteer.compacted`). Arrival order is the whole rule: the `compaction` entry landing is
 *  what says these rows were queued before it, so a row that arrives afterwards is never marked
 *  and no timestamp is compared. */
export function markSteersCompacted(id: string): void {
  const s = get(id);
  if (s?.steers === undefined || s.steers.every((e) => e.compacted === true)) {
    return;
  }
  const marked = s.steers.map((e) => ({ ...e, compacted: true as const }));
  sessions.update(id, (cur) => withSteers(cur, marked));
  scheduleMessages(id, "fact");
}

/** Put a `dropConfirmedSteers` snapshot back. The rollback half. */
export function restoreSteers(id: string, prev: readonly PendingSteer[]): void {
  if (prev.length === 0 || get(id) === undefined) {
    return;
  }
  sessions.update(id, (cur) => withSteers(cur, prev));
  scheduleMessages(id, "fact");
}

/** Forget the dock's contents WITHOUT promoting them. The `BUS_RECONCILE` path: a gap means the
 *  frames that resolved these steers may be among the ones lost, so promoting them would assert
 *  "the agent never read this" on no evidence. Existing marks stay. */
export function forgetSteers(id: string): void {
  const s = get(id);
  if (s?.steers === undefined) {
    return;
  }
  sessions.update(id, (cur) => withSteers(cur, []));
  scheduleMessages(id, "fact");
}

/** Write `steers` onto a session, DELETING the field when the list is empty, so a session
 *  compares equal to one that never had steers: pending-steers.ts's `computed` dedups by value
 *  and an empty array would repaint on every clear. */
function withSteers(s: Session, steers: readonly PendingSteer[]): Session {
  const copy = { ...s };
  if (steers.length === 0) {
    delete copy.steers;
  } else {
    copy.steers = [...steers];
  }
  return copy;
}

export function upsertHeader(h: ChatHeader): void {
  const existing = get(h.id);
  if (existing !== undefined) {
    // Server-authoritative re-sync of the header fields; messages, thinking and working_label are
    // client/stream-owned.
    sessions.update(h.id, (s) => {
      const next: Session = {
        ...s,
        name: h.name,
        // `model` is the ONE header field the CLIENT can legitimately be ahead of the server on: a
        // pick before the first prompt applies locally and rides that prompt, so until then the
        // record genuinely has no model.
        model: h.model !== undefined && h.model !== "" ? h.model : s.model,
        acp_session_id: h.acp_session_id ?? "",
        prior_acp_session_ids: h.prior_acp_session_ids ?? [],
        current_mode_id: h.current_mode_id ?? "",
        supervised_mode: h.supervised_mode ?? false,
        messaging_off: h.messaging_off ?? false,
        security_profile: h.security_profile ?? "",
        effort: h.effort ?? "",
        // Absent means the server has no session catalog to report (a chat with no bridge, or a
        // header built before session/new answered), NOT that the tiers went away.
        effort_levels: h.effort_levels ?? s.effort_levels ?? [],
        effort_active: h.effort_active ?? s.effort_active ?? "",
        thinking_choice: h.thinking ?? "",
        thinking_active: h.thinking_active ?? s.thinking_active ?? "",
        usage: h.usage,
        // The header owns the count and a header read never shrinks it: a live turn the appender
        // has not closed yet is not counted. A rewind's shrink comes from `applyRevert`, so a
        // header published after the revert already carries the lowered count.
        turn_count: Math.max(s.turn_count, h.turn_count),
        // Authoritative both ways, unlike `turn_count`: a rewind lowers it, and every device must
        // fold the same value or one counts a chat another has read.
        read_position: h.read_position ?? 0,
        // The model badge's ONE input, and a header read is its authority in both directions: the
        // apply at a turn's close arrives with the field empty, which is what clears the pending
        // pick on every device.
        pending_model: h.pending_model ?? "",
        pending_effort: h.pending_effort ?? "",
        run: newerRun(s.run, h.run),
        tangent: h.tangent ?? false,
        // Outside `run`, so a header read is its authority both ways: the run version does not move with it.
        compacting: h.compacting ?? false,
      };
      if (h.compaction_watermark !== undefined) {
        next.compaction_watermark = h.compaction_watermark;
      } else {
        delete next.compaction_watermark;
      }
      // A header read is the AUTHORITY for this field, so an absent outcome is a CLEAR and not "no
      // news" — the OPPOSITE of `model` and `effort_levels` in the same literal, which deliberately
      // fall back to `s`.
      if (h.last_turn_outcome !== undefined) {
        next.last_turn_outcome = h.last_turn_outcome;
      } else {
        delete next.last_turn_outcome;
      }
      if (h.bot !== undefined) {
        next.bot = h.bot;
      } else {
        delete next.bot;
      }
      if (h.code_reviews !== undefined && h.code_reviews.length > 0) {
        next.code_reviews = h.code_reviews;
      } else {
        delete next.code_reviews;
      }
      next.updated_at = h.updated_at;
      return next;
    });
    repaintOnRunLive(h.id, existing.run);
    return;
  }
  const s: Session = {
    id: h.id,
    name: h.name,
    model: h.model ?? "",
    acp_session_id: h.acp_session_id ?? "",
    prior_acp_session_ids: h.prior_acp_session_ids ?? [],
    current_mode_id: h.current_mode_id ?? "",
    supervised_mode: h.supervised_mode ?? false,
    messaging_off: h.messaging_off ?? false,
    security_profile: h.security_profile ?? "",
    effort: h.effort ?? "",
    effort_levels: h.effort_levels ?? [],
    effort_active: h.effort_active ?? "",
    thinking_choice: h.thinking ?? "",
    thinking_active: h.thinking_active ?? "",
    usage: h.usage,
    turn_count: h.turn_count,
    read_position: h.read_position ?? 0,
    pending_model: h.pending_model ?? "",
    pending_effort: h.pending_effort ?? "",
    run: newerRun(undefined, h.run),
    tangent: h.tangent ?? false,
    compacting: h.compacting ?? false,
    turns: new Map(),
    turn_order: [],
    // A header carries no window, so this is the DERIVATION and not an answer.
    has_more: derivedHasMore(h.turn_count, 0),
    working_label: "Thinking",
    // The row is REBUILT from the header rather than spread from `s`, so a conditional spread IS a
    // replace here: nothing carries over because nothing is there.
    ...(h.last_turn_outcome !== undefined && { last_turn_outcome: h.last_turn_outcome }),
    ...(h.bot !== undefined && { bot: h.bot }),
    ...(h.code_reviews !== undefined && h.code_reviews.length > 0 && { code_reviews: h.code_reviews }),
    updated_at: h.updated_at,
  };
  if (h.compaction_watermark !== undefined) {
    s.compaction_watermark = h.compaction_watermark;
  }
  sessions.prepend([s]);
  rereadIfOwed(h.id);
}

export function setCurrentMode(id: string, modeID: string): void {
  const s = get(id);
  if (s === undefined || s.current_mode_id === modeID) {
    return;
  }
  sessions.update(id, (cur) => ({ ...cur, current_mode_id: modeID }));
}

/** Clears each chat pointer naming `id` and picks no successor. */
export function removeChat(id: string): void {
  // The reactive writes below feed `activeSession` and the messages renderer's effect. Batch them
  // so subscribers re-derive ONCE; otherwise removing the painted chat double-fires the renderer.
  batch(() => {
    // Before the row check: a tab can name a chat the store no longer holds, and a pointer left
    // naming it would never be reselected.
    if (activeId.peek() === id) {
      activeId.value = "";
    }
    if (paintedId.peek() === id) {
      paintedId.value = "";
    }
    // Before the row check too: progress is held for a chat whose row has not arrived.
    clearLiveTurnFacts(id);
    const doomed = get(id);
    if (doomed === undefined) {
      return;
    }
    sessions.remove(id);
    forgetRow(id);
    // Every signal the chat's window minted: the renderer's own dispose only reaches rows a
    // reconcile removes, and a background chat's never see one.
    clearEntrySignals(id, doomed.turns);
    lastActivity.delete(id);
    // A flush parked on the next microtask must not re-mint the signal cleared here.
    messagesScheduled.delete(id);
    pendingCause.delete(id);
    flushedCause.delete(id);
    messagesVersionSigs.clear(id);
    forgetView("chat", id);
  });
}

/** For optimistic action rollbacks. Idempotent. */
export function reinsertSession(session: Session, atIndex?: number): void {
  if (sessions.has(session.id)) {
    return;
  }
  const order = [...sessions.items()];
  const target = atIndex !== undefined ? Math.max(0, Math.min(atIndex, order.length)) : 0;
  order.splice(target, 0, session);
  sessions.setAll(order);
}

// Position is `seq` and nothing re-anchors, re-indexes or reorders: a value that does not fit is a
// HOLE, and the repair is the one range read rather than a local fix-up.

/** The range read a hole needs, injected because this module never fetches: `store-load.ts` owns
 *  the read and this module owns the detection. */
let repairTurn:
  ((chatID: string, turnID: string, afterSeq?: number, need?: number) => void) | undefined;

export function registerTurnRepair(
  fn: (chatID: string, turnID: string, afterSeq?: number, need?: number) => void,
): void {
  repairTurn = fn;
}

/** The other half of that split, for the reads already OUT: a revert drops turns, and a read
 *  issued before the frame landed would seat one of them again. The reads in flight are
 *  `store-load.ts`'s, so the abort is injected exactly as the read is. */
let abortRevertReads: ((chatID: string, turnIDs: readonly string[]) => void) | undefined;

export function registerRevertReadAbort(
  fn: (chatID: string, turnIDs: readonly string[]) => void,
): void {
  abortRevertReads = fn;
}

/** Record that this chat's window has a gap in it. `residency` is what makes `transcriptStale`
 *  true, so the next activation refetches instead of trusting a window with a known gap, and it
 *  is what `applyTurnRange` restores once every repair has landed. Exported because a gap has
 *  two detectors: an entry event this module folds, and a PAGE whose own walk found a `seq` that
 *  is not next (`store-load.ts` `buildPageTurns`). */
export function markWindowStale(chatID: string): void {
  const s = get(chatID);
  if (s?.residency === "loaded") {
    s.residency = "partial";
  }
}

/** `afterSeq` is omitted for a turn the store does not hold at all, which asks for the whole turn.
 *  `need` is the `seq` of the entry the hole refused, for a repair already out to check its answer
 *  against. */
function markHole(chatID: string, turnID: string, afterSeq?: number, need?: number): void {
  markWindowStale(chatID);
  repairTurn?.(chatID, turnID, afterSeq, need);
}

/** Bump the narrowest pass that can show an entry event, and choose SYNCHRONOUS versus microtask
 *  off the same lane test: a shape change must be in the DOM in the frame it was announced in,
 *  while a laned entry's growth may coalesce. */
function publishEntry(chatID: string, cause: RenderCause): void {
  if (cause === "shape") {
    bumpMessages(chatID, cause);
  } else {
    scheduleMessages(chatID, cause);
  }
}

/** Create the turn a `turn_opened` announced, with its `turn_open` as `entries[0]`, and append
 *  its id to the chat's turn order. Idempotent by turn id: a replayed frame names a turn already
 *  held and changes nothing. */
export function openTurn(chatID: string, entry: Entry): void {
  const s = get(chatID);
  if (s === undefined || s.turns.has(entry.turn)) {
    return;
  }
  stampActivity(chatID);
  noteResidentMutation(s);
  s.turns.set(entry.turn, { entries: [entry], openEntries: new Map() });
  s.turn_order.push(entry.turn);
  // `turn_open.n` IS the session-absolute count of turns, so the newest one restates the header's
  // `turn_count`; `max` because an older page's turns arrive with lower ordinals.
  s.turn_count = Math.max(s.turn_count, payloadOf(entry, "turn_open")?.n ?? 0);
  s.has_more = derivedHasMore(s.turn_count, s.turn_order.length);
  bumpMessages(chatID, "shape");
}

/** A held turn's session-absolute ordinal, or `undefined` for a turn whose `turn_open` the
 *  window does not hold — which the drop below reads as "cannot be placed against the cut" and
 *  therefore leaves alone. */
function heldOrdinal(state: TurnState | undefined): number | undefined {
  const open = state?.entries[0];
  if (open?.kind !== "turn_open") {
    return undefined;
  }
  return payloadOf(open, "turn_open")?.n;
}

/** A revert's two writes, both keyed on `from_n`: drop every held turn the window took, and
 *  write the surviving high-water as the count. THE DROP IS BY ORDINAL, NEVER BY POSITION IN
 *  `turn_order`. */
function applyRevert(chatID: string, s: Session, entry: Entry): void {
  const fromN = payloadOf(entry, "turn_revert")?.from_n;
  if (fromN === undefined) {
    return;
  }
  const dropped = new Map<string, TurnState>();
  for (const id of s.turn_order) {
    if (id === entry.turn) {
      continue;
    }
    const state = s.turns.get(id);
    const n = heldOrdinal(state);
    if (state !== undefined && n !== undefined && n >= fromN) {
      dropped.set(id, state);
    }
  }
  if (dropped.size > 0) {
    clearEntrySignals(chatID, dropped);
    for (const id of dropped.keys()) {
      s.turns.delete(id);
      dropHeldProgress(chatID, id);
    }
    releaseWorkflowTakeUps(dropped.values(), turnsInOrder(s.turn_order, s.turns));
    s.turn_order = s.turn_order.filter((id) => !dropped.has(id));
    // The window's own record of what the revert took, read by the range read's seat as the abort's
    // belt. Extended rather than replaced: a second rewind's window does not un-revert the first
    // one's.
    s.reverted = new Set([...(s.reverted ?? []), ...dropped.keys()]);
  }
  // Outside the drop: a page read in flight can carry reverted turns this window never held.
  abortRevertReads?.(chatID, [...dropped.keys()]);
  const carrier = heldOrdinal(s.turns.get(entry.turn)) ?? 0;
  s.turn_count = Math.max(fromN - 1, carrier);
  s.has_more = derivedHasMore(s.turn_count, s.turn_order.length);
}

/** Append one sealed entry at the position its `seq` claims. */
export function appendEntry(chatID: string, entry: Entry): void {
  const s = get(chatID);
  if (s === undefined) {
    return;
  }
  const state = s.turns.get(entry.turn);
  if (state === undefined) {
    if (entry.kind === "turn_revert") {
      // A `turn_revert` whose CARRIER the store does not hold is NOT a hole.
      applyRevert(chatID, s, entry);
      publishEntry(chatID, "shape");
      return;
    }
    markHole(chatID, entry.turn, undefined, entry.seq);
    return;
  }
  if (entry.seq !== state.entries.length) {
    if (state.entries[entry.seq]?.id === entry.id) {
      return;
    }
    markHole(chatID, entry.turn, state.entries.length - 1, entry.seq);
    return;
  }
  stampActivity(chatID);
  noteResidentMutation(s);
  state.entries.push(entry);
  noteEntryInput(chatID, entry);
  if (entry.kind === "turn_close") {
    state.closeAt = entry.seq;
    dropHeldProgress(chatID, entry.turn);
  }
  if (entry.kind === "steer") {
    // The dock rows leave HERE, in the same store update that seats the note, so no render frame
    // exists in which the steer is in neither place.
    retireSteerRows(chatID, entry);
  }
  if (
    entry.kind === "steer" ||
    entry.kind === "steer_delivered" ||
    entry.kind === "steer_cleared" ||
    entry.kind === "turn_wake"
  ) {
    settleWorkflowMessages(turnsInOrder(s.turn_order, s.turns));
  }
  if (entry.kind === "tool_result") {
    settleToolResult(chatID, state, entry);
  }
  if (entry.kind === "tool_call") {
    foldHeldProgress(chatID, entry.turn);
  }
  if (entry.kind === "turn_revert") {
    // AFTER the push: the record is the carrier's own entry at its own `seq`, and the drop is what
    // the record MEANS rather than part of seating it.
    applyRevert(chatID, s, entry);
  }
  bumpLane(entry.turn, entry.lane ?? "");
  publishEntry(chatID, entryCause(entry.lane));
}

/** Publish a `tool_result`'s settled value at the card its `tool_call` mounted, for every path that
 *  seats one (a live append, a range read). A mounted card's ONE refresh channel is its own
 *  signal, so without this it keeps painting the state the create was built with — the spinner —
 *  for the life of the document. The pairing is the entry id (`entry-ids.ts`). */
export function settleToolResult(chatID: string, state: TurnState, entry: Entry): void {
  const callID = callIDOfToolResult(entry.id);
  const result = payloadOf(entry, "tool_result");
  if (callID === null || result === undefined) {
    return;
  }
  const call = heldToolCall(state, callID);
  if (call === undefined) {
    return;
  }
  forgetRunningToolCall(chatID, entry.turn, call.id);
  // The card's own settle forgets the stamp too, but a call no card mounted has none to run it.
  forgetToolSilence(chatID, call.id);
  republishToolCall(chatID, entry.turn, settledToolCall(call, result));
}

/** Remove the dock rows a `steer` entry settles, without a bump of its own: the caller
 *  publishes. The entry's id is a row's own, or the id KAS held a batch of rows under; `resends`
 *  names the rows its words carried. */
function retireSteerRows(chatID: string, entry: Entry): void {
  const s = get(chatID);
  if (s?.steers === undefined) {
    return;
  }
  const rest = retireSettledSteers(s.steers, entry);
  if (rest !== null) {
    sessions.update(chatID, (cur) => withSteers(cur, rest));
  }
}

/** Whether a resident turn already holds a `steer` entry settling this id. What a reconnect
 *  needs: the replay carries the frame for a steer the agent has since READ, and without this
 *  the dock would take a delivered message back. */
function holdsSteerEntry(s: Session, steerID: string): boolean {
  for (const state of s.turns.values()) {
    for (const e of state.entries) {
      if (e.kind === "steer" && steerEntrySettles(e, steerID, undefined)) {
        return true;
      }
    }
  }
  return false;
}

/** Store the open entry a lane is coalescing into, with the `n` it arrived with — the count of
 *  deltas already folded into `open.text`. One open entry per lane, so a second open in the same
 *  lane replaces the first; one the turn already holds (`openIsRedelivery`) changes nothing. Mints the streaming signal, which is what a surface that is not the
 *  entry's own bubble follows. */
export function openEntry(chatID: string, open: OpenEntry): void {
  const s = get(chatID);
  if (s === undefined) {
    return;
  }
  const state = s.turns.get(open.turn);
  if (state === undefined) {
    markHole(chatID, open.turn);
    return;
  }
  if (openIsRedelivery(state.entries, state.openEntries, open)) {
    return;
  }
  const lane = open.lane ?? "";
  stampActivity(chatID);
  state.openEntries.set(lane, { ...open, lane });
  ensureEntryTextSig(open.turn, open.id, open.text);
  bumpLane(open.turn, lane);
  publishEntry(chatID, entryCause(lane));
}

/** Extend a lane's open entry by one delta. `n` is the running count AFTER the delta, so the
 *  only admissible value is `open.n + 1`; a delta the turn already holds (`deltaIsRedelivery`) is
 *  dropped, and anything else is the same hole. */
export function applyDelta(
  chatID: string,
  turn: string,
  entryID: string,
  lane: string,
  n: number,
  delta: string,
): void {
  const s = get(chatID);
  if (s === undefined) {
    return;
  }
  const state = s.turns.get(turn);
  if (state === undefined) {
    markHole(chatID, turn);
    return;
  }
  const open = state.openEntries.get(lane);
  if (deltaIsRedelivery(state.entries, open, entryID, n)) {
    return;
  }
  if (open?.id !== entryID || n !== open.n + 1) {
    markHole(chatID, turn, state.entries.length - 1);
    return;
  }
  stampActivity(chatID);
  const full = open.text + delta;
  state.openEntries.set(lane, { ...open, text: full, n });
  // `painted` reports that a signal CELL exists, not that a surface subscribed: `openEntry` mints
  // one for every live stream. It answers false only for an open tail seated from a page GET that
  // nothing has mounted, where the full pass is what puts the text on screen.
  const painted = writeEntryText(turn, entryID, full, delta);
  bumpLane(turn, lane);
  publishEntry(chatID, painted ? "chunk" : entryCause(lane));
}

/** Seal a lane's open entry: build the `Entry` from the open state and hand it to `appendEntry`,
 *  so the hole check applies to the seal's own `seq`. `n` must equal the count this side holds,
 *  or the two disagree about how much text the entry carries. */
export function sealEntry(
  chatID: string,
  turn: string,
  entryID: string,
  lane: string,
  seq: number,
  ts: number,
  n: number,
): void {
  const s = get(chatID);
  if (s === undefined) {
    return;
  }
  const state = s.turns.get(turn);
  if (state === undefined) {
    markHole(chatID, turn, undefined, seq);
    return;
  }
  const open = state.openEntries.get(lane);
  if (sealIsRedelivery(state.entries, entryID, seq)) {
    return;
  }
  if (open?.id !== entryID || n !== open.n) {
    markHole(chatID, turn, state.entries.length - 1, seq);
    return;
  }
  state.openEntries.delete(lane);
  clearEntryTextSig(turn, entryID);
  const entry: Entry = {
    id: open.id,
    turn,
    lane,
    kind: open.kind,
    // `text` and `thinking` carry the same one-field payload, so the kind on the envelope is what
    // tells them apart.
    payload: { text: open.text },
    seq,
    ts,
  };
  appendEntry(chatID, entry);
}

export function setSupervisedMode(chatID: string, enabled: boolean): void {
  const s = get(chatID);
  if (s === undefined || s.supervised_mode === enabled) {
    return;
  }
  sessions.update(chatID, (cur) => ({ ...cur, supervised_mode: enabled }));
}

export function setMessagingOff(chatID: string, off: boolean): void {
  const s = get(chatID);
  if (s === undefined || (s.messaging_off ?? false) === off) {
    return;
  }
  sessions.update(chatID, (cur) => ({ ...cur, messaging_off: off }));
}

export function setSecurityProfile(chatID: string, profile: string): void {
  const s = get(chatID);
  if (s === undefined || (s.security_profile ?? "") === profile) {
    return;
  }
  sessions.update(chatID, (cur) => ({ ...cur, security_profile: profile }));
}

/** Set the chat's reasoning-effort level. Per-chat like model, mode and supervised, so a tab
 *  switch reads the new chat's level instead of carrying the previous one over. */
export function setEffort(chatID: string, effort: string): void {
  const s = get(chatID);
  if (s === undefined || (s.effort ?? "") === effort) {
    return;
  }
  sessions.update(chatID, (cur) => ({ ...cur, effort }));
}

/** Set the chat's thinking choice and, when given, the reported value. The optimistic half of
 *  `chat.set_thinking` and of an effort pick that turns thinking back on: the reported value
 *  outranks the choice in `thinkingIsOff`, so both move together. */
export function setThinkingChoice(chatID: string, choice: string, active: string): void {
  const s = get(chatID);
  if (
    s === undefined ||
    ((s.thinking_choice ?? "") === choice && (s.thinking_active ?? "") === active)
  ) {
    return;
  }
  sessions.update(chatID, (cur) => ({ ...cur, thinking_choice: choice, thinking_active: active }));
}

/** Set session model and notify subscribers. `usage.context_size` derives from the model, so it
 *  is refreshed in the same update — callers must never mutate `session.usage` on a stale
 *  reference, since sessions.update replaces the object. */
export function setModel(chatID: string, model: string): void {
  if (!sessions.has(chatID)) {
    return;
  }
  sessions.update(chatID, (cur) => ({
    ...cur,
    model,
    usage: { ...cur.usage, context_size: contextSizeFor(model) },
  }));
}

/** Set session name and notify subscribers. */
export function setName(chatID: string, name: string): void {
  if (!sessions.has(chatID)) {
    return;
  }
  sessions.update(chatID, (cur) => ({ ...cur, name }));
}

/** Return the current index of a session in the list, or -1. */
export function indexOfSession(id: string): number {
  return sessions.ids.peek().indexOf(id);
}

/** The live `code_references` replace, per (chat, turn). LIVE-ONLY: the durable value is
 *  `turn_close.code_references`, so this holds the footnote's answer for a turn that has not
 *  closed yet and is dropped with the window. The server sends the full deduped list each time,
 *  so it replaces rather than appends. */
const liveCodeRefs = new Map<string, Map<string, readonly CodeReference[]>>();

export function setCodeReferences(chatID: string, turnID: string, refs: CodeReference[]): void {
  const s = get(chatID);
  if (!s?.turns.has(turnID)) {
    return;
  }
  const byTurn = liveCodeRefs.get(chatID) ?? new Map<string, readonly CodeReference[]>();
  byTurn.set(turnID, refs);
  liveCodeRefs.set(chatID, byTurn);
  scheduleMessages(chatID, "fact");
}

/** The live attributions for a turn, or undefined when none arrived. The renderer prefers the
 *  turn's own `turn_close.code_references` once it exists. */
export function codeReferencesFor(
  chatID: string,
  turnID: string,
): readonly CodeReference[] | undefined {
  return liveCodeRefs.get(chatID)?.get(turnID);
}

/** The live refusal per (chat, turn), stamped from the ONE tagged `entry_sealed` of a turn — the
 *  frame the refusal branch publishes, since a tagged chunk opens no entry and SEALS the lane's
 *  open one. */
const liveRefusals = new Map<string, Map<string, RefusalInfo>>();

export function setLiveRefusal(chatID: string, turnID: string, refusal: RefusalInfo): void {
  const s = get(chatID);
  if (!s?.turns.has(turnID)) {
    return;
  }
  const byTurn = liveRefusals.get(chatID) ?? new Map<string, RefusalInfo>();
  if (byTurn.has(turnID)) {
    return;
  }
  byTurn.set(turnID, refusal);
  liveRefusals.set(chatID, byTurn);
  // `shape`, not `fact`: the callout is an element that has to MOUNT, and the turn's keyed state is
  // what the reconcile reads to mount it.
  bumpMessages(chatID, "shape");
}

/** The live refusal for a turn, or undefined when none arrived. The renderer prefers the turn's
 *  own `turn_close.refusal` once it exists. */
export function liveRefusalFor(chatID: string, turnID: string): RefusalInfo | undefined {
  return liveRefusals.get(chatID)?.get(turnID);
}

/** Drop a chat's LIVE turn facts — the attributions and the refusal, both of which the turn's
 *  own `turn_close` carries durably (window evicted, chat removed). */
export function clearLiveTurnFacts(chatID: string): void {
  liveCodeRefs.delete(chatID);
  liveRefusals.delete(chatID);
  dropPendingProgress(chatID);
}

/** Drop a chat's held frames, running calls' folded values and input records: the chat left the
 *  list or the store, or its window went. */
function dropPendingProgress(chatID: string): void {
  heldProgress.delete(chatID);
  forgetRunningToolCalls(chatID);
  forgetToolInputs(chatID);
}

/** Note a seated `tool_call` or `tool_result`'s input in the store's record, before anything
 *  publishes the call: a card and an approval read the input only from there. */
export function noteEntryInput(chatID: string, entry: Entry): void {
  const call = payloadOf(entry, "tool_call");
  if (call !== undefined) {
    noteToolInput(chatID, entry.turn, call.id, inputNoteOf("create", call));
    return;
  }
  const result = payloadOf(entry, "tool_result");
  const callID = result === undefined ? null : callIDOfToolResult(entry.id);
  if (result?.input !== undefined && callID !== null) {
    noteToolInput(chatID, entry.turn, callID, inputNoteOf("result", result));
  }
}

/** `noteEntryInput` over a turn's entries in `seq` order, for a read that seated the turn whole. */
export function noteTurnInputs(chatID: string, state: TurnState): void {
  for (const e of state.entries) {
    noteEntryInput(chatID, e);
  }
}

/** `tool_progress` frames per chat for a call whose `tool_call` the window does not hold yet,
 *  keyed by (turn, call), in arrival order. The server serves a running call's live state in no
 *  read (a range or page answers the call as created), so a frame dropped here is output the card
 *  never shows until its result. `warned` keeps the cap's console notice to one per chat. */
interface HeldProgress {
  readonly frames: Map<string, ToolProgressPayload[]>;
  count: number;
  warned: boolean;
}

/** Keyed by chat id whether or not its row has arrived: the list names it later
 *  (`setSessions`), or drops it with its frames. */
const heldProgress = new Map<string, HeldProgress>();

/** The frames one chat holds at most; past it the oldest held frame goes. A cap rather than a
 *  timeout: the queue only outlives its range read when that read fails, and eviction clears it. */
const HELD_PROGRESS_CAP = 512;

function holdProgress(chatID: string, turnID: string, p: ToolProgressPayload): void {
  const held: HeldProgress = heldProgress.get(chatID) ?? {
    frames: new Map<string, ToolProgressPayload[]>(),
    count: 0,
    warned: false,
  };
  heldProgress.set(chatID, held);
  while (held.count >= HELD_PROGRESS_CAP) {
    const [oldest, frames] = held.frames.entries().next().value ?? [];
    if (oldest === undefined || frames === undefined) {
      break;
    }
    frames.shift();
    held.count--;
    if (frames.length === 0) {
      held.frames.delete(oldest);
    }
    if (!held.warned) {
      held.warned = true;
      console.warn(
        `tool progress: ${chatID} held ${String(HELD_PROGRESS_CAP)} frames; a card's output is incomplete`,
      );
    }
  }
  const key = toolCallSigKey(chatID, turnID, p.tool_call_id);
  const frames = held.frames.get(key) ?? [];
  frames.push(p);
  held.frames.set(key, frames);
  held.count++;
}

/** Drop the held frames of a turn leaving the window (a revert's drop) or closed (a call it never
 *  seated never will be); a chat leaving whole goes through `clearLiveTurnFacts`. */
export function dropHeldProgress(chatID: string, turnID: string): void {
  const held = heldProgress.get(chatID);
  if (held === undefined) {
    return;
  }
  for (const [key, frames] of held.frames) {
    if (frames[0]?.turn === turnID) {
      held.frames.delete(key);
      held.count -= frames.length;
    }
  }
  if (held.frames.size === 0) {
    heldProgress.delete(chatID);
  }
}

/** Fold the held frames of every call the turn now holds onto that call's running value. A call
 *  whose result is held drops its frames unfolded: the result is the settled value. */
export function foldHeldProgress(chatID: string, turnID: string): void {
  const held = heldProgress.get(chatID);
  const state = get(chatID)?.turns.get(turnID);
  if (held === undefined || state === undefined) {
    return;
  }
  for (const [key, frames] of held.frames) {
    const callID = frames[0]?.tool_call_id;
    if (callID === undefined || frames[0]?.turn !== turnID) {
      continue;
    }
    const call = shownToolCall(chatID, turnID, state, callID);
    if (call === undefined) {
      continue;
    }
    held.frames.delete(key);
    held.count -= frames.length;
    if (holdsResult(state, callID)) {
      continue;
    }
    for (const p of frames) {
      noteFrameInput(chatID, turnID, p);
    }
    publishRunningToolCall(chatID, turnID, frames.reduce(foldToolCallDelta, call));
    noteToolActivity(chatID, callID);
  }
  if (held.frames.size === 0) {
    heldProgress.delete(chatID);
  }
}

/** The value a running call's card shows: its signal's, else the store's folded value, else the
 *  held create. A folded value without its create held is a window since replaced. */
function shownToolCall(
  chatID: string,
  turnID: string,
  state: TurnState,
  callID: string,
): ToolCall | undefined {
  const created = heldToolCall(state, callID);
  return (
    peekToolCallSig(chatID, turnID, callID) ??
    (created === undefined ? undefined : (runningToolCall(chatID, turnID, callID) ?? created))
  );
}

/** Keep a running call's new value for a card mounting later, and push it at a mounted one. */
function publishRunningToolCall(chatID: string, turnID: string, call: ToolCall): void {
  holdRunningToolCall(chatID, turnID, call);
  republishToolCall(chatID, turnID, call);
}

/** Fold one `tool_progress` frame onto the call a card is showing. `undefined` means the window
 *  holds no such call: the frame is held for `foldHeldProgress`, and the caller owes the turn's
 *  range read that seats the call. */
export function applyToolProgress(
  chatID: string,
  turnID: string,
  p: ToolProgressPayload,
): ToolCall | undefined {
  const state = get(chatID)?.turns.get(turnID);
  const prev =
    state === undefined ? undefined : shownToolCall(chatID, turnID, state, p.tool_call_id);
  if (state === undefined || prev === undefined) {
    holdProgress(chatID, turnID, p);
    return undefined;
  }
  // A frame delayed past the call's result describes a call the result settled: folding it would repaint a running card.
  if (holdsResult(state, p.tool_call_id)) {
    return prev;
  }
  const next = foldToolCallDelta(prev, p);
  noteFrameInput(chatID, turnID, p);
  publishRunningToolCall(chatID, turnID, next);
  // The SILENCE marker's one input on this path: the wall clock at which this client applied a
  // frame for that call. A display value in `elapsed_ms`'s class — no entry `ts` is read here and
  // nothing about the fold's ORDER depends on it.
  noteToolActivity(chatID, p.tool_call_id);
  return next;
}

function noteFrameInput(chatID: string, turnID: string, p: ToolProgressPayload): void {
  if (p.input !== undefined) {
    noteToolInput(chatID, turnID, p.tool_call_id, { from: "frame", input: p.input });
  }
}

/** Whether the turn holds the call's `tool_result` entry. */
function holdsResult(state: TurnState, toolCallID: string): boolean {
  const id = toolResultID(toolCallID);
  return state.entries.some((e) => e.kind === "tool_result" && e.id === id);
}

/** The `tool_call` entry's own payload as a `ToolCall`, for a card whose signal has not been
 *  minted yet. */
function heldToolCall(state: TurnState, toolCallID: string): ToolCall | undefined {
  for (const e of state.entries) {
    const call = payloadOf(e, "tool_call");
    if (call?.id === toolCallID) {
      return call;
    }
  }
  return undefined;
}

/** Fold one delta onto a held tool call, returning the new value. A fresh object rather than a
 *  mutation, because the card's signal dedups by identity. */
export function foldToolCallDelta(prev: ToolCall, d: ToolProgressPayload): ToolCall {
  // `output_replace` is the only case where accumulated output legitimately shrinks or is
  // rewritten.
  const output =
    d.output_replace === true
      ? (d.output_delta ?? "")
      : d.output_delta === undefined
        ? prev.output
        : (prev.output ?? "") + d.output_delta;
  const diffs =
    d.diffs_appended === undefined ? prev.diffs : [...(prev.diffs ?? []), ...d.diffs_appended];
  const next: ToolCall = {
    ...prev,
    ...(d.title !== undefined && { title: d.title }),
    ...(d.card_title !== undefined && { card_title: d.card_title }),
    ...(d.loaded !== undefined && { loaded: d.loaded }),
    ...(d.kind !== undefined && { kind: d.kind }),
    ...(d.status !== undefined && { status: d.status }),
    ...(output !== undefined && { output }),
    ...(d.output_spans !== undefined && { output_spans: d.output_spans }),
    ...(diffs !== undefined && { diffs }),
    ...(d.locations !== undefined && { locations: d.locations }),
    ...(d.input !== undefined && { input: d.input }),
    ...(d.duration_ms !== undefined && { duration_ms: d.duration_ms }),
    ...(d.terminal_id !== undefined && { terminal_id: d.terminal_id }),
    ...(d.agent_subtask_id !== undefined && { agent_subtask_id: d.agent_subtask_id }),
    ...(d.workflow_id !== undefined && { workflow_id: d.workflow_id }),
    ...(d.checkpoint !== undefined && { checkpoint: d.checkpoint }),
    ...(d.disclosed !== undefined && { disclosed: d.disclosed }),
    ...(d.denial !== undefined && { denial: d.denial }),
    ...(d.offload !== undefined && { offload: d.offload }),
    ...(d.code_index !== undefined && { code_index: d.code_index }),
    ...(d.mcp_app !== undefined && { mcp_app: d.mcp_app }),
    ...(d.job !== undefined && { job: d.job }),
    // ONE-WAY: the wire only ever sends `true`, so an absent field means unchanged rather than
    // false and the mark is never cleared by a later frame.
    ...(d.declined === true && { declined: true }),
    ...(d.classifier_approved === true && { classifier_approved: true }),
    ...(d.classifier_note !== undefined && { classifier_note: d.classifier_note }),
  };
  // A frame's input is whole (only a disk or snapshot read cuts one), so its cut mark goes.
  if (d.input !== undefined && next.truncated?.input_bytes !== undefined) {
    const { input_bytes: _whole, ...rest } = next.truncated;
    if (Object.keys(rest).length === 0) {
      delete next.truncated;
    } else {
      next.truncated = rest;
    }
  }
  return next;
}

/** Publish a FETCHED window's settled tool calls at the cards already mounted for them; a mounted
 *  running call only gets the page's input when its card shows a snapshot-cut one. A call the
 *  card is ALREADY showing is skipped, and that guard is load-bearing rather than a saving: the
 *  card's own effect guards on OBJECT IDENTITY (`messages-tools.ts` `mountToolCallCard`), and
 *  this publishes the freshly decoded object, which is never the one the card mounted with. */
export function republishWindowToolCalls(chatID: string, turnIDs: readonly string[]): void {
  const s = get(chatID);
  if (s === undefined) {
    return;
  }
  for (const turnID of turnIDs) {
    const state = s.turns.get(turnID);
    if (state === undefined) {
      continue;
    }
    noteTurnInputs(chatID, state);
    const settled = new Map<string, EntryToolResult>();
    for (const e of state.entries) {
      const result = payloadOf(e, "tool_result");
      const callID = result === undefined ? null : callIDOfToolResult(e.id);
      if (result !== undefined && callID !== null) {
        settled.set(callID, result);
      }
    }
    for (const e of state.entries) {
      const call = payloadOf(e, "tool_call");
      if (call === undefined) {
        continue;
      }
      const result = settled.get(e.id);
      const shown =
        peekToolCallSig(chatID, turnID, call.id) ?? runningToolCall(chatID, turnID, call.id);
      // A running call's fetched value is its create (no read serves a call's live state), so a
      // shown card holds it plus every frame folded since; only a snapshot-cut input is healed.
      if (shown !== undefined && result === undefined) {
        const healed = healedInput(shown, call);
        if (healed !== undefined) {
          publishRunningToolCall(chatID, turnID, healed);
        }
        continue;
      }
      if (result !== undefined) {
        forgetRunningToolCall(chatID, turnID, call.id);
        forgetToolSilence(chatID, call.id);
      }
      const next = settledToolCall(call, result);
      if (shown !== undefined && paintsTheSame(shown, next)) {
        continue;
      }
      republishToolCall(chatID, turnID, next);
    }
    foldHeldProgress(chatID, turnID);
  }
}

/** `shown` with the page create's input and preview marks, keeping every folded frame; undefined when
 *  `shown` carries no input cut (a frame's input already replaced it) or already shows the input. */
function healedInput(shown: ToolCall, call: EntryToolCall): ToolCall | undefined {
  if (
    shown.truncated?.input_bytes === undefined ||
    JSON.stringify(shown.input) === JSON.stringify(call.input)
  ) {
    return undefined;
  }
  const { truncated: _cut, has_full: _preview, ...rest } = shown;
  return {
    ...rest,
    input: call.input,
    ...(call.truncated !== undefined && { truncated: call.truncated }),
    // The marks describe the input they came with; what the input lacks is the store's record.
    ...(call.has_full === true && { has_full: true }),
  };
}

/** A tool call as the card should paint it: the call as created, with its `tool_result`'s
 *  settled value over the top. The result carries no id of its own — the pairing is the entry id
 *  (`entry-ids.ts`) — so this is the one place the two halves are joined. */
export function settledToolCall(
  call: EntryToolCall,
  result: EntryToolResult | undefined,
): ToolCall {
  if (result === undefined) {
    return call;
  }
  return {
    ...call,
    // `status` is required on the result, so it always wins: the initial value on the call is a
    // starting state rather than a verdict.
    status: result.status,
    ...(result.title !== undefined && { title: result.title }),
    ...(result.card_title !== undefined && { card_title: result.card_title }),
    ...(result.loaded !== undefined && { loaded: result.loaded }),
    ...(result.kind !== undefined && { kind: result.kind }),
    ...(result.output !== undefined && { output: result.output }),
    ...(result.output_spans !== undefined && { output_spans: result.output_spans }),
    ...(result.diffs !== undefined && { diffs: result.diffs }),
    ...(result.locations !== undefined && { locations: result.locations }),
    ...(result.input !== undefined && { input: result.input }),
    ...(result.duration_ms !== undefined && { duration_ms: result.duration_ms }),
    ...(result.terminal_id !== undefined && { terminal_id: result.terminal_id }),
    ...(result.workflow_id !== undefined && { workflow_id: result.workflow_id }),
    ...(result.created_session !== undefined && { created_session: result.created_session }),
    ...(result.checkpoint !== undefined && { checkpoint: result.checkpoint }),
    ...(result.disclosed !== undefined && { disclosed: result.disclosed }),
    ...(result.denial !== undefined && { denial: result.denial }),
    ...(result.offload !== undefined && { offload: result.offload }),
    ...(result.code_index !== undefined && { code_index: result.code_index }),
    ...(result.mcp_app !== undefined && { mcp_app: result.mcp_app }),
    ...(result.job !== undefined && { job: result.job }),
    ...(result.interaction !== undefined && { interaction: result.interaction }),
    ...(result.declined === true && { declined: true }),
    ...(result.printed === true && { printed: true }),
    ...(result.hook_refusal !== undefined && { hook_refusal: result.hook_refusal }),
    ...(result.classifier_approved === true && { classifier_approved: true }),
    ...(result.classifier_note !== undefined && { classifier_note: result.classifier_note }),
    ...(result.delegate_stop !== undefined && { delegate_stop: result.delegate_stop }),
    ...(result.agent_subtask_id !== undefined && { agent_subtask_id: result.agent_subtask_id }),
    // The served preview marks of the result, whose cut output the card fetches whole on open.
    ...(result.has_full === true && { has_full: true }),
    ...(result.output_bytes !== undefined && { output_bytes: result.output_bytes }),
  };
}

/** `call` with the delegate id and job its running value adopted since the create: KAS names a sub-agent session's
 *  child only on the move update, so until the result carries them they live in no entry. `call` itself when it
 *  names its delegate already or nothing adopted one. */
export function withRunningIdentity(chatID: string, turnID: string, call: ToolCall): ToolCall {
  if ((call.agent_subtask_id ?? "") !== "") {
    return call;
  }
  // Either value can be the one that adopted it: a card's signal is seeded from the create.
  const running = [
    runningToolCall(chatID, turnID, call.id),
    peekToolCallSig(chatID, turnID, call.id),
  ].find((c) => (c?.agent_subtask_id ?? "") !== "");
  const subtask = running?.agent_subtask_id ?? "";
  if (subtask === "") {
    return call;
  }
  return {
    ...call,
    agent_subtask_id: subtask,
    ...(call.job === undefined && running?.job !== undefined && { job: running.job }),
  };
}

/** Whether a mounted card built from `shown` would paint `next` identically: the fields
 *  `applyToolCallUpdate` READS, which is a narrower set than a `ToolCall`'s own — the titles and
 *  loaded ids, the output and the spans that style it, the diffs and the input a resting diff is drawn from, the
 *  status with its duration, a delegate's stop, the terminal id `linkTerminal` claims, the offload link, the
 *  code index's folder list, the app view, the refusal marks (declined, whether a denial is held: the card adopts the first one only, and the hook refusal), the
 *  answered fact, the safety check's marks, the preview marks a reveal reads and a hook's printed mark. */
export function paintsTheSame(shown: ToolCall, next: ToolCall): boolean {
  return (
    shown.title === next.title &&
    shown.card_title === next.card_title &&
    sameLoaded(shown.loaded, next.loaded) &&
    shown.status === next.status &&
    shown.duration_ms === next.duration_ms &&
    shown.output === next.output &&
    shown.input === next.input &&
    shown.delegate_stop === next.delegate_stop &&
    shown.terminal_id === next.terminal_id &&
    shown.created_session === next.created_session &&
    (shown.has_full === true) === (next.has_full === true) &&
    shown.output_bytes === next.output_bytes &&
    shown.offload?.path === next.offload?.path &&
    JSON.stringify(shown.code_index) === JSON.stringify(next.code_index) &&
    shown.mcp_app?.resource_uri === next.mcp_app?.resource_uri &&
    shown.job?.id === next.job?.id &&
    (shown.job?.end === undefined) === (next.job?.end === undefined) &&
    (shown.declined === true) === (next.declined === true) &&
    (shown.printed === true) === (next.printed === true) &&
    (shown.denial === undefined) === (next.denial === undefined) &&
    shown.hook_refusal?.hook === next.hook_refusal?.hook &&
    (shown.hook_refusal === undefined) === (next.hook_refusal === undefined) &&
    factOf(shown) === factOf(next) &&
    (shown.classifier_approved === true) === (next.classifier_approved === true) &&
    (shown.classifier_note ?? "") === (next.classifier_note ?? "") &&
    sameSpans(shown.output_spans, next.output_spans) &&
    sameDiffs(shown.diffs, next.diffs)
  );
}

function sameLoaded(a: ToolCall["loaded"], b: ToolCall["loaded"]): boolean {
  const x = a ?? [];
  const y = b ?? [];
  return x.length === y.length && x.every((r, i) => r.id === y[i]?.id);
}

function factOf(tc: ToolCall): string {
  return tc.interaction === undefined ? "" : interactionFact(tc.interaction);
}

/** Both sides are freshly decoded objects on the fetch path, so identity answers nothing and the
 *  fields are the comparison. */
function sameSpans(a: ToolCall["output_spans"], b: ToolCall["output_spans"]): boolean {
  const x = a ?? [];
  const y = b ?? [];
  return (
    x.length === y.length &&
    x.every((s, i) => {
      const t = y[i];
      if (t === undefined) {
        return false;
      }
      return (
        s.start === t.start &&
        s.end === t.end &&
        s.fg === t.fg &&
        s.bg === t.bg &&
        s.attrs === t.attrs
      );
    })
  );
}

function sameDiffs(a: ToolCall["diffs"], b: ToolCall["diffs"]): boolean {
  const x = a ?? [];
  const y = b ?? [];
  return (
    x.length === y.length &&
    x.every((d, i) => {
      const e = y[i];
      if (e === undefined) {
        return false;
      }
      return d.path === e.path && d.old_text === e.old_text && d.new_text === e.new_text;
    })
  );
}

/** Note the bulk read's input on the call's record and, when that changed it, publish a fresh copy
 *  of the call so a mounted card re-reads the record: its effect guards on object identity. */
export function noteBulkInput(
  chatID: string,
  turnID: string,
  toolID: string,
  input: unknown,
): void {
  const before = toolInputRecord(chatID, turnID, toolID);
  noteToolInput(chatID, turnID, toolID, { from: "bulk", input });
  const shown = peekToolCallSig(chatID, turnID, toolID);
  if (shown !== undefined && toolInputRecord(chatID, turnID, toolID) !== before) {
    republishToolCall(chatID, turnID, { ...shown });
  }
}

/** Push a tool call's new value at whatever is rendering it, and schedule the narrowest pass
 *  that can show it. Shared by the live progress path and the fetched window so the two cannot
 *  disagree about which pass a tool update needs. */
function republishToolCall(chatID: string, turnID: string, call: ToolCall): void {
  const state = get(chatID)?.turns.get(turnID);
  if (state !== undefined) {
    touchTurn(state);
  }
  const sig = toolCallSigs.get(toolCallSigKey(chatID, turnID, call.id));
  if (sig !== undefined) {
    sig.value = call;
    // The card's own effect repaints it; the tool paint refreshes the owning turn's keyed state
    // only — never a projection, never a mount.
    scheduleMessages(chatID, "tool", turnID);
  } else {
    // Signal-absent fallback: nothing is mounted, so the full pass puts the update on screen —
    // unless nothing is MEANT to be, which is a laned call.
    scheduleMessages(chatID, entryCause(call.agent_subtask_id));
  }
}

export function contextSizeFor(modelID: string): number {
  return MODEL_CONTEXT_SIZES.get(modelID) ?? 0;
}

export function defaultUsage(): Usage {
  return {
    context_size: 0,
    credits: 0,
    last_turn_ms: 0,
  };
}
