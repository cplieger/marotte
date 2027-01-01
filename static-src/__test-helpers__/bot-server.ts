// A fake marotte for the Bot setup screens: it answers the Bot commands and reads as the real server does, checks
// every save's base_version as `lockedBotSave` does, keeps the rule and trigger ids a save sends and refuses a missing
// or repeated one, and replays a command's answer for a repeated Idempotency-Key as the header middleware does. The
// caller mocks `../transport.js` (`send`, `newOpID`); this installs the answers on that mock and on the API seam.
import { vi } from "vitest";
import { configureApi } from "@cplieger/reactive/actions";
import indexHtml from "../../static/index.html?raw";
import { send as transportSend, type SendResult } from "../transport.js";
import { defaultUsage } from "../store.js";
import { IDLE_RUN } from "../run-order.js";
import { forgesList } from "./forge-rows.js";
import { CATALOG } from "./rule-phrases.js";
import type { Session } from "../types.js";
import type {
  BotMemoryText,
  BotSetup,
  BotState,
  ChatHeader,
  ConfiguredForge,
  Rule,
  RuleCatalog,
  RuleCond,
  RuleSpec,
  RuleTestAnswer,
  RuleTrigger,
} from "../wire/types.gen.js";

export const mockSend = vi.mocked(transportSend);

export const CHECK_IN_PROMPT =
  "Re-read your goal and your memory file, check the workflows you launched, then take the next step toward the goal. If nothing is due, answer in one line and stop.";

export const every = (minutes: number, id = "T1"): RuleTrigger => ({
  every: { anchor: "idle", minutes },
  id,
  kind: "every",
});

export function checkIn(over: Partial<RuleSpec> = {}, trigger: RuleTrigger = every(120)): RuleSpec {
  return {
    name: "Check in on the goal",
    prompt: CHECK_IN_PROMPT,
    triggers: [trigger],
    enabled: true,
    ...over,
  };
}

/** A rule the simple choices cannot express: two triggers and a nested AND with an OR inside it. */
export const NESTED: RuleSpec = {
  condition: {
    op: "any",
    children: [
      {
        op: "all",
        children: [
          { leaf: { by: { triggers: ["T1"] }, kind: "triggered_by" } },
          {
            op: "any",
            children: [
              { leaf: { kind: "bot_busy", not: true } },
              { leaf: { kind: "bot_waiting" } },
            ],
          },
        ],
      },
      { leaf: { by: { triggers: ["T2"] }, kind: "triggered_by" } },
    ],
  } satisfies RuleCond,
  name: "Release notes",
  prompt: "Draft release notes for what merged since the last run.",
  triggers: [
    { at: { days: "weekdays", time: "09:00", weekdays: [1, 2, 3, 4, 5] }, id: "T1", kind: "at" },
    { every: { anchor: "last", minutes: 360 }, id: "T2", kind: "every" },
  ],
  enabled: true,
};

export const rule = (id: string, spec: RuleSpec): Rule => ({ id, spec, status: {} });

interface SavePayload {
  name: string;
  goal: string;
  steering?: string;
  model?: string;
  effort?: string;
  rules?: { rule_id: string; spec: RuleSpec }[];
  base_version: number;
  memory: boolean;
  start?: boolean;
  supervised?: boolean;
}

interface TestRequest {
  readonly rule_id?: string;
  readonly spec: RuleSpec;
  readonly trigger_id: string;
  readonly sample?: Record<string, unknown>;
  readonly use_last?: boolean;
}

interface Deferred {
  readonly promise: Promise<void>;
  readonly resolve: () => void;
}

