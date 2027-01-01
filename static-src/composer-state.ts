// Per-chat composer state: the unsent text plus the staged attachments, saved and restored as the active chat changes
// because one textarea and one pill row serve every chat. Persisted on the chat record server-side (attachments via
// `attachments.ts`). This module holds the local working copy, authoritative for the UI; the server only seeds it
// (`seedComposerState`), except for a chat this device is not typing in (`adoptRemoteComposerState`).

import { signal } from "@cplieger/reactive";
import { $ } from "./dom.js";
import { restoreComposerDraft, writeComposerSilently } from "./composer-value.js";
import { get } from "./store.js";
import { setAttachments, setDraft, suggestDraft } from "./actions/chat.js";
import { debouncedDispatch, registerCleanup, type DebouncedDispatch } from "./actions/index.js";
import { onFlushWrites } from "./pending-writes.js";
import { holdRefusedSaves, type RefusedSaves } from "./refused-saves.js";
import { holdUnsaved, recheckUnsaved } from "./unsaved.js";
import {
  stashAttachments,
  restoreAttachments,
  dropAttachments,
  seedAttachments,
  addAttachmentTo,
  takeAttachments,
  unownedAttachmentPaths,
  adoptRemoteAttachments,
  flushAttachments,
  _resetAttachmentsForTest,
} from "./attachments.js";

/** Same 600ms as the steering textarea: one autosave cadence. */
const DRAFT_SAVE_WAIT = 600;

/** A chat with no entry has never been typed into on this device and takes the server's draft on first load. "" keys the
 *  box no chat owns, for what was written into it since the page began. */
const drafts = new Map<string, string>();

/** The source of a draft that holds text from a link or another app (`placeSharedText`). In the page alone: no name of
 *  a server can be it. */
export const SHARED = Symbol("shared");

/** Whose words a draft holds: an MCP App server's name, or `SHARED`. */
type DraftSource = string | typeof SHARED;

/** Each chat's draft source until the draft changes; "" keys the box no chat owns. */
const sources = new Map<string, DraftSource>();

/** Each chat's returned words that wait for its stored draft, which this page has not read yet. */
const returned = new Map<string, { text: string; shared: boolean }[]>();

/** Reads a chat's record into the store and answers whether it did. The root hands it in, because the store's loader
 *  reaches back to this module. */
let readChat: (chatID: string) => Promise<boolean> = () => Promise.resolve(false);

export function registerChatReader(read: (chatID: string) => Promise<boolean>): void {
  readChat = read;
}

/** The draft source of what the box shows, "" for the reader's own words; the composer says it above the text. */
export const composerSource = signal<DraftSource>("");

/** The chat the textarea belongs to; "" between a save and its restore, so `noteComposerText` no-ops on "". */
let liveChatID = "";

function showSource(): void {
  composerSource.value = sources.get(liveChatID) ?? "";
}

/** The chat the last save parked, so a restore of it is known to put its own draft back. */
let parkedChatID = "";

let debouncedSave: DebouncedDispatch<{ chatID: string; text: string }> | null = null;

/** The draft and attachment saves the server refused, per chat. */
let refused: { drafts: RefusedSaves; attachments: RefusedSaves } | null = null;
let unflush: (() => void) | null = null;
let unhold: (() => void) | null = null;

/**
 * Wire the autosave, blur flush and unload flush. Called from app.ts, not prompt-input, to avoid an import cycle
 * (send-state imports prompt-input, transport imports send-state); the two meet on the element via `input` events.
 */
export function initComposerState(): void {
  if (debouncedSave !== null) {
    return;
  }
  debouncedSave = debouncedDispatch(setDraft, { wait: DRAFT_SAVE_WAIT });
  const el = $.promptInput;
  const onInput = (): void => {
    noteComposerText(el.value);
  };
  const onBlur = (): void => {
    flushComposerDraft();
    flushAttachments();
  };
  // pagehide, not beforeunload: beforeunload does not fire when iOS discards a backgrounded tab. Best-effort; the short
  // debounce means most drafts are already saved.
  const onPageHide = (): void => {
    flushComposerDraft();
    flushAttachments();
  };
  el.addEventListener("input", onInput);
  el.addEventListener("blur", onBlur);
  window.addEventListener("pagehide", onPageHide);
  refused = {
    drafts: holdRefusedSaves(setDraft, "message draft", ({ chatID }) => chatID),
    attachments: holdRefusedSaves(setAttachments, "list of attached files", ({ chatID }) => chatID),
  };
  unflush = onFlushWrites(onPageHide);
  // With no chat open the box has no draft to save into, so only the page holds what it shows; adoption by a chat
  // (`adoptUnownedComposer`) or emptying the box ends the hold. Returned words are in the page alone until their chat
  // is read.
  unhold = holdUnsaved(
    "a message you typed",
    () =>
      returned.size > 0 ||
      (liveChatID === "" && (el.value !== "" || unownedAttachmentPaths().length > 0)),
  );
  registerCleanup(() => {
    unwire();
    el.removeEventListener("input", onInput);
    el.removeEventListener("blur", onBlur);
    window.removeEventListener("pagehide", onPageHide);
    flushComposerDraft();
    flushAttachments();
    debouncedSave?.cancel();
  });
}

