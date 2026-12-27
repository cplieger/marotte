import { el, computed, effect, touch, untracked } from "@cplieger/reactive";
import { join } from "@cplieger/keyenc";
import { announce } from "./legacy-ui/announce.js";
import { saidOr } from "./actions/server-sentence.js";
import { reconcile, type ReconcileSpec } from "./reconcile.js";
import { $ } from "./dom.js";
import { activeSession, getActiveId } from "./store.js";
import {
  cancelTurn,
  clearSteers,
  removeSteer,
  resumeQueue,
  sendQueuedNow,
  unqueuePrompt,
} from "./actions/chat.js";
import { setComposerValue } from "./composer-value.js";
import { composerDraft, restoreRefusedEdit } from "./composer-state.js";
import { addAttachmentTo, removeAttachmentFrom } from "./attachments.js";
import { confirm } from "./confirm.js";
import { chatNotice, subjectName } from "./notice-subject.js";
import {
  ICON_ARROW_UP,
  ICON_COMPACT,
  ICON_EDIT,
  ICON_PAPERCLIP,
  ICON_PAUSE,
  ICON_QUEUE,
  ICON_QUEUE_UI,
  ICON_REFRESH,
  ICON_RESUME,
  ICON_STEER,
  ICON_TRASH,
  ICON_ZAP,
} from "./icons.js";
import { iconEl } from "./icon-el.js";
import { spinnerEl } from "./spinner.js";
import { callerName, isRule, sentBy } from "./sent-by.js";
import { wireSignature } from "./paint-sig.js";
import { dockEntries, entryLive, queuedCompaction, rowIsSteer, waitWords } from "./run-order.js";
import { pendingSteerRow, steerIDFor } from "./steer-rows.js";
import { truncate } from "./strings.js";
import type { PendingSteer, QueuedPrompt, RunEntryView, RunView, RunWait } from "./types.js";
import type { Attachment, AutoContinue, SendNowKind } from "./wire/types.gen.js";
import { readQuoted, splitQuotes } from "./message-quote.js";
import { drawParts } from "./quote-band.js";
import {
  buildFoldRow,
  paintFoldRow,
  stackFold,
  type FoldLine,
  type FoldRow,
  type StackFold,
} from "./stack-fold.js";
import { chooseSection, sectionOpen } from "./holding-accordion.js";

/** Where an unsent steer goes, from the run order: with an entry's wait, with the chat's next message
 *  (none carries it yet), or, for a dock with no run order (a run step's), as the next prompt. */
type SteerPlace = RunWait | "next_message" | undefined;

/** One dock row: the chat's running or queued compaction, a steer the agent has not read, a message
 *  the server holds, the head of the rows the reader's stop paused, or the fold row. */
type DockRow =
  | { kind: "compact" }
  | { kind: "compact_queued"; entry: RunEntryView }
  | { kind: "steer"; steer: PendingSteer; place: SteerPlace }
  | { kind: "queued"; entry: RunEntryView; stop: string | undefined }
  | { kind: "paused" }
  | { kind: "fold"; hidden: number; open: boolean };

export interface SteerStackSource {
  /** What the dock is about (a chat id, or a run step's key), its steers and, for a chat, its run
   *  order. Reactive: the stack's render subscribes through it. */
  read(): {
    id: string;
    steers: readonly PendingSteer[];
    run?: RunView;
    /** A compaction runs in the chat (`ChatHeader.compacting`). */
    compacting?: boolean;
  };
  /** Stop the turn `target` names and send this row first; absent where no turn is the reader's to
   *  stop. */
  sendNow?: (steerID: string, target: string | undefined) => Promise<void>;
  /** Take the row out of the turn and hold it as a follow-up; absent where there is no follow-up
   *  queue (a run step). */
  queueInstead?: (steer: PendingSteer) => Promise<void>;
  /** Edit: put the row's words in the box, then delete the row. */
  edit(steer: PendingSteer): Promise<void>;
  /** Edit beside a workflow's row, where the only removal is the whole buffer. */
  editByClear(steer: PendingSteer): Promise<void>;
  remove(steerID: string): Promise<void>;
  discard(waiting: number): Promise<void>;
  /** The live-region words, which name what the rows are waiting for. */
  readonly waitingFor: string;
}

interface StackState {
  waiting: number;
  /** The reader's own steers among `waiting`: the ones a send-now sends together. */
  ownWaiting: number;
  /** No workflow result is in the dock, so each row can go on its own: the server refuses a
   *  one-row delete beside an agent row (`agent_rows_waiting`). */
  perRow: boolean;
  /** No row is delivering: the server refuses every whole-buffer clear while one is. */
  clearable: boolean;
  /** Whether a steer's send-now has a turn to stop: always for a dock with no run order, else only
   *  while `run.cancel` names a running turn (`stopTarget`). */
  canStop: boolean;
  stopTarget: string | undefined;
  src: SteerStackSource;
  /** The stack's one fold row, built at mount: key `f` seats and drops this node. */
  fold: FoldRow;
}

const mountedStacks = new WeakSet<HTMLUListElement>();

/** The stack's folded messages are the holding area's `steer` section. */
function toggleFold(): void {
  chooseSection(sectionOpen("steer") ? "" : "steer");
}

/** Called once from app.ts. */
export function initPendingSteers(): void {
  mountSteerStack($.steerStack, chatSource);
}

export function mountSteerStack(stack: HTMLUListElement, src: SteerStackSource): void {
  if (mountedStacks.has(stack)) {
    return;
  }
  mountedStacks.add(stack);
  const announced = { waiting: 0, id: "" };
  const fold = buildFoldRow(toggleFold);
  const sig = computed(() => {
    const s = src.read();
    return join(
      s.id,
      join(...s.steers.map(steerSig)),
      s.run === undefined ? "" : wireSignature(s.run),
      s.compacting === true ? "1" : "",
      sectionOpen("steer") ? "1" : "",
    );
  });
  effect(() => {
    touch(sig);
    render(stack, src, announced, fold);
  });
}

