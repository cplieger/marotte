// Prompt input: form submit, keydown (Enter, ↑/↓ history, Ctrl/Cmd+↑ rewind, Escape cancels a turn),
// send button, iOS viewport and caret fixes.
// send-state.ts drives three button faces: idle sends, streaming cancels, error retries; the error
// face means there is nothing to send TO, so every other failure reports through a toast and the
// turn's own divider. While a turn streams and the composer holds a send (text or a staged file), a
// pill beside Cancel sends it, because a touch Return is a new line: its first half does the
// interrupt_mode default, as Enter does, and its second the other action. With nothing to send, a
// microphone takes Send's or the pill's slot (send-faces.ts decides which face shows).

import { $, byId, maybeEl, queryEl } from "./dom.js";
import { activeSession, getActive, getActiveId } from "./store.js";
import { afterWords } from "./run-order.js";
import { payloadOf, promptTypedByReader, steerTypedByReader, turnOpenOf } from "./turns.js";
import { fixIOSViewport, refocusOnPointerPress } from "./platform.js";
import {
  ICON_SEND,
  ICON_CANCEL,
  ICON_ALERT,
  ICON_QUEUE_UI,
  ICON_MIC,
  ICON_STEER,
} from "./icons.js";
import { interruptDefault, otherInterrupt } from "./interrupt-default.js";
import { sendFaces, type Faces } from "./send-faces.js";
import { NO_DICTATION, type Dictation } from "./dictation.js";
import { isSendAct, pressOwner, type Act, type SendAct } from "./send-press.js";
import { iconEl } from "./icon-el.js";
import { spinnerEl } from "./spinner.js";
import { collapseAll } from "./pill-expand.js";
import {
  composerText,
  isSendable,
  onComposerWrite,
  recallComposerValue,
  setComposerValue,
  syncComposerText,
} from "./composer-value.js";
import { touchComposer, wireTouchComposer } from "./composer-touch.js";
import { flushComposerDraft, restoreRefusedEdit } from "./composer-state.js";
import { continueList } from "./list-continue.js";
import { applyEdit } from "./text-edit.js";
import { sigChanged } from "./paint-sig.js";
import { computed, effect, el, signal, touch, type ReadonlySignal } from "@cplieger/reactive";
import type { InterruptMode, SendVerb } from "./wire/types.gen.js";

/** What a plain send naming steer does now, from the server's run order (`RunView.send`). */
const sendVerb = computed<SendVerb>(() => activeSession.value?.run?.send ?? "prompt");

/** A Bot draft's setup is its view, so its composer stays off until Create bot starts the Bot. */
const botDraft = computed(() => activeSession.value?.bot?.state === "draft");
const BOT_DRAFT_PLACEHOLDER = "Create the Bot to send it a message";

/** How long a message queued now would wait, in the dock's words, so the two agree. */
const queueWait = computed(() => {
  const wait = activeSession.value?.run?.next_wait;
  return wait === undefined ? "the next turn" : afterWords(wait);
});

/** The placeholder names what Send will do with the text. */
function placeholderFor(verb: SendVerb, wait: string): string {
  switch (verb) {
    case "prompt":
      return "Message Kiro…";
    case "steer":
      return "Steer the agent mid-turn…";
    case "queue":
      return `Queue a follow-up for after ${wait}…`;
  }
}

/** The mid-turn pill's faces per verb. The word is a word of the name (WCAG 2.5.3). */
const MIDTURN_FACE: Record<
  SendVerb,
  { label: string; name: (wait: string) => string; icon: string }
> = {
  prompt: { label: "Send", name: () => "Send", icon: ICON_SEND },
  steer: { label: "Steer", name: () => "Steer the running turn", icon: ICON_STEER },
  queue: { label: "Queue", name: (wait) => `Queue for after ${wait}`, icon: ICON_QUEUE_UI },
};

/** The second half's name, which it shows as the glyph alone. */
const INSTEAD: Record<InterruptMode, string> = { steer: "Steer instead", queue: "Queue instead" };

/** What the pill's halves do: the first follows the default, the second is the other action, or null where only
 *  one can go. Beside a steerable turn a staged file queues, since a labelled send never steers. */
function midTurnVerbs(staged: boolean): { main: SendVerb; alt: InterruptMode | null } {
  const verb = sendVerb.peek();
  if (verb !== "steer") {
    return { main: verb, alt: null };
  }
  if (staged) {
    return { main: "queue", alt: null };
  }
  const mode = interruptDefault.peek();
  return { main: mode, alt: otherInterrupt(mode) };
}

/** The mode a send of `verb` names: a prompt names the default, for a turn that opens before it lands. */
function modeOf(verb: SendVerb): InterruptMode {
  return verb === "prompt" ? interruptDefault.peek() : verb;
}

