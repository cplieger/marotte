// A page of another build reloads, by itself while hidden or from the banner's Reload, only once
// every write it holds has reached the server and been answered: a reload cuts a request off
// mid-flight and drops a queued one.

import { describe, it, expect, vi, beforeAll, beforeEach, afterEach } from "vitest";
import { userEvent } from "vitest/browser";
import { initActions } from "./actions/boot.js";
import { apiAction } from "./actions/index.js";
import { apiPost } from "./api-client.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import {
  _resetComposerStateForTest,
  initComposerState,
  restoreComposerState,
} from "./composer-state.js";
import { initKnowledgeTuningControls } from "./knowledge-tuning.js";
import { flushWrites } from "./pending-writes.js";
import { __testResetTracking, adoptSettings } from "./persist.js";
import { connectTo, nextTask } from "./__test-helpers__/build-skew.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { holdUnsaved, _resetForTest as resetUnsaved } from "./unsaved.js";

const OTHER_BUILD = "ffffffffffffffff";

const saveRow = apiAction<undefined, unknown>({
  name: "build-check-writes-test.save_row",
  request: () => ({ method: "POST", path: "/api/rows", body: {} }),
});

interface Sent {
  readonly method: string;
  readonly url: string;
  readonly body: string;
  readonly answer: () => void;
}

let sent: Sent[] = [];
let reloads = 0;
let visibility: DocumentVisibilityState = "visible";
let fields: HTMLElement[] = [];

function hide(): void {
  visibility = "hidden";
  document.dispatchEvent(new Event("visibilitychange"));
}

function reloadButton(): HTMLElement {
  const button = [...document.querySelectorAll<HTMLElement>("#banner-stack .banner *")].find(
    (n) => n.textContent === "Reload" && (n.tagName === "BUTTON" || n.tagName === "A"),
  );
  if (button === undefined) {
    throw new Error("no Reload button on the page");
  }
  return button;
}

function dialog(): HTMLDialogElement | null {
  return document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");
}

function made<K extends keyof HTMLElementTagNameMap>(tag: K, id: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  node.id = id;
  document.body.appendChild(node);
  return node;
}

function field<K extends "input" | "textarea">(tag: K, id: string): HTMLElementTagNameMap[K] {
  const node = made(tag, id);
  fields.push(node);
  return node;
}

beforeAll(() => {
  // Boot wires transport actions to transport.ts, which sends the composer's draft.
  initActions();
});

beforeEach(() => {
  sent = [];
  reloads = 0;
  visibility = "visible";
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  // Every request waits for its test to answer it.
  vi.stubGlobal(
    "fetch",
    (input: RequestInfo | URL, init?: RequestInit) =>
      new Promise<Response>((resolve) => {
        const url = String(input);
        sent.push({
          method: init?.method ?? "GET",
          url,
          body: typeof init?.body === "string" ? init.body : "",
          answer: () => {
            const body = url === "/api/settings" ? JSON.stringify(settingsPayload()) : "{}";
            resolve(new Response(body, { headers: { "content-type": "application/json" } }));
          },
        });
      }),
  );
  if (document.getElementById("banner-stack") === null) {
    made("div", "banner-stack");
  }
  _setReloadForTest(() => {
    reloads++;
  });
});

