// Who holds the connection is the library's `attachToWorker` ladder: one SharedWorker per browser
// profile (sse-worker.ts) that this tab attaches to over a port, or this tab's own stream when no
// worker can be had.

import {
  type Changed,
  type DigestResult,
  type Frame,
  type LifecycleEvent,
  type Removed,
  type RevalidateContext,
  type SharedWorkerLike,
  type TabAttachment,
  type TabFallback,
  type TabRevalidateContext,
  attachToWorker,
  createDigestClient,
  createStream,
} from "@cplieger/sse";

import { registerCleanup } from "./actions/index.js";
import { BUS_FRAME_GAP, BUS_PAGE_RESUMED, BUS_RECONCILE, decodeEnvelope, emitBus } from "./bus.js";
import { asOf, stamp } from "./turn-liveness.js";
import { _resetFramesForTest, flushFrames, queueFrame } from "./frame-dispatch.js";
import { inventoryHeld } from "./git-prs-state.js";
import { mcpState } from "./mcp-state.js";
import { isMirrorKind } from "./mirror.js";
import { rawWorkflowID, runContentOf, runScopeOf } from "./run-content-frame.js";
import { refetchLiveRuns, rereadHeldRuns, runTurnHeldSeq } from "./run-store.js";
import {
  rescopeOwed,
  runContentScoped,
  setScopePresenter,
  type ScopeOutcome,
} from "./run-content-scope.js";
import { requestRunTurnRange } from "./run-turn-range.js";
import { setSSEStatus } from "./send-state.js";
import { noteServerEpoch } from "./server-epoch.js";
import { fetchCatalog } from "./session-catalog.js";
import { chatHoldingTurn, get } from "./store.js";
import { loadList, loadMessages, requestTurnRange, scheduleListRetry } from "./store-load.js";
import { adoptSubscriptionTag, persistedTag, tagWrittenElsewhere } from "./sse-tag.js";
import { onReadsStopped, readsStopped } from "./read-gate.js";
import {
  forgetSubject,
  hasSubject,
  heldVersion,
  observeStamp,
  setObserveSink,
  versionMap,
} from "./subject-versions.js";
import { listTabs } from "./tabs-sync.js";
import type { ConnectionStatus, ServerEvent, SubjectStamp } from "./types.js";

/** Applies one event; answers true when a handler threw, so its stamp stays unobserved. */
type MsgHandler = (evt: ServerEvent) => boolean | undefined;
type StatusHandler = (s: ConnectionStatus) => void;

/** The digest's own budget, matching the server's `RouteTimeout` on `POST /api/sync`. */
const DIGEST_TIMEOUT_MS = 10_000;

/** How long the hydration gate waits for `markHydrated` before releasing what it held anyway.
 *  Generous, because it is racing three sequential HTTP round-trips (settings, whoami, the chat
 *  list) on a cold container, and the cost of expiring early is only that the store's own
 *  missing-session guards drop the frames — which is exactly the behaviour the gate replaced. */
const HYDRATE_TIMEOUT_MS = 20_000;

/** A busy workspace's connect hook is a handful of frames, so reaching this means hydration is not
 *  coming and the stream should move rather than grow a buffer without bound. */
const MAX_PENDING_FRAMES = 2000;

let onMsg: MsgHandler = () => {
  /* noop */
};
let onStatus: StatusHandler = () => {
  /* noop */
};

/** This tab's seat: attached to the profile's worker host, or running the per-tab stream when
 *  the ladder gave up on the worker. */
let attachment: TabAttachment | null = null;

/** Set once this tab left the stream for a reload (`leaveStream`). Its status stays the last one
 *  the stream reported: its writes still reach the server. */
let left = false;

/** The SSE-Client tag this tab presents for the profile, whichever seat it holds. */
let presented = "";

/** Removes the `storage` listener that keeps `presented` on the profile's persisted tag. */
let storageListener: AbortController | null = null;

/** A worker spawner standing in for `new SharedWorker(...)`, so a suite can attach this tab to a
 *  host it holds in the page. */
let spawnOverride: (() => SharedWorkerLike) | null = null;

