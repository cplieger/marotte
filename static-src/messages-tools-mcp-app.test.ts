// A tool card whose MCP tool names an app view mounts that view's region below its header, against the REAL
// card and host; only the network is faked.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ToolCall } from "./types.js";

// The real chrome reaches `scroll.ts`, which throws on a missing id at module load.
for (const id of ["messages", "messages-wrap", "messages-wrap-outer", "chat-view"]) {
  if (document.getElementById(id) === null) {
    const d = document.createElement("div");
    d.id = id;
    document.body.appendChild(d);
  }
}
const scrollBottom = document.createElement("div");
scrollBottom.id = "scroll-bottom";
scrollBottom.appendChild(document.createElement("span"));
document.body.appendChild(scrollBottom);

const {
  mountToolCallCard,
  disposeToolSlot,
  disposeAllToolEffects,
  suspendToolEffectsFor,
  resumeToolEffectsFor,
} = await import("./messages-tools.js");
const { ensureToolCallSig } = await import("./store-signals.js");
const { noteAppCallState } = await import("./app-calls.js");

interface Sent {
  method: string;
  path: string;
  body: unknown;
}

let sent: Sent[] = [];
let host: HTMLElement;
// The mount answer's running mark, and the settle route's answer.
let mountRunning = false;
let settle: () => Response;

const app = {
  server_name: "weather",
  tool_name: "forecast",
  resource_uri: "ui://weather/forecast",
};

function call(id: string, tc: Partial<ToolCall>): ToolCall {
  return {
    id,
    title: "forecast",
    kind: "other",
    status: "completed",
    ts: 0,
    tool_name: "forecast",
    ...tc,
  } as ToolCall;
}

function mounts(): Sent[] {
  return sent.filter((s) => s.method === "POST" && s.path.endsWith("/mcp-apps"));
}

function settles(): string[] {
  return sent.filter((s) => s.method === "GET" && s.path.endsWith("/settle")).map((s) => s.path);
}

function deletes(): string[] {
  return sent.filter((s) => s.method === "DELETE").map((s) => s.path);
}

// The host mounts lazily, so a test scrolls the region in as a reader would.
function shown(card: HTMLElement): HTMLElement {
  host.appendChild(card);
  inView(card);
  return card;
}

function inView(card: HTMLElement): void {
  card.querySelector(".tool-mcp-app")?.scrollIntoView();
}

beforeEach(() => {
  sent = [];
  mountRunning = false;
  settle = () => new Response(null, { status: 500 });
  let n = 0;
  host = document.createElement("div");
  document.body.appendChild(host);
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.href);
    const raw = init?.body;
    const s: Sent = {
      method: init?.method ?? "GET",
      path: url.pathname,
      body: typeof raw === "string" ? JSON.parse(raw) : null,
    };
    sent.push(s);
    if (s.method === "POST" && s.path.endsWith("/mcp-apps")) {
      n++;
      return Promise.resolve(
        new Response(
          JSON.stringify({
            mount: `m${String(n)}`,
            token: `tok${String(n)}`,
            nonce: "bm9uY2Utbm9uY2Utbm9uY2Utbm9uY2Utbm9uY2Utbm8",
            payload: { arguments: {}, result: { content: [] } },
            tool: "forecast",
            server: "weather",
            ...(mountRunning && { running: true }),
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      );
    }
    if (s.method === "GET" && s.path.endsWith("/settle")) {
      return Promise.resolve(settle());
    }
    return Promise.resolve(new Response(null, { status: 204 }));
  });
});

afterEach(() => {
  disposeAllToolEffects();
  vi.unstubAllGlobals();
  host.remove();
});

describe("a run step's MCP call with an app view", () => {
  it("shows its text output with the reason and mounts nothing", async () => {
    const card = shown(mountToolCallCard("", "t1", call("a-9", { mcp_app: app })));
    await new Promise((r) => setTimeout(r, 50));
    expect(mounts()).toHaveLength(0);
    expect(card.querySelector("iframe")).toBeNull();
    expect(card.querySelector(".tool-mcp-app-status")?.textContent).toBe(
      "App views open in chats, not on the run page",
    );
  });
});

