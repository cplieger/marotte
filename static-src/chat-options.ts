// The chat-options menu, and the test a row of its own has to pass: it would earn a
// prompt-row slot by changing per MESSAGE, which none of them do. Every row is built
// here; static/index.html carries an empty card. The chat strip comes first, then the
// pills the prompt row has no room for (pill-row-fit.ts), then the actions, then the
// Supervised mode and Messages between chats switches.

import { el, effect } from "@cplieger/reactive";
import { $ } from "./dom.js";
import { activeSession, isBusy, isEmptyChat, watchBusy } from "./store.js";
import { makeExpandable, collapseAll } from "./pill-expand.js";
import { iconEl } from "./icon-el.js";
import {
  compactChat,
  downloadKiroSession,
  MAX_CHAT_NAME_UNITS,
  renameChat,
  setChatMessaging,
  setSupervised,
} from "./actions/chat.js";
import { copyClipboard } from "./actions/messages.js";
import { downloadChatExport } from "./chat-export.js";
import { buildPath } from "./route-path.js";
import {
  ICON_ATTACH,
  ICON_COMPACT,
  ICON_EXPORT,
  ICON_GOAL,
  ICON_LINK,
  ICON_MERGE,
  ICON_RENAME_UI,
  ICON_SESSION,
  ICON_TANGENT,
} from "./icons.js";
import { openFilePicker } from "./files-picker.js";
import { uploadLimitHint } from "./upload-policy.js";
import { openTangentChat } from "./chat.js";
import { NO_CONVERSATION_TANGENT, tangentRefusal } from "./tangent-refusal.js";
import { mergeTangentChat } from "./tangent-merge.js";
import { movedPills, type MovablePill } from "./pill-row-fit.js";
import { modeSelect } from "./role-picker.js";
import { BUSY_NOTE, profileNote, profileSelect } from "./profile-pill.js";
import { chatMessagingOn } from "./chat-messaging.js";
import { submitLabelled } from "./submit.js";
import { compactRefusal } from "./typed-commands.js";
import { queuedCompaction } from "./run-order.js";
import * as toast from "./toast.js";
import { chatNotice } from "./notice-subject.js";
import type { Session } from "./types.js";
import { holdFields } from "./unsaved.js";

/**
 * KAS's own clamp on the goal loop's budget, mirrored: `parseGoalCommand` runs
 * `Math.min(Math.max(parseInt(n, 10), 1), 200)`. The default is NOT mirrored: an unset cap
 * omits the suffix, so KAS's parser decides.
 */
const GOAL_MAX_FLOOR = 1;
const GOAL_MAX_CEILING = 200;

let bound = false;

/** Wire the chat options pill. Idempotent; called once from app.ts. */
export function initChatOptions(): void {
  if (bound) {
    return;
  }
  bound = true;

  const pill = $.chatOptionsBtn;
  const card = $.chatOptionsCard;

  card.append(
    chatStrip(),
    movedRow({ pill: "mode", name: "Mode", select: modeSelect("chat-opt-mode") }),
    movedRow({
      pill: "profile",
      name: "Security profile",
      select: profileSelect("chat-opt-profile"),
      note: profileNote,
    }),
    attachRow(),
    goalRow(),
    tangentRow(),
    mergeRow(),
    compactRow(),
    renameRow(),
    supervisedRow(),
    messagingRow(),
  );

  makeExpandable(pill, card, { haspopup: "dialog" });
}

/** A pill the prompt row has moved here: its select under the pill's own name, shown only while the pill is away. */
function movedRow(opts: {
  pill: MovablePill;
  name: string;
  select: HTMLSelectElement;
  note?: () => string;
}): HTMLElement {
  const hint = el("span", { className: "chat-opt-hint", id: `${opts.select.id}-note` });
  opts.select.setAttribute("aria-describedby", hint.id);
  const row = el(
    "div",
    { className: "chat-opt-select-row" },
    el("label", { className: "chat-opt-name", for: opts.select.id }, opts.name),
    opts.select,
    hint,
  );
  effect(() => {
    row.classList.toggle("hidden", !movedPills.value.includes(opts.pill));
    const note = opts.note?.() ?? "";
    hint.textContent = note;
    hint.classList.toggle("hidden", note === "");
  });
  return row;
}