/** Whether the chat store has been populated, so a frame can find the chat it names. */
let hydrated = false;
/** Frames that arrived before hydration, in arrival order. */
let pending: { readonly evt: ServerEvent; readonly at: number }[] = [];
/** Watchdog that opens the gate if hydration never reports in. */
let hydrateTimer: ReturnType<typeof setTimeout> | null = null;
/** Refusals whose repair, a fresh hello, was asked for, keyed by subject and chat (`refusalKey`).
 *  A refusal of a key already here keeps what applied until a frame of that key applies, so a
 *  handler that throws for one chat on every live frame or every hello cannot reconnect the
 *  stream in a loop. */
const helloAsked = new Set<string>();

const digest = createDigestClient({ url: "/api/sync", timeoutMs: DIGEST_TIMEOUT_MS });

function statusOf(kind: string): ConnectionStatus {
  switch (kind) {
    case "connecting":
      return "connecting";
    case "open":
      return "connected";
    default:
      return "disconnected";
  }
}

function onLifecycle(ev: LifecycleEvent): void {
  switch (ev.kind) {
    // Each frame-delivery gap draws the own-turn void line at its receipt. A
    // non-resumed hello reaches the tab before that connection's frames and runs (`sse-gap-order.test.ts`), and a
    // seat-change record before the new seat delivers.
    case "hello":
      noteServerEpoch(ev.epoch);
      if (!ev.resumed) {
        emitBus(BUS_FRAME_GAP, { at: stamp() });
      }
      console.debug("[sse]", JSON.stringify(ev));
      return;
    case "worker_spawned":
    case "worker_recovered":
    case "worker_unavailable":
      emitBus(BUS_FRAME_GAP, { at: stamp() });
      console.debug("[sse]", JSON.stringify(ev));
      return;
    case "port_repaired":
      // The record reaches every port and names none, so every tab voids; the host reconnects its stream once
      // (`sse-worker-host.ts`), and that connection's handshake restates every chat.
      emitBus(BUS_FRAME_GAP, { at: stamp() });
      console.debug("[sse]", JSON.stringify(ev));
      return;
    case "bad_cursor":
      // The stream dropped a frame; its owner reconnects with no cursor so a fresh hello restates every chat: the
      // host for its own, this tab for the per-tab stream it holds.
      emitBus(BUS_FRAME_GAP, { at: stamp() });
      if (attachment?.mode() === "fallback") {
        attachment.reconnect({ resetCursor: true });
      }
      console.debug("[sse]", JSON.stringify(ev));
      return;
    case "state":
      if (left) {
        return;
      }
      onStatus(statusOf(ev.to));
      if (ev.to === "open") {
        rescopeOwed();
      }
      return;
    case "frame_rejected": {
      // No gap: the stream re-reads what the frame would have moved (`applyFrame`), a page newer than what it missed.
      const msg = ev.error instanceof Error ? ev.error.message : String(ev.error);
      console.error(`sse: decoder rejected ${ev.type}:`, msg);
      return;
    }
    case "scope_refused":
    case "deliver_failed":
    case "auth_lost":
      // The stream fell back to every run's frames (each tab's predicate still drops a run it does
      // not show), a tab's predicate threw, or the stream stopped.
      console.warn("[sse]", JSON.stringify(ev));
      return;
    default:
      console.debug("[sse]", JSON.stringify(ev));
  }
}

/** Hold every incoming frame until the chat store is populated, then release them in arrival
 *  order. The connect hook's two snapshots are sent once per connection, so a frame an empty
 *  store drops has no second chance — and ORDER is load-bearing, because an `entry_delta`
 *  released before the `entry_opened` it extends is refused as a hole. */
function holdUntilHydrated(): void {
  hydrated = false;
  pending = [];
  if (hydrateTimer !== null) {
    clearTimeout(hydrateTimer);
  }
  // Never wedge the stream on a hydration that failed (an auth bounce, a dead /api/chats). The gate
  // is an ordering aid, not a correctness requirement: the store's missing-session guards still
  // hold underneath it.
  hydrateTimer = setTimeout(() => {
    if (!hydrated) {
      console.warn("sse: hydration did not report in, releasing held frames");
      markHydrated();
    }
  }, HYDRATE_TIMEOUT_MS);
}

/** Open the gate and drain. Idempotent, and once open it stays open — a reconnect does not
 *  re-hold, because by then the store is populated and the fresh hello's own revalidation is the
 *  recovery path. */
export function markHydrated(): void {
  if (hydrateTimer !== null) {
    clearTimeout(hydrateTimer);
    hydrateTimer = null;
  }
  if (hydrated) {
    return;
  }
  hydrated = true;
  const held = pending;
  pending = [];
  for (const { evt, at } of held) {
    queueFrame(() => {
      asOf(at, () => {
        deliver(evt);
      });
    });
  }
}

