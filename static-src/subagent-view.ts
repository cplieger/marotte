// One SUBAGENT execution on its own page (/chat/{id}/subagent/{taskId}), the shared exec view
// (`subagent-exec-source.ts` folds into its model). A run dock with no verbs; a sub-agent kiro-cli runs
// as its own session also gets a composer that redirects it while it works. The close RELEASES: the
// demand effect drops the page once no open subagent tab names its delegate. A delegate inside the
// chat's session is projected from the chat (`sliceSubagent`), its body a window from the lane's head
// that grows a slice at a time as the reader nears its end; a session-backed delegate's turns are its
// own log's (`subagent-log.ts`), each mounted whole.

import { join, split } from "@cplieger/keyenc";
import { batch, el, effect, signal, touch } from "@cplieger/reactive";
import { hasTab, openSubagentRefs, openSubagentTab } from "./tabs.js";
import { buildExecPage, type ExecPageView } from "./exec-view/page.js";
import { inFlight } from "./exec-view/status.js";
import type { ExecNode } from "./exec-view/model.js";
import {
  buildDetachedBody,
  disposeDetachedBody,
  finalizeDetachedBody,
  rebuildDetached,
  updateDetachedBody,
} from "./messages-blocks.js";
import { refreshChatView } from "./chat.js";
import { chatTurnLive, get, isThinking, messagesVersionOf } from "./store.js";
import {
  childTurns,
  childWorking,
  forgetChildLog,
  readChildWorking,
  sessionBacked,
} from "./subagent-log.js";
import { apiAction } from "./actions/index.js";
import { serverSentence } from "./actions/server-sentence.js";
import { onSSE } from "./bus.js";
import { seg } from "./path-segment.js";
import { showToast } from "./toast.js";
import { holdUnsaved, recheckUnsaved } from "./unsaved.js";
import { iconEl } from "./icon-el.js";
import type { SubagentPromptRequest } from "./wire/types.gen.js";
import { laneSig } from "./store-signals.js";
import { onHookVisibility } from "./hook-fold.js";
import { ICON_SEND, ICON_TAB_AGENT } from "./icons.js";
import { blockShape, shapeExtends, sliceSubagent, type SubagentSlice } from "./subagent-slice.js";
import { subagentToExec } from "./subagent-exec-source.js";
import { parseSubagentRef, subagentRef } from "./tab-materialize.js";
import type { TurnState } from "./types.js";
import { SharedScroll } from "./view-scroll.js";
import { maybeEl, queryEl } from "./dom.js";
import {
  entryAt,
  entryRenders,
  sliceTurn,
  STEP_BUDGET,
  turnFolds,
  turnSpan,
} from "./block-window.js";
import type { Turn } from "./turns.js";
import { onViewHidden } from "./view-swap.js";
import { buildRequestHeader } from "./fundamentals/turn-header.js";

/** A detached render is addressed `(turn, lane)`, `messages-blocks.ts`'s render key; the
 *  transcript holds the same turn under the EMPTY lane, so the two cannot clobber each other. */

/** One PAGE INSTANCE's identity: the delegate. Prefixed so it cannot collide with a `renderID`. */
function pageID(chatID: string, subtaskID: string): string {
  return join("page:sub", chatID, subtaskID);
}

/** The delegate on screen, a SIGNAL so the view effect re-runs on a tab switch; ONE
 *  `#subagent-view` serves every subagent tab. Also the page's LIFETIME input: the demand effect
 *  empties it and the paint effect's empty-subject guard drops the page. */
const shown = signal<{ chatID: string; subtaskID: string }>({ chatID: "", subtaskID: "" });

/** Whether `#subagent-view` is the visible view: `showSubagent` sets it and the view swap clears
 *  it, so a hidden subagent tab projects nothing for its chat's entries. */
const pageShown = signal(false);
onViewHidden("subagent-view", () => {
  pageShown.value = false;
});

/** The mounted delegate's render lifecycle: the repaint gate is a UNION over registered renders,
 *  so it must be disposed (as `run-chat-steps.ts`'s `StepRender`). */
