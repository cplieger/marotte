// The transcript shell and multiplexer: `#messages` holds one `.transcript-view` per resident chat, the active one
// live and the parked ones frozen. Assistant bodies are composed by messages-blocks.ts.

import type { EntryPrompt, Session } from "./types.js";
import { stampFindUnit } from "./find-unit.js";
import { turnRevision } from "./turn-revision.js";
import {
  get,
  getActiveId,
  getPainted,
  getPaintedId,
  watchPaintedId,
  messagesVersionOf,
  renderCauseOf,
  bumpMessages,
  registerEvictionExemption,
  codeReferencesFor,
  liveRefusalFor,
  sessionBusy,
  isBusy,
  isEmptyChat,
  watchBusy,
} from "./store.js";
import { clearTurnSigs, peekToolCallSig } from "./store-signals.js";
import {
  SILENCE_THRESHOLD_MS,
  forgetTurnSilence,
  seedTurnActivity,
  silenceMinutes,
  turnSilenceMsFor,
} from "./silence.js";
import { hasOwnPendingDecision, hasPendingDecision } from "./decision-dock.js";
import { IDLE_RUN, liveTurnState } from "./run-order.js";
import { isToolActive } from "./tool-schema.js";
import { callIDOfToolResult } from "./entry-ids.js";
import { BUS_FOLDS_CHANGED, onBus } from "./bus.js";
import { hookStatusShown, onHookVisibility } from "./hook-fold.js";
import { bodyMemo } from "./body-memo.js";
import { workspaceRoot } from "./workspace.js";
import { buildEvent } from "./messages-events.js";
import { releaseClampsIn } from "./clamp-text.js";
import { releaseMarkdownIn } from "./markdown.js";
import { effect, el, touch, untracked } from "@cplieger/reactive";
import { reconcile, KEY_ATTR, type ReconcileSpec } from "./reconcile.js";
import {
  coverContentPainted,
  coverHeld,
  coverShown,
  registerTranscriptOwner,
  releaseCover,
  swapDeferred,
  swapTranscript,
} from "./transcript-cover.js";
import { $ } from "./dom.js";
import { focusAs, lastPress } from "./legacy-ui/scripted-focus.js";
import {
  followTargetChanged,
  getScrollEl,
  scrollToBottom,
  resetScrollState,
  setLoadMore,
  deferWhileReading,
  fillViewport,
  onReadingStateChange,
  onLiveEdgeRequest,
  onReaderGesture,
  onViewportChange,
  setAnchorProvider,
  setResumeLabel,
  readingState,
  landingTop,
  jumpTo,
  attach as attachScroll,
  detach as detachScroll,
  snapshot as snapshotScroll,
  readerAt,
  childBlockSize,
  portBlockSize,
  heldMutation,
  onContentResize,
  readingLineOffset,
  applyPendingRestore,
  whenNearSettled,
  roomInGesture,
  whenAtRest,
} from "./scroll.js";
import type { ViewScrollState } from "./scroll-controller.js";
import {
  buildTurnHeader,
  updateTurnHeader,
  queueWakeRowSync,
  type TurnHeaderData,
} from "./fundamentals/turn-header.js";
import {
  buildTurnFooter,
  updateTurnFooter,
  earnsTurnFooter,
  type TurnSummaryData,
} from "./fundamentals/turn-footer.js";
import {
  closeOfBody,
  payloadOf,
  projectTurn,
  projectTurns,
  promptTypedByReader,
  turnCloseOf,
  turnLedger,
  turnAnchorID,
  turnBoundText,
  turnFailureText,
  type Turn,
} from "./turns.js";
import { turnFace, turnFoldHides } from "./turn-face.js";
import { severityOf } from "./turn-severity.js";
import { ICON_REWIND } from "./icons.js";
import { spinnerEl } from "./spinner.js";
import { buildAssistantBubble } from "./fundamentals/text-bubble.js";
import { isTurnOpen, isTurnRevealed, setTurnOpen } from "./fold-state.js";
import {
  entryRenders,
  turnFolds,
  planResidency,
  rendersNothing,
  runCardOwners,
  setRunCardOwners,
  sliceTurn,
  turnOrdinalOf,
  turnSpan,
  OVERSCAN_ENTRIES,
  RESIDENT_ENTRIES,
  type EntryRange,
  type ResidencyAnchor,
} from "./block-window.js";
import {
  cardHeight,
  forgetHeights,
  heightsRevision,
  recordCardHeight,
  spacerHeight,
  spacerOrdinalAt,
  TURN_GAP_PX,
} from "./block-heights.js";
import {
  bandAround,
  gapTurnAt,
  isTurnGap,
  viewItems,
  CARD_BAND_VIEWPORTS,
  type TurnGap,
} from "./card-band.js";
import { slideTurnFolds, wireRowToggle, type TurnFold } from "./disclosure-row.js";
import { initSearchRevealBuilder, searchHitCount } from "./chat-search.js";
import {
  mountTurnRail,
  setResidentTurns,
  resetTurnRail,
  loadTurnRail,
  pointTurnRail,
  initTurnRailCallbacks,
} from "./turn-rail.js";
import {
  buildAssistantBody,
  updateAssistantBody,
  finalizeAssistantBody,
  disposeAssistantBody,
  pauseAssistantBody,
  resumeAssistantBody,
  resetBlockRenders,
  refreshGroupHeader,
  refreshMessageCard,
  liveRenderIDs,
  initBlockRenderer,
  getLiveAnchor,
  mountedWindow,
  blockElement,
  mountedToolCalls,
  mountHeadRange,
  dropHead,
  dropTail,
  geometrySkipped,
  openNoteRun,
} from "./messages-blocks.js";
import { wakeLine } from "./turn-wake.js";
import { rewindChat } from "./actions/rewind.js";
import { compactChat } from "./actions/chat.js";
import { showLoginModal } from "./modals.js";
import { apiKeySignsIn, signInMendsFailure } from "./signin-health.js";
import { currentGovernance, GATEWAY_KEY_INPUT_ID } from "./governance.js";
import { openSetting } from "./settings-highlight.js";
import { CHROME_ATTR } from "./chrome-attr.js";
import { confirmRewind } from "./rewind-confirm.js";
import { giveBackComposerText } from "./composer-state.js";
import { chatNotice } from "./notice-subject.js";
import { registerCleanup } from "./actions/index.js";
import {
  disposeAllToolEffects,
  disposeToolEffectsForChat,
  detachToolEffectsForRebuild,
  suspendToolEffectsFor,
  resumeToolEffectsFor,
  drainParkedTerminals,
  initToolCallbacks,
  initToolViewCallbacks,
} from "./messages-tools.js";
import {
  footerActionsSlot,
  mountTurnFooterActions,
  releaseFooterFitsIn,
  turnMarkdown,
  initTurnActionCallbacks,
  initTurnActionsBodyProbe,
} from "./messages-turn-actions.js";
import { syncCodeReferences } from "./code-refs.js";
import { syncRefusal, setRefusalRewindHandler } from "./refusal.js";

// --- Public re-exports ---

export { getScrollEl, setLoadMore };
// This module owns the rail, so chat.ts reaches it through here.
export { loadTurnRail, pointTurnRail };

// --- Module state ---

const messagesEl = $.messages;

// Exactly one resident view carries `.is-active` and the scroller's observers. A parked view keeps its DOM and
// renders with every writer paused; the store keeps ingesting.

/** How many parked views stay resident, the active one not counted; past it the LRU parked view is disposed. */
export const PARKED_VIEWS = 3;

/**
 * One resident chat view; the saved-at-park fields mean something only while `parked`. The card walk answers
 * view-to-turn (`mountedBodies`).
 */
interface ChatView {
  chatID: string;
  el: HTMLElement;
  parked: boolean;
  scroll: ViewScrollState;
  followBaseline: number;
  reachableEntries: number;
  lastNewestTurnID: string | undefined;
  resumeLabel: string;
  /** Resume rebuilds them even if closed since: their binding effects were disposed, so they missed
   *  every update while parked. */
  pausedStreaming: Set<string>;
  /** Where the reader was at park, read before the park's first write; the unpark pass plans from it, since its
   *  scroll restore lands only after the pass's writes. */
  parkedAt: ReaderPosition;
}

/** Resident views by chat id, iterated in LRU order: activation re-inserts, so the first parked one is evicted. */
const views = new Map<string, ChatView>();
let activeView: ChatView | null = null;

/** The active view's element, or null when none is active (boot, the last-tab window). */
export function activeTranscriptView(): HTMLElement | null {
  return activeView?.el ?? null;
}

/** A resident view's element for `chatID` — active or parked — or null. */
export function transcriptViewFor(chatID: string): HTMLElement | null {
  return views.get(chatID)?.el ?? null;
}

/**
 * Reveal a run's card in `chatID`'s transcript; returns whether it landed. Best-effort and never unfolds. Scoped to
 * that chat's view, since `.run-card[data-run]` repeats once per resident view.
 */
export function revealRunCard(chatID: string, workflowID: string): boolean {
  if (workflowID === "") {
    return false;
  }
  const view = transcriptViewFor(chatID);
  if (view === null) {
    return false;
  }
  const card = view.querySelector<HTMLElement>(`.run-card[data-run="${CSS.escape(workflowID)}"]`);
  if (card === null) {
    return false;
  }
  // `jumpTo`, not a raw `scrollIntoView`: it owns whether the jump parks the reader.
  jumpTo(card, { block: "start", behavior: "smooth" });
  return true;
}

/** Where paint reconciles: the active view, or the bare multiplexer before any view exists. */
function paintRoot(): HTMLElement {
  return activeView?.el ?? messagesEl;
}

function mountedBodies(view: ChatView): [string, HTMLElement][] {
  const out: [string, HTMLElement][] = [];
  for (const card of view.el.querySelectorAll<HTMLElement>(".turn")) {
    const turnID = card.getAttribute(KEY_ATTR);
    const body = card.querySelector<HTMLElement>(":scope > .turn-body");
    if (turnID !== null && body !== null) {
      out.push([turnID, body]);
    }
  }
  return out;
}

/** What `parkView` reads, taken at a switch's clean layout (transcript-cover.ts `takeParkReads`). */
let parkReads: { view: ChatView; parkedAt: ReaderPosition; scroll: ViewScrollState } | null = null;

function takeParkReads(): void {
  parkReads =
    activeView === null
      ? null
      : {
          view: activeView,
          parkedAt: readerPosition(lastTurns, openableOf(activeView.chatID, lastTurns)),
          scroll: snapshotScroll(),
        };
}

/** Park the active view: pause every writer, save the handle, hide. */
function parkView(view: ChatView): void {
  // Focus first: an inert subtree drops focus to <body>, and the composer is the app's focus home.
  const focused = document.activeElement;
  if (focused !== null && view.el.contains(focused)) {
    $.promptInput.focus();
  }
  const taken = parkReads?.view === view ? parkReads : null;
  parkReads = null;
  // Both before the first write, at the layout the task started from, unless the switch took them.
  view.parkedAt = taken?.parkedAt ?? readerPosition(lastTurns, openableOf(view.chatID, lastTurns));
  view.scroll = detachScroll(taken?.scroll);
  view.followBaseline = followBaseline;
  view.reachableEntries = reachableEntries;
  view.lastNewestTurnID = lastNewestTurnID;
  view.resumeLabel = $.scrollBottom.querySelector("span")?.textContent ?? "";
  view.pausedStreaming = new Set();
  const session = get(view.chatID);
  for (const [turnID] of mountedBodies(view)) {
    // The store decides off `turn_close` absence: an open turn will be written into again, so resume rebuilds it.
    const held = session?.turns.get(turnID);
    if (held !== undefined && turnCloseOf(held) === undefined) {
      view.pausedStreaming.add(turnID);
    }
    pauseTurnBody(view, turnID);
  }
  releaseQuietWatchIn(view.el);
  view.el.classList.remove("is-active");
  view.el.inert = true;
  view.parked = true;
  if (activeView === view) {
    activeView = null;
  }
}

/**
 * Make `chatID`'s view active, creating it if not resident. True when the view was unparked (a catch-up paint and
 * resume must follow).
 */
function activateView(chatID: string): boolean {
  let view = views.get(chatID);
  const unparking = view?.parked === true;
  const created = view === undefined;
  if (view === undefined) {
    view = {
      chatID,
      el: el("div", { className: "transcript-view" }),
      parked: false,
      scroll: { scrollTop: 0, readingState: "following" },
      followBaseline: 0,
      reachableEntries: 0,
      lastNewestTurnID: undefined,
      resumeLabel: "",
      pausedStreaming: new Set(),
      parkedAt: AT_LIVE_EDGE,
    };
    messagesEl.appendChild(view.el);
  } else {
    // LRU refresh: re-insertion moves this chat to the back.
    views.delete(chatID);
  }
  views.set(chatID, view);
  view.parked = false;
  view.el.inert = false;
  view.el.classList.add("is-active");
  activeView = view;
  attachScroll({ el: view.el, ...view.scroll });
  if (created) {
    // After the attach, and only for a view this call created: `resetScrollState` ends in `setLoadMore(null, false)`,
    // scoped to the attached view, so earlier it strips the outgoing view's pagination, and on an existing view it
    // removes pagination the previous activation wired.
    resetScrollState();
  }
  // After attach: entering Reading recomputes the baseline from the active session, and these are the parked chat's.
  followBaseline = view.followBaseline;
  reachableEntries = view.reachableEntries;
  lastNewestTurnID = view.lastNewestTurnID;
  if (unparking) {
    setResumeLabel(view.resumeLabel);
  }
  scheduleEviction();
  return unparking;
}

let evictionQueued = false;

/** Dispose the over-budget parked views in a later task, so tearing down an LRU view never sits
 *  between the incoming view and its first paint. One task per burst of activations. */
function scheduleEviction(): void {
  if (evictionQueued) {
    return;
  }
  evictionQueued = true;
  setTimeout(() => {
    evictionQueued = false;
    evictParkedViews();
  }, 0);
}

let parkedViewExempt: (chatID: string) => boolean = () => false;

/** Keep every parked view `exempt` names past the budget: a view whose tab a rollback may put
 *  back, which must unpark with its scroll. INJECTED by the composition root, since what is
 *  pending lives in the tab layer above this one. Exempt views still count toward the budget. */
export function setParkedViewExemption(exempt: (chatID: string) => boolean): void {
  parkedViewExempt = exempt;
}

function evictParkedViews(): void {
  const parked = [...views.values()].filter((v) => v.parked);
  let over = parked.length - PARKED_VIEWS;
  for (const victim of parked) {
    if (over <= 0) {
      return;
    }
    if (!parkedViewExempt(victim.chatID)) {
      disposeChatView(victim.chatID);
      over -= 1;
    }
  }
}

function pruneDeadViews(): void {
  for (const chatID of [...views.keys()]) {
    if (get(chatID) === undefined) {
      disposeChatView(chatID);
    }
  }
}

/**
 * The real per-view dispose: `disposeTurnBody` per card, the chat's tool effects, the container's removal. Every
 * exit path runs this, never a bare empty reconcile that would leave parked DOM behind.
 */
export function disposeChatView(chatID: string): void {
  const view = views.get(chatID);
  if (view === undefined) {
    return;
  }
  for (const card of view.el.querySelectorAll<HTMLElement>(".turn")) {
    const turnID = card.getAttribute(KEY_ATTR);
    if (turnID !== null) {
      disposeTurnBody(turnID);
    }
  }
  // Every clamp in the view in one sweep; `parkView` deliberately keeps its clamps and re-measures on unpark.
  releaseClampsIn(view.el);
  releaseMarkdownIn(view.el);
  releaseFooterFitsIn(view.el);
  // After the row disposal, which records one last height per entry. Heights are keyed `(turnID, seq)`, and the cache
  // survives unmounts, so the view's dispose is where they stop meaning anything.
  forgetHeights(get(chatID)?.turn_order ?? []);
  disposeToolEffectsForChat(chatID, view.el);
  releaseQuietWatchIn(view.el);
  view.el.remove();
  views.delete(chatID);
  if (activeView === view) {
    activeView = null;
    lastPaintedId = undefined;
  }
}