/** Appended to a retryable error's tooltip. A fixed suffix rather than a test against the reason's
 *  wording, which is upstream prose. */
const RETRY_HINT = "Send again to retry.";

/** The error face's word where no send can clear the refusal. */
const NOT_SENT_LABEL = "Not sent";

/** Sends the text naming what it does beside a running turn; a send that answers later returns its
 *  result, and the composer holds the text, read-only, until then. */
type Submit = (text: string, mode: InterruptMode) => Promise<unknown> | undefined;
type Cancel = () => void;
type EditLast = () => void;
type Staged = ReadonlySignal<boolean>;

/** `retry` says whether sending again can clear the error. */
export type SendState =
  { kind: "idle" } | { kind: "streaming" } | { kind: "error"; reason: string; retry: boolean };

type SendKind = SendState["kind"];

const STATE_ICON: Record<SendKind, string> = {
  idle: ICON_SEND,
  streaming: ICON_CANCEL,
  error: ICON_ALERT,
};

/** The face's word, shown beside the glyph where the row has room. Each is a word of the
 *  state's accessible name, so the visible label stays inside it (WCAG 2.5.3). */
const STATE_LABEL: Record<SendKind, string> = {
  idle: "Send",
  streaming: "Cancel",
  error: "Retry",
};

const DEFAULT_TOOLTIP: Record<Exclude<SendKind, "error">, string> = {
  idle: "Send",
  streaming: "Cancel this turn",
};

/** Doubles as the dedupe key: two errors differing only in reason or retry are different states. */
function reasonOf(s: SendState): string {
  return s.kind === "error" ? `${s.reason}\u0000${String(s.retry)}` : "";
}

/** The visible word and the tooltip of `s`'s face. */
function faceOf(s: SendState): { label: string; tooltip: string } {
  if (s.kind !== "error") {
    return { label: STATE_LABEL[s.kind], tooltip: DEFAULT_TOOLTIP[s.kind] };
  }
  const reason = /[.!?…]$/.test(s.reason) ? s.reason : `${s.reason}.`;
  return s.retry
    ? { label: STATE_LABEL.error, tooltip: `${reason} ${RETRY_HINT}` }
    : { label: NOT_SENT_LABEL, tooltip: reason };
}

/** Two actions, not a toggle: the listening face names what a press does ("Stop dictation"), so it carries no
 *  `aria-pressed` (APG Button: a toggle's name never changes). The label reserves the other word's width, so the
 *  slot keeps one footprint across the two faces. */
function paintDictate(btn: HTMLButtonElement, listening: boolean): void {
  const [word, other, name] = listening
    ? ["Stop", "Dictate", "Stop dictation"]
    : ["Dictate", "Stop", "Dictate"];
  btn.replaceChildren(
    el("span", { className: "send-btn-label", "data-reserve": other }, el("span", {}, word)),
    iconEl(listening ? ICON_CANCEL : ICON_MIC),
  );
  btn.setAttribute("aria-label", name);
  btn.setAttribute("data-tooltip", name);
  btn.classList.toggle("dictating", listening);
  btn.type = "button";
}

function clearDictate(btn: HTMLButtonElement): void {
  btn.classList.remove("dictating");
}

let initialized = false;

/** How long after `compositionend` an Enter is still the IME's commit key rather than a send.
 *  Several IMEs deliver that Enter just AFTER composition ended, with `isComposing` false and no
 *  keyCode 229, so no other leg covers it. */
const IME_TAIL_MS = 50;

/** One recallable input: the reader's prompt or steer text, keyed by its turn and entry so a walk keeps its place
 *  however the list moves. */
interface Recalled {
  key: string;
  text: string;
}

class PromptInputController {
  /** The key of the entry the walk shows, undefined when not walking. */
  private at: string | undefined;
  private draft = "";
  /** Counts the box's edits, so an older-page walk the reader typed over since it started stops. */
  private edits = 0;
  /** Advanced by Escape and every walk reset (exitCycling, a chat switch included), so an older-page fetch pending
   *  across one fills nothing. */
  private paging = 0;
  private lastActiveID = "";

  // IME composition state; `imeTimer` holds `composing` true for the tail.
  private composing = false;
  private imeTimer: ReturnType<typeof setTimeout> | undefined;