/** How long the Link button reads "Copied" after a copy. */
const COPIED_MS = 1500;

/**
 * The top strip: four one-shot actions on the whole chat, each a glyph plus a visible
 * caption (no tooltips on phones), the full action as its accessible name.
 */
function chatStrip(): HTMLElement {
  const strip = el("div", { className: "chat-opt-strip" });
  const button = (
    icon: string,
    caption: string,
    label: string,
    onClick: (btn: HTMLButtonElement, chatID: string, name: string) => void,
  ): HTMLButtonElement => {
    const cap = el("span", { className: "chat-opt-strip-caption" }, caption);
    const btn = el(
      "button",
      { type: "button", className: "chat-opt-strip-btn", "aria-label": label },
      el("span", { className: "chat-opt-strip-icon" }, iconEl(icon)),
      cap,
    ) as HTMLButtonElement;
    btn.addEventListener("click", () => {
      const session = activeSession.peek();
      if (session === undefined) {
        return;
      }
      onClick(btn, session.id, session.name);
    });
    strip.appendChild(btn);
    return btn;
  };
  const link = button(ICON_LINK, "Link", "Copy link to this chat", (btn, chatID) => {
    const url = location.origin + buildPath({ kind: "chat", id: chatID });
    void copyClipboard.dispatch(url, {
      silent: true,
      onSuccess: () => {
        const cap = btn.querySelector(".chat-opt-strip-caption");
        if (cap !== null) {
          cap.textContent = "Copied";
          setTimeout(() => {
            cap.textContent = "Link";
          }, COPIED_MS);
        }
      },
    });
  });
  const md = button(ICON_EXPORT, "Markdown", "Export chat as Markdown", (_b, chatID, name) => {
    collapseAll();
    downloadChatExport(chatID, name, "md");
  });
  const json = button(ICON_EXPORT, "JSON", "Export chat as JSON", (_b, chatID, name) => {
    collapseAll();
    downloadChatExport(chatID, name, "json");
  });
  const session = button(ICON_SESSION, "Session", "Download Kiro session", (_b, chatID, name) => {
    collapseAll();
    void downloadKiroSession.dispatch({ chatID, name });
  });
  effect(() => {
    const none = activeSession.value === undefined;
    for (const b of [link, md, json, session]) {
      b.disabled = none;
    }
  });
  return strip;
}

/**
 * A menu row that DOES something: glyph, name, hint. Returns the button and hint too, for
 * rows whose availability depends on chat state.
 */
function actionRow(opts: {
  icon: string;
  name: string;
  hint: string;
  onClick: (row: HTMLElement) => void;
}): { row: HTMLElement; btn: HTMLButtonElement; hint: HTMLElement } {
  const hint = el("span", { className: "chat-opt-hint" }, opts.hint);
  const btn = el(
    "button",
    { type: "button", className: "chat-opt-btn" },
    el("span", { className: "chat-opt-icon" }, iconEl(opts.icon)),
    el(
      "span",
      { className: "chat-opt-text" },
      el("span", { className: "chat-opt-name" }, opts.name),
      hint,
    ),
  ) as HTMLButtonElement;
  const row = el("div", { className: "chat-opt-entry" }, btn);
  btn.addEventListener("click", () => {
    opts.onClick(row);
  });
  return { row, btn, hint };
}

/** Collapse FIRST, so the card is not left under the picker's modal. Both calls stay SYNCHRONOUS: an
 *  `await` here would move the picker's open off the user's gesture, whose activation window a file
 *  input cannot ask for again. */