/** Total over `PendingSteer`, so a new field fails the type check here. `kas` is the one field held
 *  empty: a resubmit moves only the id KAS holds a row under, and that must repaint nothing. */
function steerSig(e: PendingSteer): string {
  const parts: Record<keyof PendingSteer, string> = {
    id: e.id,
    text: e.text,
    origin: e.origin,
    pending: e.pending === true ? "1" : "",
    compacted: e.compacted === true ? "1" : "",
    unsent: e.unsent === true ? "1" : "",
    delivering: e.delivering === true ? "1" : "",
    awaitsPrompt: e.awaitsPrompt === true ? "1" : "",
    caller: e.caller === undefined ? "" : sentBy(e.caller),
    kas: "",
  };
  return join(...Object.values(parts));
}

function render(
  stack: HTMLUListElement,
  src: SteerStackSource,
  announced: { waiting: number; id: string },
  fold: FoldRow,
): void {
  const { id, steers, run, compacting } = untracked(() => src.read());
  const stopTarget = run === undefined ? undefined : runningTarget(run);
  const waitingRows = steers.filter((e) => e.pending !== true);
  const state: StackState = {
    waiting: waitingRows.length,
    ownWaiting: waitingRows.filter(byReader).length,
    perRow: steers.every((e) => e.origin === "user"),
    clearable: !steers.some((e) => e.delivering === true),
    canStop: run === undefined || stopTarget !== undefined,
    stopTarget,
    src,
    fold,
  };
  const waiting = state.waiting;
  const rows = dockRows(steers, run, compacting === true);
  const open = untracked(() => sectionOpen("steer"));
  const folding = stackFold(rows.map(foldLine));
  if (folding !== null) {
    rows.splice(folding.at, 0, { kind: "fold", hidden: folding.hidden, open });
  }

  if (rows.length === 0) {
    reconcile(stack, [], rowSpec(state));
    stack.classList.add("hidden");
    // Reset the announce baseline so arriving at a chat that already has steers reads them out
    // fresh, while the empty case stays silent.
    announced.waiting = 0;
    announced.id = id;
    return;
  }
  // Un-hidden BEFORE the rows land, because `.hidden` is `display: none` and an element inserted
  // into a subtree with no box has its first style resolution there — which is the one the entry
  // transition below reads.
  stack.classList.remove("hidden");
  const focused = document.activeElement;
  const held = focused instanceof HTMLElement && stack.contains(focused) ? focused : null;
  const foldWas = Array.from(stack.children).indexOf(fold.li);
  // Arrival order, so the newest sits at the bottom nearest the box it was typed into and every
  // earlier one moves up.
  reconcile(stack, rows, rowSpec(state));
  applyFold(stack, fold, open ? null : folding, held, foldWas);

  // Announce only on the same chat, and only the WAITING count — the number the user is waiting to
  // see fall. A pure chat switch is not news.
  if (id === announced.id && waiting !== announced.waiting) {
    announce(
      waiting === 0
        ? `Steering message delivered to ${src.waitingFor}`
        : waiting === 1
          ? `1 steering message waiting for ${src.waitingFor}`
          : `${String(waiting)} steering messages waiting for ${src.waitingFor}`,
    );
  }
  announced.waiting = waiting;
  announced.id = id;
}

/** A queued compaction stays shown: it is no message, and its cancel is the reader's one way to keep the turn's
 *  end from compacting. */
function foldLine(r: DockRow): FoldLine {
  return r.kind === "steer" || r.kind === "queued"
    ? "message"
    : r.kind === "paused" || r.kind === "compact_queued"
      ? "pinned"
      : "other";
}

/** Marks the rows `folding` hides (`.steer-stack > [data-folded]`, 26-dock.css), none for null, and keeps
 *  focus a fold hid or a leaving fold row took off `<body>`: on the toggle, or on the row now at `foldWas`,
 *  the index the fold row held before this render. */
function applyFold(
  stack: HTMLUListElement,
  fold: FoldRow,
  folding: StackFold | null,
  held: HTMLElement | null,
  foldWas: number,
): void {
  let row = 0;
  for (const child of stack.children) {
    if (child !== fold.li) {
      child.toggleAttribute("data-folded", folding !== null && folding.shown[row] === false);
      row++;
    }
  }
  if (held === null) {
    return;
  }
  if (held.isConnected && held.closest("[data-folded]") !== null) {
    fold.btn.focus({ preventScroll: true });
    return;
  }
  if (held === fold.btn && !held.isConnected) {
    stack.children[foldWas]?.querySelector<HTMLElement>(".steer-act")?.focus({
      preventScroll: true,
    });
  }
}

/** `run.cancel` when the entry it names is a running turn: what a steer's send-now stops. */
function runningTarget(run: RunView): string | undefined {
  const target = run.cancel;
  const e = run.entries.find((x) => x.id === target);
  return e?.state === "running" ? target : undefined;
}

/** Top to bottom is send order, all of it the server's, under the chat's running compaction: steers not
 *  yet unsent sit under the running turn, above every entry; the entries follow in run order, a queued
 *  compaction among them, the first row or compaction the reader's stop paused led by the paused queue's head;
 *  an unsent steer sits where `unread_wait` places it, and one awaiting a prompt with the entry that
 *  carries it. A dock with no run order lists its steers alone. */
