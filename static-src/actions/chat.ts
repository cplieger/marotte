import {
  apiAction,
  defineAction,
  ActionError,
  retryNetwork,
  REPLAY,
  RETRY_STANDARD,
  transportAction,
  IDEMPOTENCY_COMMAND_FIELD,
  API_TIMEOUT_MS,
} from "./index.js";
import type { ActionErrorLike } from "./index.js";
import { readDownload } from "./download.js";
import { exportFilename } from "../export-filename.js";
import { THINKING_OFF, thinkingIsOff } from "../effort.js";
import { getCachedModels } from "../model-list.js";
import { join as joinKey } from "@cplieger/keyenc";
import { failureText } from "./server-sentence.js";
import { errorAbout } from "./subject.js";
import {
  mayStillApply,
  retryUnlessStill,
  rolledBackWhileStill,
  stillOr,
} from "./still-applying.js";

import type {
  ChatHeader,
  PendingSteer,
  Session,
  SessionListResponse,
  TabSubject,
} from "../types.js";
import {
  decodeChatHeader,
  decodeEditContextResult,
  decodeSessionListResponse,
  decodeTabSubject,
} from "../wire/decoders.gen.js";
import {
  get,
  getActiveId,
  setActive,
  setSupervisedMode,
  setMessagingOff,
  setSecurityProfile,
  removeChat,
  reinsertSession,
  indexOfSession,
  setModel,
  setEffort,
  setThinkingChoice,
  setCurrentMode,
  turnLive,
  dropConfirmedSteers,
  restoreSteers,
  applyRun,
} from "../store.js";
import { runOfAnswer } from "../run-order.js";
import { send as transportSend, type ContextSubcommand, type SendResult } from "../transport.js";
import type {
  AlwaysReach,
  CloseImpact,
  EditContextResult,
  InterruptMode,
} from "../wire/types.gen.js";
import { impactRefusal } from "./close-impact.js";
import { createRefusal } from "./tabs.js";
import { seg } from "../path-segment.js";

const onChat = ({ chatID }: { readonly chatID: string }): string => chatID;

// `opID` is a dispatch argument (never minted in `run()`) so a retry past the Idempotency-Key TTL
// resolves via the server's op_id ledger (command/create_ledger.go). No `dedupe`: two clicks are
// two chats.

export const createChat = defineAction<{ opID: string; name?: string }, CreatedChat | null>({
  name: "chat.create",
  effect: "write",
  networkMode: "always",
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: async ({ opID, name }, signal, ctx) => {
    const r = await transportSend(
      {
        type: "create_chat",
        payload: {
          op_id: opID,
          ...(name === undefined || name === "" ? {} : { name }),
        },
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
      },
      { signal, reportSendState: false },
    );
    return chatFromReply(r, signal, "create a chat");
  },
  error: (_args, err) => createRefusal("Could not create a chat", err),
});

/** What a creating command committed: the chat and the tab opened for it in the same operation,
 *  adopted with no second `open_tab` round trip. `subject` is absent when no tab store is wired. */
export interface CreatedChat {
  chat: ChatHeader;
  subject?: TabSubject;
  version: number;
}

/** The chat a creating command returned; a reply with no chat throws even at HTTP 200. */
export function chatFromReply(r: SendResult, signal: AbortSignal, what: string): CreatedChat {
  if (!r.ok) {
    if (signal.aborted || r.code === "cancelled") {
      throw new ActionError("cancelled", { code: "cancelled" });
    }
    throw refusalOf(r, `send failed with status ${String(r.status)}`);
  }
  const body = r.body;
  if (typeof body !== "object" || body === null || !("chat" in body)) {
    throw new ActionError(`the server did not say which chat it created (${what})`, {
      status: r.status,
      code: "missing_chat",
    });
  }
  const rec = body as Record<string, unknown>;
  const version = rec["version"];
  return {
    chat: decodeChatHeader(rec["chat"]),
    ...(rec["subject"] === undefined || rec["subject"] === null
      ? {}
      : { subject: decodeTabSubject(rec["subject"]) }),
    // 0 when absent or malformed: below every real version, so the machine
    // treats the op as already covered.
    version: typeof version === "number" && Number.isFinite(version) ? version : 0,
  };
}

// No `chat.close` action: `close_tab` runs the same teardown server-side (`closeChatTeardown`).

// The app's ONLY chat delete path. With retention off a close deletes a non-empty chat; with it
// on the server keeps the chat until the purge window expires.

/** The record a delete removes, as its press read it: its identity (`Chat.Record`), its kind, and, when a Bot's
 *  setup was read, the spec version that read showed. */
export interface DeleteGuard {
  readonly record: string;
  readonly bot: boolean;
  readonly specVersion?: number;
}

export const deleteChat = defineAction<
  { id: string; impact: CloseImpact; guard: DeleteGuard },
  undefined,
  { session: Session; atIndex: number; wasActive: boolean }
