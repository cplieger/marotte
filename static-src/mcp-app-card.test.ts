import { afterEach, describe, expect, it, vi } from "vitest";
import type * as ChatActions from "./actions/chat.js";

// The server's compare-and-set: it places a suggestion only while the stored draft is empty.
const { suggestOutcome } = vi.hoisted(() => ({ suggestOutcome: { status: "success" } }));
vi.mock("./actions/chat.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ChatActions>()),
  suggestDraft: {
    name: "chat.suggest_draft",
    dispatch: () => ({ outcome: Promise.resolve(suggestOutcome) }),
  },
}));

import { _resetComposerStateForTest, composerDraft } from "./composer-state.js";
import { BridgeError } from "./mcp-app-bridge.js";
import { linkTarget, mcpAppCard } from "./mcp-app-card.js";

// Every card a test made, disposed after it so no ask of one test waits in the tab's queue for the next.
const made: { dispose(): void }[] = [];

function card(chatID = "c1", server = "weather") {
  const c = mcpAppCard({ chatID, turn: "t1", toolCallID: "tc1", server });
  made.push(c);
  document.body.append(c.root);
  return c;
}

function button(root: HTMLElement, label: string): HTMLButtonElement {
  const b = [...root.querySelectorAll("button")].find((x) => x.textContent === label);
  if (b === undefined) {
    throw new Error(`no ${label} button`);
  }
  return b;
}

async function refusal(p: Promise<unknown>): Promise<BridgeError> {
  try {
    await p;
  } catch (e) {
    if (e instanceof BridgeError) {
      return e;
    }
    throw e;
  }
  throw new Error("not refused");
}

afterEach(() => {
  for (const c of made.splice(0)) {
    c.dispose();
  }
  _resetComposerStateForTest();
  vi.restoreAllMocks();
  document.body.replaceChildren();
});

describe("linkTarget", () => {
  it.each([
    [`${location.origin}/somewhere`],
    ["https://other.example/api/chats"],
    ["https://other.example/%61pi/chats"],
    ["https://other.example/API/chats"],
    ["https://other.example/./api/chats"],
    ["https://other.example/x/../api/chats"],
    ["https://other.example/%2fapi/chats"],
    ["https://other.example/x/%2e%2e/api"],
    ["https://other.example/%E0%A4%A"],
    ["javascript:alert(1)"],
    ["\u0001javascript:alert(1)"],
    ["data:text/html,hi"],
    ["https://other.example@evil.example/"],
    ["https://other.ex\tample/"],
    // The label shows the decoded path: a bidi control or a control there would reorder or hide it.
    ["https://other.example/docs%E2%80%AEtxt.exe"],
    ["https://other.example/a%0Ab"],
    ["\\\\evil.example/x"],
    ["not a url"],
    [42],
  ])("refuses %s", (url) => {
    expect(linkTarget(url)).toBeNull();
  });

  it("names the host and the decoded path of a link elsewhere", () => {
    expect(linkTarget("https://docs.example:8443/a%20b/apis?q=1")).toEqual({
      href: "https://docs.example:8443/a%20b/apis?q=1",
      host: "docs.example:8443",
      path: "/a b/apis",
    });
  });
});

describe("the view's link", () => {
  it("draws a link the reader clicks, and opens nothing itself", async () => {
    const open = vi.spyOn(window, "open");
    const c = card();
    await expect(
      c.view.openLink({ url: "https://docs.example/guide" }, new AbortController().signal),
    ).resolves.toEqual({});
    const a = c.root.querySelector("a");
    expect(a?.href).toBe("https://docs.example/guide");
    expect(a?.textContent).toBe("docs.example/guide");
    expect(a?.target).toBe("_blank");
    expect(a?.rel).toBe("noopener noreferrer");
    expect(a?.referrerPolicy).toBe("no-referrer");
    expect(open).not.toHaveBeenCalled();
  });

  it("answers a refused link with an error and draws nothing", async () => {
    const c = card();
    const e = await refusal(
      c.view.openLink({ url: "https://other.example/api/chats" }, new AbortController().signal),
    );
    expect(e.code).toBe(-32000);
    expect(c.root.querySelector("a")).toBeNull();
  });

  it("keeps one link, the latest", async () => {
    const c = card();
    const s = new AbortController().signal;
    await c.view.openLink({ url: "https://one.example/" }, s);
    await c.view.openLink({ url: "https://two.example/" }, s);
    expect([...c.root.querySelectorAll("a")].map((a) => a.host)).toEqual(["two.example"]);
  });
});

function frames(n: number): Promise<void> {
  return new Promise((resolve) => {
    const step = (): void => {
      n -= 1;
      if (n <= 0) {
        resolve();
      } else {
        requestAnimationFrame(step);
      }
    };
    requestAnimationFrame(step);
  });
}