function dockRows(
  steers: readonly PendingSteer[],
  run: RunView | undefined,
  compacting: boolean,
): DockRow[] {
  const steerRows = (list: readonly PendingSteer[], place: SteerPlace): DockRow[] =>
    list.map((steer) => ({ kind: "steer", steer, place }));
  const out: DockRow[] = compacting ? [{ kind: "compact" }] : [];
  out.push(
    ...steerRows(
      steers.filter((e) => e.unsent !== true),
      undefined,
    ),
  );
  const plain = steers.filter((e) => e.unsent === true && e.awaitsPrompt !== true);
  const awaiting = steers.filter((e) => e.unsent === true && e.awaitsPrompt === true);
  if (run === undefined) {
    return [...out, ...steerRows([...plain, ...awaiting], undefined)];
  }
  out.push(...steerRows(unframedSteers(steers, run), undefined));
  const drawn = new Set(dockEntries(run));
  let plainDone = plain.length === 0;
  let awaitingDone = awaiting.length === 0;
  let pausedDone = false;
  for (const e of run.entries) {
    if (!plainDone && !entryLive(e)) {
      out.push(...steerRows(plain, run.unread_wait));
      plainDone = true;
    }
    const compaction = queuedCompaction(e);
    if ((compaction || drawn.has(e)) && !pausedDone && e.stop_paused === true) {
      out.push({ kind: "paused" });
      pausedDone = true;
    }
    if (compaction) {
      out.push({ kind: "compact_queued", entry: e });
    } else if (drawn.has(e)) {
      out.push({ kind: "queued", entry: e, stop: run.cancel });
    }
    if (!awaitingDone && e.carries_unread === true) {
      out.push(...steerRows(awaiting, e.wait));
      awaitingDone = true;
    }
  }
  if (!plainDone) {
    out.push(...steerRows(plain, run.unread_wait));
  }
  if (!awaitingDone) {
    out.push(...steerRows(awaiting, "next_message"));
  }
  return out;
}

/** The run order's steers no frame has drawn yet, each as a row still sending under the key its frame
 *  will carry: a steer held behind the one kiro-cli is answering has no dock row until it is offered. */
function unframedSteers(steers: readonly PendingSteer[], run: RunView): PendingSteer[] {
  const framed = new Set(steers.map((s) => s.id));
  const out: PendingSteer[] = [];
  for (const e of run.entries) {
    const id = steerIDFor(e.id);
    if (rowIsSteer(e) && e.row !== undefined && !framed.has(id)) {
      const caller = e.row.caller;
      out.push({ ...pendingSteerRow(id, e.row.text), ...(caller !== undefined && { caller }) });
    }
  }
  return out;
}

/** The reader's own steer: a steer an API caller sent carries its `caller`. */
function byReader(steer: PendingSteer): boolean {
  return steer.origin === "user" && steer.caller === undefined;
}

/** KEYED BY THE ROW'S ID, which is stable from send to read: `.steer-row`'s `@starting-style`
 *  entry (26-dock.css) re-fires on a REBUILT node, so a re-keyed row would vanish and fade back
 *  in. The spec is built per render because `state` is stack-wide. */
function rowSpec(state: StackState): ReconcileSpec<DockRow> {
  return {
    // Prefixed by kind so the id spaces cannot meet in one keyed list.
    key: (r) => {
      switch (r.kind) {
        case "compact":
          return "c";
        case "compact_queued":
          return `k:${r.entry.id}`;
        case "steer":
          return `s:${r.steer.id}`;
        case "queued":
          return `q:${r.entry.id}`;
        case "paused":
          return "p";
        case "fold":
          return "f";
      }
    },
    mount: (r) => {
      switch (r.kind) {
        case "compact":
          return buildCompactRow();
        case "compact_queued":
          return buildQueuedCompactRow(r.entry);
        case "steer":
          return buildRow(r.steer, r.place, state);
        case "queued":
          return buildQueuedRow(r.entry, r.stop);
        case "paused":
          return buildPausedRow();
        case "fold":
          paintFoldRow(state.fold, r.hidden, r.open);
          return state.fold.li;
      }
    },
    update: (el, r) => {
      switch (r.kind) {
        case "compact":
          return;
        case "compact_queued":
          paintQueuedCompactWait(el, r.entry);
          return;
        case "steer":
          updateRow(el, r.steer, r.place, state);
          return;
        case "queued":
          updateQueuedRow(el, r.entry, r.stop);
          return;
        case "paused":
          return;
        case "fold":
          paintFoldRow(state.fold, r.hidden, r.open);
          return;
      }
    },
  };
}

function rowState(steer: PendingSteer): string {
  if (steer.pending === true) {
    return "sending";
  }
  if (steer.delivering === true) {
    return "delivering";
  }
  return steer.unsent === true ? "unsent" : "sent";
}

/** `compacted` is a latch the store only sets, so it is written and never cleared. */
function updateRow(
  row: HTMLElement,
  steer: PendingSteer,
  place: SteerPlace,
  state: StackState,
): void {
  row.dataset["state"] = rowState(steer);
  if (steer.compacted === true) {
    row.dataset["compacted"] = "";
  }
  row.dataset["tooltip"] = readQuoted(steer.text);
  row.setAttribute("aria-label", accessibleName(steer, place));

  const label = row.querySelector(".steer-state-label");
  if (label !== null) {
    setStateLabel(label, stateWords(steer, place));
  }

  syncText(row, steer.text);
  syncActions(row, steer, state);
}

/** No path in the store rewrites the text of an id it already holds, so this is the update being
 *  TOTAL over the item rather than a live case. */
function syncText(row: HTMLElement, text: string): void {
  const textEl = row.querySelector<HTMLElement>(".steer-text");
  if (textEl !== null) {
    fillText(textEl, text);
  }
}

const shownText = new WeakMap<HTMLElement, string>();

/** The files first (see `attachLabel`), then each quote as the band a sent prompt draws, each text
 *  between on one line; rebuilt only when either changes, so a focused path link in a band survives a
 *  repaint. */
function fillText(textEl: HTMLElement, text: string, files: readonly Attachment[] = []): void {
  const key = join(text, ...files.map((f) => f.name));
  if (shownText.get(textEl) === key) {
    return;
  }
  shownText.set(textEl, key);
  const label = files.length > 0 ? [attachLabel(files)] : [];
  textEl.replaceChildren(...label, ...drawParts(splitQuotes(text), oneLine));
}

/** The first file's name, ellipsised by CSS, and "+N" for the rest: every name is in the tooltip. */
function attachLabel(files: readonly Attachment[]): HTMLElement {
  const more = files.length - 1;
  return el(
    "span",
    { className: "steer-attach" },
    el("span", { className: "steer-attach-icon", "aria-hidden": "true" }, iconEl(ICON_PAPERCLIP)),
    el("span", { className: "steer-attach-name" }, files[0]?.name ?? ""),
    ...(more > 0 ? [el("span", { className: "steer-attach-more" }, `+${String(more)}`)] : []),
  );
}

