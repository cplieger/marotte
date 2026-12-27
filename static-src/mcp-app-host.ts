// Mounts one tool card's MCP App view: the mount request, the sandboxed frame on the document route, the bridge
// over the bootstrap's port, the size deadline, keep-alive and the view's own tool calls. The server owns every
// binding; this module names only the card's (chat, turn, tool call id) and then the mount id it was given.

import { apiGetTypedOrError, apiPostTypedOrError, apiWriteOrError } from "./api-client.js";
import { THEME_ATTRIBUTE } from "./ls-keys.js";
import {
  BridgeError,
  McpAppBridge,
  bindHello,
  type BridgeHost,
  type BridgeOutcome,
} from "./mcp-app-bridge.js";
import { seg } from "./path-segment.js";
import {
  decodeMcpAppCallLine,
  decodeMcpAppMount,
  decodeMcpAppSettle,
} from "./wire/decoders.gen.js";
import type { McpAppCallLine, McpAppData } from "./wire/types.gen.js";

/** What the card shows for its view: the loading line, the frame, or its text output with `reason`. */
export type McpAppStatus =
  { kind: "loading" } | { kind: "shown" } | { kind: "text"; reason: string };

/** The card a view mounts in, and the card-drawn answers to the view's asks, links and messages. */
export interface McpAppView {
  chatID: string;
  turn: string;
  toolCallID: string;
  /** Where the frame goes, below the card header. */
  slot: HTMLElement;
  status(s: McpAppStatus): void;
  /** The reader's Allow once (true) or Deny (false) for a view call the policy asks about. */
  ask(call: { tool: string; arguments: unknown }, signal: AbortSignal): Promise<boolean>;
  openLink(params: Record<string, unknown>, signal: AbortSignal): Promise<unknown>;
  message(params: Record<string, unknown>, signal: AbortSignal): Promise<unknown>;
}

export interface McpAppHandle {
  /** Ends the view and its calls and releases the mount; the card shows nothing more from it. */
  dispose(): void;
  /** The card's call ended: a view mounted while it ran gets its outcome from the server; once per handle. */
  settle(): void;
}

const DEADLINE_MS = 10_000;
const KEEP_ALIVE_MS = 120_000;
const MAX_HEIGHT = 0.6;
// Each call is a long poll; 4 per tab leave 2 of the browser's 6 HTTP/1.1 connections for sends and events.
const CALLS_PER_MOUNT = 2;
const CALLS_PER_TAB = 4;
// A view's budget, checked before a call is queued: the calls it holds waiting or running, one call's serialised
// arguments (the server's own cap) and all of its held calls' arguments together.
const CALLS_PER_VIEW = 16;
const CALL_BYTES = 1 << 20;
const HELD_BYTES = 4 << 20;
const MOUNT_GONE = "mount-gone";
// The server's result-cut reason (mcpAppReasons): a settle that answers nothing gives the view no result.
const RESULT_CUT = "The call's result was not kept whole, so its app view would get no result.";
const REFUSED = -32000;
const INVALID_PARAMS = -32602;
const INTERNAL_ERROR = -32603;

interface Waiting {
  lane: object;
  start: () => void;
}

const waiting: Waiting[] = [];
const running = new Map<object, number>();
let runningTotal = 0;

function pump(): void {
  for (let i = 0; i < waiting.length && runningTotal < CALLS_PER_TAB;) {
    const w = waiting[i];
    if (w === undefined) {
      return;
    }
    const n = running.get(w.lane) ?? 0;
    if (n >= CALLS_PER_MOUNT) {
      i++;
      continue;
    }
    waiting.splice(i, 1);
    running.set(w.lane, n + 1);
    runningTotal++;
    w.start();
  }
}

/** Runs `fn` once `lane` and the tab have a free call slot, in arrival order; aborted before then, it never runs. */
async function inLane<T>(lane: object, signal: AbortSignal, fn: () => Promise<T>): Promise<T> {
  await new Promise<void>((resolve, reject) => {
    if (signal.aborted) {
      reject(new BridgeError(INTERNAL_ERROR, "The call was cancelled"));
      return;
    }
    const onAbort = (): void => {
      const i = waiting.indexOf(w);
      if (i >= 0) {
        waiting.splice(i, 1);
      }
      reject(new BridgeError(INTERNAL_ERROR, "The call was cancelled"));
    };
    const w: Waiting = {
      lane,
      start: () => {
        signal.removeEventListener("abort", onAbort);
        resolve();
      },
    };
    signal.addEventListener("abort", onAbort, { once: true });
    waiting.push(w);
    pump();
  });
  try {
    return await fn();
  } finally {
    const n = (running.get(lane) ?? 1) - 1;
    if (n === 0) {
      running.delete(lane);
    } else {
      running.set(lane, n);
    }
    runningTotal--;
    pump();
  }
}

