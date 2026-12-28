import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  mountMcpApp as mountMcpAppUntracked,
  type McpAppHandle,
  type McpAppStatus,
  type McpAppView,
} from "./mcp-app-host.js";

const NONCE = "bm9uY2Utbm9uY2Utbm9uY2Utbm9uY2Utbm9uY2Utbm8";

interface Sent {
  method: string;
  path: string;
  body: unknown;
  signal: AbortSignal | null;
}

// A stream the test writes NDJSON lines into, closed by end().
class LineStream {
  private ctl!: ReadableStreamDefaultController<Uint8Array>;
  readonly body = new ReadableStream<Uint8Array>({
    start: (c) => {
      this.ctl = c;
    },
  });
  line(v: unknown): void {
    this.ctl.enqueue(new TextEncoder().encode(JSON.stringify(v) + "\n"));
  }
  end(v: unknown): void {
    this.line(v);
    this.ctl.close();
  }
}

let sent: Sent[] = [];
let handles: McpAppHandle[] = [];

// Every mount is disposed after its test: the tab's call slots outlive a test that leaves calls open.
function mountMcpApp(view: McpAppView): McpAppHandle {
  const h = mountMcpAppUntracked(view);
  handles.push(h);
  return h;
}
let answer: (s: Sent) => Response | Promise<Response>;

function json(status: number, v: unknown): Response {
  return new Response(JSON.stringify(v), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function mounted(n = 1): Response {
  return json(200, {
    mount: `m${n}`,
    token: `tok${n}`,
    nonce: NONCE,
    payload: { arguments: { city: "Paris" }, result: { content: [{ type: "text", text: "ok" }] } },
    tool: "weather",
    server: "srv",
  });
}

const GONE = (): Response => json(410, { error: "The app view expired.", code: "mount-gone" });

beforeEach(() => {
  sent = [];
  answer = (s) =>
    s.method === "POST" && s.path.endsWith("/mcp-apps")
      ? mounted()
      : new Response(null, { status: 204 });
  vi.stubGlobal(
    "fetch",
    async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), location.href);
      const raw = init?.body;
      const s: Sent = {
        method: init?.method ?? "GET",
        path: url.pathname,
        body: typeof raw === "string" ? JSON.parse(raw) : null,
        signal: init?.signal ?? null,
      };
      sent.push(s);
      if (s.signal?.aborted === true) {
        throw new DOMException("aborted", "AbortError");
      }
      const r = await answer(s);
      if (r.body === null || s.signal === null) {
        return r;
      }
      // A fetch aborted mid-body errors its stream, as the browser's does.
      const body = r.body.pipeThrough(new TransformStream<Uint8Array, Uint8Array>(), {
        signal: s.signal,
      });
      return new Response(body, { status: r.status, headers: r.headers });
    },
  );
});

afterEach(() => {
  for (const h of handles) {
    h.dispose();
  }
  handles = [];
  vi.useRealTimers();
  vi.unstubAllGlobals();
  document.body.replaceChildren();
});

interface Card {
  view: McpAppView;
  slot: HTMLElement;
  states: McpAppStatus[];
  asks: { tool: string; arguments: unknown }[];
  allow: boolean;
}

function card(chatID = "c1", call = "tc1"): Card {
  const slot = document.createElement("div");
  document.body.append(slot);
  const c: Card = {
    slot,
    states: [],
    asks: [],
    allow: true,
    view: {
      chatID,
      turn: "t1",
      toolCallID: call,
      slot,
      status: (s) => c.states.push(s),
      ask: (a) => {
        c.asks.push(a);
        return Promise.resolve(c.allow);
      },
      openLink: () => Promise.resolve({}),
      message: () => Promise.resolve({}),
    },
  };
  return c;
}

function last(c: Card): McpAppStatus | undefined {
  return c.states.at(-1);
}

async function frameOf(c: Card): Promise<HTMLIFrameElement> {
  await vi.waitFor(() => {
    expect(c.slot.querySelector("iframe")).not.toBeNull();
  });
  return c.slot.querySelector("iframe") as HTMLIFrameElement;
}

