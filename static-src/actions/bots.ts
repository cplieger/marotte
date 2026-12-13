import {
  ActionError,
  apiAction,
  defineAction,
  retryNetwork,
  RETRY_STANDARD,
  IDEMPOTENCY_COMMAND_FIELD,
} from "./index.js";
import { apiPostRawOrError } from "../api-client.js";
import { exportFilename } from "../export-filename.js";
import { readDownload, saveBlob } from "./download.js";
import {
  decodeBotImportAnswer,
  decodeBotMemoryText,
  decodeBotSetup,
  decodeRuleCatalog,
  decodeRuleTestAnswer,
} from "../wire/decoders.gen.js";
import type {
  BotImportAnswer,
  BotMemoryText,
  BotSetup,
  PressOutcome,
  RuleCatalog,
  RuleSpec,
  RuleTestAnswer,
} from "../wire/types.gen.js";
import { seg } from "../path-segment.js";
import { send as transportSend, type BotSavePayload, type SendResult } from "../transport.js";
import { chatFromReply, type CreatedChat } from "./chat.js";
import { failedTo, failureText } from "./server-sentence.js";
import { createRefusal } from "./tabs.js";

// `opID` is a dispatch argument for the reason `chat.create` gives: a retry past the Idempotency-Key TTL
// resolves through the server's op_id ledger to the draft the first attempt made.

/** A Bot draft and the tab opened for it, as `chat.create` answers a chat; null when refused. */
export const createBot = defineAction<{ opID: string }, CreatedChat | null>({
  name: "bot.create",
  effect: "write",
  networkMode: "always",
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: async ({ opID }, signal, ctx) => {
    const r = await transportSend(
      {
        type: "create_chat",
        payload: { op_id: opID, bot: true },
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
      },
      { signal, reportSendState: false },
    );
    return chatFromReply(r, signal, "create a Bot");
  },
  error: (_args, err) => createRefusal("Could not create a Bot", err),
});

/** What a pause stopped (the Bot's turn, its runs) or a resume continued; a field the answer leaves out reads as zero,
 *  false or "". `continueError` is a resume's carry-on refusal, "" when it went out or none was owed. */
export interface BotPauseAnswer {
  readonly turnStopped: boolean;
  readonly runsStopped: number;
  readonly runsResumed: number;
  readonly runsNotResumed: number;
  readonly continueError: string;
}

function pauseAnswer(body: unknown): BotPauseAnswer {
  const o = typeof body === "object" && body !== null ? (body as Record<string, unknown>) : {};
  const count = (key: string): number => {
    const v = o[key];
    return typeof v === "number" ? v : 0;
  };
  const continueError = o["continue_error"];
  return {
    turnStopped: o["turn_stopped"] === true,
    runsStopped: count("runs_stopped"),
    runsResumed: count("runs_resumed"),
    runsNotResumed: count("runs_not_resumed"),
    continueError: typeof continueError === "string" ? continueError : "",
  };
}

/** Pause or resume a created Bot; what it stopped or continued once the server has. */
export const pauseBot = defineAction<{ chatID: string; paused: boolean }, BotPauseAnswer>({
  name: "bot.pause",
  effect: "write",
  networkMode: "always",
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: async ({ chatID, paused }, signal, ctx) => {
    const r = await transportSend(
      {
        type: "bot_set_paused",
        chat_id: chatID,
        payload: { paused },
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
      },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      const code = r.reason ?? r.code;
      throw new ActionError(
        r.error ?? `pause failed with status ${String(r.status)}`,
        code === undefined ? { status: r.status } : { status: r.status, code },
      );
    }
    return pauseAnswer(r.body);
  },
  error: ({ paused }, err) =>
    failureText(err, paused ? "Could not pause the Bot" : "Could not resume the Bot"),
});

/** What the Bot holds (its rules, its memory file); null when the read failed. */
export const loadBotSetup = apiAction<string, BotSetup>({
  name: "bot.load_setup",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: (id) => ({ method: "GET", path: `/api/bots/${seg(id)}/setup` }),
  decode: decodeBotSetup,
  error: "Could not read this Bot",
});

/** `loadBotSetup` with no toast, for a caller that reports a failed read itself; null when it failed. */
export const readBotSetup = apiAction<string, BotSetup>({
  name: "bot.read_setup",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: (id) => ({ method: "GET", path: `/api/bots/${seg(id)}/setup` }),
  decode: decodeBotSetup,
  error: false,
});

/** The Bot's memory file as the Bot reads it; null when the read failed. */
export const loadBotMemory = apiAction<string, BotMemoryText>({
  name: "bot.load_memory",
  effect: "read",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: (id) => ({ method: "GET", path: `/api/bots/${seg(id)}/memory` }),
  decode: decodeBotMemoryText,
  error: "Could not read this Bot's memory",
});

