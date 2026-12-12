// Which Bots have their Advanced page open (design.md §9.3) and whether leaving one drops edits: what the simple
// setup and the tab's × read without importing the page.
import { signal } from "@cplieger/reactive";
import { findEditor, unsavedCount } from "./bot-editor.js";
import type { Confirmation } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { get } from "./store.js";

/** What leaving the page with unsaved edits asks, by any way out. */
export const LEAVE_PAGE: Confirmation = {
  title: "Leave without saving?",
  body: "Your changes on this page are lost.",
  confirmLabel: "Leave",
  cancelLabel: "Stay",
};

const open = signal<ReadonlySet<string>>(new Set());

/** Whether `chatID`'s Advanced page is open, shown or behind another tab; tracked. */
export function watchBotPage(chatID: string): boolean {
  return open.value.has(chatID);
}

/** Every Bot whose page is open. */
export function openBotPages(): string[] {
  return [...open.peek()];
}

export function botPageOpen(chatID: string): boolean {
  return open.peek().has(chatID);
}

/** Open or close `chatID`'s page. */
export function setBotPageOpen(chatID: string, on: boolean): void {
  if (on === open.peek().has(chatID)) {
    return;
  }
  const next = new Set(open.peek());
  if (on) {
    next.add(chatID);
  } else {
    next.delete(chatID);
  }
  open.value = next;
}

/** Whether leaving `chatID`'s open page drops edits: a started Bot's changes or input it cannot hold. A draft's
 *  edits are the draft, which the simple setup shows too. */
export function botPageHoldsEdits(chatID: string): boolean {
  const e = findEditor(chatID);
  return (
    botPageOpen(chatID) &&
    e !== undefined &&
    get(chatID)?.bot?.state !== "draft" &&
    (unsavedCount(e) > 0 || e.invalid.size > 0)
  );
}

/** The chat view under the Bot screens: the transcript takes no input under either; the composer steps aside for
 *  the Advanced page, which has its own model and approval controls, and keeps only its box and Send on a draft. */
export function syncBotCovers(): void {
  const shown = (id: string): boolean => {
    const cover = maybeEl(id);
    return cover !== null && !cover.classList.contains("hidden");
  };
  const page = shown("bot-advanced");
  const setup = shown("bot-setup");
  const wrap = maybeEl("messages-wrap");
  if (wrap !== null) {
    wrap.inert = page || setup;
  }
  const form = maybeEl("prompt-form");
  form?.toggleAttribute("data-bot-page", page);
  form?.toggleAttribute(
    "data-bot-draft",
    setup && maybeEl("bot-setup")?.hasAttribute("data-draft") === true,
  );
}

// deadset:ignore DS1001 -- test seam: the open-page set, reached only through _resetBotAdvancedForTest
export function _resetBotViewForTest(): void {
  open.value = new Set();
}
