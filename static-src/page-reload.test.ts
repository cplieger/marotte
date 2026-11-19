// A reload the person asked for drops only the input held when they asked: boot's Reload and
// "Start in full mode" ask no dialog, so input that appears during the wait keeps the page.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { apiAction } from "./actions/index.js";
import { _resetForTest, _setReloadForTest, reloadAsAsked } from "./page-reload.js";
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
  _resetForTest();
  resetUnsaved();
  vi.unstubAllGlobals();
});

describe("reloadAsAsked", () => {
  it("reloads once the write is answered with the input held at the ask still held", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);
    void saveRow.dispatch(undefined);

    reloadAsAsked(() => true);
    await nextTask();
    expect(reloads).toBe(0);

    answers[0]?.();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("drops the reload once input appears that was not held at the ask", async () => {
    void saveRow.dispatch(undefined);

    reloadAsAsked(() => true);
    await nextTask();
    holdUnsaved("unsaved edits to b.txt", () => true);
    answers[0]?.();
    for (let i = 0; i < 4; i++) {
      await nextTask();
    }
    expect(reloads).toBe(0);
  });
});
