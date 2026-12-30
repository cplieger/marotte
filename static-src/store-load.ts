// HTTP load operations for the session store: hydrates the state store.ts owns.

import { join } from "@cplieger/keyenc";

import type { Session, ChatHeader, TurnState } from "./types.js";
import { noteJobEnded } from "./job-state.js";
import { payloadOf } from "./turns.js";
import { apiGetTyped, apiGetTypedOrError } from "./api-client.js";
import {
  asArray,
  asObject,
  decodeArray,
  reqBool,
  reqRaw,
  type Decoder,
} from "./wire/validators.gen.js";
import {
  decodeChatHeader,
  decodeEntry,
  decodeLiveRev,
  decodeOpenEntry,
  decodeSubjectStamp,
} from "./wire/decoders.gen.js";
import { registerCleanup } from "./actions/index.js";
import {
  setSessions,
  derivedHasMore,
  get,
  getSessions,
  bumpMessages,
  clearEntrySignals,
  upsertHeader,
  republishWindowToolCalls,
  foldHeldProgress,
  dropHeldProgress,
  noteEntryInput,
  noteTurnInputs,
  settleToolResult,
  markWindowStale,
  setTurnOpen,
  thinkingOlderThan,
  livenessGap,
} from "./store.js";
import { clearTurnState } from "./turn-teardown.js";
import { liveTurnID, newerRun } from "./run-order.js";
import { framedSince, headerFrameMark } from "./header-frames.js";
import { forgetSubject, observeStamp } from "./subject-versions.js";
import { stamp } from "./turn-liveness.js";
import { mergeOpenTails } from "./open-tails.js";
import { noteTurnActivity } from "./silence.js";
import { settleWorkflowMessages, turnsInOrder } from "./workflow-delivery.js";
import type { Entry, LiveRev, OpenEntry, SubjectStamp } from "./wire/types.gen.js";
import { isSegment, seg } from "./path-segment.js";

const decodeChatListResponseLocal: Decoder<{ chats?: ChatHeader[]; subject?: SubjectStamp }> = (
  v,
) => {
  const o = asObject(v, "$.chat_list");
  const out: { chats?: ChatHeader[]; subject?: SubjectStamp } = {};
  if (o["chats"] !== undefined) {
    out.chats = decodeArray(o["chats"], decodeChatHeader, "$.chat_list.chats");
  }
  // The `chats` digest stamp, observed once the list is committed below. Optional: a server from
  // before the stamp still answers a usable list.
  if (o["subject"] !== undefined && o["subject"] !== null) {
    out.subject = decodeSubjectStamp(o["subject"]);
  }
  return out;
};

/** Describe a member the decoder refused, best-effort: an entry that did not decode may not
 *  carry the fields this line wants either, so every one of them is optional here. */
function describeMember(m: unknown): string {
  if (typeof m !== "object" || m === null) {
    return "a non-object member";
  }
  const o = m as Record<string, unknown>;
  const kind = typeof o["kind"] === "string" ? o["kind"] : "?";
  const id = typeof o["id"] === "string" ? o["id"] : "?";
  const turn = typeof o["turn"] === "string" ? o["turn"] : "?";
  return `${kind} ${id} of turn ${turn}`;
}

/** Decode a list of entries, DROPPING a member the generated decoder refuses: the `seq` gap it
 *  leaves reaches the same hole check every other gap does, and the warn IS the signal. The
 *  CONTAINER still throws — a reply whose `entries` is not an array is not one bad line. */
function decodeTolerant<T>(v: unknown, one: Decoder<T>, path: string): T[] {
  const out: T[] = [];
  const raw = asArray(v, path);
  for (let i = 0; i < raw.length; i++) {
    try {
      out.push(one(raw[i]));
    } catch (e) {
      console.warn(
        `${path}[${String(i)}]: dropped ${describeMember(raw[i])}:`,
        e instanceof Error ? e.message : String(e),
      );
    }
  }
  return out;
}

/** Optional-tolerant for the reason the `chats` stamp is: a server from before the list still
 *  answers a usable page. */
function decodeStamps(v: unknown, path: string): SubjectStamp[] {
  if (v === undefined || v === null) {
    return [];
  }
  return decodeArray(v, decodeSubjectStamp, path);
}

/** The single-chat GET: `{chat, entries, open_entries, has_more, live, live_rev, subject,
 *  draft, taken}`. `entries` is every entry of a window of WHOLE turns in FILE order and `open_entries`
 *  the in-memory tails of the open turns inside it, so the in-flight turn travels on the same
 *  channel as everything else and nothing is pushed on connect. */
const decodeChatGetResponseLocal: Decoder<{
  chat: ChatHeader;
  entries: Entry[];
  open_entries: OpenEntry[];
  has_more: boolean;
  live: boolean;
  live_rev: LiveRev;
  subject: SubjectStamp[];
  draft: string;
  taken: string;
  draft_source: string;
}> = (v) => {
  const o = asObject(v, "$.chat_get");
  return {
    chat: decodeChatHeader(o["chat"]),
    entries: decodeTolerant(o["entries"], decodeEntry, "$.chat_get.entries"),
    open_entries: decodeTolerant(o["open_entries"], decodeOpenEntry, "$.chat_get.open_entries"),
    has_more: reqBool(o, "has_more", "$.chat_get"),
    // The chat's OWN turn being open, from the turn registry and never from the log, at its revision.
    live: reqBool(o, "live", "$.chat_get"),
    live_rev: decodeLiveRev(reqRaw(o, "live_rev", "$.chat_get")),
    // One `chat` stamp plus one `live_turn` per open turn in the window, read under the same store
    // lock as the entries and the tails, so each certifies exactly what was served; an older page
    // carries the `chat` stamp alone. Observed after the commit.
    subject: decodeStamps(o["subject"], "$.chat_get.subject"),
    draft: typeof o["draft"] === "string" ? o["draft"] : "",
    // The words a resend took from the message box, which a device that missed the frame still holds.
    taken: typeof o["taken"] === "string" ? o["taken"] : "",
    draft_source: typeof o["draft_source"] === "string" ? o["draft_source"] : "",
  };
};

interface TurnRangeResponse {
  entries: Entry[];
  open_entries: OpenEntry[];
  subject: SubjectStamp[];
}

/** The range read: one turn's entries past `after` plus its open tails. */
const decodeTurnRangeResponseLocal: Decoder<TurnRangeResponse> = (v) => {
  const o = asObject(v, "$.turn_range");
  return {
    entries: decodeTolerant(o["entries"], decodeEntry, "$.turn_range.entries"),
    open_entries: decodeTolerant(o["open_entries"], decodeOpenEntry, "$.turn_range.open_entries"),
    subject: decodeStamps(o["subject"], "$.turn_range.subject"),
  };
};

