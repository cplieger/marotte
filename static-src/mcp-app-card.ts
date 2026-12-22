// A tool card's app region: the status line, the frame's slot and the card-drawn answers to the view's asks, links
// and messages. The host (mcp-app-host.ts) drives it through the McpAppView it exposes.

import { effect, el, touch } from "@cplieger/reactive";
import { composerTakesSuggestion, suggestComposerText } from "./composer-state.js";
import { composerText } from "./composer-value.js";
import { BridgeError } from "./mcp-app-bridge.js";
import type { McpAppView } from "./mcp-app-host.js";
import { gate, hidesText } from "./url-safety.js";

const REFUSED = -32000;
const INVALID_PARAMS = -32602;
const MESSAGE_BYTES = 16 * 1024;
const PREVIEW_CHARS = 200;
/** How long an ask's dialog must stand still before Allow once takes a click. */
const ASK_ARM_MS = 500;

interface LinkTarget {
  href: string;
  host: string;
  /** The percent-decoded path, as the reader should judge it. */
  path: string;
}

/**
 * The link the card may draw for a view's `ui/open-link`, or null: http or https only, never marotte's own origin,
 * and never a path whose first decoded segment is `api` on any host, since another name for this box is another
 * origin and the server routes on the decoded path.
 */
export function linkTarget(url: unknown): LinkTarget | null {
  const live = typeof url === "string" ? gate(url) : null;
  if (live === null) {
    return null;
  }
  const u = live;
  if (u.origin === location.origin) {
    return null;
  }
  let path: string;
  try {
    path = decodeURIComponent(u.pathname);
  } catch {
    return null;
  }
  // The label shows the decoded path, so one that decodes to a control or a bidi control would read unlike it opens.
  if (hidesText(path)) {
    return null;
  }
  const segments: string[] = [];
  for (const s of path.split("/")) {
    if (s === "..") {
      segments.pop();
    } else if (s !== "" && s !== ".") {
      segments.push(s);
    }
  }
  if (segments[0]?.toLowerCase() === "api") {
    return null;
  }
  return { href: u.href, host: u.host, path };
}

function messageText(params: Record<string, unknown>): string | null {
  if (params["role"] !== "user") {
    return null;
  }
  const content = params["content"];
  const blocks: unknown[] = Array.isArray(content) ? content : [content];
  const texts: string[] = [];
  for (const b of blocks) {
    if (b === null || typeof b !== "object" || !("type" in b) || b.type !== "text") {
      return null;
    }
    if (!("text" in b) || typeof b.text !== "string") {
      return null;
    }
    texts.push(b.text);
  }
  const text = texts.join("\n\n");
  if (text === "" || new TextEncoder().encode(text).length > MESSAGE_BYTES) {
    return null;
  }
  return text;
}

/** The whole of what the call submits, indented; the dialog scrolls it rather than cut it. */
function shownArguments(v: unknown): string {
  try {
    return JSON.stringify(v ?? {}, null, 2);
  } catch {
    return "The arguments cannot be shown.";
  }
}

/** One ask waiting for the tab's one dialog; `show` draws it once it reaches the head of the queue. */
interface QueuedAsk {
  show(): void;
}

// One dialog per tab, so a request the reader is not reading can never be the one a click lands on.
const askQueue: QueuedAsk[] = [];

function queueAsk(a: QueuedAsk): void {
  askQueue.push(a);
  if (askQueue.length === 1) {
    a.show();
  }
}

function unqueueAsk(a: QueuedAsk): void {
  const i = askQueue.indexOf(a);
  if (i < 0) {
    return;
  }
  askQueue.splice(i, 1);
  if (i === 0) {
    askQueue[0]?.show();
  }
}

export interface McpAppCard {
  root: HTMLElement;
  view: McpAppView;
  /** Removes the region's drawn answers and stops watching the composer. */
  dispose(): void;
}

