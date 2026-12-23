// A page of another build reloads, by itself while hidden or from the banner's Reload, only once
// every write it holds has reached the server and been answered: a reload cuts a request off
// mid-flight and drops a queued one. While it waits the page takes no input and nothing dismisses
// its cover, and a write that fails keeps the page; a draft the server refused holds it.

import { describe, it, expect, vi, beforeAll, beforeEach, afterEach } from "vitest";
import { userEvent } from "vitest/browser";
import { initActions } from "./actions/boot.js";
import { setAttachments } from "./actions/chat.js";
import { ActionError, apiAction, defineAction, pendingCount } from "./actions/index.js";
import { defineSwitchCommand } from "./actions/tabs.js";
import { apiPost } from "./api-client.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import {
  _resetComposerStateForTest,
  adoptRemoteComposerState,
  initComposerState,
  restoreComposerState,
  saveComposerState,
} from "./composer-state.js";
import { initKnowledgeTuningControls } from "./knowledge-tuning.js";
import { flushWrites } from "./pending-writes.js";
import { __testResetTracking, adoptSettings } from "./persist.js";
import { connectTo, nextTask } from "./__test-helpers__/build-skew.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { startInlineRename } from "./inline-rename.js";
import { _resetForTest as resetToasts } from "./toast.js";
import { holdFields, holdUnsaved, _resetForTest as resetUnsaved } from "./unsaved.js";

const OTHER_BUILD = "ffffffffffffffff";
const FAILED = "A change could not be saved, so marotte did not reload.";

const saveRow = apiAction<undefined, unknown>({
  name: "build-check-writes-test.save_row",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/rows", body: {} }),
});

/** A write sent over the action's own fetch, as files.delete and forge.clone_repo send theirs. */
const deleteRow = defineAction<undefined, undefined>({
  name: "build-check-writes-test.delete_row",
  effect: "write",
  run: async (_args, signal) => {
    const r = await fetch("/api/rows/1", { method: "DELETE", signal });
    if (!r.ok) {
      throw new ActionError("Couldn't delete the row", { status: r.status });
    }
    return undefined;
  },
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

/** The composer of chat c1 holding `text`, its draft save still debounced. */
async function composerHolding(text: string): Promise<HTMLTextAreaElement> {
  const box = field("textarea", "prompt-input");
  initComposerState();
  restoreComposerState("c1");
  await userEvent.fill(box, text);
  return box;
}

/** The composer of chat c1 holding `text`, whose draft save the server refused. */
async function draftRefused(text: string): Promise<void> {
  await composerHolding(text);
  flushWrites();
  await vi.waitFor(() => {
    expect(sent).toHaveLength(1);
  });
  sent[0]?.refuse();
  await vi.waitFor(() => {
    expect(pendingCount()).toBe(0);
  });
  await nextTask();
}

function draftsSent(): unknown[] {
  return sent
    .map((r) => JSON.parse(r.body || "{}") as { type?: string; payload?: unknown })
    .filter((b) => b.type === "set_draft")
    .map((b) => b.payload);
}

async function tasks(n: number): Promise<void> {
  for (let i = 0; i < n; i++) {
    await nextTask();
  }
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
            const body =
              new URL(url, location.origin).pathname === "/api/settings"
                ? JSON.stringify(settingsPayload())
                : "{}";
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
  deleteRow.cancel();
  resetToasts();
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
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(saveRow.dispatch(undefined));
    connectTo(OTHER_BUILD);
    hide();
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual([`POST ${location.origin}/api/rows`]);
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
  });

  it("holds the reload until a write sent outside an action is answered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(apiPost("/api/login", {}));
    connectTo(OTHER_BUILD);
    hide();
    await nextTask();
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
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
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual([
      `PATCH ${location.origin}/api/settings`,
    ]);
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
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual([
      `PATCH ${location.origin}/api/settings`,
    ]);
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
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    holdUnsaved("unsaved edits to a.txt", () => true);
    kept.push(saveRow.dispatch(undefined));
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
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual([`POST ${location.origin}/api/rows`]);
    expect(reloads).toBe(0);

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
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
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(saveRow.dispatch(undefined));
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
    await Promise.all(kept);
  });

  it("takes no typing into the composer, and reloads once the write in flight is answered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const box = field("textarea", "prompt-input");
    initComposerState();
    restoreComposerState("c1");
    kept.push(saveRow.dispatch(undefined));
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    await typeInto(box, "typed while waiting");
    expect(box.value).toBe("");

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual([`POST ${location.origin}/api/rows`]);
    await Promise.all(kept);
  });

  it("takes no typing into a settings box, and reloads once the write in flight is answered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    __testResetTracking();
    const box = field("input", "knowledge-include-patterns");
    initKnowledgeTuningControls();
    adoptSettings(settingsPayload());
    kept.push(saveRow.dispatch(undefined));
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    await typeInto(box, "docs/**");
    expect(box.value).toBe("");

    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual([`POST ${location.origin}/api/rows`]);
    await Promise.all(kept);
  });

  it("takes no more typing into the input the person agreed to discard, and still reloads", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const box = field("textarea", "commit-message");
    holdFields("a commit message", [box]);
    await userEvent.type(box, "first");
    kept.push(saveRow.dispatch(undefined));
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
    await Promise.all(kept);
  });

  it("starts no rename and sends none, and still reloads", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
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
    kept.push(saveRow.dispatch(undefined));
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
    await Promise.all(kept);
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
    expect(document.body.textContent).toContain(FAILED);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("is released with the error shown when an action over its own fetch fails, and does not reload", async () => {
    const deleting = deleteRow.dispatch(undefined);
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    expect(sent.map((r) => `${r.method} ${r.url}`)).toEqual(["DELETE /api/rows/1"]);

    sent[0]?.refuse();
    await expect(deleting.outcome).resolves.toMatchObject({ status: "error" });
    await tasks(4);
    expect(reloads).toBe(0);
    expect(appRoot().inert).toBe(false);
    expect(document.body.textContent).toContain(FAILED);
  });

  it("stays covered and inert as it reloads", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(saveRow.dispatch(undefined));
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await nextTask();
    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(appRoot().inert).toBe(true);
    expect(cover()).not.toBeNull();
    await Promise.all(kept);
  });
});