  private state: SendState = { kind: "idle" };
  private onCancel: Cancel = () => undefined;
  private onSubmit: Submit = () => undefined;
  private onEditLast: EditLast = () => undefined;
  private staged: Staged = signal(false);
  private dictation: Dictation = NO_DICTATION;
  private midTurnGroup: HTMLElement | null = null;
  private midTurn: HTMLButtonElement | null = null;
  private midTurnAlt: HTMLButtonElement | null = null;
  /** The `pointerType` of the last pointer press on a slot button. */
  private pressPointer = "";
  /** Whether the press that last started or stopped dictation was a finger's; focusAfterDictation then never focuses
   *  the box. */
  private fingerDictation = false;
  private readonly press = pressOwner((btn) => this.actOf(btn));
  /** Each chat whose send is in flight, by the token of that send. */
  private readonly held = new Map<string, object>();

  /** Send whatever is in the composer. THE send path: the form's submit handler, Enter, the
   *  mid-turn pill and the keyboard shortcut all call this, and the server's run order decides
   *  where the prompt goes; `mode` is what it does beside a running turn, the pill's first half
   *  unless a press named the other. Neither of the two ways of going through the form works. */
  sendComposer(mode: InterruptMode = this.enterMode()): void {
    const raw = $.promptInput.value;
    const text = raw.trim();
    if (botDraft.peek() || this.heldHere() || !isSendable(text, this.staged.peek())) {
      return;
    }
    // Before the box clears, so no late words refill it.
    this.dictation.drop();
    this.exitCycling();
    const chatID = getActiveId();
    const sending = this.onSubmit(text, mode);
    if (sending === undefined) {
      setComposerValue("");
      return;
    }
    this.holdForSend(chatID, raw, sending);
  }

  /** The send is in flight: the text stays, read-only, and the Send button shows it pending. The
   *  answer clears it in the render that applies the answer's `run`; a refusal leaves it there. */
  private holdForSend(chatID: string, raw: string, sending: Promise<unknown>): void {
    const token = {};
    this.held.set(chatID, token);
    this.applyHeld();
    void sending.then(
      (result) => {
        this.releaseHeld(chatID, token);
        if (result === "held" || result === "failed") {
          return;
        }
        if (getActiveId() === chatID && $.promptInput.value === raw) {
          setComposerValue("");
          // Saved now, behind any save of the sent text still in flight, so the record never ends on it.
          flushComposerDraft();
          return;
        }
        // The reader moved to another chat: the sent chat's saved draft goes, unless typed over.
        restoreRefusedEdit(chatID, raw, "");
      },
      () => {
        this.releaseHeld(chatID, token);
      },
    );
  }

  private releaseHeld(chatID: string, token: object): void {
    if (this.held.get(chatID) === token) {
      this.held.delete(chatID);
      this.applyHeld();
    }
  }

  /** What Enter does: the pill's first half. */
  private enterMode(): InterruptMode {
    return modeOf(midTurnVerbs(this.staged.peek()).main);
  }

  /** Whether the active chat's send is in flight. */
  private heldHere(): boolean {
    return this.held.has(getActiveId());
  }

  /** Read-only and pending only on the chat whose send is in flight. */
  private applyHeld(): void {
    const on = this.heldHere();
    if ($.promptInput.readOnly === on) {
      return;
    }
    $.promptInput.readOnly = on;
    this.applyButtonState();
  }

  private exitCycling(): void {
    this.at = undefined;
    this.draft = "";
    this.paging++;
  }

  /** ONE method for both keys that end cycling (Escape, ArrowDown off the newest prompt), because
   *  exitCycling() zeroes `draft`: read after the exit it is "". */
  private restoreDraft(): void {
    const saved = this.draft;
    this.exitCycling();
    recallComposerValue(saved);
  }

  /** Whether this keystroke belongs to an IME composition, so Enter must reach the browser and
   *  commit the candidate instead of sending. Three legs, each covering a case the others miss: */
  private isComposing(e: KeyboardEvent): boolean {
    // eslint-disable-next-line @typescript-eslint/no-deprecated -- keyCode 229 is the whole reason to port this guard: the IME's commit Enter reports it when isComposing is already false.
    return this.composing || e.isComposing || e.keyCode === 229;
  }

  /** Some Android IMEs never deliver compositionend when the field loses focus mid-candidate, which
   *  would leave Enter dead for the rest of the page's life. */
  private resetIME(): void {
    clearTimeout(this.imeTimer);
    this.imeTimer = undefined;
    this.composing = false;
  }

