// A fake marotte for the Bot setup screens: it answers the Bot commands and reads as the real server does, checks
// every save's base_version as `lockedBotSave` does and mints rule and trigger ids. The caller mocks
// `../transport.js` (`send`, `newOpID`); this installs the answers on that mock and on the API seam.
import { vi } from "vitest";
import { configureApi } from "@cplieger/reactive/actions";
import indexHtml from "../../static/index.html?raw";
import { send as transportSend, type SendResult } from "../transport.js";
import { defaultUsage } from "../store.js";
import { IDLE_RUN } from "../run-order.js";
import { CATALOG } from "./rule-phrases.js";
import type { Session } from "../types.js";
import type {
  BotMemoryText,
  BotSetup,
  BotState,
  ChatHeader,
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
  op_id?: string;
  rules?: { rule_id?: string; spec: RuleSpec }[];
  base_version: number;
  memory: boolean;
  start?: boolean;
  supervised?: boolean;
}

interface TestRequest {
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

export const server = {
  setup: setupOf("draft", []),
  setupReads: 0,
  catalog: CATALOG as RuleCatalog,
  /** The next bot_save answers this instead of saving. */
  refuseNext: null as SendResult | null,
  /** The next bot_save waits on this before it answers. */
  holdNext: null as Deferred | null,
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
  /** The next bot_set_paused answers this instead of ok. */
  pauseRefusal: null as SendResult | null,
};

export function resetServer(): void {
  server.setup = setupOf("draft", []);
  server.setupReads = 0;
  server.catalog = CATALOG;
  server.refuseNext = null;
  server.holdNext = null;
  server.holdSetup = null;
  server.failSetup = 0;
  server.runNow = { outcome: "fired", reason: undefined };
  server.tests = [];
  server.testAnswer = { outcome: "fire", text: "", leaves: [], wait: {} };
  server.pauseRefusal = null;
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

export const commands = (type: string): { chat_id?: string; payload: SavePayload }[] =>
  mockSend.mock.calls
    .map(([cmd]) => cmd as { type: string; chat_id?: string; payload: SavePayload })
    .filter((c) => c.type === type);

export const saves = (): SavePayload[] => commands("bot_save").map((c) => c.payload);

async function answerSave(chatID: string, p: SavePayload): Promise<SendResult> {
  const hold = server.holdNext;
  server.holdNext = null;
  if (hold !== null) {
    await hold.promise;
  }
  const refused = server.refuseNext;
  server.refuseNext = null;
  if (refused !== null) {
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
  let minted = 0;
  const kept = (p.rules ?? []).map((r) => {
    const id = r.rule_id ?? `R-new-${String(++minted)}`;
    const triggers = r.spec.triggers.map((t, i) =>
      t.id === "" || t.id.startsWith("new:") ? { ...t, id: `T-new-${String(i)}` } : t,
    );
    return { id, spec: { ...r.spec, triggers }, status: {} };
  });
  server.setup = {
    ...server.setup,
    name: p.name,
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
  return {
    ok: true,
    status: 200,
    body: {
      ok: true,
      chat: header(chatID, "active"),
      spec_version: bot.spec_version + 1,
      ...(p.rules === undefined
        ? {}
        : {
            rule_ids: kept.map((r) => r.id),
            trigger_ids: kept.map((r) => r.spec.triggers.map((t) => t.id)),
          }),
    },
  };
}

export function installServer(): void {
  mockSend.mockImplementation(async (raw) => {
    const cmd = raw as { type: string; chat_id?: string; payload: unknown };
    switch (cmd.type) {
      case "create_chat":
        return { ok: true, status: 200, body: { ok: true, chat: header("c-draft", "draft") } };
      case "bot_save":
        return answerSave(cmd.chat_id ?? "", cmd.payload as SavePayload);
      case "bot_rule_run_now":
        return { ok: true, status: 200, body: { ok: true, ...server.runNow } };
      case "bot_set_paused": {
        const refused = server.pauseRefusal;
        server.pauseRefusal = null;
        return refused ?? { ok: true, status: 200, body: { ok: true } };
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