function unwire(): void {
  unflush?.();
  unflush = null;
  unhold?.();
  unhold = null;
  refused?.drafts.release();
  refused?.attachments.release();
  refused = null;
}

/** Record the composer's text for the active chat and schedule its save; the one write path into the draft map. */
export function noteComposerText(text: string): void {
  if (liveChatID === "") {
    drafts.set("", text);
    sources.delete("");
    showSource();
    return;
  }
  if (drafts.get(liveChatID) === text) {
    return;
  }
  drafts.set(liveChatID, text);
  // Any edit makes the words the reader's own; the server clears its copy on the same save.
  sources.delete(liveChatID);
  showSource();
  debouncedSave?.({ chatID: liveChatID, text });
}

/**
 * Read from the map, never the element: ArrowUp shows history in the box without an `input` event, so reading the box
 * would send history to the server and overwrite the draft.
 */
function liveDraft(): string {
  return drafts.get(liveChatID) ?? "";
}

/** Flush a pending draft save now (blur, switch, close, unload). No-op when nothing is pending. */
export function flushComposerDraft(): void {
  if (liveChatID === "" || debouncedSave?.isPending() !== true) {
    return;
  }
  void debouncedSave.flush({ chatID: liveChatID, text: liveDraft() });
}

/**
 * Park the composer's contents under their chat. MUST run before the store's active chat changes, or the outgoing id
 * is gone.
 */
export function saveComposerState(): void {
  flushComposerDraft();
  stashAttachments();
  parkedChatID = liveChatID;
  liveChatID = "";
  showSource();
}

/** Put `chatID`'s composer contents on screen; a chat with no draft gets an empty box, never the previous one's. Words
 *  written while no chat was open go under its stored draft, which is read first. */
export function restoreComposerState(chatID: string): void {
  const own = chatID === parkedChatID;
  const unowned = { text: drafts.get("") ?? "", shared: sources.has("") };
  liveChatID = chatID;
  const text = drafts.get(chatID) ?? "";
  if (own) {
    restoreComposerDraft(text);
  } else {
    writeComposerSilently(text);
  }
  restoreAttachments(chatID);
  if (chatID !== "" && unowned.text !== "") {
    drafts.delete("");
    sources.delete("");
    place(chatID, unowned);
  }
  showSource();
}

/**
 * Point the composer at `chatID`, parking what it held first: save-and-restore as one call for sites that move the
 * active chat without `selectChat` (`createSession`, `openTangentChat`, `reselectPaintedChat`'s no-chat arm). Without
 * it a keystroke in that window is filed under the chat the user just left. Idempotent, so it can run ahead of the
 * activation. What the box held with no chat open goes to `chatID` (`adoptUnownedComposer`), or stays in the box when
 * `chatID` is "".
 */
export function retargetComposer(chatID: string): void {
  if (chatID === "" && liveChatID === "") {
    return;
  }
  adoptUnownedComposer(chatID);
  saveComposerState();
  restoreComposerState(chatID);
}

/**
 * Hand what the composer holds while no chat owns it (text and files staged with no chat open) to `chatID`, keeping
 * what that chat holds: its draft, a blank line, then the text; its files, then these. Persisted like a keystroke and
 * taken out of the box, so a second chat cannot adopt it; the restore that shows `chatID` puts it on screen. A no-op
 * while a chat owns the box.
 */
export function adoptUnownedComposer(chatID: string): void {
  if (chatID === "" || liveChatID !== "") {
    return;
  }
  const files = takeAttachments();
  if (files.length > 0) {
    // The stored list first: adding to a chat not yet seeded would persist over it.
    seedAttachments(chatID, get(chatID)?.attachments ?? []);
    for (const f of files) {
      addAttachmentTo(chatID, f.path);
    }
  }
  const text = $.promptInput.value;
  if (text === "") {
    return;
  }
  drafts.delete("");
  const held = drafts.get(chatID) ?? get(chatID)?.draft ?? "";
  const kept = held === "" ? text : `${held}\n\n${text}`;
  drafts.set(chatID, kept);
  if (sources.delete("")) {
    sources.set(chatID, SHARED);
  }
  debouncedSave?.({ chatID, text: kept });
  writeComposerSilently("");
}