const actionSig = new WeakMap<HTMLElement, string>();

/** Build, replace or remove the controls, and leave them alone when no input moved: replacing a
 *  button takes focus off one a keyboard reader is on. The signature enumerates EVERY input
 *  `fillActions` branches on. */
function syncActions(row: HTMLElement, steer: PendingSteer, state: StackState): void {
  const sig = [
    rowState(steer),
    steer.origin,
    steer.caller === undefined ? "" : "1",
    String(state.waiting),
    String(state.ownWaiting),
    state.perRow ? "1" : "0",
    state.clearable ? "1" : "0",
    state.canStop ? "1" : "0",
    state.stopTarget ?? "",
  ].join("\u0001");
  if (actionSig.get(row) === sig) {
    return;
  }
  actionSig.set(row, sig);
  const column = row.querySelector<HTMLElement>(".steer-actions");
  if (column !== null) {
    fillActions(column, steer, state);
  }
}

function buildRow(steer: PendingSteer, place: SteerPlace, state: StackState): HTMLElement {
  const stateEl = el(
    "span",
    { className: "steer-state" },
    el("span", { className: "steer-state-icon", "aria-hidden": "true" }, iconEl(ICON_STEER)),
  );
  // The word, not only the glyph. "Sent" is the fact this stack states: the message has left,
  // it is not a draft, and it is waiting.
  const label = el("span", { className: "steer-state-label" });
  setStateLabel(label, stateWords(steer, place));
  stateEl.append(label);

  // Collapsed to one line and clipped to four lines in CSS, each quote band counting as one, never
  // truncated here: the whole message stays in the DOM, and it stays reachable through the row's
  // tooltip, its accessible name and Edit.
  const text = el("div", { className: "steer-text" });
  fillText(text, steer.text);

  // Built empty and kept for the row's life: it is what reserves the height a control needs, so the
  // confirmation reveals buttons into a box that was always there rather than growing the row under
  // the reader. See `fillActions`.
  const actions = el("span", { className: "steer-actions" });

  const row = el(
    "li",
    {
      className: "steer-row",
      "data-state": rowState(steer),
      // The WHOLE text, not the clamped one: the visible row is clamped by layout.
      "data-tooltip": readQuoted(steer.text),
      // The state is carried by the glyph AND the label, both visual, so it has to be in the
      // accessible name too.
      "aria-label": accessibleName(steer, place),
    },
    stateEl,
    text,
    actions,
  );
  if (steer.compacted === true) {
    row.dataset["compacted"] = "";
  }

  // Through the same helper the update path uses, so the signature it compares against is recorded
  // for the row's first paint too.
  syncActions(row, steer, state);
  return row;
}

/** Put the right-hand controls into the column, or empty it. A row still SENDING gets NONE:
 *  nothing on the wire can address it yet. Nor does one the agent is DELIVERING: the server
 *  refuses a delete while KAS holds it. */
function fillActions(column: HTMLElement, steer: PendingSteer, state: StackState): void {
  if (steer.pending === true || steer.delivering === true) {
    column.replaceChildren();
    return;
  }
  const { waiting, perRow, clearable, src } = state;
  const user = byReader(steer);
  const controls: HTMLElement[] = [];
  // Send now LEADS, and the destructive control stays last. Not on an unsent row (Edit already sends
  // it), nor while no running turn is there to stop.
  const sendNow = src.sendNow;
  const target = state.stopTarget;
  if (user && steer.unsent !== true && state.canStop && sendNow !== undefined) {
    controls.push(
      actionButton(
        ICON_ARROW_UP,
        "Send this message now",
        // Names what it does AND what it costs: no wire verb injects mid-turn.
        state.ownWaiting === 1
          ? "Stops the turn and sends this message as a new one"
          : "Stops the turn and sends this message first, then the others",
        () => {
          void sendNow(steer.id, target);
        },
      ),
    );
  }
  // While a row is delivering the server refuses any delete that would clear KAS's buffer; only a row
  // the server holds itself (unsent) still goes on its own.
  if (perRow && (clearable || steer.unsent === true)) {
    // An unsent row already goes as the next prompt, which is what queueing it would do.
    const queueInstead = src.queueInstead;
    if (user && steer.unsent !== true && queueInstead !== undefined) {
      controls.push(
        actionButton(
          ICON_QUEUE,
          "Queue this message instead",
          "Take it out of this turn and send it after the turn ends",
          () => {
            void queueInstead(steer);
          },
        ),
      );
    }
    if (user) {
      controls.push(
        actionButton(
          ICON_EDIT,
          "Edit this message",
          "Take it back and put it in the message box",
          () => {
            void src.edit(steer);
          },
        ),
      );
    }
    controls.push(
      actionButton(
        ICON_TRASH,
        `Delete "${preview(steer.text)}"`,
        "Delete this message",
        () => {
          void src.remove(steer.id);
        },
        "steer-act-danger",
      ),
    );
    column.replaceChildren(...controls);
    return;
  }
  if (!clearable) {
    column.replaceChildren(...controls);
    return;
  }
  // A workflow result is waiting beside the user's rows, and the server cannot resend one, so the
  // only removal is the whole buffer.
  if (waiting === 1) {
    controls.push(
      actionButton(
        ICON_EDIT,
        "Edit this message",
        "Take it back and put it in the message box",
        () => {
          void src.editByClear(steer);
        },
      ),
    );
  }
  controls.push(
    actionButton(
      ICON_TRASH,
      waiting === 1 ? "Discard this message" : `Discard all ${String(waiting)} unread messages`,
      waiting === 1
        ? "The agent has not read it yet"
        : "A workflow result is waiting beside them, so they clear together",
      () => {
        void src.discard(waiting);
      },
      "steer-act-danger",
    ),
  );
  column.replaceChildren(...controls);
}