async function* ndjsonLines(body: ReadableStream<Uint8Array>): AsyncGenerator {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buf = "";
  try {
    for (;;) {
      const chunk = await reader.read();
      buf += chunk.done ? decoder.decode() : decoder.decode(chunk.value, { stream: true });
      let nl = buf.indexOf("\n");
      while (nl >= 0 || (chunk.done && buf.trim() !== "")) {
        const line = (nl >= 0 ? buf.slice(0, nl) : buf).trim();
        buf = nl >= 0 ? buf.slice(nl + 1) : "";
        if (line !== "") {
          try {
            yield JSON.parse(line) as unknown;
          } catch {
            // A torn line carries no answer.
          }
        }
        nl = buf.indexOf("\n");
      }
      if (chunk.done) {
        return;
      }
    }
  } finally {
    void reader.cancel().catch(() => undefined);
  }
}

function callLine(v: unknown): McpAppCallLine | null {
  try {
    return decodeMcpAppCallLine(v);
  } catch {
    return null;
  }
}

async function refusal(r: Response): Promise<string> {
  try {
    const body = (await r.json()) as unknown;
    if (
      body !== null &&
      typeof body === "object" &&
      "error" in body &&
      typeof body.error === "string"
    ) {
      return body.error;
    }
  } catch {
    // No JSON body: the status line below names the failure.
  }
  return `The call failed (HTTP ${r.status})`;
}

function maxHeight(): number {
  return Math.floor(window.innerHeight * MAX_HEIGHT);
}

function hostContext(): Record<string, unknown> {
  const theme =
    document.documentElement.getAttribute(THEME_ATTRIBUTE) === "light" ? "light" : "dark";
  return {
    theme,
    displayMode: "inline",
    availableDisplayModes: ["inline"],
    containerDimensions: { maxHeight: maxHeight() },
  };
}

// One mount attempt; a remount after mount-gone is a new attempt with its own token, nonce and deadline.
interface Attempt {
  id: string;
  abort: AbortController;
  deadline: ReturnType<typeof setTimeout>;
  keepAlive: ReturnType<typeof setInterval> | undefined;
  frame: HTMLIFrameElement | null;
  cancelHello: () => void;
  bridge: McpAppBridge | null;
  sized: boolean;
  /** A Bot chat or an unattended run: nobody reads the view's suggested messages. */
  unattended: boolean;
  /** The view's calls waiting or running, and their serialised arguments' bytes. */
  held: number;
  heldBytes: number;
  /** The mount bound a call still open, whose outcome comes from the settle route. */
  running: boolean;
  /** What the view gets after its tool-input, once known. */
  outcome: BridgeOutcome | null;
}

class Host implements McpAppHandle {
  private attempt: Attempt | null = null;
  private observer: IntersectionObserver | null = null;
  private visible = false;
  private started = false;
  private over = false;
  private done = false;

  constructor(private readonly view: McpAppView) {}

  observe(): void {
    this.observer = new IntersectionObserver((entries) => {
      const e = entries.at(-1);
      this.visible = e?.isIntersecting === true;
      if (this.visible && !this.started) {
        this.started = true;
        this.start();
      }
    });
    this.observer.observe(this.view.slot);
  }

  dispose(): void {
    if (!this.over) {
      this.finish(null);
    }
  }

  settle(): void {
    if (this.done) {
      return;
    }
    this.done = true;
    const a = this.attempt;
    // An attempt still mounting reads done when its answer arrives; none yet mounts the settled call.
    if (a?.running === true) {
      void this.settleFrom(a);
    }
  }

  private base(id: string): string {
    return `/api/mcp-apps/${seg(id)}`;
  }

  private start(): void {
    const a: Attempt = {
      id: "",
      abort: new AbortController(),
      deadline: setTimeout(() => {
        this.end(a, "The app view did not load");
      }, DEADLINE_MS),
      keepAlive: undefined,
      frame: null,
      cancelHello: () => undefined,
      bridge: null,
      sized: false,
      unattended: false,
      held: 0,
      heldBytes: 0,
      running: false,
      outcome: null,
    };
    this.attempt = a;
    this.view.status({ kind: "loading" });
    void this.mount(a);
  }

