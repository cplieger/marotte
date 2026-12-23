// Nothing the person does dismisses the cover of a pending reload: it leaves only with the page,
// or when a failed write releases it.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { userEvent } from "vitest/browser";
import { apiAction } from "./actions/index.js";
import { _resetForTest, _setReloadForTest, reloadPage } from "./page-reload.js";

const saveRow = apiAction<undefined, unknown>({
  name: "page-reload-cover-test.save_row",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/rows", body: {} }),
});

let answers: (() => void)[] = [];
let reloads = 0;

function cover(): HTMLDialogElement | null {
  return (
    [...document.querySelectorAll<HTMLDialogElement>("dialog[open]")].find((d) =>
      d.textContent.includes("Saving and reloading marotte"),
    ) ?? null
  );
}

function app(): HTMLElement {
  const root = document.getElementById("app");
  if (root === null) {
    throw new Error("no #app");
  }
  return root;
}

/** Escape six times. A close request the page has no activation left for closes a modal dialog
 *  however its cancel is handled (HTML close watchers). This file presses nothing else, so the
 *  page holds no activation but a Reload click's, which the first Escapes spend. */
async function closeRequests(): Promise<void> {
  for (let i = 0; i < 6; i++) {
    await userEvent.keyboard("{Escape}");
  }
}

beforeEach(() => {
  answers = [];
  reloads = 0;
  if (document.getElementById("app") === null) {
    document.body.appendChild(Object.assign(document.createElement("div"), { id: "app" }));
  }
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
  for (const answer of answers) {
    answer();
  }
  saveRow.cancel();
  _resetForTest();
  vi.unstubAllGlobals();
});

describe("the cover of a pending reload", () => {
  it("stays through Escape on a page that reloads by itself", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(saveRow.dispatch(undefined));
    await expect(reloadPage("page", () => true)).resolves.toBe(true);
    expect(cover()).not.toBeNull();

    await closeRequests();
    expect(cover()).not.toBeNull();
    expect(app().inert).toBe(true);

    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    await Promise.all(kept);
  });

  it("stays through Escape after the person's Reload click", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const button = Object.assign(document.createElement("button"), { textContent: "Reload" });
    document.body.appendChild(button);
    button.addEventListener("click", () => {
      kept.push(reloadPage("person", () => true));
    });
    kept.push(saveRow.dispatch(undefined));

    await userEvent.click(button);
    await vi.waitFor(() => {
      expect(cover()).not.toBeNull();
    });
    await closeRequests();
    expect(cover()).not.toBeNull();
    expect(app().inert).toBe(true);

    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    button.remove();
    await Promise.all(kept);
  });
});