/**
 * Pause one turn's body: dispose its live bindings, finish its reveals, and suspend its tool-card effects. The
 * render, DOM and card stay.
 */
function pauseTurnBody(view: ChatView, turnID: string): void {
  disposeTurnEffects(turnID);
  pauseAssistantBody(turnID);
  suspendToolEffectsFor(
    view.chatID,
    turnID,
    mountedToolCalls(turnID).map((tc) => tc.id),
    view.el,
  );
}

/**
 * Resume one turn's body after the catch-up paint. A closed turn only re-arms; one open at park rebuilds, since its
 * bindings were disposed and only a fresh render guarantees what landed while parked.
 */
function resumeTurnBody(
  view: ChatView,
  session: Session,
  turnID: string,
  body: HTMLElement,
  t: Turn | undefined,
): void {
  if (t !== undefined && view.pausedStreaming.has(turnID)) {
    rebuildTurnBody(session, t, body);
    return;
  }
  resumeAssistantBody(turnID);
  resumeToolEffectsFor(session.id, turnID, mountedToolCalls(turnID), view.el);
}

/** Rebuild a turn's body in place, keeping the card and its window; old render state goes through unmount disposal. */
function rebuildTurnBody(session: Session, t: Turn, body: HTMLElement): void {
  const want = mountedWindow(t.id) ?? bodyRange(t, wantedWindow.get(t.id) ?? EMPTY_RANGE);
  // Before the render's own disposers, which would drop the terminal links.
  const reattach = detachToolEffectsForRebuild(session.id, body);
  disposeTurnEffects(t.id);
  finalizeAssistantBody(t.id);
  disposeAssistantBody(t.id);
  clearTurnSigs(t.id);
  releaseMarkdownIn(body);
  heldMutation(() => {
    body.replaceChildren();
    buildAssistantBody(body, t, session.id, turnIsLive(t), want);
    // The wipe took the head spacer.
    syncSpacers(body, t, mountedWindow(t.id) ?? want);
  });
  reattach();
}

/**
 * Show hook status moved which hook entries draw a card (`entryRenders`), so the active view rebuilds every mounted
 * body and a parked view is dropped, to be built afresh at its next activation.
 */
function redrawForHookVisibility(): void {
  for (const view of [...views.values()]) {
    if (view !== activeView) {
      disposeChatView(view.chatID);
      continue;
    }
    const session = get(view.chatID);
    if (session === undefined) {
      continue;
    }
    const byID = new Map(projectTurns(session).map((t) => [t.id, t]));
    for (const [turnID, body] of mountedBodies(view)) {
      const t = byID.get(turnID);
      if (t !== undefined) {
        rebuildTurnBody(session, t, body);
      }
    }
    // The rail, the faces and the window read the same predicate.
    bumpMessages(view.chatID, "shape");
  }
}

/**
 * Resume every paused body of the unparked view, then drain buffered terminal output once. One projection for the
 * pass, rather than one per body.
 */
function resumeView(view: ChatView, session: Session): void {
  const byID = new Map(projectTurns(session).map((t) => [t.id, t]));
  for (const [turnID, body] of mountedBodies(view)) {
    resumeTurnBody(view, session, turnID, body, byID.get(turnID));
  }
  view.pausedStreaming.clear();
  drainParkedTerminals(session.id, view.el);
}

/** Dispose one turn's per-entry effects, on turn end and on unmount. */
function disposeTurnEffects(turnID: string): void {
  const per = entryEffects.get(turnID);
  if (per !== undefined) {
    disposeEntryEffects(turnID, [...per.keys()]);
  }
}

/**
 * Per-entry cleanups (turn id to entry `seq`): an entry leaving the window takes its own subscriptions. Turn end
 * and card removal release everything.
 */
const entryEffects = new Map<string, Map<number, (() => void)[]>>();

function pushEntryEffect(turnID: string, seq: number, fn: () => void): void {
  let per = entryEffects.get(turnID);
  if (per === undefined) {
    per = new Map();
    entryEffects.set(turnID, per);
  }
  const arr = per.get(seq);
  if (arr === undefined) {
    per.set(seq, [fn]);
  } else {
    arr.push(fn);
  }
}

/** Run and clear the cleanups for `seqs`: the window drop's half of the contract. */
function disposeEntryEffects(turnID: string, seqs: Iterable<number>): void {
  const per = entryEffects.get(turnID);
  if (per === undefined) {
    return;
  }
  for (const seq of seqs) {
    const arr = per.get(seq);
    per.delete(seq);
    for (const fn of arr ?? []) {
      fn();
    }
  }
  if (per.size === 0) {
    entryEffects.delete(turnID);
  }
}

/**
 * Turn ids newly appended since the last paint. The entry animation and the sent-turn pin read it, and both stay
 * silent for a replay or prepend the reader did not cause.
 */
const appendNewIds = new Set<string>();
let lastNewestTurnID: string | undefined;
let lastPaintedId: string | undefined;

/** The newest resident turn id, where the next arrival walk starts; `turn_order` is file order. */
function newestTurnID(s: Session): string | undefined {
  return s.turn_order[s.turn_order.length - 1];
}

function svgTemplate(markup: string): () => Node {
  const tpl = document.createElement("template");
  tpl.innerHTML = markup;
  const content = tpl.content;
  return () => content.cloneNode(true);
}

// ---------------------------------------------------------------------------
// Public entry point
// ---------------------------------------------------------------------------

let mounted = false;

initToolCallbacks({ refreshGroupHeader });
onHookVisibility(redrawForHookVisibility);
initTurnActionCallbacks({ svgTemplate });
initBlockRenderer({
  pushEntryEffect,
  disposeEntryEffects,
  makeRow,
  makeEvent: buildEvent,
  liveAnchorChanged: followTargetChanged,
});
// The refusal callout's Rewind reuses this module's rewind flow; injected because refusal.ts cannot import this.
setRefusalRewindHandler((target, anchor) => {
  void handleRewindClick(target, anchor).catch((e: unknown) => {
    console.warn("refusal rewind failed", e);
  });
});

/**
 * Mount the chat view, once, from app.ts boot: reconciles on every store bump. Streaming chunks flow through
 * per-block signals, not this effect.
 */
export function mountChatView(): void {
  if (mounted) {
    return;
  }
  mounted = true;
  initFollowModel();
  registerTranscriptOwner({
    take: takeParkReads,
    drop: () => {
      parkReads = null;
    },
    painted: (chatID) => views.has(chatID) && (get(chatID)?.turn_order.length ?? 0) > 0,
    current: (chatID) => getActiveId() === chatID,
    swap: (chatID) => {
      if (getPaintedId() === chatID && getActiveId() === chatID && activeView?.chatID !== chatID) {
        untracked(paint);
      }
      parkReads = null;
    },
  });
  // In the positioned outer wrapper, not the scroller, so it does not scroll away with the content.
  mountTurnRail($.messagesWrapOuter);
  // Both stub-landing surfaces call this module's on-demand build; injected because a static import back would cycle.
  initTurnRailCallbacks({ mountTurnBody, activeView: activeTranscriptView });
  // The ordinal is resolved in this projection, the one the grant is clamped against.
  initSearchRevealBuilder((chatID, turnID, entryID) => {
    const t = turnByID.get(turnID);
    return mountTurnBody(chatID, turnID, t === undefined ? undefined : turnOrdinalOf(t, entryID));
  }, foldReleasedTurn);
  // Scrolling re-windows, not repaints. Two hooks: the gesture says the reader moved, and the viewport change is the
  // frame to measure in. `onViewportChange` alone also fires for the hold a pass's own mutations cause.
  onReaderGesture(noteReaderMoved);
  onViewportChange(windowPass);
  onContentResize(queueCoverPass);
  onLiveEdgeRequest(mountLiveEdge);
  onBus(BUS_FOLDS_CHANGED, () => {
    const id = getPaintedId();
    if (id !== "") {
      bumpMessages(id, "shape");
    }
  });
  // whoami can name the API key after the transcript painted, and the newest row's Sign in again follows it.
  effect(() => {
    touch(apiKeySignsIn());
    untracked(() => {
      const id = getPaintedId();
      if (id !== "") {
        bumpMessages(id, "shape");
      }
    });
  });
  // The tool layer sits below this module, so the multiplexer injects whether a view is parked and that a resident
  // view's chat must not have its messages evicted.
  initToolViewCallbacks({
    isCardParked: (card) => {
      for (const v of views.values()) {
        if (v.parked && v.el.contains(card)) {
          return true;
        }
      }
      return false;
    },
  });
  registerEvictionExemption((chatID) => views.has(chatID));
  // Page unload is the one moment every view goes away; close/delete/LRU dispose per view.
  registerCleanup(teardownAll);
  // Inputs: which chat is painted, and that chat's transcript version. Header-only updates bump no version.
  effect(() => {
    const id = watchPaintedId();
    touch(messagesVersionOf(id));
    paint();
  });
}

// ---------------------------------------------------------------------------
// The follow model's two client-side obligations.
// ---------------------------------------------------------------------------

/**
 * Entries the reader can reach, which the resume chip counts; `entryRenders` is the test, so laned entries and fold
 * kinds, which add no height, are not counted.
 */
function entryCount(turns: readonly Turn[]): number {
  let n = 0;
  for (const t of turns) {
    // `entryRenders` reads `hookStatusShown`.
    n += reachable(t.body, String(hookStatusShown()), () => {
      const folds = turnFolds(t, "");
      return t.body.filter((e) => entryRenders(e, "", folds)).length;
    });
  }
  return n;
}

const reachable = bodyMemo<number>();

/** Reachable entries present when the reader last entered Reading. */
let followBaseline = 0;

/** Chunk and tool paints cannot add a reachable entry, so the walk runs once per full pass. */
let reachableEntries = 0;

function initFollowModel(): void {
  // Following pins to the active text block, not the document bottom, or a large card below it scrolls the sentence
  // away. A registry read, since the follow path runs per frame.
  setAnchorProvider(getLiveAnchor);
  onReadingStateChange((next) => {
    if (next === "reading") {
      // A fresh count at the park, over the last full pass's projection: what is on screen.
      reachableEntries = entryCount(lastTurns);
      followBaseline = reachableEntries;
    }
    refreshResumeLabel();
  });
}

/** The resume control is the one element that knows the reader is behind, so it says how far. */
function refreshResumeLabel(): void {
  if (readingState() === "following") {
    return;
  }
  const session = getPainted();
  const behind = reachableEntries - followBaseline;
  if (behind > 0) {
    setResumeLabel(`${String(behind)} new block${behind === 1 ? "" : "s"}`);
    return;
  }
  // Nothing new since they parked: say what the turn is doing rather than a count of zero.
  setResumeLabel(
    session !== undefined && sessionBusy(session) ? session.working_label || "Working" : "Latest",
  );
}

/**
 * What this pass wants per turn on two axes: fold open/closed and residency. Computed before the reconcile so a new
 * card is born in its final state; existing cards go through `applyFoldPass`.
 */
interface FoldPlan {
  open: boolean;
  mounted: boolean;
  /** False for the newest turn, a running turn and one whose fold hides nothing; true for every
   *  stub, where the toggle is the only way to a body. */
  canFold: boolean;
}
const foldPlan = new Map<string, FoldPlan>();

/**
 * Turn id to the ordinals its body may hold now: the plan's window united with the reader's demand. `has()` is
 * `mounted`, so it is cleared per pass.
 */
const wantedWindow = new Map<string, EntryRange>();

/** A range covering nothing, for a turn that renders nothing, so `.is-bodyless` has a body to mark. */
const EMPTY_RANGE: EntryRange = { from: 0, to: 0 };

/** Every ordinal a turn could have, for a caller with no range to name. */
const WHOLE_TURN: EntryRange = { from: 0, to: Number.MAX_SAFE_INTEGER };

function covers(outer: EntryRange, inner: EntryRange): boolean {
  return outer.from <= inner.from && outer.to >= inner.to;
}

function hull(a: EntryRange, b: EntryRange): EntryRange {
  return { from: Math.min(a.from, b.from), to: Math.max(a.to, b.to) };
}

/** A client-space span: the scrollport plus one scrollport each side. */
interface Band {
  readonly top: number;
  readonly bottom: number;
}

/** The span residency may not unmount from: a row dropped in it would blank the screen or arrive on the next one. */
function readerBand(): Band {
  const box = getScrollEl().getBoundingClientRect();
  return { top: box.top - box.height, bottom: box.bottom + box.height };
}

/** A collapsed region, laid out under a zero-height clip. */
const CLOSED_REGION = ".uip-disclosure-region[inert], .subagent-block.collapsed > .subagent-body";

/**
 * What the reader sees of `row`: the row, or the box of the outermost closed disclosure holding it, whose own
 * box lies. Dropping every row in a disclosure takes its box with them.
 */
function outermostShown(row: Element): Element | null {
  let shown = row;
  let closed = row.closest(CLOSED_REGION);
  while (closed !== null) {
    const up = closed.parentElement;
    if (up === null) {
      return null;
    }
    shown = up;
    closed = up.closest(CLOSED_REGION);
  }
  return shown;
}

function seenRange(turnID: string, band: Band): EntryRange | undefined {
  const have = mountedWindow(turnID);
  if (have === undefined) {
    return undefined;
  }
  let from = -1;
  let to = -1;
  for (let seq = have.from; seq < have.to; seq++) {
    const row = blockElement(turnID, seq);
    const shown = row === undefined ? null : outermostShown(row);
    if (shown === null || geometrySkipped(shown)) {
      continue;
    }
    const box = shown.getBoundingClientRect();
    if (box.top >= band.bottom) {
      break;
    }
    if (box.bottom > band.top) {
      from = from < 0 ? seq : from;
      to = seq + 1;
    }
  }
  return from < 0 ? undefined : { from, to };
}

/**
 * The ordinals of each openable turn that its spacers, or its stub's face, stand for inside `band`, priced as the
 * spacers price them. Invariant: a pass mounts every turn whose box meets the band, whichever turn the reader holds,
 * so after it no spacer shows in the viewport; the ordinal budget alone would spend itself on short rows and leave a
 * neighbour's spacer on screen.
 */
function coverBand(openable: readonly Turn[], band: Band): Map<string, EntryRange> {
  const out = new Map<string, EntryRange>();
  const byID = new Map(openable.map((t) => [t.id, t]));
  const line = getScrollEl().getBoundingClientRect().top + readingLineOffset();
  for (const card of turnCards(paintRoot())) {
    const t = byID.get(card.getAttribute(KEY_ATTR) ?? "");
    const box = card.getBoundingClientRect();
    if (t === undefined || box.bottom <= band.top || box.top >= band.bottom) {
      continue;
    }
    const range = coverCard(t, card, box, band, line);
    if (range !== undefined) {
      out.set(t.id, range);
    }
  }
  return out;
}

function coverCard(
  t: Turn,
  card: HTMLElement,
  box: DOMRect,
  band: Band,
  line: number,
): EntryRange | undefined {
  const span = turnSpan(t);
  const have = mountedWindow(t.id);
  if (have === undefined) {
    if (card.querySelector(":scope > .turn-body") !== null || span === 0) {
      return undefined;
    }
    // A stub: the tail of a turn above the reader, the head of one below, as far as the band reaches past its face.
    if (box.bottom <= line) {
      const whole = spacerHeight(t, { from: span, to: span }, "head", "");
      const px = Math.min(whole, box.bottom - band.top);
      const at = spacerOrdinalAt(t, { from: span, to: span }, "head", "", Math.max(0, whole - px));
      return at === undefined ? undefined : { from: at, to: span };
    }
    const at = spacerOrdinalAt(t, { from: 0, to: 0 }, "tail", "", band.bottom - box.top);
    return at === undefined ? undefined : { from: 0, to: at + 1 };
  }
  let out: EntryRange | undefined;
  const spacers = card.querySelectorAll<HTMLElement>(
    ':scope > .turn-body > .turn-space[data-space="head"], :scope > .turn-space[data-space="tail"]',
  );
  for (const sp of spacers) {
    const side = sp.dataset["space"] === "head" ? "head" : "tail";
    const r = sp.getBoundingClientRect();
    const lo = Math.max(band.top, r.top, box.top);
    const hi = Math.min(band.bottom, r.bottom, box.bottom);
    if (hi <= lo) {
      continue;
    }
    const a = spacerOrdinalAt(t, have, side, "", lo - r.top);
    const b = spacerOrdinalAt(t, have, side, "", hi - r.top);
    if (a !== undefined && b !== undefined) {
      const r2 = { from: Math.min(a, b), to: Math.max(a, b) + 1 };
      out = out === undefined ? r2 : hull(out, r2);
    }
  }
  return out;
}