interface BodyRender {
  host: HTMLElement;
  /** The turn the lane was mounted from, which is half its render key. Held because the
   *  DISPOSE has to name it after the projection has moved on. */
  turnID: string;
  /** The mounted entry shape: the incremental update is correct only while the mounted prefix is
   *  unchanged (tail growth keeps it; a rewind or refetch does not). */
  shape: readonly string[];
  /** Guarded because every later repaint of a finished delegate lands here too. */
  sealed: boolean;
  /** The window's end: the body mounts the turn's ordinals before it, from the lane's head. */
  to: number;
  /** The turn's span at the last render, which says whether the window held its tail. */
  span: number;
}

/** ONE PAGE, ONE LIFETIME: dropping the record IS the disposal, so a half-disposed page cannot be
 *  spelled. `key` is `pageID`; `chatID` and `subtaskID` are immutable per page; `slice` is the
 *  latest paint's input; `bodies` are released together; `shownNodePath` is a subtask id for the
 *  delegate and anything else for a node with no transcript. */
interface MountedPage {
  readonly key: string;
  readonly chatID: string;
  readonly subtaskID: string;
  readonly view: ExecPageView;
  slice: SubagentSlice;
  readonly bodies: Map<string, BodyRender>;
  /** A session-backed delegate's turns as mounted, by turn id. */
  readonly childBodies: Map<string, ChildRender>;
  shownNodePath: string;
}

/** One turn of a session-backed delegate's own log, mounted whole under the delegate's body. */
interface ChildRender {
  host: HTMLElement;
  shape: readonly string[];
  sealed: boolean;
}
let mounted: MountedPage | undefined;

/** `.page-content` is shared by every subagent tab, so each TAB keeps its own offset, keyed by
 *  the tab's ref. */
const pageScroll = new SharedScroll(
  () => queryEl<HTMLElement>("[id='subagent-view'] > .page-content"),
  () => (mounted === undefined ? "" : shownRef()),
);

function shownRef(): string {
  const { chatID, subtaskID } = shown.peek();
  return subagentRef(chatID, subtaskID);
}

/** Whether the mounted end was within a viewport of the scrollport at the last check; a window holding the lane's
 *  tail follows what a live delegate appends only while it is. */
let tailNear = true;
let tailCheck = 0;
let doorWired: HTMLElement | null = null;

function pageScroller(): HTMLElement | null {
  return queryEl<HTMLElement>("[id='subagent-view'] > .page-content");
}

/** Where the slice from `from` ends: the step pane's budget spent tailward, snapped to a whole prose run. */
function sliceEnd(turn: Turn, lane: string, from: number): number {
  const span = turnSpan(turn);
  const folds = turnFolds(turn, lane);
  let entries = 0;
  let calls = 0;
  let to = from;
  for (; to < span; to++) {
    const e = entryAt(turn, to);
    if (e === undefined || !entryRenders(e, lane, folds)) {
      continue;
    }
    const call = e.kind === "tool_call" ? 1 : 0;
    if (entries + 1 > STEP_BUDGET.entries || calls + call > STEP_BUDGET.toolCalls) {
      break;
    }
    entries++;
    calls += call;
  }
  return Math.max(sliceTurn(turn, { from, to }, lane, folds).to, Math.min(span, from + 1));
}

/** Wire the door once per scroller element: a scroll asks whether the reader nears the mounted end. */
function wireDoor(): void {
  const box = pageScroller();
  if (box === null || box === doorWired) {
    return;
  }
  doorWired = box;
  box.addEventListener("scroll", scheduleTailCheck, { passive: true });
}

function scheduleTailCheck(): void {
  if (tailCheck !== 0) {
    return;
  }
  tailCheck = requestAnimationFrame(() => {
    tailCheck = 0;
    checkTail();
  });
}

/** Seat the next slice while the mounted end is within a viewport of the scrollport, one per frame. */
function checkTail(): void {
  const m = mounted;
  const box = pageScroller();
  const rec = m?.bodies.get(m.subtaskID);
  const turn = m?.slice.turn;
  if (m === undefined || box === null || rec === undefined || turn === undefined) {
    return;
  }
  if (!pageShown.peek() || box.getClientRects().length === 0) {
    return;
  }
  tailNear = nearEnd(rec, box);
  if (tailNear && rec.to < turnSpan(turn)) {
    rec.to = sliceEnd(turn, m.subtaskID, rec.to);
    renderBody(rec, m.chatID, m.subtaskID, m.slice);
    scheduleTailCheck();
  }
}

function nearEnd(rec: BodyRender, box: HTMLElement): boolean {
  return (
    rec.host.getBoundingClientRect().bottom <= box.getBoundingClientRect().bottom + box.clientHeight
  );
}

