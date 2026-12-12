// The composer's completion listbox, in two modes. `/` at the start lists the active chat's catalog
// the server keeps from KAS's `available_commands_update` (already narrowed to what KAS resolves
// before the model: saved prompts, steering docs, /goal) beside marotte's own verbs.

import { computed, effect, el, signal, touch, untracked } from "@cplieger/reactive";
import { ask } from "./legacy-ui/ask.js";
import { apiGetTyped } from "./api-client.js";
import { stagedAttachment } from "./attachments.js";
import { interruptDefault } from "./interrupt-default.js";
import { onBus, onSSE, BUS_RECONCILE } from "./bus.js";
import { $ } from "./dom.js";
import { setComposerValue } from "./composer-value.js";
import { hashQuery, matchProviders, mentionToken, replaceSpan } from "./context-mentions.js";
import type { HashQuery, MentionProvider } from "./context-mentions.js";
import { itemsFor, resetMentionSources } from "./context-sources.js";
import type { MentionItem } from "./context-sources.js";
import { join as joinKey } from "@cplieger/keyenc";
import { get, getActiveId, sessionBusy, watchActiveId, watchBusy, watchSession } from "./store.js";
import { chatNotice, subjectName } from "./notice-subject.js";
import { MAROTTE_COMMANDS } from "./typed-commands.js";
import { decodeSlashCommandsResponse } from "./wire/decoders.gen.js";
import type { Session } from "./types.js";
import type { InterruptMode, SlashCommand, SlashCommandKind } from "./wire/types.gen.js";

/** One menu row. `kind` is `marotte` for a verb typed-commands.ts handles. */
interface MenuEntry {
  readonly name: string;
  readonly description: string;
  readonly kind: SlashCommandKind | "marotte";
  readonly hint: string;
}

/** Why a server-resolved row is greyed while a send would steer: only with Steer the default, so Queue is the icon
 *  half beside it. */
export const BUSY_REASON =
  "A steer cannot run this. Press Queue instead, beside Steer, to queue it, or send it when the turn ends";

const catalog = signal<readonly SlashCommand[]>([]);
/** The active chat, whose list the menu reads ("" while none is active). */
let menuChat = "";
/** The chat whose list `catalog` holds, null until a read for the active chat is applied. */
let catalogFor: string | null = null;
/** Numbers each catalog read, so only the newest one is applied. */
let catalogGen = 0;

/** The upload picker, injected by the composition root: files-picker reaches chat.ts, which
 *  reaches this module through submit.ts, so importing it here is a cycle. */
let openFilePicker: () => void = () => undefined;

// False until a read returns a catalog KAS actually sent; `invokesCatalogCommand` fails closed
// while it is, because an unknown name might be a saved prompt a steer would leak.
let catalogReady = false;

/** Refetch the active chat's catalog. A failed read keeps the last good one; a read a newer one overtook is dropped. */
function loadSlashCatalog(): void {
  const chat = menuChat;
  const gen = ++catalogGen;
  const query = chat === "" ? "" : `?${new URLSearchParams({ chat_id: chat }).toString()}`;
  void apiGetTyped(`/api/slash-commands${query}`, decodeSlashCommandsResponse).then((d) => {
    if (d !== null && gen === catalogGen) {
      catalog.value = d.commands;
      catalogFor = chat;
      catalogReady = d.ready;
    }
  });
}

/** slash_commands_changed: the active chat's list, or the workspace list every list-less chat reads, moved. */
function onSlashCommandsChanged(chatID: string): void {
  if (chatID === "" || chatID === menuChat) {
    loadSlashCatalog();
  }
}

/** The menu's rows: marotte's verbs first, then the catalog with any entry that shares a verb's
 *  name hidden, because typed-commands.ts claims that text first. */