>({
  name: "chat.delete",
  effect: "write",
  networkMode: "always",
  scope: ({ id }) => `chat:${id}`,
  dedupe: ({ id }) => joinKey("chat.delete", id),
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: async ({ id, impact, guard }, signal) => {
    const r = await transportSend(
      {
        type: "delete_chat",
        chat_id: id,
        payload: {
          impact,
          record: guard.record,
          bot: guard.bot,
          ...(guard.specVersion === undefined ? {} : { spec_version: guard.specVersion }),
        },
      },
      { signal, reportSendState: false },
    );
    if (r.ok) {
      return undefined;
    }
    if (signal.aborted || r.code === "cancelled") {
      throw new ActionError("cancelled", { code: "cancelled" });
    }
    const code = r.code ?? r.reason;
    throw impactRefusal(
      r,
      new ActionError(r.error ?? `send failed with status ${String(r.status)}`, {
        status: r.status,
        ...(code === undefined ? {} : { code }),
      }),
    );
  },
  optimistic: ({ id }) => {
    const session = get(id);
    if (session === undefined) {
      return undefined;
    }
    const atIndex = indexOfSession(id);
    const wasActive = getActiveId() === id;
    removeChat(id);
    return { session, atIndex, wasActive };
  },
  // If the server deleted but the response timed out, rollback reinserts a ghost session: a
  // chat_deleted arriving after the rollback removes it, one that arrived before leaves it.
  rollback: ({ id }, op) => {
    if (op === undefined) {
      return;
    }
    reinsertSession(op.session, op.atIndex);
    // Only while nothing chose another chat since the optimistic step cleared this one.
    if (op.wasActive && getActiveId() === "") {
      setActive(id);
    }
  },
  // Its one dispatcher (history.ts deleteRow) toasts every failure but a stale confirm, which it
  // asks again instead; a notification spec cannot stay quiet for one code.
  error: false,
});

export const setSupervised = transportAction<
  { chatID: string; enabled: boolean },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
  void,
  { prev: boolean }
>({
  name: "chat.set_supervised",
  effect: "write",
  idempotencyKey: true,
  replay: REPLAY,
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  command: ({ chatID, enabled }) => ({
    type: "set_supervised_mode",
    chat_id: chatID,
    payload: { enabled },
  }),
  ...rolledBackWhileStill(
    ({ chatID, enabled }) => {
      const session = get(chatID);
      if (session === undefined) {
        return undefined;
      }
      const prev: boolean = session.supervised_mode ?? false;
      setSupervisedMode(chatID, enabled);
      return { prev };
    },
    ({ chatID }, op) => {
      if (op !== undefined) {
        setSupervisedMode(chatID, op.prev);
      }
    },
  ),
  retryable: retryUnlessStill,
  retry: RETRY_STANDARD,
  error: errorAbout(
    onChat,
    stillOr("updating supervised mode", "Could not update supervised mode", "chat"),
  ),
});

// The server answers once the choice is recorded; a turn running now takes it when it ends.
export const setChatMessaging = transportAction<
  { chatID: string; enabled: boolean },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
  void,
  { prev: boolean }
>({
  name: "chat.set_messaging",
  effect: "write",
  idempotencyKey: true,
  replay: REPLAY,
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  command: ({ chatID, enabled }) => ({
    type: "set_chat_messaging",
    chat_id: chatID,
    payload: { enabled },
  }),
  optimistic: ({ chatID, enabled }) => {
    const session = get(chatID);
    if (session === undefined) {
      return undefined;
    }
    const prev = session.messaging_off ?? false;
    setMessagingOff(chatID, !enabled);
    return { prev };
  },
  rollback: ({ chatID }, op) => {
    if (op !== undefined) {
      setMessagingOff(chatID, op.prev);
    }
  },
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  error: errorAbout(onChat, "Could not update messages between chats"),
});

// The server reloads the chat's resident session on the new profile in the background; a turn running keeps the old
// one until it ends.
export const setChatProfile = transportAction<
  { chatID: string; profile: string },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
  void,
  { prev: string }
>({
  name: "chat.set_security_profile",
  effect: "write",
  idempotencyKey: true,
  replay: REPLAY,
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  command: ({ chatID, profile }) => ({
    type: "set_security_profile",
    chat_id: chatID,
    payload: { profile },
  }),
  ...rolledBackWhileStill(
    ({ chatID, profile }) => {
      const session = get(chatID);
      if (session === undefined) {
        return undefined;
      }
      const prev = session.security_profile ?? "";
      setSecurityProfile(chatID, profile);
      return { prev };
    },
    ({ chatID }, op) => {
      if (op !== undefined) {
        setSecurityProfile(chatID, op.prev);
      }
    },
  ),
  retryable: retryUnlessStill,
  retry: RETRY_STANDARD,
  error: errorAbout(
    onChat,
    stillOr("changing the security profile", "Could not change the security profile", "chat"),
  ),
});