function attachRow(): HTMLElement {
  return actionRow({
    icon: ICON_ATTACH,
    name: "Attach a file",
    // The cap is stated where the choice is made, not discovered as a server 413.
    hint: `Pick a workspace file or upload one (${uploadLimitHint().toLowerCase()})`,
    onClick: () => {
      collapseAll();
      openFilePicker();
    },
  }).row;
}

/** The tangent row's hints; the disabled one names what to do next. */
const TANGENT_HINT = "Branch this conversation into a sub-chat that keeps its context";
const TANGENT_HINT_EMPTY = "Send a message first. A tangent inherits the conversation";

/** Disabled while `tangentRefusal` holds. */
function tangentRow(): HTMLElement {
  const { row, btn, hint } = actionRow({
    icon: ICON_TANGENT,
    name: "Start a tangent",
    hint: TANGENT_HINT,
    onClick: () => {
      // Re-read at CLICK time: the card outlives every chat switch. Guards the window between a
      // signal write and the effect below.
      const session = activeSession.peek();
      if (session === undefined) {
        toast.error(NO_CONVERSATION_TANGENT);
        return;
      }
      const refusal = tangentRefusal(session);
      if (refusal !== null) {
        chatNotice(session.id, refusal, "error");
        return;
      }
      collapseAll();
      // Detached: the fork mints the new chat's id and opens its sub-tab when the reply lands.
      void openTangentChat(session.id);
    },
  });

  // A projection of the ACTIVE chat, re-read on tab switch; guarded on the value because
  // `activeSession` re-derives on every chunk.
  effect(() => {
    const empty = tangentRefusal(activeSession.value) !== null;
    if (btn.disabled === empty) {
      return;
    }
    btn.disabled = empty;
    hint.textContent = empty ? TANGENT_HINT_EMPTY : TANGENT_HINT;
  });

  return row;
}

const MERGE_HINT = "Summarize this tangent and send its findings to the chat it came from";
const MERGE_HINT_BUSY = "Wait for this turn to finish, then merge";

/** Shown only on a tangent; disabled mid-turn, since the summary has to be the tangent's next
 *  answer (the server refuses a busy tangent too). */
function mergeRow(): HTMLElement {
  const { row, btn, hint } = actionRow({
    icon: ICON_MERGE,
    name: "Merge into parent chat",
    hint: MERGE_HINT,
    onClick: () => {
      // Re-read at CLICK time: the card outlives every chat switch.
      const session = activeSession.peek();
      if (session?.tangent !== true) {
        return;
      }
      if (isBusy(session.id)) {
        chatNotice(session.id, MERGE_HINT_BUSY, "error");
        return;
      }
      collapseAll();
      void mergeTangentChat(session.id);
    },
  });

  // Guarded on the values because `activeSession` re-derives on every streaming chunk.
  effect(() => {
    const session = activeSession.value;
    const shown = session?.tangent === true;
    const busy = session !== undefined && watchBusy(session.id);
    const nextHint = busy ? MERGE_HINT_BUSY : MERGE_HINT;
    if (row.classList.contains("hidden") !== !shown) {
      row.classList.toggle("hidden", !shown);
    }
    if (hint.textContent !== nextHint) {
      btn.disabled = busy;
      hint.textContent = nextHint;
    }
  });

  return row;
}

/** The compact row's hints: what a press does now, or, on a disabled variant, when the row comes back. */
const COMPACT_HINT = "Summarize the history so far to free up context";
const COMPACT_HINT_EMPTY = "Send a message first. There is no session to compact yet";
const COMPACT_HINT_BUSY = "Runs when this turn ends";
const COMPACT_HINT_RUNNING = "Compacting the context now";
const COMPACT_HINT_QUEUED = "Queued to run when this turn ends";
const COMPACT_HINT_PAUSED = "Paused by Stop until you resume the queue or send";

/**
 * Compact this chat's context (the action `/compact` dispatches), refused as `compactRefusal` refuses. Reports no
 * completion: the dock shows the compaction queued or running, and the transcript's `compaction` entry marks where it
 * landed.
 */
