import { afterEach, describe, expect, it, vi } from "vitest";
import { BridgeError, McpAppBridge, bindHello, type BridgeHost } from "./mcp-app-bridge.js";

const NONCE = "bm9uY2Utbm9uY2Utbm9uY2Utbm9uY2Utbm9uY2Utbm8";

function frame(): HTMLIFrameElement {
  const f = document.createElement("iframe");
  document.body.append(f);
  return f;
}

// A sandboxed frame's opaque origin serialises as "null".
function hello(source: Window | null, data: unknown, ports: MessagePort[], origin = "null"): void {
  window.dispatchEvent(new MessageEvent("message", { data, source, ports, origin }));
}

function helloData(nonce = NONCE): unknown {
  return { jsonrpc: "2.0", method: "ui/marotte-hello", params: { nonce } };
}

afterEach(() => {
  document.body.replaceChildren();
});

describe("bindHello", () => {
  it("binds the port of a valid hello from the frame's own window, once", () => {
    const f = frame();
    const bound = vi.fn();
    bindHello(f, NONCE, bound);
    const c = new MessageChannel();
    hello(f.contentWindow, helloData(), [c.port2]);
    expect(bound).toHaveBeenCalledTimes(1);
    expect(bound.mock.calls[0]?.[0]).toBe(c.port2);
    hello(f.contentWindow, helloData(), [new MessageChannel().port2]);
    expect(bound).toHaveBeenCalledTimes(1);
  });

  it("refuses a valid hello with the right nonce from a foreign window", () => {
    const f = frame();
    const other = frame();
    const bound = vi.fn();
    bindHello(f, NONCE, bound);
    hello(other.contentWindow, helloData(), [new MessageChannel().port2]);
    hello(window, helloData(), [new MessageChannel().port2]);
    expect(bound).not.toHaveBeenCalled();
  });

  it("refuses a wrong nonce, a missing or extra port and an invalid envelope", () => {
    const f = frame();
    const bound = vi.fn();
    bindHello(f, NONCE, bound);
    const port = (): MessagePort => new MessageChannel().port2;
    hello(f.contentWindow, helloData("other"), [port()]);
    hello(f.contentWindow, helloData(), []);
    hello(f.contentWindow, helloData(), [port(), port()]);
    hello(f.contentWindow, { method: "ui/marotte-hello", params: { nonce: NONCE } }, [port()]);
    hello(
      f.contentWindow,
      { jsonrpc: "2.0", id: 1, method: "ui/marotte-hello", params: { nonce: NONCE } },
      [port()],
    );
    hello(f.contentWindow, { jsonrpc: "2.0", method: "ui/initialize", params: { nonce: NONCE } }, [
      port(),
    ]);
    hello(f.contentWindow, "ui/marotte-hello", [port()]);
    expect(bound).not.toHaveBeenCalled();
    hello(f.contentWindow, helloData(), [port()]);
    expect(bound).toHaveBeenCalledTimes(1);
  });

  it("refuses a hello that does not come from an opaque origin, every other field valid", () => {
    const f = frame();
    const bound = vi.fn();
    bindHello(f, NONCE, bound);
    hello(f.contentWindow, helloData(), [new MessageChannel().port2], location.origin);
    hello(f.contentWindow, helloData(), [new MessageChannel().port2], "");
    expect(bound).not.toHaveBeenCalled();
    hello(f.contentWindow, helloData(), [new MessageChannel().port2]);
    expect(bound).toHaveBeenCalledTimes(1);
  });

  it("stops listening once cancelled", () => {
    const f = frame();
    const bound = vi.fn();
    bindHello(f, NONCE, bound)();
    hello(f.contentWindow, helloData(), [new MessageChannel().port2]);
    expect(bound).not.toHaveBeenCalled();
  });
});

interface View {
  port: MessagePort;
  next(): Promise<Record<string, unknown>>;
  send(msg: Record<string, unknown>): void;
  seen: Record<string, unknown>[];
}

function view(port: MessagePort): View {
  const seen: Record<string, unknown>[] = [];
  const waiting: ((m: Record<string, unknown>) => void)[] = [];
  const queued: Record<string, unknown>[] = [];
  port.onmessage = (e: MessageEvent) => {
    const m = e.data as Record<string, unknown>;
    seen.push(m);
    const w = waiting.shift();
    if (w === undefined) {
      queued.push(m);
    } else {
      w(m);
    }
  };
  return {
    port,
    seen,
    next: () => {
      const m = queued.shift();
      return m === undefined ? new Promise((resolve) => waiting.push(resolve)) : Promise.resolve(m);
    },
    send: (msg) => {
      port.postMessage({ jsonrpc: "2.0", ...msg });
    },
  };
}

function host(over: Partial<BridgeHost> = {}): BridgeHost {
  return {
    callTool: vi.fn(() => Promise.resolve({ content: [] })),
    openLink: vi.fn(() => Promise.resolve({})),
    message: vi.fn(() => Promise.resolve({})),
    sized: vi.fn(),
    ...over,
  };
}