/** The longest name the server accepts, in UTF-16 units (`marotte.MaxUserChatNameUnits`). */
export const MAX_CHAT_NAME_UNITS = 128;

/** A user's own chat name. No optimism: the tab label repaints from the
 *  server's `chat_updated`, and a refused name leaves the old one standing. */
export const renameChat = transportAction<{ chatID: string; name: string }>({
  name: "chat.rename",
  effect: "write",
  idempotencyKey: true,
  replay: REPLAY,
  networkMode: "always",
  scope: ({ chatID }) => `chat-name:${chatID}`,
  dedupe: ({ chatID, name }) => joinKey("chat.rename", chatID, name),
  command: ({ chatID, name }) => ({
    type: "rename_chat",
    chat_id: chatID,
    payload: { name },
  }),
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  error: errorAbout(onChat, "Couldn't rename the chat"),
});

/** The Kiro session zip can take KAS a while to assemble across a long chain. */
const SESSION_DOWNLOAD_TIMEOUT_MS = 120_000;

/** Download every Kiro session in the chat's chain as one zip
 *  (`GET /api/chats/{id}/kiro-session`). A fetch and a blob rather than an
 *  anchor, so a failure reaches the reader as a toast instead of a broken file. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
export const downloadKiroSession = defineAction<{ chatID: string; name: string }, void>({
  name: "chat.download_kiro_session",
  effect: "read",
  dedupe: ({ chatID }) => chatID,
  run: async ({ chatID, name }, signal) => {
    const blob = await readDownload(
      { method: "GET", path: `/api/chats/${seg(chatID)}/kiro-session` },
      signal,
      SESSION_DOWNLOAD_TIMEOUT_MS,
    );
    if (signal.aborted) {
      return;
    }
    const url = URL.createObjectURL(blob);
    try {
      const a = document.createElement("a");
      a.href = url;
      a.download = exportFilename(name, chatID, "kiro-session");
      document.body.appendChild(a);
      a.click();
      a.remove();
    } finally {
      URL.revokeObjectURL(url);
    }
  },
  error: errorAbout(onChat, "Couldn't download the Kiro session"),
});

/** Persists the unsent composer text server-side, so it follows the user across devices.
 *  Debounced 600ms, flushed on blur, chat switch and unload; silent and not retryable (the next
 *  keystroke supersedes it). `scope` is per COMPOSER: sharing `chat.send_prompt`'s `chat:<id>`
 *  scope would queue the send's own draft-clear behind the turn it started. Attachments share it,
 *  since `draft_changed` carries both fields. */
/** An MCP App view's suggested message, which the server places only in an empty draft (409 otherwise). */
export const suggestDraft = transportAction<{ chatID: string; text: string; source: string }>({
  name: "chat.suggest_draft",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `composer:${chatID}`,
  command: ({ chatID, text, source }) => ({
    type: "suggest_draft",
    chat_id: chatID,
    payload: { text, source },
  }),
  success: false,
  error: false,
});

export const setDraft = transportAction<{ chatID: string; text: string }>({
  name: "chat.set_draft",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `composer:${chatID}`,
  command: ({ chatID, text }) => ({
    type: "set_draft",
    chat_id: chatID,
    payload: { text },
  }),
  success: false,
  error: false,
});

/** Persists the paths staged beside a draft, with `setDraft`'s cadence, scope, silence and no
 *  retry. Paths only (the server reads each file at send time); sends the WHOLE list. */
export const setAttachments = transportAction<{ chatID: string; paths: string[] }>({
  name: "chat.set_attachments",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `composer:${chatID}`,
  command: ({ chatID, paths }) => ({
    type: "set_attachments",
    chat_id: chatID,
    payload: { paths },
  }),
  success: false,
  error: false,
});

/** Summarizes through KAS's native `compact` verb (typed `/compact` reaches the model as prose). The server answers
 *  once the call is under way; the dock's running row (`ChatHeader.compacting`), then kiro-cli's compaction entry or
 *  one toast, is the outcome. `idempotencyKey`: a double compact summarizes a summary. */
export const compactChat = defineAction<{ chatID: string }, undefined>({
  name: "chat.compact",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `compact:${chatID}`,
  idempotencyKey: true,
  run: async ({ chatID }, signal, ctx) => {
    const r = await transportSend(
      {
        type: "compact",
        chat_id: chatID,
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
      },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      throw refusalOf(r, `compact failed with status ${String(r.status)}`);
    }
  },
  success: false,
  error: errorAbout(onChat, stillOr("starting the compaction", "Compact failed", "chat")),
});

/** Runs one `/context` form on the chat's session, which the server opens when none is resident, and answers each
 *  path's outcome in KAS's words. No retry: a lost answer can hide an add that landed. `error: false`: the typed
 *  command shows every outcome as a chat notice. */
export const editContext = defineAction<
  { chatID: string; subcommand: ContextSubcommand; paths: readonly string[]; force: boolean },
  EditContextResult