  /** What the reader typed into THIS composer, newest first: each turn's prompt plus their own
   *  steers into it, never a workflow's, an API caller's or marotte's words. A turn's steers come
   *  after its prompt, so walking backwards keeps the list in position order. */
  private userPrompts(): Recalled[] {
    const s = getActive();
    if (s === undefined) {
      return [];
    }
    const out: Recalled[] = [];
    for (let i = s.turn_order.length - 1; i >= 0; i--) {
      const turnID = s.turn_order[i];
      const t = turnID === undefined ? undefined : s.turns.get(turnID);
      if (t === undefined) {
        continue;
      }
      for (let j = t.entries.length - 1; j >= 0; j--) {
        const e = t.entries[j];
        const steer = e === undefined ? undefined : payloadOf(e, "steer");
        const steerParts = steer?.origin === "user" ? (steer.parts ?? []) : [];
        if (e !== undefined && steerParts.length > 0) {
          // A batch read: each steer the reader typed, never the joined text.
          for (let k = steerParts.length - 1; k >= 0; k--) {
            const part = steerParts[k];
            if (part?.typed === true && part.text !== "") {
              out.push({
                key: `${turnID ?? ""}/${e.id}#${String(e.seq)}/part-${String(k)}`,
                text: part.text,
              });
            }
          }
        } else if (e !== undefined && steerTypedByReader(steer) && steer.text !== "") {
          // By row, not id: a legacy log can hold one steer id twice in a turn.
          out.push({ key: `${turnID ?? ""}/${e.id}#${String(e.seq)}`, text: steer.text });
        }
      }
      const prompt = turnOpenOf(t)?.prompt;
      const parts = prompt?.parts ?? [];
      if (parts.length > 0) {
        // A prompt carrying unread steers: each steer the reader typed, never the joined text.
        for (let j = parts.length - 1; j >= 0; j--) {
          const part = parts[j];
          if (part?.typed === true && part.text !== "") {
            out.push({ key: `${turnID ?? ""}/part-${String(j)}`, text: part.text });
          }
        }
      } else if (promptTypedByReader(prompt) && prompt.text !== "") {
        out.push({ key: `${turnID ?? ""}/`, text: prompt.text });
      }
    }
    return out;
  }

  /** Steps history one entry older; false at the oldest loaded entry. `shown` is the box's value, kept as the
   *  draft when the walk starts. */
  private recallOlder(shown: string): boolean {
    const prompts = this.userPrompts();
    const next = this.at === undefined ? 0 : prompts.findIndex((p) => p.key === this.at) + 1;
    const to = next > 0 || this.at === undefined ? prompts[next] : undefined;
    if (to === undefined) {
      return false;
    }
    if (this.at === undefined) {
      this.draft = shown;
    }
    this.at = to.key;
    recallComposerValue(to.text);
    return true;
  }

  /** Steps history one entry newer, or back to the draft from the newest; nothing when not walking. */
  private recallNewer(): void {
    if (this.at === undefined) {
      return;
    }
    const prompts = this.userPrompts();
    const to = prompts[prompts.findIndex((p) => p.key === this.at) - 1];
    if (to === undefined) {
      this.restoreDraft();
      return;
    }
    this.at = to.key;
    recallComposerValue(to.text);
  }

  /** Loads older pages until one holds an older entry of the reader's, then steps to it. Stops at the end of
   *  history, a page that moved nothing (a failed read says so), or once the chat changed, the reader edited the
   *  box, or Escape or a walk reset (`paging`) came under the fetch. */
  private async pageForOlder(shown: string): Promise<void> {
    const chatID = getActiveId();
    const edits = this.edits;
    const paging = this.paging;
    // Lazy: store-load reaches the action framework, which the composer's own graph does not load.
    const { loadOlderTurns } = await import("./store-load.js");
    for (;;) {
      const moved = await loadOlderTurns(chatID);
      if (
        getActiveId() !== chatID ||
        this.edits !== edits ||
        this.paging !== paging ||
        $.promptInput.value !== shown
      ) {
        return;
      }
      if (!moved) {
        if (getActive()?.has_more === true) {
          const { chatNotice } = await import("./notice-subject.js");
          chatNotice(chatID, "Older messages could not be loaded", "error");
        }
        return;
      }
      if (this.recallOlder(shown) || getActive()?.has_more !== true) {
        return;
      }
    }
  }

  private cursorOnFirstLine(el: HTMLTextAreaElement): boolean {
    const pos = el.selectionStart;
    if (pos !== el.selectionEnd) {
      return false;
    }
    return !el.value.slice(0, pos).includes("\n");
  }

  private cursorOnLastLine(el: HTMLTextAreaElement): boolean {
    const pos = el.selectionStart;
    if (pos !== el.selectionEnd) {
      return false;
    }
    return !el.value.slice(pos).includes("\n");
  }

