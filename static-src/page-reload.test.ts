// A reload drops only the input the person consented to losing: their reload names what it drops
// and asks first, and a reload with no person behind it waits while input is held.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { ActionError, apiAction, defineAction } from "./actions/index.js";
import { addAttachment } from "./attachments.js";
import {
  initComposerState,
  restoreComposerState,
  retargetComposer,
  _resetComposerStateForTest,
} from "./composer-state.js";
import { _resetForTest, _setReloadForTest, reloadPage } from "./page-reload.js";
import { holdUnsaved, unsavedOwners, _resetForTest as resetUnsaved } from "./unsaved.js";

const saveRow = apiAction<undefined, unknown>({
  name: "page-reload-test.save_row",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/rows", body: {} }),
});

/** A read that fails as soon as it runs, as a stat poll does while the server restarts. */
const statFails = defineAction<undefined, undefined>({
  name: "page-reload-test.stat",
  effect: "read",
  error: false,
  run: () => Promise.reject(new ActionError("Couldn't read the file", { code: "network" })),
});

const listRows = apiAction<undefined, unknown>({
  name: "page-reload-test.list_rows",
  effect: "read",
  error: false,
  request: () => ({ method: "GET", path: "/api/rows" }),
});

/** An upload the test finishes, attaching its file as a drop's success does. */
let finishUpload: (() => void) | null = null;
const uploadHeld = defineAction<undefined, string[]>({
  name: "page-reload-test.upload",
  effect: "write",
  success: false,
  run: () =>
    new Promise<string[]>((resolve) => {
      finishUpload = () => {
        resolve(["uploads/a.png"]);
      };
    }),
});

let answers: (() => void)[] = [];
/** The command type of each write sent, and the reload count when it was sent. */
let sent: { type: string; reloads: number }[] = [];
let reloads = 0;

function nextTask(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 0));
}

function dialog(): HTMLDialogElement | null {
  return document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");
}

async function answerDialog(button: ".uip-ask-ok" | ".uip-ask-cancel"): Promise<void> {
  await vi.waitFor(() => {
    expect(dialog()).not.toBeNull();
  });
  dialog()?.querySelector<HTMLButtonElement>(button)?.click();
  await vi.waitFor(() => {
    expect(dialog()).toBeNull();
  });
}

beforeEach(() => {
  answers = [];
  sent = [];
  reloads = 0;
  if (document.getElementById("app") === null) {
    document.body.appendChild(Object.assign(document.createElement("div"), { id: "app" }));
  }
  vi.stubGlobal("fetch", (_input: RequestInfo | URL, init?: RequestInit) =>
    // A read is refused at once; a write waits for its test to answer it.
    (init?.method ?? "GET") === "GET"
      ? Promise.resolve(new Response("{}", { status: 503 }))
      : new Promise<Response>((resolve) => {
          const body: unknown = typeof init?.body === "string" ? JSON.parse(init.body) : {};
          const type = (body as { type?: unknown }).type;
          sent.push({ type: typeof type === "string" ? type : "", reloads });
          answers.push(() => {
            resolve(new Response("{}", { headers: { "content-type": "application/json" } }));
          });
        }),
  );
  _setReloadForTest(() => {
    reloads++;
  });
});

afterEach(() => {
  dialog()?.close();
  _resetForTest();
  resetUnsaved();
  vi.unstubAllGlobals();
});

describe("a reload with no person behind it", () => {
  it("never drops held input, and reloads once the input is no longer held", async () => {
    let dirty = true;
    holdUnsaved("unsaved edits to a.txt", () => dirty);

    await expect(reloadPage("page", () => true)).resolves.toBe(false);
    await nextTask();
    await nextTask();
    expect(reloads).toBe(0);
    expect(dialog()).toBeNull();

    dirty = false;
    await expect(reloadPage("page", () => true)).resolves.toBe(true);
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("releases the page with no reload when it is no longer wanted once the writes are answered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    let wanted = true;
    kept.push(saveRow.dispatch(undefined));

    await reloadPage("page", () => wanted);
    await nextTask();
    expect(document.getElementById("app")?.inert).toBe(true);
    wanted = false;
    answers[0]?.();
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);
    expect(document.getElementById("app")?.inert).toBe(false);
    await Promise.all(kept);
  });
});

