// Per-setting save indicators: a spinner while a write is in flight, then a tick or a cross, in a
// slot next to the setting's own label.

import { ICON_SAVE_OK, ICON_SAVE_FAIL } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { spinnerEl } from "./spinner.js";
import { queryAll } from "./dom.js";

/** The slot token for the global-instructions textarea. Not an AppSettings key — that content is
 *  its own PUT /api/steering — so it is named here. */
export const STEERING_SAVE_KEY = "steering";

/** One key, or the set a single write carried. */
type SaveKeys = string | readonly string[];

/** How long a settled face stays before it fades. The error holds longer because it is the one a
 *  user has to notice. */
const SAVED_HOLD_MS = 1200;
const ERROR_HOLD_MS = 2400;
/** Matches `.settings-save-status`'s opacity transition in 17-settings.css; the element is
 *  hidden once the fade it starts has finished. */
const FADE_MS = 400;
/** A success arriving on an error's heels waits this long, so a retry does not blink the ✗ away
 *  before it was read. */
const MIN_ERROR_DISPLAY_MS = 1500;
/** How long a slot revealed from hidden stays empty before its words land: a live region that enters the
 *  accessibility tree already holding text can go unannounced, so it is shown empty first. */
const ANNOUNCE_DELAY_MS = 100;

interface SlotState {
  fadeTimer: ReturnType<typeof setTimeout> | undefined;
  hideTimer: ReturnType<typeof setTimeout> | undefined;
  pendingSuccessTimer: ReturnType<typeof setTimeout> | undefined;
  /** The pending write of a paint's words, while the slot is too newly revealed to announce them. */
  wordsTimer: ReturnType<typeof setTimeout> | undefined;
  /** When a slot revealed from hidden may first take words, or 0. */
  announceAt: number;
  /** When this slot last painted a ✗, or 0. Drives the credit above. */
  lastErrorAt: number;
}

/** Timer state per slot. A plain Map rather than a WeakMap because the slots are permanent page
 *  elements and enumerating them is what lets a test clear their timers. */
const slotStates = new Map<HTMLElement, SlotState>();

function stateOf(target: HTMLElement): SlotState {
  let s = slotStates.get(target);
  if (s === undefined) {
    s = {
      fadeTimer: undefined,
      hideTimer: undefined,
      pendingSuccessTimer: undefined,
      wordsTimer: undefined,
      announceAt: 0,
      lastErrorAt: 0,
    };
    slotStates.set(target, s);
  }
  return s;
}

/** The slots any of these keys names, each at most once. Read out of the DOM rather than built
 *  into a selector so a key can never be a selector. */
function slotsFor(keys: SaveKeys): HTMLElement[] {
  const want = new Set(typeof keys === "string" ? [keys] : keys);
  if (want.size === 0) {
    return [];
  }
  const out: HTMLElement[] = [];
  for (const target of queryAll<HTMLElement>("[data-save-status]")) {
    const tokens = (target.dataset["saveStatus"] ?? "").split(/\s+/);
    if (tokens.some((t) => want.has(t))) {
      out.push(target);
    }
  }
  return out;
}

function clearTimers(s: SlotState): void {
  clearTimeout(s.fadeTimer);
  clearTimeout(s.hideTimer);
  clearTimeout(s.pendingSuccessTimer);
  clearTimeout(s.wordsTimer);
  s.fadeTimer = undefined;
  s.hideTimer = undefined;
  s.pendingSuccessTimer = undefined;
  s.wordsTimer = undefined;
}

/** face with the words a screen reader announces for it, in the slot's live region. A slot revealed from hidden takes
 *  words only ANNOUNCE_DELAY_MS after the reveal, every paint in that window included, and each paint drops the words
 *  an earlier one still had pending, so they land in the span on screen. */
function paint(target: HTMLElement, s: SlotState, face: Node, words: string): void {
  const said = document.createElement("span");
  said.className = "sr-only";
  const now = Date.now();
  if (target.classList.contains("hidden")) {
    s.announceAt = now + ANNOUNCE_DELAY_MS;
  }
  target.classList.remove("hidden", "fade-out");
  target.replaceChildren(face, said);
  clearTimeout(s.wordsTimer);
  s.wordsTimer = undefined;
  const wait = s.announceAt - now;
  if (wait <= 0) {
    said.textContent = words;
    return;
  }
  s.wordsTimer = setTimeout(() => {
    s.wordsTimer = undefined;
    said.textContent = words;
  }, wait);
}

/** Paint a settled face, then fade it out after `holdMs`. */
function settle(
  target: HTMLElement,
  s: SlotState,
  face: Node,
  words: string,
  holdMs: number,
): void {
  clearTimers(s);
  paint(target, s, face, words);
  s.fadeTimer = setTimeout(() => {
    s.fadeTimer = undefined;
    target.classList.add("fade-out");
    s.hideTimer = setTimeout(() => {
      s.hideTimer = undefined;
      target.classList.add("hidden");
    }, FADE_MS);
  }, holdMs);
}

function paintSaved(target: HTMLElement, s: SlotState): void {
  s.lastErrorAt = 0;
  settle(target, s, iconEl(ICON_SAVE_OK), "Saved", SAVED_HOLD_MS);
}

export function showSaving(keys: SaveKeys): void {
  for (const target of slotsFor(keys)) {
    const s = stateOf(target);
    clearTimers(s);
    // A new write for this setting supersedes the last error, so it no longer holds the next
    // success back: the spinner already says something changed.
    s.lastErrorAt = 0;
    paint(target, s, spinnerEl(), "Saving");
  }
}

export function showSaved(keys: SaveKeys): void {
  for (const target of slotsFor(keys)) {
    const s = stateOf(target);
    const sinceError = Date.now() - s.lastErrorAt;
    if (s.lastErrorAt > 0 && sinceError < MIN_ERROR_DISPLAY_MS) {
      clearTimeout(s.pendingSuccessTimer);
      s.pendingSuccessTimer = setTimeout(() => {
        s.pendingSuccessTimer = undefined;
        paintSaved(target, s);
      }, MIN_ERROR_DISPLAY_MS - sinceError);
      continue;
    }
    paintSaved(target, s);
  }
}

/** reason is the server's refusal, announced in the slot's live region; "Not saved" when none is known. */
export function showError(keys: SaveKeys, reason = ""): void {
  for (const target of slotsFor(keys)) {
    const s = stateOf(target);
    settle(target, s, iconEl(ICON_SAVE_FAIL), reason === "" ? "Not saved" : reason, ERROR_HOLD_MS);
    s.lastErrorAt = Date.now();
  }
}

/** @internal — test-only reset for module-level state. */
// deadset:ignore DS1102 -- test seam: resets the per-slot save states and their timers
export function _resetForTest(): void {
  for (const s of slotStates.values()) {
    clearTimers(s);
  }
  slotStates.clear();
}