  /** `hidden`, not opacity, so a hidden half leaves the tab order and the accessibility tree. */
  private applyMidTurnSend(): void {
    const group = this.midTurnGroup;
    const btn = this.midTurn;
    const alt = this.midTurnAlt;
    if (group === null || btn === null || alt === null) {
      return;
    }
    const side = this.faces().side;
    if (side === "hidden") {
      // Its own send or the turn's end hides it under a keyboard user, who keeps their place in
      // the composer rather than falling to <body>. A tap's focus is left to the platform.
      const keyboard =
        (!btn.hidden && btn.matches(":focus-visible")) ||
        (!alt.hidden && alt.matches(":focus-visible"));
      group.hidden = true;
      btn.hidden = true;
      alt.hidden = true;
      group.classList.remove("send-split-both");
      if (keyboard) {
        $.promptInput.focus();
      }
      return;
    }
    group.hidden = false;
    btn.hidden = false;
    const verbs = midTurnVerbs(this.staged.peek());
    const other = side === "dictate" ? null : verbs.alt;
    // Before the main half's paint, so a hidden half never holds focus while the other repaints.
    this.paintMidTurnAlt(alt, other);
    group.classList.toggle("send-split-both", other !== null);
    const pressed = this.dictation.listening.peek();
    const face = MIDTURN_FACE[verbs.main];
    const name = face.name(queueWait.peek());
    const parts = side === "dictate" ? [side, String(pressed)] : [side, face.label, name];
    if (!sigChanged(btn, parts)) {
      return;
    }
    if (side === "dictate") {
      paintDictate(btn, pressed);
      return;
    }
    clearDictate(btn);
    btn.replaceChildren(el("span", { className: "send-btn-label" }, face.label), iconEl(face.icon));
    btn.setAttribute("data-tooltip", name);
    btn.setAttribute("aria-label", name);
  }

  /** The pill's second half: the other action as a glyph, named by its tooltip; hidden where only one can go. */
  private paintMidTurnAlt(alt: HTMLButtonElement, other: InterruptMode | null): void {
    if (other === null) {
      if (!alt.hidden && alt.matches(":focus-visible")) {
        this.midTurn?.focus();
      }
      alt.hidden = true;
      return;
    }
    alt.hidden = false;
    if (!sigChanged(alt, [other])) {
      return;
    }
    alt.replaceChildren(iconEl(MIDTURN_FACE[other].icon));
    alt.setAttribute("data-tooltip", INSTEAD[other]);
    alt.setAttribute("aria-label", INSTEAD[other]);
  }

  private faces(): Faces {
    return sendFaces({
      turn: this.state.kind,
      text: composerText.peek(),
      staged: this.staged.peek(),
      canDictate: this.dictation.ready.peek(),
      dictating: this.dictation.listening.peek(),
    });
  }

  /** What a press on `btn` would do on the face it shows now. */
  private actOf(btn: HTMLButtonElement): Act {
    const f = this.faces();
    if (btn === this.midTurnAlt) {
      return midTurnVerbs(this.staged.peek()).alt ?? "send";
    }
    if (btn === this.midTurn && f.side === "send") {
      const main = midTurnVerbs(this.staged.peek()).main;
      return main === "prompt" ? "send" : main;
    }
    const face = btn === this.midTurn ? f.side : f.main;
    switch (face) {
      case "dictate":
        return this.dictation.listening.peek() ? "stop" : "start";
      case "cancel":
        return "cancel";
      case "send":
      case "retry":
      case "hidden":
        return "send";
    }
  }

  /** A click from a touch or pen press; a key's click has detail 0. */
  private byFinger(e: MouseEvent): boolean {
    return e.detail > 0 && (this.pressPointer === "touch" || this.pressPointer === "pen");
  }

  /** The slot button `t` is, or null. */
  private slotOf(t: EventTarget | null): HTMLButtonElement | null {
    return t === $.sendBtn || t === this.midTurn || t === this.midTurnAlt
      ? (t as HTMLButtonElement)
      : null;
  }

  /** Every press listener below only feeds `press`, the one owner of a press; the buttons' keydown runs Escape. */
  private wirePresses(buttons: readonly HTMLButtonElement[]): void {
    for (const on of buttons) {
      on.addEventListener("pointerdown", (e: PointerEvent) => {
        this.pressPointer = e.pointerType;
        this.press({ k: "pointerdown", on, e });
      });
      for (const k of ["lostpointercapture", "pointercancel"] as const) {
        on.addEventListener(k, () => {
          this.press({ k });
        });
      }
      on.addEventListener("contextmenu", (e: MouseEvent) => {
        this.press({ k: "contextmenu", e });
      });
      on.addEventListener("blur", () => {
        this.press({ k: "blur" });
      });
      on.addEventListener("keydown", (e: KeyboardEvent) => {
        this.escapeStops(e);
      });
    }
    // On the document: a release dragged off the button never reaches it, and a key press's repeats and up follow
    // focus wherever its click moved it, ahead of the box's own listener.
    document.addEventListener(
      "pointerup",
      (e: PointerEvent) => {
        this.press({ k: "pointerup", e });
      },
      true,
    );
    document.addEventListener(
      "keydown",
      (e: KeyboardEvent) => {
        this.press({ k: "keydown", on: this.slotOf(e.target), e });
      },
      true,
    );
    document.addEventListener(
      "keyup",
      (e: KeyboardEvent) => {
        this.press({ k: "keyup", e });
      },
      true,
    );
    window.addEventListener("blur", () => {
      this.press({ k: "windowblur" });
    });
  }