/** Put the Bot's memory file back to its starting note; true once it is. */
export const clearBotMemory = defineAction<string, boolean>({
  name: "bot.clear_memory",
  effect: "write",
  networkMode: "always",
  idempotencyKey: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: async (chatID, signal, ctx) => {
    const r = await transportSend(
      {
        type: "bot_clear_memory",
        chat_id: chatID,
        ...(ctx?.idempotencyKey === undefined
          ? {}
          : { [IDEMPOTENCY_COMMAND_FIELD]: ctx.idempotencyKey }),
      },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      const code = r.reason ?? r.code;
      throw new ActionError(
        r.error ?? `clear memory failed with status ${String(r.status)}`,
        code === undefined ? { status: r.status } : { status: r.status, code },
      );
    }
    return true;
  },
  error: "Could not clear the memory",
});

/** The trigger kinds, states and phrases the rule editors draw; one read serves every screen. */
export const loadRuleCatalog = apiAction<
  // eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args
  void,
  RuleCatalog
>({
  name: "bot.load_rule_catalog",
  effect: "read",
  dedupe: true,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  request: () => ({ method: "GET", path: "/api/bots/rule-catalog" }),
  decode: decodeRuleCatalog,
  error: "Could not read the rule choices",
});

/** One refused field of a 400 `bot_invalid`, by its payload path ("goal", "rules[0].triggers[0].every.minutes"). */
export interface BotFieldError {
  readonly field: string;
  readonly error: string;
}

/** What a bot_save answered: the saved Bot as a setup read gives it, or the refusal; `kickoffError` is the start's
 *  kickoff failure, "" when it went out. */
export type BotSaveResult =
  | {
      readonly ok: true;
      readonly version: number;
      readonly setup: BotSetup;
      readonly kickoffError: string;
    }
  | {
      readonly ok: false;
      readonly status: number;
      readonly reason: string;
      readonly error: string;
      readonly fields: readonly BotFieldError[];
    };

function fieldErrors(body: unknown): BotFieldError[] {
  const fields =
    typeof body === "object" && body !== null ? (body as Record<string, unknown>)["fields"] : null;
  if (!Array.isArray(fields)) {
    return [];
  }
  return fields.flatMap((f: unknown) => {
    const o = typeof f === "object" && f !== null ? (f as Record<string, unknown>) : {};
    const field = o["field"];
    const error = o["error"];
    return typeof field === "string" && typeof error === "string" ? [{ field, error }] : [];
  });
}

/** A saved answer that does not decode throws: the save landed, and the caller's read settles it. */
function saveAnswer(r: SendResult): BotSaveResult {
  if (!r.ok) {
    return {
      ok: false,
      status: r.status,
      reason: r.reason ?? r.code ?? "",
      error: r.error ?? "",
      fields: fieldErrors(r.body),
    };
  }
  const body =
    typeof r.body === "object" && r.body !== null ? (r.body as Record<string, unknown>) : {};
  const version = body["spec_version"];
  if (typeof version !== "number") {
    throw new TypeError("bot_save answered no spec_version");
  }
  const kickoff = body["kickoff_error"];
  return {
    ok: true,
    version,
    setup: decodeBotSetup(body["setup"]),
    kickoffError: typeof kickoff === "string" ? kickoff : "",
  };
}

/** The command a save sends; with no `key` it encodes to the exact /api/command body, which the page measures
 *  against the server's bound before sending it. */
export function saveCommand(
  chatID: string,
  payload: BotSavePayload,
  key: string | undefined,
): {
  type: "bot_save";
  chat_id: string;
  payload: BotSavePayload;
  [IDEMPOTENCY_COMMAND_FIELD]?: string;
} {
  return {
    type: "bot_save",
    chat_id: chatID,
    payload,
    ...(key === undefined ? {} : { [IDEMPOTENCY_COMMAND_FIELD]: key }),
  };
}

/** Write a Bot's whole setup under `key`, which names this one exact payload: the framework resends a request that
 *  never answered under it, and the server replays its first answer. A refusal is answered, not thrown, because
 *  each screen shows it beside its field. */
export const saveBot = defineAction<
  { chatID: string; payload: BotSavePayload; key: string },
  BotSaveResult
>({
  name: "bot.save",
  effect: "write",
  networkMode: "always",
  idempotencyKey: ({ key }) => key,
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: async ({ chatID, payload }, signal, ctx) => {
    const r = await transportSend(saveCommand(chatID, payload, ctx?.idempotencyKey), {
      signal,
      reportSendState: false,
    });
    if (!r.ok && r.status === 0) {
      throw new ActionError(r.error ?? "the save got no answer", {
        status: 0,
        code: r.code ?? "network",
      });
    }
    return saveAnswer(r);
  },
  error: false,
});

/** What a dry run answered: the rule's outcome, or a refusal the panel shows (a 400's fields, a 429's wait). */
type RuleTestResult =
  | { readonly ok: true; readonly answer: RuleTestAnswer }
  | {
      readonly ok: false;
      readonly error: string;
      readonly retryAfterMs: number;
      readonly fields: readonly BotFieldError[];
    };

/** Dry-run `spec` with one event, sending nothing (POST /api/bots/{id}/rules/test); null when unreachable. With no
 *  `sample` it tests the trigger's last real event. */