/** The turns a page's entries describe, plus the gaps the walk could not fold in. */
interface PageTurns {
  turns: Map<string, TurnState>;
  /** The page's turn ids in FILE order, which is the order the transcript renders. */
  order: string[];
  /** Turn id to the highest `seq` the walk refused for it, `Infinity` for an open tail of a turn
   *  it did not open (no `seq` says what that tail needs). */
  holes: Map<string, number>;
}

/** Build the turn map by walking the page's entries in FILE order: a `turn_open` opens a
 *  `TurnState` and every other entry appends at the `seq` it carries. An entry whose `seq` is
 *  not the next one, or naming a turn this page did not open, is a HOLE rather than an append at
 *  the wrong index. Idempotent by turn id. */
function buildPageTurns(entries: readonly Entry[], open: readonly OpenEntry[]): PageTurns {
  const turns = new Map<string, TurnState>();
  const order: string[] = [];
  const holes = new Map<string, number>();
  for (const e of entries) {
    if (e.kind === "turn_open") {
      if (!turns.has(e.turn)) {
        turns.set(e.turn, { entries: [e], openEntries: new Map() });
        order.push(e.turn);
      }
      continue;
    }
    const state = turns.get(e.turn);
    if (state?.entries.length !== e.seq) {
      holes.set(e.turn, Math.max(holes.get(e.turn) ?? -1, e.seq));
      continue;
    }
    state.entries.push(e);
    if (e.kind === "turn_close") {
      // The one cached lookup, the same one `appendEntry` caches: `turnLive` reads it.
      state.closeAt = e.seq;
    }
  }
  seatOpenEntries(turns, holes, open);
  return { turns, order, holes };
}

/** Seat each open tail under its `(turn, lane)`. A tail naming a turn the walk did not open is
 *  the dropped-`turn_open` hole again. */
function seatOpenEntries(
  turns: Map<string, TurnState>,
  holes: Map<string, number>,
  open: readonly OpenEntry[],
): void {
  for (const o of open) {
    const state = turns.get(o.turn);
    if (state === undefined) {
      holes.set(o.turn, Infinity);
      continue;
    }
    const lane = o.lane ?? "";
    state.openEntries.set(lane, { ...o, lane });
  }
}

/** The page is a point-in-time read, so an entry that landed during the flight is NEWER than the
 *  answer and goes back on past its end, contiguously; the open tails then merge by their versions
 *  (`open-tails.ts`). */
function mergeTurn(page: TurnState, held: TurnState): TurnState {
  for (let i = page.entries.length; i < held.entries.length; i++) {
    const e = held.entries[i];
    if (e?.seq !== i) {
      break;
    }
    page.entries.push(e);
    if (e.kind === "turn_close") {
      page.closeAt = e.seq;
    }
  }
  page.openEntries = mergeOpenTails(page.entries, held.openEntries, page.openEntries.values());
  return page;
}

/** Commit a page's turns into the session's window, and answer whether the page speaks for the
 *  window's LEFT EDGE, which decides whose `has_more` is the answer. A newest page keeps the
 *  resident turns older than its own oldest — pages already fetched that the answer says nothing
 *  about — anchored on that turn id rather than on a count, so no overlap replaces — unless it
 *  `replace`s the window, which keeps none. It also keeps every turn seated during the flight
 *  that it does not carry: those opened after the read. The held turns it drops lose their
 *  signals and input records with them. */
function applyPage(
  session: Session,
  page: PageTurns,
  older: boolean,
  heldAtRequest: ReadonlySet<string>,
  replace: boolean,
): boolean {
  if (older) {
    const fresh = page.order.filter((id) => !session.turns.has(id));
    for (const id of fresh) {
      const state = page.turns.get(id);
      if (state !== undefined) {
        session.turns.set(id, state);
      }
    }
    session.turn_order = [...fresh, ...session.turn_order];
    settleWorkflowMessages(turnsInOrder(session.turn_order, session.turns));
    return true;
  }
  const held = session.turns;
  const oldest = page.order[0];
  const anchor = oldest === undefined ? -1 : session.turn_order.indexOf(oldest);
  const kept = anchor > 0 && !replace ? session.turn_order.slice(0, anchor) : [];
  const turns = new Map<string, TurnState>();
  for (const id of kept) {
    const state = held.get(id);
    if (state !== undefined) {
      turns.set(id, state);
    }
  }
  for (const id of page.order) {
    const state = page.turns.get(id);
    if (state === undefined) {
      continue;
    }
    const prev = held.get(id);
    turns.set(id, prev === undefined ? state : mergeTurn(state, prev));
  }
  // Against the built map, not `page.turns`, so a kept older turn is not seated twice.
  const arrived = session.turn_order.filter((id) => !turns.has(id) && !heldAtRequest.has(id));
  for (const id of arrived) {
    const state = held.get(id);
    if (state !== undefined) {
      turns.set(id, state);
    }
  }
  const dropped = new Map([...held].filter(([id]) => !turns.has(id)));
  clearEntrySignals(session.id, dropped);
  session.turns = turns;
  session.turn_order = [...kept, ...page.order, ...arrived].filter((id) => turns.has(id));
  settleWorkflowMessages(turnsInOrder(session.turn_order, turns));
  return kept.length === 0;
}

let listController: AbortController | null = null;
/** The page load in flight per chat, and whether it reads the NEWEST page: a revert aborts it
 *  and re-asks for that one, because the frame proves a read issued now is served after the
 *  record (`abortReadsForRevert`). */
const msgControllers = new Map<
  string,
  { controller: AbortController; newest: boolean; load: Promise<PageLoad> }
>();

/** Chats whose window a range read proved rewound: owed a newest page issued after the record,
 *  which replaces the window. Held until such a page applies; a failed one leaves it held. */
const requiredPages = new Set<string>();

let onRequiredPageFailure: ((chatID: string) => void) | undefined;

let onTakenDraft: ((chatID: string, taken: string) => void) | undefined;

let olderPageGate: () => Promise<void> = () => Promise.resolve();

/** What an older page waits for between its answer and its seat; the app registers the transcript's rest. */
export function registerOlderPageGate(gate: () => Promise<void>): void {
  olderPageGate = gate;
}

/** The composer's drop of the words a resend took, for a newest page naming them; the boot registers it. */
export function registerTakenDraft(fn: (chatID: string, taken: string) => void): void {
  onTakenDraft = fn;
}

/** The painter for a required page that failed after its retry; the chat view registers it. */
export function registerRequiredPageFailure(fn: (chatID: string) => void): void {
  onRequiredPageFailure = fn;
}

registerCleanup(() => {
  requiredPages.clear();
});

/** The newest-page load that took over from an aborted one (a revert's re-issue, or a newer
 *  `loadMessages` of the same chat), keyed by the aborted load's controller: its caller is
 *  answered with that load's verdict, because an activation reads `aborted` as superseded and
 *  would otherwise wait on a page nothing applies. */