export function menuEntries(commands: readonly SlashCommand[]): MenuEntry[] {
  const verbs = new Set(MAROTTE_COMMANDS.map((c) => c.name));
  const out: MenuEntry[] = MAROTTE_COMMANDS.map((c) => ({
    name: c.name,
    description: c.description,
    kind: "marotte",
    hint: "",
  }));
  for (const c of commands) {
    if (!verbs.has(c.name.toLowerCase())) {
      out.push({ name: c.name, description: c.description, kind: c.kind, hint: c.hint ?? "" });
    }
  }
  return out;
}

/** The query when the composer holds only a slash and a partial name, else null. */
export function slashQuery(text: string, caret: number): string | null {
  if (caret !== text.length) {
    return null;
  }
  const m = /^\/(\S*)$/.exec(text);
  return m === null ? null : (m[1] ?? "");
}

/** The catalog name KAS resolves a typed command word to. An exact port of KAS's `toKebabCase`,
 *  which names every catalog row and looks up a typed prompt; a drift misroutes a saved prompt. */
export function commandKey(word: string): string {
  return word
    .toLowerCase()
    .replace(/[\s_/]+/g, "-")
    .replace(/[^a-z0-9\u00C0-\u024F\u0400-\u04FF\u3000-\u9FFF\uAC00-\uD7AF.-]/g, "")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "");
}

/** Prefix matches first, then substring matches, each in input order. A query that keys to
 *  nothing (`/_`, `/-`) matches as typed rather than listing every row. */
export function matchEntries(query: string, entries: readonly MenuEntry[]): MenuEntry[] {
  const key = commandKey(query);
  const q = key === "" ? query.toLowerCase() : key;
  const prefix: MenuEntry[] = [];
  const inner: MenuEntry[] = [];
  for (const e of entries) {
    const n = e.name.toLowerCase();
    if (n.startsWith(q)) {
      prefix.push(e);
    } else if (n.includes(q)) {
      inner.push(e);
    }
  }
  return [...prefix, ...inner];
}

/** A server-resolved row is a prompt-path command, so a steer cannot carry it; a queued row is
 *  sent as its own prompt, so it can. */
export function entryEnabled(entry: MenuEntry, steers: boolean): boolean {
  return entry.kind === "marotte" || !steers;
}

/** Whether `text`, sent to `chatID`, opens with a catalog command. Until a ready read for that
 *  chat is applied (the workspace list while its session has sent none), any command-shaped name
 *  that is not a marotte verb counts, so a saved prompt is never steered as prose. */
export function leadsWithCatalogCommand(chatID: string, text: string): boolean {
  const m = /^\s*\/(\S+)/.exec(text);
  if (m === null) {
    return false;
  }
  const name = (m[1] ?? "").toLowerCase();
  if (!catalogReady || catalogFor !== chatID) {
    // A name with a `/` in it is a path, never a command.
    return !name.includes("/") && !MAROTTE_COMMANDS.some((c) => c.name === name);
  }
  return namesCatalogRow(name);
}

/** Whether `text`, sent to `chatID`, invokes a catalog command, which a steer cannot carry. KAS's
 *  `matchCommandNames` activates a command named after any whitespace, so a ready catalog is matched
 *  against every such word; before then only the leading word counts, since a mid-text `/usr` would
 *  otherwise hold any path as prompt-only. */
export function invokesCatalogCommand(chatID: string, text: string): boolean {
  if (!catalogReady || catalogFor !== chatID) {
    return leadsWithCatalogCommand(chatID, text);
  }
  for (const m of text.matchAll(/(?:^|\s)\/(\S+)/g)) {
    if (namesCatalogRow(m[1] ?? "")) {
      return true;
    }
  }
  return false;
}

function namesCatalogRow(word: string): boolean {
  const key = commandKey(word);
  return menuEntries(catalog.peek()).some((e) => e.kind !== "marotte" && e.name === key);
}

interface Row {
  readonly name: string;
  readonly hint: string;
  readonly desc: string;
  readonly enabled: boolean;
  readonly pick: () => void;
  readonly ref?: true;
}

let shown: Row[] = [];
let selected = 0;

function menuEl(): HTMLUListElement {
  return $.slashMenu;
}