/**
 * Adopt the server's stored draft and attachments for `chatID` once its record loads. Loses to anything local: a chat
 * already typed into keeps its copy, and the box is written only when empty.
 */
export function seedComposerState(chatID: string): void {
  seedAttachments(chatID, get(chatID)?.attachments ?? []);
  if (!drafts.has(chatID)) {
    seedDraft(chatID);
  }
  placeReturned(chatID);
}

function seedDraft(chatID: string): void {
  const text = get(chatID)?.draft ?? "";
  drafts.set(chatID, text);
  const source = get(chatID)?.draft_source ?? "";
  if (text !== "" && source !== "") {
    sources.set(chatID, source);
  }
  if (text === "" || chatID !== liveChatID) {
    return;
  }
  if ($.promptInput.value === "") {
    writeComposerSilently(text);
    showSource();
  }
}

/**
 * Put text that left the composer back under its chat, keyed by id so a reader on another chat finds it on return: a
 * failed send's, or a rewound prompt's. A draft begun since stays as it is with the caret in it, beside the text
 * (`besideDraft`). A chat this page has not read is read first, since its stored draft is not known here. Persisted
 * like a keystroke, or at once for a chat off screen.
 */
export function giveBackComposerText(chatID: string, text: string): void {
  if (chatID === "" || text === "") {
    return;
  }
  place(chatID, { text, shared: false });
}

/**
 * Put `text` that a link or another app handed to marotte beside what the box holds, and say so above it until the
 * reader's first edit. It goes to the chat on screen; with no chat open it stays in the box for the chat that takes it.
 */
export function placeSharedText(text: string): void {
  if (text === "") {
    return;
  }
  if (liveChatID !== "") {
    place(liveChatID, { text, shared: true });
    return;
  }
  const { next } = besideDraft($.promptInput.value, text);
  drafts.set("", next);
  writeComposerSilently(next);
  markShared("");
  recheckUnsaved();
}

function markShared(chatID: string): void {
  sources.set(chatID, SHARED);
  showSource();
  if (chatID === liveChatID) {
    // A long text is read from its start.
    $.promptInput.scrollTop = 0;
  }
}

function place(chatID: string, words: { text: string; shared: boolean }): void {
  returned.set(chatID, [...(returned.get(chatID) ?? []), words]);
  if (drafts.has(chatID) || get(chatID)?.residency === "loaded") {
    seedComposerState(chatID);
    return;
  }
  recheckUnsaved();
  void readChat(chatID).then((read) => {
    // Nothing waits any more once the chat was closed, whose draft the next open reads anew.
    if (read && returned.has(chatID)) {
      seedComposerState(chatID);
    }
  });
}

/** Moves the words waiting for `chatID` into its draft. */
function placeReturned(chatID: string): void {
  const waiting = returned.get(chatID) ?? [];
  if (returned.delete(chatID)) {
    recheckUnsaved();
  }
  for (const { text, shared } of waiting) {
    placeBesideDraft(chatID, text);
    if (shared) {
      markShared(chatID);
    }
  }
}

/** `text` and a draft with a blank line between: under the draft, or above one that starts a command, which would take
 *  the text as its arguments. */
function besideDraft(draft: string, text: string): { next: string; draftAt: number } {
  if (draft.trim() === "") {
    return { next: text, draftAt: 0 };
  }
  return draft.startsWith("/")
    ? { next: `${text}\n\n${draft}`, draftAt: text.length + 2 }
    : { next: `${draft}\n\n${text}`, draftAt: 0 };
}

function placeBesideDraft(chatID: string, text: string): void {
  const draft = drafts.get(chatID) ?? "";
  if (draft === text || draft.endsWith(`\n\n${text}`) || draft.startsWith(`${text}\n\n`)) {
    return;
  }
  const { next, draftAt } = besideDraft(draft, text);
  drafts.set(chatID, next);
  if (chatID === liveChatID) {
    debouncedSave?.({ chatID, text: next });
    const box = $.promptInput;
    // The box may show a history preview, which stays.
    if (box.value === "" || box.value === draft) {
      const { selectionStart, selectionEnd } = box;
      writeComposerSilently(next);
      if (draft.trim() !== "") {
        box.setSelectionRange(draftAt + selectionStart, draftAt + selectionEnd);
      }
    }
    return;
  }
  // One debounce slot serves every chat, so a pending live save must go out first.
  flushComposerDraft();
  void debouncedSave?.flush({ chatID, text: next });
}

/**
 * Put an app view's suggested message, labelled with its `source` server, into `chatID`'s draft. The server places it
 * only while its stored draft is empty, so words another device saved are never replaced; here it is not even asked
 * while this device's copy or, for the chat on screen, the box holds text. Keyed by the card's chat, never the one on
 * screen. Answers whether it was placed.
 */