/** The library's `onFrame`: decode, then queue or hold. A throw here rejects the frame: the
 *  library advances the cursor past it and asks for a full run, which reads the whole state. */
function applyFrame(frame: Frame): void {
  let evt: ServerEvent;
  try {
    evt = decodeEnvelope(JSON.parse(frame.data));
  } catch (e) {
    salvageUndecodable(frame.data, e);
    throw e;
  }
  // Stamped when the adapter receives it, so a frame applied later still predates a page GET that started
  // meanwhile. A frame the stream held for a run is newer than that run's reads, which is safe because every
  // later change reaches the client as a later frame.
  const at = stamp();
  if (!hydrated) {
    pending.push({ evt, at });
    if (pending.length >= MAX_PENDING_FRAMES) {
      // A queue this long means hydration is not coming. Late is better than dropped, and the
      // store's own missing-session guards are the floor.
      console.warn(`sse: ${String(pending.length)} frames held, releasing early`);
      markHydrated();
    }
    return;
  }
  queueFrame(() => {
    asOf(at, () => {
      deliver(evt);
    });
  });
}

/** Dispatch one envelope to the bus and THEN observe its stamp: a version is recorded after the
 *  state it certifies is applied, never before. A handler that threw leaves the stamp unobserved
 *  and re-reads the subject, as a refused frame does. */
function deliver(evt: ServerEvent): void {
  if (readsStopped()) {
    // A page leaving for another process certifies no stamp and repairs nothing. The route still
    // sees the frame, for a `connected` frame's build (build-check.ts `checkingBuild`).
    onMsg(evt);
    return;
  }
  if (evt.type === "subject_changed") {
    // The refused frame's projection moved and nothing carried it; the action is the refetch and
    // the stamp is deliberately NOT observed, so the digest still names it if the refetch fails.
    if (evt.subject?.kind === "runs") {
      // The `run_progress` frames a run's tree applies carry no subject, so a refused `runs` frame
      // is the one signal that they may have been refused with it.
      rereadHeldRuns();
    }
    repair(evt.subject, evt.chat_id);
    return;
  }
  const run = runContentOf(evt);
  if (run !== "" && !runContentScoped(run)) {
    // Its stamp is not observed either: nothing here holds what it would certify.
    return;
  }
  if (coveredByHeldList(evt)) {
    return;
  }
  const threw = onMsg(evt) === true;
  const subject = evt.subject;
  if (subject === undefined) {
    return;
  }
  if (threw) {
    // A mirror's projection is held whenever it has applied a frame; any other projection only
    // while this client holds what the stamp certifies, else there is nothing to repair.
    if (isMirrorKind(subject.kind) || projectionHeld(subject)) {
      repair(subject, evt.chat_id);
    }
    return;
  }
  helloAsked.delete(refusalKey(subject, evt.chat_id));
  if (subject.kind === "chats") {
    advanceChats(subject);
  } else if (projectionHeld(subject)) {
    observeStamp(subject);
  }
}

/** A held `chats` version means a complete list read advanced by contiguous frames: the server
 *  mints one version per change and sends it on at most one frame (internal/chat), so a frame past
 *  held+1 means a change was missed or is still on its way, and the list is read again. An unheld
 *  version stays unheld: the page's own list read is still owed (boot.ts `readUnheldChats`). */
function advanceChats(stamp: SubjectStamp): void {
  const held = heldVersion(stamp.kind, stamp.ref);
  if (held === undefined) {
    return;
  }
  const from = counterValue(held);
  const to = counterValue(stamp.version);
  if (from !== undefined && to !== undefined && to <= from) {
    return;
  }
  if (from !== undefined && to === from + 1) {
    observeStamp(stamp);
    return;
  }
  forgetSubject(stamp.kind, stamp.ref);
  // Once forgotten, no frame or digest asks for the list again, so a failed read needs the ladder.
  void loadList().then((ok) => {
    if (!ok) {
      scheduleListRetry();
    }
  });
}

/** Whether the held list already holds a `chats` frame's change. A list is stamped with the
 *  version read before its scan (internal/chat `listStamped`) and a frame advances it by one only,
 *  so the held list covers every change at or below its version, and an older create or update
 *  would rewrite a newer header or bring back a deleted chat. A delete still applies: removing an
 *  absent row is idempotent, and its cleanups key on the id. */