/** Whether any turn's spacer shows inside the scrollport, the state `coverBand` exists to prevent; `ahead` px moves
 *  the port down the content, to a position the scroller has not landed on yet. */
function spacerInView(ahead = 0): boolean {
  if (gapInView(ahead)) {
    return true;
  }
  const scrollport = getScrollEl().getBoundingClientRect();
  const port = { top: scrollport.top + ahead, bottom: scrollport.bottom + ahead };
  for (const card of turnCards(paintRoot())) {
    const box = card.getBoundingClientRect();
    if (box.bottom <= port.top || box.top >= port.bottom) {
      continue;
    }
    for (const sp of card.querySelectorAll(".turn-space")) {
      const r = sp.getBoundingClientRect();
      if (Math.min(r.bottom, box.bottom, port.bottom) - Math.max(r.top, box.top, port.top) > 0.5) {
        return true;
      }
    }
  }
  return false;
}

/** Whether a run of unmounted cards shows inside the scrollport, moved `ahead` px down the content. */
function gapInView(ahead = 0): boolean {
  const port = getScrollEl().getBoundingClientRect();
  return turnGaps(paintRoot()).some((gap) => {
    const r = gap.getBoundingClientRect();
    return Math.min(r.bottom, port.bottom + ahead) - Math.max(r.top, port.top + ahead) > 0.5;
  });
}

/** Where the reader is: the turn on the reading line, folded or not (undefined at the live edge), the residency anchor,
 *  which is the first openable card from that turn down, and off the live edge the ordinals each turn shows in the
 *  reader band and the ordinals that cover it (`coverBand`). */
interface ReaderPosition {
  readonly turnID: string | undefined;
  readonly anchor: ResidencyAnchor | undefined;
  readonly seen: ReadonlyMap<string, EntryRange>;
  readonly covered: ReadonlyMap<string, EntryRange>;
}

const AT_LIVE_EDGE: ReaderPosition = {
  turnID: undefined,
  anchor: undefined,
  seen: new Map(),
  covered: new Map(),
};

/** Reads only, so a caller can take it before its first write. */
function readerPosition(turns: readonly Turn[], openable: readonly Turn[]): ReaderPosition {
  const line = readingPlace(turns, openable);
  if (line === undefined) {
    return AT_LIVE_EDGE;
  }
  const band = readerBand();
  const seen = new Map<string, EntryRange>();
  for (const t of turns) {
    const range = seenRange(t.id, band);
    if (range !== undefined) {
      seen.set(t.id, range);
    }
  }
  return { ...line, seen, covered: coverBand(openable, band) };
}

/** The turns the window grows over: a folded body holds zero height. A store predicate, never `data-folded`. */
function openableOf(chatID: string, turns: readonly Turn[]): Turn[] {
  return turns.filter((t, i) => isTurnOpen(chatID, t, i, turns.length) || !turnFoldHides(t));
}

function computeFoldPlan(
  chatID: string,
  turns: readonly Turn[],
  openable: readonly Turn[],
  reader: ReaderPosition,
  growOnly = false,
  keptCards?: readonly string[],
): void {
  foldPlan.clear();
  turnByID.clear();
  wantedWindow.clear();
  readerAnchor = reader.anchor;
  planCardBand(chatID, turns, reader.turnID, keptCards);
  // The dispatcher's one turn-scope input: a render holds one turn and cannot see its neighbours' runs.
  const owners = runCardOwners(turns);
  setRunCardOwners(owners);
  ownedRuns.clear();
  for (const [run, owner] of owners) {
    ownedRuns.set(owner.turn, `${ownedRuns.get(owner.turn) ?? ""}${run}=${owner.entry};`);
  }
  // The transcript's root lane; `planResidency` takes no default.
  const window = planResidency(
    openable.filter((t) => cardBand.has(t.id)),
    reader.anchor,
    "",
  );
  for (const [i, t] of turns.entries()) {
    turnByID.set(t.id, t);
    if (!cardBand.has(t.id)) {
      continue;
    }
    const hides = turnFoldHides(t);
    const policyOpen = isTurnOpen(chatID, t, i, turns.length);
    // The reader's request outranks the plan until it expires; the covering range wins, never the hull, which can
    // span a whole huge turn.
    const asked = demandRange(chatID, t);
    const grown = window.get(t.id);
    // A replace retracts nothing here: the next pass's drop and `syncSpacers` do, so the body is briefly over-height,
    // never under.
    const merged =
      grown === undefined ? asked : asked === undefined || covers(grown, asked) ? grown : asked;
    // Residency never takes what the reader can see: an ordinal mounted in the band stays, whatever the budget.
    const seen = reader.seen.get(t.id);
    const cover = reader.covered.get(t.id);
    // A pass no reader move asked for only fills: it keeps every mounted ordinal, and the next reader pass trims.
    const held = growOnly ? mountedWindow(t.id) : undefined;
    const kept = [seen, cover, held].reduce<EntryRange | undefined>(
      (acc, r) => (r === undefined ? acc : acc === undefined ? r : hull(acc, r)),
      merged,
    );
    // A turn that renders nothing is bodied whatever the budget, for `.is-bodyless`; one with rows is a stub, since
    // an empty range emits the whole-turn tail spacer.
    const range = kept ?? (rendersNothing(t) ? EMPTY_RANGE : undefined);
    const mounted = range !== undefined;
    if (range !== undefined) {
      wantedWindow.set(t.id, range);
    }
    // A hides-nothing turn stays open while resident: its face would equal its body.
    const wantOpen = policyOpen || (!hides && mounted);
    foldPlan.set(t.id, {
      // A stub has no body, so it cannot render open; the override survives for the next pass.
      open: wantOpen && mounted,
      mounted,
      canFold: !mounted || (hides && i < turns.length - 1 && t.outcome !== "running"),
    });
  }
  deferAboveReader(turns, reader.anchor);
}

/** The turns whose cards the plan mounts; every other turn stands in a gap (`card-band.ts`). */
const cardBand = new Set<string>();

/** The band the view's children were last reconciled to, which the window pass compares against. */
let appliedBand = "";

/** What each turn's card is worth to the band and the gaps: a mounted card its delivered size, else `cardHeight`. */
function cardPricer(): (turnID: string) => number {
  const sizes = new Map<string, number>();
  for (const card of turnCards(paintRoot())) {
    const px = childBlockSize(card);
    const id = card.getAttribute(KEY_ATTR);
    if (px !== undefined && id !== null) {
      sizes.set(id, px);
    }
  }
  return (id) => sizes.get(id) ?? cardHeight(id);
}

/** The band around the reader's turn (the newest at the live edge), plus the live pin's turn and the one holding the
 *  focus; `kept`, when given, is the band instead. The reader's own turn, never the residency anchor: most turns are
 *  folded, so the next openable one can be the newest, and a band there leaves the reader on a gap. */
function planCardBand(
  chatID: string,
  turns: readonly Turn[],
  readerTurn: string | undefined,
  kept: readonly string[] | undefined,
): void {
  cardBand.clear();
  if (kept !== undefined) {
    for (const id of kept) {
      cardBand.add(id);
    }
    return;
  }
  const ids = turns.map((t) => t.id);
  const found = readerTurn === undefined ? -1 : ids.indexOf(readerTurn);
  const at = found >= 0 ? found : ids.length - 1;
  if (at < 0) {
    return;
  }
  const { from, to } = bandAround(ids, at, CARD_BAND_VIEWPORTS * portBlockSize(), cardPricer());
  for (const id of ids.slice(from, to)) {
    cardBand.add(id);
  }
  const pin = demandPin;
  if (pin?.chatID === chatID && (Date.now() <= pin.until || isTurnRevealed(chatID, pin.turnID))) {
    cardBand.add(pin.turnID);
  }
  // Removing the focused card would drop the keyboard's place and any menu open in it.
  const focused = document.activeElement?.closest(".turn")?.getAttribute(KEY_ATTR);
  if (typeof focused === "string" && ids.includes(focused)) {
    cardBand.add(focused);
  }
}

/**
 * Keep a stub whose body would mount above the reading line (under its header, over its footer) a stub while the
 * room the reader's gesture holds growth in cannot take the body's price, nearest the line first: past the room, the
 * reader meets a false top over loaded content until the gesture ends. The line, not the residency anchor, which can
 * sit on a card above it. A held stub stays held for the rest of the gesture: mounted once it crosses the line, its
 * body would land on screen and move the text under it. At rest, `keepHeldStubsOnScreen` decides.
 */
function deferAboveReader(turns: readonly Turn[], anchor: ResidencyAnchor | undefined): void {
  let room = roomInGesture();
  if (room === Number.POSITIVE_INFINITY) {
    keepHeldStubsOnScreen();
    return;
  }
  if (anchor === undefined) {
    return;
  }
  const port = getScrollEl().getBoundingClientRect();
  const line = port.top + readingLineOffset();
  const byID = new Map(turns.map((t) => [t.id, t]));
  const cards = turnCards(paintRoot());
  // Rows settling to their real size can spend the room past 0; bodies wholly above the scrollport give it back,
  // farthest first, as the stubs they are held at until rest.
  let owed = -room;
  for (const card of cards) {
    const t = byID.get(card.getAttribute(KEY_ATTR) ?? "");
    const header = card.querySelector(":scope > .turn-header");
    const box = card.getBoundingClientRect();
    if (owed <= 0 || box.bottom > port.top) {
      break;
    }
    if (t === undefined || t.id === anchor.turnID || foldPlan.get(t.id)?.mounted !== true) {
      continue;
    }
    owed -= box.height - (header?.getBoundingClientRect().height ?? 0);
    heldStubs.add(t.id);
  }
  for (const card of cards.reverse()) {
    const t = byID.get(card.getAttribute(KEY_ATTR) ?? "");
    if (t === undefined) {
      continue;
    }
    if (!heldStubs.has(t.id)) {
      if (foldPlan.get(t.id)?.open !== true || mountedWindow(t.id) !== undefined) {
        continue;
      }
      const header = card.querySelector(":scope > .turn-header") ?? card;
      if (header.getBoundingClientRect().bottom > line) {
        continue;
      }
      const span = turnSpan(t);
      const price = spacerHeight(t, { from: span, to: span }, "head", "");
      if (price <= room) {
        room -= price;
        continue;
      }
      heldStubs.add(t.id);
    }
    foldPlan.set(t.id, { open: false, mounted: false, canFold: true });
    wantedWindow.delete(t.id);
  }
  if (heldStubs.size > 0 && !restPassQueued) {
    restPassQueued = true;
    void whenAtRest().then(() => {
      restPassQueued = false;
      windowPass("settle");
    });
  }
}

/**
 * At rest a held stub mounts only once no part of it is on screen: mounted in view, its body would push away the text
 * the reader stopped at. The reader opens one by its header (`mountFoldToggle`), and a jump to it opens it too.
 */
function keepHeldStubsOnScreen(): void {
  if (heldStubs.size === 0) {
    return;
  }
  const port = getScrollEl().getBoundingClientRect();
  const onScreen = new Set<string>();
  for (const card of turnCards(paintRoot())) {
    const id = card.getAttribute(KEY_ATTR) ?? "";
    const box = card.getBoundingClientRect();
    if (heldStubs.has(id) && box.bottom > port.top && box.top < port.bottom) {
      onScreen.add(id);
    }
  }
  for (const id of heldStubs) {
    if (!turnByID.has(id)) {
      continue; // another chat's, judged when its view is painted
    }
    if (!onScreen.has(id) || demandPin?.turnID === id || mountedWindow(id) !== undefined) {
      heldStubs.delete(id);
      continue;
    }
    foldPlan.set(id, { open: false, mounted: false, canFold: true });
    wantedWindow.delete(id);
  }
}

/** The stubs `deferAboveReader` holds for the reader's current gesture, and after it while they are on screen. */
const heldStubs = new Set<string>();

/** A window pass waits for the reader's gesture to end, to mount what `deferAboveReader` held back. */
let restPassQueued = false;

/** How long a `demandPin` lives if nothing clears it: clears a smooth `jumpTo` flight and `scroll.ts`'s 700ms pin. */
const PIN_GOAL_MS = 2000;

/**
 * Where the reader last asked to be, and until when. `mountTurnBody` is the only writer. One slot: a jump leaves
 * the turn it jumped from.
 */
let demandPin: { chatID: string; turnID: string; at: number; until: number } | undefined;

/**
 * The ordinals explicitly asked for in `t`: the live pin, one overscan each side.
 */
function demandRange(chatID: string, t: Turn): EntryRange | undefined {
  // `turnSpan`, not a rendered count: a grant is `seq` space.
  const span = turnSpan(t);
  const pin = demandPin;
  // A revealed turn is a standing request the clock may not take back; the single pin slot bounds it to one turn.
  if (
    pin?.chatID === chatID &&
    pin.turnID === t.id &&
    (Date.now() <= pin.until || isTurnRevealed(chatID, t.id))
  ) {
    // Clamped into the span: a recorded ordinal outlives its block, and an `at` past the span grants `from > to`.
    const at = Math.min(Math.max(pin.at, 0), Math.max(0, span - 1));
    return {
      from: Math.max(0, at - OVERSCAN_ENTRIES),
      to: Math.min(span, at + OVERSCAN_ENTRIES),
    };
  }
  return undefined;
}

/** The latest projection per turn id; the fold toggle reads it, since its closure holds the build-time turn. */
const turnByID = new Map<string, Turn>();

/** The last full pass's projection, the active view's, which `windowPass` re-filters per scroll frame and
 *  `parkView` reads the reader's position over. */
let lastTurns: readonly Turn[] = [];

/**
 * The reader's turn and the residency anchor, or `undefined` for the live edge. Openable is the store predicate, never
 * `data-folded`, which a deferral can leave behind the plan.
 */
function readingPlace(
  turns: readonly Turn[],
  openable: readonly Turn[],
): Pick<ReaderPosition, "turnID" | "anchor"> | undefined {
  // Following outranks every DOM read: it means pinned to the live edge, and measuring a filling body lands behind it.
  if (readingState() === "following") {
    return undefined;
  }
  const scrollEl = getScrollEl();
  if (scrollEl.scrollHeight <= scrollEl.clientHeight) {
    return undefined;
  }
  const grown = new Map(openable.map((t) => [t.id, t]));
  const line = scrollEl.getBoundingClientRect().top + readingLineOffset();
  // A reading line in a gap holds no text: the turn the gap prices there, so one pass mounts what the reader sees.
  const inGap = gapTurnOnLine(line);
  if (inGap !== undefined) {
    const next = turns.slice(turns.findIndex((t) => t.id === inGap)).find((t) => grown.has(t.id));
    return { turnID: inGap, anchor: next === undefined ? undefined : { turnID: next.id, at: 0 } };
  }
  const cards = turnCards(paintRoot());
  // The scroll owner's held text, so the plan and the hold never stand on two lines.
  const held = readerAt();
  const heldCard = held?.closest<HTMLElement>(".turn") ?? null;
  const from = heldCard === null ? -1 : cards.indexOf(heldCard);
  // Rects, not `offsetTop`: `scroll.ts` `scrollFrameRect` owns why.
  const top = scrollEl.getBoundingClientRect().top + scrollEl.clientTop;
  const at = from >= 0 ? from : pickIndex(cards, top);
  const onLine = cards[from >= 0 ? from : pickIndex(cards, line)];
  const turnID = onLine?.getAttribute(KEY_ATTR) ?? undefined;
  for (let i = at; i < cards.length; i++) {
    const card = cards[i];
    const t = grown.get(card?.getAttribute(KEY_ATTR) ?? "");
    if (card === undefined || t === undefined) {
      continue;
    }
    // A card stepped forward to starts below the reader, so its first ordinal is the seed.
    const ordinal =
      i !== at
        ? 0
        : held !== null && from >= 0
          ? heldOrdinal(t, card, held)
          : cardOrdinal(t, card, top);
    return { turnID, anchor: { turnID: t.id, at: ordinal } };
  }
  return { turnID, anchor: undefined };
}