function compactRow(): HTMLElement {
  const { row, btn, hint } = actionRow({
    icon: ICON_COMPACT,
    name: "Compact the context",
    hint: COMPACT_HINT,
    onClick: () => {
      // Re-read at CLICK time: the card outlives every chat switch.
      const session = activeSession.peek();
      if (session === undefined) {
        toast.error("Send a message first, then compact the conversation");
        return;
      }
      const refusal = compactRefusal(session);
      if (refusal !== null) {
        chatNotice(session.id, refusal, "error");
        return;
      }
      collapseAll();
      void compactChat.dispatch({ chatID: session.id });
    },
  });

  // A projection of the ACTIVE chat, guarded on the value because `activeSession`
  // re-derives on every streaming chunk.
  effect(() => {
    const session = activeSession.value;
    const empty = isEmptyChat(session);
    const running = session?.compacting === true;
    const queued = session?.run?.entries.find(queuedCompaction);
    const busy = session !== undefined && watchBusy(session.id);
    const nextHint = empty
      ? COMPACT_HINT_EMPTY
      : queued !== undefined
        ? queued.stop_paused === true
          ? COMPACT_HINT_PAUSED
          : COMPACT_HINT_QUEUED
        : busy
          ? COMPACT_HINT_BUSY
          : running
            ? COMPACT_HINT_RUNNING
            : COMPACT_HINT;
    if (hint.textContent === nextHint) {
      return;
    }
    btn.disabled = nextHint !== COMPACT_HINT && nextHint !== COMPACT_HINT_BUSY;
    hint.textContent = nextHint;
  });

  return row;
}

/**
 * Set a goal by sending the text KAS's parser claims. With `_meta.kiro.settings.goal`
 * declared (`internal/kascap/table.go`), `session/prompt` runs `parseGoalCommand` and
 * `launchGoal` before the model. The recipe cannot be loaded by source: `launchGoal` applies
 * the cap by mutating its repeat node. The run is parented on this chat. No clear verb:
 * `/goal clear` would be a goal named "clear"; stopping is cancelling the run.
 */
function goalRow(): HTMLElement {
  return actionRow({
    icon: ICON_GOAL,
    name: "Set a goal",
    hint: "The agent iterates toward it until it reports success",
    onClick: openGoalForm,
  }).row;
}

/** Each chat's refused goals, oldest first, by chat id: the card is shared by every chat, so a refusal waits for its
 *  own chat's next open of the form rather than landing in whichever chat is active, and each open takes one. */
const refusedGoals = new Map<string, { objective: string; cap: string }[]>();

function openGoalForm(row: HTMLElement): void {
  const existing = row.querySelector(".chat-opt-form");
  if (existing !== null) {
    existing.remove();
    return;
  }
  const id = activeSession.peek()?.id ?? "";
  const refused = takeRefused(id);
  row.appendChild(refused === undefined ? goalForm() : goalForm(refused, id));
}

/** The oldest refused goal waiting for chat `id`, taken off its queue. */
function takeRefused(id: string): { objective: string; cap: string } | undefined {
  const waiting = refusedGoals.get(id) ?? [];
  const refused = waiting.shift();
  if (waiting.length === 0) {
    refusedGoals.delete(id);
  }
  return refused;
}

function keepRefused(id: string, typed: { objective: string; cap: string }): void {
  const waiting = refusedGoals.get(id) ?? [];
  waiting.push(typed);
  refusedGoals.set(id, waiting);
}

/**
 * The inline form: the objective and an optional loop cap, inline like the Workflows tab's
 * recipe inputs. `chatID` binds a form restored after a refusal to the chat it was refused in;
 * a fresh form takes the chat active at submit.
 */