/** The region for the view of one card's call; `server` names the app in the message chip. */
export function mcpAppCard(card: {
  chatID: string;
  turn: string;
  toolCallID: string;
  server: string;
}): McpAppCard {
  const line = el("p", { className: "tool-mcp-app-status", role: "status" });
  line.hidden = true;
  const slot = el("div", { className: "tool-mcp-app-frame" });
  const link = el("div", { className: "tool-mcp-app-link" });
  const message = el("div", { className: "tool-mcp-app-message" });
  const root = el("div", { className: "tool-mcp-app" }, line, slot, link, message);
  // The asks' dialogs, each ended by its call's abort.
  const openAsks = new Set<() => void>();
  let stopWatch: (() => void) | null = null;

  const clearMessage = (): void => {
    stopWatch?.();
    stopWatch = null;
    message.replaceChildren();
  };

  const view: McpAppView = {
    chatID: card.chatID,
    turn: card.turn,
    toolCallID: card.toolCallID,
    slot,
    status(s) {
      switch (s.kind) {
        case "loading":
          line.textContent = "Loading app view";
          line.hidden = false;
          return;
        case "shown":
          line.hidden = true;
          return;
        case "text":
          line.textContent = s.reason;
          line.hidden = false;
          return;
      }
    },
    ask(call, signal) {
      return new Promise<boolean>((resolve, reject) => {
        const allow = el(
          "button",
          { type: "button", className: "uip-ask-ok", "aria-disabled": "true" },
          "Allow once",
        );
        const deny = el("button", { type: "button", className: "uip-ask-cancel" }, "Deny");
        const title = el(
          "h2",
          { className: "uip-ask-title" },
          `The ${card.server} app wants to run `,
          el("code", {}, call.tool),
        );
        const args = el(
          "dl",
          { className: "uip-ask-details" },
          el("dt", {}, "Arguments"),
          el(
            "dd",
            {},
            el("pre", { className: "tool-mcp-app-args" }, shownArguments(call.arguments)),
          ),
        );
        // A modal dialog, so the view's own size never places it and the frame takes no pointer input while it is
        // open. Allow once takes a click only once the dialog has stood still for ASK_ARM_MS, so a click meant for
        // the view, or for the request shown before, is not a consent.
        const dialog = el(
          "dialog",
          { className: "uip-ask tool-mcp-app-ask", "aria-label": "App tool call" },
          title,
          args,
          el("div", { className: "uip-ask-actions" }, deny, allow),
        ) as HTMLDialogElement;
        let armed = false;
        let timer: ReturnType<typeof setTimeout> | undefined;
        const disarm = (): void => {
          armed = false;
          allow.setAttribute("aria-disabled", "true");
          clearTimeout(timer);
          timer = setTimeout(() => {
            armed = true;
            allow.setAttribute("aria-disabled", "false");
          }, ASK_ARM_MS);
        };
        let done = false;
        const queued: QueuedAsk = {
          show() {
            document.body.append(dialog);
            dialog.showModal();
            deny.focus();
            disarm();
            window.addEventListener("resize", disarm);
          },
        };
        const stop = (): void => {
          done = true;
          openAsks.delete(onAbort);
          signal.removeEventListener("abort", onAbort);
          window.removeEventListener("resize", disarm);
          clearTimeout(timer);
          if (dialog.open) {
            dialog.close();
          }
          dialog.remove();
          unqueueAsk(queued);
        };
        const settle = (allowed: boolean): void => {
          stop();
          resolve(allowed);
        };
        const onAbort = (): void => {
          stop();
          reject(new Error("The call stopped waiting"));
        };
        allow.addEventListener("click", () => {
          if (armed) {
            settle(true);
          }
        });
        deny.addEventListener("click", () => {
          settle(false);
        });
        // Escape closes the dialog: a deny.
        dialog.addEventListener("close", () => {
          if (!done) {
            settle(false);
          }
        });
        if (signal.aborted) {
          onAbort();
          return;
        }
        signal.addEventListener("abort", onAbort, { once: true });
        openAsks.add(onAbort);
        queueAsk(queued);
      });
    },
    openLink(params) {
      const t = linkTarget(params["url"]);
      if (t === null) {
        return Promise.reject(new BridgeError(REFUSED, "The link was refused"));
      }
      const a = el(
        "a",
        {
          href: t.href,
          target: "_blank",
          rel: "noopener noreferrer",
          referrerpolicy: "no-referrer",
        },
        `${t.host}${t.path}`,
      );
      const dismiss = el("button", { type: "button", className: "btn-small" }, "Dismiss");
      dismiss.addEventListener("click", () => {
        link.replaceChildren();
      });
      link.replaceChildren(el("span", {}, "The app offers a link: "), a, dismiss);
      return Promise.resolve({});
    },
    message(params) {
      const text = messageText(params);
      if (text === null) {
        return Promise.reject(
          new BridgeError(INVALID_PARAMS, "Only a user message of text up to 16 KiB is taken"),
        );
      }
      clearMessage();
      const insert = el("button", { type: "button", className: "btn-small primary" }, "Insert");
      const note = el("span", { className: "tool-mcp-app-note" });
      const refresh = (): void => {
        const takes = composerTakesSuggestion(card.chatID);
        insert.setAttribute("aria-disabled", String(!takes));
        note.textContent = takes ? `from ${card.server} app` : "Clear the composer first";
      };
      insert.addEventListener("click", () => {
        void suggestComposerText(card.chatID, text, card.server).then((placed) => {
          if (placed) {
            clearMessage();
            return;
          }
          refresh();
          if (insert.isConnected) {
            note.textContent = "The chat's draft already holds text; clear it first";
          }
        });
      });
      const dismiss = el("button", { type: "button", className: "btn-small" }, "Dismiss");
      dismiss.addEventListener("click", clearMessage);
      message.append(
        el("span", {}, "The app suggested a message"),
        el(
          "blockquote",
          {},
          text.length > PREVIEW_CHARS ? `${text.slice(0, PREVIEW_CHARS)}…` : text,
        ),
        insert,
        note,
        dismiss,
      );
      // The box's text decides Insert for the chat on screen; another chat's draft changes only on a switch.
      stopWatch = effect(() => {
        touch(composerText);
        refresh();
      });
      return Promise.resolve({});
    },
  };

  return {
    root,
    view,
    dispose() {
      clearMessage();
      link.replaceChildren();
      for (const end of [...openAsks]) {
        end();
      }
    },
  };
}