function isOpen(): boolean {
  return !menuEl().hidden;
}

function close(): void {
  clearTimeout(searchTimer);
  menuSession++;
  const menu = menuEl();
  if (menu.hidden) {
    return;
  }
  menu.hidden = true;
  menu.replaceChildren();
  shown = [];
  items.clear();
  resetMentionSources();
  $.promptInput.removeAttribute("aria-activedescendant");
}

/** Whether Enter in the composer would steer the chat's running turn. `run.send` is the server's verb for a plain
 *  send naming steer, and the default decides what Enter names; a staged file makes the send labelled, which never
 *  steers. */
function steers(s: Session | undefined, attached: boolean, mode: InterruptMode): boolean {
  return (
    mode === "steer" && !attached && s !== undefined && sessionBusy(s) && s.run?.send === "steer"
  );
}

function slashRows(query: string): Row[] {
  const id = getActiveId();
  const steering = id !== "" && steers(get(id), stagedAttachment.peek(), interruptDefault.peek());
  return matchEntries(query, menuEntries(catalog.value)).map((e) => {
    const enabled = entryEnabled(e, steering);
    return {
      name: `/${e.name}`,
      hint: e.hint,
      desc: enabled ? e.description : BUSY_REASON,
      enabled,
      pick: () => {
        close();
        setComposerValue(`/${e.name} `);
      },
    };
  });
}

type ItemProvider = Exclude<MentionProvider, "attach">;

// null is a read that failed; it stays until the reader picks the retry row.
const items = new Map<string, MentionItem[] | null>();
const SEARCH_DEBOUNCE_MS = 150;
let searchTimer: ReturnType<typeof setTimeout> | undefined;
// Bumped by every close, so a read started for an earlier menu neither fills this menu's cache nor
// reopens a menu the reader closed.
let menuSession = 0;
// An MCP list is one chat's pool at one moment, so its key carries the chat and the pool's generation,
// and a tab switch or a moved pool misses the cache.
let mcpGen = 0;

function itemsKey(provider: ItemProvider, query: string): string {
  return provider === "mcp"
    ? joinKey(provider, getActiveId(), String(mcpGen), query)
    : joinKey(provider, query);
}

/** Re-render an open `#mcp:` list, which re-reads it under its new key. */
function refreshMcpRows(): void {
  if (isOpen() && currentHash()?.provider === "mcp") {
    render();
  }
}

function requestItems(provider: ItemProvider, query: string): void {
  const key = itemsKey(provider, query);
  const asked = menuSession;
  const run = (): void => {
    void itemsFor(provider, query).then((list) => {
      if (asked !== menuSession) {
        return;
      }
      items.set(key, list);
      const h = currentHash();
      if (h?.provider === provider && h.query === query) {
        render();
      }
    });
  };
  clearTimeout(searchTimer);
  if (provider === "file" || provider === "folder") {
    searchTimer = setTimeout(run, SEARCH_DEBOUNCE_MS);
  } else {
    run();
  }
}

function currentHash(): HashQuery | null {
  const input = $.promptInput;
  return hashQuery(input.value, input.selectionStart);
}

function writeOverSpan(h: HashQuery, insert: string): void {
  const input = $.promptInput;
  const next = replaceSpan(input.value, h.start, input.selectionStart, insert);
  setComposerValue(next.value);
  input.setSelectionRange(next.caret, next.caret);
}

function statusRow(desc: string): Row {
  return { name: "", hint: "", desc, enabled: false, pick: () => undefined };
}

function retryRow(key: string): Row {
  return {
    name: "Retry",
    hint: "",
    desc: "Couldn't load the list",
    enabled: true,
    pick: () => {
      items.delete(key);
      render();
    },
  };
}

function providerRows(h: HashQuery): Row[] {
  return matchProviders(h.head).map((p) => ({
    name: p.label,
    hint: "",
    desc: p.desc,
    enabled: true,
    pick: () => {
      if (p.id === "attach") {
        close();
        writeOverSpan(h, "");
        openFilePicker();
        return;
      }
      writeOverSpan(h, `#${p.id}:`);
      selected = 0;
      render();
    },
  }));
}