function actionButton(
  icon: string,
  label: string,
  tooltip: string,
  onClick: () => void,
  extraClass = "",
): HTMLElement {
  const btn = el(
    "button",
    {
      type: "button",
      className: extraClass === "" ? "steer-act" : `steer-act ${extraClass}`,
      "aria-label": label,
      "data-tooltip": tooltip,
    },
    iconEl(icon),
  );
  btn.addEventListener("click", (e: Event) => {
    // The row carries a tooltip and is not itself interactive, but stop here anyway so a future
    // row-level affordance cannot fire off a button.
    e.stopPropagation();
    onClick();
  });
  return btn;
}

/** Stop the running turn so the unread rows go out as the next prompt, this one first. The
 *  server owns the order (`cancel {lead}`), so nothing is held here. */
async function sendSteerNow(steerID: string, target: string | undefined): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  const waiting = (activeSession.peek()?.steers ?? []).filter(byReader).length;
  announce(
    waiting <= 1
      ? "Stopping the turn and sending this message"
      : `Stopping the turn and sending ${String(waiting)} messages`,
  );
  const outcome = await cancelTurn.dispatch({
    chatID,
    lead: steerID,
    ...(target !== undefined ? { target } : {}),
  }).outcome;
  if (outcome.status === "success" && outcome.value) {
    announce(NOTHING_STOPPED);
  }
}

/** Replaces a stop announcement the server's answer made false: it stopped nothing. */
const NOTHING_STOPPED = "The turn keeps running: the message already left the queue";

/** The statuses that say the delete did not happen and will not: the row still stands, or the
 *  agent already has the words. Anything else (no reply, a 5xx) may have deleted it, so the
 *  composer keeps the text. */
export const DEFINITE_REFUSALS: ReadonlySet<number> = new Set([400, 404, 409]);

/** The box is filled BEFORE the delete is dispatched, so a lost reply loses no text; a definite
 *  refusal puts back the draft it replaced, unless that chat's composer has moved on since. */
async function editSteer(steer: PendingSteer): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  const name = subjectName(chatID);
  const before = composerDraft(chatID);
  setComposerValue(steer.text);
  $.promptInput.focus();
  announce("Message taken back for editing");
  const outcome = await removeSteer.dispatch({ chatID, steerID: steer.id }).outcome;
  if (outcome.status !== "error") {
    return;
  }
  const status = outcome.error.status ?? 0;
  if (DEFINITE_REFUSALS.has(status)) {
    restoreRefusedEdit(chatID, steer.text, before);
    reportRefusal(chatID, name, saidOr(outcome.error, "Could not take the message back"));
    return;
  }
  reportRefusal(chatID, name, "Could not confirm the message was taken back");
}

/** One removal that hands the steer back to the chat's queue as a follow-up (`steer_remove {queue}`).
 *  The server keeps the words in either outcome, in the dock or on the list, so no failure puts them
 *  in the composer. */
async function queueSteerInstead(steer: PendingSteer): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  const name = subjectName(chatID);
  announce("Moving the message to the queue");
  const moved = await removeSteer.dispatch({ chatID, steerID: steer.id, queue: true }).outcome;
  if (moved.status !== "error") {
    return;
  }
  reportRefusal(
    chatID,
    name,
    DEFINITE_REFUSALS.has(moved.error.status ?? 0)
      ? saidOr(moved.error, "Could not move the message to the queue")
      : "Could not confirm the message was moved",
  );
}

async function deleteSteer(steerID: string): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  const name = subjectName(chatID);
  announce("Deleting the message");
  const outcome = await removeSteer.dispatch({ chatID, steerID }).outcome;
  if (outcome.status === "error") {
    const status = outcome.error.status ?? 0;
    reportRefusal(
      chatID,
      name,
      DEFINITE_REFUSALS.has(status)
        ? saidOr(outcome.error, "Could not delete the message")
        : "Could not delete the message",
    );
  }
}

/** `name` is the chat's name when the operation began. */
function reportRefusal(chatID: string, name: string, message: string): void {
  announce(message);
  chatNotice(chatID, message, "error", name);
}

/** Edit beside a workflow result: the only removal is the whole buffer. The box is filled BEFORE
 *  the clear is dispatched, so a failed clear leaves the text there. */
async function editSteerByClear(steer: PendingSteer): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  setComposerValue(steer.text);
  $.promptInput.focus();
  announce("Message taken back for editing");
  await clearSteers.dispatch({ chatID });
}

/** Drop every steer the agent has not read. Confirms only when more than one would go: with a
 *  single unread message the button's label and its effect already agree. */
async function discardSteers(waiting: number): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  if (waiting > 1) {
    const ok = await confirm({
      title: `Discard all ${String(waiting)} messages the agent has not read yet?`,
      body: "A workflow result is waiting beside them, so they clear together.",
      confirmLabel: "Discard all",
      variant: "destructive",
    });
    if (!ok) {
      return;
    }
  }
  announce("Discarding messages the agent has not read");
  // The stack repaints from the `removed` frames the clear produces, not from this reply, so every
  // device agrees.
  await clearSteers.dispatch({ chatID });
}

const chatSource: SteerStackSource = {
  read: () => {
    const s = activeSession.value;
    if (s === undefined) {
      return { id: "", steers: [] };
    }
    return {
      id: s.id,
      steers: s.steers ?? [],
      ...(s.run !== undefined && { run: s.run }),
      compacting: s.compacting === true,
    };
  },
  sendNow: sendSteerNow,
  queueInstead: queueSteerInstead,
  edit: editSteer,
  editByClear: editSteerByClear,
  remove: deleteSteer,
  discard: discardSteers,
  waitingFor: "the agent",
};

const PAUSED_TEXT = "Stopped. The messages below wait for your next message or Resume";

/** The head of the rows the reader's stop paused: what holds them, and Resume, which sends them in
 *  order with no message of the reader's. Nothing in it changes while it stands, so it has no update. */
