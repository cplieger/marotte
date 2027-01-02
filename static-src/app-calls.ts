// The rows under an MCP App card for the tool calls its view ran: the record's `app_call` entries for the card's
// (turn, tool_call_id), and the live `asking` and `running` state the server broadcasts but never persists.

import { effect, el, signal, touch, type Signal } from "@cplieger/reactive";
import { formatSize } from "./files-shared.js";
import { get, messagesVersionOf } from "./store.js";
import { payloadOf } from "./turns.js";
import type { Entry } from "./types.js";
import type { AppCallStatePayload, AppCallStatus, EntryAppCall } from "./wire/types.gen.js";

interface AppCallFold {
  rows: EntryAppCall[];
  /** The sum of the card's counter entries: calls past the per-card bound, filed without a row. */
  more: number;
  /** A mount's started counter has no end row: calls past the bound ran and their count was never filed. */
  uncounted: boolean;
}

/** The card's filed calls in the order they started, each as its last row says: a call that reached the engine
 *  files a started row and then an end row, and so does a mount's counter once a call past the bound ran. A call
 *  id is unique in the chat's record, so every lane is read. */
export function foldAppCalls(entries: readonly Entry[], toolCallID: string): AppCallFold {
  const byCall = new Map<string, EntryAppCall>();
  const counters = new Map<string, EntryAppCall>();
  for (const e of entries) {
    const p = e.kind === "app_call" ? payloadOf(e, "app_call") : undefined;
    if (p?.tool_call_id !== toolCallID) {
      continue;
    }
    (p.more !== undefined ? counters : byCall).set(p.call_id ?? e.id, p);
  }
  let more = 0;
  let uncounted = false;
  for (const c of counters.values()) {
    more += c.more ?? 0;
    uncounted ||= c.status === "started";
  }
  return { rows: [...byCall.values()], more, uncounted };
}

type LiveCalls = ReadonlyMap<string, AppCallStatePayload>;

const live = new Map<string, Signal<LiveCalls>>();

function cardKey(chatID: string, turn: string, toolCallID: string): string {
  return `${chatID}\u0000${turn}\u0000${toolCallID}`;
}

function liveOf(key: string): Signal<LiveCalls> {
  let s = live.get(key);
  if (s === undefined) {
    s = signal<LiveCalls>(new Map());
    live.set(key, s);
  }
  return s;
}

function dropLive(chatID: string, turn: string, toolCallID: string, callID: string): void {
  const s = live.get(cardKey(chatID, turn, toolCallID));
  if (s?.peek().has(callID) !== true) {
    return;
  }
  const next = new Map(s.peek());
  next.delete(callID);
  s.value = next;
}

/** Seat an `app_call_state` frame; a status past `asking` and `running` drops the live row. */
export function noteAppCallState(chatID: string, p: AppCallStatePayload): void {
  if (p.status !== "asking" && p.status !== "running") {
    dropLive(chatID, p.turn, p.tool_call_id, p.call_id);
    return;
  }
  const s = liveOf(cardKey(chatID, p.turn, p.tool_call_id));
  s.value = new Map(s.peek()).set(p.call_id, p);
}

/** A filed `app_call` ends its call's live row, unless it is the started row filed before the call runs. */
export function settleAppCall(chatID: string, entry: Entry): void {
  const p = payloadOf(entry, "app_call");
  if (p?.call_id !== undefined && p.status !== "started") {
    dropLive(chatID, entry.turn, p.tool_call_id, p.call_id);
  }
}

export function forgetAppCalls(chatID: string): void {
  for (const [key, s] of live) {
    if (key.startsWith(`${chatID}\u0000`)) {
      s.value = new Map();
      live.delete(key);
    }
  }
}

/** A transport gap loses the frames that would end a live row; each call's `app_call` entry still files it. The
 *  signals stay, so a mounted card keeps the one it watches. */
export function clearLiveAppCalls(): void {
  for (const s of live.values()) {
    s.value = new Map();
  }
}

const TOOLTIP = "Ran from the app; the model did not see it";

function statusLabel(status: AppCallStatus | undefined, by: EntryAppCall["decided_by"]): string {
  switch (status) {
    case "asking":
      return "waiting for your answer";
    case "running":
      return "running";
    case "done":
      return "done";
    case "error":
      return "failed";
    case "cancelled":
      return "cancelled";
    case "refused":
      return "refused by the engine";
    case "started":
      return "no outcome recorded";
    case "unknown":
      return "cancelled, outcome unknown";
    case "denied":
      return by === "user"
        ? "denied by you"
        : by === "bot-floor"
          ? "denied: no one can answer in this chat"
          : "denied by policy";
    case undefined:
      return "";
  }
}

function row(tool: string | undefined, label: string): HTMLElement {
  return el(
    "li",
    { className: "tool-app-call", title: TOOLTIP },
    el("code", {}, tool ?? ""),
    el("span", { className: "tool-app-call-status" }, label),
  );
}

interface AppCallRows {
  root: HTMLElement;
  dispose(): void;
}

/** The card's call list, redrawn when the chat's record or the card's live state moves. */
export function appCallRows(card: {
  chatID: string;
  turn: string;
  toolCallID: string;
}): AppCallRows {
  const root = el("ul", {
    className: "tool-app-calls",
    "aria-label": "App tool calls",
    hidden: true,
  });
  const state = liveOf(cardKey(card.chatID, card.turn, card.toolCallID));
  let drawn = "";
  const stop = effect(() => {
    touch(messagesVersionOf(card.chatID));
    const entries = get(card.chatID)?.turns.get(card.turn)?.entries ?? [];
    const { rows, more, uncounted } = foldAppCalls(entries, card.toolCallID);
    const now = state.value;
    const filed = new Set(rows.map((r) => r.call_id));
    const running = [...now.values()].filter((p) => !filed.has(p.call_id));
    const key = JSON.stringify([rows, more, uncounted, [...now.values()]]);
    if (key === drawn) {
      return;
    }
    drawn = key;
    const label = (r: EntryAppCall): string => {
      const shown =
        r.status === "started" && r.call_id !== undefined ? now.get(r.call_id) : undefined;
      if (shown === undefined && r.limit_bytes !== undefined) {
        return `failed: the result of ${formatSize(r.result_bytes ?? 0)} is over the limit of ${formatSize(r.limit_bytes)}`;
      }
      return shown === undefined
        ? statusLabel(r.status, r.decided_by)
        : statusLabel(shown.status, undefined);
    };
    const items = [
      ...rows.map((r) => row(r.tool, label(r))),
      ...running.map((p) => row(p.tool, statusLabel(p.status, undefined))),
    ];
    if (more > 0) {
      items.push(
        el(
          "li",
          { className: "tool-app-call", title: TOOLTIP },
          (uncounted ? "at least " : "") +
            (more === 1 ? "1 more app call" : `${String(more)} more app calls`) +
            (uncounted ? "; the count was not recorded" : ""),
        ),
      );
    }
    root.replaceChildren(...items);
    root.hidden = items.length === 0;
  });
  return { root, dispose: stop };
}