  /** A session's end puts focus in the box from a slot button, whose face may now send or steer on the reader's next
   *  Space, or from nowhere; focus the reader moved elsewhere on the page stays there. After a finger's start or stop
   *  it only takes focus off a slot button, since focusing the box would raise the keyboard. */
  private focusAfterDictation(): void {
    const at = document.activeElement;
    if (this.fingerDictation) {
      if (this.slotOf(at) !== null) {
        (at as HTMLElement).blur();
      }
      return;
    }
    if (at === null || at === document.body || this.slotOf(at) !== null) {
      $.promptInput.focus();
    }
  }

  /** Escape leaves dictation ahead of Cancel as a keyboard's stop, so a keyboard reader keeps the turn and focus. */
  private escapeStops(e: KeyboardEvent): boolean {
    if (
      e.key !== "Escape" ||
      e.shiftKey ||
      e.altKey ||
      e.ctrlKey ||
      e.metaKey ||
      !this.dictation.listening.peek() ||
      escapeOwnerOpen()
    ) {
      return false;
    }
    e.preventDefault();
    e.stopPropagation();
    this.fingerDictation = false;
    this.dictation.toggle();
    return true;
  }

  /** `start` and `stop` do nothing once the session is already in that state, so a run's later clicks cannot
   *  undo its first. */
  private perform(act: Exclude<Act, SendAct>, finger: boolean): void {
    const listening = this.dictation.listening.peek();
    switch (act) {
      case "cancel":
        if (this.state.kind === "streaming") {
          this.onCancel();
        }
        // A press can take focus off the box, and a keyboard or mouse session's words land only in the focused box.
        if (listening && !this.fingerDictation) {
          $.promptInput.focus();
        }
        return;
      case "start":
      case "stop":
        if (listening === (act === "stop")) {
          this.fingerDictation = finger;
          this.dictation.toggle({ finger });
        }
        return;
    }
  }

  /** Both buttons' faces only: the input effect runs this on every keystroke. */
  private applyFaces(): void {
    this.paintMain();
    this.applyMidTurnSend();
  }

  private paintMain(): void {
    const k = this.state.kind;
    const reason = reasonOf(this.state);
    const held = this.heldHere();
    const main = this.faces().main;
    const pressed = this.dictation.listening.peek();
    const parts = main === "dictate" ? [main, String(pressed)] : [main, reason, String(held)];
    if (!sigChanged($.sendBtn, parts)) {
      return;
    }
    if (main === "dictate") {
      paintDictate($.sendBtn, pressed);
      $.sendBtn.removeAttribute("aria-busy");
      $.sendBtn.classList.remove("streaming", "failed");
      return;
    }
    clearDictate($.sendBtn);
    const face = faceOf(this.state);
    $.sendBtn.replaceChildren(
      el("span", { className: "send-btn-label" }, face.label),
      held ? spinnerEl("spinner-sm") : iconEl(STATE_ICON[k]),
    );
    if (held) {
      $.sendBtn.setAttribute("aria-busy", "true");
    } else {
      $.sendBtn.removeAttribute("aria-busy");
    }
    const { label, tooltip } = face;
    $.sendBtn.setAttribute("data-tooltip", k === "streaming" ? `${tooltip} (Esc)` : tooltip);
    // The visible word stays inside the accessible name (WCAG 2.5.3).
    $.sendBtn.setAttribute(
      "aria-label",
      tooltip.toLowerCase().includes(label.toLowerCase()) ? tooltip : `${label}. ${tooltip}`,
    );
    $.sendBtn.classList.toggle("streaming", k === "streaming");
    $.sendBtn.classList.toggle("failed", k === "error");

    // type=button while streaming keeps a Cancel click out of the form, while Enter still sends.
    $.sendBtn.type = k === "streaming" ? "button" : "submit";
  }

  private applyButtonState(): void {
    this.paintMain();
    // Written on every paint, so nothing but a Bot draft can leave the composer off.
    const off = botDraft.peek();
    $.sendBtn.disabled = off;
    $.promptInput.disabled = off;
    $.promptInput.placeholder = off
      ? BOT_DRAFT_PLACEHOLDER
      : placeholderFor(midTurnVerbs(this.staged.peek()).main, queueWait.peek());
    this.applyMidTurnSend();
  }