export const testRule = apiAction<
  {
    chatID: string;
    ruleID: string;
    spec: RuleSpec;
    triggerID: string;
    sample?: Record<string, unknown>;
  },
  RuleTestResult
>({
  name: "bot.rule_test",
  effect: "read",
  request: ({ chatID, ruleID, spec, triggerID, sample }) => ({
    method: "POST",
    path: `/api/bots/${seg(chatID)}/rules/test`,
    body: {
      rule_id: ruleID,
      spec,
      trigger_id: triggerID,
      ...(sample === undefined ? { use_last: true } : { sample }),
    },
  }),
  decode: (data) => ({ ok: true, answer: decodeRuleTestAnswer(data) }),
  decodeError: (info) => {
    if (info.status !== 400 && info.status !== 429) {
      return undefined;
    }
    const body =
      typeof info.body === "object" && info.body !== null
        ? (info.body as Record<string, unknown>)
        : {};
    const wait = body["retry_after_ms"];
    return {
      kind: "success",
      value: {
        ok: false,
        error: info.message,
        retryAfterMs: typeof wait === "number" ? wait : 0,
        fields: fieldErrors(info.body),
      },
    };
  },
  error: false,
});

const RUN_NOW_TOAST: Readonly<Record<Exclude<PressOutcome, "failed">, (reason: string) => string>> =
  {
    fired: () => "Sent to the Bot",
    queued: () => "Waiting: the Bot is working",
    skipped: (reason) => `Skipped: ${reason}`,
  };

/** Fire one saved rule now, as a real event; `opID` makes the press its event id, so a retry is the same press. */
export const runRuleNow = defineAction<
  { chatID: string; ruleID: string; opID: string },
  { outcome: Exclude<PressOutcome, "failed">; reason: string }
>({
  name: "bot.rule_run_now",
  effect: "write",
  networkMode: "always",
  retryable: retryNetwork,
  retry: RETRY_STANDARD,
  run: async ({ chatID, ruleID, opID }, signal) => {
    const r = await transportSend(
      { type: "bot_rule_run_now", chat_id: chatID, payload: { rule_id: ruleID, op_id: opID } },
      { signal, reportSendState: false },
    );
    if (!r.ok) {
      const code = r.reason ?? r.code;
      throw new ActionError(
        r.error ?? `run now failed with status ${String(r.status)}`,
        code === undefined ? { status: r.status } : { status: r.status, code },
      );
    }
    const body =
      typeof r.body === "object" && r.body !== null ? (r.body as Record<string, unknown>) : {};
    const outcome = body["outcome"];
    const reason = typeof body["reason"] === "string" ? body["reason"] : "";
    if (outcome === "failed") {
      throw new ActionError(reason === "" ? "the rule could not be evaluated" : reason);
    }
    if (outcome !== "fired" && outcome !== "queued" && outcome !== "skipped") {
      throw new TypeError(`run now answered an unknown outcome ${String(outcome)}`);
    }
    return { outcome, reason };
  },
  success: (_args, { outcome, reason }) => RUN_NOW_TOAST[outcome](reason),
  error: "Could not run the rule",
});

const BOT_FILE_TIMEOUT_MS = 30_000;

/** Download a started Bot's file (GET /api/bots/{id}/export) under its name; a refusal is a toast. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
export const exportBot = defineAction<{ chatID: string; name: string }, void>({
  name: "bot.export",
  effect: "read",
  dedupe: ({ chatID }) => chatID,
  run: async ({ chatID, name }, signal) => {
    const blob = await readDownload(
      { method: "GET", path: `/api/bots/${seg(chatID)}/export` },
      signal,
      BOT_FILE_TIMEOUT_MS,
      true,
    );
    if (!signal.aborted) {
      saveBlob(blob, exportFilename(name, chatID, "marotte-bot"));
    }
  },
  error: failedTo("Couldn't export this Bot"),
});

/** What an import answered: the file as the draft takes it, or a refusal's sentence and fields. */
type BotImportResult =
  | { readonly ok: true; readonly answer: BotImportAnswer }
  | { readonly ok: false; readonly error: string; readonly fields: readonly BotFieldError[] };

/** Check a Bot file's bytes, sent undecoded, against a draft (POST /api/bots/{id}/import), which writes nothing. */
export const importBotFile = defineAction<{ chatID: string; bytes: ArrayBuffer }, BotImportResult>({
  name: "bot.import",
  effect: "read",
  run: async ({ chatID, bytes }, signal) => {
    const r = await apiPostRawOrError(
      `/api/bots/${seg(chatID)}/import`,
      bytes,
      "application/json",
      signal,
      BOT_FILE_TIMEOUT_MS,
    );
    if (r.ok) {
      return { ok: true, answer: decodeBotImportAnswer(r.data) };
    }
    if (r.code === "cancelled") {
      throw new ActionError("Request cancelled", { code: "cancelled" });
    }
    return { ok: false, error: r.error, fields: fieldErrors(r.body) };
  },
  error: false,
});