function buildPausedRow(): HTMLElement {
  return el(
    "li",
    {
      className: "steer-row",
      "data-kind": "paused",
      "data-state": "paused",
      "aria-label": `Paused: ${PAUSED_TEXT}`,
    },
    el(
      "span",
      { className: "steer-state" },
      el("span", { className: "steer-state-icon", "aria-hidden": "true" }, iconEl(ICON_PAUSE)),
      el("span", { className: "steer-state-label" }, "Paused"),
    ),
    el("span", { className: "steer-text" }, PAUSED_TEXT),
    el(
      "span",
      { className: "steer-actions" },
      actionButton(ICON_RESUME, "Resume the queue", "Send the paused messages in order", () => {
        void resumeStoppedQueue();
      }),
    ),
  );
}

async function resumeStoppedQueue(): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  announce("Resuming the queue");
  await resumeQueue.dispatch({ chatID }).outcome;
}

const COMPACTING_TEXT = "Compacting the context\u2026";

/** The chat's running compaction, with no control: a stop ends a turn, never the summary alone. */
function buildCompactRow(): HTMLElement {
  const word = "Running";
  return el(
    "li",
    {
      className: "steer-row",
      "data-kind": "compact",
      "data-state": "compacting",
      "data-tooltip": COMPACTING_TEXT,
      "aria-label": `${word}: ${COMPACTING_TEXT}`,
    },
    el(
      "span",
      { className: "steer-state" },
      el(
        "span",
        { className: "steer-state-icon", "aria-hidden": "true" },
        spinnerEl("tool-spinner steer-spinner"),
      ),
      el("span", { className: "steer-state-label" }, word),
    ),
    el("span", { className: "steer-text" }, COMPACTING_TEXT),
    el("span", { className: "steer-actions" }),
  );
}

const QUEUED_COMPACT_TEXT = "Compact the context";

/** The reader's compaction press waiting for the turn's end, with its one control: Cancel, the
 *  `unqueue_prompt` a queued row's Discard sends. */
function buildQueuedCompactRow(entry: RunEntryView): HTMLElement {
  const li = el(
    "li",
    { className: "steer-row", "data-kind": "compact_queued", "data-state": "queued" },
    el(
      "span",
      { className: "steer-state" },
      el("span", { className: "steer-state-icon", "aria-hidden": "true" }, iconEl(ICON_COMPACT)),
      el("span", { className: "steer-state-label" }),
    ),
    el("span", { className: "steer-text" }, QUEUED_COMPACT_TEXT),
    el(
      "span",
      { className: "steer-actions" },
      actionButton(
        ICON_TRASH,
        "Cancel this compaction",
        "It has not run",
        () => {
          void cancelQueuedCompaction(entry.id);
        },
        "steer-act-danger",
      ),
    ),
  );
  paintQueuedCompactWait(li, entry);
  return li;
}

function paintQueuedCompactWait(li: HTMLElement, entry: RunEntryView): void {
  const word = waitWords(entry.wait);
  li.dataset["tooltip"] = QUEUED_COMPACT_TEXT;
  li.setAttribute("aria-label", `${word}: ${QUEUED_COMPACT_TEXT}`);
  const label = li.querySelector(".steer-state-label");
  if (label !== null && label.textContent !== word) {
    label.textContent = word;
  }
}

async function cancelQueuedCompaction(entryID: string): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  announce("Cancelling the compaction");
  await unqueuePrompt.dispatch({ chatID, messageID: entryID }).outcome;
}

/** A queued row's state in words, and the ONE spelling of it, led by who sent the row when an API
 *  caller did, as stateWords leads a steer's. */
function queuedWords(entry: RunEntryView): StateWords {
  const caller = entry.row?.caller;
  if (entry.auto_continue !== undefined && caller !== undefined) {
    return { sender: sentBy(caller), rest: " \u00b7 retrying" };
  }
  const word = waitWords(entry.wait);
  // A rule's row text is already its label, "Rule: <name>".
  if (caller === undefined || isRule(caller)) {
    return { rest: word };
  }
  return { sender: sentBy(caller), rest: ` \u00b7 ${lowerFirst(word)}` };
}

function queuedName(entry: RunEntryView, row: QueuedPrompt): string {
  return `${joined(queuedWords(entry))}: ${queuedShown(entry, row)}`;
}

function queuedShown(entry: RunEntryView, row: QueuedPrompt): string {
  if (entry.auto_continue !== undefined) {
    return continueWords(entry.auto_continue, Date.now());
  }
  const text = oneLine(row.label ?? readQuoted(row.text));
  const files = row.attachments ?? [];
  const first = files[0];
  if (first === undefined) {
    return text;
  }
  const attached =
    files.length > 1
      ? `Attached ${first.name} and ${String(files.length - 1)} more`
      : `Attached ${first.name}`;
  return text === "" ? attached : `${attached}, ${text}`;
}

/** The whole text, under a line naming every attached file. */
function queuedTooltip(row: QueuedPrompt): string {
  const text = readQuoted(row.text);
  const files = row.attachments ?? [];
  if (files.length === 0) {
    return text;
  }
  const attached = `Attached: ${files.map((f) => f.name).join(", ")}`;
  return text === "" ? attached : `${attached}\n${text}`;
}

/** The continue's words while it waits: its attempt, and how long until it may start. Past that, the
 *  model gate may hold it a little longer, so it says shortly. */
function continueWords(auto: AutoContinue, now: number): string {
  const lead = `Retrying after the rate limit, attempt ${String(auto.attempt)} of ${String(auto.attempts)}`;
  const s = Math.ceil((auto.due_at - now) / 1000);
  if (s <= 0) {
    return `${lead}, shortly`;
  }
  return s < 90 ? `${lead}, in ${String(s)}s` : `${lead}, in ${String(Math.ceil(s / 60))} min`;
}

/** The continue rows on screen, repainted every second while any is: their countdown moves. */
const continueRows = new Set<HTMLElement>();
let continueTimer: ReturnType<typeof setInterval> | undefined;

function tickContinues(): void {
  for (const li of continueRows) {
    const at = queuedRowOf.get(li);
    if (!li.isConnected || at?.entry.auto_continue === undefined) {
      continueRows.delete(li);
      continue;
    }
    paintQueuedText(li, at.entry, at.row);
  }
  if (continueRows.size === 0) {
    clearInterval(continueTimer);
    continueTimer = undefined;
  }
}