const reissuedLoads = new WeakMap<AbortController, Promise<PageLoad>>();

const LOADED: PageLoad = { kind: "loaded" };
const ABORTED: PageLoad = { kind: "aborted" };

/** Forget a finished load's entry, but only its own: a load superseded by a newer one wakes
 *  after the newer one registered, and deleting by key alone would orphan the newer read. */
function releaseLoad(chatID: string, controller: AbortController): void {
  if (msgControllers.get(chatID)?.controller === controller) {
    msgControllers.delete(chatID);
  }
}

// Observability of the newest-page refetch, printed on every outcome; nothing branches on it.
const loadOutcomes = { changed: 0, unchanged: 0, load_failed: 0 };

// An open stream has no timing entry until its body ends, so the protocol is read off a request
// that completes.
function readNextHopProtocol(path: string): string {
  const href = new URL(path, document.baseURI).href;
  const entries = performance.getEntriesByName(href, "resource") as PerformanceResourceTiming[];
  const last = entries.at(-1);
  return last !== undefined && last.nextHopProtocol !== "" ? last.nextHopProtocol : "?";
}

function reportLoadOutcome(
  chatID: string,
  outcome: "changed" | "unchanged" | "load_failed",
  path: string,
  failure = "",
): void {
  loadOutcomes[outcome]++;
  const line = `chat_get: ${chatID} ${outcome} changed=${loadOutcomes.changed} unchanged=${loadOutcomes.unchanged} load_failed=${loadOutcomes.load_failed} proto=${readNextHopProtocol(path)}`;
  if (outcome === "load_failed") {
    console.warn(`${line} ${failure}`);
  } else {
    console.debug(line);
  }
}

/** Whether `loadList` has ever succeeded. Read through `chatListLoaded`. */
let listLoaded = false;

/** What the last `loadList` attempt established about the SERVER, not about that request. An
 *  abort is a fact about a request only, so the abort path leaves this alone. */
type ListReach = "unknown" | "reachable" | "unreachable";
let listReach: ListReach = "unknown";

/** The ladder behind a list load that reached the network and failed: three attempts, 1s
 *  doubling. Bounded because the next connection covers the list (its digest, or boot.ts
 *  `readUnheldChats` while no version is held), so what this covers is the window in between — a
 *  stream that stayed up while the list request died, which no other trigger revisits. */
const LIST_RETRY_LIMIT = 3;
const LIST_RETRY_BASE_MS = 1000;

let listRetryTimer: ReturnType<typeof setTimeout> | undefined;
let listRetryAttempts = 0;

/** Forget a ladder in flight, rungs and all: a successful `loadList` has nothing left to retry,
 *  and a new gap arms one of its own rather than stacking beside this. */
function cancelListRetry(): void {
  if (listRetryTimer !== undefined) {
    clearTimeout(listRetryTimer);
    listRetryTimer = undefined;
  }
  listRetryAttempts = 0;
}

/** Private because it is the CONTINUATION: it keeps the attempt count that `scheduleListRetry`
 *  resets. */
function armListRetry(): void {
  if (listRetryAttempts >= LIST_RETRY_LIMIT) {
    console.warn(
      `[list] gave up after ${String(LIST_RETRY_LIMIT)} retries; the chat list stays as it is until the next reconnect`,
    );
    listRetryAttempts = 0;
    return;
  }
  if (listRetryTimer !== undefined) {
    // A fresh gap's own `loadList` can fail while a rung is already armed: `scheduleListRetry` arms
    // one, and the ABORTED load a rung is waiting on then settles false with no reach verdict
    // written, so its continuation reads the previous `unreachable` and arms again.
    clearTimeout(listRetryTimer);
  }
  const delay = LIST_RETRY_BASE_MS * 2 ** listRetryAttempts;
  listRetryAttempts++;
  listRetryTimer = setTimeout(() => {
    listRetryTimer = undefined;
    void loadList().then((ok) => {
      // The door's own gate, for the door's own reason: an ABORT also answers false and writes no
      // reach verdict, so it must not extend a ladder.
      if (!ok && listReach === "unreachable") {
        armListRetry();
      }
    });
  }, delay);
}

/** Retry a `loadList` that failed, bounded. THE REACH GATE LIVES HERE rather than at the call
 *  site: `!ok` alone is not evidence about the server, because an aborted load returns it too
 *  and deliberately records no verdict, so a ladder armed on `!ok` would chase a load a newer
 *  one superseded. */
export function scheduleListRetry(): void {
  if (listReach !== "unreachable") {
    return;
  }
  cancelListRetry();
  armListRetry();
}

/** What the SERVER says about a chat id. `gone` is the only value that licenses a terminal
 *  claim; `unresolved` means nobody answered and the caller holds whatever it has. */
export type ChatVerdict = "exists" | "gone" | "unresolved";

/** The single-chat GET reduced to the one field this question needs. Its own decoder rather than
 *  `decodeChatGetResponseLocal`, because that one requires `entries`, `open_entries`, `has_more`
 *  and `subject` — fields a verdict does not read, and each an extra way for an answer that DID
 *  arrive to be discarded as undecodable. */
const decodeChatConfirmResponseLocal: Decoder<{ chat: ChatHeader }> = (v) => {
  const o = asObject(v, "$.chat_confirm");
  return { chat: decodeChatHeader(o["chat"]) };
};

/** Is this id SHAPED like a chat id? The only 400 this client can explain to itself, so KEEP IT
 *  AT LEAST AS PERMISSIVE as the server's own gate: admitting an id the server refuses costs one
 *  non-terminal `unresolved`, while refusing one it would ACCEPT reads a request-level 400 as
 *  "no such chat". */
function chatIDShaped(id: string): boolean {
  return id !== "" && id.length <= 128 && /^[A-Za-z0-9_-]+$/.test(id);
}

/** Does this status settle the question ABOUT THIS CHAT, rather than about the request? 404 is
 *  the server reading its own store; a 400 counts only for an id this client can see is not a
 *  chat id, because a request-level 400 is not evidence about a conversation and reading one as
 *  "no such chat" is the false-terminal claim this path exists to remove. */
function saysTheChatIsGone(status: number, chatID: string): boolean {
  return status === 404 || (status === 400 && !chatIDShaped(chatID));
}

/** Ask the SERVER whether a chat exists, for an id the store holds no row for. The store's own
 *  absence is not proof: a list that landed cleanly goes STALE, so a chat created on another
 *  device — or during an SSE outage — is missing from a store otherwise entitled to speak, and
 *  reading that as gone is the false-terminal claim. */
