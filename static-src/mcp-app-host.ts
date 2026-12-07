// The host side of an MCP App view (the MCP Apps extension, SEP-1865): a sandboxed frame in the tool card, loaded from
// the app route, and the postMessage JSON-RPC bridge the view talks to. kiro-cli routes none of a view's own
// requests (tools/call, resources/read, ui/message), so the bridge refuses them.

import { el } from "@cplieger/reactive";
import { queryAll } from "./dom.js";
import { seg } from "./path-segment.js";
import { isHttpURL } from "./url-safety.js";
import { THEME_ATTRIBUTE } from "./ls-keys.js";
import type { ToolMcpApp } from "./wire/types.gen.js";

/** How long a loaded view has to report its size before the card drops it for the load-failure line. */
export const MCP_APP_LOAD_MS = 10_000;

/** The frame's height cap; a taller view scrolls inside it. */
const MCP_APP_MAX_HEIGHT = "60vh";

/** JSON-RPC's method-not-found code, the answer to every view request the host does not serve. */
export const METHOD_NOT_FOUND = -32601;

const PROTOCOL_VERSION = "2025-06-18";

interface McpAppView {
  chatID: string;
  toolCallID: string;
  app: ToolMcpApp;
  input: unknown;
}

/** The view a card frames: a settled call with an app view in a chat (a workflow step's card has no chat to read
 *  it from), else null. */
export function mcpAppViewFor(
  toolCallID: string,
  status: string | undefined,
  app: ToolMcpApp | undefined,
  input: unknown,
  chatID: string | undefined,
): McpAppView | null {
  if (app === undefined || chatID === undefined || chatID === "" || status !== "completed") {
    return null;
  }
  return { chatID, toolCallID, app, input };
}

type Handler = (
  method: string,
  id: string | number | undefined,
  params: Record<string, unknown>,
) => void;

/** Each mounted view's bridge, keyed by its frame. The frame's window is looked up when a message lands, since a card
 *  is built off the page, where a frame has no window yet; a message from any other window finds none. */
const bridges = new WeakMap<HTMLIFrameElement, Handler>();
let listening = false;

function bridgeOf(source: MessageEventSource | null): Handler | undefined {
  if (source === null) {
    return undefined;
  }
  const frame = queryAll<HTMLIFrameElement>("iframe.tool-mcp-app").find(
    (f) => f.contentWindow === source,
  );
  return frame === undefined ? undefined : bridges.get(frame);
}

function onMessage(e: MessageEvent): void {
  const handler = bridgeOf(e.source);
  const data: unknown = e.data;
  if (handler === undefined || data === null || typeof data !== "object") {
    return;
  }
  const msg = data as Record<string, unknown>;
  const method = msg["method"];
  const rawID = msg["id"];
  const rawParams = msg["params"];
  if (typeof method !== "string") {
    return;
  }
  handler(
    method,
    typeof rawID === "string" || typeof rawID === "number" ? rawID : undefined,
    (rawParams !== null && typeof rawParams === "object" ? rawParams : {}) as Record<
      string,
      unknown
    >,
  );
}

/** Give a settled card with an app view its frame, after the header and before the details. Idempotent and
 *  one-way, like the field. */
export function syncMcpApp(card: HTMLElement, view: McpAppView | null): void {
  if (view === null || card.querySelector(".tool-mcp-app, .tool-mcp-app-failed") !== null) {
    return;
  }
  const summary = card.querySelector(".tool-summary");
  if (summary === null) {
    return;
  }
  const frame = document.createElement("iframe");
  frame.className = "tool-mcp-app";
  frame.title = `${view.app.tool || view.app.server} app view`;
  frame.src = `/api/chats/${seg(view.chatID)}/tools/${seg(view.toolCallID)}/app`;
  // Scripts only: without allow-same-origin the document's origin is opaque, so it reaches none of marotte's
  // cookies, storage or API.
  frame.setAttribute("sandbox", "allow-scripts");
  // The browser fetches the view when the card nears the viewport.
  frame.setAttribute("loading", "lazy");
  frame.style.height = "0px";
  frame.style.maxHeight = MCP_APP_MAX_HEIGHT;
  summary.after(frame);

  const post = (msg: Record<string, unknown>): void => {
    frame.contentWindow?.postMessage({ jsonrpc: "2.0", ...msg }, "*");
  };
  const refuse = (id: string | number, code: number, message: string): void => {
    post({ id, error: { code, message } });
  };

  let sized = false;
  // From the load, not the mount: a lazy frame below the fold has not been fetched yet.
  frame.addEventListener(
    "load",
    () => {
      setTimeout(() => {
        if (!sized) {
          bridges.delete(frame);
          frame.replaceWith(
            el("div", { className: "tool-mcp-app-failed" }, "The app view could not load."),
          );
        }
      }, MCP_APP_LOAD_MS);
    },
    { once: true },
  );
  // A second load is a document the view navigated to, so it loses the view's bridge.
  let loads = 0;
  frame.addEventListener("load", () => {
    loads += 1;
    if (loads > 1) {
      bridges.delete(frame);
    }
  });

  bridges.set(frame, (method, id, params) => {
    switch (method) {
      case "ui/initialize":
        if (id !== undefined) {
          post({
            id,
            result: {
              protocolVersion:
                typeof params["protocolVersion"] === "string"
                  ? params["protocolVersion"]
                  : PROTOCOL_VERSION,
              hostInfo: { name: "marotte", version: "1" },
              hostCapabilities: { openLinks: {} },
              hostContext: {
                theme:
                  document.documentElement.getAttribute(THEME_ATTRIBUTE) === "light"
                    ? "light"
                    : "dark",
                displayMode: "inline",
                availableDisplayModes: ["inline"],
              },
            },
          });
        }
        return;
      case "ui/notifications/initialized":
        // The extension forbids any host message before this one.
        post({ method: "ui/notifications/tool-input", params: { arguments: view.input ?? {} } });
        post({ method: "ui/notifications/tool-result", params: view.app.result ?? {} });
        return;
      case "ui/notifications/size-changed": {
        const height = params["height"];
        if (typeof height === "number" && Number.isFinite(height) && height > 0) {
          sized = true;
          frame.style.height = `${Math.ceil(height)}px`;
        }
        return;
      }
      case "ui/open-link": {
        if (id === undefined) {
          return;
        }
        const url = params["url"];
        if (typeof url !== "string" || !isHttpURL(url)) {
          refuse(id, -32000, "Invalid URL");
          return;
        }
        window.open(url, "_blank", "noopener,noreferrer");
        post({ id, result: {} });
        return;
      }
      default:
        if (id !== undefined) {
          refuse(id, METHOD_NOT_FOUND, `${method} is not available in this host`);
        }
    }
  });
  if (!listening) {
    listening = true;
    window.addEventListener("message", onMessage);
  }
}