>({
  name: "chat.edit_context",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `context:${chatID}`,
  run: async ({ chatID, subcommand, paths, force }, signal) => {
    const r = await transportSend(
      {
        type: "edit_context",
        chat_id: chatID,
        payload: {
          subcommand,
          ...(paths.length > 0 ? { paths } : {}),
          ...(force ? { force: true as const } : {}),
        },
      },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      throw refusalOf(r, `the context edit failed with status ${String(r.status)}`);
    }
    return decodeEditContextResult(r.body);
  },
  error: false,
});

/** A refused send as the ActionError a custom runner throws: the envelope's `reason` is its code,
 *  else the transport's failure class, so a caller branches on a value. */
function refusalOf(r: SendResult, fallback: string): ActionError {
  const opts: { status: number; code?: string } = { status: r.status };
  const code = r.reason ?? r.code;
  if (code !== undefined) {
    opts.code = code;
  }
  return new ActionError(r.error ?? fallback, opts);
}

/** Where one merge op stands, as the merge reply and the status read answer it
 *  (`internal/command/tangent_merge_record.go`). */
export type MergeAnswer =
  | { readonly state: "admitting" | "running" | "absent" }
  | { readonly state: "succeeded"; readonly parentChatID: string }
  | { readonly state: "failed"; readonly message: string };

/** Throws on a state it does not know and on a terminal answer missing what that state needs, so
 *  a malformed answer fails the read and leaves the merge for the next one. */
function decodeMergeAnswer(v: unknown): MergeAnswer {
  const rec = typeof v === "object" && v !== null ? (v as Record<string, unknown>) : {};
  const state = rec["state"];
  const text = (key: string): string => {
    const value = rec[key];
    if (typeof value !== "string" || value === "") {
      throw new TypeError(`merge answer: a ${String(state)} merge carries no ${key}`);
    }
    return value;
  };
  switch (state) {
    case "admitting":
    case "running":
    case "absent":
      return { state };
    case "succeeded":
      return { state, parentChatID: text("parent_chat_id") };
    case "failed":
      return { state, message: text("message") };
    default:
      throw new TypeError(`merge answer: unknown state ${JSON.stringify(state)}`);
  }
}

/** A lost reply, a transient status, or the op's first attempt still being admitted: a resend
 *  of the same op_id answers that attempt's state rather than starting another merge. */
function retryMerge(err: ActionErrorLike): boolean {
  return retryNetwork(err) || err.code === "in_progress";
}

/** Whether a failed merge was refused before the server accepted it: a 4xx no retry can change.
 *  Any other failure may be an accepted merge whose answer was lost. */
export function mergeRefused(err: ActionErrorLike): boolean {
  return err.status !== undefined && err.status >= 400 && err.status < 500 && !retryMerge(err);
}

/** A custom runner so the envelope's `reason` reaches {@link retryMerge}. No Idempotency-Key:
 *  the server's op_id record is what makes a resend safe. `error: false`: `mergeTangentChat`
 *  owns what the outcome tells the user. */
export const mergeTangent = defineAction<{ chatID: string; opID: string }, MergeAnswer>({
  name: "chat.merge_tangent",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  retryable: retryMerge,
  retry: RETRY_STANDARD,
  run: async ({ chatID, opID }, signal) => {
    const r: SendResult = await transportSend(
      { type: "merge_tangent", chat_id: chatID, payload: { op_id: opID } },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      throw refusalOf(r, `merge failed (${String(r.status)})`);
    }
    return decodeMergeAnswer(r.body);
  },
  error: false,
});

/** The server's word on one merge op, for an admission whose answer never arrived. */
export const readMergeStatus = apiAction<{ chatID: string; opID: string }, MergeAnswer>({
  name: "chat.merge_status",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: ({ chatID, opID }) => ({
    method: "GET",
    path: `/api/chats/${seg(chatID)}/merges/${seg(opID)}`,
  }),
  decode: decodeMergeAnswer,
  error: false,
});

/** Removes one queued follow-up. An id no row carries is success on the server,
 *  because two devices can discard the same row. */
export const unqueuePrompt = transportAction<{ chatID: string; messageID: string }>({
  name: "chat.unqueue_prompt",
  effect: "write",
  idempotencyKey: true,
  replay: REPLAY,
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  dedupe: (args) => joinKey("chat.unqueue_prompt", args.chatID, args.messageID),
  command: ({ chatID, messageID }) => ({
    type: "unqueue_prompt",
    chat_id: chatID,
    payload: { message_id: messageID },
  }),
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  error: errorAbout(onChat, "Could not remove the follow-up"),
});

/** The queue's Resume: the rows the reader's stop paused go in order, as if the reader had sent a message. */
export const resumeQueue = transportAction<{ chatID: string }>({
  name: "chat.resume_queue",
  effect: "write",
  idempotencyKey: true,
  replay: REPLAY,
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  dedupe: ({ chatID }) => joinKey("chat.resume_queue", chatID),
  command: ({ chatID }) => ({ type: "resume_queue", chat_id: chatID }),
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  error: errorAbout(onChat, "Could not resume the queue"),
});