describe("a reload the person asked for", () => {
  it("asks before it drops held input, naming it, and reloads only once confirmed", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);

    const asked = reloadPage("person", () => true);
    await vi.waitFor(() => {
      expect(dialog()?.querySelector(".uip-ask-title")?.textContent).toBe(
        "Discard unsaved changes?",
      );
    });
    expect(dialog()?.textContent).toContain("unsaved edits to a.txt");
    await nextTask();
    expect(reloads).toBe(0);

    await answerDialog(".uip-ask-ok");
    await expect(asked).resolves.toBe(true);
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("keeps the page when the person declines", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);

    const asked = reloadPage("person", () => true);
    await answerDialog(".uip-ask-cancel");
    await expect(asked).resolves.toBe(false);
    await nextTask();
    await nextTask();
    expect(reloads).toBe(0);
  });

  it("reloads once the write is answered with the input they consented to still held", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    holdUnsaved("unsaved edits to a.txt", () => true);
    kept.push(saveRow.dispatch(undefined));

    const asked = reloadPage("person", () => true);
    await answerDialog(".uip-ask-ok");
    await asked;
    await nextTask();
    expect(reloads).toBe(0);

    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
  });

  it("is not decided again while a reload is pending, and the pending one still reloads", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(saveRow.dispatch(undefined));

    await expect(reloadPage("person", () => true)).resolves.toBe(true);
    await expect(reloadPage("person", () => true)).resolves.toBe(false);
    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await nextTask();
    expect(reloads).toBe(1);
    await Promise.all(kept);
  });
});

describe("a read that fails while a reload is pending", () => {
  it("keeps the page covered, and it reloads once the write is answered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(saveRow.dispatch(undefined));
    await expect(reloadPage("page", () => true)).resolves.toBe(true);

    await expect(statFails.dispatch(undefined).outcome).resolves.toMatchObject({ status: "error" });
    await expect(listRows.dispatch(undefined).outcome).resolves.toMatchObject({ status: "error" });
    await nextTask();
    expect(document.getElementById("app")?.inert).toBe(true);

    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
  });
});

describe("a save queued after the reload's flush", () => {
  beforeEach(() => {
    for (const id of ["prompt-input", "attachment-row"]) {
      document.getElementById(id)?.remove();
    }
    document.body.append(
      Object.assign(document.createElement("textarea"), { id: "prompt-input" }),
      Object.assign(document.createElement("ul"), { id: "attachment-row" }),
    );
    finishUpload = null;
    // The attachment list is a command sent over the transport.
    resetActionFramework();
    initComposerState();
    restoreComposerState("c1");
  });

  afterEach(() => {
    _resetComposerStateForTest();
  });

  it("sends the attachment list an upload settling queued, and reloads once it is answered", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(
      uploadHeld.dispatch(undefined, {
        onSuccess: (paths) => {
          for (const p of paths) {
            addAttachment(p);
          }
        },
      }),
    );
    await expect(reloadPage("page", () => true)).resolves.toBe(true);
    await nextTask();
    finishUpload?.();

    await vi.waitFor(() => {
      expect(sent.map((s) => s.type)).toContain("set_attachments");
    });
    expect(sent.find((s) => s.type === "set_attachments")?.reloads).toBe(0);
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);
    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
  });
});

describe("text typed with no chat open", () => {
  let box: HTMLTextAreaElement;

  function type(text: string): void {
    box.value = text;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  }

  beforeEach(() => {
    for (const id of ["prompt-input", "attachment-row"]) {
      document.getElementById(id)?.remove();
    }
    box = Object.assign(document.createElement("textarea"), { id: "prompt-input" });
    document.body.append(
      box,
      Object.assign(document.createElement("ul"), { id: "attachment-row" }),
    );
    resetActionFramework();
    initComposerState();
  });

  afterEach(() => {
    _resetComposerStateForTest();
  });

  it("holds a reload with no person behind it, naming the message", async () => {
    type("a message for the next chat");

    await expect(reloadPage("page", () => true)).resolves.toBe(false);
    await nextTask();
    expect(reloads).toBe(0);
    expect(unsavedOwners()).toEqual(["a message you typed"]);
  });

  it("holds it for a file staged with no chat open", async () => {
    addAttachment("uploads/a.png");

    await expect(reloadPage("page", () => true)).resolves.toBe(false);
    expect(reloads).toBe(0);
    expect(unsavedOwners()).toEqual(["a message you typed"]);
  });

  it("lets go once a chat adopts the text, or once the box is emptied", () => {
    type("a message for the next chat");
    retargetComposer("c1");
    expect(unsavedOwners()).toEqual([]);

    retargetComposer("");
    type("another");
    expect(unsavedOwners()).toEqual(["a message you typed"]);
    type("");
    expect(unsavedOwners()).toEqual([]);
  });
});
