// The MCP App bridge, driven by a real sandboxed view: the test swaps the frame's document for a srcdoc view that
// echoes every host message back to the page, since an opaque-origin frame cannot be inspected from outside.
import { afterEach, describe, expect, it, vi } from "vitest";
import { MCP_APP_LOAD_MS, METHOD_NOT_FOUND, mcpAppViewFor, syncMcpApp } from "./mcp-app-host.js";

const app = {
  server: "charts",
  tool: "plot",
  resource_uri: "ui://charts/plot",
  result: { structuredContent: { points: [1, 2] } },
};

/** A view that sends `script`'s messages on load and echoes what the host sends it. */
function viewDoc(script: string): string {
  return `<script>
    addEventListener("message", (e) => parent.postMessage({ echo: e.data }, "*"));
    const send = (m) => parent.postMessage({ jsonrpc: "2.0", ...m }, "*");
    ${script}
  </script>`;
}

function mountCard(doc: string): {
  card: HTMLElement;
  frame: HTMLIFrameElement;
  echoes: Record<string, unknown>[];
} {
  const card = document.createElement("div");
  card.appendChild(Object.assign(document.createElement("div"), { className: "tool-summary" }));
  document.body.appendChild(card);
  syncMcpApp(card, mcpAppViewFor("tc-1", "completed", app, { series: "a" }, "c1"));
  const frame = card.querySelector<HTMLIFrameElement>("iframe.tool-mcp-app");
  if (frame === null) {
    throw new Error("no frame mounted");
  }
  frame.srcdoc = doc;
  const echoes: Record<string, unknown>[] = [];
  addEventListener("message", (e: MessageEvent) => {
    const data: unknown = e.data;
    if (
      e.source === frame.contentWindow &&
      data !== null &&
      typeof data === "object" &&
      "echo" in data
    ) {
      echoes.push(data.echo as Record<string, unknown>);
    }
  });
  return { card, frame, echoes };
}

afterEach(() => {
  vi.useRealTimers();
  document.body.replaceChildren();
});

describe("the MCP App frame", () => {
  it("is sandboxed to scripts alone, so the view's origin is opaque", () => {
    const { frame } = mountCard("");
    expect(frame.getAttribute("sandbox")).toBe("allow-scripts");
    expect(frame.sandbox.contains("allow-same-origin")).toBe(false);
  });

  it("answers ui/initialize, then sends the call's input and result once the view is initialized", async () => {
    const { echoes } = mountCard(
      viewDoc(`send({ id: 1, method: "ui/initialize", params: { protocolVersion: "2025-06-18" } });
               send({ method: "ui/notifications/initialized" });`),
    );
    await vi.waitFor(() => expect(echoes.length).toBeGreaterThanOrEqual(3));
    expect(echoes[0]).toMatchObject({
      id: 1,
      result: { protocolVersion: "2025-06-18", hostContext: { displayMode: "inline" } },
    });
    expect(echoes).toContainEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-input",
      params: { arguments: { series: "a" } },
    });
    expect(echoes).toContainEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-result",
      params: app.result,
    });
  });

  it("refuses tools/call, resources/read and ui/message with -32601", async () => {
    const { echoes } = mountCard(
      viewDoc(`send({ id: 2, method: "tools/call", params: { name: "plot" } });
               send({ id: 3, method: "resources/read", params: { uri: "ui://x" } });
               send({ id: 4, method: "ui/message", params: {} });`),
    );
    await vi.waitFor(() => expect(echoes).toHaveLength(3));
    for (const id of [2, 3, 4]) {
      expect(echoes).toContainEqual(
        expect.objectContaining({ id, error: expect.objectContaining({ code: METHOD_NOT_FOUND }) }),
      );
    }
  });

  it("follows the view's size up to 60vh and ignores a message from any other window", async () => {
    const { frame, echoes } = mountCard(
      viewDoc(`send({ method: "ui/notifications/size-changed", params: { width: 300, height: 5000 } });
               send({ id: 9, method: "tools/call" });`),
    );
    await vi.waitFor(() => expect(echoes).toHaveLength(1));
    expect(frame.style.height).toBe("5000px");
    expect(frame.clientHeight).toBeLessThanOrEqual(Math.ceil(innerHeight * 0.6));

    dispatchEvent(
      new MessageEvent("message", {
        source: window,
        data: { method: "ui/notifications/size-changed", params: { height: 40 } },
      }),
    );
    expect(frame.style.height).toBe("5000px");
  });

  it("drops the bridge once the frame loads a second document", async () => {
    const { frame } = mountCard(
      viewDoc(`send({ method: "ui/notifications/size-changed", params: { height: 40 } });`),
    );
    await vi.waitFor(() => expect(frame.style.height).toBe("40px"));
    const reloaded = new Promise((resolve) =>
      frame.addEventListener("load", resolve, { once: true }),
    );
    frame.srcdoc = viewDoc(
      `setTimeout(() => send({ method: "ui/notifications/size-changed", params: { height: 90 } }), 50);`,
    );
    await reloaded;
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(frame.style.height).toBe("40px");
  });

  it("drops a view that never reports a size for one muted line, keeping the card", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout"] });
    const { card, frame } = mountCard(viewDoc(""));
    await new Promise((resolve) => frame.addEventListener("load", resolve, { once: true }));
    vi.advanceTimersByTime(MCP_APP_LOAD_MS);
    expect(card.querySelector("iframe")).toBeNull();
    expect(card.querySelector(".tool-mcp-app-failed")?.textContent).toBe(
      "The app view could not load.",
    );
  });
});