function goalForm(
  initial: { objective: string; cap: string } = { objective: "", cap: "" },
  chatID?: string,
): HTMLElement {
  const description = el("input", {
    type: "text",
    className: "chat-opt-input",
    placeholder: "Make the test suite pass",
    "aria-label": "Goal",
  }) as HTMLInputElement;
  // A text field with a numeric keypad, not type="number", which would put KAS's bounds in the
  // browser's hands; owning them makes the clamp and drop real for pasted values too.
  const cap = el("input", {
    type: "text",
    className: "chat-opt-input",
    inputMode: "numeric",
    "aria-label": "Max iterations",
  }) as HTMLInputElement;
  description.value = initial.objective;
  cap.value = initial.cap;

  const form = el(
    "form",
    { className: "chat-opt-form" },
    el("label", { className: "chat-opt-input-label" }, "Goal", description),
    el("label", { className: "chat-opt-input-label" }, "Max iterations, optional", cap),
    el("button", { type: "submit", className: "btn-small" }, "Set goal"),
  );

  form.addEventListener("submit", (e: Event) => {
    e.preventDefault();
    // Resolved at SUBMIT time, never captured when the card was built: the card
    // is built once at init and outlives every chat switch.
    const id = chatID ?? activeSession.peek()?.id ?? "";
    if (id === "") {
      toast.error("Open a chat first, then set a goal in it");
      return;
    }
    const objective = description.value.trim();
    if (objective === "") {
      // A bare `/goal` returns null from parseGoalCommand and would reach the model as prose.
      chatNotice(id, "Describe the goal before setting it", "error");
      return;
    }
    if (isBusy(id)) {
      // Mid-turn Send means STEER, and `_session/steer` never reaches parseGoalCommand.
      chatNotice(id, "Wait for this turn to finish, then set the goal", "error");
      return;
    }
    const row = form.parentElement;
    const typed = { objective: description.value, cap: cap.value };
    form.remove();
    collapseAll();
    const command = goalCommand(objective, cap.value);
    // Labelled: the form wrote it, so composer history and rewind leave it out. A refused send puts the form back
    // with what the reader typed, since nothing else holds it.
    void submitLabelled(id, command, command).then((result) => {
      if (result !== "failed") {
        return;
      }
      // Queued first, so a form shown now is the oldest refusal waiting for this chat, never this newer one.
      keepRefused(id, typed);
      if (
        activeSession.peek()?.id === id &&
        row?.isConnected === true &&
        row.querySelector(".chat-opt-form") === null
      ) {
        row.appendChild(goalForm(takeRefused(id), id));
      }
    });
  });
  form.addEventListener("keydown", (e: KeyboardEvent) => {
    // Escape closes the form, not the card; the card's own Escape fires once the form is gone.
    if (e.key === "Escape") {
      e.stopPropagation();
      form.remove();
    }
  });
  holdFields("a goal", [description, cap]);
  return form;
}

/**
 * Compose exactly what `parseGoalCommand` accepts: `/\s+--max\s+(\d+)$/` against the body,
 * so the suffix is LAST and digits only; a non-integer cap is DROPPED, or it would become
 * part of the goal. An absent cap omits it.
 */
function goalCommand(objective: string, cap: string): string {
  const command = `/goal ${objective}`;
  const raw = cap.trim();
  if (raw === "") {
    return command;
  }
  const n = Number(raw);
  if (!Number.isInteger(n)) {
    return command;
  }
  const bounded = Math.min(Math.max(n, GOAL_MAX_FLOOR), GOAL_MAX_CEILING);
  return `${command} --max ${bounded}`;
}

/** The same command as the tab row's in-place field; this door exists because on a phone the strip
 *  is a closed drawer. */
function renameRow(): HTMLElement {
  return actionRow({
    icon: ICON_RENAME_UI,
    name: "Rename chat",
    hint: "Give this chat a name of your own",
    onClick: (row) => {
      const existing = row.querySelector(".chat-opt-form");
      if (existing !== null) {
        existing.remove();
        return;
      }
      row.appendChild(renameForm());
    },
  }).row;
}