export function deferred(): Deferred {
  let resolve = (): void => undefined;
  const promise = new Promise<void>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

export function setupOf(state: BotState, rules: Rule[], over: Partial<BotSetup> = {}): BotSetup {
  return {
    bot: {
      goal:
        state === "draft" ? "" : "Triage my inbox chats each morning and tell me what needs me.",
      spec_version: 3,
      memory: true,
      rules,
      ...(state === "draft" ? {} : { steering: "Answer in French.", started_at: 1 }),
    },
    name: state === "draft" ? "New Bot" : "Inbox triage",
    record: "r-0123456789abcdef01234567",
    model: "claude-sonnet-4.5",
    effort: "high",
    engine: {},
    supervised: false,
    ...over,
  };
}

/** Each Idempotency-Key's first answer below 500 other than a 429, the answers the header middleware keeps. */
const answered = new Map<string, SendResult>();

export const server = {
  setup: setupOf("draft", []),
  setupReads: 0,
  /** The git accounts GET /api/forges answers. */
  forges: [] as ConfiguredForge[],
  catalog: CATALOG as RuleCatalog,
  /** kiro-cli's chat.defaultModel as GET /api/kiro-settings answers it, "" for Kiro's own default. */
  kiroDefaultModel: "",
  /** The next bot_save waits on this before it answers. */
  holdNext: null as Deferred | null,
  /** The next bot_save saves, then waits on this before its answer leaves. */
  holdReply: null as Deferred | null,
  /** bot_save answers these first, in order, instead of saving. */
  refusals: [] as SendResult[],
  /** How many of the next bot_save attempts never reach the server: each answers a network failure. */
  loseSaves: 0,
  /** How many of the next bot_save attempts are handled but lose their answer on the way back. */
  dropReplies: 0,
  /** The kept answers are gone before each bot_save, as after a restart or past the replay window. */
  forgetKeys: false,
  /** The next setup read answers the setup as it was asked for, once this resolves. */
  holdSetup: null as Deferred | null,
  /** How many of the next setup reads answer 500. */
  failSetup: 0,
  runNow: { outcome: "fired", reason: undefined as string | undefined },
  memory: {
    text: "# Memory\n\nThe inbox has three senders worth a reply.\n",
    bytes: 4096,
    updated_at: 1,
  } as BotMemoryText,
  tests: [] as TestRequest[],
  /** What POST /rules/test answers: a body, or a refusal with its status. */
  testAnswer: { outcome: "fire", text: "", leaves: [], wait: {} } as
    RuleTestAnswer | { status: number; body: unknown },
  /** The next POST /rules/test answers once this resolves. */
  holdTest: null as Deferred | null,
  /** The next bot_set_paused answers this instead of a bare ok. */
  pauseAnswer: null as SendResult | null,
  /** Every POST /api/bots/{id}/import, as sent. */
  imports: [] as { path: string; contentType: string; body: string; bytes: number[] }[],
  /** What POST /api/bots/{id}/import answers. */
  importAnswer: { status: 200, body: {} } as { status: number; body: unknown },
  /** Every GET /api/bots/{id}/export, its path and query as sent. */
  exports: [] as string[],
  /** What GET /api/bots/{id}/export answers: the file's text, or a refusal's JSON body. */
  exportAnswer: { status: 200, body: "" } as { status: number; body: string },
};

export function resetServer(): void {
  server.setup = setupOf("draft", []);
  server.setupReads = 0;
  server.forges = [];
  server.catalog = CATALOG;
  server.kiroDefaultModel = "";
  server.holdNext = null;
  server.holdReply = null;
  server.refusals = [];
  server.loseSaves = 0;
  server.dropReplies = 0;
  server.forgetKeys = false;
  answered.clear();
  server.holdSetup = null;
  server.failSetup = 0;
  server.runNow = { outcome: "fired", reason: undefined };
  server.tests = [];
  server.testAnswer = { outcome: "fire", text: "", leaves: [], wait: {} };
  server.holdTest = null;
  server.pauseAnswer = null;
  server.imports = [];
  server.importAnswer = { status: 200, body: {} };
  server.exports = [];
  server.exportAnswer = { status: 200, body: "" };
}

function header(id: string, state: BotState): ChatHeader {
  return {
    id,
    name: state === "draft" ? "New Bot" : server.setup.name,
    model: "claude-sonnet-4.5",
    usage: defaultUsage(),
    created_at: 0,
    updated_at: 0,
    turn_count: 0,
    run: IDLE_RUN,
    bot: {
      state,
      idle_minutes: 0,
      rules: 1,
      rules_version: 1,
      spec_version: server.setup.bot?.spec_version ?? 0,
    },
  };
}

interface SentCommand {
  type: string;
  chat_id?: string;
  payload: SavePayload;
  idempotency_key?: string;
}

export const commands = (type: string): SentCommand[] =>
  mockSend.mock.calls.map(([cmd]) => cmd as SentCommand).filter((c) => c.type === type);

export const saves = (): SavePayload[] => commands("bot_save").map((c) => c.payload);

/** The draft's starter rule as the server mints it. */
export const STARTER: Rule = rule(
  "starterrule234567starterab",
  checkIn({}, every(120, "startertrig23")),
);

const NETWORK_DOWN: SendResult = { ok: false, status: 0, error: "Network error", code: "network" };

/** What every rule the payload sends names wrong: a missing id, or one sent twice in the Bot. */
function idErrors(
  rules: readonly { rule_id: string; spec: RuleSpec }[],
): { field: string; error: string }[] {
  const ruleIDs = new Set<string>();
  const triggerIDs = new Set<string>();
  return rules.flatMap((r, i) => {
    const errs: { field: string; error: string }[] = [];
    if (r.rule_id === "" || ruleIDs.has(r.rule_id)) {
      errs.push({ field: `rules[${String(i)}].rule_id`, error: "needs its own id" });
    }
    ruleIDs.add(r.rule_id);
    r.spec.triggers.forEach((t, j) => {
      if (t.id === "" || triggerIDs.has(t.id)) {
        errs.push({
          field: `rules[${String(i)}].triggers[${String(j)}].id`,
          error: "needs its own id",
        });
      }
      triggerIDs.add(t.id);
    });
    return errs;
  });
}

/** The record part of a setup read, as a save answers it. */
function savedSetup(s: BotSetup): BotSetup {
  return { ...structuredClone(s), engine: {} };
}

async function applySave(chatID: string, p: SavePayload): Promise<SendResult> {
  const hold = server.holdNext;
  server.holdNext = null;
  if (hold !== null) {
    await hold.promise;
  }
  const refused = server.refusals.shift();
  if (refused !== undefined) {
    return refused;
  }
  const bot = server.setup.bot;
  if (bot === null || p.base_version !== bot.spec_version) {
    return {
      ok: false,
      status: 409,
      reason: "bot_changed",
      error: "this Bot was changed elsewhere",
    };
  }
  const fields = idErrors(p.rules ?? []);
  if (fields.length > 0) {
    return {
      ok: false,
      status: 400,
      reason: "bot_invalid",
      error: "this Bot's setup has errors",
      body: { error: "this Bot's setup has errors", reason: "bot_invalid", fields },
    };
  }
  const status = new Map((bot.rules ?? []).map((r) => [r.id, r.status]));
  const kept = (p.rules ?? []).map((r) => ({
    id: r.rule_id,
    spec: r.spec,
    status: status.get(r.rule_id) ?? {},
  }));
  const started = p.start === true || (bot.started_at ?? 0) > 0;
  server.setup = {
    ...server.setup,
    name: p.name.trim(),
    ...(p.model === undefined ? {} : { model: p.model }),
    ...(p.effort === undefined ? {} : { effort: p.effort }),
    ...(p.supervised === undefined ? {} : { supervised: p.supervised }),
    bot: {
      ...bot,
      goal: p.goal,
      ...(p.steering === undefined ? {} : { steering: p.steering }),
      memory: p.memory,
      spec_version: bot.spec_version + 1,
      ...(p.rules === undefined ? {} : { rules: kept }),
      ...(p.start === true ? { started_at: 1 } : {}),
    },
  };
  delete server.setup.bot?.changed_by;
  const answer: SendResult = {
    ok: true,
    status: 200,
    body: {
      ok: true,
      chat: header(chatID, started ? "active" : "draft"),
      spec_version: bot.spec_version + 1,
      setup: savedSetup(server.setup),
    },
  };
  const reply = server.holdReply;
  server.holdReply = null;
  if (reply !== null) {
    await reply.promise;
  }
  return answer;
}

async function answerSave(
  chatID: string,
  p: SavePayload,
  key: string | undefined,
): Promise<SendResult> {
  if (server.loseSaves > 0) {
    server.loseSaves--;
    return NETWORK_DOWN;
  }
  if (server.forgetKeys) {
    answered.clear();
  }
  let r = key === undefined ? undefined : answered.get(key);
  if (r === undefined) {
    r = await applySave(chatID, p);
    if (key !== undefined && r.status < 500 && r.status !== 429) {
      answered.set(key, r);
    }
  }
  if (server.dropReplies > 0) {
    server.dropReplies--;
    return NETWORK_DOWN;
  }
  return r;
}

/** The Idempotency-Key each bot_save attempt carried, in order. */
export const saveKeys = (): (string | undefined)[] =>
  commands("bot_save").map((c) => c.idempotency_key);

const realFetch = globalThis.fetch.bind(globalThis);

/** The Bot file routes, which the page reads through `fetch` rather than the API seam; every other request goes on. */
async function fileRoutes(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const req = new Request(input, init);
  const url = new URL(req.url, location.href);
  if (/^\/api\/bots\/[^/]+\/import$/.test(url.pathname) && req.method === "POST") {
    const bytes = new Uint8Array(await req.arrayBuffer());
    server.imports.push({
      path: url.pathname,
      contentType: req.headers.get("content-type") ?? "",
      body: new TextDecoder().decode(bytes),
      bytes: [...bytes],
    });
    const a = server.importAnswer;
    return new Response(JSON.stringify(a.body), {
      status: a.status,
      headers: { "content-type": "application/json" },
    });
  }
  if (/^\/api\/bots\/[^/]+\/export$/.test(url.pathname) && req.method === "GET") {
    server.exports.push(url.pathname + url.search);
    const a = server.exportAnswer;
    return new Response(a.body, {
      status: a.status,
      headers: { "content-type": "application/json" },
    });
  }
  if (url.pathname === "/api/kiro-settings" && req.method === "GET") {
    return new Response(
      JSON.stringify({ settings: { "chat.defaultModel": server.kiroDefaultModel } }),
      { status: 200, headers: { "content-type": "application/json" } },
    );
  }
  return realFetch(input, init);
}

export function installServer(): void {
  vi.stubGlobal("fetch", fileRoutes);
  mockSend.mockImplementation(async (raw) => {
    const cmd = raw as {
      type: string;
      chat_id?: string;
      payload: unknown;
      idempotency_key?: string;
    };
    switch (cmd.type) {
      case "create_chat":
        return { ok: true, status: 200, body: { ok: true, chat: header("c-draft", "draft") } };
      case "bot_save":
        return answerSave(cmd.chat_id ?? "", cmd.payload as SavePayload, cmd.idempotency_key);
      case "bot_rule_run_now":
        return { ok: true, status: 200, body: { ok: true, ...server.runNow } };
      case "bot_set_paused": {
        const answer = server.pauseAnswer;
        server.pauseAnswer = null;
        return answer ?? { ok: true, status: 200, body: { ok: true } };
      }
      case "bot_clear_memory":
        server.memory = { text: "# Memory\n\n", bytes: 10, updated_at: 2 };
        server.setup = { ...server.setup, memory_file: { bytes: 10, updated_at: 2 } };
        return { ok: true, status: 200, body: { ok: true } };
      default:
        return { ok: false, status: 500, error: `unexpected ${cmd.type}` };
    }
  });
  configureApi({
    fetchFn: async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      const path = new URL(url, location.href).pathname;
      const json = (body: unknown, status = 200): Response =>
        new Response(JSON.stringify(body), {
          status,
          headers: { "content-type": "application/json" },
        });
      if (path === "/api/forges") {
        return json(forgesList(server.forges));
      }
      if (path === "/api/bots/rule-catalog") {
        return json(server.catalog);
      }
      if (/^\/api\/bots\/[^/]+\/setup$/.test(path)) {
        server.setupReads++;
        if (server.failSetup > 0) {
          server.failSetup--;
          return json({ error: "internal error" }, 500);
        }
        const read = structuredClone(server.setup);
        const hold = server.holdSetup;
        server.holdSetup = null;
        if (hold !== null) {
          await hold.promise;
        }
        return json(read);
      }
      if (/^\/api\/bots\/[^/]+\/memory$/.test(path)) {
        return json(server.memory);
      }
      if (/^\/api\/bots\/[^/]+\/rules\/test$/.test(path) && init?.method === "POST") {
        server.tests.push(JSON.parse(String(init.body)) as TestRequest);
        const a = server.testAnswer;
        const hold = server.holdTest;
        server.holdTest = null;
        if (hold !== null) {
          await hold.promise;
        }
        return "status" in a ? json(a.body, a.status) : json(a);
      }
      return new Response("{}", { status: 404 });
    },
  });
}