describe("a settled MCP call with an app view", () => {
  it("puts the region straight below the card header and mounts the view for its (chat, turn, call)", async () => {
    const card = shown(mountToolCallCard("c1", "t1", call("a-1", { mcp_app: app })));
    const region = card.querySelector(":scope > .tool-mcp-app");
    expect(region?.previousElementSibling?.classList.contains("tool-summary")).toBe(true);
    expect(region?.querySelector(".tool-app-calls")).not.toBeNull();
    await vi.waitFor(() => {
      expect(region?.querySelector("iframe")?.getAttribute("src")).toBe("/mcp-app/tok1");
    });
    expect(mounts()).toEqual([
      {
        method: "POST",
        path: "/api/chats/c1/mcp-apps",
        body: { turn: "t1", tool_call_id: "a-1" },
      },
    ]);
  });

  it("mounts nothing for a card with no app view", async () => {
    const card = shown(mountToolCallCard("c1", "t1", call("a-2", {})));
    await new Promise((r) => setTimeout(r, 50));
    expect(card.querySelector(".tool-mcp-app")).toBeNull();
    expect(sent).toEqual([]);
  });

  it("a reloaded done call mounts settled with no settle request", async () => {
    const tc = call("a-3", { mcp_app: app });
    const card = shown(mountToolCallCard("c1", "t1", tc));
    await vi.waitFor(() => {
      expect(card.querySelector(".tool-mcp-app iframe")).not.toBeNull();
    });
    ensureToolCallSig("c1", "t1", "a-3", tc).value = call("a-3", { mcp_app: app, output: "later" });
    await new Promise((r) => setTimeout(r, 50));
    expect(mounts().length).toBe(1);
    expect(settles()).toEqual([]);
  });

  it("releases the view with the card's slot", async () => {
    const card = shown(mountToolCallCard("c1", "t1", call("a-4", { mcp_app: app })));
    await vi.waitFor(() => {
      expect(card.querySelector("iframe")).not.toBeNull();
    });
    disposeToolSlot("c1", "t1", "a-4", card as HTMLDivElement);
    expect(card.querySelector(".tool-mcp-app")).toBeNull();
    expect(deletes()).toEqual(["/api/mcp-apps/m1"]);
  });

  it("releases the view when its chat's view parks and mounts a fresh one on resume", async () => {
    const tc = call("a-5", { mcp_app: app });
    const card = shown(mountToolCallCard("c1", "t1", tc));
    await vi.waitFor(() => {
      expect(card.querySelector("iframe")).not.toBeNull();
    });
    suspendToolEffectsFor("c1", "t1", ["a-5"], host);
    expect(card.querySelector(".tool-mcp-app")).toBeNull();
    expect(deletes()).toEqual(["/api/mcp-apps/m1"]);
    resumeToolEffectsFor("c1", "t1", [tc], host);
    inView(card);
    await vi.waitFor(() => {
      expect(card.querySelector("iframe")?.getAttribute("src")).toBe("/mcp-app/tok2");
    });
    expect(card.querySelectorAll(".tool-mcp-app").length).toBe(1);
  });

  it("releases every view in the full sweep", async () => {
    const a = shown(mountToolCallCard("c1", "t1", call("a-6", { mcp_app: app })));
    await vi.waitFor(() => {
      expect(a.querySelector("iframe")).not.toBeNull();
    });
    const b = shown(mountToolCallCard("c2", "t1", call("a-6", { mcp_app: app })));
    await vi.waitFor(() => {
      expect(b.querySelector("iframe")).not.toBeNull();
    });
    disposeAllToolEffects();
    expect(mounts().map((s) => s.path)).toEqual([
      "/api/chats/c1/mcp-apps",
      "/api/chats/c2/mcp-apps",
    ]);
    expect(deletes().sort()).toEqual(["/api/mcp-apps/m1", "/api/mcp-apps/m2"]);
  });

  it("keeps drawing the view's calls across the card's later updates", () => {
    const tc = call("a-7", { mcp_app: app });
    const card = shown(mountToolCallCard("c1", "t1", tc));
    const sig = ensureToolCallSig("c1", "t1", "a-7", tc);
    sig.value = call("a-7", { mcp_app: app, output: "later" });
    noteAppCallState("c1", {
      turn: "t1",
      tool_call_id: "a-7",
      call_id: "x1",
      tool: "refresh",
      status: "running",
    });
    expect(card.querySelector(".tool-app-calls")?.textContent).toContain("refresh");
  });
});

function json(status: number, v: unknown): Response {
  return new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });
}

// A call whose frames named its view while it ran, mounted and on screen.
async function runningCard(id: string): Promise<{ card: HTMLElement; sig: ReturnType<typeof ensureToolCallSig> }> {
  mountRunning = true;
  const tc = call(id, { status: "in_progress", mcp_app_view: app });
  const card = shown(mountToolCallCard("c1", "t1", tc));
  const sig = ensureToolCallSig("c1", "t1", id, tc);
  await vi.waitFor(() => {
    expect(card.querySelector(".tool-mcp-app iframe")).not.toBeNull();
  });
  return { card, sig };
}

describe("a running MCP call with an app view", () => {
  it("mounts the app region on a running call and settles on done", async () => {
    settle = () => json(200, { result: { content: [] } });
    const { card, sig } = await runningCard("r-1");
    expect(mounts()).toHaveLength(1);
    expect(settles()).toEqual([]);
    sig.value = call("r-1", { status: "completed", mcp_app_view: app, mcp_app: { ...app, result: {} } });
    sig.value = call("r-1", { status: "completed", mcp_app_view: app, mcp_app: { ...app, result: {} }, output: "x" });
    await vi.waitFor(() => {
      expect(settles()).toEqual(["/api/mcp-apps/m1/settle"]);
    });
    expect(card.querySelector(".tool-mcp-app iframe")).not.toBeNull();
    expect(mounts()).toHaveLength(1);
  });

  it("a 409 settle ends the region with the fallback", async () => {
    settle = () => json(409, { error: "The tool call has not ended." });
    const { card, sig } = await runningCard("r-2");
    sig.value = call("r-2", { status: "completed", mcp_app_view: app, mcp_app: { ...app, result: {} } });
    await vi.waitFor(() => {
      expect(card.querySelector(".tool-mcp-app-status")?.textContent).toBe(
        "The call's result was not kept whole, so its app view would get no result.",
      );
    });
    expect(card.querySelector(".tool-mcp-app iframe")).toBeNull();
    await new Promise((r) => setTimeout(r, 50));
    expect(settles()).toHaveLength(1);
  });

  it("a slot settled cancelled remounts when the answered result arrives", async () => {
    settle = () => json(200, { cancelled: "The tool call was stopped." });
    const { card, sig } = await runningCard("r-3");
    sig.value = call("r-3", { status: "aborted", mcp_app_view: app });
    await vi.waitFor(() => {
      expect(settles()).toHaveLength(1);
    });
    mountRunning = false;
    sig.value = call("r-3", { status: "completed", mcp_app: { ...app, result: {} } });
    inView(card);
    await vi.waitFor(() => {
      expect(card.querySelector(".tool-mcp-app iframe")?.getAttribute("src")).toBe("/mcp-app/tok2");
    });
    expect(mounts()).toHaveLength(2);
    expect(card.querySelectorAll(".tool-mcp-app").length).toBe(1);
  });
});
