// A page of another build reloads, by itself while hidden or from the banner's Reload, only once
// every write it holds has reached the server and been answered: a reload cuts a request off
// mid-flight and drops a queued one. While it waits the page takes no input, and a write that fails
// keeps the page.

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
import { startInlineRename } from "./inline-rename.js";
import { holdFields, holdUnsaved, _resetForTest as resetUnsaved } from "./unsaved.js";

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
  readonly refuse: () => void;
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

/** The page's own cover while a reload is pending. */
function cover(): HTMLElement | null {
  return (
    [...document.querySelectorAll<HTMLElement>("dialog[open]")].find((d) =>
      d.textContent.includes("Saving and reloading marotte"),
    ) ?? null
  );
}

function made<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  id: string,
  parent: HTMLElement = document.body,
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  node.id = id;
  parent.appendChild(node);
  return node;
}

/** The app root, which index.html puts every screen inside. */
function appRoot(): HTMLElement {
  return document.getElementById("app") ?? made("div", "app");
}

function field<K extends "input" | "textarea" | "button" | "span">(
  tag: K,
  id: string,
): HTMLElementTagNameMap[K] {
  const node = made(tag, id, appRoot());
  fields.push(node);
  return node;
}

/** What `text` typed now changes: the person types into whatever has focus. */
async function typeInto(box: HTMLInputElement | HTMLTextAreaElement, text: string): Promise<void> {
  box.focus();
  await userEvent.keyboard(text);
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
          refuse: () => {
            resolve(
              new Response(JSON.stringify({ error: "refused" }), {
                status: 400,
                headers: { "content-type": "application/json" },
              }),
            );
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

afterEach(async () => {
  // A request a failed case left unanswered would hold every later case's reload, and answering
  // one can send a write queued behind it, so the answers run until nothing new is sent.
  for (let answered = 0; answered < sent.length;) {
    for (const r of sent.slice(answered)) {
      r.answer();
    }
    answered = sent.length;
    await nextTask();
    await nextTask();
  }
  for (const node of fields) {
    node.remove();
  }
  fields = [];
  dialog()?.close();
  saveRow.cancel();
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
    await userEvent.fill(box, "half a thought");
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
    await userEvent.fill(box, "half a thought");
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

describe("a write queued behind another of its scope", () => {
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
});

describe("a page whose reload is pending", () => {
  it("is covered and inert, with focus on the cover and the wait announced", async () => {
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    const shown = cover();
    expect(shown).not.toBeNull();
    expect(appRoot().inert).toBe(true);
    expect(shown?.contains(document.activeElement)).toBe(true);
    await vi.waitFor(() => {
      const regions = [
        ...document.querySelectorAll("[aria-live], [role='alert'], [role='status']"),
      ];
      expect(regions.some((r) => r.textContent.includes("Saving and reloading marotte"))).toBe(
        true,
      );
    });
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("takes no typing into the composer, and reloads once the write in flight is answered", async () => {
    const box = field("textarea", "prompt-input");
    initComposerState();
    restoreComposerState("c1");
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    await typeInto(box, "typed while waiting");
    expect(box.value).toBe("");

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["POST /api/rows"]);
  });

  it("takes no typing into a settings box, and reloads once the write in flight is answered", async () => {
    __testResetTracking();
    const box = field("input", "knowledge-include-patterns");
    initKnowledgeTuningControls();
    adoptSettings(settingsPayload());
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    await typeInto(box, "docs/**");
    expect(box.value).toBe("");

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["POST /api/rows"]);
  });

  it("takes no more typing into the input the person agreed to discard, and still reloads", async () => {
    const box = field("textarea", "commit-message");
    holdFields("a commit message", [box]);
    await userEvent.type(box, "first");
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
    await typeInto(box, " and more");
    expect(box.value).toBe("first");

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("starts no rename and sends none, and still reloads", async () => {
    const name = field("span", "row-name");
    name.textContent = "notes.md";
    const rename = field("button", "row-rename");
    rename.textContent = "Rename";
    const commit = vi.fn();
    rename.addEventListener("click", () => {
      startInlineRename({
        target: name,
        original: "notes.md",
        className: "name-edit",
        commit,
        restore: vi.fn(),
      });
    });
    void saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    // A pointer press lands where the button is drawn, which the cover is over.
    await userEvent.click(rename, { force: true });
    await userEvent.keyboard("draft");
    expect(document.querySelector(".name-edit")).toBeNull();

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(commit).not.toHaveBeenCalled();
  });

  it("is released with the error shown when a write fails, and does not reload", async () => {
    const saving = saveRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();

    sent[0]?.refuse();
    await expect(saving.outcome).resolves.toMatchObject({ status: "error" });
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);
    expect(appRoot().inert).toBe(false);
    // The cover closes through the modal's fade-out.
    await vi.waitFor(() => {
      expect(cover()).toBeNull();
    });
    expect(document.body.textContent).toContain(
      "A change could not be saved, so marotte did not reload.",
    );

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});