  private async mount(a: Attempt): Promise<void> {
    const r = await apiPostTypedOrError(
      `/api/chats/${seg(this.view.chatID)}/mcp-apps`,
      { turn: this.view.turn, tool_call_id: this.view.toolCallID },
      decodeMcpAppMount,
      a.abort.signal,
    );
    if (this.attempt !== a) {
      return;
    }
    const m = r.data;
    if (m === null) {
      this.end(a, "The app view could not be loaded");
      return;
    }
    const { mount, token, nonce, payload } = m;
    if (
      m.fallback !== undefined ||
      mount === undefined ||
      token === undefined ||
      nonce === undefined ||
      payload === undefined
    ) {
      this.end(a, m.reason ?? "The app view could not be loaded");
      return;
    }
    a.id = mount;
    a.unattended = m.unattended === true;
    a.running = m.running === true;
    if (!a.running) {
      a.outcome = { result: payload.result };
    }
    this.frame(a, token, nonce, payload, m.tool ?? "");
    if (a.running && this.done) {
      void this.settleFrom(a);
    }
  }

  private async settleFrom(a: Attempt): Promise<void> {
    const r = await apiGetTypedOrError(`${this.base(a.id)}/settle`, decodeMcpAppSettle, a.abort.signal);
    if (this.attempt !== a) {
      return;
    }
    if (r.status === 410 && r.code === MOUNT_GONE) {
      this.gone(a);
      return;
    }
    const s = r.data;
    // A 409 means the card ended before its call did, which the server's ordering rules out: no retry.
    if (s === null || s.fallback !== undefined) {
      this.end(a, s?.reason ?? RESULT_CUT);
      return;
    }
    if (s.remount === true) {
      this.teardown(a, true);
      this.start();
      return;
    }
    let outcome: BridgeOutcome;
    if (s.cancelled !== undefined) {
      outcome = { cancelled: s.cancelled };
    } else if ("result" in s) {
      outcome = { result: s.result };
    } else {
      this.end(a, RESULT_CUT);
      return;
    }
    a.outcome = outcome;
    a.bridge?.settle(outcome);
  }

  private frame(a: Attempt, token: string, nonce: string, payload: McpAppData, tool: string): void {
    const f = document.createElement("iframe");
    f.setAttribute("sandbox", "allow-scripts");
    f.setAttribute("referrerpolicy", "no-referrer");
    f.title = tool === "" ? "App view" : `${tool} app view`;
    f.style.maxHeight = `${MAX_HEIGHT * 100}vh`;
    let loads = 0;
    f.addEventListener("load", () => {
      // The first load is the mounted document; any later one is the view navigating its frame.
      if (++loads > 1) {
        this.end(a, "The app view left its page");
      }
    });
    a.cancelHello = bindHello(f, nonce, (port) => {
      a.bridge = new McpAppBridge(port, {
        payload: { arguments: payload.arguments },
        hostContext: hostContext(),
        host: this.bridgeHost(a),
      });
      if (a.outcome !== null) {
        a.bridge.settle(a.outcome);
      }
      a.keepAlive = setInterval(() => {
        void this.keepAlive(a);
      }, KEEP_ALIVE_MS);
    });
    f.src = `/mcp-app/${seg(token)}`;
    a.frame = f;
    this.view.slot.append(f);
  }

  private bridgeHost(a: Attempt): BridgeHost {
    return {
      callTool: (params, signal) => this.admit(a, params, signal),
      openLink: (params, signal) => this.view.openLink(params, signal),
      message: (params, signal) =>
        a.unattended
          ? Promise.reject(new BridgeError(INTERNAL_ERROR, "Nobody reads this chat live"))
          : this.view.message(params, signal),
      sized: (height) => {
        if (a.frame === null) {
          return;
        }
        a.frame.style.height = `${Math.min(height, maxHeight())}px`;
        if (!a.sized) {
          a.sized = true;
          clearTimeout(a.deadline);
          this.view.status({ kind: "shown" });
        }
      },
    };
  }

  private async keepAlive(a: Attempt): Promise<void> {
    if (!this.visible || a.bridge === null) {
      return;
    }
    const r = await apiWriteOrError("PUT", this.base(a.id), undefined, a.abort.signal);
    if (r.status === 410 && r.code === MOUNT_GONE) {
      this.gone(a);
    }
  }

