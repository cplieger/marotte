import { describe, it, expect, afterEach, vi } from "vitest";
import { BUS_COMMAND_FAILED, onBus } from "./bus.js";
import { defaultUsage, setSessions } from "./store.js";
import { saveCommand } from "./actions/bots.js";
import { send, type BotSavePayload } from "./transport.js";
import type { Session } from "./types.js";

function session(id: string, name: string): Session {
  return {
    id,
    name,
    model: "",
    acp_session_id: "",
    current_mode_id: "",
    supervised_mode: false,
    usage: defaultUsage(),
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
  setSessions([]);
});

describe("send's failure event", () => {
  it("names the chat as it was when the command went out, after its row is gone", async () => {
    setSessions([session("c1", "Fix the parser")]);
    vi.stubGlobal("fetch", () => {
      setSessions([]);
      return Promise.resolve(
        new Response(JSON.stringify({ error: "at capacity" }), { status: 503 }),
      );
    });
    const failed: { chatID: string; chatName: string; message: string }[] = [];
    const off = onBus(BUS_COMMAND_FAILED, (p) => failed.push(p));

    await send({ type: "cancel", chat_id: "c1" });
    off();

    expect(failed).toEqual([{ chatID: "c1", chatName: "Fix the parser", message: "at capacity" }]);
  });
});

describe("the command request", () => {
  it("asks for JSON and does not follow a redirect", async () => {
    const calls: RequestInit[] = [];
    vi.stubGlobal("fetch", (_url: string, init: RequestInit) => {
      calls.push(init);
      return Promise.resolve(new Response("{}", { status: 200 }));
    });

    await send({ type: "cancel", chat_id: "c1" });

    expect(calls).toHaveLength(1);
    expect(calls[0]?.redirect).toBe("manual");
    expect(new Headers(calls[0]?.headers).get("Accept")).toBe("application/json");
  });

  it("sends a bot_save's body as saveCommand with no key encodes it, the key in its header", async () => {
    const calls: RequestInit[] = [];
    vi.stubGlobal("fetch", (_url: string, init: RequestInit) => {
      calls.push(init);
      return Promise.resolve(new Response("{}", { status: 200 }));
    });
    const payload: BotSavePayload = { name: "Bot", goal: "Watch", memory: false, base_version: 3 };

    await send(saveCommand("c1", payload, "key-1"));

    expect(calls[0]?.body).toBe(JSON.stringify(saveCommand("c1", payload, undefined)));
    expect(new Headers(calls[0]?.headers).get("Idempotency-Key")).toBe("key-1");
  });

  it("fails a redirected command with its error", async () => {
    // fetch with redirect "manual" answers a 3xx as this opaque, status-0 response, whose headers
    // the browser filters to none.
    const opaque = {
      type: "opaqueredirect",
      ok: false,
      status: 0,
      headers: new Headers(),
      json: () => Promise.reject(new SyntaxError("opaque")),
    };
    vi.stubGlobal("fetch", () => Promise.resolve(opaque));
    const failed: { message: string }[] = [];
    const off = onBus(BUS_COMMAND_FAILED, (p) => failed.push(p));

    const r = await send({ type: "cancel", chat_id: "c1" });
    off();

    expect(r).toMatchObject({
      ok: false,
      status: 0,
      code: "redirect",
      error: "Request redirected",
    });
    expect(failed.map((p) => p.message)).toEqual(["Request redirected"]);
  });
});