afterEach(() => {
  for (const node of fields) {
    node.remove();
  }
  fields = [];
  dialog()?.close();
  // A queued write left by a case would send into the next one.
  _resetComposerStateForTest();
  __testResetTracking();
  _resetForTest();
  resetPageReload();
  resetUnsaved();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("a write in flight when the page hides", () => {
  it("holds the reload until an action's write is answered", async () => {
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);
    hide();
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["POST /api/rows"]);
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("holds the reload until a write sent outside an action is answered", async () => {
    void apiPost("/api/login", {});
    connectTo(OTHER_BUILD);
    hide();
    await nextTask();
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});

describe("a write the page still holds queued when it hides", () => {
  it("sends the composer's unsaved draft, then reloads once it is answered", async () => {
    const box = field("textarea", "prompt-input");
    initComposerState();
    restoreComposerState("c1");
    await userEvent.type(box, "half a thought");
    connectTo(OTHER_BUILD);

    hide();
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["POST /api/command"]);
    expect(JSON.parse(sent[0]?.body ?? "{}")).toMatchObject({
      type: "set_draft",
      chat_id: "c1",
      payload: { text: "half a thought" },
    });
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("commits a settings box the person is still typing in, then reloads once it is saved", async () => {
    __testResetTracking();
    const box = field("input", "knowledge-include-patterns");
    initKnowledgeTuningControls();
    adoptSettings(settingsPayload());
    await userEvent.type(box, "docs/**");
    connectTo(OTHER_BUILD);

    hide();
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["PATCH /api/settings"]);
    expect(JSON.parse(sent[0]?.body ?? "{}")).toMatchObject({
      knowledge_include_patterns: ["docs/**"],
    });
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});

describe("the banner's Reload on a visible page", () => {
  it("sends the composer's unsaved draft, then reloads once it is answered", async () => {
    const box = field("textarea", "prompt-input");
    initComposerState();
    restoreComposerState("c1");
    await userEvent.type(box, "half a thought");
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["POST /api/command"]);
    expect(JSON.parse(sent[0]?.body ?? "{}")).toMatchObject({
      type: "set_draft",
      chat_id: "c1",
      payload: { text: "half a thought" },
    });
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("saves a settings box the person was typing in, then reloads once it is saved", async () => {
    __testResetTracking();
    const box = field("input", "knowledge-include-patterns");
    initKnowledgeTuningControls();
    adoptSettings(settingsPayload());
    await userEvent.type(box, "docs/**");
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["PATCH /api/settings"]);
    expect(JSON.parse(sent[0]?.body ?? "{}")).toMatchObject({
      knowledge_include_patterns: ["docs/**"],
    });
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads after a confirmed discard only once a write in flight is answered", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(dialog()).toBeNull();
    });
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["POST /api/rows"]);
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});

describe("a write made while the reload waits", () => {
  it("waits for a draft queued behind the same chat's draft still in flight", async () => {
    const box = field("textarea", "prompt-input");
    initComposerState();
    restoreComposerState("c1");
    await userEvent.type(box, "first");
    flushWrites();
    await userEvent.type(box, " second");
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    expect(sent.map((r) => JSON.parse(r.body) as unknown)).toMatchObject([
      { type: "set_draft", payload: { text: "first" } },
    ]);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(sent).toHaveLength(2);
    });
    await nextTask();
    await nextTask();
    expect(JSON.parse(sent[1]?.body ?? "{}")).toMatchObject({
      type: "set_draft",
      payload: { text: "first second" },
    });
    expect(reloads).toBe(0);

    sent[1]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("sends text typed into the composer during the wait, then reloads once it is answered", async () => {
    const box = field("textarea", "prompt-input");
    initComposerState();
    restoreComposerState("c1");
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    await userEvent.type(box, "typed while waiting");
    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(sent).toHaveLength(2);
    });
    expect(JSON.parse(sent[1]?.body ?? "{}")).toMatchObject({
      type: "set_draft",
      chat_id: "c1",
      payload: { text: "typed while waiting" },
    });
    await nextTask();
    await nextTask();
    expect(reloads).toBe(0);

    sent[1]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("saves a settings box typed into during the wait, then reloads once it is saved", async () => {
    __testResetTracking();
    const box = field("input", "knowledge-include-patterns");
    initKnowledgeTuningControls();
    adoptSettings(settingsPayload());
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    await userEvent.type(box, "docs/**");
    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual([
        "POST /api/rows",
        "PATCH /api/settings",
      ]);
    });
    expect(JSON.parse(sent[1]?.body ?? "{}")).toMatchObject({
      knowledge_include_patterns: ["docs/**"],
    });
    await nextTask();
    await nextTask();
    expect(reloads).toBe(0);

    sent[1]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("drops the reload when a second editor of the same file name is edited after the discard", async () => {
    // editor-openers.ts names every buffer's hold by its base name.
    holdUnsaved("unsaved edits to config.ts", () => true);
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(dialog()).toBeNull();
    });
    holdUnsaved("unsaved edits to config.ts", () => true);
    sent[0]?.answer();
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(dialog()?.textContent).toContain("unsaved edits to config.ts");
    });
    expect(reloads).toBe(0);
  });

  it("drops the reload when input the person did not accept losing appears, and asks at the next Reload", async () => {
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    holdUnsaved("unsaved edits to b.txt", () => true);
    sent[0]?.answer();
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(dialog()?.textContent).toContain("unsaved edits to b.txt");
    });
    expect(reloads).toBe(0);
  });
});