/** A row that left the page since the last tick no longer holds the timer, so a first row arms a new one. */
function holdContinueTick(li: HTMLElement): void {
  for (const r of continueRows) {
    if (!r.isConnected) {
      continueRows.delete(r);
    }
  }
  if (continueRows.size === 0) {
    clearInterval(continueTimer);
    continueTimer = setInterval(tickContinues, 1000);
  }
  continueRows.add(li);
}

/** What Discard does to this row, which differs by kind: a carried row was already sent once as
 *  a steer the agent never read, and the notify door's caller sends again while its news is unread. */
function discardHint(entry: RunEntryView, row: QueuedPrompt): string {
  if (entry.auto_continue !== undefined) {
    return "marotte stops retrying this turn. Send a message to go on";
  }
  if ((row.resends ?? []).length > 0) {
    return "It will not be sent again";
  }
  if (entry.origin === "notify" && row.caller !== undefined) {
    return `It has not been sent. ${callerName(row.caller)} may send it again while it stays unread`;
  }
  return "It has not been sent";
}

/** A wake's row takes its caller's next wake under the same id, so its text changes in place and the
 *  controls read it from here, with the stop its arrow was last drawn against. */
const queuedRowOf = new WeakMap<
  HTMLElement,
  { row: QueuedPrompt; entry: RunEntryView; stop: string | undefined }
>();

/** Discard on every row and Edit on the reader's own: each is one `unqueue_prompt` addressing this
 *  row alone. The send-now arrow leads them where the server offers one (`send_now`,
 *  syncQueuedArrow). An API caller's words are never the reader's to edit, and neither is a review
 *  decisions row, whose decisions Edit would drop with the row. */
function buildQueuedRow(entry: RunEntryView, stop: string | undefined): HTMLElement {
  const row = entry.row ?? { id: entry.id, text: "" };
  const caller = row.caller;
  const retry = entry.auto_continue !== undefined;
  const edit =
    caller === undefined && row.review_decisions === undefined
      ? [
          actionButton(
            ICON_EDIT,
            "Edit this follow-up",
            "Take it back and put it in the message box",
            () => {
              void editQueued(queuedRowOf.get(li)?.row ?? row);
            },
          ),
        ]
      : [];
  const li = el(
    "li",
    { className: "steer-row", "data-state": "queued" },
    el(
      "span",
      { className: "steer-state" },
      el(
        "span",
        { className: "steer-state-icon", "aria-hidden": "true" },
        iconEl(retry ? ICON_REFRESH : isRule(caller) ? ICON_ZAP : ICON_QUEUE_UI),
      ),
      el("span", { className: "steer-state-label" }),
    ),
    el("div", { className: "steer-text" }),
    el(
      "span",
      { className: "steer-actions" },
      ...edit,
      actionButton(
        ICON_TRASH,
        retry
          ? "Cancel the retry"
          : caller === undefined
            ? "Discard this follow-up"
            : `Discard this message from ${callerName(caller)}`,
        discardHint(entry, row),
        () => {
          void discardQueued(row.id, retry);
        },
        "steer-act-danger",
      ),
    ),
  );
  updateQueuedRow(li, entry, stop);
  return li;
}

/** The id never changes under one key, and neither does the row's kind, so the update is the
 *  text, the held mark, the state word and the arrow. */
function updateQueuedRow(li: HTMLElement, entry: RunEntryView, stop: string | undefined): void {
  const row = entry.row ?? { id: entry.id, text: "" };
  queuedRowOf.set(li, { row, entry, stop });
  li.dataset["tooltip"] = queuedTooltip(row);
  li.setAttribute("aria-label", queuedName(entry, row));
  if (entry.state === "held") {
    li.dataset["held"] = "";
  } else {
    delete li.dataset["held"];
  }
  const label = li.querySelector(".steer-state-label");
  if (label !== null) {
    setStateLabel(label, queuedWords(entry));
  }
  paintQueuedText(li, entry, row);
  if (entry.auto_continue !== undefined) {
    holdContinueTick(li);
  }
  syncQueuedArrow(li, entry);
}

/** The row's text, and a continue's countdown with the accessible name that carries it. */
function paintQueuedText(li: HTMLElement, entry: RunEntryView, row: QueuedPrompt): void {
  const text = li.querySelector<HTMLElement>(".steer-text");
  if (text === null) {
    return;
  }
  if (entry.auto_continue === undefined) {
    fillText(text, row.label ?? row.text, row.attachments ?? []);
    return;
  }
  const words = continueWords(entry.auto_continue, Date.now());
  if (text.textContent !== words) {
    text.textContent = words;
    li.setAttribute("aria-label", queuedName(entry, row));
  }
}

/** The send-now arrow's words per `send_now`: the tooltip and the accessible name are one string. */
const SEND_NOW_WORDS: Record<SendNowKind, string> = {
  stop: "Stop the turn and send this follow-up next",
  now: "Send this follow-up next",
};

/** The announcement for a press, by what the press does. */
const SEND_NOW_SAID: Record<SendNowKind, string> = {
  stop: "Stopping the turn and sending this follow-up",
  now: "Sending this follow-up next",
};

const queuedArrowOf = new WeakMap<HTMLElement, HTMLElement>();

/** Only the arrow comes and goes, so a wait change never rebuilds Edit or Discard under the
 *  reader's focus. A row the server offers no arrow for (held, already next) gets none. */
function syncQueuedArrow(li: HTMLElement, entry: RunEntryView): void {
  const kind = entry.send_now;
  const arrow = queuedArrowOf.get(li);
  if (kind === undefined) {
    arrow?.remove();
    queuedArrowOf.delete(li);
    return;
  }
  const words = SEND_NOW_WORDS[kind];
  if (arrow !== undefined) {
    arrow.dataset["tooltip"] = words;
    arrow.setAttribute("aria-label", words);
    return;
  }
  const btn = actionButton(ICON_ARROW_UP, words, words, () => {
    const at = queuedRowOf.get(li);
    if (at !== undefined) {
      void sendQueuedRowNow(at.row.id, at.entry.send_now, at.stop);
    }
  });
  li.querySelector(".steer-actions")?.prepend(btn);
  queuedArrowOf.set(li, btn);
}