/** Restore the shown delegate's offset, first seating the slices it reaches past. */
function restoreScroll(m: MountedPage): void {
  const ref = subagentRef(m.chatID, m.subtaskID);
  const box = pageScroller();
  const rec = m.bodies.get(m.subtaskID);
  const turn = m.slice.turn;
  const offset = pageScroll.saved(ref) ?? 0;
  if (box !== null && rec !== undefined && turn !== undefined) {
    while (rec.to < turnSpan(turn) && box.scrollHeight < offset + 2 * box.clientHeight) {
      rec.to = sliceEnd(turn, m.subtaskID, rec.to);
      renderBody(rec, m.chatID, m.subtaskID, m.slice);
    }
  }
  pageScroll.restore(ref);
  scheduleTailCheck();
}

/** A re-entrancy flag for one synchronous `view.render()`: only a click (outside a render) must
 *  sync the bodies itself. */
let inPaint = false;

/** Point the shared subagent view at one delegate (a tab's `onShow`). Writing the subject is the
 *  whole call; the paint effect releases another delegate's page. */
export function showSubagent(chatID: string, subtaskID: string): void {
  batch(() => {
    shown.value = { chatID, subtaskID };
    pageShown.value = true;
  });
  installEffects();
  // A re-show of the page already mounted mounts nothing, so the paint restores nothing.
  if (mounted !== undefined) {
    restoreScroll(mounted);
  }
}

/** A subagent tab's `refresh`. The page is a projection of the launching chat's
 *  blocks, so its window is the only thing that can make it current. */
export function refreshSubagent(chatID: string, signal: AbortSignal): void {
  refreshChatView(chatID, signal).catch((e: unknown) => {
    console.warn("subagent: the launching chat did not load", chatID, e);
  });
}

/** Whether an open subagent tab still names `m`'s delegate, chat included (two chats can share a
 *  subtask id); a malformed ref names nothing. */
function demandHolds(m: MountedPage, refs: readonly string[]): boolean {
  for (const ref of refs) {
    const { chatID, subtaskID } = parseSubagentRef(ref);
    if (chatID === m.chatID && subtaskID === m.subtaskID) {
      return true;
    }
  }
  return false;
}

/** The view's two subscriptions, installed once. INSTALL ORDER IS LOAD-BEARING: demand first, so
 *  its install-time pass finds nothing mounted rather than dropping the page paint just mounted. */
let effectsInstalled = false;
function installEffects(): void {
  if (effectsInstalled) {
    return;
  }
  effectsInstalled = true;

  // The switch moves which hook entries draw a card (`hookRenders`), which only a rebuild re-decides.
  onHookVisibility(() => {
    const m = mounted;
    if (m === undefined) {
      return;
    }
    for (const [id, rec] of m.bodies) {
      rec.shape = [];
      renderBody(rec, m.chatID, id, m.slice);
    }
  });

  // DEMAND is a SECOND effect whose ONLY tracked read is `openSubagentRefs()`; in the paint effect
  // it would repaint on every tab mutation (as `run-dots.ts` separates seed and paint).
  effect(() => {
    const refs = openSubagentRefs();
    // UNTRACKED: every way to reach "mounted and unwanted" is a tab-set change, and a mount always
    // follows an activation of the delegate's tab.
    const m = mounted;
    if (m === undefined || demandHolds(m, refs)) {
      // Nothing mounted. Accepted residual: a non-resident delegate leaves `shown` set with nothing
      // mounted; bounded and self-healing.
      return;
    }
    // Write the INPUT, never `mounted` (the paint effect is its single writer). Clearing `shown` stops
    // the chat's next delta re-mounting a page for a closed tab.
    pageScroll.forget(subagentRef(m.chatID, m.subtaskID));
    shown.value = { chatID: "", subtaskID: "" };
  });

  effect(() => {
    const { chatID, subtaskID } = shown.value;
    if (chatID === "" || subtaskID === "") {
      // TOTAL over its input: an empty subject means no page. This branch is what
      // makes the demand effect's `shown` write the drop.
      unmount();
      return;
    }
    if (!pageShown.value) {
      mounted?.view.pause();
      return;
    }
    // Per-chat structural growth gives live background updates. Below the guard, or the empty subject
    // would mint a `messagesVersionSigs` entry under `""`.
    touch(messagesVersionOf(chatID));
    const session = get(chatID);
    const slice =
      session === undefined
        ? undefined
        : sliceSubagent(session, subtaskID, isThinking(chatID), chatID);
    // The LANE signal too: a delta bumps the lane, not the chat's version.
    const turnID = slice?.turn?.id;
    if (turnID !== undefined) {
      touch(laneSig(turnID, subtaskID));
    }
    paint(chatID, subtaskID, slice);
  });
}