describe("the view's ask", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  const askDialog = (): HTMLDialogElement => {
    const d = document.querySelector<HTMLDialogElement>("dialog.tool-mcp-app-ask");
    if (d === null) {
      throw new Error("no ask dialog");
    }
    return d;
  };

  it("asks in a modal dialog and answers with the click", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const c = card();
    const s = new AbortController().signal;
    const allowed = c.view.ask({ tool: "refresh", arguments: { city: "Paris" } }, s);
    const d = askDialog();
    expect(d.matches(":modal")).toBe(true);
    expect(d.textContent).toContain("The weather app wants to run refresh");
    expect(d.textContent).toContain('"city": "Paris"');
    expect(document.activeElement).toBe(button(d, "Deny"));
    vi.advanceTimersByTime(500);
    button(d, "Allow once").click();
    await expect(allowed).resolves.toBe(true);
    expect(document.querySelector("dialog")).toBeNull();

    const denied = c.view.ask({ tool: "refresh", arguments: {} }, s);
    button(askDialog(), "Deny").click();
    await expect(denied).resolves.toBe(false);
    expect(document.querySelector("dialog")).toBeNull();
  });

  it("removes an ask the call stopped waiting on", async () => {
    const c = card();
    const ac = new AbortController();
    const asked = c.view.ask({ tool: "refresh", arguments: {} }, ac.signal);
    ac.abort();
    await expect(asked).rejects.toThrow();
    expect(document.querySelector("dialog")).toBeNull();
  });

  it("ends an open ask when the card is disposed", async () => {
    const c = card();
    const asked = c.view.ask({ tool: "refresh", arguments: {} }, new AbortController().signal);
    c.dispose();
    await expect(asked).rejects.toThrow();
    expect(document.querySelector("dialog")).toBeNull();
  });

  it("denies an ask whose dialog closes, as Escape does", async () => {
    const c = card();
    const asked = c.view.ask({ tool: "refresh", arguments: {} }, new AbortController().signal);
    askDialog().close();
    await expect(asked).resolves.toBe(false);
    expect(document.querySelector("dialog")).toBeNull();
  });

  it("ignores Allow once until the dialog has stood still for half a second", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const c = card();
    let answer: boolean | null = null;
    void c.view
      .ask({ tool: "refresh", arguments: {} }, new AbortController().signal)
      .then((a) => {
        answer = a;
      })
      .catch(() => undefined);
    const allow = button(askDialog(), "Allow once");
    expect(allow.getAttribute("aria-disabled")).toBe("true");
    allow.click();
    vi.advanceTimersByTime(400);
    window.dispatchEvent(new Event("resize"));
    vi.advanceTimersByTime(400);
    allow.click();
    expect(allow.isConnected).toBe(true);
    vi.advanceTimersByTime(100);
    expect(allow.getAttribute("aria-disabled")).toBe("false");
    allow.click();
    expect(allow.isConnected).toBe(false);
    return Promise.resolve().then(() => {
      expect(answer).toBe(true);
    });
  });

  it("keeps Allow once in place and armed when the view resizes its frame", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const c = card();
    void c.view
      .ask({ tool: "refresh", arguments: {} }, new AbortController().signal)
      .catch(() => undefined);
    vi.advanceTimersByTime(500);
    const allow = button(askDialog(), "Allow once");
    const before = allow.getBoundingClientRect();
    c.view.slot.style.height = "300px";
    await frames(2);
    const after = allow.getBoundingClientRect();
    expect([after.x, after.y]).toEqual([before.x, before.y]);
    expect(allow.getAttribute("aria-disabled")).toBe("false");
  });

  it("shows one dialog at a time and arms Allow once afresh for each request it shows", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const a = card();
    const b = card("c2", "files");
    const first = a.view.ask({ tool: "refresh", arguments: {} }, new AbortController().signal);
    const second = b.view.ask(
      { tool: "delete", arguments: { path: "/x" } },
      new AbortController().signal,
    );
    expect(document.querySelectorAll("dialog")).toHaveLength(1);
    vi.advanceTimersByTime(500);
    button(askDialog(), "Allow once").click();
    await expect(first).resolves.toBe(true);

    const next = askDialog();
    expect(next.textContent).toContain("The files app wants to run delete");
    expect(document.activeElement).toBe(button(next, "Deny"));
    const allow = button(next, "Allow once");
    expect(allow.getAttribute("aria-disabled")).toBe("true");
    allow.click();
    expect(next.isConnected).toBe(true);
    vi.advanceTimersByTime(500);
    allow.click();
    await expect(second).resolves.toBe(true);
  });

  it("shows the complete arguments, however long", () => {
    const c = card();
    const tail = "the-end-of-the-destination";
    const path = `${"a".repeat(5000)}/${tail}`;
    void c.view
      .ask({ tool: "write", arguments: { path } }, new AbortController().signal)
      .catch(() => undefined);
    const shown = askDialog().querySelector(".tool-mcp-app-args")?.textContent ?? "";
    expect(JSON.parse(shown)).toEqual({ path });
    expect(shown).toContain(tail);
  });

  it("lets Deny answer at once", async () => {
    const c = card();
    const denied = c.view.ask({ tool: "refresh", arguments: {} }, new AbortController().signal);
    button(askDialog(), "Deny").click();
    await expect(denied).resolves.toBe(false);
  });
});