/** The turn a gap prices at the client-space `line`, or undefined when no gap holds it. The spacing under a gap is the
 *  gap's, and so is all that is above it when it is the first of the column (the history skeleton). */
function gapTurnOnLine(line: number): string | undefined {
  for (const box of turnGaps(paintRoot())) {
    const r = box.getBoundingClientRect();
    const gap = gapOf.get(box);
    const first = box.previousElementSibling?.matches(".turn, .turn-gap") !== true;
    if (gap !== undefined && (first || r.top <= line) && line < r.bottom + TURN_GAP_PX) {
      return gapTurnAt(gap.turnIDs, line - r.top, cardHeight);
    }
  }
  return undefined;
}

/** The ordinal of `t` that `el` renders: an entry or what holds it gives its seq, the turn header 0, anything after
 *  the body (the footer) the last mounted ordinal. A held body or card means the line is on a spacer or a gap, so the
 *  ordinal is the one the spacer prices on the reading line. */
function heldOrdinal(t: Turn, card: HTMLElement, el: Element): number {
  const range = mountedWindow(t.id);
  if (range === undefined || card.hasAttribute("data-folded")) {
    return 0;
  }
  const port = getScrollEl().getBoundingClientRect();
  const held = el.getBoundingClientRect();
  // A held row off screen means the reader sees only spacer (a drop deep into one): the plan mounts what the
  // spacer prices on the line, or the screen stays blank.
  if (held.bottom <= port.top || held.top >= port.bottom) {
    return cardOrdinal(t, card, port.top + readingLineOffset());
  }
  const member =
    el.closest<HTMLElement>("[data-entry-seq]") ??
    el.closest(".tool-group")?.querySelector<HTMLElement>("[data-entry-seq]") ??
    null;
  const seq = Number(member?.dataset["entrySeq"]);
  if (member?.dataset["entryTurn"] === t.id && Number.isInteger(seq)) {
    return seq;
  }
  // An open entry carries no seq: the ordinal its render files it under.
  for (let at = range.from; at < range.to; at++) {
    if (blockElement(t.id, at)?.contains(el) === true) {
      return at;
    }
  }
  if (card.querySelector(":scope > .turn-header")?.contains(el) === true) {
    return 0;
  }
  const body = card.querySelector(":scope > .turn-body");
  if (el === card || body?.contains(el) === true) {
    return cardOrdinal(t, card, port.top + readingLineOffset());
  }
  return Math.max(range.from, range.to - 1);
}

/** The index of the last entry starting at or above the client-space `top`, or 0; a subpixel short still counts. */
function pickIndex(entries: readonly HTMLElement[], top: number): number {
  let at = 0;
  for (const [i, e] of entries.entries()) {
    if (e.getBoundingClientRect().top < top + 1) {
      at = i;
    }
  }
  return at;
}

/**
 * The ordinal of `t` at the client-space `top` inside its card; a card rendered folded answers its first ordinal.
 * Over a spacer, or above the head one, it is the ordinal the spacer prices there, so one pass reaches a reader
 * dropped deep into it.
 * One level, since the renderer files one element per mounted `seq`; the range is the render's own (`mountedWindow`).
 */
function cardOrdinal(t: Turn, card: HTMLElement, top: number): number {
  const turnID = t.id;
  const range = mountedWindow(turnID);
  if (range === undefined || card.hasAttribute("data-folded")) {
    return 0;
  }
  const body = card.querySelector<HTMLElement>(":scope > .turn-body");
  const head = body?.querySelector<HTMLElement>(':scope > .turn-space[data-space="head"]');
  const tail = card.querySelector<HTMLElement>(':scope > .turn-space[data-space="tail"]');
  const headBox = head?.getBoundingClientRect();
  const tailBox = tail?.getBoundingClientRect();
  const priced =
    headBox !== undefined && top < headBox.bottom
      ? spacerOrdinalAt(t, range, "head", "", Math.max(0, top - headBox.top))
      : tailBox !== undefined && top >= tailBox.top
        ? spacerOrdinalAt(t, range, "tail", "", top - tailBox.top)
        : undefined;
  if (priced !== undefined) {
    return priced;
  }
  // A prose run files every seq against its one row, so the element's first seq is the ordinal.
  const seqs: number[] = [];
  const rows: HTMLElement[] = [];
  for (let seq = range.from; seq < range.to; seq++) {
    const row = blockElement(turnID, seq);
    if (row !== undefined && row !== rows[rows.length - 1]) {
      seqs.push(seq);
      rows.push(row);
    }
  }
  return seqs[pickIndex(rows, top)] ?? range.from;
}

/** Drop the pin once the reader has arrived within one overscan of it; a pin outside `openable` expires at `until`. */
function clearArrivedPin(chatID: string, { turnID, anchor }: ReaderPosition): void {
  const pin = demandPin;
  if (pin === undefined || anchor === undefined) {
    return;
  }
  // The reader's own turn: the anchor alone can be the pinned turn from far above it, and the pin holds its card.
  if (pin.chatID === chatID && pin.turnID === turnID && pin.turnID === anchor.turnID) {
    if (Math.abs(anchor.at - pin.at) < OVERSCAN_ENTRIES) {
      demandPin = undefined;
    }
  }
}

/** Whether the current full pass mounted a new card: born-folded cards queue nothing, so `fillViewport` needs this. */
let paintMountedCards = false;

/** Park the mounted view with no successor, so the next paint of any chat is a full chat-switch
 *  pass; the transcript root is left empty for a box the caller paints there. */
export function parkPaintedView(): void {
  if (activeView !== null) {
    parkView(activeView);
  }
  lastPaintedId = undefined;
}

function paint(): void {
  const session = getPainted();
  if (session === undefined) {
    // Touch the views only when there is genuinely no painted chat: an empty reconcile during a chat switch, then a
    // re-populate, flashes.
    if (getPaintedId() === "") {
      // Hide without disposing: the last-tab window can reopen this chat. Disposal belongs to close/delete.
      pruneDeadViews();
      parkPaintedView();
    }
    return;
  }
  const isChatSwitch = lastPaintedId !== session.id;
  let unparked = false;
  if (isChatSwitch) {
    if (
      swapDeferred(session.id) &&
      session.turn_order.length === 0 &&
      session.residency !== "loaded" &&
      !isEmptyChat(session)
    ) {
      // Nothing to show yet: the outgoing view stays until the cover shows or the turns land.
      return;
    }
    swapTranscript();
    // Park first: its reads must precede every write of the task, and pruning disposes views.
    if (activeView !== null && activeView.chatID !== session.id) {
      parkView(activeView);
    }
    parkReads = null;
    pruneDeadViews();
    // Already active only after a switch pass that threw: its finally landed the restore, and a second attach would
    // put the reader back on the park's snapshot.
    if (activeView?.chatID !== session.id) {
      unparked = activateView(session.id);
    }
  }
  let cards: HTMLElement[] | null;
  let passed = false;
  try {
    cards = paintPass(session, isChatSwitch, unparked);
    passed = true;
  } finally {
    if (unparked && activeView !== null) {
      // After the pass, one that threw included: a body left paused never takes another write.
      resumeView(activeView, session);
    }
    if (isChatSwitch) {
      // After the pass's last write: the restore's saved position, and a Following view's pin, are the switch's only
      // scroll writes, and the first lays out the one layout the switch forces. In a finally, so a pass that throws
      // never leaves the restore pending, which would turn every later hold off.
      applyPendingRestore();
    }
    if (!passed) {
      // The effect runner swallows the throw, so no caller lifts the cover, and a parked re-show has no later paint.
      releaseCover(session.id);
    }
  }
  if (cards === null) {
    return;
  }
  // The one releaser for content: an empty turn list is a chat still loading, unless the window is
  // the server's answer or the chat has nothing to load.
  if (cards.length > 0 || session.residency === "loaded" || isEmptyChat(session)) {
    releaseCoverOverBuiltRows(session.id);
  }
}

/** The chat whose cover waits on the owed builds of the rows the reader landed on; "" when none. */
let coverOwed = "";
let coverCheckFrame = 0;

/**
 * Lift `chatID`'s cover now (once the near observer has sized the landing's boxes, while the cover
 * shows), or, while it holds bodies this pass could only start, from the first frame once no
 * unbuilt row shows where the reader lands. In the frame, so the paint task forces no layout read
 * of its own. A release in the task needs no landing read: the scroll owner's follow write runs in
 * the next frame before it renders.
 */
function releaseCoverOverBuiltRows(chatID: string): void {
  coverOwed = "";
  const gen = ++coverReleaseGen;
  if (!coverShown() || !coverHeld(chatID)) {
    liftOverBuiltRows(chatID);
    return;
  }
  // An unreported box lays out at its intrinsic size and grows a frame after the lift.
  whenNearSettled(() => {
    if (gen === coverReleaseGen && getPaintedId() === chatID) {
      liftOverBuiltRows(chatID);
    }
  });
}

let coverReleaseGen = 0;

function liftOverBuiltRows(chatID: string): void {
  if (!paintedOwesBuild() || !coverHeld(chatID)) {
    releaseCover(chatID);
    return;
  }
  coverContentPainted(chatID);
  cancelAnimationFrame(coverCheckFrame);
  coverCheckFrame = requestAnimationFrame(() => {
    coverCheckFrame = 0;
    if (getPaintedId() !== chatID) {
      return;
    }
    coverOwed = chatID;
    liftOwedCover();
  });
}

/** Lift a cover waiting on owed builds once none is left or none shows a spacer where the reader lands. */
function liftOwedCover(): void {
  const chatID = coverOwed;
  if (chatID === "" || getPaintedId() !== chatID) {
    return;
  }
  // At the landing, not the scroller: a page answered in a task is checked before the owner's follow write lands.
  if (!paintedOwesBuild() || !spacerInView(landingTop() - getScrollEl().scrollTop)) {
    coverOwed = "";
    releaseCover(chatID);
  }
}

/** Bring the painted view to the store's state and return the turn cards it walked; null when the flushed cause
 *  needed only tail bookkeeping. */
function paintPass(
  session: Session,
  isChatSwitch: boolean,
  unparked: boolean,
): HTMLElement[] | null {
  // What the flushed version was for, untracked by design. A chat switch is always the full pass.
  const flushed = isChatSwitch ? undefined : renderCauseOf(session.id);
  if (flushed?.cause === "chunk") {
    // Text growth of mounted entries: their signal effects painted it, so only tail bookkeeping remains.
    refreshResumeLabel();
    lastNewestTurnID = newestTurnID(session);
    return null;
  }
  if (flushed?.cause === "tool" && refreshToolTurn(session, flushed.turnID)) {
    // The keyed update refreshed that one turn; an absent render falls through to the full pass, which alone mounts.
    refreshResumeLabel();
    lastNewestTurnID = newestTurnID(session);
    return null;
  }
  // Only genuinely new appended turns get the entry animation.
  appendNewIds.clear();
  // A fetched window is a replay, and only the paint's cause says so: a cold open paints before `loadMessages`
  // resolves, so its post-fetch paint looks like a first prompt.
  const replayed = isChatSwitch || flushed?.cause === "load";
  if (!replayed) {
    // An unset tail means the previous paint held no turns, so every turn here arrived (a fresh chat's first prompt).
    // A tail the order no longer carries names no arrivals.
    let from = 0;
    if (lastNewestTurnID !== undefined) {
      // Reverse scan: the tail is near the end, so this is O(1) amortized.
      from = -1;
      for (let i = session.turn_order.length - 1; i >= 0; i--) {
        if (session.turn_order[i] === lastNewestTurnID) {
          from = i + 1;
          break;
        }
      }
    }
    if (from >= 0) {
      for (let i = from; i < session.turn_order.length; i++) {
        const id = session.turn_order[i];
        if (id !== undefined) {
          appendNewIds.add(id);
        }
      }
    }
  }
  const turns = projectTurns(session);
  const openable = openableOf(session.id, turns);
  lastTurns = turns;
  // An unparked view is read at its park: its restore lands after this pass's writes, so a read here would force a
  // layout at a position the reader is not at.
  // A turn the reader just sent overrides Reading; a replay or a prepend never lands in `appendNewIds`.
  const sent = turns.some((t) => t.trigger !== undefined && appendNewIds.has(t.id));
  const reader = sent
    ? AT_LIVE_EDGE
    : unparked && activeView !== null
      ? activeView.parkedAt
      : readerPosition(turns, openable);
  clearArrivedPin(session.id, reader);
  // A reading view unparks with the cards it parked with: its restore lands after this pass, so a band moved to the
  // parked anchor would mount and measure cards at a position the reader is not at yet.
  const kept = unparked && reader.turnID !== undefined ? parkedBand(paintRoot(), turns) : undefined;
  computeFoldPlan(session.id, turns, openable, reader, false, kept);
  paintMountedCards = false;
  paintSyncEntries = PAINT_SYNC_ENTRIES;
  const root = paintRoot();
  beginCardPass(session);
  // One walk builds the card list the rail, the fold pass and the cover release share.
  let cards: HTMLElement[] = [];
  inFullPass = true;
  try {
    heldMutation(() => {
      cards = reconcileView(root, turns, viewSpec);
      // Re-run per full pass: the set changes as pages load and turns arrive.
      setResidentTurns(cards);
      applyFoldPass(session.id, turns, cards, false);
      // The pin publishes a gesture that revokes the rail's pick.
      if (sent) {
        scrollToBottom();
      }
    });
  } finally {
    inFullPass = false;
    // A card a later window pass mounts is no arrival.
    appendNewIds.clear();
  }
  // After the fold pass: an unmounted card is owed no build, and a folded one builds invisibly.
  drainColdBuilds();
  finalizeStreamingIfNeeded(turns);
  reachableEntries = entryCount(turns);
  refreshResumeLabel();
  lastNewestTurnID = newestTurnID(session);
  syncQuietWatch(session, turns, cards);
  // Last: a pass that throws leaves the next paint a chat switch, so it runs the full pass again.
  lastPaintedId = session.id;
  return cards;
}

/** Bring `root`'s children to the plan's band and gaps, and return its turn cards. */
function reconcileView(
  root: HTMLElement,
  turns: readonly Turn[],
  spec: ReconcileSpec<Turn | TurnGap>,
): HTMLElement[] {
  const band = [...cardBand].join(",");
  reconcile(root, viewItems(turns, cardBand, cardPricer()), spec);
  appliedBand = band;
  return turnCards(root);
}

function turnGaps(root: HTMLElement): HTMLElement[] {
  const out: HTMLElement[] = [];
  for (const child of root.children) {
    if (child.classList.contains("turn-gap")) {
      out.push(child as HTMLElement);
    }
  }
  return out;
}

/** The cards a view parked with; a band that held the newest turn at its park also holds the turns that arrived
 *  since, as a band planned at the live end would. */
function parkedBand(root: HTMLElement, turns: readonly Turn[]): string[] {
  const kept = turnCards(root).map((c) => c.getAttribute(KEY_ATTR) ?? "");
  let tail: Element | null = root.lastElementChild;
  while (
    tail !== null &&
    !tail.classList.contains("turn") &&
    !tail.classList.contains("turn-gap")
  ) {
    tail = tail.previousElementSibling;
  }
  const last = kept[kept.length - 1];
  if (tail?.classList.contains("turn") === true && last !== undefined) {
    const at = turns.findIndex((t) => t.id === last);
    for (const t of at < 0 ? [] : turns.slice(at + 1)) {
      kept.push(t.id);
    }
  }
  return kept;
}

function turnCards(root: HTMLElement): HTMLElement[] {
  const out: HTMLElement[] = [];
  for (const child of root.children) {
    if (child.classList.contains("turn")) {
      out.push(child as HTMLElement);
    }
  }
  return out;
}

/** Not re-entrant: a pass's mutations move the scroller through the owner's hold. Across frames the plan-equality exit
 *  terminates. */