export async function confirmChatExists(chatID: string): Promise<ChatVerdict> {
  // `limit=1` is the cheapest page the endpoint will serve — it honours 1..200 inclusive and
  // answers anything else with its own 20-turn default, so 1 is served rather than widened — and
  // the transcript is not what is being asked about.
  const mark = headerFrameMark();
  let path: string;
  try {
    path = `/api/chats/${seg(chatID)}?limit=1`;
  } catch {
    // seg refuses only ids that are not chat-shaped, so none of them names a chat.
    return "gone";
  }
  const r = await apiGetTypedOrError(path, decodeChatConfirmResponseLocal);
  if (r.ok && r.data !== null) {
    const h = r.data.chat;
    upsertHeader(
      framedSince(chatID, mark) ? { ...h, read_position: get(chatID)?.read_position ?? 0 } : h,
    );
    return "exists";
  }
  if (saysTheChatIsGone(r.status, chatID)) {
    return "gone";
  }
  console.warn("chat confirm: no answer", chatID, r.status, r.error);
  return "unresolved";
}

/** Whether the chat list has been read successfully at least once. An empty store has two
 *  meanings that want opposite answers: the server said there are no such chats, or the server
 *  could not be reached. */
export function chatListLoaded(): boolean {
  return listLoaded;
}

/** Can asking the server about ONE chat id plausibly be answered? The gate on the confirmation
 *  round trip, narrowed to the only thing that makes asking pointless: EVIDENCE the server
 *  cannot answer. */
export function serverMayAnswer(): boolean {
  return listLoaded || listReach !== "unreachable";
}

registerCleanup(() => {
  listController?.abort();
  cancelListRetry();
  missingChats.clear();
});
registerCleanup(() => {
  for (const c of msgControllers.values()) {
    c.controller.abort();
  }
  msgControllers.clear();
});

/** The newest `loadList` read in flight, null once it settled; `loadMissingChats` waits on it. */
let listRead: Promise<boolean> | null = null;

/** `signal`, when given, is the revalidation's: it cancels this read beside the loader's own
 *  supersede-the-previous controller. */
export function loadList(signal?: AbortSignal): Promise<boolean> {
  const p = readChatList(signal);
  listRead = p;
  const settle = (): void => {
    // A superseded read settles after its successor stored its own promise.
    if (listRead === p) {
      listRead = null;
    }
  };
  p.then(settle, settle);
  return p;
}

async function readChatList(signal: AbortSignal | undefined): Promise<boolean> {
  listController?.abort();
  const controller = new AbortController();
  listController = controller;
  const combined =
    signal === undefined ? controller.signal : AbortSignal.any([controller.signal, signal]);

  const sessionIndex = new Map<string, Session>();
  for (const s of getSessions()) {
    sessionIndex.set(s.id, s);
  }
  const knownBefore = new Set(sessionIndex.keys());

  const mark = headerFrameMark();
  const d = await apiGetTyped("/api/chats", decodeChatListResponseLocal, combined);
  if (combined.aborted) {
    // `listReach` is deliberately NOT written here. This request was superseded — by a `connected`
    // refetch, or by the page unloading — and it never learned anything about the server, so
    // recording a verdict would put the abort's own false return in front of every later reader.
    releaseListController(controller);
    return false;
  }
  if (d?.chats === undefined) {
    // The request DID resolve and produced no usable list, so the server is the best available
    // explanation. See `serverMayAnswer` for the one case this over-attributes (an undecodable
    // body) and why the fold is safe.
    listReach = "unreachable";
    releaseListController(controller);
    return false;
  }
  const next: Session[] = [];
  for (const h of d.chats) {
    const existing = get(h.id);
    const session: Session = {
      id: h.id,
      name: h.name,
      model: h.model ?? "",
      acp_session_id: h.acp_session_id ?? "",
      prior_acp_session_ids: h.prior_acp_session_ids ?? [],
      current_mode_id: h.current_mode_id ?? "",
      supervised_mode: h.supervised_mode ?? false,
      messaging_off: h.messaging_off ?? false,
      security_profile: h.security_profile ?? "",
      running_profile: h.running_profile ?? "",
      run: newerRun(existing?.run, h.run),
      tangent: h.tangent ?? false,
      effort: h.effort ?? "",
      // Keep the client's live effort catalog when the header carries none: this list endpoint
      // rebuilds a Session from a header, and blanking the tiers would empty the effort control for
      // every chat on a refresh.
      effort_levels: h.effort_levels ?? existing?.effort_levels ?? [],
      effort_active: h.effort_active ?? existing?.effort_active ?? "",
      thinking_choice: h.thinking ?? "",
      thinking_active: h.thinking_active ?? existing?.thinking_active ?? "",
      usage: h.usage,
      turn_count: h.turn_count,
      read_position: replyReadPosition(h.id, mark, h.read_position),
      // The resident window travels as one value: the map and the order it renders in describe the
      // same turns, so carrying one without the other is a window that renders nothing or renders
      // it twice.
      turns: existing?.turns ?? new Map<string, TurnState>(),
      turn_order: existing?.turn_order ?? [],
      // A header carries no window, so this is the DERIVATION and never an answer — one rule,
      // `store.ts` `derivedHasMore`, over the count the server just sent and whatever window is
      // carried over above.
      has_more: derivedHasMore(h.turn_count, existing?.turn_order.length ?? 0),
      working_label: existing?.working_label ?? "Thinking",
      ...(existing?.steers !== undefined && { steers: existing.steers }),
      // Every OTHER client-only projection is a pure carry-over: the server sends none of them, so
      // rebuilding a Session from a header alone would reset them, and every list read after the
      // first rebuilds from a header.
      ...(existing?.agent_status !== undefined && { agent_status: existing.agent_status }),
      ...(existing?.turn_dropped !== undefined && { turn_dropped: existing.turn_dropped }),
      // Residency describes the carried-over window of turns, so it travels with it: dropping it
      // here would make every reconnect read a loaded chat as never-loaded (or an evicted one as
      // fresh).
      ...(existing?.residency !== undefined && { residency: existing.residency }),
      ...(h.compaction_watermark !== undefined && { compaction_watermark: h.compaction_watermark }),
      // The model badge's ONE input, replaced by every header read: an absent `pending_model` is a
      // CLEAR, which is how a pick applied at a turn's close reaches every device.
      ...(h.pending_model !== undefined && { pending_model: h.pending_model }),
      ...(h.pending_effort !== undefined && { pending_effort: h.pending_effort }),
      // The row is rebuilt from the header rather than spread from `existing`, so a conditional
      // spread IS a replace here: nothing carries over because nothing is there. `updated_at` needs
      // no guard — it is required on the wire.
      ...(h.last_turn_outcome !== undefined && { last_turn_outcome: h.last_turn_outcome }),
      ...(h.bot !== undefined && { bot: h.bot }),
      updated_at: h.updated_at,
    };
    next.push(session);
  }
  // Preserve sessions added by SSE (upsertHeader) during the await — but NOT the boot snapshot's
  // provisional rows, which satisfy the same "unknown before, unnamed by the server" test and mean
  // the opposite thing: a hint for a chat the server no longer holds, which would otherwise outlive
  // the answer that omitted it.
  const currentSessions = getSessions();
  const currentIndex = new Map(currentSessions.map((s) => [s.id, s]));
  const nextIds = new Set(next.map((s) => s.id));
  for (const [id, s] of currentIndex) {
    if (!knownBefore.has(id) && !nextIds.has(id) && s.provisional !== true) {
      next.push(s);
    }
  }
  setSessions(next);
  releaseListController(controller);
  // Latched HERE and nowhere else: this is the one point at which the store holds a row for every
  // chat the server named, which is exactly the claim `chatListLoaded` makes. Every earlier return
  // above is an abort or a failed decode and leaves it as it was.
  listLoaded = true;
  // Not latched, unlike the line above: this one describes the LAST attempt, so a later failure is
  // entitled to overwrite it.
  listReach = "reachable";
  // The list landed, so any ladder still climbing toward it is answered.
  cancelListRetry();
  // AFTER the commit: the version certifies the list the store now holds.
  observeStamp(d.subject);
  return true;
}