/** Sends one queued follow-up next. `stop` is the `run.cancel` the row's arrow was drawn against: the
 *  server stops that turn only while it is still the lone live turn, whose close then sends the row,
 *  and an empty `stop` moves the row and stops nothing. No scope: like cancel, it must not queue
 *  behind an in-flight send. `idempotencyKey`: a retry must not stop the turn the first attempt
 *  opened for this row. `error: false`: the dock reports a refusal in the server's words. Resolves
 *  true when the server stopped nothing. */
export const sendQueuedNow = defineAction<
  { chatID: string; messageID: string; stop: string },
  boolean
>({
  name: "chat.send_queued_now",
  effect: "write",
  networkMode: "always",
  idempotencyKey: true,
  dedupe: (args) => joinKey("chat.send_queued_now", args.chatID, args.messageID),
  run: async ({ chatID, messageID, stop }, signal, ctx) => {
    const r = await transportSend(
      {
        type: "send_queued_now",
        chat_id: chatID,
        payload: { message_id: messageID, stop },
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
      },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      throw refusalOf(r, `send failed with status ${String(r.status)}`);
    }
    applyRun(chatID, runOfAnswer(r.body));
    return !stopped(r);
  },
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  error: false,
});

/** Drops every steer KAS still holds (`_session/steer/clear`) without cancelling the turn.
 *  Optimistic. Only CONFIRMED entries go: a `pending` one has no server id to address. */
export const clearSteers = transportAction<
  { chatID: string },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
  void,
  { chatID: string; removed: readonly PendingSteer[] }
>({
  name: "chat.clear_steers",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  command: ({ chatID }) => ({ type: "steer_clear", chat_id: chatID }),
  optimistic: ({ chatID }) => ({ chatID, removed: dropConfirmedSteers(chatID) }),
  // The removed entries exist only on the optimistic result; `undefined` means none were taken.
  rollback: (_args, op) => {
    if (op !== undefined) {
      restoreSteers(op.chatID, op.removed);
    }
  },
  error: errorAbout(onChat, "Could not discard"),
});

/** Delete ONE dock row. The wire has no per-steer removal, so the server clears KAS's buffer and
 *  resends the kept rows as one steer; nothing is drawn here. A refusal is an `ActionError` with
 *  the server's sentence, status and `reason`, so Edit can tell a refusal from a lost reply.
 *  Deduped per row. */
/** Deletes one dock row, or with `queue` hands it back to the chat's queue as a follow-up. */
export const removeSteer = defineAction<
  { chatID: string; steerID: string; queue?: true },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
  void
>({
  name: "chat.remove_steer",
  effect: "write",
  networkMode: "always",
  scope: ({ chatID }) => `chat:${chatID}`,
  dedupe: ({ chatID, steerID, queue }) =>
    joinKey("chat.remove_steer", chatID, steerID, queue === true ? "queue" : "delete"),
  error: false,
  run: async ({ chatID, steerID, queue }, signal) => {
    const r: SendResult = await transportSend(
      {
        type: "steer_remove",
        chat_id: chatID,
        payload: { steer_id: steerID, ...(queue === true && { queue }) },
      },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      throw refusalOf(r, `delete failed (${String(r.status)})`);
    }
  },
});

// A chat with a resident session switches in place (session/set_mode); an empty chat applies it at
// the first prompt.

export const setMode = transportAction<
  { chatID: string; modeID: string },
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
  void,
  { prev: string }
>({
  name: "chat.set_mode",
  effect: "write",
  idempotencyKey: true,
  replay: REPLAY,
  scope: ({ chatID }) => `chat:${chatID}`,
  command: ({ chatID, modeID }) => ({
    type: "set_mode",
    chat_id: chatID,
    payload: { mode_id: modeID },
  }),
  ...rolledBackWhileStill(
    ({ chatID, modeID }) => {
      const session = get(chatID);
      if (session === undefined) {
        return undefined;
      }
      const prev = session.current_mode_id;
      setCurrentMode(chatID, modeID);
      return { prev };
    },
    ({ chatID }, op) => {
      if (op !== undefined) {
        setCurrentMode(chatID, op.prev);
      }
    },
  ),
  retryable: retryUnlessStill,
  retry: RETRY_STANDARD,
  error: errorAbout(onChat, stillOr("switching mode", "Could not switch mode", "chat")),
});

/** The History picker's inventory, through the GENERATED decoder so an absent per-list verdict
 *  cannot read as success. */
export const loadSessions = apiAction<
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
  void,
  SessionListResponse
>({
  name: "chat.load_sessions",
  effect: "read",
  dedupe: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: () => ({ method: "GET", path: "/api/sessions" }),
  decode: decodeSessionListResponse,
  error: "Could not load previous sessions",
});

/** A created tangent. `fresh` is the reply's `outcome: "fresh"`: the tangent holds none of the
 *  parent's conversation. */