let inWindowPass = false;

/** Whether the full pass is building cards: under a cover, the one build that may finish the reader's body. */
let inFullPass = false;

/**
 * The plan the DOM was last brought to, which the window pass compares against. Not the current plan:
 * `startDemandBuild` writes its grant first, so comparing with itself would refuse the pass that applies it.
 */
let appliedPlan = "";

/**
 * Whether the reader stated a position since the last scroll pass. The scroll owner's holds and other writes
 * publish no gesture, so the pass cannot schedule itself.
 */
let readerMoved = false;

function noteReaderMoved(): void {
  readerMoved = true;
  // A position the reader states supersedes one they asked for; the anchor prices where they went.
  demandPin = undefined;
}

/**
 * Window the live edge in before the reader lands on it: landing first shows the spacers a reading window left there
 * until the next frame's pass.
 */
function mountLiveEdge(): void {
  demandPin = undefined;
  windowPass("live-edge");
}

type PassTrigger = "scroll" | "settle" | "live-edge" | "cover" | "demand";

let coverFrame = 0;

/** After a layout change no pass answered (rows settling to their real size, a fold's animation), re-plan in the next
 *  frame if it left a spacer in view; out of the resize delivery, where a mount would resize a delivered box. */
function queueCoverPass(): void {
  if (coverFrame !== 0) {
    return;
  }
  coverFrame = requestAnimationFrame(() => {
    coverFrame = 0;
    // Following plans from the live edge, which no fill may push past the budget, so there only a missing card counts.
    if (readingState() === "reading" ? spacerInView() : gapInView()) {
      windowPass("cover");
    }
  });
}

/** How many plans one window pass may apply while a spacer still shows in the viewport. */
const WINDOW_PASS_ROUNDS = 3;

/**
 * Re-window on a settled scroll frame the reader caused, over the last full pass's projection; `openable` is
 * recomputed since a fold toggle changes it.
 */
function windowPass(trigger: PassTrigger = "scroll"): void {
  if (inWindowPass) {
    return;
  }
  if (trigger === "scroll") {
    if (!readerMoved) {
      return;
    }
    readerMoved = false;
  }
  const session = getPainted();
  const turns = lastTurns;
  if (session === undefined || session.id !== lastPaintedId || turns.length === 0) {
    return;
  }
  // A filling body reports coordinates for a partial range; the builder's settle runs the skipped pass. A live-edge
  // request reads none (`readingPlace` answers Following first), and the builder re-reads `wantedWindow` per batch.
  if (
    trigger !== "live-edge" &&
    trigger !== "demand" &&
    (coldBuilds.size > 0 || turnBodyBuilds.size > 0)
  ) {
    return;
  }
  const openable = openableOf(session.id, turns);
  // Rows that came out shorter than their price can leave a spacer in view after one pass; each re-plan measures
  // them, so a few converge.
  for (let pass = 0; pass < WINDOW_PASS_ROUNDS; pass++) {
    const reader = readerPosition(turns, openable);
    clearArrivedPin(session.id, reader);
    computeFoldPlan(
      session.id,
      turns,
      openable,
      reader,
      trigger === "cover" || trigger === "demand",
    );
    if (planSignature() === appliedPlan) {
      if (pass === 0) {
        return; // the common case for a scroll that stays inside the overscan
      }
      break;
    }
    paintSyncEntries = PAINT_SYNC_ENTRIES;
    inWindowPass = true;
    try {
      heldMutation(() => {
        const root = paintRoot();
        if ([...cardBand].join(",") === appliedBand) {
          applyFoldPass(session.id, turns, turnCards(root), true);
          return;
        }
        const cards = reconcileView(root, turns, windowSpec);
        setResidentTurns(cards);
        applyFoldPass(session.id, turns, cards, true);
        syncQuietWatch(session, turns, cards);
      });
    } finally {
      inWindowPass = false;
    }
    if (!spacerInView()) {
      break;
    }
  }
  drainColdBuilds();
  refreshResumeLabel();
}

/** What the current plan asks of every turn, as one comparable string: the window pass's no-op exit. */
function planSignature(): string {
  const parts: string[] = [];
  for (const [id, plan] of foldPlan) {
    const range = wantedWindow.get(id);
    const window = range === undefined ? "-" : `${String(range.from)}:${String(range.to)}`;
    parts.push(
      `${id}|${String(plan.open)}${String(plan.mounted)}${String(plan.canFold)}|${window}`,
    );
  }
  return parts.join(",");
}

/**
 * The `tool`-cause fast path: refresh the owning turn's mounted body; false sends the caller to the full pass.
 * `projectTurn` slices one turn, since a tool update per frame must not walk the window.
 */
function refreshToolTurn(session: Session, turnID: string | undefined): boolean {
  if (turnID === undefined) {
    return false;
  }
  const t = projectTurn(session, turnID);
  if (t === undefined) {
    return false;
  }
  return refreshMessageCard(t, session.id, turnIsLive(t));
}

/** Refused mid-turn: KAS throws on a session with a live abortController. `mountRewind` disables the
 *  button; this is the second gate. A revert that lands gives the prompt's text (never its attachments)
 *  back to its chat's composer when the reader typed it (`giveBackComposerText`), and focuses the composer
 *  while that chat is still on screen. */
async function handleRewindClick(
  target: EntryPrompt,
  anchor: HTMLElement,
  returnTo?: HTMLElement,
): Promise<void> {
  const session = getPainted();
  if (session === undefined) {
    return;
  }
  if (sessionBusy(session)) {
    return;
  }
  // Through the projection: an undrawn turn is not one the reader chose to rewind to.
  const turns = projectTurns(session);
  const at = turns.findIndex((t) => t.trigger?.id === target.id);
  if (at < 0) {
    return;
  }
  if (refuseSecondRewind(session.id)) {
    return;
  }
  const opened = lastPress();
  const proceed = await confirmRewind(anchor, returnTo);
  if (!proceed) {
    return;
  }
  // The prompt as the page holds it now, before the cut: its sender can have been learned while the confirm was open.
  const now = get(session.id);
  const current =
    now === undefined
      ? undefined
      : projectTurns(now).find((t) => t.trigger?.id === target.id)?.trigger;
  rewindInFlight.set(session.id, target.id);
  paintRewinds(session.id);
  let outcome: Awaited<ReturnType<typeof rewindChat.dispatch>["outcome"]>;
  try {
    outcome = await rewindChat.dispatch({ chatID: session.id, messageID: target.id }).outcome;
  } finally {
    rewindInFlight.delete(session.id);
    const back = paintRewinds(session.id, target.id);
    // Disabling the focused button dropped focus to <body>; give it back while the button is still mounted.
    if (back?.isConnected === true && document.activeElement === document.body) {
      focusAs(back, opened);
    }
  }
  if (outcome.status !== "success") {
    return;
  }
  if (promptTypedByReader(target) && promptTypedByReader(current)) {
    giveBackComposerText(session.id, current.text);
  }
  // The composer follows the active chat, which can move before the painted transcript does.
  if (getPaintedId() === session.id && getActiveId() === session.id) {
    // Also over a draft: the cut is about to remove the clicked button, which would leave focus on <body>.
    $.promptInput.focus();
  }
}

/** True, with a notice saying why, when `chatID` already has a rewind in flight. */
function refuseSecondRewind(chatID: string): boolean {
  if (!rewindInFlight.has(chatID)) {
    return false;
  }
  chatNotice(chatID, "A rewind is already running.");
  return true;
}

/**
 * `/rewind`: the newest drawn prompt turn, through the confirm of the Rewind that targets it, with focus back on the
 * composer. False when `chatID` is not active or has no such turn.
 */
export async function rewindLatestTurn(chatID: string): Promise<boolean> {
  const session = getPainted();
  if (session?.id !== chatID) {
    return false;
  }
  const turns = projectTurns(session);
  for (let i = turns.length - 1; i >= 0; i--) {
    const trigger = turns[i]?.trigger;
    if (trigger !== undefined) {
      // A Rewind sits on the turn before its target, so none targets the first prompt: confirm on the composer.
      const btn = paintRewinds(chatID, trigger.id);
      if (btn !== undefined) {
        jumpTo(btn, { block: "nearest" });
      }
      await handleRewindClick(trigger, btn ?? $.promptInput, $.promptInput);
      return true;
    }
  }
  return false;
}

/**
 * The multiplexer-wide teardown on page unload: the per-view dispose for every resident view, then the shared
 * surfaces and module-global state. Exported for tests.
 */
export function teardownAll(): void {
  for (const chatID of [...views.keys()]) {
    disposeChatView(chatID);
  }
  // For what no view reaches: a detached render's effects and rows a view walk could not see. Idempotent.
  disposeAllToolEffects();
  disposeQuietWatch();
  resetBlockRenders();
  resetScrollState();
  resetTurnRail();
  lastPaintedId = undefined;
  lastNewestTurnID = undefined;
  parkReads = null;
}

// Two keyed levels: turns by id, then each card's `.turn-body` over its entries. Safe because reconcile considers
// only keyed children, so a card's header and footer are invisible to the inner pass.

/** What the current full pass reads for every card alike; `beginCardPass` sets it before the reconcile. */
let passSession: Session | undefined;
let passBusy = false;
let passKey = "";

function beginCardPass(session: Session): void {
  passSession = session;
  // Once per pass: `sessionBusy` walks every held turn.
  passBusy = sessionBusy(session);
  const tier = document.documentElement.getAttribute("data-pointer") ?? "";
  // The footer's counts and the face read `hookStatusShown`; the footer's file links read the root.
  passKey = `${session.id}|${String(passBusy)}|${newestTurnID(session) ?? ""}|${tier}|${String(hookStatusShown())}|${workspaceRoot()}`;
}

/** turn id → the runs whose card that turn hosts, as `run=entry;` pairs; `computeFoldPlan` rebuilds it. */
const ownedRuns = new Map<string, string>();

/** The names `namedWake` filled in: the rest of the wake is its held entry, which the turn's stamp covers. */
function wakeNames(w: Turn["wake"]): string {
  if (w === undefined) {
    return "";
  }
  let out = w.run_name ?? "";
  for (const s of w.steers ?? []) {
    out += `|${s.run_name ?? ""}`;
  }
  return out;
}

function hasTurnBody(card: HTMLElement): boolean {
  for (const child of card.children) {
    if (child.classList.contains("turn-body")) {
      return true;
    }
  }
  return false;
}

/** The inputs compared to skip an unchanged card; an input missing here leaves that card stale. */
const cardInputs = new WeakMap<HTMLElement, readonly unknown[]>();

function cardInputsOf(card: HTMLElement, t: Turn): readonly unknown[] {
  const state = passSession?.turns.get(t.id);
  const plan = wantedWindow.get(t.id);
  const have = mountedWindow(t.id);
  let lanes = "";
  for (const o of t.openEntries.values()) {
    lanes += `${o.lane ?? ""}:${o.id}:${String(o.n)};`;
  }
  const chatID = passSession?.id ?? "";
  return [
    passKey,
    state,
    state === undefined ? 0 : turnRevision(state),
    t.body.length,
    lanes,
    t.outcome,
    t.trigger,
    t.rewindTo,
    t.branchFrom,
    wakeNames(t.wake),
    ownedRuns.get(t.id) ?? "",
    plan?.from,
    plan?.to,
    have?.from,
    have?.to,
    hasPendingBuild(t.id),
    heightsRevision(t.id),
    card.hasAttribute("data-folded"),
    hasTurnBody(card),
    liveRefusalFor(chatID, t.id),
    codeReferencesFor(chatID, t.id),
    apiKeySignsIn().peek(),
  ];
}

const turnSpec: ReconcileSpec<Turn> = {
  key: (t) => t.id,
  mount: (t) => {
    const card = buildTurn(t);
    // Only a genuinely new turn animates; replays and prepends mount silently.
    if (appendNewIds.has(t.id)) {
      card.setAttribute("data-chat-entry", "");
    }
    cardInputs.set(card, cardInputsOf(card, t));
    return card;
  },
  update: (card, t) => {
    const inputs = cardInputsOf(card, t);
    const prev = cardInputs.get(card);
    if (prev?.every((v, i) => Object.is(v, inputs[i])) === true) {
      return;
    }
    updateTurn(card, t);
    cardInputs.set(card, cardInputsOf(card, t));
  },
  onRemove: (card, key) => {
    const px = childBlockSize(card);
    if (px !== undefined) {
      recordCardHeight(key, px);
    }
    // The face holds only prose and leaves with the card. The body is never asked for again, so dispose it here.
    disposeTurnBody(key);
    releaseQuietWatchIn(card);
    // A rewind truncation drops a card while its view lives, so `disposeChatView` never runs for it.
    releaseClampsIn(card);
    releaseMarkdownIn(card);
    releaseFooterFitsIn(card);
  },
};

/** turn gap box → the gap it was last sized for. */
const gapOf = new WeakMap<HTMLElement, TurnGap>();

function sizeGap(box: HTMLElement, gap: TurnGap): void {
  gapOf.set(box, gap);
  const px = `${String(gap.px)}px`;
  if (box.style.blockSize !== px) {
    box.style.blockSize = px;
  }
}

/** The view's children: the band's cards through `turnSpec`, each run of the other turns as one gap box. `cards`
 *  false leaves a surviving card to the fold pass, as the window pass does. */
function bandSpec(cards: boolean): ReconcileSpec<Turn | TurnGap> {
  return {
    key: (item) => (isTurnGap(item) ? item.key : item.id),
    mount: (item) => {
      if (!isTurnGap(item)) {
        return turnSpec.mount(item);
      }
      const box = el("div", { className: "turn-space turn-gap" });
      box.dataset["space"] = "gap";
      sizeGap(box, item);
      return box;
    },
    update: (node, item) => {
      if (isTurnGap(item)) {
        sizeGap(node, item);
      } else if (cards) {
        turnSpec.update?.(node, item);
      }
    },
    onRemove: (node, key) => {
      if (!node.classList.contains("turn-gap")) {
        turnSpec.onRemove?.(node, key);
      }
    },
  };
}
const viewSpec = bandSpec(true);
const windowSpec = bandSpec(false);

/** The caret's input: a turn with no `turn_close` is still being written, which `outcome: "running"` means. */
function turnIsLive(t: Turn): boolean {
  return t.outcome === "running";
}

/**
 * The residency range snapped to whole prose runs, since an edge inside a run would mount two rows with two
 * parsers. Every mount, price and completion test reads through here, so they agree where the body ends.
 */
function bodyRange(t: Turn, range: EntryRange): EntryRange {
  return sliceTurn(t, range);
}

type SpacerSide = "head" | "tail";

/**
 * An element, not `padding-block`, which transitions. The head spacer is the body's first child, so the body's top
 * edge, a scroll-anchor candidate, holds still while the head moves; the tail is the body's next sibling, since the
 * renderer appends streamed entries to the body.
 */
function syncSpacers(body: HTMLElement, t: Turn, want: EntryRange): void {
  // What is mounted, never what a caller asked for: a slice inside a wider mounted window would price phantom rows.
  const range = mountedWindow(t.id) ?? want;
  // `seq` space: a rendered count reads short and withdraws a tail spacer the window still owes.
  const span = turnSpan(t);
  placeSpacer(body, "head", range.from > 0 ? spacerPx(t, range, "head") : 0);
  placeSpacer(body, "tail", range.to < span ? spacerPx(t, range, "tail") : 0);
}

function placeSpacer(body: HTMLElement, side: SpacerSide, px: number): void {
  const host = side === "head" ? body : body.parentElement;
  if (host === null) {
    return;
  }
  const held = host.querySelector<HTMLElement>(`:scope > .turn-space[data-space="${side}"]`);
  if (px <= 0) {
    held?.remove();
    return;
  }
  const space = held ?? el("div", { className: "turn-space" });
  if (held === null) {
    space.dataset["space"] = side;
    if (side === "head") {
      body.prepend(space);
    } else {
      body.after(space);
    }
  }
  space.style.blockSize = `${String(px)}px`;
}

/**
 * One spacer's worth: 0 when it stands for no box (`placeSpacer` removes at 0), else floored at 1px. Priced at
 * collection on purpose: pricing a batch's drops from that batch's measurements measured 19x more drift. The estimate
 * reads high, the safe direction.
 */