function itemRows(h: HashQuery, provider: ItemProvider): Row[] {
  const list = items.get(itemsKey(provider, h.query));
  if (list === undefined) {
    requestItems(provider, h.query);
    return [statusRow("Searching…")];
  }
  if (list === null) {
    return [retryRow(itemsKey(provider, h.query))];
  }
  if (list.length === 0) {
    const searching = provider === "file" && h.query === "";
    return [statusRow(searching ? "Type part of a file name" : "No matches")];
  }
  return list.map((it) => ({
    name: it.label,
    hint: it.hint,
    desc: "",
    enabled: true,
    ref: true,
    pick: () => {
      close();
      if (it.template === undefined) {
        const token = mentionToken(provider, it.query);
        if (token === null) {
          chatNotice(getActiveId(), UNREPRESENTABLE, "error");
          return;
        }
        writeOverSpan(h, `${token} `);
        return;
      }
      void fillTemplateRow(h, it.template);
    },
  }));
}

const UNREPRESENTABLE =
  "That address contains a ] or a line break, so it cannot be added as a context reference.";

/** Ask for each template variable in turn; Cancel at any step inserts nothing. */
async function fillTemplateRow(
  h: HashQuery,
  t: NonNullable<MentionItem["template"]>,
): Promise<void> {
  const input = $.promptInput;
  const chatID = getActiveId();
  const name = subjectName(chatID);
  const span = input.value.slice(h.start, input.selectionStart);
  const values: Record<string, string> = {};
  const vars = t.parsed.vars;
  for (const [i, v] of vars.entries()) {
    const answer = await ask(`${t.info.name}: ${v}`, {
      title: "MCP resource",
      confirmLabel: i === vars.length - 1 ? "Insert" : "Next",
      input: { placeholder: v },
    });
    if (answer === null) {
      input.focus();
      return;
    }
    values[v] = answer;
  }
  input.focus();
  const filled = mentionToken("mcp", `${t.server}:${t.parsed.expand(values)}`);
  if (filled === null) {
    chatNotice(chatID, UNREPRESENTABLE, "error", name);
    return;
  }
  const token = `${filled} `;
  // The dialog let the reader type meanwhile; replace the span only if it is still where it was,
  // else insert at the caret.
  if (input.value.slice(h.start, h.start + span.length) === span) {
    input.setSelectionRange(h.start + span.length, h.start + span.length);
    writeOverSpan(h, token);
  } else {
    const at = input.selectionStart;
    writeOverSpan({ ...h, start: at }, token);
  }
}

function hashRows(h: HashQuery): Row[] {
  return h.provider === null || h.provider === "attach" ? providerRows(h) : itemRows(h, h.provider);
}

function render(): void {
  const input = $.promptInput;
  const query = slashQuery(input.value, input.selectionStart);
  const hash = query === null ? currentHash() : null;
  let rows: Row[] = [];
  if (query !== null) {
    rows = slashRows(query);
  } else if (hash !== null) {
    rows = hashRows(hash);
  }
  if (rows.length === 0) {
    close();
    return;
  }
  shown = rows;
  selected = Math.min(selected, rows.length - 1);
  const menu = menuEl();
  menu.setAttribute("aria-label", query !== null ? "Commands" : "Context");
  menu.replaceChildren(
    ...rows.map((r, i) => {
      const li = el(
        "li",
        {
          id: `slash-opt-${String(i)}`,
          className: "slash-opt",
          role: "option",
          "aria-selected": i === selected ? "true" : "false",
        },
        r.name === ""
          ? ""
          : el(
              "span",
              { className: r.ref ? "slash-opt-name slash-opt-ref" : "slash-opt-name" },
              r.name,
            ),
        r.hint === "" ? "" : el("span", { className: "slash-opt-hint" }, r.hint),
        r.desc === "" ? "" : el("span", { className: "slash-opt-desc" }, r.desc),
      );
      if (!r.enabled) {
        li.setAttribute("aria-disabled", "true");
      }
      li.addEventListener("mousedown", (ev) => {
        // Keep the caret in the textarea.
        ev.preventDefault();
      });
      li.addEventListener("click", () => {
        choose(i);
      });
      return li;
    }),
  );
  menu.hidden = false;
  input.setAttribute("aria-activedescendant", `slash-opt-${String(selected)}`);
}

