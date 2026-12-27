// The host end of an MCP App view's JSON-RPC (the MCP Apps extension). The view's bootstrap
// (internal/agent/mcp_app_frame.go mcpAppBootstrap) hands over one MessagePort in a nonce-bearing
// hello; every later message in either direction travels over that port, never a Window.

/** A JSON-RPC error the host answers a view request with. */
export class BridgeError extends Error {
  constructor(
    readonly code: number,
    message: string,
    readonly data?: unknown,
  ) {
    super(message);
  }
}

/** What the view's requests reach. A rejection with a BridgeError keeps its code; any other is -32603. */
export interface BridgeHost {
  callTool(params: Record<string, unknown>, signal: AbortSignal): Promise<unknown>;
  openLink(params: Record<string, unknown>, signal: AbortSignal): Promise<unknown>;
  message(params: Record<string, unknown>, signal: AbortSignal): Promise<unknown>;
  sized(height: number): void;
}

/** How the view's call ended: its result, or the reason it gave none. */
export type BridgeOutcome = { result: unknown } | { cancelled: string };

interface BridgeOptions {
  payload: { arguments: unknown };
  hostContext: Record<string, unknown>;
  host: BridgeHost;
}

const REFUSED = -32000;
const INVALID_REQUEST = -32600;
// A view's requests the host is still answering; past it a request is refused before any work is queued for it.
const MAX_IN_FLIGHT = 64;
const METHOD_NOT_FOUND = -32601;
const INTERNAL_ERROR = -32603;

type ID = string | number;

function asObject(v: unknown): Record<string, unknown> | null {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : null;
}

/**
 * Waits for the one hello the frame's bootstrap sends: from the frame's own window, a JSON-RPC
 * notification `ui/marotte-hello` carrying the mount's nonce and exactly one port. The first such
 * message binds and stops the listener; every other window message is ignored. Returns a cancel.
 */
export function bindHello(
  frame: HTMLIFrameElement,
  nonce: string,
  onBound: (port: MessagePort) => void,
): () => void {
  const listener = (e: MessageEvent): void => {
    // The frame's window is read per message: a card built off the page has none yet. A frame sandboxed without
    // allow-same-origin has an opaque origin, which serialises as "null".
    if (e.source === null || e.source !== frame.contentWindow || e.origin !== "null") {
      return;
    }
    const msg = asObject(e.data);
    const params = asObject(msg?.["params"]);
    const port = e.ports[0];
    if (
      msg?.["jsonrpc"] !== "2.0" ||
      msg["method"] !== "ui/marotte-hello" ||
      "id" in msg ||
      params?.["nonce"] !== nonce ||
      e.ports.length !== 1 ||
      port === undefined
    ) {
      return;
    }
    cancel();
    onBound(port);
  };
  const cancel = (): void => {
    window.removeEventListener("message", listener);
  };
  window.addEventListener("message", listener);
  return cancel;
}

/** Serves one bound view over its port until close. */
export class McpAppBridge {
  private initialized = false;
  private delivered = false;
  private closed = false;
  private outcome: BridgeOutcome | null = null;
  private outcomeSent = false;
  private readonly inFlight = new Map<ID, AbortController>();

  constructor(
    private readonly port: MessagePort,
    private readonly opts: BridgeOptions,
  ) {
    port.onmessage = (e: MessageEvent) => {
      this.receive(e.data);
    };
  }

  /** Closes the port and aborts every in-flight request; nothing is answered after. */
  close(): void {
    if (this.closed) {
      return;
    }
    this.closed = true;
    this.port.onmessage = null;
    this.port.close();
    for (const c of this.inFlight.values()) {
      c.abort();
    }
    this.inFlight.clear();
  }

  /**
   * Sends the view the call's outcome once, after its tool-input: an outcome that arrives before the view
   * initialized waits for it, and a second one is ignored.
   */
  settle(outcome: BridgeOutcome): void {
    if (this.outcome !== null) {
      return;
    }
    this.outcome = outcome;
    this.sendOutcome();
  }

  private sendOutcome(): void {
    if (!this.delivered || this.outcome === null || this.outcomeSent) {
      return;
    }
    this.outcomeSent = true;
    if ("result" in this.outcome) {
      this.send({ method: "ui/notifications/tool-result", params: this.outcome.result });
    } else {
      this.send({ method: "ui/notifications/tool-cancelled", params: { reason: this.outcome.cancelled } });
    }
  }