function spacerPx(t: Turn, range: EntryRange, side: SpacerSide): number {
  // The root lane stated, not defaulted: the price and the residency budget must answer `entryRenders` alike.
  const px = spacerHeight(t, range, side, "");
  return px > 0 ? Math.max(1, px) : 0;
}

/**
 * Drop everything `turnID`'s mounted body owns. From the reconcile's onRemove and the eviction. Per-entry release
 * and height recording happen at the window drop, so this reads no layout.
 */
function disposeTurnBody(turnID: string): void {
  // Flush any live markdown stream, then drop the render state.
  finalizeAssistantBody(turnID);
  disposeAssistantBody(turnID);
  // Nothing else clears a mounted turn's signals before page teardown.
  clearTurnSigs(turnID);
}

// ---------------------------------------------------------------------------
// Per-role builders + updaters
// ---------------------------------------------------------------------------

/**
 * Apply the plan to every card. Deferred while reading, since content vanishing above the reader is the failure;
 * `immediate` (the window pass) skips the deferral. The scroll owner holds the reader's position (`heldMutation`).
 */
function applyFoldPass(
  chatID: string,
  turns: readonly Turn[],
  cards: readonly HTMLElement[],
  immediate: boolean,
): void {
  const hits = new Map<string, number>();
  const byID = new Map<string, Turn>();
  for (const t of turns) {
    // `countsByTurn` is keyed by the server's session-absolute turn number, which `t.n` now is.
    hits.set(t.id, searchHitCount(t.n));
    byID.set(t.id, t);
  }
  const changes: (() => void)[] = [];
  const flips: { card: HTMLElement; folded: boolean; t: Turn | undefined }[] = [];
  // A pass that refused a turn records nothing: recording an unapplied plan drops the delta until the next gesture.
  let refused = false;
  const record = (): void => {
    if (!refused) {
      appliedPlan = planSignature();
    }
  };
  for (const card of cards) {
    const id = card.getAttribute(KEY_ATTR);
    if (id === null) {
      continue;
    }
    setHitCount(card, hits.get(id) ?? 0);
    const plan = foldPlan.get(id);
    const open = plan?.open ?? true;
    const wantMounted = plan?.mounted ?? true;
    // The affordance tracks the plan as turns arrive and stop running.
    card.toggleAttribute("data-no-fold", !(plan?.canFold ?? true));
    const t = byID.get(id);
    const folded = card.hasAttribute("data-folded");
    const body = card.querySelector<HTMLElement>(":scope > .turn-body");
    if (wantMounted && body === null && t !== undefined) {
      // No whole-turn fallback: `wantMounted` is `wantedWindow.has(id)`.
      const range = wantedWindow.get(id);
      if (range !== undefined) {
        if (folded) {
          // Hidden build: the card is folded, so the body lands at zero height.
          startTurnBody(card, t, range);
        } else {
          // A card mid-deferral is visible, so its build joins the deferred batch.
          changes.push(() => {
            if (card.isConnected) {
              startTurnBody(card, t, range);
            }
          });
        }
      }
    } else if (!wantMounted && body !== null) {
      changes.push(() => {
        // A deferred transition is a request, re-checked when it runs: a newer plan may want this body.
        if (!card.isConnected || wantedWindow.has(id)) {
          return;
        }
        unmountTurnBody(card);
      });
    } else if (body !== null && t !== undefined) {
      if (!collectWindowMove(chatID, changes, card, body, t)) {
        refused = true;
      }
    }
    if (open === !folded) {
      if (!open && t !== undefined) {
        // Keep the face current; a keyed no-op when nothing changed.
        syncTurnFace(card, t);
      }
      continue;
    }
    flips.push({ card, folded: !open, t });
  }
  if (changes.length === 0 && flips.length === 0) {
    record();
    // Born-folded cards queue nothing, so the pagination trigger still needs restoring.
    if (paintMountedCards) {
      fillViewport();
    }
    return;
  }
  const apply = (): void => {
    heldMutation(() => {
      for (const change of changes) {
        change();
      }
      setCardsFolded(flips);
      for (const { card, t } of flips) {
        if (t !== undefined) {
          syncTurnFace(card, t);
        }
      }
    });
    // After the batch: a change the plan moved under has skipped itself.
    record();
    // A build in that batch got its first slice only, and the batch can run long after the paint.
    drainColdBuilds();
    // Folding can shrink the page below the viewport, leaving no scroll event to paginate.
    fillViewport();
  };
  if (immediate) {
    apply();
    return;
  }
  deferWhileReading(apply);
}

/** What moving `t`'s window costs an existing body. False when the turn was refused, so the plan is not recorded. */
function collectWindowMove(
  chatID: string,
  changes: (() => void)[],
  card: HTMLElement,
  body: HTMLElement,
  t: Turn,
): boolean {
  if (hasPendingBuild(t.id)) {
    // A still-owed cold build would mount whole on this frame; it converges on the moved range itself.
    return false;
  }
  const plan = wantedWindow.get(t.id);
  if (plan === undefined) {
    return true; // no plan entry, so nothing of this turn is in the signature either
  }
  const want = bodyRange(t, plan);
  const have = mountedWindow(t.id);
  if (have === undefined) {
    return true; // nothing mounted for this turn, so the cold build owns its whole range
  }
  if (want.from === have.from && want.to === have.to) {
    return true;
  }
  const live = turnIsLive(t);
  // The pass's own chat, never `getPaintedId()`, since the closure runs at a later frame.
  changes.push(() => {
    // Re-checked when it runs: a newer plan's pass has already applied itself.
    const now = wantedWindow.get(t.id);
    if (now?.from !== plan.from || now.to !== plan.to || !card.isConnected) {
      return;
    }
    heldMutation(() => {
      if (want.from < have.from) {
        mountHeadRange(t, want, live);
      } else if (want.from > have.from) {
        dropHead(t, want);
      }
      if (want.to < have.to) {
        dropTail(t, want);
      } else if (want.to > have.to && !hasPendingBuild(t.id)) {
        updateAssistantBody(body, t, chatID, live, want);
      }
      syncSpacers(body, t, mountedWindow(t.id) ?? want);
    });
  });
  return true;
}

/**
 * Whether `card`'s body mounts every ordinal of `t`, so "copy as text" is complete. Asked of the render, never
 * `wantedWindow`, which leads the body.
 */
function bodyHoldsWholeTurn(card: HTMLElement, t: Turn): boolean {
  if (card.querySelector(":scope > .turn-body") === null) {
    return false;
  }
  const have = mountedWindow(t.id);
  return have !== undefined && covers(have, bodyRange(t, WHOLE_TURN));
}
initTurnActionsBodyProbe(bodyHoldsWholeTurn);

/**
 * Wire the header's fold toggle. The click records the reader's choice, which outranks the two-newest rule and
 * persists per chat.
 */
function mountFoldToggle(header: HTMLElement, card: HTMLElement, t: Turn): void {
  const btn = header.querySelector<HTMLButtonElement>(
    ":scope > .turn-head-row > .turn-fold-toggle",
  );
  if (btn === null || btn.dataset["bound"] === "") {
    return;
  }
  btn.dataset["bound"] = "";
  // The fold opens the request and the body together; a stub's body takes its id when it is built.
  const req = header.querySelector<HTMLElement>(":scope > .turn-req");
  if (req !== null) {
    req.id = `${card.id}-req`;
  }
  btn.setAttribute("aria-controls", `${card.id}-req ${turnBodyID(card)}`);
  btn.addEventListener("click", () => {
    // A no-fold turn's header is not a control; `isTurnOpen` ignores overrides for the newest and running turns, so
    // recording one would spring a surprise fold later.
    if (card.hasAttribute("data-no-fold")) {
      return;
    }
    const open = card.hasAttribute("data-folded");
    const chatID = getPaintedId();
    if (chatID !== "") {
      setTurnOpen(chatID, t.id, open);
    }
    const fresh = turnByID.get(t.id) ?? t;
    heldStubs.delete(t.id);
    if (open && chatID !== "" && card.querySelector(":scope > .turn-body") === null) {
      // Opening a stub: build it hidden, then unfold, all within this interaction.
      mountTurnBody(chatID, t.id)
        .then(() => {
          setCardFolded(card, false);
          syncTurnFace(card, fresh);
          bumpMessages(chatID, "shape");
        })
        .catch((e: unknown) => {
          console.warn("[messages] stub body build failed", e);
        });
      return;
    }
    // Immediate: the reader's own action is not deferred.
    setCardFolded(card, !open);
    syncTurnFace(card, fresh);
  });
  // The whole header band folds, like the tool and delegate cards; `wireRowToggle` keeps nested clicks and selection.
  wireRowToggle(header, btn);
}

/**
 * Fold `turnID` now if search's reveal released it and nothing else holds it open, as a hand toggle folds: the fold
 * pass defers a fold while the reader reads, and find's reader is always reading.
 */
function foldReleasedTurn(chatID: string, turnID: string): void {
  if (chatID !== getPaintedId()) {
    return;
  }
  const t = turnByID.get(turnID);
  const card = paintRoot().querySelector<HTMLElement>(`.turn[${KEY_ATTR}="${CSS.escape(turnID)}"]`);
  const at = lastTurns.findIndex((x) => x.id === turnID);
  if (t === undefined || card === null || card.hasAttribute("data-folded") || at < 0) {
    return;
  }
  if (card.hasAttribute("data-no-fold") || isTurnOpen(chatID, t, at, lastTurns.length)) {
    return;
  }
  setCardFolded(card, true);
  syncTurnFace(card, t);
}

function turnBodyID(card: HTMLElement): string {
  return `${card.id}-body`;
}

/** Show a turn's search-hit count, so the folded list says which turns are worth opening. */
function setHitCount(card: HTMLElement, n: number): void {
  const badge = card.querySelector<HTMLElement>(
    ":scope > .turn-header > .turn-head-row > .turn-hit-count",
  );
  if (badge === null) {
    return;
  }
  badge.textContent = n > 0 ? String(n) : "";
}

function setCardFolded(card: HTMLElement, folded: boolean): void {
  setCardsFolded([{ card, folded }]);
}

function setCardsFolded(items: readonly { card: HTMLElement; folded: boolean }[]): void {
  const slides: TurnFold[] = [];
  for (const { card, folded } of items) {
    const flip = (): void => {
      card.toggleAttribute("data-folded", folded);
      const header = card.querySelector<HTMLElement>(":scope > .turn-header");
      if (header !== null) {
        queueWakeRowSync(header);
        // On the toggle, not the band: a roleless div takes no `aria-expanded` (axe `aria-allowed-attr`).
        header
          .querySelector<HTMLButtonElement>(":scope > .turn-head-row > .turn-fold-toggle")
          ?.setAttribute("aria-expanded", folded ? "false" : "true");
      }
    };
    const body = card.querySelector<HTMLElement>(":scope > .turn-body");
    if (body === null || card.hasAttribute("data-folded") === folded) {
      flip();
      continue;
    }
    slides.push({ body, folded, apply: flip });
  }
  slideTurnFolds(slides);
}

// A collapsed turn keeps the open layout: header, a face with the turn's last message and fallback lines (`turnFace`)
// where the body was, and the ledger. The face carries no run card; the composer's run bar is a live run's persistent surface.

/** Per-card content key that detects when the face must be rebuilt; the face's tables are released when it goes. */
const turnFaces = new WeakMap<HTMLElement, string>();

function faceKey(t: Turn): string {
  // An outcome flip is when the last message can be superseded by text of the same length.
  return `${t.outcome}|${turnFace(t)
    .map((p) => (p.kind === "row" ? `r${String(p.entry.seq)}` : String(p.text.length)))
    .join(",")}`;
}

function disposeTurnFace(card: HTMLElement): void {
  if (!turnFaces.has(card)) {
    return;
  }
  turnFaces.delete(card);
  const face = card.querySelector<HTMLElement>(":scope > .turn-face");
  if (face !== null) {
    releaseMarkdownIn(face);
    face.remove();
  }
}

/** Build or refresh the face to match the fold state; idempotent per content key, so cheap every pass. */
function syncTurnFace(card: HTMLElement, t: Turn): void {
  if (!card.hasAttribute("data-folded")) {
    disposeTurnFace(card);
    return;
  }
  const key = faceKey(t);
  if (turnFaces.get(card) === key) {
    return;
  }
  disposeTurnFace(card);
  const face = el("div", { className: "turn-face" });
  for (const part of turnFace(t)) {
    if (part.kind === "row") {
      face.appendChild(buildEvent(part.entry));
      continue;
    }
    const bubble = buildAssistantBubble(part.text, false);
    bubble.root.classList.add("turn-face-prose");
    face.appendChild(bubble.root);
  }
  // No failure text here: `syncTurnNotice` carries it at card level.
  if (face.childElementCount === 0) {
    // Nothing to show: the ledger row alone carries the fold.
    turnFaces.set(card, key);
    return;
  }
  // A card-level child in the body's slot, so the footer's grid is untouched. Anchored on the notice when one exists,
  // so a folded card's reason sits below its answer whatever the call order.
  const anchor =
    card.querySelector<HTMLElement>(":scope > .turn-notice") ??
    card.querySelector<HTMLElement>(":scope > .turn-footer");
  if (anchor !== null) {
    anchor.before(face);
  } else {
    card.appendChild(face);
  }
  turnFaces.set(card, key);
}

/**
 * Mount or refresh the outcome notice: one card-level row saying why the turn ended badly, or which bound cut a
 * completed turn short, tinted by severity; while it runs, how long it has been quiet. Card-level so it survives a
 * stub with no body; `syncTurnFace`'s anchor keeps it last before the ledger.
 */
function syncTurnNotice(card: HTMLElement, t: Turn): void {
  syncNoticeText(card, t, getPaintedId());
  syncNoticeAction(card, t);
}

/** Whether t is the painted chat's newest turn, the one turn whose notice may offer an action. */
function isNewestTurn(t: Turn): boolean {
  const s = get(getPaintedId());
  return s?.turn_order[s.turn_order.length - 1] === t.id;
}

/**
 * Whether the notice offers to compact: the turn overflowed the window, is still the newest, and no compaction
 * has landed since. Whatever the auto compaction switch says: a turn that overflowed with it on was one kiro-cli's own
 * compaction did not save.
 */
function offersCompact(t: Turn): boolean {
  if (closeOfBody(t.body)?.failure_kind !== "context_limit" || !isNewestTurn(t)) {
    return false;
  }
  const closeAt = t.body.findIndex((e) => e.kind === "turn_close");
  return !t.body.some((e, i) => i > closeAt && e.kind === "compaction");
}

type NoticeAction = "compact" | "sign-in" | "gateway-key";

/** The notice's action: Compact for an overflow, Sign in again for the newest turn's sign-in failure that a sign-in
 *  can mend, read from its close and never while the API key signs the engine in: a replayed close with no stored
 *  reason reads `sign_in` whatever signed the engine in. Enter gateway key while the organization still names a
 *  gateway. */
function noticeActionOf(t: Turn): NoticeAction | null {
  if (offersCompact(t)) {
    return "compact";
  }
  if (
    closeOfBody(t.body)?.failure_kind === "gateway_key" &&
    currentGovernance()?.gateway !== undefined &&
    isNewestTurn(t)
  ) {
    return "gateway-key";
  }
  if (
    signInMendsFailure(closeOfBody(t.body)?.failure_kind) &&
    !apiKeySignsIn().peek() &&
    isNewestTurn(t)
  ) {
    return "sign-in";
  }
  return null;
}

const NOTICE_LABELS: Record<NoticeAction, string> = {
  compact: "Compact the context",
  "sign-in": "Sign in again",
  "gateway-key": "Enter gateway key",
};

function noticeButton(action: NoticeAction): HTMLElement {
  const btn = el(
    "button",
    { type: "button", className: "btn-small", [CHROME_ATTR]: "" },
    NOTICE_LABELS[action],
  );
  switch (action) {
    case "compact": {
      const chatID = getPaintedId();
      btn.addEventListener("click", () => {
        void compactChat.dispatch({ chatID });
      });
      break;
    }
    case "sign-in":
      btn.addEventListener("click", showLoginModal);
      break;
    case "gateway-key":
      btn.addEventListener("click", () => {
        openSetting("general", GATEWAY_KEY_INPUT_ID);
      });
      break;
  }
  return btn;
}