function paint(chatID: string, subtaskID: string, slice: SubagentSlice | undefined): void {
  const host = maybeEl("subagent-body");
  const dockHost = maybeEl("subagent-exec-dock");
  if (host === null || dockHost === null) {
    return;
  }

  // Nothing resident for this delegate: no blocks AND no invocation. One honest
  // sentence per situation, because a blank page reads as a broken one in both.
  if (slice === undefined || (!holdsOutput(slice) && slice.invocation === undefined)) {
    unmount();
    host.replaceChildren(el("div", { className: "list-empty" }, notResidentNote(chatID)));
    return;
  }

  const key = pageID(chatID, subtaskID);
  // `#subagent-body` is shared, so a page cached against a detached container renders into nothing;
  // re-resolved per pass (as `run-view.ts` does).
  const kept =
    mounted?.key === key && mounted.view.root.parentElement === host ? mounted : undefined;
  const m = kept ?? mountPage(host, dockHost, key, chatID, subtaskID, slice);
  // AFTER `mountPage`, which drops the previous page and with it its own slice.
  m.slice = slice;
  const run = subagentToExec(subtaskID, slice, chatID, chatTurnLive(chatID));
  inPaint = true;
  try {
    m.view.render(run);
  } finally {
    inPaint = false;
  }
  const backed = sessionBacked(subtaskID, slice.invocation?.job);
  const turns = backed ? (childTurns(chatID, subtaskID) ?? []) : [];
  // The child's own log answers once read: a redirect's turn runs past its job's end.
  const working = childWorking(chatID, subtaskID) ?? inFlight(run.state);
  if (backed && working) {
    paintComposer({ chatID, session: subtaskID });
  } else {
    dropDraft({ chatID, session: subtaskID });
  }
  syncShown(m, backed, turns);
  wireDoor();
  if (kept === undefined) {
    restoreScroll(m);
  }
}

/** Bring the mounted transcript current, mounting it once its node is shown. Lazy: a hidden body
 *  still costs construction. Once mounted it stays; the scroll offset is shared (the page scrolls). */
function syncBodies(m: MountedPage): void {
  const wanted = m.shownNodePath;
  const slice = m.slice;
  // An EMPTY slice is left unmounted deliberately: `exec-view/detail.ts` shows the
  // empty note only while its host has no children, and that note is the honest answer
  // for a delegate that has produced nothing yet.
  const turn = slice.turn;
  if (wanted === m.subtaskID && turn !== undefined && holdsOutput(slice) && !m.bodies.has(wanted)) {
    m.bodies.set(wanted, {
      // Through the transcript's OWN dispatcher with this lane as render root: prose runs, fold rules
      // and grandchild cards come free.
      host: m.view.bodyFor(wanted),
      turnID: turn.id,
      shape: [],
      sealed: false,
      to: sliceEnd(turn, wanted, 0),
      span: 0,
    });
  }
  for (const [id, rec] of m.bodies) {
    renderBody(rec, m.chatID, id, slice);
  }
}

/** The shown delegate's body: its own log's turns for a session-backed one, else its lane of the chat. */
function syncShown(m: MountedPage, backed: boolean, turns: readonly Turn[]): void {
  if (backed) {
    syncChild(m, turns);
  } else {
    syncBodies(m);
  }
}