export async function suggestComposerText(
  chatID: string,
  text: string,
  source: string,
): Promise<boolean> {
  if (text === "" || !composerTakesSuggestion(chatID)) {
    return false;
  }
  // One debounce slot serves every chat, so a pending live save must go out first.
  flushComposerDraft();
  const outcome = await suggestDraft.dispatch({ chatID, text, source }).outcome;
  if (outcome.status !== "success" || !composerTakesSuggestion(chatID)) {
    return false;
  }
  drafts.set(chatID, text);
  sources.set(chatID, source);
  if (chatID === liveChatID) {
    writeComposerSilently(text);
    showSource();
  }
  return true;
}

/** Whether `suggestComposerText` would place a suggestion in `chatID`'s draft now. */
export function composerTakesSuggestion(chatID: string): boolean {
  if (chatID === "" || (drafts.get(chatID) ?? get(chatID)?.draft ?? "") !== "") {
    return false;
  }
  return chatID !== liveChatID || $.promptInput.value === "";
}

/** The draft recorded for `chatID`: the map, never the box, which can hold history. */
export function composerDraft(chatID: string): string {
  return drafts.get(chatID) ?? "";
}

/** Undo an Edit the server refused: put `before` back as `chatID`'s draft, but only
 *  while that draft is still the `taken` text the Edit wrote. Anything typed since,
 *  or a closed chat, is newer and wins; the box is touched only for the live chat. */
export function restoreRefusedEdit(chatID: string, taken: string, before: string): void {
  if (chatID === "" || drafts.get(chatID) !== taken) {
    return;
  }
  drafts.set(chatID, before);
  if (chatID === liveChatID) {
    debouncedSave?.({ chatID, text: before });
    if ($.promptInput.value === taken) {
      writeComposerSilently(before);
    }
    return;
  }
  // One debounce slot serves every chat, so a pending live save must go out first.
  flushComposerDraft();
  void debouncedSave?.flush({ chatID, text: before });
}

/** Clear `chatID`'s draft a resend took from the composer (`draft_changed.taken`) while it is still exactly `taken`,
 *  the live chat's box included, which `adoptRemoteComposerState` leaves alone. Anything typed since is newer and
 *  stays. */
export function takeResentDraft(chatID: string, taken: string): void {
  if (chatID === "" || drafts.get(chatID) !== taken) {
    return;
  }
  drafts.set(chatID, "");
  sources.delete(chatID);
  if (chatID !== liveChatID) {
    return;
  }
  showSource();
  // A save still waiting would write the taken words back over the server's clear.
  if (debouncedSave?.isPending() === true) {
    debouncedSave({ chatID, text: "" });
  }
  if ($.promptInput.value === taken) {
    writeComposerSilently("");
  }
}

/**
 * Adopt a `draft_changed` frame for a chat this device is NOT typing in; ignored for the live chat, whose map entry
 * is authoritative. Unlike the seed it beats the local copy: the frame came from a write the server accepted.
 */
export function adoptRemoteComposerState(
  chatID: string,
  text: string,
  paths: string[],
  source = "",
): void {
  adoptRemoteAttachments(chatID, paths);
  if (chatID === "" || chatID === liveChatID) {
    return;
  }
  drafts.set(chatID, text);
  if (source !== "") {
    sources.set(chatID, source);
  } else if (text === "" || sources.get(chatID) !== SHARED) {
    // `SHARED` is this page's alone, so no frame carries it, the answer to its own save included.
    sources.delete(chatID);
  }
  // The server took a newer draft, so the refused one is no longer unsaved input.
  refused?.drafts.forget(chatID);
  refused?.attachments.forget(chatID);
  placeReturned(chatID);
}

/**
 * Forget a closed or deleted chat's composer state, locally only (the record keeps its draft). Clears the box for the
 * live chat: on the close that empties the strip nothing activates after, and Send would post it to an unrelated row.
 */
export function dropComposerState(chatID: string): void {
  drafts.delete(chatID);
  sources.delete(chatID);
  returned.delete(chatID);
  dropAttachments(chatID);
  refused?.drafts.forget(chatID);
  refused?.attachments.forget(chatID);
  if (chatID === liveChatID) {
    liveChatID = "";
    writeComposerSilently("");
  }
}

/** Test seam: reset the module between cases. */
// deadset:ignore DS1102 -- test seam: resets the drafts, live chat and pending save
export function _resetComposerStateForTest(): void {
  unwire();
  debouncedSave?.cancel();
  debouncedSave = null;
  drafts.clear();
  sources.clear();
  returned.clear();
  composerSource.value = "";
  liveChatID = "";
  parkedChatID = "";
  _resetAttachmentsForTest();
}