const PAYLOAD = { arguments: { city: "Paris" } };
const RESULT = { content: [{ type: "text", text: "ok" }] };
const CONTEXT = { theme: "dark", displayMode: "inline" };

function open(h: BridgeHost = host()): { v: View; bridge: McpAppBridge } {
  const c = new MessageChannel();
  const bridge = new McpAppBridge(c.port2, { payload: PAYLOAD, hostContext: CONTEXT, host: h });
  return { v: view(c.port1), bridge };
}

async function initialize(v: View): Promise<Record<string, unknown>> {
  v.send({ id: 1, method: "ui/initialize", params: { protocolVersion: "2026-01-26" } });
  return v.next();
}

describe("McpAppBridge", () => {
  it("answers ui/initialize once with the host's capabilities and context", async () => {
    const { v } = open();
    const first = await initialize(v);
    expect(first).toEqual({
      jsonrpc: "2.0",
      id: 1,
      result: {
        protocolVersion: "2026-01-26",
        hostInfo: { name: "marotte", version: "1" },
        hostCapabilities: { openLinks: {}, serverTools: {}, message: {} },
        hostContext: CONTEXT,
      },
    });
    v.send({ id: 2, method: "ui/initialize", params: {} });
    expect(await v.next()).toMatchObject({ id: 2, error: { code: -32600 } });
  });

  it("sends tool-input at initialized and tool-result on settle", async () => {
    const { v, bridge } = open();
    v.send({ method: "ui/notifications/initialized" });
    v.send({ id: 7, method: "tools/call", params: { name: "refresh" } });
    expect(await v.next()).toMatchObject({ id: 7, error: { code: -32600 } });
    await initialize(v);
    v.send({ method: "ui/notifications/initialized" });
    expect(await v.next()).toEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-input",
      params: { arguments: { city: "Paris" } },
    });
    v.send({ id: 8, method: "ping" });
    expect(await v.next()).toEqual({ jsonrpc: "2.0", id: 8, result: {} });
    bridge.settle({ result: RESULT });
    bridge.settle({ cancelled: "late" });
    expect(await v.next()).toEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-result",
      params: RESULT,
    });
    v.send({ method: "ui/notifications/initialized" });
    v.send({ id: 9, method: "ping" });
    expect(await v.next()).toEqual({ jsonrpc: "2.0", id: 9, result: {} });
  });

  it("settle with cancelled sends ui/notifications/tool-cancelled", async () => {
    const { v, bridge } = open();
    await initialize(v);
    v.send({ method: "ui/notifications/initialized" });
    await v.next();
    bridge.settle({ cancelled: "The tool call failed." });
    expect(await v.next()).toEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-cancelled",
      params: { reason: "The tool call failed." },
    });
  });

  it("settle before initialized waits for the tool-input", async () => {
    const { v, bridge } = open();
    bridge.settle({ result: RESULT });
    await initialize(v);
    v.send({ id: 2, method: "ping" });
    expect(await v.next()).toEqual({ jsonrpc: "2.0", id: 2, result: {} });
    v.send({ method: "ui/notifications/initialized" });
    expect(await v.next()).toMatchObject({ method: "ui/notifications/tool-input" });
    expect(await v.next()).toMatchObject({ method: "ui/notifications/tool-result", params: RESULT });
  });

  it("answers resources/read, ui/update-model-context and unknown methods with -32601", async () => {
    const { v } = open();
    await initialize(v);
    for (const [id, method] of [
      [3, "resources/read"],
      [4, "ui/update-model-context"],
      [5, "sampling/createMessage"],
    ] as const) {
      v.send({ id, method, params: {} });
      expect(await v.next()).toMatchObject({ jsonrpc: "2.0", id, error: { code: -32601 } });
    }
  });

  it("routes tools/call, ui/open-link and ui/message to the host and answers its result", async () => {
    const h = host({
      callTool: vi.fn(() => Promise.resolve({ content: [{ type: "text", text: "42" }] })),
    });
    const { v } = open(h);
    await initialize(v);
    v.send({ id: "a", method: "tools/call", params: { name: "refresh", arguments: { n: 1 } } });
    expect(await v.next()).toEqual({
      jsonrpc: "2.0",
      id: "a",
      result: { content: [{ type: "text", text: "42" }] },
    });
    expect(h.callTool).toHaveBeenCalledWith(
      { name: "refresh", arguments: { n: 1 } },
      expect.any(AbortSignal),
    );
    v.send({ id: "b", method: "ui/open-link", params: { url: "https://example.com/" } });
    expect(await v.next()).toEqual({ jsonrpc: "2.0", id: "b", result: {} });
    v.send({ id: "c", method: "ui/message", params: { role: "user", content: [] } });
    expect(await v.next()).toEqual({ jsonrpc: "2.0", id: "c", result: {} });
  });

  it("answers a host refusal with its code and an unexpected failure with -32603", async () => {
    const h = host({
      openLink: vi.fn(() =>
        Promise.reject(new BridgeError(-32602, "Refused link", { why: "api" })),
      ),
      message: vi.fn(() => Promise.reject(new Error("boom"))),
    });
    const { v } = open(h);
    await initialize(v);
    v.send({ id: 1, method: "ui/open-link", params: { url: "https://x/api/chats" } });
    expect(await v.next()).toEqual({
      jsonrpc: "2.0",
      id: 1,
      error: { code: -32602, message: "Refused link", data: { why: "api" } },
    });
    v.send({ id: 2, method: "ui/message", params: {} });
    expect(await v.next()).toMatchObject({ id: 2, error: { code: -32603 } });
  });

  it("aborts a call on notifications/cancelled and sends no answer for it", async () => {
    let signal: AbortSignal | undefined;
    let settle: ((v: unknown) => void) | undefined;
    const h = host({
      callTool: vi.fn((_p: Record<string, unknown>, s: AbortSignal) => {
        signal = s;
        return new Promise((resolve) => {
          settle = resolve;
        });
      }),
    });
    const { v } = open(h);
    await initialize(v);
    v.send({ id: 9, method: "tools/call", params: { name: "slow" } });
    await vi.waitFor(() => {
      expect(signal).toBeDefined();
    });
    v.send({ method: "notifications/cancelled", params: { requestId: 9 } });
    await vi.waitFor(() => {
      expect(signal?.aborted).toBe(true);
    });
    settle?.({ content: [] });
    v.send({ id: 10, method: "ping" });
    expect(await v.next()).toEqual({ jsonrpc: "2.0", id: 10, result: {} });
    expect(v.seen.some((m) => m["id"] === 9)).toBe(false);
  });

  it("reports a finite positive size and ignores any other", async () => {
    const h = host();
    const { v } = open(h);
    await initialize(v);
    for (const height of [0, -5, "300", Number.NaN, null]) {
      v.send({ method: "ui/notifications/size-changed", params: { height } });
    }
    v.send({ method: "ui/notifications/size-changed", params: { width: 10, height: 240.5 } });
    await vi.waitFor(() => {
      expect(h.sized).toHaveBeenCalledTimes(1);
    });
    expect(h.sized).toHaveBeenCalledWith(240.5);
  });

  it("answers an invalid request envelope with -32600 and ignores a stray response", async () => {
    const { v } = open();
    await initialize(v);
    v.port.postMessage({ id: 4, method: "ping" });
    expect(await v.next()).toMatchObject({ id: 4, error: { code: -32600 } });
    v.send({ id: 5, result: {} });
    v.send({ id: 6, method: "ping" });
    expect(await v.next()).toEqual({ jsonrpc: "2.0", id: 6, result: {} });
  });

  it("aborts every in-flight call and answers nothing after close", async () => {
    let signal: AbortSignal | undefined;
    const h = host({
      callTool: vi.fn((_p: Record<string, unknown>, s: AbortSignal) => {
        signal = s;
        return new Promise(() => undefined);
      }),
    });
    const { v, bridge } = open(h);
    await initialize(v);
    v.send({ id: 1, method: "tools/call", params: { name: "slow" } });
    await vi.waitFor(() => {
      expect(signal).toBeDefined();
    });
    bridge.close();
    expect(signal?.aborted).toBe(true);
    const before = v.seen.length;
    v.send({ id: 2, method: "ping" });
    await new Promise((r) => setTimeout(r, 20));
    expect(v.seen.length).toBe(before);
  });
});