  private send(msg: Record<string, unknown>): void {
    if (!this.closed) {
      this.port.postMessage({ jsonrpc: "2.0", ...msg });
    }
  }

  private refuse(id: ID, code: number, message: string, data?: unknown): void {
    this.send({ id, error: data === undefined ? { code, message } : { code, message, data } });
  }

  private receive(data: unknown): void {
    const msg = asObject(data);
    if (msg === null) {
      return;
    }
    const rawID = msg["id"];
    const id = typeof rawID === "string" || typeof rawID === "number" ? rawID : undefined;
    const method = msg["method"];
    if (typeof method !== "string") {
      return;
    }
    const params = msg["params"] === undefined ? {} : asObject(msg["params"]);
    if (msg["jsonrpc"] !== "2.0" || params === null) {
      if (id !== undefined) {
        this.refuse(id, INVALID_REQUEST, "Invalid request");
      }
      return;
    }
    if (id === undefined) {
      this.notify(method, params);
    } else {
      this.request(id, method, params);
    }
  }

  private notify(method: string, params: Record<string, unknown>): void {
    switch (method) {
      case "ui/notifications/initialized":
        // The extension forbids host notifications before initialized; the input goes once.
        if (this.initialized && !this.delivered) {
          this.delivered = true;
          this.send({
            method: "ui/notifications/tool-input",
            params: { arguments: this.opts.payload.arguments },
          });
          this.sendOutcome();
        }
        return;
      case "ui/notifications/size-changed": {
        const height = params["height"];
        if (typeof height === "number" && Number.isFinite(height) && height > 0) {
          this.opts.host.sized(height);
        }
        return;
      }
      case "notifications/cancelled": {
        const target = params["requestId"];
        if (typeof target === "string" || typeof target === "number") {
          this.inFlight.get(target)?.abort();
          this.inFlight.delete(target);
        }
        return;
      }
      default:
    }
  }

  private request(id: ID, method: string, params: Record<string, unknown>): void {
    if (method === "ui/initialize") {
      if (this.initialized) {
        this.refuse(id, INVALID_REQUEST, "Already initialized");
        return;
      }
      this.initialized = true;
      const asked = params["protocolVersion"];
      this.send({
        id,
        result: {
          protocolVersion: typeof asked === "string" ? asked : "2026-01-26",
          hostInfo: { name: "marotte", version: "1" },
          hostCapabilities: { openLinks: {}, serverTools: {}, message: {} },
          hostContext: this.opts.hostContext,
        },
      });
      return;
    }
    if (!this.initialized) {
      this.refuse(id, INVALID_REQUEST, "Not initialized");
      return;
    }
    const host = this.opts.host;
    let run: ((p: Record<string, unknown>, s: AbortSignal) => Promise<unknown>) | undefined;
    switch (method) {
      case "ping":
        this.send({ id, result: {} });
        return;
      case "tools/call":
        run = host.callTool.bind(host);
        break;
      case "ui/open-link":
        run = host.openLink.bind(host);
        break;
      case "ui/message":
        run = host.message.bind(host);
        break;
      default:
        this.refuse(id, METHOD_NOT_FOUND, `${method} is not available in this host`);
        return;
    }
    if (this.inFlight.size >= MAX_IN_FLIGHT && !this.inFlight.has(id)) {
      this.refuse(id, REFUSED, "Too many requests in flight");
      return;
    }
    const ctl = new AbortController();
    this.inFlight.get(id)?.abort();
    this.inFlight.set(id, ctl);
    run(params, ctl.signal).then(
      (result) => {
        this.reply(id, ctl, () => {
          this.send({ id, result });
        });
      },
      (err: unknown) => {
        this.reply(id, ctl, () => {
          if (err instanceof BridgeError) {
            this.refuse(id, err.code, err.message, err.data);
          } else {
            this.refuse(id, INTERNAL_ERROR, "The host could not complete the request");
          }
        });
      },
    );
  }

  // A cancelled request gets no answer (MCP "Cancellation"); a reused id's older request is dropped.
  private reply(id: ID, ctl: AbortController, answer: () => void): void {
    if (ctl.signal.aborted || this.inFlight.get(id) !== ctl) {
      return;
    }
    this.inFlight.delete(id);
    answer();
  }
}