/** The notice's one action, as a sibling, so the notice's text node stays what find-in-chat searches. */
function syncNoticeAction(card: HTMLElement, t: Turn): void {
  const existing = card.querySelector<HTMLElement>(":scope > .turn-notice-actions");
  const notice = card.querySelector<HTMLElement>(":scope > .turn-notice");
  const action = notice === null ? null : noticeActionOf(t);
  if (action === null || notice === null) {
    existing?.remove();
    return;
  }
  if (existing?.dataset["action"] === action) {
    return;
  }
  existing?.remove();
  const row = el("div", { className: "turn-notice-actions" }, noticeButton(action));
  row.dataset["action"] = action;
  notice.after(row);
}

function syncNoticeText(card: HTMLElement, t: Turn, chatID: string): void {
  const failure = turnFailureText(t);
  const text = failure !== "" ? failure : turnBoundText(t);
  let existing = card.querySelector<HTMLElement>(":scope > .turn-notice");
  if (text === "") {
    syncQuietLine(card, t, chatID, existing);
    return;
  }
  if (existing?.hasAttribute("data-quiet") === true) {
    existing.remove();
    existing = null;
  }
  // A bound's line rides a `clean` grade, so it takes the stop ink: the base ink is the failure red.
  const severity = failure === "" ? "stopped" : severityOf(t.outcome);
  // Only a failure reason is searched (turn_close's), so only it is a search unit.
  const unit = failure === "" ? undefined : "turn_failure";
  if (existing !== null) {
    if (existing.textContent !== text) {
      existing.textContent = text;
    }
    existing.dataset["severity"] = severity;
    existing.dataset["outcome"] = t.outcome;
    stampFindUnit(existing, unit);
    return;
  }
  const notice = el("div", { className: "turn-notice" }, text);
  stampFindUnit(notice, unit);
  notice.dataset["severity"] = severity;
  // The outcome beside the severity for the stated hue exception: `unknown` keeps a neutral ink, and severity alone
  // cannot tell it from `cancelled`.
  notice.dataset["outcome"] = t.outcome;
  // `status`, not `alert`: the turn has ended, and a repaint would re-announce an alert every pass.
  notice.setAttribute("role", "status");
  const footer = card.querySelector<HTMLElement>(":scope > .turn-footer");
  if (footer !== null) {
    footer.before(notice);
  } else {
    card.appendChild(notice);
  }
}

/** Whether `t` holds a tool call in flight, whose own card states its silence. A background job's card states none. */
function holdsCallInFlight(chatID: string, t: Turn): boolean {
  const settled = new Set<string>();
  for (const e of t.body) {
    const callID = e.kind === "tool_result" ? callIDOfToolResult(e.id) : null;
    if (callID !== null) {
      settled.add(callID);
    }
  }
  for (const e of t.body) {
    const call = payloadOf(e, "tool_call");
    if (call === undefined || settled.has(e.id)) {
      continue;
    }
    const shown = peekToolCallSig(chatID, t.id, call.id);
    if (isToolActive(shown?.status ?? call.status) && shown?.job === undefined) {
      return true;
    }
  }
  return false;
}

/** The silence a running turn's notice states, or undefined when it states none: while the turn starts or stops, or
 *  while another surface already speaks for it (a tool card's marker, a waiting decision, a compaction). */
function quietTurnSilence(session: Session, t: Turn, ms: number | undefined): number | undefined {
  if (ms === undefined || ms < SILENCE_THRESHOLD_MS || t.outcome !== "running") {
    return undefined;
  }
  if (!sessionBusy(session) || liveTurnState(session.run ?? IDLE_RUN) !== "running") {
    return undefined;
  }
  if (hasOwnPendingDecision(session.id) || session.compacting === true) {
    return undefined;
  }
  return holdsCallInFlight(session.id, t) ? undefined : ms;
}

/** The running turn's quiet line, in the notice slot a running turn leaves empty. CHROME with no find unit, since it
 *  states a fact about this view's frames; the count sits outside the live region, so a reader is told once. */
function syncQuietLine(
  card: HTMLElement,
  t: Turn,
  chatID: string,
  existing: HTMLElement | null,
): void {
  const session = get(chatID);
  // Untracked: the paint effect calls this too, and must not rerun on every tick. The quiet watch tracks the inputs.
  const ms = untracked(() =>
    session === undefined ? undefined : quietTurnSilence(session, t, turnSilenceMsFor(chatID)),
  );
  if (ms === undefined) {
    existing?.remove();
    return;
  }
  const minutes = silenceMinutes(ms);
  const count =
    existing?.hasAttribute("data-quiet") === true
      ? existing.querySelector<HTMLElement>(":scope > .turn-quiet-count")
      : null;
  if (count !== null) {
    if (count.textContent !== minutes) {
      count.textContent = minutes;
    }
    return;
  }
  existing?.remove();
  const notice = el(
    "div",
    { className: "turn-notice", [CHROME_ATTR]: "" },
    "No output for ",
    el("span", { className: "turn-quiet-count", "aria-live": "off" }, minutes),
  );
  notice.toggleAttribute("data-quiet", true);
  notice.setAttribute("role", "status");
  const footer = card.querySelector<HTMLElement>(":scope > .turn-footer");
  if (footer !== null) {
    footer.before(notice);
  } else {
    card.appendChild(notice);
  }
}

/** The painted chat's newest running turn's card and the effect that keeps its quiet line current with no frame. */
let quietWatch: { card: HTMLElement; dispose: () => void } | undefined;

function disposeQuietWatch(): void {
  quietWatch?.dispose();
  quietWatch = undefined;
}

/** Dispose the watch when its card is `root` or inside it: a card's removal, a view's park or dispose. */
function releaseQuietWatchIn(root: HTMLElement): void {
  if (quietWatch !== undefined && root.contains(quietWatch.card)) {
    disposeQuietWatch();
  }
}

/** Arm the watch on the newest running turn's card once per card, from the full pass rather than `updateTurn`, which
 *  the card-input check skips. A chat with no turn running needs no turn clock. */
function syncQuietWatch(
  session: Session,
  turns: readonly Turn[],
  cards: readonly HTMLElement[],
): void {
  const newest = turns[turns.length - 1];
  const card =
    newest?.outcome === "running"
      ? cards.find((c) => c.getAttribute(KEY_ATTR) === newest.id)
      : undefined;
  if (newest === undefined || card === undefined) {
    disposeQuietWatch();
    if (newest !== undefined && !sessionBusy(session)) {
      forgetTurnSilence(session.id);
    }
    return;
  }
  if (quietWatch?.card === card) {
    return;
  }
  disposeQuietWatch();
  const chatID = session.id;
  const turnID = newest.id;
  quietWatch = {
    card,
    dispose: effect(() => {
      // What moves the gate with no frame of the turn's own: the clock, a decision, and the session (run order,
      // compaction).
      const ms = turnSilenceMsFor(chatID);
      hasPendingDecision(chatID);
      watchBusy(chatID);
      untracked(() => {
        const showing = card.querySelector(":scope > .turn-notice[data-quiet]") !== null;
        if (!card.isConnected || (!showing && (ms === undefined || ms < SILENCE_THRESHOLD_MS))) {
          return;
        }
        const s = get(chatID);
        const t = s === undefined ? undefined : projectTurn(s, turnID);
        if (t !== undefined) {
          syncNoticeText(card, t, chatID);
        }
      });
    }),
  };
}

/**
 * Mount or refresh the licensed-code footnote and refusal callout. The precedence is resolved here, where both
 * halves meet: `turn_close` is durable and the live value answers until it exists. Card-level, for stubs.
 */
function syncTurnCloseNotes(card: HTMLElement, t: Turn, chatID: string): void {
  const close = closeOfBody(t.body);
  syncRefusal(card, close?.refusal ?? liveRefusalFor(chatID, t.id), t.trigger);
  syncCodeReferences(card, close?.code_references ?? codeReferencesFor(chatID, t.id));
  placeAboveFooter(card, ".refusal-callout");
  placeAboveFooter(card, ".code-refs");
}

/**
 * Keep an appended region above the ledger, moving only one below the footer: re-seating an attached node restarts
 * its animations and drops focus and `:hover` inside it.
 */
function placeAboveFooter(card: HTMLElement, selector: string): void {
  const region = card.querySelector<HTMLElement>(`:scope > ${selector}`);
  const footer = card.querySelector<HTMLElement>(":scope > .turn-footer");
  if (region === null || footer === null) {
    return;
  }
  const kids = [...card.children];
  if (kids.indexOf(region) > kids.indexOf(footer)) {
    footer.before(region);
  }
}

// --- The turn card ---

/**
 * Build one turn: tinted header (trigger), plain body (work), tinted footer (ledger), one card type for all. A
 * non-resident turn mounts as a stub (no `.turn-body`) folded at birth; a resident body uses the batched builder.
 */
function buildTurn(t: Turn): HTMLElement {
  const card = el("div", { className: "turn" });
  // The session-absolute anchor. Links land through the rail's jump: parked views keep their cards, so this id
  // exists once per resident view.
  card.id = turnAnchorID(t.n);

  const header = buildTurnHeader(headerData(t));
  mountFoldToggle(header, card, t);
  card.appendChild(header);
  card.toggleAttribute("data-running", t.outcome === "running");

  const plan = foldPlan.get(t.id);
  // Born with the fold affordance decided, so the toggle never flashes.
  card.toggleAttribute("data-no-fold", !(plan?.canFold ?? true));
  // The window entry is `plan.mounted`, so no whole-turn fallback.
  const range = wantedWindow.get(t.id);
  if (range !== undefined) {
    const body = el("div", { className: "turn-body", id: turnBodyID(card) });
    card.appendChild(body);
    startFirstSlice(body, t, bodyRange(t, range));
  } else {
    setCardFolded(card, true);
  }

  mountTurnFooter(card, t);
  // After the footer, which holds Rewind; the face's order is independent since it anchors on the notice.
  mountRewind(card, t);
  seedRunningTurn(t);
  syncTurnNotice(card, t);
  syncTurnCloseNotes(card, t, getPaintedId());
  syncTurnFace(card, t);
  syncTurnBodyless(card);
  paintMountedCards = true;
  return card;
}

function updateTurn(card: HTMLElement, t: Turn): void {
  const header = card.querySelector<HTMLElement>(":scope > .turn-header");
  if (header !== null) {
    updateTurnHeader(header, headerData(t));
  }
  card.toggleAttribute("data-running", t.outcome === "running");
  // Hands off three bodies: a stub has none, a body still owed a build is the builder's, and a dropped range is the
  // fold pass's.
  const body = card.querySelector<HTMLElement>(":scope > .turn-body");
  const plan = wantedWindow.get(t.id);
  if (body !== null && plan !== undefined && !hasPendingBuild(t.id)) {
    // Only the tail extension is reachable here: the renderer renders past `st.window.to` only; head extension is
    // the fold pass's `mountHeadRange`.
    const range = bodyRange(t, plan);
    heldMutation(() => {
      updateAssistantBody(body, t, getPaintedId(), turnIsLive(t), range);
      // What is mounted, not the plan: a plan the deferred fold pass has not applied would price away mounted rows.
      syncSpacers(body, t, mountedWindow(t.id) ?? range);
    });
  }
  mountTurnFooter(card, t);
  mountRewind(card, t);
  seedRunningTurn(t);
  syncTurnNotice(card, t);
  syncTurnCloseNotes(card, t, getPaintedId());
  syncTurnBodyless(card);
  syncTurnFace(card, t);
}

/** A running turn this view did not watch open (a reload, a second device) counts its silence from the build. */
function seedRunningTurn(t: Turn): void {
  if (t.outcome === "running") {
    seedTurnActivity(getPaintedId(), t.id);
  }
}

/** Start a stub's body in place from the current projection; `startFirstSlice` decides how much lands this frame. */
function startTurnBody(card: HTMLElement, t: Turn, range: EntryRange): void {
  if (card.querySelector(":scope > .turn-body") !== null) {
    return;
  }
  const body = existingOrNewBody(card);
  if (body === null) {
    return;
  }
  startFirstSlice(body, t, bodyRange(t, range));
  syncTurnBodyless(card);
}

/**
 * Drop a card's body DOM and every per-turn resource behind it, owed slices included, since `drainColdBuilds`
 * runs next and would rebuild it.
 */
function unmountTurnBody(card: HTMLElement): void {
  const body = card.querySelector<HTMLElement>(":scope > .turn-body");
  if (body === null) {
    return;
  }
  const owed = card.getAttribute(KEY_ATTR);
  if (owed !== null) {
    coldBuilds.delete(owed);
  }
  const turnID = card.getAttribute(KEY_ATTR);
  if (turnID !== null) {
    disposeTurnBody(turnID);
  }
  releaseMarkdownIn(body);
  // The tail spacer is the body's sibling, so it leaves with it.
  for (const space of card.querySelectorAll<HTMLElement>(":scope > .turn-space")) {
    space.remove();
  }
  body.remove();
  syncTurnBodyless(card);
}

// One entry point for every interaction needing a stub's body now, built folded; opening stays the caller's. A
// cold build yields between batches and re-reads the store and DOM per batch, so a reconcile mid-build ends it.

/** Entries per synchronous slice. A slice can overshoot by one prose run, bounded by `bodyRange`'s snap. */
const BUILD_BATCH_ENTRIES = 32;

/**
 * Entries one pass may mount synchronously, refilled per pass: a work cap. A body born once it is spent is empty
 * for `drainColdBuilds`.
 */
const PAINT_SYNC_ENTRIES = RESIDENT_ENTRIES;
let paintSyncEntries = PAINT_SYNC_ENTRIES;

/** In-flight builds by turn id with their range, so a covered request joins instead of double-appending. */
const turnBodyBuilds = new Map<
  string,
  { readonly range: EntryRange; readonly done: Promise<void> }
>();

/**
 * Turns whose cold build owes the rest after its first slice, drained at the pass's end, so the frame that creates
 * the cards finishes no body but a covered reader's.
 */
const coldBuilds = new Set<string>();

/** Whether the painted chat owes a body. The set spans chats: the one left keeps its entries until its drain's next
 *  build finds no card, and they never hold this chat's cover. */
function paintedOwesBuild(): boolean {
  for (const id of coldBuilds) {
    if (turnByID.has(id)) {
      return true;
    }
  }
  return false;
}

/** Whether `turnID`'s body is mid-build; the full pass keeps its hands off a partial body. */
function hasPendingBuild(turnID: string): boolean {
  return coldBuilds.has(turnID) || turnBodyBuilds.has(turnID);
}

/**
 * Build one batch of the body now and leave the rest to `drainColdBuilds`. Under a landing's cover the full pass
 * gives the reader's turn what is left of the allowance instead: its rows fill the view the cover waits on, and
 * the frame shows only the cover. Every other build keeps the batch, its frame being the reader's.
 */
function startFirstSlice(body: HTMLElement, t: Turn, range: EntryRange): void {
  const readerBody =
    inFullPass && coverHeld(getPaintedId()) && lastTurns[readerIndex()]?.id === t.id;
  const cap = readerBody ? paintSyncEntries : BUILD_BATCH_ENTRIES;
  const take = Math.min(cap, Math.max(0, paintSyncEntries));
  const slice = firstSliceOf(t, range, take);
  heldMutation(() => {
    buildAssistantBody(body, t, getPaintedId(), turnIsLive(t), slice);
    syncSpacers(body, t, slice);
  });
  paintSyncEntries -= slice.to - slice.from;
  if (slice.from > range.from || slice.to < range.to) {
    coldBuilds.add(t.id);
  }
}

/**
 * The `take` entries of `range` nearest where the reader lands: the tail of a turn above the reader's, and of the
 * newest at the live edge; else the head, since an anchored reader reads down from a stub's face. The drain grows
 * the rest outward, so the paint never leaves the rows in view to it.
 */