/** Forget a finished read's controller, but only its own: a superseded read settles after its
 *  successor stored one, and clearing that would let the next `loadList` abort nothing. */
function releaseListController(controller: AbortController): void {
  if (listController === controller) {
    listController = null;
  }
}

/** Chats an open tab names that the store lacks, waiting for the next flush. */
const missingChats = new Set<string>();
let missingFlushing = false;

/** Read the chat list once for chats whose tab another device opened. Every call in one task
 *  joins one read; a chat still missing after it is dropped, so activation's heal is the fallback. */
export function loadMissingChats(ids: readonly string[]): void {
  for (const id of ids) {
    missingChats.add(id);
  }
  if (missingFlushing || missingChats.size === 0) {
    return;
  }
  missingFlushing = true;
  queueMicrotask(() => {
    void flushMissingChats();
  });
}

/** Resolves once no `loadList` read is in flight, a newer one started meanwhile included. */
async function listSettled(): Promise<void> {
  while (listRead !== null) {
    await listRead;
  }
}

/** Never starts a read while one is in flight: `loadList` aborts it, and boot awaits its own. */
async function flushMissingChats(): Promise<void> {
  try {
    for (;;) {
      await listSettled();
      for (const id of missingChats) {
        if (get(id) !== undefined) {
          missingChats.delete(id);
        }
      }
      if (missingChats.size === 0) {
        return;
      }
      const asked = [...missingChats];
      await loadList();
      // A newer read that superseded this one answers for it.
      await listSettled();
      for (const id of asked) {
        missingChats.delete(id);
      }
    }
  } finally {
    // Cleared in the step that saw the set empty, so an id added after it starts a new flush.
    missingFlushing = false;
  }
}

/** The read position a reply issued at `mark` applies (header-frames.ts `framedSince` owns why). */
function replyReadPosition(chatID: string, mark: number, replied: number | undefined): number {
  return framedSince(chatID, mark) ? (get(chatID)?.read_position ?? 0) : (replied ?? 0);
}

/** The older page each chat has in flight, so the scroller's edge, the turn map and the in-chat search share one fetch
 *  instead of aborting each other's (`loadMessages` supersedes a chat's previous load). */
const olderInFlight = new Map<string, Promise<boolean>>();

/**
 * Page the chat's window one step older, with the cursor read from the window NOW rather than from whoever asked.
 * An empty window with older turns (a tab that held only turns another tab cut) has no oldest id to page before, so it
 * reads the newest surviving page instead. Resolves true when the window's oldest turn changed, false when the chat
 * has no more, the fetch failed or it moved nothing.
 */
export function loadOlderTurns(chatID: string): Promise<boolean> {
  const held = olderInFlight.get(chatID);
  if (held !== undefined) {
    return held;
  }
  const page = pageOlder(chatID).finally(() => {
    olderInFlight.delete(chatID);
  });
  olderInFlight.set(chatID, page);
  return page;
}

/** While a newest page is required the window's oldest id is a pre-rewind cursor, so the older
 *  read waits for that page and pages from the window it leaves; one the seat aborted asks again. */
async function pageOlder(chatID: string): Promise<boolean> {
  for (;;) {
    if (requiredPages.has(chatID)) {
      if ((await requiredPage(chatID)).kind === "failed") {
        return false;
      }
      continue;
    }
    const s = get(chatID);
    const oldest = s?.turn_order[0];
    if (oldest === undefined && s?.has_more !== true) {
      return false;
    }
    const r = await loadMessages(chatID, oldest);
    if (r.kind === "aborted" && requiredPages.has(chatID)) {
      continue;
    }
    return r.kind === "loaded" && get(chatID)?.turn_order[0] !== oldest;
  }
}

/** A page load's verdict: `aborted` when the caller's signal stopped it or nothing took its
 *  place, `failed` with the HTTP status (0 when no answer came). */
export type PageLoad =
  | { readonly kind: "loaded" }
  | { readonly kind: "aborted" }
  | { readonly kind: "failed"; readonly status: number };

/** The load of a chat id seg refuses: no request, read as the server's 400 for that path. */
const REFUSED_PAGE: PageLoad = { kind: "failed", status: 400 };

/** Read one page of `chatID` into the store: the newest, or the one older than `beforeTurnID`. A
 *  newest-page load superseded by a newer one answers that one's verdict. */
export function loadMessages(
  chatID: string,
  beforeTurnID?: string,
  signal?: AbortSignal,
): Promise<PageLoad> {
  if (!isSegment(chatID)) {
    return Promise.resolve(REFUSED_PAGE);
  }
  return startPage(chatID, beforeTurnID, signal, false);
}

/** `retried` marks a required page's one automatic retry. */
function startPage(
  chatID: string,
  beforeTurnID: string | undefined,
  signal: AbortSignal | undefined,
  retried: boolean,
): Promise<PageLoad> {
  const previous = msgControllers.get(chatID);
  previous?.controller.abort();
  const controller = new AbortController();
  const newest = beforeTurnID === undefined;
  const load = fetchPage(chatID, controller, beforeTurnID, signal, retried);
  msgControllers.set(chatID, { controller, newest, load });
  if (newest && previous?.newest === true) {
    reissuedLoads.set(previous.controller, load);
  }
  return load;
}

/** The newest page a required chat waits on: the one in flight, else a new read. */
function requiredPage(chatID: string): Promise<PageLoad> {
  const out = msgControllers.get(chatID);
  return out?.newest === true ? out.load : loadMessages(chatID);
}

/** A range read seated a `turn_revert`: the window is replaced by a newest page read after the
 *  record, since the cut is by ordinal and a turn the stream opened since the hole can hold
 *  `from_n` too. Until it lands the window is `partial` and the chat subject is dropped, so an
 *  activation refetches whatever the old stamp said. */