function coveredByHeldList(evt: ServerEvent): boolean {
  const stamp = evt.subject;
  if (stamp?.kind !== "chats" || evt.type === "chat_deleted") {
    return false;
  }
  const held = heldVersion(stamp.kind, stamp.ref);
  const from = held === undefined ? undefined : counterValue(held);
  const to = counterValue(stamp.version);
  return from !== undefined && to !== undefined && to <= from;
}

/** A server counter version (`internal/subject` `BumpCounter`), undefined for any other string. */
function counterValue(version: string): number | undefined {
  if (!/^\d{1,15}$/.test(version)) {
    return undefined;
  }
  return Number(version);
}

/** What threw, not which frame: every live `chat_status` frame carries a new `status` version
 *  with an empty ref, so a key without the chat would let each one reset the stream. */
function refusalKey(stamp: SubjectStamp, chatID: string | undefined): string {
  return `${stamp.kind}\0${stamp.ref}\0${chatID ?? ""}`;
}

/** A refused frame's path: run the subject's action and, when that action is a fresh hello,
 *  reconnect for it, once per `refusalKey` until a frame of that key applies. */
function repair(subject: SubjectStamp | undefined, chatID: string | undefined): void {
  if (subject === undefined) {
    return;
  }
  runStampAction(subject).then(
    (hello) => {
      if (!hello) {
        return;
      }
      const key = refusalKey(subject, chatID);
      if (helloAsked.has(key)) {
        console.warn(
          `sse: ${subject.kind} refused while its fresh hello is asked or already ran, keeping what applied`,
        );
        return;
      }
      helloAsked.add(key);
      attachment?.reconnect({ resetCursor: true });
    },
    (e: unknown) => {
      console.warn(`sse: re-reading ${subject.kind} failed:`, e);
    },
  );
}

/** Whether this client holds the projection a stamp certifies. A mirror observes its own
 *  subject's stamps, after it applied the frame, so a frame it refused records nothing. */
function projectionHeld(stamp: SubjectStamp): boolean {
  if (isMirrorKind(stamp.kind)) {
    return false;
  }
  switch (stamp.kind) {
    case "chat":
      return get(stamp.ref)?.residency === "loaded";
    case "live_turn": {
      const chatID = chatHoldingTurn(stamp.ref);
      return chatID !== "" && get(chatID)?.residency === "loaded";
    }
    case "run_turn":
      return runTurnHeldSeq(runTurnWorkflow(stamp.ref), runTurnID(stamp.ref)) !== undefined;
    case "forge_inventory":
      return inventoryHeld();
    case "chats":
      // Unheld, the page's own list read is still owed, and a repair read would abort it.
      return hasSubject(stamp.kind, stamp.ref);
    default:
      return true;
  }
}

/** The newest `seq` this client holds for a turn, which is what a `live_turn` repair asks past.
 *  `entries[i].seq === i` is the store's invariant, so the length answers it; a turn held with
 *  no entries answers `undefined`, which asks for the whole turn. */
function newestHeldSeq(chatID: string, turnID: string): number | undefined {
  const held = get(chatID)?.turns.get(turnID);
  return held === undefined || held.entries.length === 0 ? undefined : held.entries.length - 1;
}

/** The workflow id half of a `run_turn` ref, which the server spells `<workflowID>/<turn>`
 *  (`internal/subject`). A ref with no separator names no run and answers "". */
function runTurnWorkflow(ref: string): string {
  const at = ref.indexOf("/");
  return at < 0 ? "" : ref.slice(0, at);
}

/** The turn id half of the same ref, split on the FIRST separator: a workflow id carries none
 *  and a turn id is what follows, whatever it holds. A ref with no separator answers "". */
function runTurnID(ref: string): string {
  const at = ref.indexOf("/");
  return at < 0 ? "" : ref.slice(at + 1);
}

/** The turn a frame names, read off the RAW payload because nothing decoded. Three spellings,
 *  one per event shape: `turn` on a delta, a seal and the two live replaces, `entry.turn` on the
 *  three entry-bearing events, `open.turn` on `entry_opened`. */
function rawTurnID(payload: unknown): string {
  if (typeof payload !== "object" || payload === null) {
    return "";
  }
  const o = payload as Record<string, unknown>;
  const direct = o["turn"];
  if (typeof direct === "string") {
    return direct;
  }
  for (const key of ["entry", "open"]) {
    const sub = o[key];
    if (typeof sub === "object" && sub !== null) {
      const turn = (sub as Record<string, unknown>)["turn"];
      if (typeof turn === "string") {
        return turn;
      }
    }
  }
  return "";
}