/** Mount and bring current each turn of a session-backed delegate's own log, once its node is shown. */
function syncChild(m: MountedPage, turns: readonly Turn[]): void {
  if (m.shownNodePath !== m.subtaskID || turns.length === 0) {
    return;
  }
  const box = m.view.bodyFor(m.subtaskID);
  for (const turn of turns) {
    const shape = blockShape(turn.body);
    const live = turn.outcome === "running";
    let rec = m.childBodies.get(turn.id);
    if (rec === undefined) {
      const host = el("div", { className: "subagent-child-turn" });
      const words = turn.trigger?.text.trim() ?? "";
      if (words !== "") {
        box.append(buildRequestHeader(words));
      }
      box.append(host);
      rec = { host, shape, sealed: false };
      m.childBodies.set(turn.id, rec);
      buildDetachedBody(host, turn, m.chatID, "", live);
    } else if (shapeExtends(rec.shape, shape) && rec.shape.length > 0) {
      updateDetachedBody(rec.host, turn, m.chatID, "", live);
    } else {
      const host = rec.host;
      rebuildDetached(() => {
        disposeDetachedBody(turn.id, "");
        host.replaceChildren();
        buildDetachedBody(host, turn, m.chatID, "", live);
      });
      rec.sealed = false;
    }
    rec.shape = shape;
    if (!live && !rec.sealed) {
      rec.sealed = true;
      finalizeDetachedBody(turn.id, "");
    }
  }
}

/** Paint the delegate's transcript into its host, deciding whether the mounted prefix can be
 *  appended to or has to be rebuilt. */
function renderBody(
  rec: BodyRender,
  chatID: string,
  subtaskID: string,
  slice: SubagentSlice,
): void {
  const turn = slice.turn;
  if (turn === undefined) {
    return;
  }
  const shape = blockShape(slice.entries);
  const span = turnSpan(turn);
  if (rec.turnID !== turn.id) {
    rec.to = sliceEnd(turn, subtaskID, 0);
  } else if (rec.span > 0 && rec.to >= rec.span && tailNear) {
    rec.to = span;
  }
  rec.span = span;
  const range = { from: 0, to: Math.min(rec.to, span) };
  // A turn the window no longer holds under the same id is a REBUILD whatever the
  // shape says: the render is keyed `(turn, lane)`, so the mounted one belongs to a
  // turn this pass is not rendering.
  const sameTurn = rec.turnID === turn.id;
  if (sameTurn && shapeExtends(rec.shape, shape) && rec.shape.length > 0) {
    updateDetachedBody(rec.host, turn, chatID, subtaskID, slice.live, range);
  } else {
    rebuildDetached(() => {
      disposeDetachedBody(rec.turnID, subtaskID);
      rec.host.replaceChildren();
      rec.turnID = turn.id;
      rec.sealed = false;
      buildDetachedBody(rec.host, turn, chatID, subtaskID, slice.live, range);
    });
  }
  rec.shape = shape;

  // Settled: flush the markdown streams and collapse the reasoning traces, so a finished delegate
  // does not sit under a caret. Read off the SLICE: a delegate can finish while its chat carries on.
  if (!slice.live && !rec.sealed) {
    rec.sealed = true;
    finalizeDetachedBody(turn.id, subtaskID);
  }
}

/** Build the page into `#subagent-body`, replacing whatever was there. */
function mountPage(
  host: HTMLElement,
  dockHost: HTMLElement,
  key: string,
  chatID: string,
  subtaskID: string,
  slice: SubagentSlice,
): MountedPage {
  unmount();
  tailNear = true;
  const built = buildExecPage({
    emptyNote: emptyNote,
    dock: dockHost,
    // No `controls`: a delegate has no pause, resume or cancel verb.
    icon: ICON_TAB_AGENT,
    // A selection arrives from a repaint or a click; only the click syncs here. Resolved through the
    // module slot, so a dropped page is never reached; `exec-view/page.ts` fires this only from
    // `repaint()`, never during `buildExecPage`.
    onShowNode: (node) => {
      const m = mounted;
      if (m === undefined) {
        return;
      }
      m.shownNodePath = node?.path ?? "";
      if (!inPaint) {
        const backed = sessionBacked(m.subtaskID, m.slice.invocation?.job);
        syncShown(m, backed, backed ? (childTurns(m.chatID, m.subtaskID) ?? []) : []);
      }
    },
  });
  mounted = {
    key,
    chatID,
    subtaskID,
    view: built,
    slice,
    bodies: new Map(),
    childBodies: new Map(),
    shownNodePath: "",
  };
  host.replaceChildren(built.root);
  return mounted;
}

/** Release the page and its renders; idempotent. `mounted = undefined` comes FIRST, and the node is
 *  removed as well as disposed. */