  /** Serialises a view's call and holds it within the view's budget, refusing it before it is queued otherwise. */
  private async admit(
    a: Attempt,
    params: Record<string, unknown>,
    signal: AbortSignal,
  ): Promise<unknown> {
    const name = params["name"];
    const args = params["arguments"] ?? {};
    if (typeof name !== "string") {
      throw new BridgeError(INVALID_PARAMS, "tools/call needs a tool name");
    }
    if (a.held >= CALLS_PER_VIEW) {
      throw new BridgeError(
        REFUSED,
        `The view already has ${String(CALLS_PER_VIEW)} tool calls waiting or running`,
      );
    }
    let body: string;
    try {
      body = JSON.stringify({ name, arguments: args });
    } catch {
      throw new BridgeError(INVALID_PARAMS, "The call's arguments cannot be sent");
    }
    const bytes = new TextEncoder().encode(body).length;
    if (bytes > CALL_BYTES) {
      throw new BridgeError(INVALID_PARAMS, "The call's arguments are over 1 MiB");
    }
    if (a.heldBytes + bytes > HELD_BYTES) {
      throw new BridgeError(REFUSED, "The view's waiting tool calls are over 4 MiB");
    }
    a.held++;
    a.heldBytes += bytes;
    try {
      return await inLane(a, signal, () => this.call(a, name, args, body, signal));
    } finally {
      a.held--;
      a.heldBytes -= bytes;
    }
  }

  private async call(
    a: Attempt,
    name: string,
    args: unknown,
    body: string,
    signal: AbortSignal,
  ): Promise<unknown> {
    let r: Response;
    try {
      r = await fetch(`${this.base(a.id)}/calls`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body,
        signal,
      });
    } catch {
      throw new BridgeError(INTERNAL_ERROR, "The call could not reach marotte");
    }
    if (r.status === 410) {
      this.gone(a);
      throw new BridgeError(INTERNAL_ERROR, "The app view expired");
    }
    if (!r.ok || r.body === null) {
      throw new BridgeError(r.status === 400 ? INVALID_PARAMS : INTERNAL_ERROR, await refusal(r));
    }
    // An ask is answered beside the stream, so a call the server ends meanwhile still settles.
    const asks = new AbortController();
    const stop = (): void => {
      asks.abort();
    };
    signal.addEventListener("abort", stop, { once: true });
    try {
      for await (const raw of ndjsonLines(r.body)) {
        const line = callLine(raw);
        if (line?.ask !== undefined) {
          void this.answerAsk(a, line.ask, { tool: name, arguments: args }, asks.signal);
        } else if (line?.error !== undefined) {
          throw new BridgeError(line.error.code, line.error.message, line.error.data);
        } else if (line !== null && "result" in line) {
          return line.result;
        }
      }
    } catch (e) {
      throw e instanceof BridgeError
        ? e
        : new BridgeError(INTERNAL_ERROR, "The call's answer broke off");
    } finally {
      stop();
      signal.removeEventListener("abort", stop);
    }
    throw new BridgeError(INTERNAL_ERROR, "The call ended without an answer");
  }

  private async answerAsk(
    a: Attempt,
    call: string,
    asked: { tool: string; arguments: unknown },
    signal: AbortSignal,
  ): Promise<void> {
    let allow: boolean;
    try {
      allow = await this.view.ask(asked, signal);
    } catch {
      return;
    }
    if (signal.aborted) {
      return;
    }
    const r = await apiWriteOrError(
      "POST",
      `${this.base(a.id)}/asks/${seg(call)}`,
      { allow },
      signal,
    );
    if (r.status === 410 && r.code === MOUNT_GONE) {
      this.gone(a);
    }
  }

  // The mount ended on the server (expiry, eviction, restart, a retired session): a fresh mount. Only a bound view
  // reaches here, and a remount that never binds ends at its deadline, so remounts never outpace a view's load.
  private gone(a: Attempt): void {
    if (this.attempt !== a) {
      return;
    }
    this.teardown(a, false);
    this.start();
  }

  private end(a: Attempt, reason: string): void {
    if (this.attempt === a) {
      this.finish(reason);
    }
  }

  private finish(reason: string | null): void {
    this.over = true;
    this.observer?.disconnect();
    if (this.attempt !== null) {
      this.teardown(this.attempt, true);
    }
    if (reason !== null) {
      this.view.status({ kind: "text", reason });
    }
  }

  private teardown(a: Attempt, release: boolean): void {
    if (this.attempt === a) {
      this.attempt = null;
    }
    clearTimeout(a.deadline);
    clearInterval(a.keepAlive);
    a.cancelHello();
    a.bridge?.close();
    a.abort.abort();
    a.frame?.remove();
    if (release && a.id !== "") {
      void apiWriteOrError("DELETE", this.base(a.id));
    }
  }
}

/** Mounts the card's view once the card first scrolls into view; outside a secure context it mounts nothing. */
export function mountMcpApp(view: McpAppView): McpAppHandle {
  // Fetch Metadata reaches only potentially trustworthy URLs, and the /api gate passes a request without it.
  if ((globalThis as { readonly isSecureContext?: boolean }).isSecureContext !== true) {
    view.status({ kind: "text", reason: "App views need HTTPS" });
    return { dispose: () => undefined, settle: () => undefined };
  }
  const host = new Host(view);
  host.observe();
  return host;
}