export interface ForkedChat extends CreatedChat {
  fresh: boolean;
}

// The server makes the parent's session resident and calls `session/fork`; nothing is copied
// client-side. `messageID` forks after that prompt's turn instead of at the head; a branch the
// agent refuses fails rather than opening fresh. `opID` stops a retry forking twice.

export const forkChat = defineAction<
  { opID: string; parentChatID: string; title?: string; messageID?: string },
  ForkedChat | null
>({
  name: "chat.fork",
  effect: "write",
  networkMode: "always",
  idempotencyKey: true,
  retryable: retryUnlessStill,
  retry: RETRY_STANDARD,
  run: async ({ opID, parentChatID, title, messageID }, signal, ctx) => {
    const r = await transportSend(
      {
        type: "fork_chat",
        payload: {
          parent_chat_id: parentChatID,
          op_id: opID,
          ...(title === undefined ? {} : { title }),
          ...(messageID === undefined ? {} : { message_id: messageID }),
        },
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
      },
      { signal, reportSendState: false },
    );
    const created = chatFromReply(r, signal, "start a tangent");
    return { ...created, fresh: (r.body as Record<string, unknown>)["outcome"] === "fresh" };
  },
  error: ({ messageID }, err) =>
    mayStillApply(err)
      ? "Still starting the tangent; its tab appears when kiro-cli answers"
      : failureText(
          err,
          messageID === undefined ? "Could not start a tangent" : "Could not branch from this turn",
        ),
});

/** Whether a stop's answer says it stopped something (`{"stopped": true}`). */
function stopped(r: SendResult): boolean {
  const body = r.body;
  return (
    typeof body === "object" && body !== null && (body as { stopped?: unknown }).stopped === true
  );
}

// No scope: cancel must not queue behind an in-flight sendPrompt. `target` is the `run.cancel` the
// control was drawn against, so the server stops that entry or nothing; `lead` is the send-now
// arrow's steer, which the turn-end resend orders first. Not optimistic: the composer's Cancel
// follows the answer's `run`. Resolves true when the server stopped nothing.

export const cancelTurn = defineAction<{ chatID: string; target?: string; lead?: string }, boolean>(
  {
    name: "chat.cancel_turn",
    effect: "write",
    run: async ({ chatID, target, lead }, signal) => {
      const payload = {
        ...(target !== undefined && target !== "" ? { target } : {}),
        ...(lead !== undefined && lead !== "" ? { lead } : {}),
      };
      const r = await transportSend(
        {
          type: "cancel",
          chat_id: chatID,
          ...(Object.keys(payload).length > 0 ? { payload } : {}),
        },
        { signal, reportSendState: false },
      );
      if (!r.ok) {
        throw refusalOf(r, `send failed with status ${String(r.status)}`);
      }
      applyRun(chatID, runOfAnswer(r.body));
      return !stopped(r);
    },
    retryable: retryNetwork,
    retry: RETRY_STANDARD,
    error: errorAbout(onChat, "Could not cancel turn"),
  },
);

// defineAction: the caller needs a boolean. Rollback restores the previous model and tier. The key rides every
// retry, so a retry of a switch that landed replays its answer rather than re-running it.

export const switchModel = defineAction<
  { chatID: string; model: string; effort?: string },
  boolean,
  { prev: string; prevEffort: string; thinking: string; thinkingActive: string }
>({
  name: "chat.switch_model",
  effect: "write",
  scope: ({ chatID }) => `chat:${chatID}`,
  idempotencyKey: true,
  retryable: retryUnlessStill,
  retry: RETRY_STANDARD,
  ...rolledBackWhileStill(
    ({ chatID, model, effort }) => {
      const session = get(chatID);
      if (session === undefined) {
        return undefined;
      }
      // A move made during a turn becomes `pending_model` and the turn keeps running on the old
      // model, which the badge carries; a stop kept on the model in force lands at once, mid-turn too.
      const moves = model !== session.model && !turnLive(session);
      const off = effort === THINKING_OFF.id;
      const tier = !off && effort !== undefined && (moves || model === session.model);
      if (!moves && !off && !tier) {
        return undefined;
      }
      const thinkingActive = session.thinking_active ?? "";
      const op = {
        prev: session.model,
        prevEffort: session.effort ?? "",
        thinking: session.thinking_choice ?? "",
        thinkingActive,
      };
      if (moves) {
        setModel(chatID, model);
      }
      if (off) {
        setThinkingChoice(chatID, "off", thinkingActive === "" ? "" : "off");
      } else if (tier) {
        // The header echo corrects a tier the new model does not offer. A tier turns thinking on.
        setEffort(chatID, effort);
        if (thinkingIsOff(get(chatID), getCachedModels())) {
          setThinkingChoice(chatID, "on", thinkingActive === "" ? "" : "on");
        }
      }
      return op;
    },
    ({ chatID }, op) => {
      if (op !== undefined) {
        setModel(chatID, op.prev);
        setEffort(chatID, op.prevEffort);
        setThinkingChoice(chatID, op.thinking, op.thinkingActive);
      }
    },
  ),
  run: async ({ chatID, model, effort }, signal, ctx) => {
    // The switcher button's bindLoadingState shows progress.
    const r = await transportSend(
      {
        type: "switch_model",
        chat_id: chatID,
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
        payload: effort === undefined ? { model } : { model, effort },
      },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      if (signal.aborted || r.code === "cancelled") {
        throw new ActionError("cancelled", { code: "cancelled" });
      }
      throw refusalOf(r, `send failed with status ${String(r.status)}`);
    }
    return true;
  },
  error: errorAbout(onChat, stillOr("switching model", "Could not switch model", "chat")),
});

