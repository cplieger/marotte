// The build check's automatic reload goes through the boot's reload-loop guard: a document that
// booted reduced (reload-guard.ts) is already in a loop, so it shows the line and never reloads
// itself. Its own file, because the guard decides once per document on its first ask.

import { it, expect, vi, beforeAll, afterEach } from "vitest";
import { bootMode } from "./reload-guard.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import {
  connectTo,
  ensurePageLine,
  nextTask,
  pageLineText,
} from "./__test-helpers__/build-skew.js";

beforeAll(() => {
  // reload-guard.ts's record of two boots a moment ago: this document is the third.
  sessionStorage.setItem("marotte.reload-guard", JSON.stringify({ n: 2, last: Date.now() }));
});

afterEach(() => {
  _resetForTest();
  resetPageReload();
  sessionStorage.clear();
  document.getElementById("page-line")?.remove();
  vi.restoreAllMocks();
});

it("a reduced boot of another build shows the line and never reloads itself", async () => {
  expect(bootMode()).toBe("reduced");
  let reloads = 0;
  _setReloadForTest(() => {
    reloads++;
  });
  ensurePageLine();
  let visibility: DocumentVisibilityState = "hidden";
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);

  connectTo("ffffffffffffffff");
  visibility = "visible";
  document.dispatchEvent(new Event("visibilitychange"));
  visibility = "hidden";
  document.dispatchEvent(new Event("visibilitychange"));
  await nextTask();

  expect(reloads).toBe(0);
  expect(pageLineText()).toBe("marotte was updated. Reload to keep working.");
});