// The view end of a bound frame: the port the bootstrap would keep, after a valid hello.
async function bind(
  c: Card,
): Promise<{ frame: HTMLIFrameElement; port: MessagePort; got: unknown[] }> {
  const frame = await frameOf(c);
  const ch = new MessageChannel();
  const got: unknown[] = [];
  ch.port1.onmessage = (e: MessageEvent) => got.push(e.data);
  window.dispatchEvent(
    new MessageEvent("message", {
      data: { jsonrpc: "2.0", method: "ui/marotte-hello", params: { nonce: NONCE } },
      source: frame.contentWindow,
      ports: [ch.port2],
      origin: "null",
    }),
  );
  return { frame, port: ch.port1, got };
}

async function initialize(v: { port: MessagePort; got: unknown[] }): Promise<void> {
  v.port.postMessage({ jsonrpc: "2.0", id: 0, method: "ui/initialize", params: {} });
  await vi.waitFor(() => {
    expect(v.got).toHaveLength(1);
  });
  v.port.postMessage({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
  await vi.waitFor(() => {
    expect(v.got).toHaveLength(3);
  });
}

function reply(got: unknown[], id: number): unknown {
  return got.find((m) => (m as { id?: unknown }).id === id);
}

describe("mountMcpApp", () => {
  it("mounts nothing outside a secure context and says why", async () => {
    vi.stubGlobal("isSecureContext", false);
    const c = card();
    mountMcpApp(c.view);
    await new Promise((r) => setTimeout(r, 50));
    expect(sent).toHaveLength(0);
    expect(c.slot.querySelector("iframe")).toBeNull();
    expect(last(c)).toEqual({ kind: "text", reason: "App views need HTTPS" });
  });

  it("sends no mount request until the card is in view", async () => {
    const hidden = document.createElement("div");
    hidden.style.display = "none";
    document.body.append(hidden);
    const c = card();
    hidden.append(c.slot);
    mountMcpApp(c.view);
    await new Promise((r) => setTimeout(r, 100));
    expect(sent).toHaveLength(0);
    hidden.style.display = "";
    await vi.waitFor(() => {
      expect(sent).toHaveLength(1);
    });
    expect(sent[0]).toMatchObject({
      method: "POST",
      path: "/api/chats/c1/mcp-apps",
      body: { turn: "t1", tool_call_id: "tc1" },
    });
  });

  it("loads the frame from the document route with scripts as its only sandbox token", async () => {
    const c = card();
    mountMcpApp(c.view);
    const f = await frameOf(c);
    expect(new URL(f.src).pathname).toBe("/mcp-app/tok1");
    expect(f.getAttribute("sandbox")).toBe("allow-scripts");
    expect(f.getAttribute("referrerpolicy")).toBe("no-referrer");
    expect(c.states[0]).toEqual({ kind: "loading" });
  });

  it("shows the mount's fallback reason and draws no frame", async () => {
    answer = () =>
      json(200, { fallback: "ambiguous-call", reason: "This call id recurs in the chat." });
    const c = card();
    mountMcpApp(c.view);
    await vi.waitFor(() => {
      expect(last(c)).toEqual({ kind: "text", reason: "This call id recurs in the chat." });
    });
    expect(c.slot.querySelector("iframe")).toBeNull();
  });

  it("shows the text output when the mount request fails", async () => {
    answer = () => json(500, { error: "boom" });
    const c = card();
    mountMcpApp(c.view);
    await vi.waitFor(() => {
      expect(last(c)).toEqual({ kind: "text", reason: "The app view could not be loaded" });
    });
    expect(c.slot.querySelector("iframe")).toBeNull();
  });

  it("answers a refused call request with invalid params and the server's sentence", async () => {
    answer = (s) =>
      s.path.endsWith("/calls")
        ? json(400, { error: "The tool name or its arguments are not valid." })
        : mounted();
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    await initialize(v);
    v.port.postMessage({ jsonrpc: "2.0", id: 5, method: "tools/call", params: { name: "a/b" } });
    await vi.waitFor(() => {
      expect(reply(v.got, 5)).toEqual({
        jsonrpc: "2.0",
        id: 5,
        error: { code: -32602, message: "The tool name or its arguments are not valid." },
      });
    });
  });

  it("delivers the payload over the port only after the view initialised", async () => {
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    v.port.postMessage({ jsonrpc: "2.0", id: 0, method: "ui/initialize", params: {} });
    await vi.waitFor(() => {
      expect(v.got).toHaveLength(1);
    });
    const init = v.got[0] as { result: { hostContext: Record<string, unknown> } };
    expect(init.result.hostContext["displayMode"]).toBe("inline");
    v.port.postMessage({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
    await vi.waitFor(() => {
      expect(v.got).toHaveLength(3);
    });
    expect(v.got[1]).toEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-input",
      params: { arguments: { city: "Paris" } },
    });
  });

  it("sizes the frame from the view's report, capped at 60vh", async () => {
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    v.port.postMessage({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 120 },
    });
    await vi.waitFor(() => {
      expect(v.frame.style.height).toBe("120px");
    });
    expect(last(c)).toEqual({ kind: "shown" });
    v.port.postMessage({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: window.innerHeight * 5 },
    });
    await vi.waitFor(() => {
      expect(v.frame.style.height).toBe(`${Math.floor(window.innerHeight * 0.6)}px`);
    });
  });

  it("waits for a server that is still starting, then gives its view the usual 10 s", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    let started: (r: Response) => void = () => undefined;
    answer = (s) =>
      s.method === "POST"
        ? new Promise<Response>((resolve) => {
            started = resolve;
          })
        : new Response(null, { status: 204 });
    const c = card();
    mountMcpApp(c.view);
    await vi.waitFor(() => {
      expect(sent).toHaveLength(1);
    });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(last(c)).toEqual({ kind: "loading" });
    expect(sent[0]?.signal?.aborted).toBe(false);
    started(mounted());
    await bind(c);
    await vi.advanceTimersByTimeAsync(9_900);
    expect(last(c)).toEqual({ kind: "loading" });
    await vi.advanceTimersByTimeAsync(200);
    expect(last(c)).toEqual({ kind: "text", reason: "The app view did not load" });
  });

  it("gives up on a view that reports no size within 10 s and disposes its mount", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const c = card();
    mountMcpApp(c.view);
    await bind(c);
    await vi.advanceTimersByTimeAsync(9_900);
    expect(last(c)).toEqual({ kind: "loading" });
    await vi.advanceTimersByTimeAsync(200);
    expect(last(c)).toEqual({ kind: "text", reason: "The app view did not load" });
    expect(c.slot.querySelector("iframe")).toBeNull();
    await vi.waitFor(() => {
      expect(sent.some((s) => s.method === "DELETE" && s.path === "/api/mcp-apps/m1")).toBe(true);
    });
  });

  it("clears the deadline on a valid size", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    v.port.postMessage({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 0 },
    });
    v.port.postMessage({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 80 },
    });
    await vi.waitFor(() => {
      expect(last(c)).toEqual({ kind: "shown" });
    });
    await vi.advanceTimersByTimeAsync(20_000);
    expect(last(c)).toEqual({ kind: "shown" });
  });

  it("disposes on the frame's second load", async () => {
    const c = card();
    // The frame's real document load is its first; the listener is attached before it can fire.
    const firstLoad = new Promise<void>((resolve) => {
      new MutationObserver((_, mo) => {
        const f = c.slot.querySelector("iframe");
        if (f !== null) {
          mo.disconnect();
          f.addEventListener("load", () => resolve(), { once: true });
        }
      }).observe(c.slot, { childList: true });
    });
    mountMcpApp(c.view);
    const v = await bind(c);
    await firstLoad;
    expect(c.slot.querySelector("iframe")).not.toBeNull();
    v.frame.dispatchEvent(new Event("load"));
    expect(c.slot.querySelector("iframe")).toBeNull();
    expect(last(c)).toEqual({ kind: "text", reason: "The app view left its page" });
    await vi.waitFor(() => {
      expect(sent.some((s) => s.method === "DELETE")).toBe(true);
    });
  });

  it("keeps the mount alive every 2 minutes and remounts on each mount-gone", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"],
    });
    let mounts = 0;
    let keepAlive = 0;
    answer = (s) => {
      if (s.method === "POST") {
        mounts++;
        return mounted(mounts);
      }
      if (s.method === "PUT") {
        keepAlive++;
        return keepAlive === 1 ? new Response(null, { status: 204 }) : GONE();
      }
      return new Response(null, { status: 204 });
    };
    const c = card();
    mountMcpApp(c.view);
    let v = await bind(c);
    v.port.postMessage({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 50 },
    });
    await vi.advanceTimersByTimeAsync(119_000);
    expect(sent.filter((s) => s.method === "PUT")).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(1_000);
    expect(sent.filter((s) => s.method === "PUT").map((s) => s.path)).toEqual(["/api/mcp-apps/m1"]);
    await vi.advanceTimersByTimeAsync(120_000);
    await vi.waitFor(() => {
      expect(mounts).toBe(2);
    });
    expect(new URL((await frameOf(c)).src).pathname).toBe("/mcp-app/tok2");
    v = await bind(c);
    v.port.postMessage({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 50 },
    });
    await vi.advanceTimersByTimeAsync(120_000);
    await vi.waitFor(() => {
      expect(mounts).toBe(3);
    });
    expect(new URL((await frameOf(c)).src).pathname).toBe("/mcp-app/tok3");
  });

  it("remounts again when a bound remount is gone at once", async () => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"],
    });
    let mounts = 0;
    answer = (s) => {
      if (s.method === "POST" && !s.path.endsWith("/calls")) {
        mounts++;
        return mounted(mounts);
      }
      return s.method === "DELETE" ? new Response(null, { status: 204 }) : GONE();
    };
    const c = card();
    mountMcpApp(c.view);
    let v = await bind(c);
    v.port.postMessage({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 50 },
    });
    await vi.advanceTimersByTimeAsync(120_000);
    await vi.waitFor(() => {
      expect(mounts).toBe(2);
    });
    v = await bind(c);
    await initialize(v);
    v.port.postMessage({
      jsonrpc: "2.0",
      id: 9,
      method: "tools/call",
      params: { name: "refresh" },
    });
    await vi.waitFor(() => {
      expect(mounts).toBe(3);
    });
    expect(new URL((await frameOf(c)).src).pathname).toBe("/mcp-app/tok3");
    expect(last(c)).not.toEqual({ kind: "text", reason: "The app view expired" });
  });

  it("runs a view's tool call through the mount and answers its result", async () => {
    const stream = new LineStream();
    answer = (s) =>
      s.path.endsWith("/calls") ? new Response(stream.body, { status: 200 }) : mounted();
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    await initialize(v);
    v.port.postMessage({
      jsonrpc: "2.0",
      id: 7,
      method: "tools/call",
      params: { name: "refresh", arguments: { q: 1 } },
    });
    await vi.waitFor(() => {
      expect(sent.some((s) => s.path.endsWith("/calls"))).toBe(true);
    });
    expect(sent.find((s) => s.path.endsWith("/calls"))).toMatchObject({
      method: "POST",
      path: "/api/mcp-apps/m1/calls",
      body: { name: "refresh", arguments: { q: 1 } },
    });
    stream.end({ result: { content: [{ type: "text", text: "fresh" }] } });
    await vi.waitFor(() => {
      expect(reply(v.got, 7)).toEqual({
        jsonrpc: "2.0",
        id: 7,
        result: { content: [{ type: "text", text: "fresh" }] },
      });
    });
  });

  it("hands a view's message to the card, and refuses it on an unattended mount", async () => {
    for (const unattended of [false, true]) {
      answer = async (s) => {
        const r = mounted();
        const body = (await r.json()) as Record<string, unknown>;
        return s.method === "POST" && s.path.endsWith("/mcp-apps")
          ? json(200, { ...body, ...(unattended && { unattended: true }) })
          : new Response(null, { status: 204 });
      };
      const c = card();
      const messages: unknown[] = [];
      c.view.message = (params) => {
        messages.push(params);
        return Promise.resolve({});
      };
      mountMcpApp(c.view);
      const v = await bind(c);
      await initialize(v);
      const params = { role: "user", content: [{ type: "text", text: "Plot Lyon too" }] };
      v.port.postMessage({ jsonrpc: "2.0", id: 9, method: "ui/message", params });
      await vi.waitFor(() => {
        expect(reply(v.got, 9)).toBeDefined();
      });
      if (unattended) {
        expect(reply(v.got, 9)).toMatchObject({ id: 9, error: { code: -32603 } });
        expect(messages).toEqual([]);
      } else {
        expect(reply(v.got, 9)).toEqual({ jsonrpc: "2.0", id: 9, result: {} });
        expect(messages).toEqual([params]);
      }
      document.body.replaceChildren();
    }
  });

  it("puts an ask to the card and posts its answer to the mount", async () => {
    const stream = new LineStream();
    answer = (s) => {
      if (s.path.endsWith("/calls")) {
        return new Response(stream.body, { status: 200 });
      }
      return s.path.endsWith("/mcp-apps") ? mounted() : new Response(null, { status: 204 });
    };
    const c = card();
    c.allow = false;
    mountMcpApp(c.view);
    const v = await bind(c);
    await initialize(v);
    v.port.postMessage({
      jsonrpc: "2.0",
      id: 3,
      method: "tools/call",
      params: { name: "refresh" },
    });
    await vi.waitFor(() => {
      expect(sent.some((s) => s.path.endsWith("/calls"))).toBe(true);
    });
    stream.line({ ask: "call-9" });
    await vi.waitFor(() => {
      expect(sent.some((s) => s.path.endsWith("/asks/call-9"))).toBe(true);
    });
    expect(c.asks).toEqual([{ tool: "refresh", arguments: {} }]);
    expect(sent.find((s) => s.path.endsWith("/asks/call-9"))).toMatchObject({
      method: "POST",
      path: "/api/mcp-apps/m1/asks/call-9",
      body: { allow: false },
    });
    stream.end({ error: { code: -32001, message: "Denied by you", data: { why: 1 } } });
    await vi.waitFor(() => {
      expect(reply(v.got, 3)).toEqual({
        jsonrpc: "2.0",
        id: 3,
        error: { code: -32001, message: "Denied by you", data: { why: 1 } },
      });
    });
  });

  it("answers a call whose answer ends without a final line with an internal error", async () => {
    answer = (s) => (s.path.endsWith("/calls") ? new Response("", { status: 200 }) : mounted());
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    await initialize(v);
    v.port.postMessage({
      jsonrpc: "2.0",
      id: 4,
      method: "tools/call",
      params: { name: "refresh" },
    });
    await vi.waitFor(() => {
      expect((reply(v.got, 4) as { error?: { code: number } } | undefined)?.error?.code).toBe(
        -32603,
      );
    });
  });

  it("holds a third call on a mount until one of two in flight settles", async () => {
    const streams: LineStream[] = [];
    answer = (s) => {
      if (s.path.endsWith("/calls")) {
        const st = new LineStream();
        streams.push(st);
        return new Response(st.body, { status: 200 });
      }
      return mounted();
    };
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    await initialize(v);
    for (const id of [1, 2, 3]) {
      v.port.postMessage({ jsonrpc: "2.0", id, method: "tools/call", params: { name: "refresh" } });
    }
    await vi.waitFor(() => {
      expect(streams).toHaveLength(2);
    });
    await new Promise((r) => setTimeout(r, 50));
    expect(streams).toHaveLength(2);
    streams[0]?.end({ result: {} });
    await vi.waitFor(() => {
      expect(streams).toHaveLength(3);
    });
  });

  it("holds a fifth call across the tab's mounts and drops a queued call on dispose", async () => {
    const streams: LineStream[] = [];
    let mounts = 0;
    answer = (s) => {
      if (s.path.endsWith("/calls")) {
        const st = new LineStream();
        streams.push(st);
        return new Response(st.body, { status: 200 });
      }
      if (s.method === "POST") {
        mounts++;
        return mounted(mounts);
      }
      return new Response(null, { status: 204 });
    };
    const views = [];
    const handles = [];
    for (const id of ["a", "b", "x"]) {
      const c = card("c1", id);
      handles.push(mountMcpApp(c.view));
      const v = await bind(c);
      await initialize(v);
      views.push(v);
    }
    const [a, b, x] = views;
    for (const id of [1, 2]) {
      a?.port.postMessage({
        jsonrpc: "2.0",
        id,
        method: "tools/call",
        params: { name: "refresh" },
      });
      b?.port.postMessage({
        jsonrpc: "2.0",
        id,
        method: "tools/call",
        params: { name: "refresh" },
      });
    }
    await vi.waitFor(() => {
      expect(streams).toHaveLength(4);
    });
    x?.port.postMessage({
      jsonrpc: "2.0",
      id: 1,
      method: "tools/call",
      params: { name: "refresh" },
    });
    await new Promise((r) => setTimeout(r, 50));
    expect(streams).toHaveLength(4);
    handles[2]?.dispose();
    streams[0]?.end({ result: {} });
    await new Promise((r) => setTimeout(r, 50));
    expect(streams).toHaveLength(4);
    expect(sent.filter((s) => s.path === "/api/mcp-apps/m3/calls")).toHaveLength(0);
  });

  it("refuses a call past the view's budget before queueing or sending it", async () => {
    const streams: LineStream[] = [];
    answer = (s) => {
      if (s.path.endsWith("/calls")) {
        const st = new LineStream();
        streams.push(st);
        return new Response(st.body, { status: 200 });
      }
      return s.method === "POST" ? mounted() : new Response(null, { status: 204 });
    };
    const c = card();
    mountMcpApp(c.view);
    const v = await bind(c);
    await initialize(v);
    const call = (id: number, args: unknown = {}): void => {
      v.port.postMessage({
        jsonrpc: "2.0",
        id,
        method: "tools/call",
        params: { name: "refresh", arguments: args },
      });
    };
    call(100, { blob: "x".repeat(1 << 20) });
    for (let id = 1; id <= 17; id++) {
      call(id);
    }
    const refused = (id: number) =>
      v.got.find(
        (m): m is { error: { code: number } } =>
          typeof m === "object" && m !== null && "id" in m && m.id === id && "error" in m,
      );
    await vi.waitFor(() => {
      expect(refused(100)?.error.code).toBe(-32602);
      expect(refused(17)?.error.code).toBe(-32000);
    });
    expect(refused(16)).toBeUndefined();
    expect(streams).toHaveLength(2);
    expect(
      sent
        .filter((s) => s.path.endsWith("/calls"))
        .every((s) => !JSON.stringify(s.body).includes("xxxx")),
    ).toBe(true);
  });

  it("aborts an in-flight call's request on dispose", async () => {
    const stream = new LineStream();
    answer = (s) =>
      s.path.endsWith("/calls") ? new Response(stream.body, { status: 200 }) : mounted();
    const c = card();
    const h = mountMcpApp(c.view);
    const v = await bind(c);
    await initialize(v);
    v.port.postMessage({
      jsonrpc: "2.0",
      id: 1,
      method: "tools/call",
      params: { name: "refresh" },
    });
    await vi.waitFor(() => {
      expect(sent.some((s) => s.path.endsWith("/calls"))).toBe(true);
    });
    h.dispose();
    expect(sent.find((s) => s.path.endsWith("/calls"))?.signal?.aborted).toBe(true);
    expect(c.slot.querySelector("iframe")).toBeNull();
  });
});