function unmount(): void {
  const m = mounted;
  if (m === undefined) {
    return;
  }
  mounted = undefined;
  for (const [subtaskID, rec] of m.bodies) {
    disposeDetachedBody(rec.turnID, subtaskID);
  }
  for (const turnID of m.childBodies.keys()) {
    disposeDetachedBody(turnID, "");
  }
  forgetChildLog(m.chatID, m.subtaskID);
  paintComposer(undefined);
  m.view.dispose();
  m.view.root.remove();
}

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
const redirect = apiAction<{ chatID: string; session: string; text: string }, void>({
  name: "subagent.redirect",
  effect: "write",
  request: ({ chatID, session, text }) => ({
    method: "POST",
    path: `/api/chats/${seg(chatID)}/subagents/${seg(session)}/prompt`,
    body: { text } satisfies SubagentPromptRequest,
  }),
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
const stopChild = apiAction<{ chatID: string; session: string }, void>({
  name: "subagent.stop",
  effect: "write",
  request: ({ chatID, session }) => ({
    method: "POST",
    path: `/api/chats/${seg(chatID)}/subagents/${seg(session)}/cancel`,
  }),
  error: false,
});

interface ComposerTarget {
  readonly chatID: string;
  readonly session: string;
}

/** The child the composer redirects, undefined while it is hidden. */
let composerTarget: ComposerTarget | undefined;
let composerWired = false;
/** Each child's unsent words, keyed by chat and child: a switch saves the box under the child it showed and loads
 *  the next one's, and a failed send restores under the child it was sent to. */
const drafts = new Map<string, string>();
/** Children with a send awaiting its answer. Their box is read-only meanwhile, so a failure restores into an empty
 *  draft and overwrites nothing. */
const sending = new Set<string>();
/** Children that stopped while no page showed them: their drafts are gone and a late failure restores nothing. */
const retired = new Set<string>();

function draftKey(t: ComposerTarget | undefined): string {
  return t === undefined ? "" : join(t.chatID, t.session);
}

function composerParts(): { form: HTMLFormElement; input: HTMLTextAreaElement } | undefined {
  const form = maybeEl("subagent-composer");
  const input = maybeEl("subagent-composer-input");
  return form instanceof HTMLFormElement && input instanceof HTMLTextAreaElement
    ? { form, input }
    : undefined;
}

function paintComposer(next: ComposerTarget | undefined): void {
  const parts = composerParts();
  if (parts === undefined) {
    return;
  }
  const { form, input } = parts;
  wireComposer(form, input);
  const was = draftKey(composerTarget);
  const now = draftKey(next);
  if (was !== now) {
    if (was !== "") {
      saveDraft(was, input.value);
    }
    input.value = drafts.get(now) ?? "";
  }
  composerTarget = next;
  retired.delete(now);
  input.readOnly = sending.has(now);
  form.classList.toggle("hidden", next === undefined);
}

/** Hide the composer for a child that takes no more messages, discarding its unsent words: nothing can send them. */
function dropDraft(t: ComposerTarget): void {
  const key = draftKey(t);
  const parts = composerParts();
  let held = drafts.delete(key);
  if (parts !== undefined && draftKey(composerTarget) === key) {
    held ||= parts.input.value.trim() !== "";
    parts.input.value = "";
  }
  paintComposer(undefined);
  if (held) {
    recheckUnsaved();
  }
}

/** Retire a hidden child's draft: its child stopped, or its chat is gone, so nothing can send it. */
function retireDraft(key: string): void {
  if (key === draftKey(composerTarget)) {
    return;
  }
  retired.add(key);
  if (drafts.delete(key)) {
    recheckUnsaved();
  }
}

/** A move of a hidden child holding a draft rereads whether it still works. */
function recheckHiddenDraft(chatID: string, session: string): void {
  const key = join(chatID, session);
  if (!drafts.has(key) || key === draftKey(composerTarget)) {
    return;
  }
  void readChildWorking(chatID, session).then((working) => {
    if (!working) {
      retireDraft(key);
    }
  });
}

function saveDraft(key: string, text: string): void {
  if (text.trim() === "") {
    drafts.delete(key);
  } else {
    drafts.set(key, text);
  }
}

function wireComposer(form: HTMLFormElement, input: HTMLTextAreaElement): void {
  if (composerWired) {
    return;
  }
  composerWired = true;
  holdUnsaved(
    "a message to a sub-agent",
    () => (input.isConnected && input.value.trim() !== "") || drafts.size > 0,
  );
  onSSE("subagent_log", (chatID, p) => {
    recheckHiddenDraft(chatID, p.session);
  });
  onSSE("chat_deleted", (_chatID, p) => {
    for (const key of [...drafts.keys(), ...sending]) {
      if (split(key)[0] === p.id) {
        retireDraft(key);
      }
    }
  });
  form.querySelector(".send-btn")?.replaceChildren(iconEl(ICON_SEND));
  const stop = form.querySelector<HTMLButtonElement>(".subagent-stop");
  stop?.addEventListener("click", () => {
    const target = composerTarget;
    if (target === undefined || stop.disabled) {
      return;
    }
    stop.disabled = true;
    void stopChild.dispatch(target).outcome.then((o) => {
      stop.disabled = false;
      if (o.status === "error") {
        showToast(serverSentence(o.error, "The sub-agent did not stop"), "error");
      }
    });
  });
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    sendRedirect(input);
  });
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      form.requestSubmit();
    }
  });
}