/** Ask for the turn an undecodable frame named, on whichever log holds it: a chat's frame
 *  carries a chat id and a run's carries an empty one plus its own `workflow_id`, and each has a
 *  range read of its own. A frame naming no turn at all is warned about and dropped. */
function salvageUndecodable(data: string, err: unknown): void {
  let type: string;
  let chatID: string;
  let turnID: string;
  let workflowID: string;
  try {
    const o = JSON.parse(data) as Record<string, unknown>;
    type = typeof o["type"] === "string" ? o["type"] : "";
    chatID = typeof o["chat_id"] === "string" ? o["chat_id"] : "";
    turnID = rawTurnID(o["payload"]);
    workflowID = rawWorkflowID(o["payload"]);
  } catch {
    console.warn("sse: frame is not JSON, dropped");
    return;
  }
  // The decoder's message names the field that refused, which is the half of the warn a reader can
  // act on.
  const why = err instanceof Error ? err.message : String(err);
  if (turnID === "") {
    console.warn(`sse: ${type} did not decode (${why}), it named no turn to re-read`);
    return;
  }
  if (chatID !== "") {
    console.warn(`sse: ${type} did not decode (${why}), asking for turn ${turnID} of ${chatID}`);
    requestTurnRange(chatID, turnID);
    return;
  }
  if (workflowID !== "" && !runContentScoped(workflowID)) {
    // The run's entry into the scope catches its open turns up.
    console.warn(`sse: ${type} did not decode (${why}), run ${workflowID} is not shown here`);
    return;
  }
  // A run's frame: the whole turn, because a frame that did not decode says nothing about what this
  // client already holds and the run's read answers a held prefix as redeliveries.
  if (workflowID !== "") {
    console.warn(
      `sse: ${type} did not decode (${why}), asking for turn ${turnID} of run ${workflowID}`,
    );
    requestRunTurnRange(workflowID, turnID);
    return;
  }
  console.warn(`sse: ${type} did not decode (${why}), turn ${turnID} named no chat and no run`);
}

/** The refetch a moved subject earns, as a promise the revalidation awaits. `pending` and
 *  `status` have no read of their own: only the connect hook sends their whole set, so their
 *  action is a fresh hello. They resolve `true` and the caller runs that hello LAST, after every
 *  other refetch has settled, instead of this reconnecting itself. */
function runStampAction(stamp: SubjectStamp, signal?: AbortSignal): Promise<boolean> {
  switch (stamp.kind) {
    case "chats":
      return loadList(signal).then(() => false);
    case "tabs":
      return listTabs(signal).then(() => false);
    case "chat":
      return loadMessages(stamp.ref, undefined, signal).then(() => false);
    case "live_turn": {
      // The ref is a TURN id, so the repair is that turn's range read rather than the whole window:
      // a turn whose version moved is one this client holds entries for, and the read asks for the
      // entries past the newest `seq` it has.
      const chatID = chatHoldingTurn(stamp.ref);
      if (chatID !== "") {
        requestTurnRange(chatID, stamp.ref, newestHeldSeq(chatID, stamp.ref));
      }
      return Promise.resolve(false);
    }
    case "run_turn": {
      // A step's turn moved or closed, and the repair is that turn's range read — the twin of the
      // `live_turn` arm above over the run's own log, asking past the newest `seq` this client
      // holds.
      const workflowID = runTurnWorkflow(stamp.ref);
      const turnID = runTurnID(stamp.ref);
      if (workflowID !== "" && turnID !== "") {
        requestRunTurnRange(workflowID, turnID, runTurnHeldSeq(workflowID, turnID));
      }
      return Promise.resolve(false);
    }
    case "runs":
      return refetchLiveRuns(signal).then(() => false);
    case "mcp_status":
      return mcpState.refetchStatus(signal).then(() => false);
    case "mcp_identity_provider":
      return mcpState.refetchIdentityProvider(signal).then(() => false);
    case "catalog":
      return fetchCatalog(signal === undefined ? {} : { signal }).then(() => false);
    case "forge_inventory":
      // One read answers every connection's entry; the git view is a lazy chunk.
      return import("./git-prs-tab.js")
        .then(({ refreshPRs }) => refreshPRs(signal))
        .then(
          () => false,
          () => false,
        );
    case "pending":
    case "status":
      return Promise.resolve(true);
    default:
      return Promise.resolve(false);
  }
}