  setSendState(next: SendState): void {
    if (this.state.kind === next.kind && reasonOf(this.state) === reasonOf(next)) {
      return;
    }
    this.state = next;
    if (next.kind === "error") {
      this.dictation.stop();
    }
    this.applyButtonState();
  }

  init(
    onSubmit: Submit,
    onCancel: Cancel,
    staged: Staged,
    onEditLast: EditLast,
    dictation: Dictation,
  ): void {
    if (initialized) {
      return;
    }
    initialized = true;

    const form = $.promptForm;
    const input = $.promptInput;

    this.onCancel = onCancel;
    this.onSubmit = onSubmit;
    this.onEditLast = onEditLast;
    this.staged = staged;
    this.dictation = dictation;
    onComposerWrite(() => {
      dictation.drop();
    });
    const midTurn = byId<HTMLButtonElement>("midturn-send-btn");
    const midTurnAlt = byId<HTMLButtonElement>("midturn-alt-btn");
    this.midTurnGroup = byId("midturn-send");
    this.midTurn = midTurn;
    this.midTurnAlt = midTurnAlt;
    this.wirePresses([$.sendBtn, midTurn, midTurnAlt]);
    $.sendBtn.addEventListener("click", (e: MouseEvent) => {
      const act = this.press({ k: "click", on: $.sendBtn, e });
      if (act !== null && isSendAct(act)) {
        // A face painted since the press (Dictate, Cancel) is type=button, so the form would not submit.
        if ($.sendBtn.type !== "submit") {
          e.preventDefault();
          this.sendComposer();
        }
        return;
      }
      e.preventDefault();
      e.stopPropagation();
      if (act !== null) {
        this.perform(act, this.byFinger(e));
      }
    });
    for (const half of [midTurn, midTurnAlt]) {
      half.addEventListener("click", (e: MouseEvent) => {
        const act = this.press({ k: "click", on: half, e });
        if (act === null) {
          return;
        }
        if (!isSendAct(act)) {
          this.perform(act, this.byFinger(e));
        } else if (act === "send") {
          this.sendComposer();
        } else {
          this.sendComposer(act);
        }
      });
    }

    syncComposerText();
    // Follows the active chat's run order and the instance's default; setSendState() paints the
    // other input directly, because `state` is not a signal.
    effect(() => {
      touch(sendVerb);
      touch(queueWait);
      touch(botDraft);
      touch(interruptDefault);
      touch(staged);
      this.applyButtonState();
    });
    effect(() => {
      touch(activeSession);
      this.applyHeld();
    });
    // A switch of the active chat abandons any older page Up is waiting on, though no key reached the composer: a
    // switch away and back leaves the chat id as it was, so only this count tells pageForOlder the walk is over.
    let walkedChat = getActiveId();
    effect(() => {
      const id = activeSession.value?.id ?? "";
      if (id !== walkedChat) {
        walkedChat = id;
        this.paging++;
      }
    });
    effect(() => {
      touch(composerText);
      touch(staged);
      touch(dictation.ready);
      touch(dictation.listening);
      this.applyFaces();
    });
    let listened = false;
    effect(() => {
      const listening = dictation.listening.value;
      if (listened && !listening) {
        this.focusAfterDictation();
      }
      listened = listening;
    });

    form.addEventListener("submit", (e: Event) => {
      e.preventDefault();
      this.sendComposer();
    });

    // compositionstart clears any pending tail, so back-to-back compositions cannot have a stale
    // timer flip the flag false mid-candidate.
    input.addEventListener("compositionstart", () => {
      clearTimeout(this.imeTimer);
      this.imeTimer = undefined;
      this.composing = true;
    });
    input.addEventListener("compositionend", () => {
      this.composing = true;
      clearTimeout(this.imeTimer);
      this.imeTimer = setTimeout(() => {
        this.composing = false;
        this.imeTimer = undefined;
      }, IME_TAIL_MS);
    });

    input.addEventListener("keydown", (e: KeyboardEvent) => {
      if (getActiveId() !== this.lastActiveID) {
        this.lastActiveID = getActiveId();
        this.exitCycling();
      }

      // Read before Escape's reset: a key the IME owns writes nothing, so no history, list or Send.
      const composing = this.isComposing(e);
      // Ahead of the cycling branch, which is guarded on `at !== undefined`. The reset claims nothing, so
      // an Escape the arms below leave alone still reaches an open card.
      if (e.key === "Escape") {
        this.resetIME();
        this.paging++;
      }
      if (composing) {
        return;
      }

      if (
        e.key === "Enter" &&
        e.shiftKey &&
        !e.ctrlKey &&
        !e.metaKey &&
        !e.altKey &&
        !menuOpen(input) &&
        input.selectionStart === input.selectionEnd
      ) {
        const edit = continueList(input.value, input.selectionStart);
        if (edit !== null) {
          e.preventDefault();
          applyEdit(input, edit);
        }
        return;
      }

      if (e.key === "Enter" && !e.shiftKey && !e.ctrlKey) {
        // Under a finger Return is a new line; Cmd+Enter still sends through keys.ts.
        if (!e.metaKey && touchComposer()) {
          return;
        }
        e.preventDefault();
        this.sendComposer();
        return;
      }

      // Only from an empty box: with text, the chord is the browser's caret move.
      if (
        e.key === "ArrowUp" &&
        (e.ctrlKey || e.metaKey) &&
        !e.shiftKey &&
        !e.altKey &&
        !menuOpen(input) &&
        input.value.trim() === ""
      ) {
        e.preventDefault();
        this.onEditLast();
        return;
      }

      const bare = !e.shiftKey && !e.altKey && !e.ctrlKey && !e.metaKey;

      if (e.key === "ArrowUp" && bare && this.cursorOnFirstLine(input)) {
        if (this.recallOlder(input.value)) {
          e.preventDefault();
        } else if (getActive()?.has_more === true) {
          e.preventDefault();
          void this.pageForOlder(input.value);
        }
        return;
      }

      if (e.key === "ArrowDown" && bare && this.cursorOnLastLine(input) && this.at !== undefined) {
        e.preventDefault();
        this.recallNewer();
        return;
      }

      if (e.key === "Escape" && this.at !== undefined) {
        e.preventDefault();
        e.stopPropagation();
        this.restoreDraft();
        return;
      }

      if (this.escapeStops(e)) {
        return;
      }

      // The Cancel face's own action, and the last claimant of Escape here. Spent whole, so a
      // toast survives the press; a repeat does nothing, so a held Escape that closed a card or
      // left recall never cancels.
      if (e.key === "Escape" && bare && this.state.kind === "streaming" && !escapeOwnerOpen()) {
        e.preventDefault();
        e.stopPropagation();
        if (!e.repeat) {
          this.onCancel();
        }
        return;
      }
    });

    input.addEventListener("input", () => {
      this.edits++;
      syncComposerText();
      if (this.at !== undefined) {
        this.exitCycling();
      }
    });
    input.addEventListener("focus", () => {
      syncEnterHint(input);
      collapseAll();
    });
    syncEnterHint(input);
    wireTouchComposer(input, () => menuOpen(input));
    // The draft layer keeps its own blur listener for its own concern.
    input.addEventListener("blur", () => {
      this.resetIME();
    });

    fixIOSViewport(input);
    refocusOnPointerPress(input);
  }
}