/** `#chat-view` as `static/index.html` authors it, in a desktop-sized box. */
export function mountChatView(): HTMLElement {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  const view = doc.getElementById("chat-view");
  if (view === null) {
    throw new Error("index.html has no #chat-view");
  }
  const box = document.createElement("div");
  box.style.cssText =
    "position:fixed;inset:0 auto auto 0;inline-size:1100px;block-size:900px;display:flex;";
  const imported = document.importNode(view, true) as HTMLElement;
  imported.style.cssText = "flex:1;display:flex;flex-direction:column;min-inline-size:0;";
  box.appendChild(imported);
  document.body.appendChild(box);
  return box;
}

/** `session(id, bot)` as the header reads once a write the screen did not make moved the Bot's version. */
export function movedSession(id: string, bot: BotState, version: number): Session {
  const s = session(id, bot);
  return s.bot === undefined ? s : { ...s, bot: { ...s.bot, spec_version: version } };
}

/** The server's setup after a write beside the screen: `over` applied and the version moved by one. */
export function writeBeside(over: Partial<BotSetup> = {}): number {
  const bot = server.setup.bot as NonNullable<BotSetup["bot"]>;
  const version = bot.spec_version + 1;
  server.setup = { ...server.setup, ...over, bot: { ...bot, ...over.bot, spec_version: version } };
  return version;
}

export function session(id: string, bot?: BotState): Session {
  return {
    id,
    name: bot === undefined ? id : bot === "draft" ? "New Bot" : "Inbox triage",
    model: "claude-sonnet-4.5",
    acp_session_id: "",
    current_mode_id: "",
    supervised_mode: false,
    usage: defaultUsage(),
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
    ...(bot === undefined
      ? {}
      : { bot: { state: bot, idle_minutes: 0, rules: 1, rules_version: 1, spec_version: 0 } }),
  };
}
