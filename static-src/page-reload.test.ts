// A reload drops only the input the person consented to losing: their reload names what it drops
// and asks first, a reload with no person behind it consents to nothing, and input that appears
// during the wait keeps the page.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { apiAction } from "./actions/index.js";
import { _resetForTest, _setReloadForTest, reloadAsAsked, reloadPage } from "./page-reload.js";
import { holdUnsaved, _resetForTest as resetUnsaved } from "./unsaved.js";

const saveRow = apiAction<undefined, unknown>({
  name: "page-reload-test.save_row",
  request: () => ({ method: "POST", path: "/api/rows", body: {} }),
});

let answers: (() => void)[] = [];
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
  reloads = 0;
  vi.stubGlobal(
    "fetch",
    () =>
      new Promise<Response>((resolve) => {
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

    reloadPage(() => true);
    await nextTask();
    await nextTask();
    expect(reloads).toBe(0);
    expect(dialog()).toBeNull();

    dirty = false;
    reloadPage(() => true);
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});

describe("a reload the person asked for", () => {
  it("asks before it drops held input, naming it, and reloads only once confirmed", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);

    const asked = reloadAsAsked(() => true);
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

    const asked = reloadAsAsked(() => true);
    await answerDialog(".uip-ask-cancel");
    await expect(asked).resolves.toBe(false);
    await nextTask();
    await nextTask();
    expect(reloads).toBe(0);
  });

  it("reloads once the write is answered with the input they consented to still held", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);
    void saveRow.dispatch(undefined);

    const asked = reloadAsAsked(() => true);
    await answerDialog(".uip-ask-ok");
    await asked;
    await nextTask();
    expect(reloads).toBe(0);

    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("drops the reload once input appears that was not held at the ask", async () => {
    void saveRow.dispatch(undefined);

    await reloadAsAsked(() => true);
    await nextTask();
    holdUnsaved("unsaved edits to b.txt", () => true);
    answers[0]?.();
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);
  });

  it("drops the reload when a hold appears while the dialog is open", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);

    const asked = reloadAsAsked(() => true);
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    holdUnsaved("unsaved edits to b.txt", () => true);
    await answerDialog(".uip-ask-ok");
    await expect(asked).resolves.toBe(false);
    await nextTask();
    await nextTask();
    expect(reloads).toBe(0);
  });

  it("drops the reload when a second hold with the consented hold's name appears", async () => {
    holdUnsaved("unsaved edits to config.ts", () => true);
    void saveRow.dispatch(undefined);

    const asked = reloadAsAsked(() => true);
    await answerDialog(".uip-ask-ok");
    await asked;
    holdUnsaved("unsaved edits to config.ts", () => true);
    answers[0]?.();
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);
  });
});