/** Whether a run's cause is the page coming back, which is when the active view whose kind has
 *  no digest subject refreshes. */
function isWake(cause: RevalidateContext["cause"]): boolean {
  return cause === "visible" || cause === "pageshow" || cause === "online";
}

/** The page came back and no run has refreshed its view since. */
let woke = false;

/** Whether this run is the first after the page came back. The library keeps a queued run a hello's when a wake joins
 *  it, so the cause alone would miss that wake. */
function takeWake(cause: RevalidateContext["cause"]): boolean {
  const took = isWake(cause) || woke;
  woke = false;
  return took;
}

function followWakes(signal: AbortSignal): void {
  woke = false;
  document.addEventListener(
    "visibilitychange",
    () => {
      woke ||= document.visibilityState === "visible";
    },
    { signal },
  );
  window.addEventListener(
    "pageshow",
    (e) => {
      woke ||= e.persisted;
    },
    { signal },
  );
}

/** Every fetch takes `signal`, so `stop()` and the revalidation timeout cancel them and
 *  `reconnect()` does not. Resolves to whether `pending` or `status` moved. */
async function applyVerdict(
  changed: readonly Changed[],
  removed: readonly Removed[],
  signal: AbortSignal,
): Promise<boolean> {
  const versions = versionMap();
  const work: Promise<boolean>[] = [];
  const fetched = new Set<string>();
  const refetch = (kind: string, ref: string): void => {
    // BY KIND: a `chat` is a window GET and a `live_turn` is one turn's range read, so the two no
    // longer collapse onto each other. A subject named twice still earns one.
    const key = `${kind}\0${ref}`;
    if (fetched.has(key)) {
      return;
    }
    fetched.add(key);
    work.push(runStampAction({ kind, ref, version: "" }, signal));
  };
  for (const entry of changed) {
    refetch(entry.kind, entry.ref);
  }
  for (const entry of removed) {
    versions.forget(entry);
    if (entry.kind === "chat") {
      onMsg({ type: "chat_deleted", chat_id: "", payload: { id: entry.ref } });
    } else if (entry.kind === "live_turn") {
      // That turn is no longer open. The range read is what brings its `turn_close` in, which is
      // the entry every settled surface reads; the ref is the turn id.
      refetch("live_turn", entry.ref);
    } else if (entry.kind === "run_turn") {
      // A step's turn closed while this client was away, which is what stops it reading as live for
      // the tab's life: the stamp is forgotten above and the run is re-read.
      refetch("run_turn", entry.ref);
    }
  }
  // Every GET first; the hello the caller may run cancels nothing that is still in flight.
  const settled = await Promise.allSettled(work);
  return settled.some((r) => r.status === "fulfilled" && r.value);
}

/** The last step of the per-tab stream's run when `pending` or `status` moved: those two sets
 *  reach a client only through a hello's connect hook, so the stream connects again with no
 *  cursor and the fresh hello carries both. */
function helloIfMoved(ctx: RevalidateContext, moved: boolean): void {
  if (moved && ctx.cause !== "hello") {
    attachment?.reconnect({ resetCursor: true });
  }
}

/** The per-tab stream's `revalidate`: this tab owns the connection and the map it digests. */
async function revalidate(ctx: RevalidateContext): Promise<void> {
  // The digest then presents every stamp a frame that has arrived carries.
  flushFrames();
  if (readsStopped()) {
    return;
  }
  // Before the wake, so the run tab's wake refresh finds this read out (`readRunUnlessOut`).
  rereadHeldRuns();
  if (takeWake(ctx.cause)) {
    // FIRST: the active view whose kind has no digest subject (a run tree, a file listing)
    // refreshes on wake as it always has, and it would otherwise stay stale until the reader
    // switched tabs.
    emitBus(BUS_PAGE_RESUMED);
  }
  if (ctx.full) {
    // The map was cleared by a new epoch, or a frame was refused: what is held says nothing, so the
    // whole projection is re-read. A fresh hello's own hook frames follow and carry the pending and
    // waiting-status sets.
    emitBus(BUS_RECONCILE, { cause: `full:${ctx.cause}`, signal: ctx.signal });
    return;
  }
  const versions = versionMap();
  const snapshot = versions.snapshot();
  if (snapshot.held.length === 0) {
    // Nothing to ask about, and the answer to an empty question is empty.
    return;
  }
  const result: DigestResult = await digest.check(snapshot, ctx.signal);
  // A hello naming another process can land while the digest is out.
  if (readsStopped()) {
    return;
  }
  if (result.kind === "must_refetch") {
    // A page leaving for another process emits no reconcile whose reads would be refused.
    noteServerEpoch(result.epoch);
    if (readsStopped()) {
      return;
    }
    // Bind FIRST, so the loaders the reconcile runs refill the map at the new epoch instead of
    // being refused as stale.
    versions.bind(result.epoch);
    emitBus(BUS_RECONCILE, { cause: "must_refetch", signal: ctx.signal });
    return;
  }
  helloIfMoved(ctx, await applyVerdict(result.changed, result.removed, ctx.signal));
}