describe("the view's message", () => {
  const msg = (text: string) => ({ role: "user", content: { type: "text", text } });

  it("puts the suggestion in the owning chat's draft on Insert, never on its own", async () => {
    const c = card();
    await expect(
      c.view.message(msg("Plot Lyon too"), new AbortController().signal),
    ).resolves.toEqual({});
    expect(c.root.textContent).toContain("The app suggested a message");
    expect(c.root.textContent).toContain("from weather app");
    expect(composerDraft("c1")).toBe("");
    button(c.root, "Insert").click();
    await vi.waitFor(() => {
      expect(composerDraft("c1")).toBe("Plot Lyon too");
    });
    expect(c.root.textContent).not.toContain("The app suggested a message");
  });

  it("previews 200 signs of a long suggestion, never half of an emoji", async () => {
    const c = card();
    const wave = "\u{1F44B}\u{1F3FD}";
    await c.view.message(msg(`${"a".repeat(199)}${wave} and more`), new AbortController().signal);
    expect(c.root.querySelector("blockquote")?.textContent).toBe(`${"a".repeat(199)}${wave}…`);
  });

  it("says so, and keeps the suggestion, when another device saved a draft first", async () => {
    suggestOutcome.status = "error";
    try {
      const c = card();
      await c.view.message(msg("Plot Lyon too"), new AbortController().signal);
      button(c.root, "Insert").click();
      await vi.waitFor(() => {
        expect(c.root.textContent).toContain("The chat's draft already holds text");
      });
      expect(composerDraft("c1")).toBe("");
      expect(c.root.textContent).toContain("The app suggested a message");
    } finally {
      suggestOutcome.status = "success";
    }
  });

  it("joins text blocks sent as a list", async () => {
    const c = card();
    const content = [
      { type: "text", text: "one" },
      { type: "text", text: "two" },
    ];
    await c.view.message({ role: "user", content }, new AbortController().signal);
    button(c.root, "Insert").click();
    await vi.waitFor(() => {
      expect(composerDraft("c1")).toBe("one\n\ntwo");
    });
  });

  it("disables Insert while the owning chat's draft holds text", async () => {
    const c = card();
    const s = new AbortController().signal;
    await c.view.message(msg("Plot Lyon too"), s);
    button(c.root, "Insert").click();
    await vi.waitFor(() => {
      expect(composerDraft("c1")).toBe("Plot Lyon too");
    });
    await c.view.message(msg("And Nice"), s);
    const insert = button(c.root, "Insert");
    expect(insert.getAttribute("aria-disabled")).toBe("true");
    expect(c.root.textContent).toContain("Clear the composer first");
    insert.click();
    expect(composerDraft("c1")).toBe("Plot Lyon too");
  });

  it.each([
    [{ role: "assistant", content: { type: "text", text: "hi" } }],
    [{ role: "user", content: { type: "image", data: "", mimeType: "image/png" } }],
    [{ role: "user", content: [{ type: "text", text: "hi" }, { type: "image" }] }],
    [{ role: "user", content: { type: "text", text: "" } }],
    [{ role: "user", content: { type: "text", text: "é".repeat(8193) } }],
  ])("refuses %j", async (params) => {
    const c = card();
    const e = await refusal(c.view.message(params, new AbortController().signal));
    expect(e.code).toBe(-32602);
    expect(c.root.querySelector("button")).toBeNull();
  });
});

describe("the view's status", () => {
  it("shows the loading line, hides it once shown and names a fallback's reason", () => {
    const c = card();
    const line = c.root.querySelector<HTMLElement>("[role=status]");
    c.view.status({ kind: "loading" });
    expect(line?.textContent).toBe("Loading app view");
    expect(line?.hidden).toBe(false);
    c.view.status({ kind: "shown" });
    expect(line?.hidden).toBe(true);
    c.view.status({ kind: "text", reason: "The app view did not load" });
    expect(line?.textContent).toBe("The app view did not load");
    expect(line?.hidden).toBe(false);
  });

  it("gives the frame its slot below the status line", () => {
    const c = card();
    expect(c.view.slot.parentElement).toBe(c.root);
    expect(c.view).toMatchObject({ chatID: "c1", turn: "t1", toolCallID: "tc1" });
  });
});