describe("a composer draft the server refused", () => {
  it("is seen when it is refused while the discard dialog is open: no reload, and the error names it", async () => {
    const message = field("textarea", "commit-message");
    holdFields("a commit message", [message]);
    await userEvent.type(message, "first");
    const box = await composerHolding("half a thought");
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    await vi.waitFor(() => {
      expect(draftsSent()).toEqual([{ text: "half a thought" }]);
    });
    sent[0]?.refuse();
    await vi.waitFor(() => {
      expect(pendingCount()).toBe(0);
    });
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(dialog()).toBeNull();
    });
    await tasks(4);
    expect(reloads).toBe(0);
    expect(appRoot().inert).toBe(false);
    expect(document.body.textContent).toContain(
      "Your message draft could not be saved, so marotte did not reload.",
    );
    expect(box.value).toBe("half a thought");
  });

  it("holds the page's own reload, and nothing is sent", async () => {
    await draftRefused("half a thought");
    connectTo(OTHER_BUILD);

    hide();
    await tasks(4);
    expect(reloads).toBe(0);
    expect(sent).toHaveLength(1);
  });

  it("holds nothing once another device saved that chat's draft, and the page reloads", async () => {
    await draftRefused("half a thought");
    saveComposerState();
    restoreComposerState("c2");
    adoptRemoteComposerState("c1", "written elsewhere", []);
    connectTo(OTHER_BUILD);

    hide();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(draftsSent()).toEqual([{ text: "half a thought" }]);
  });

  it("is named by the discard dialog, and Discard and reload never sends it again", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const box = await composerHolding("half a thought");
    flushWrites();
    await vi.waitFor(() => {
      expect(sent).toHaveLength(1);
    });
    kept.push(setAttachments.dispatch({ chatID: "c1", paths: ["a.txt"] }));
    sent[0]?.refuse();
    await vi.waitFor(() => {
      expect(sent).toHaveLength(2);
    });
    await tasks(2);
    box.focus();
    await userEvent.keyboard(", and more");
    connectTo(OTHER_BUILD);

    // The click's blur queues the newer draft behind the attachment save still in flight.
    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    expect(dialog()?.textContent).toContain("message draft");
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(cover()).not.toBeNull();
    });
    await tasks(2);
    sent[1]?.answer();
    await vi.waitFor(() => {
      expect(sent).toHaveLength(3);
    });
    await tasks(2);
    expect(reloads).toBe(0);
    sent[2]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await tasks(2);
    expect(draftsSent()).toEqual([
      { text: "half a thought" },
      { text: "half a thought, and more" },
    ]);
    await Promise.all(kept);
  });

  it("over the server's 16 KiB draft limit does not keep Discard and reload from reloading", async () => {
    // internal/marotte/domain_ids.go MaxDraftBytes: the server refuses every save of this text.
    await draftRefused("x".repeat(16 * 1024 + 1));
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    expect(draftsSent()).toHaveLength(1);
  });
});

describe("a silent background save the server refuses while a reload waits", () => {
  it("releases the page with an error naming the attached files, and does not reload", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    field("textarea", "prompt-input");
    initComposerState();
    restoreComposerState("c1");
    kept.push(setAttachments.dispatch({ chatID: "c1", paths: ["a.txt"] }));
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(cover()).not.toBeNull();
    });
    sent[0]?.refuse();
    await vi.waitFor(() => {
      expect(appRoot().inert).toBe(false);
    });
    await tasks(2);
    expect(reloads).toBe(0);
    expect(document.body.textContent).toContain(
      "Your list of attached files could not be saved, so marotte did not reload.",
    );
    await Promise.all(kept);
  });
});

describe("a read that fails while a reload waits", () => {
  it("leaves the reload pending: a tab switch whose view does not load", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const switchTab = defineSwitchCommand(
      {
        begin: () => ({ gen: 0, from: "", history: null, covered: "" }),
        settle: () => Promise.reject(new ActionError("gone", { status: 404 })),
        revert: () => false,
      },
      10_000,
    );
    kept.push(saveRow.dispatch(undefined));
    connectTo(OTHER_BUILD);

    await userEvent.click(reloadButton());
    await vi.waitFor(() => {
      expect(cover()).not.toBeNull();
    });
    await expect(switchTab.dispatch({ to: "t2", subject: "" }).outcome).resolves.toMatchObject({
      status: "error",
    });
    await tasks(2);
    expect(appRoot().inert).toBe(true);
    sent[0]?.answer();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
  });
});