// The server answers where the message went (`as`) and the run order after it (`run`), at the take's
// turn open or at once when it queued. Returns "sent" (it started), "steered", "queued", or a 409's
// class: "prompt_only" (prompt-only text it would steer), "full" (the queue is
// at its cap), "gone" (chat_not_found), "closed" (chat_closed), "resent" (the sign-in's resend
// already sent these words), a `SendRefused` (a Bot's
// bot_draft or bot_closed), "starting" (starting, or any other 409); null otherwise.
// `error: false`: transport.send already toasts.

interface SendPromptArgs {
  chatID: string;
  text: string;
  messageID: string;
  model: string;
  attachments?: readonly unknown[];
  /** The label of a message marotte writes on the user's behalf; never set on a typed one. */
  displayText?: string;
  /** The text is resolved only by a turn of its own (a catalog command, a context reference). */
  promptOnly?: boolean;
  /** What the prompt does beside a running turn; absent leaves it to the instance's setting. */
  interruptMode?: InterruptMode;
  /** Sent from the message box: the only thing the server records a typed message from (PromptCommand.Composer). */
  composer?: boolean;
}

/** A 409 a Bot's state answers, in the server's sentence: not created yet, or closed. */
export interface SendRefused {
  readonly refused: "bot_draft" | "bot_closed";
  readonly words: string;
}

export type SendPromptAnswer =
  | "sent"
  | "steered"
  | "queued"
  | "prompt_only"
  | "full"
  | "starting"
  | "gone"
  | "closed"
  | "resent"
  | SendRefused;

/** The answer's `as`: where the server put the message. */
function placedAs(body: unknown): "sent" | "steered" | "queued" {
  const as = typeof body === "object" && body !== null ? (body as { as?: unknown }).as : undefined;
  return as === "steered" ? "steered" : as === "queued" ? "queued" : "sent";
}

export const sendPrompt = defineAction<SendPromptArgs, SendPromptAnswer>({
  name: "chat.send_prompt",
  effect: "write",
  scope: ({ chatID }) => `chat:${chatID}`,
  idempotencyKey: true,
  run: async (args, signal, ctx) => {
    const {
      chatID,
      text,
      messageID,
      model,
      attachments,
      displayText,
      promptOnly,
      interruptMode,
      composer,
    } = args;
    const r = await transportSend(
      {
        type: "prompt",
        chat_id: chatID,
        // Top level, where transport.send reads it to build the
        // Idempotency-Key header — not inside `payload`.
        ...(ctx?.idempotencyKey !== undefined
          ? { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }
          : {}),
        payload: {
          text,
          message_id: messageID,
          model,
          display_text: displayText,
          prompt_only: promptOnly === true ? true : undefined,
          interrupt_mode: interruptMode,
          composer: composer === true ? true : undefined,
          attachments:
            attachments !== undefined && attachments.length > 0 ? attachments : undefined,
        },
      },
      { signal, reportSendState: true, timeoutMs: API_TIMEOUT_MS },
    );
    if (r.ok) {
      applyRun(chatID, runOfAnswer(r.body));
      return placedAs(r.body);
    }
    if (r.status === 409) {
      // Keyed on the reason, never the error text.
      switch (r.reason) {
        case "prompt_only":
          return "prompt_only";
        case "full":
          return "full";
        case "chat_not_found":
          // A tombstoned chat: there is no record to prompt.
          return "gone";
        case "chat_closed":
          // The chat was closed, so the send never runs; the text stays as its draft.
          return "closed";
        case "resent":
          return "resent";
        case "bot_draft":
        case "bot_closed": {
          const words = r.error ?? "This Bot cannot take a message now";
          return { refused: r.reason, words: words.charAt(0).toUpperCase() + words.slice(1) };
        }
        case "starting":
        default:
          return "starting";
      }
    }
    throw new ActionError(r.error ?? "send failed", {
      status: r.status,
      ...(r.code !== undefined ? { code: r.code } : {}),
    });
  },
  error: false, // send-state.ts is the surface
});

// Scope is per request: two pending asks in one chat are independent.

/** The Go sentinel `errAlreadyAnswered` (internal/command/validate.go), served
 *  as 409 `{"error":"already_answered"}`. Matched by value; no generated
 *  constant exists for a command error body. */