/** The body the worker host routes to this tab (`revalidate_run`). The host digested for the
 *  profile and the context carries its verdict; this tab's map follows the host's epoch, and an
 *  epoch that dropped what this tab held makes the run full. The run's cause is the PROFILE's,
 *  so the wake refresh runs only in a visible tab. */
async function tabRevalidate(ctx: TabRevalidateContext): Promise<void> {
  flushFrames();
  noteServerEpoch(ctx.epoch ?? "");
  if (readsStopped()) {
    return;
  }
  rereadHeldRuns();
  const versions = versionMap();
  const dropped = ctx.epoch === null ? 0 : versions.bind(ctx.epoch);
  if (document.visibilityState === "visible" && takeWake(ctx.cause)) {
    emitBus(BUS_PAGE_RESUMED);
  }
  if (ctx.full || dropped > 0) {
    emitBus(BUS_RECONCILE, { cause: `full:${ctx.cause}`, signal: ctx.signal });
    return;
  }
  const changed = (ctx.changed ?? []).filter((entry) => versions.has(entry));
  const removed = (ctx.removed ?? []).filter(
    (entry) => entry.kind === "chat" || versions.has(entry),
  );
  await applyVerdict(changed, removed, ctx.signal);
}

/** Whether this page can take the worker path: the engine has SharedWorker and the build shipped
 *  a worker script. The library's own presence test is overridden so the second condition folds
 *  in. */
function workerAvailable(): boolean {
  const scope = globalThis as { readonly SharedWorker?: unknown };
  return typeof scope.SharedWorker !== "undefined" && __SSE_WORKER_URL__ !== "";
}

/** Construct the profile's worker by its content-hashed URL. The same three options on every
 *  construction, first spawn and re-spawn alike: the constructor fires `error` and does not
 *  connect when they mismatch a live worker's at the same URL and name. */
function spawnWorker(): SharedWorker {
  const url = __SSE_WORKER_URL__;
  return new SharedWorker(url, {
    name: url.slice(url.lastIndexOf("/") + 1),
    type: "classic",
    credentials: "same-origin",
  });
}

/** The per-tab stream: the ladder's `fallback`, and the whole path where no worker exists. The
 *  library seeds its `SSE-Client` from the tag and starts it. */
function createTabStream(): TabFallback {
  const versions = versionMap();
  const headers: Record<string, string> = {};
  const stream = createStream({
    url: "/api/events",
    headers,
    versions,
    onFrame: applyFrame,
    onLifecycle,
    revalidate,
    // The receipt for every keepalive received, carrying SSE-Client: what lets the server read a
    // suspended or half-open profile gone at the alive window.
    alive: { url: "/api/events/alive" },
    scopeUrl: "/api/events/scope",
  });
  return { stream, versions, headers };
}

export function init(msg: MsgHandler, status: StatusHandler): void {
  attachment?.detach();
  onMsg = msg;
  onStatus = (s) => {
    setSSEStatus(s);
    status(s);
  };
  left = false;
  holdUntilHydrated();
  helloAsked.clear();
  presented = persistedTag();
  storageListener?.abort();
  storageListener = new AbortController();
  window.addEventListener("storage", onStorage, { signal: storageListener.signal });
  followWakes(storageListener.signal);
  // Every stamp this tab records is the profile's too: under the host it reaches the host's map
  // (one digest per profile), in fallback mode the attachment's own map is this one already.
  setObserveSink((subject, version, epoch) => {
    if (attachment?.mode() === "worker") {
      attachment.observe(subject, version, epoch);
    }
  });
  attachment = attachToWorker({
    supported: spawnOverride !== null || workerAvailable(),
    spawn: spawnOverride ?? spawnWorker,
    fallback: createTabStream,
    onFrame: applyFrame,
    onLifecycle,
    revalidate: tabRevalidate,
    tag: presented,
    // Broadcasts only until a run tab scopes the page to its run.
    scope: [],
  });
  onReadsStopped(leaveStream);
}