/** Whether the popup this box names in `aria-controls` (the `/` and `#` menu) is open; that menu
 *  owns Enter while it is. Read off the element, because importing slash-menu.ts here would
 *  close an import cycle. */
function menuOpen(el: HTMLTextAreaElement): boolean {
  const id = el.getAttribute("aria-controls");
  const menu = id === null ? null : maybeEl(id);
  return menu !== null && !menu.hidden;
}

/** Whether a surface that closes on Escape is open. Each closes from its own document listener
 *  without stopping the key, so it runs after the composer and must be asked. `is-open` is
 *  the open-state class of legacy-ui's popup and popover. */
function escapeOwnerOpen(): boolean {
  return queryEl(".uip-popup.is-open, .uip-popover.is-open, .turn-actions-more[open]") !== null;
}

/** The touch keyboard's Return label follows what Return does. */
function syncEnterHint(el: HTMLTextAreaElement): void {
  el.enterKeyHint = touchComposer() ? "enter" : "send";
}

const instance = new PromptInputController();

/** Called by send-state.ts whenever inputs change. */
export function setSendState(next: SendState): void {
  instance.setSendState(next);
}

/** `staged` tracks the pill row for `isSendable`. It is injected because importing
 *  attachments.ts here would close an import cycle. `onEditLast` answers Ctrl/Cmd+Up in an empty
 *  composer. Without `dictation`, Send never becomes the microphone. */
export function initPromptInput(
  onSubmit: Submit,
  onCancel: Cancel,
  staged: Staged = signal(false),
  onEditLast: EditLast = () => undefined,
  dictation: Dictation = NO_DICTATION,
): void {
  instance.init(onSubmit, onCancel, staged, onEditLast, dictation);
}

/** Send the composer's contents: the keyboard shortcut's entry point, and the same path Enter
 *  and the send button take. */
export function sendComposer(): void {
  instance.sendComposer();
}