function sendRedirect(input: HTMLTextAreaElement): void {
  const target = composerTarget;
  const text = input.value.trim();
  if (target === undefined || text === "") {
    return;
  }
  const key = draftKey(target);
  if (sending.has(key)) {
    return;
  }
  input.value = "";
  drafts.delete(key);
  sending.add(key);
  input.readOnly = true;
  recheckUnsaved();
  void redirect
    .dispatch({ chatID: target.chatID, session: target.session, text })
    .outcome.then((o) => {
      sending.delete(key);
      const shown = draftKey(composerTarget) === key;
      if (shown) {
        input.readOnly = false;
      }
      if (o.status !== "error") {
        return;
      }
      // Back under the child it was sent to, and into the box only while that child is the one shown.
      if (shown) {
        input.value = text;
      } else if (!retired.has(key)) {
        drafts.set(key, text);
      }
      recheckUnsaved();
      showToast(serverSentence(o.error, "The sub-agent did not take the message"), "error");
    });
}

/** What a node with an empty transcript host says. Two cases (blocks persist in the chat file).
 *  Reached for a REAL delegate only: `toLeaf` alone sets `node.transcript`. */
function emptyNote(node: ExecNode): string {
  return inFlight(node.state)
    ? "Waiting for this delegate to produce output\u2026"
    : "This delegate finished without producing any transcript.";
}

/** Why this page has nothing to show, in the reader's terms. */
function notResidentNote(chatID: string): string {
  return get(chatID) === undefined
    ? "This conversation is not open here yet. Open it and this delegate's output appears."
    : "This delegate's turn is not in the loaded history. Scroll up in the conversation to load it.";
}

/** Whether the lane holds a sealed or open entry: an open entry never reaches the log, so a
 *  delegate's first streamed words need the open half. */
function holdsOutput(slice: SubagentSlice): boolean {
  return slice.entries.length > 0 || slice.open;
}

/** Open (or focus) a delegate's page. No name: the tab factory derives it from the chat store. */
/** RETURNS the open, so a DEEP LINK can await it: `router.ts` releases its claim on the location
 *  when `applyRoute` settles, so voiding it let the next projection emit overwrite the opened URL.
 *  Click callers void it. */
export function openSubagentView(chatID: string, subtaskID: string): Promise<void> {
  return openSubagentTab(chatID, subtaskID);
}

/** Whether an open subagent tab projects `chatID`'s transcript: the eviction exemption app.ts
 *  registers (store.ts cannot import tabs.ts). Answered from the RESIDENT blocks. */
export function subagentTabProjectsChat(chatID: string): boolean {
  const session = get(chatID);
  if (session === undefined) {
    return false;
  }
  for (const state of session.turns.values()) {
    for (const lane of laneNames(state)) {
      if (hasTab("subagent", subagentRef(chatID, lane))) {
        return true;
      }
    }
  }
  return false;
}

/** Every DELEGATE lane one resident turn holds. The empty lane is the log's own agent
 *  and names no delegate; an open entry counts, because a delegate whose first words
 *  are still arriving is exactly one whose window must not be evicted. */
function laneNames(state: TurnState): Set<string> {
  const out = new Set<string>();
  for (const e of state.entries) {
    const lane = e.lane ?? "";
    if (lane !== "") {
      out.add(lane);
    }
  }
  for (const lane of state.openEntries.keys()) {
    if (lane !== "") {
      out.add(lane);
    }
  }
  return out;
}