function firstSliceOf(t: Turn, range: EntryRange, take: number): EntryRange {
  const reader = readerIndex();
  const i = lastTurns.findIndex((x) => x.id === t.id);
  const tailFirst = i >= 0 && (i < reader || (i === reader && readerAnchor === undefined));
  const from = tailFirst ? Math.max(range.from, range.to - take) : range.from;
  return bodyRange(t, { from, to: Math.min(range.to, from + take) });
}

/**
 * The next batch toward `want`, or `done`, derived from the mounted window: a full pass may finish the range while
 * this yields. The tail grows first, then the head, outward from where the first slice started.
 */
function nextBuildSlice(t: Turn, want: EntryRange): EntryRange | "done" {
  const have = mountedWindow(t.id);
  if (have === undefined || have.to < want.to) {
    const from = have?.to ?? want.from;
    return { from, to: Math.min(want.to, from + BUILD_BATCH_ENTRIES) };
  }
  if (have.from > want.from) {
    return bodyRange(t, {
      from: Math.max(want.from, have.from - BUILD_BATCH_ENTRIES),
      to: have.from,
    });
  }
  return "done";
}

/** `card`'s body, created empty after the header when absent; null only for a headerless card. */
function existingOrNewBody(card: HTMLElement): HTMLElement | null {
  const existing = card.querySelector<HTMLElement>(":scope > .turn-body");
  if (existing !== null) {
    return existing;
  }
  const header = card.querySelector<HTMLElement>(":scope > .turn-header");
  if (header === null) {
    return null;
  }
  const body = el("div", { className: "turn-body", id: turnBodyID(card) });
  header.after(body);
  return body;
}

let draining = false;

/**
 * Finish the bodies passes could only start, one turn at a time, nearest the reader first: built side by side they
 * would all finish late, the one in view among them. Each slice re-reads the store and DOM.
 */
function drainColdBuilds(): void {
  if (draining || coldBuilds.size === 0) {
    return;
  }
  draining = true;
  void drainNearestFirst().catch((e: unknown) => {
    console.warn("[messages] cold body drain failed", e);
  });
}

async function drainNearestFirst(): Promise<void> {
  try {
    for (;;) {
      await yieldToBrowser();
      // Picked after the yield: a pass may have dropped or added an owed body meanwhile.
      const id = nearestColdBuild();
      if (id === undefined) {
        return;
      }
      // The entry stays until the build settles, keeping `hasPendingBuild` true across its yields. The chat is read
      // per build, since another chat's build has no card to find.
      try {
        await buildOrJoin(getPaintedId(), id, wantedWindow.get(id) ?? EMPTY_RANGE);
      } catch (e: unknown) {
        console.warn("[messages] cold body build failed", e);
      }
      coldBuilds.delete(id);
      // `buildOrJoin`'s own pass refused while this entry stood.
      windowPass("settle");
      liftOwedCover();
    }
  } finally {
    draining = false;
    // An unmount can take the last owed body with no build settling.
    liftOwedCover();
  }
}

/** The reader's anchor at the last plan; undefined at the live edge. */
let readerAnchor: ResidencyAnchor | undefined;

/** The reader's turn in `lastTurns`: the anchor's, the newest at the live edge. */
function readerIndex(): number {
  const id = readerAnchor?.turnID;
  const anchor = id === undefined ? -1 : lastTurns.findIndex((t) => t.id === id);
  return anchor < 0 ? lastTurns.length - 1 : anchor;
}

/** The owed body nearest the reader's turn, ties going to the turn below; a body the last projection lacks (another
 *  chat's) comes last. */
function nearestColdBuild(): string | undefined {
  const at = readerIndex();
  let best: string | undefined;
  let bestRank = Infinity;
  for (const [i, t] of lastTurns.entries()) {
    const rank = 2 * Math.abs(i - at) - (i >= at ? 1 : 0);
    if (coldBuilds.has(t.id) && rank < bestRank) {
      best = t.id;
      bestRank = rank;
    }
  }
  return best ?? coldBuilds.values().next().value;
}

/** A `scheduler.yield` continuation runs ahead of every plain task, the next frame's among them, so a chat being
 *  left (the active chat moved off the painted one) yields as a plain task and its switch goes first. */
function yieldToBrowser(): Promise<void> {
  const sched = (globalThis as { scheduler?: { yield?: () => Promise<void> } }).scheduler;
  if (sched?.yield !== undefined && getActiveId() === getPaintedId()) {
    return sched.yield.call(sched);
  }
  return new Promise((resolve) => {
    setTimeout(resolve, 0);
  });
}

/**
 * Build the ordinals around `at` (default: the head) in yielded batches; resolves when they mount or the build
 * stops applying. Records the navigation pin.
 */
export function mountTurnBody(chatID: string, turnID: string, at?: number): Promise<void> {
  // Ordinal 0 is the head, so the pin always carries a number.
  demandPin = { chatID, turnID, at: at ?? 0, until: Date.now() + PIN_GOAL_MS };
  return startDemandBuild(chatID, turnID);
}

function startDemandBuild(chatID: string, turnID: string): Promise<void> {
  if (!turnCards(paintRoot()).some((c) => c.getAttribute(KEY_ATTR) === turnID)) {
    // A turn outside the band has no card to build into; the pin puts it in the band.
    windowPass("demand");
  }
  const t = turnByID.get(turnID);
  // Bounded: the builder re-projects per batch, so a whole-turn grant could mount a huge turn.
  const want = (t === undefined ? undefined : demandRange(chatID, t)) ?? {
    from: 0,
    to: 2 * OVERSCAN_ENTRIES,
  };
  // Written early: the builder slices against `wantedWindow`, so a build started here would miss the requested row.
  wantedWindow.set(turnID, want);
  return buildOrJoin(chatID, turnID, want);
}

/** `mountTurnBody` without the pin, joining on coverage, and chaining rather than cancelling another caller's build. */
function buildOrJoin(chatID: string, turnID: string, want: EntryRange): Promise<void> {
  const inflight = turnBodyBuilds.get(turnID);
  if (inflight !== undefined) {
    return covers(inflight.range, want)
      ? inflight.done
      : inflight.done.then(() => buildOrJoin(chatID, turnID, want));
  }
  const done = buildTurnBodyBatches(chatID, turnID).finally(() => {
    turnBodyBuilds.delete(turnID);
    // The only pass a head-ward grant gets: the build inserts nothing above its window and a rail jump scrolls first.
    windowPass("settle");
  });
  turnBodyBuilds.set(turnID, { range: want, done });
  return done;
}

async function buildTurnBodyBatches(chatID: string, turnID: string): Promise<void> {
  for (;;) {
    const session = getPainted();
    if (session?.id !== chatID) {
      return;
    }
    const root = paintRoot();
    let card: HTMLElement | null = null;
    for (const child of root.children) {
      if (child.getAttribute(KEY_ATTR) === turnID) {
        card = child as HTMLElement;
        break;
      }
    }
    if (card === null) {
      return;
    }
    // Re-projected per batch: a page load can reshape the window while this yields.
    const t = projectTurn(session, turnID);
    if (t === undefined) {
      return;
    }
    // The range was revoked while this yielded, so the rest is being dropped.
    const want = wantedWindow.get(turnID);
    if (want === undefined) {
      return;
    }
    const body = existingOrNewBody(card);
    if (body === null) {
      return;
    }
    // Recomputed per slice: the window can move while this yields.
    const range = bodyRange(t, want);
    const slice = nextBuildSlice(t, range);
    if (slice === "done") {
      heldMutation(() => {
        syncSpacers(body, t, range);
      });
      syncTurnBodyless(card);
      return;
    }
    const before = mountedWindow(turnID);
    heldMutation(() => {
      if (before !== undefined && slice.to <= before.from) {
        mountHeadRange(t, slice, turnIsLive(t));
      } else {
        updateAssistantBody(body, t, chatID, turnIsLive(t), {
          from: before?.from ?? slice.from,
          to: slice.to,
        });
      }
      syncSpacers(body, t, slice);
    });
    // Per batch, not per body: the rows in view are often a few batches of a body much longer than the view.
    liftOwedCover();
    if (nextBuildSlice(t, range) === "done") {
      syncTurnBodyless(card);
      return;
    }
    // A slice that moved no edge mounted nothing; spinning would hold `hasPendingBuild` true.
    const after = mountedWindow(turnID);
    if (after?.from === before?.from && after?.to === before?.to) {
      return;
    }
    await yieldToBrowser();
  }
}

/**
 * `.is-bodyless` mirrors "the card ends with an empty body" for the header's CSS. Called after every build and
 * update pass, when the body's children and the footer have settled.
 */
function syncTurnBodyless(card: HTMLElement): void {
  const body = card.querySelector<HTMLElement>(":scope > .turn-body");
  card.classList.toggle(
    "is-bodyless",
    body?.firstChild === null && body.nextElementSibling === null,
  );
}

function headerData(t: Turn): TurnHeaderData {
  const request = t.trigger?.text;
  return {
    n: t.n,
    outcome: t.outcome,
    ts: t.ts,
    // An empty prompt is not a request; updateTurnHeader heads a request-less turn.
    request: request !== undefined && request.trim() !== "" ? request : undefined,
    label: t.trigger?.label,
    caller: t.trigger?.caller,
    // From the trigger entry: attachments never appear in the prompt text.
    attachments: t.trigger?.attachments ?? [],
    wake: t.wake === undefined ? undefined : wakeLine(t.wake),
    onOpenRun: (run) => {
      openNoteRun(getPaintedId(), run.id, run.named ? run.name : undefined);
    },
  };
}

/**
 * Mount Rewind into the footer, once. KAS discards the given message and everything after, so the target is the
 * next turn's trigger (`t.rewindTo`): none on the last turn or when the next has no user message.
 */
function mountRewind(card: HTMLElement, t: Turn): void {
  const footer = card.querySelector<HTMLElement>(":scope > .turn-footer");
  const target = t.rewindTo;
  if (footer === null) {
    return;
  }
  let btn = footer.querySelector<HTMLButtonElement>(
    ":scope > .turn-actions-buttons > .turn-rewind",
  );
  if (target === undefined) {
    const slot = btn?.parentElement;
    btn?.remove();
    if (slot?.childElementCount === 0) {
      releaseFooterFitsIn(slot);
      slot.remove();
    }
    return;
  }
  if (btn === null) {
    btn = el(
      "button",
      {
        className: "turn-rewind",
        type: "button",
        "aria-label": "Rewind",
      },
      svgTemplate(ICON_REWIND)(),
    ) as HTMLButtonElement;
    footerActionsSlot(footer).appendChild(btn);
  }
  // Rebound per paint: the target moves as turns are added or removed.
  const anchor = btn;
  btn.onclick = (): void => {
    void handleRewindClick(target, anchor).catch((e: unknown) => {
      console.warn("[messages] rewind failed", e);
    });
  };
  rewindTargets.set(btn, target.id);
  paintRewind(btn, passSession?.id ?? "", passBusy);
}

/** Each chat's rewind in flight, chat id to its target prompt id, from the confirm until the revert answers. */
const rewindInFlight = new Map<string, string>();
/** A mounted Rewind button's target prompt id; `mountRewind` rewrites it every paint. */
const rewindTargets = new WeakMap<HTMLButtonElement, string>();

const REWINDING = "Rewinding\u2026";

/** Paint one Rewind button from its chat's state: the spinner on the one whose rewind is in flight, every other one
 *  disabled meanwhile, and mid-turn disabled because KAS refuses a revert on a session with a live abortController. */
function paintRewind(btn: HTMLButtonElement, chatID: string, agentBusy: boolean): void {
  const pending = rewindInFlight.get(chatID);
  const mine = pending !== undefined && pending === rewindTargets.get(btn);
  if (mine !== (btn.getAttribute("aria-busy") === "true")) {
    btn.replaceChildren(mine ? spinnerEl() : svgTemplate(ICON_REWIND)());
  }
  if (mine) {
    btn.setAttribute("aria-busy", "true");
  } else {
    btn.removeAttribute("aria-busy");
  }
  btn.disabled = pending !== undefined || agentBusy;
  btn.setAttribute("aria-label", mine ? REWINDING : "Rewind");
  // `data-tooltip`, not `title`: only it reaches a disabled button.
  btn.setAttribute(
    "data-tooltip",
    mine
      ? REWINDING
      : pending !== undefined
        ? "Another rewind is running"
        : agentBusy
          ? "Cannot rewind while the agent is running. Cancel the turn first"
          : "Rewind",
  );
}

/** Repaint every Rewind button in `chatID`'s resident view, outside a card pass (a skipped card keeps its DOM).
 *  Returns the button targeting `targetID`, if one is mounted. */
function paintRewinds(chatID: string, targetID?: string): HTMLButtonElement | undefined {
  const view = transcriptViewFor(chatID);
  if (view === null) {
    return undefined;
  }
  const agentBusy = isBusy(chatID);
  let found: HTMLButtonElement | undefined;
  for (const btn of view.querySelectorAll<HTMLButtonElement>(
    ".turn > .turn-footer > .turn-actions-buttons > .turn-rewind",
  )) {
    paintRewind(btn, chatID, agentBusy);
    if (targetID !== undefined && rewindTargets.get(btn) === targetID) {
      found = btn;
    }
  }
  return found;
}

/** Mount or refresh the outcome ledger as the card's last child, turn-scoped: it sums every assistant message. */
function mountTurnFooter(card: HTMLElement, t: Turn): void {
  const led = turnLedger(t);
  const data: TurnSummaryData = {
    credits: led.credits,
    elapsedMs: led.elapsedMs,
    changedFiles: led.changedFiles,
    models: led.models,
    outcome: t.outcome,
    toolMs: led.toolMs,
    kindCounts: led.kindCounts,
    delegateCount: led.delegateCount,
    delegateMs: led.delegateMs,
    startedAt: led.startedAt,
    endedAt: led.endedAt,
    stopReasonRaw: led.stopReasonRaw,
    truncated: led.truncated,
    asks: led.asks,
    requestIds: led.requestIds,
    requestIdsLeftOut: led.requestIdsLeftOut,
    firstOutput: led.firstOutput,
    recoveries: led.recoveries,
    steering: led.steering,
    engineErrorClass: led.engineErrorClass,
    engineErrorSource: led.engineErrorSource,
    contextBreakdown: led.contextBreakdown,
  };
  const existing = card.querySelector<HTMLDivElement>(":scope > .turn-footer");
  const settled = t.outcome !== "running";
  const keep = earnsTurnFooter(data, {
    rewindable: t.rewindTo !== undefined,
    branchable: settled && t.branchFrom !== undefined,
    settledProse: settled && turnMarkdown(t).trim() !== "",
  });
  if (!keep) {
    if (existing !== null) {
      releaseFooterFitsIn(existing);
      existing.remove();
    }
    return;
  }
  let footer = existing;
  if (footer === null) {
    footer = buildTurnFooter(data);
    card.appendChild(footer);
  } else {
    updateTurnFooter(footer, data);
  }
  mountTurnFooterActions(footer, card, t);
}

// --- Assistant ---

/**
 * Finalize a streamed turn: flush every markdown stream and settle every reasoning trace, folding nothing. Only a
 * successor folds a trace.
 */
function finalizeTurn(turnID: string): void {
  finalizeAssistantBody(turnID);
}

/**
 * Finalize every mounted body no longer written into: a turn with no `turn_close` keeps its caret. The population
 * is `liveRenderIDs`; the turn's own `turn_close` decides. Idempotent.
 */
function finalizeStreamingIfNeeded(turns: readonly Turn[]): void {
  const live = liveRenderIDs();
  if (live.length === 0) {
    return;
  }
  // This session's turns only: finalizing a parked chat's open tail would write into a frozen view.
  const own = new Map<string, Turn>();
  for (const t of turns) {
    own.set(t.id, t);
  }
  for (const id of live) {
    const t = own.get(id);
    if (t === undefined || turnIsLive(t)) {
      continue;
    }
    finalizeTurn(id);
    disposeTurnEffects(id);
  }
}

// --- Helpers ---

/** No avatar, since the card establishes identity; the row stays because the dispatcher mounts into
 *  it. */
function makeRow(): HTMLDivElement {
  return el("div", { className: "msg-row" }) as HTMLDivElement;
}