function choose(i: number): void {
  const r = shown[i];
  if (r?.enabled === true) {
    r.pick();
  }
}

function onKeydown(ev: KeyboardEvent): void {
  if (!isOpen() || ev.isComposing) {
    return;
  }
  switch (ev.key) {
    case "ArrowDown":
    case "ArrowUp": {
      const step = ev.key === "ArrowDown" ? 1 : -1;
      selected = (selected + step + shown.length) % shown.length;
      render();
      break;
    }
    case "Enter":
    case "Tab":
      if (ev.shiftKey) {
        return;
      }
      choose(selected);
      break;
    case "Escape":
      close();
      break;
    default:
      return;
  }
  // Ahead of prompt-input's own keydown, which would send or walk history.
  ev.preventDefault();
  ev.stopImmediatePropagation();
}

let stopVerbRender: (() => void) | null = null;
let stopChatFollow: (() => void) | null = null;

/** Wire the menu to the composer and keep the catalog fresh. `openPicker` is what the Attach
 *  file provider row opens. */
export function initSlashMenu(openPicker: () => void): void {
  openFilePicker = openPicker;
  const input = $.promptInput;
  input.setAttribute("aria-controls", "slash-menu");
  // Capture phase so this runs before prompt-input's listener on the same target.
  input.addEventListener("keydown", onKeydown, { capture: true });
  input.addEventListener("input", () => {
    selected = 0;
    render();
  });
  input.addEventListener("blur", close);
  // An open `/` menu greys its catalog rows by the chat's send verb, so a turn ending, a change of
  // the default, a staged file or a new catalog re-renders it; else a greyed row ignores taps until the
  // next keystroke.
  const steering = computed(() => {
    const id = watchActiveId();
    return (
      id !== "" &&
      watchBusy(id) &&
      steers(watchSession(id), stagedAttachment.value, interruptDefault.value)
    );
  });
  stopVerbRender?.();
  stopVerbRender = effect(() => {
    touch(steering, catalog);
    untracked(() => {
      if (isOpen() && slashQuery(input.value, input.selectionStart) !== null) {
        render();
      }
    });
  });
  onSSE("mcp_pool_changed", () => {
    mcpGen++;
    refreshMcpRows();
  });
  onSSE("slash_commands_changed", onSlashCommandsChanged);
  onBus(BUS_RECONCILE, loadSlashCatalog);
  stopChatFollow?.();
  stopChatFollow = effect(() => {
    const chat = watchActiveId();
    untracked(() => {
      if (chat !== menuChat) {
        menuChat = chat;
        catalog.value = [];
        catalogFor = null;
        catalogReady = false;
      }
      loadSlashCatalog();
    });
  });
}

// deadset:ignore DS1102 -- test seam: seeds the slash command catalog without a fetch
export function _setCatalogForTest(commands: readonly SlashCommand[], chatID = ""): void {
  catalog.value = commands;
  catalogFor = chatID;
  catalogReady = true;
}

// deadset:ignore DS1102 -- test seam: resets the slash command catalog
export function _resetCatalogForTest(): void {
  catalog.value = [];
  catalogFor = null;
  catalogReady = false;
}

/** Stop the re-render effect `initSlashMenu` starts, before a test removes the menu it reads. */
// deadset:ignore DS1102 -- test seam: stops the open menu's re-render effect
export function _stopSlashMenuForTest(): void {
  stopVerbRender?.();
  stopVerbRender = null;
  stopChatFollow?.();
  stopChatFollow = null;
}