function requirePage(chatID: string): void {
  const session = get(chatID);
  if (session === undefined) {
    return;
  }
  requiredPages.add(chatID);
  session.residency = "partial";
  forgetSubject("chat", chatID);
  abortReadsForRevert(chatID, []);
  void requiredPage(chatID).then((r) => {
    if (r.kind === "failed" && requiredPages.has(chatID)) {
      onRequiredPageFailure?.(chatID);
    }
  });
}

async function fetchPage(
  chatID: string,
  controller: AbortController,
  beforeTurnID: string | undefined,
  signal: AbortSignal | undefined,
  retried: boolean,
): Promise<PageLoad> {
  const combined =
    signal === undefined ? controller.signal : AbortSignal.any([controller.signal, signal]);
  // No `limit`: a window is N TURNS and the count is the server's decision (it clamps and defaults
  // its own), so naming one here would be this client asserting a number it has no basis for.
  const params = new URLSearchParams();
  if (beforeTurnID !== undefined) {
    params.set("before", beforeTurnID);
  }
  const query = params.toString();
  const path = `/api/chats/${seg(chatID)}${query === "" ? "" : `?${query}`}`;
  const heldAtRequest = new Set(beforeTurnID === undefined ? (get(chatID)?.turn_order ?? []) : []);
  const mark = headerFrameMark();
  // The page describes the server as of its GET's start: the latch's stamp and the gap count are taken then.
  const at = stamp();
  const gap = livenessGap();
  const r = await apiGetTypedOrError(path, decodeChatGetResponseLocal, combined);
  // A function, so a read after the gate's await is not narrowed by the read before it.
  const stopped = (): boolean => combined.aborted;
  const aborted = (): PageLoad | Promise<PageLoad> => {
    releaseLoad(chatID, controller);
    // The caller's own signal outranks a take-over: it asked to stop waiting.
    return signal?.aborted === true ? ABORTED : (reissuedLoads.get(controller) ?? ABORTED);
  };
  if (stopped()) {
    return aborted();
  }
  const d = r.ok ? r.data : null;
  if (d === null) {
    releaseLoad(chatID, controller);
    if (beforeTurnID === undefined && !retried && requiredPages.has(chatID)) {
      // A device that just woke often fails its first read, and nothing else re-asks this one.
      console.warn("chat page: required page failed, retrying", path, r.status, r.error);
      return startPage(chatID, undefined, signal, true);
    }
    if (beforeTurnID === undefined) {
      const failed = get(chatID);
      if (failed !== undefined) {
        failed.residency = "load_failed";
      }
      reportLoadOutcome(chatID, "load_failed", path, `status=${String(r.status)} ${r.error}`);
    } else {
      console.warn("chat page: older page failed", path, r.status, r.error);
    }
    return { kind: "failed", status: r.status };
  }
  if (beforeTurnID !== undefined) {
    await olderPageGate();
    if (stopped()) {
      return aborted();
    }
  }
  const session = get(chatID);
  if (session === undefined) {
    // The row left the store while the page was in flight: nothing is left to apply it to.
    releaseLoad(chatID, controller);
    return ABORTED;
  }
  const page = buildPageTurns(d.entries, d.open_entries);
  for (const e of d.entries) {
    const end = payloadOf(e, "job_ended");
    if (end !== undefined) {
      noteJobEnded(chatID, end);
    }
  }
  // The byte comparison is the refetch-outcome measurement, bounded by the resident window.
  const heldBefore = beforeTurnID === undefined ? snapshotWindow(session) : "";
  const runningBefore = beforeTurnID === undefined ? snapshotRunningTurn(session) : "";
  // Any newest page applying while one is required was issued after the record: the seat aborted
  // every read issued before it (`requirePage`).
  const replace = beforeTurnID === undefined && requiredPages.delete(chatID);
  const pageStartsWindow = applyPage(
    session,
    page,
    beforeTurnID !== undefined,
    heldAtRequest,
    replace,
  );
  if (beforeTurnID === undefined) {
    const changed = snapshotWindow(session) !== heldBefore;
    reportLoadOutcome(chatID, changed ? "changed" : "unchanged", path);
    const running = snapshotRunningTurn(session);
    if (running !== "" && running !== runningBefore) {
      // A same-epoch refetch can land output a stream gap kept from this client: the running turn spoke.
      noteTurnActivity(chatID);
    }
    // A card already on screen has one refresh channel, the per-call signal, and the repaint below
    // writes none, so the page's tool calls go through it (`republishWindowToolCalls` owns which).
    // Only the turns the PAGE landed: a prepended older page mounts its cards fresh.
    republishWindowToolCalls(chatID, page.order);
  } else {
    // Before any later frame lands: a prepended turn can seat a call whose frames are held, and
    // folding them after a newer frame would put that call's output out of order.
    for (const turnID of page.order) {
      const state = page.turns.get(turnID);
      // Only a turn this page seated: a held one keeps what its own reads noted.
      if (state !== undefined && session.turns.get(turnID) === state) {
        noteTurnInputs(chatID, state);
      }
      foldHeldProgress(chatID, turnID);
    }
  }
  // Before the read below, so it sees the server's own count. The header is as old as the page, so
  // it never lowers the count below a turn a frame seated during the flight.
  session.turn_count = Math.max(d.chat.turn_count, newestOrdinal(session));
  session.read_position = replyReadPosition(chatID, mark, d.chat.read_position);
  if (pageStartsWindow) {
    session.has_more = d.has_more;
  } else {
    // The page said nothing about this window's left edge, so `has_more` falls back to the
    // derivation rather than preserving the previous value: preserving is only right when that
    // value was an ANSWER, and for a header-built row it is the guess, which left a button on a
    // chat holding every turn it has.
    session.has_more = derivedHasMore(session.turn_count, session.turn_order.length);
  }
  releaseLoad(chatID, controller);
  // Park the server's draft on the session so the composer can adopt it. Only on the newest page:
  // an older page fetch is a scroll-up, not an open.
  if (beforeTurnID === undefined) {
    session.draft = d.draft;
    if (d.taken !== "") {
      onTakenDraft?.(chatID, d.taken);
    }
    session.draft_source = d.draft_source;
    // A successful newest-page load is the ONE writer of `loaded`: the window is now the server's
    // answer, so an activation may trust it. An older-page prepend extends an already-trusted
    // window and asserts nothing new.
    session.residency = "loaded";
    // The server's liveness statement, newest page ONLY, for the draft's reason.
    setTurnOpen(chatID, d.live, d.live_rev, gap);
  }
  // Every gap the merged window still has is MARKED and then asks for the range read for that turn
  // alone, from the turn's held end, BEFORE the repaint: the store's own order, so the window is
  // stale in the same pass that renders what did arrive. A gap live appends filled during the
  // flight asks nothing.
  const gaps = [...page.holes].filter(
    ([turnID, refused]) => (session.turns.get(turnID)?.entries.length ?? 0) <= refused,
  );
  if (gaps.length > 0) {
    markWindowStale(chatID);
    for (const [turnID, refused] of gaps) {
      const held = session.turns.get(turnID)?.entries.length ?? 0;
      // The refused seq rides as `need`, so a repair already out asks again for what its answer
      // misses; an open tail's turn (Infinity) has no seq to ask for.
      requestTurnRange(
        chatID,
        turnID,
        held === 0 ? undefined : held - 1,
        Number.isFinite(refused) ? refused : undefined,
      );
    }
  }
  // `load`, not `shape`: both branches above REPLACED or EXTENDED the window with the server's own
  // answer, so its rows are a replay and the paint must not read them as entries that arrived here
  // (messages.ts `appendNewIds`).
  bumpMessages(chatID, "load");
  if (beforeTurnID === undefined) {
    // AFTER the commit: every stamp in the list certifies exactly the entries and tails this page
    // served, so a client that saw no frame afterwards can still say what it missed.
    for (const stamp of d.subject) {
      observeStamp(stamp);
    }
    retractThinkingIfIdle(chatID, d.live, at);
  }
  return LOADED;
}