describe("binding a real frame", () => {
  it("never posts anything to the frame's window", async () => {
    const f = frame();
    const win = f.contentWindow;
    if (win === null) {
      throw new Error("frame has no window");
    }
    const spy = vi.spyOn(win, "postMessage");
    let bridge: McpAppBridge | undefined;
    bindHello(f, NONCE, (port) => {
      bridge = new McpAppBridge(port, { payload: PAYLOAD, hostContext: CONTEXT, host: host() });
    });
    const c = new MessageChannel();
    hello(win, helloData(), [c.port2]);
    const v = view(c.port1);
    await initialize(v);
    v.send({ method: "ui/notifications/initialized" });
    await v.next();
    bridge?.settle({ result: RESULT });
    await v.next();
    hello(win, { jsonrpc: "2.0", id: 1, method: "ui/initialize", params: {} }, []);
    expect(spy).not.toHaveBeenCalled();
    bridge?.close();
  });
});

describe("the bridge's request budget", () => {
  it("refuses a request past 64 in flight without reaching the host", async () => {
    const callTool = vi.fn(() => new Promise<unknown>(() => undefined));
    const { v } = open(host({ callTool }));
    await initialize(v);
    for (let id = 2; id <= 66; id++) {
      v.send({ id, method: "tools/call", params: { name: "refresh" } });
    }
    const m = await v.next();
    expect(m).toMatchObject({ id: 66, error: { code: -32000 } });
    expect(callTool).toHaveBeenCalledTimes(64);
  });
});