/** Ask for a new connection now, in place of the next try of the stream itself. */
export function reconnectStream(): void {
  attachment?.reconnect();
}

/** A page whose reads stopped routes no frame, so it gives up its seat: the server then reads the
 *  profile gone and pushes its notices. In worker mode the host stops the profile's stream once no
 *  tab is left on it (sse-worker-host.ts). */
function leaveStream(): void {
  left = true;
  attachment?.detach();
}

/** Ask the stream to deliver `run`'s topic to this tab ("" for broadcasts only). Never rejects:
 *  a rejected ask answers `owed` (a `superseded` one is only ever an ask `run-content-scope.ts`
 *  has already replaced), and before `init` there is no stream to ask yet. */
export function setPageScope(run: string): Promise<ScopeOutcome> {
  if (attachment === null) {
    return Promise.resolve("owed");
  }
  // An older host answers null and delivers everything, which covers the run too.
  return attachment.setScope(runScopeOf(run)).then(
    (): ScopeOutcome => "covered",
    (): ScopeOutcome => "owed",
  );
}
setScopePresenter(setPageScope);

/** The tag presented on the current connection. */
export function presentedTag(): string {
  return presented;
}

const presentedListeners = new Set<(tag: string) => void>();

/** Call `listener` with each new tag this page presents; returns its removal. */
export function onPresentedTag(listener: (tag: string) => void): () => void {
  presentedListeners.add(listener);
  return () => {
    presentedListeners.delete(listener);
  };
}

/** Adopt the tag of the push subscription this profile holds (sse-tag.ts). */
export async function adoptPushSubscription(
  sub: { readonly endpoint: string } | null,
): Promise<void> {
  await adoptSubscriptionTag(sub, presented, present);
}

/** The one writer of `presented` after `init`. */
function present(tag: string): void {
  if (tag === presented) {
    return;
  }
  presented = tag;
  attachment?.setTag(tag);
  for (const listener of presentedListeners) {
    listener(tag);
  }
}

/** Another page of the profile moved the persisted tag: in SharedWorker mode the host already
 *  reconnected, but this page's own reports still carry the old tag; in fallback mode its stream
 *  does too. */
function onStorage(event: StorageEvent): void {
  const tag = tagWrittenElsewhere(event);
  if (tag !== null) {
    present(tag);
  }
}

/** Undo `init` completely, for tests that boot the module more than once. `vi.resetModules()`
 *  cannot substitute in Browser Mode: the module map is URL-keyed, so a re-import hands back
 *  this instance with its stream live. */
// deadset:ignore DS1102 -- test seam: resets the stream attachment, worker override, sinks and hydrate timer
export function _resetForTest(): void {
  attachment?.detach();
  attachment = null;
  left = false;
  storageListener?.abort();
  storageListener = null;
  spawnOverride = null;
  setObserveSink(null);
  if (hydrateTimer !== null) {
    clearTimeout(hydrateTimer);
    hydrateTimer = null;
  }
  onMsg = () => {
    /* noop */
  };
  onStatus = () => {
    /* noop */
  };
  hydrated = false;
  pending = [];
  helloAsked.clear();
  _resetFramesForTest();
  presented = "";
}

/** Attach the next `init` to a host the suite holds instead of a SharedWorker. */
// deadset:ignore DS1102 -- test seam: replaces the SharedWorker spawn with a suite-held host
export function _spawnWorkerForTest(spawn: (() => SharedWorkerLike) | null): void {
  spawnOverride = spawn;
}

/** The two reconciliation bodies, reachable for their tests without a live stream or a live
 *  worker. */
// deadset:ignore DS1102 -- test seam: reconciles the subject-version map and the projections its digest repairs
export { revalidate as _revalidateForTest, tabRevalidate as _tabRevalidateForTest };

/** The lifecycle feed, reachable for its tests without a live stream or a live worker. */
// deadset:ignore DS1102 -- test seam: feeds the lifecycle records that draw the own-turn void line
export { onLifecycle as _lifecycleForTest };

registerCleanup(() => {
  attachment?.detach();
});