/** A stated `live === false` covers the chat's WHOLE liveness, so it retracts a `thinking` this client is holding for
 *  a turn that is over, unless a newer write (a frame, a handshake) latched it after the GET's start `at`. */
function retractThinkingIfIdle(chatID: string, live: boolean, at: number): void {
  if (!live && thinkingOlderThan(chatID, at)) {
    clearTurnState(chatID, at);
  }
}

/** The restating read a gap owes each chat, one per chat in its own slot so no page request aborts it: the newest
 *  page's `live` alone, applied with the gap count at its start. Resolves whether the answer was applied. */
const rereads = new Map<string, AbortController>();

export async function rereadLiveness(chatID: string): Promise<boolean> {
  if (!isSegment(chatID)) {
    return false;
  }
  rereads.get(chatID)?.abort();
  const controller = new AbortController();
  rereads.set(chatID, controller);
  const at = stamp();
  const gap = livenessGap();
  const r = await apiGetTypedOrError(
    `/api/chats/${seg(chatID)}`,
    decodeChatGetResponseLocal,
    controller.signal,
  );
  if (controller.signal.aborted) {
    return false;
  }
  rereads.delete(chatID);
  const d = r.ok ? r.data : null;
  if (d === null || get(chatID) === undefined) {
    return false;
  }
  setTurnOpen(chatID, d.live, d.live_rev, gap);
  retractThinkingIfIdle(chatID, d.live, at);
  return true;
}

/** The resident window as bytes, for the refetch-outcome measurement alone. Turn ids plus each
 *  turn's entry ids and open tails: enough to tell a page that changed nothing from one that
 *  did, without serializing every payload the window holds. */
function snapshotWindow(session: Session): string {
  const parts: string[] = [];
  for (const id of session.turn_order) {
    const turn = snapshotTurn(session, id);
    if (turn !== "") {
      parts.push(turn);
    }
  }
  return parts.join(";");
}

/** One held turn's sealed entry ids and open tails with their versions, "" when the store holds no such turn. */
function snapshotTurn(session: Session, id: string): string {
  const state = session.turns.get(id);
  if (state === undefined) {
    return "";
  }
  const open = [...state.openEntries.values()].map((o) => `${o.id}@${String(o.n)}`);
  return `${id}:${state.entries.map((e) => e.id).join(",")}|${open.join(",")}`;
}

/** The running turn's snapshot: the server's live turn when its list names one, else the newest held turn with no
 *  close, "" when none runs. The list decides because a newer starting prompt's turn can open beside a running wire
 *  turn. A repair restarts the turn's clock only when this moves, so a historical turn's repair or an unrelated window
 *  change leaves the clock, and progress in an open tail alone restarts it. */
function snapshotRunningTurn(session: Session): string {
  const live = session.run === undefined ? "" : liveTurnID(session.run);
  if (live !== "") {
    return snapshotTurn(session, live);
  }
  for (let i = session.turn_order.length - 1; i >= 0; i--) {
    const id = session.turn_order[i];
    const state = id === undefined ? undefined : session.turns.get(id);
    if (id !== undefined && state !== undefined && state.closeAt === undefined) {
      return snapshotTurn(session, id);
    }
  }
  return "";
}

/** The repair reads in flight, one per `(chat, turn)`: a burst of holes on one turn asks once.
 *  `need` is the highest `seq` a hole refused while the read was out, which its answer, sampled
 *  earlier, may not reach: the seat asks past its end for it before the window returns to `loaded`. */
const turnRepairs = new Map<
  string,
  {
    chatID: string;
    turnID: string;
    afterSeq: number | undefined;
    controller: AbortController;
    need: number;
  }
>();

registerCleanup(() => {
  for (const r of turnRepairs.values()) {
    r.controller.abort();
  }
  turnRepairs.clear();
});

/** Read one turn's entries past `afterSeq` plus its open tails, and apply them. The ONE repair
 *  for every gap: a `seq` hole, a delta or seal whose count does not match, a `live_turn` digest
 *  mismatch, or a frame naming an unknown turn. */
export function requestTurnRange(
  chatID: string,
  turnID: string,
  afterSeq?: number,
  need?: number,
): void {
  void runTurnRange(chatID, turnID, afterSeq, need);
}

/** Abort every read a revert could be answered with. Every range read of the chat, because
 *  `applyTurnRange` would seat a turn the cut took again, including one this client never held,
 *  which no id names; a survivor's read is asked again. And the chat's PAGE load whatever turns it
 *  took: a page read before the record carries the reverted turns, possibly ones this client never
 *  held, and its header carries the pre-revert count. `turnIDs` are the held turns the cut dropped. */
export function abortReadsForRevert(chatID: string, turnIDs: readonly string[]): void {
  const load = msgControllers.get(chatID);
  if (load !== undefined) {
    load.controller.abort();
    msgControllers.delete(chatID);
    if (load.newest) {
      reissuedLoads.set(load.controller, loadMessages(chatID));
    }
  }
  const survivors: { turnID: string; afterSeq: number | undefined }[] = [];
  for (const [key, r] of turnRepairs) {
    if (r.chatID !== chatID) {
      continue;
    }
    r.controller.abort();
    turnRepairs.delete(key);
    if (!turnIDs.includes(r.turnID) && get(chatID)?.turns.has(r.turnID) === true) {
      survivors.push({ turnID: r.turnID, afterSeq: r.afterSeq });
    }
  }
  for (const r of survivors) {
    requestTurnRange(chatID, r.turnID, r.afterSeq);
  }
}