const ALREADY_ANSWERED = "already_answered";

/** The Go sentinel `errAskWithdrawn`, served as 410 `{"error":"ask_withdrawn"}`. Matched by value,
 *  like `ALREADY_ANSWERED`. */
const ASK_WITHDRAWN = "ask_withdrawn";

/** Answered, `superseded` (another surface answered first; the server takes one answer per id,
 *  so intent was met; silent, as decision-dock.ts announces it), `withdrawn` (the ask settled
 *  before the answer reached the agent; its own settlement retires the card), or failed. A custom
 *  runner, because `transportAction`'s `run()` throws on every `!ok`. */
type DecisionAnswer = "answered" | "superseded" | "withdrawn";

async function answerDecision(
  cmd: { type: string; chat_id: string; payload: Record<string, unknown> },
  signal: AbortSignal,
  idempotencyKey: string | undefined,
): Promise<DecisionAnswer> {
  const withKey =
    idempotencyKey !== undefined ? { ...cmd, [IDEMPOTENCY_COMMAND_FIELD]: idempotencyKey } : cmd;
  const r = await transportSend(withKey as Parameters<typeof transportSend>[0], {
    signal,
    reportSendState: false,
  });
  if (r.ok) {
    return "answered";
  }
  if (r.status === 409 && r.error === ALREADY_ANSWERED) {
    return "superseded";
  }
  if (r.status === 410 && r.error === ASK_WITHDRAWN) {
    return "withdrawn";
  }
  const code = r.reason ?? r.code;
  throw new ActionError(r.error ?? `send failed with status ${String(r.status)}`, {
    status: r.status,
    ...(code !== undefined ? { code } : {}),
  });
}

export const respondPermission = defineAction<
  {
    chatID: string;
    requestID: number;
    optionID: string;
    /** A turn approval's per-action verdicts: KAS's action id → keep. Absent
     *  on an ordinary tool permission. Every offered action must appear —
     *  an omitted id is a silent rollback, not "no opinion". */
    fileDecisions?: Record<string, boolean>;
    /** The deny note, on a reject_once answer only. */
    rejectionReason?: string;
    /** The pattern an always answer saves as a rule, on an always answer only. */
    alwaysResource?: string;
    /** What that rule covers, one of the ask's offered reaches; absent saves it for the user. */
    alwaysReach?: AlwaysReach;
  },
  DecisionAnswer
>({
  name: "chat.respond_permission",
  effect: "write",
  scope: ({ chatID, requestID }) => `perm:${chatID}:${String(requestID)}`,
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: (
    { chatID, requestID, optionID, fileDecisions, rejectionReason, alwaysResource, alwaysReach },
    signal,
    ctx,
  ) =>
    answerDecision(
      {
        type: "permission_response",
        chat_id: chatID,
        payload: {
          request_id: requestID,
          option_id: optionID,
          ...(fileDecisions !== undefined ? { file_decisions: fileDecisions } : {}),
          ...(rejectionReason !== undefined ? { rejection_reason: rejectionReason } : {}),
          ...(alwaysResource !== undefined ? { always_resource: alwaysResource } : {}),
          ...(alwaysReach !== undefined ? { always_reach: alwaysReach } : {}),
        },
      },
      signal,
      ctx?.idempotencyKey,
    ),
  // Reached only by a real failure: a superseded answer returns normally.
  error: errorAbout(onChat, "Could not send permission response"),
});

export const respondElicitation = defineAction<
  {
    chatID: string;
    requestID: number;
    action: "accept" | "decline" | "cancel";
    content?: Record<string, unknown>;
  },
  DecisionAnswer
>({
  name: "chat.respond_elicitation",
  effect: "write",
  scope: ({ chatID, requestID }) => `elicit:${chatID}:${String(requestID)}`,
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: ({ chatID, requestID, action, content }, signal, ctx) =>
    answerDecision(
      {
        type: "elicitation_response",
        chat_id: chatID,
        payload:
          action === "accept" && content !== undefined
            ? { request_id: requestID, action, content }
            : { request_id: requestID, action },
      },
      signal,
      ctx?.idempotencyKey,
    ),
  error: errorAbout(onChat, "Could not send elicitation response"),
});

export const respondUserInput = defineAction<
  {
    chatID: string;
    requestID: number;
    action: "answered" | "dismissed";
    answer?: string;
  },
  DecisionAnswer
>({
  name: "chat.respond_user_input",
  effect: "write",
  scope: ({ chatID, requestID }) => `user-input:${chatID}:${String(requestID)}`,
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: ({ chatID, requestID, action, answer }, signal, ctx) =>
    answerDecision(
      {
        type: "user_input_response",
        chat_id: chatID,
        payload:
          action === "answered" && answer !== undefined
            ? { request_id: requestID, action, answer }
            : { request_id: requestID, action },
      },
      signal,
      ctx?.idempotencyKey,
    ),
  error: errorAbout(onChat, "Could not send your answer"),
});