function renameForm(): HTMLElement {
  const current = activeSession.peek()?.name ?? "";
  const input = el("input", {
    type: "text",
    className: "chat-opt-input",
    maxLength: MAX_CHAT_NAME_UNITS,
    value: current,
    "aria-label": "Chat name",
  }) as HTMLInputElement;
  const form = el(
    "form",
    { className: "chat-opt-form" },
    el("label", { className: "chat-opt-input-label" }, "Name", input),
    el("button", { type: "submit", className: "btn-small" }, "Rename"),
  );
  form.addEventListener("submit", (e: Event) => {
    e.preventDefault();
    const session = activeSession.peek();
    if (session === undefined) {
      toast.error("Open a chat first, then rename it");
      return;
    }
    const name = input.value.trim();
    if (name === "") {
      chatNotice(session.id, "Type a name first", "error");
      return;
    }
    form.remove();
    collapseAll();
    if (name !== session.name) {
      void renameChat.dispatch({ chatID: session.id, name });
    }
  });
  form.addEventListener("keydown", (e: KeyboardEvent) => {
    if (e.key === "Escape") {
      e.stopPropagation();
      form.remove();
    }
  });
  queueMicrotask(() => {
    input.select();
  });
  holdFields("a new chat name", [input]);
  return form;
}

/**
 * A row that SWITCHES a per-chat setting: a label wrapping a checkbox, which mirrors the ACTIVE
 * chat's recorded value (the menu is a projection, so switching tabs re-reads rather than
 * remembers). With no chat there is nothing to record on, so the visual resets. `shown` hides the row while it is
 * false; `busyHint` replaces the hint while the active chat's turn runs.
 */
function switchRow(opts: {
  id: string;
  name: string;
  hint: string;
  read: (s: Session) => boolean;
  write: (chatID: string, on: boolean) => void;
  shown?: () => boolean;
  busyHint?: string;
}): HTMLElement {
  const box = el("input", { type: "checkbox", id: opts.id }) as HTMLInputElement;
  box.addEventListener("change", () => {
    const chatID = activeSession.peek()?.id ?? "";
    if (chatID === "") {
      box.checked = false;
      return;
    }
    opts.write(chatID, box.checked);
  });
  const hint = el("span", { className: "chat-opt-hint" }, opts.hint);
  const row = el(
    "label",
    { className: "chat-opt-row", for: opts.id },
    box,
    el(
      "span",
      { className: "chat-opt-text" },
      el("span", { className: "chat-opt-name" }, opts.name),
      hint,
    ),
  );
  // Guarded on the values because `activeSession` re-derives on every streaming chunk.
  effect(() => {
    const s = activeSession.value;
    box.checked = s !== undefined && opts.read(s);
    const hidden = opts.shown?.() === false;
    if (row.classList.contains("hidden") !== hidden) {
      row.classList.toggle("hidden", hidden);
    }
    const nextHint =
      opts.busyHint !== undefined && s !== undefined && watchBusy(s.id) ? opts.busyHint : opts.hint;
    if (hint.textContent !== nextHint) {
      hint.textContent = nextHint;
    }
  });
  return row;
}

/** Supervised mode. The default for new chats lives in Settings → Permissions. */
function supervisedRow(): HTMLElement {
  return switchRow({
    id: "chat-opt-supervised",
    name: "Supervised mode",
    hint: "Review this chat's file changes at the end of each turn",
    read: (s) => s.supervised_mode === true,
    write: (chatID, enabled) => {
      void setSupervised.dispatch({ chatID, enabled });
    },
  });
}

/** The chat's own Messages between chats, shown only while Settings turns the feature on. A flip during a turn reaches
 *  the session when the turn ends. */
function messagingRow(): HTMLElement {
  return switchRow({
    id: "chat-opt-messaging",
    name: "Messages between chats",
    hint: "Let other chats message this one, and let its agent message them",
    read: (s) => s.messaging_off !== true,
    write: (chatID, enabled) => {
      void setChatMessaging.dispatch({ chatID, enabled });
    },
    shown: () => chatMessagingOn.value,
    busyHint: BUSY_NOTE,
  });
}