async function runTurnRange(
  chatID: string,
  turnID: string,
  afterSeq?: number,
  need?: number,
): Promise<void> {
  const key = join(chatID, turnID);
  if (!isSegment(chatID) || !isSegment(turnID)) {
    return;
  }
  const out = turnRepairs.get(key);
  if (out !== undefined) {
    out.need = Math.max(out.need, need ?? -1);
    return;
  }
  const controller = new AbortController();
  const repair = { chatID, turnID, afterSeq, controller, need: -1 };
  turnRepairs.set(key, repair);
  const params = afterSeq === undefined ? "" : `?after=${String(afterSeq)}`;
  const path = `/api/chats/${seg(chatID)}/turns/${seg(turnID)}${params}`;
  let d: TurnRangeResponse | null;
  // Released the moment it settles, before the seat: a read still counting itself keeps
  // `repairsPending` true so the window never returns to `loaded`, and the in-flight guard above
  // would swallow the second-gap re-ask the seat schedules.
  try {
    d = await apiGetTyped(path, decodeTurnRangeResponseLocal, controller.signal);
  } finally {
    // Only its own: a revert that aborted this read may have asked the same turn again under the key.
    if (turnRepairs.get(key)?.controller === controller) {
      turnRepairs.delete(key);
    }
  }
  if (controller.signal.aborted) {
    return;
  }
  if (d === null) {
    // The window stays `partial`, so the next activation refetches it: a repair that got no answer
    // must not hand the store a window it will trust.
    console.warn(`turn range: no answer for ${chatID} ${turnID}`);
    return;
  }
  applyTurnRange(chatID, turnID, d.entries, d.open_entries, repair.need);
  for (const stamp of d.subject) {
    observeStamp(stamp);
  }
}

/** Seat a repaired turn's entries at the positions their `seq` claims. A held turn skips the entries it already holds
 *  and takes the rest from its own end, contiguously, stopping at the first `seq` that is not next, which is a second
 *  gap and re-asks the read. A turn the store does not hold is a whole-turn answer, seated by its session-absolute
 *  `turn_open.n`. A range states nothing of the chat's own turn. `need` is a `seq` refused while the read was out,
 *  asked again when the answer did not seat it. */
function applyTurnRange(
  chatID: string,
  turnID: string,
  entries: readonly Entry[],
  open: readonly OpenEntry[],
  need: number,
): void {
  const session = get(chatID);
  if (session === undefined) {
    return;
  }
  if (session.reverted?.has(turnID) === true) {
    // The turn went with a revert's window, so this answer describes material no reader may see and
    // `insertTurnByOrdinal` below would put it back.
    return;
  }
  const runningBefore = snapshotRunningTurn(session);
  const held = session.turns.get(turnID);
  const state = held ?? { entries: [], openEntries: new Map<string, OpenEntry>() };
  let applied = 0;
  let overlap = 0;
  let seatedRevert = false;
  for (const e of entries) {
    if (e.seq < state.entries.length) {
      overlap++;
      continue;
    }
    if (e.seq !== state.entries.length) {
      break;
    }
    state.entries.push(e);
    applied++;
    noteEntryInput(chatID, e);
    if (e.kind === "turn_close") {
      state.closeAt = e.seq;
    }
    if (e.kind === "tool_result") {
      settleToolResult(chatID, state, e);
    }
    if (e.kind === "turn_revert") {
      seatedRevert = true;
    }
  }
  if (state.entries.length === 0) {
    // Nothing to seat and nothing held: the turn's own `turn_open` did not arrive, so there is no
    // turn to render and asking again would ask the same question.
    console.warn(`turn range: ${chatID} ${turnID} answered no turn_open`);
    return;
  }
  state.openEntries = mergeOpenTails(
    state.entries,
    state.openEntries,
    open.filter((o) => o.turn === turnID),
  );
  if (held === undefined) {
    insertTurnByOrdinal(session, turnID, state);
  }
  if (seatedRevert) {
    requirePage(chatID);
  }
  settleWorkflowMessages(turnsInOrder(session.turn_order, session.turns));
  foldHeldProgress(chatID, turnID);
  if (state.closeAt !== undefined) {
    dropHeldProgress(chatID, turnID);
  }
  const running = snapshotRunningTurn(session);
  if (running !== "" && running !== runningBefore) {
    // Output the gap kept from this client, sealed or in an open tail, on the running turn: its clock restarts.
    noteTurnActivity(chatID);
  }
  if (overlap + applied < entries.length) {
    // A second gap, re-asked only when this seat made PROGRESS: an answer that fitted nothing is
    // asked the same question forever, which a permanently undecodable entry serves, so that case
    // leaves the window `partial` for the next activation instead.
    console.warn(
      `turn range: ${chatID} ${turnID} left a gap at seq ${String(state.entries.length)}`,
    );
    if (applied > 0) {
      requestTurnRange(chatID, turnID, state.entries.length - 1);
    }
  } else if (need >= state.entries.length) {
    requestTurnRange(chatID, turnID, state.entries.length - 1);
  } else if (session.residency === "partial" && !repairsPending(chatID)) {
    // The window is the server's answer again: every repair this chat asked for has landed.
    session.residency = "loaded";
  }
  bumpMessages(chatID, "load");
}

/** Read after one lands, so `residency` goes back to `loaded` only when nothing is missing rather
 *  than after whichever answer arrives last. */
function repairsPending(chatID: string): boolean {
  if (requiredPages.has(chatID)) {
    return true;
  }
  for (const r of turnRepairs.values()) {
    if (r.chatID === chatID) {
      return true;
    }
  }
  return false;
}

/** Seat a turn the store did not hold at the position its `turn_open.n` claims among the
 *  resident turns. The ordinal is session-absolute in every window, so it orders a repaired turn
 *  against the ones already held without a second projection; a turn whose ordinal cannot be
 *  read goes at the end, where a newer turn belongs. */
function insertTurnByOrdinal(session: Session, turnID: string, state: TurnState): void {
  session.turns.set(turnID, state);
  const n = turnOrdinal(state);
  const at = session.turn_order.findIndex((id) => {
    const other = session.turns.get(id);
    return other !== undefined && turnOrdinal(other) > n;
  });
  if (at < 0) {
    session.turn_order.push(turnID);
    return;
  }
  session.turn_order.splice(at, 0, turnID);
}

function turnOrdinal(state: TurnState): number {
  const open = state.entries[0];
  if (open?.kind !== "turn_open") {
    return Number.MAX_SAFE_INTEGER;
  }
  const payload = open.payload as { n?: unknown };
  return typeof payload.n === "number" ? payload.n : Number.MAX_SAFE_INTEGER;
}

/** The newest resident turn's ordinal, 0 when there is none or it cannot be read. */
function newestOrdinal(session: Session): number {
  const id = session.turn_order[session.turn_order.length - 1];
  const state = id === undefined ? undefined : session.turns.get(id);
  if (state === undefined) {
    return 0;
  }
  const n = turnOrdinal(state);
  return n === Number.MAX_SAFE_INTEGER ? 0 : n;
}