/** `editSteer`'s discipline: the box is filled BEFORE the unqueue is dispatched, so a lost reply
 *  loses nothing, and a definite refusal puts back the draft and drops the files this Edit staged. */
async function editQueued(row: QueuedPrompt): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  const name = subjectName(chatID);
  const before = composerDraft(chatID);
  const staged = (row.attachments ?? [])
    .map((a) => a.path)
    .filter((path) => addAttachmentTo(chatID, path));
  setComposerValue(row.text);
  $.promptInput.focus();
  announce("Follow-up taken back for editing");
  const outcome = await unqueuePrompt.dispatch({ chatID, messageID: row.id }).outcome;
  if (outcome.status !== "error") {
    return;
  }
  const status = outcome.error.status ?? 0;
  if (DEFINITE_REFUSALS.has(status)) {
    restoreRefusedEdit(chatID, row.text, before);
    for (const path of staged) {
      removeAttachmentFrom(chatID, path);
    }
    reportRefusal(chatID, name, saidOr(outcome.error, "Couldn't take the follow-up back"));
    return;
  }
  reportRefusal(chatID, name, "Couldn't confirm the follow-up was taken back");
}

async function discardQueued(messageID: string, retry: boolean): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "") {
    return;
  }
  announce(retry ? "Cancelling the retry" : "Discarding the follow-up");
  await unqueuePrompt.dispatch({ chatID, messageID }).outcome;
}

/** The server owns the order (`send_queued_now`): it moves the row to the front and stops only the
 *  turn `stop` names, the `run.cancel` the arrow was drawn against when the arrow's kind stops one.
 *  Every other press sends an empty `stop`, which names no entry, so it never stops a turn a take
 *  started since the arrow was drawn. */
async function sendQueuedRowNow(
  messageID: string,
  kind: SendNowKind | undefined,
  stop: string | undefined,
): Promise<void> {
  const chatID = getActiveId();
  if (chatID === "" || kind === undefined) {
    return;
  }
  const name = subjectName(chatID);
  announce(SEND_NOW_SAID[kind]);
  const stops = kind === "stop";
  const outcome = await sendQueuedNow.dispatch({
    chatID,
    messageID,
    stop: stops ? (stop ?? "") : "",
  }).outcome;
  if (stops && outcome.status === "success" && outcome.value) {
    announce(NOTHING_STOPPED);
  }
  if (outcome.status === "error") {
    const status = outcome.error.status ?? 0;
    reportRefusal(
      chatID,
      name,
      DEFINITE_REFUSALS.has(status)
        ? saidOr(outcome.error, "Couldn't send the follow-up now")
        : "Couldn't confirm the follow-up was sent",
    );
  }
}

// The row's state in words, because the glyph and the label's styling are both visual, and the
// WHOLE message collapsed to one line: the visible row clamps to fit and a reader who cannot see it
// is not subject to that.
function accessibleName(steer: PendingSteer, place: SteerPlace): string {
  const steerText = oneLine(readQuoted(steer.text));
  if (steer.pending === true) {
    return `Sending, not in the agent's buffer yet: ${steerText}`;
  }
  if (steer.delivering === true) {
    return `${stateWord(steer, place)}, the agent is reading or dropping it: ${steerText}`;
  }
  if (steer.unsent === true) {
    return `${stateWord(steer, place)}: ${steerText}`;
  }
  return `${stateWord(steer, place)}, waiting for the agent: ${steerText}`;
}

/** Where an unsent steer goes, as the words after "Unread · ". */
function placeWords(place: SteerPlace): string {
  if (place === undefined) {
    return "sends next";
  }
  if (place === "next_message") {
    return "with your next message";
  }
  return lowerFirst(waitWords(place));
}

/** A state label's words: the sender of a row someone else sent, and the state after it. */
interface StateWords {
  readonly sender?: string;
  readonly rest: string;
}

function joined(w: StateWords): string {
  return `${w.sender ?? ""}${w.rest}`;
}

/** The sender gets its own element because a phone row keeps it when it drops the state word (26-dock.css). */
function setStateLabel(label: Element, w: StateWords): void {
  if (w.sender === undefined) {
    label.textContent = w.rest;
    return;
  }
  label.replaceChildren(
    el("span", { className: "steer-state-sender" }, w.sender),
    ...(w.rest === "" ? [] : [el("span", { className: "steer-state-word" }, w.rest)]),
  );
}

// stateWords is the row's state in words, and the ONE spelling of it: the label and the accessible
// name both read it. An unsent steer reads where the run order puts it.
function stateWords(steer: PendingSteer, place: SteerPlace): StateWords {
  if (steer.pending === true) {
    return { rest: "Sending" };
  }
  if (steer.delivering === true) {
    return { rest: "Delivering" };
  }
  const compacted = steer.compacted === true ? ", context compacted since" : "";
  if (steer.caller === undefined) {
    if (steer.unsent === true) {
      return {
        rest:
          place === "next_message"
            ? "With your next message"
            : `Unread \u00b7 ${placeWords(place)}`,
      };
    }
    return { rest: `Sent${compacted}` };
  }
  const sender = sentBy(steer.caller);
  if (steer.unsent === true) {
    return { sender, rest: ` \u00b7 unread \u00b7 ${placeWords(place)}` };
  }
  return { sender, rest: compacted };
}

function stateWord(steer: PendingSteer, place: SteerPlace): string {
  return joined(stateWords(steer, place));
}

function lowerFirst(word: string): string {
  return `${word.charAt(0).toLowerCase()}${word.slice(1)}`;
}

// oneLine collapses whitespace without shortening. A steer is one message however the user typed
// it, and the row is a single clamped block.
function oneLine(text: string): string {
  return text.replace(/\s+/g, " ").trim();
}

const PREVIEW_CHARS = 40;

function preview(text: string): string {
  return truncate(oneLine(readQuoted(text)), PREVIEW_CHARS);
}
