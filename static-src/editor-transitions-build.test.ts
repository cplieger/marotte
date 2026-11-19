// An edited buffer holds the reload a page of an old build owes (build-check.ts): no automatic
// reload while it differs from what was saved, a save still sends, and Reload asks first.
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type * as ApiClientModule from "./api-client.js";
import type * as EditorActions from "./actions/editor.js";
import type * as ConfirmModule from "./confirm.js";
import type * as Git from "./git.js";
import type * as RouterModule from "./router.js";
import type * as TabsModule from "./tabs.js";

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClientModule>()),
  ...(await import("./__test-helpers__/editor-transitions-harness.js")).mocks.apiClient(),
}));
vi.mock("./actions/editor.js", async (importOriginal) => {
  const real = await importOriginal<typeof EditorActions>();
  const { mocks } = await import("./__test-helpers__/editor-transitions-harness.js");
  return { ...real, ...mocks.editorActions(real) };
});
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ConfirmModule>()),
  ...(await import("./__test-helpers__/editor-transitions-harness.js")).mocks.confirm(),
}));
vi.mock("./git.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Git>()),
  ...(await import("./__test-helpers__/editor-transitions-harness.js")).mocks.git(),
}));
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof TabsModule>()),
  ...(await import("./__test-helpers__/editor-transitions-harness.js")).mocks.tabs(),
}));
vi.mock("./router.js", async (importOriginal) => ({
  ...(await importOriginal<typeof RouterModule>()),
  ...(await import("./__test-helpers__/editor-transitions-harness.js")).mocks.router(),
}));

import {
  A,
  byId,
  confirms,
  idOf,
  saves,
  stage,
} from "./__test-helpers__/editor-transitions-harness.js";
import {
  installTransitionHarness,
  opened,
  recordOf,
  typeInto,
} from "./__test-helpers__/editor-transitions-driver.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import { connectTo } from "./__test-helpers__/build-skew.js";
import { closeEditorFile } from "./editor-openers.js";

installTransitionHarness();

const OTHER_BUILD = "ffffffffffffffff";
const SAVE_FIRST = "marotte was updated. Save your changes, then reload.";

let reloads = 0;
let visibility: DocumentVisibilityState = "visible";
let stack: HTMLElement;

function setVisibility(v: DocumentVisibilityState): void {
  visibility = v;
  document.dispatchEvent(new Event("visibilitychange"));
}

/** The stack banner-stack.ts binds once per document, so it is made once and kept. */
function bannerStack(): HTMLElement {
  const held = document.getElementById("banner-stack");
  if (held !== null) {
    return held;
  }
  const made = document.createElement("div");
  made.id = "banner-stack";
  document.body.appendChild(made);
  return made;
}

const bannerText = (): string => stack.querySelector(".banner-msg")?.textContent ?? "";

function clickReload(): void {
  const reload = [...stack.querySelectorAll<HTMLElement>("button, a")].find(
    (n) => n.textContent === "Reload",
  );
  if (reload === undefined) {
    throw new Error(`the banner offers no Reload: ${stack.innerHTML}`);
  }
  reload.click();
}

async function edited(): Promise<void> {
  stage(A, "x\n");
  await opened(A);
  byId("editor-edit-btn").click();
  typeInto("x\ny");
}

beforeEach(() => {
  reloads = 0;
  visibility = "visible";
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  stack = bannerStack();
  _setReloadForTest(() => {
    reloads++;
  });
});

afterEach(() => {
  _resetForTest();
  resetPageReload();
  confirms.length = 0;
});

describe("an edited buffer on a page of another build", () => {
  it("holds the hidden reload, shows the save line when visible, and still sends a save", async () => {
    await edited();
    setVisibility("hidden");
    connectTo(OTHER_BUILD);
    await vi.advanceTimersByTimeAsync(0);
    expect(reloads).toBe(0);

    setVisibility("visible");
    expect(bannerText()).toBe(SAVE_FIRST);
    byId<HTMLButtonElement>("editor-save-btn").click();
    expect(saves).toHaveLength(1);
    expect(saves[0]?.args.content).toBe("x\ny");
  });

  it("asks before Reload drops the buffer, and Cancel keeps the buffer and the page", async () => {
    await edited();
    connectTo(OTHER_BUILD);

    clickReload();
    expect(confirms).toHaveLength(1);
    confirms[0]?.(false);
    await vi.waitFor(() => {
      expect(bannerText()).toBe(SAVE_FIRST);
    });
    expect(reloads).toBe(0);
    expect(byId<HTMLTextAreaElement>("editor-content").value).toBe("x\ny");
    expect(recordOf(A).dirty.value).toBe(true);
  });

  it("reloads at once when a save lands while the page is hidden", async () => {
    await edited();
    byId<HTMLButtonElement>("editor-save-btn").click();
    setVisibility("hidden");
    connectTo(OTHER_BUILD);
    expect(reloads).toBe(0);

    saves[0]?.handlers.onSuccess({
      kind: "saved",
      result: { file_id: idOf("x\ny"), size: 3, ok: true },
    });
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads at once when the edits are discarded while the page is hidden", async () => {
    await edited();
    byId("editor-cancel-btn").click();
    expect(confirms).toHaveLength(1);
    setVisibility("hidden");
    connectTo(OTHER_BUILD);
    expect(reloads).toBe(0);

    confirms[0]?.(true);
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads at once when the edited file's tab closes while the page is hidden", async () => {
    await edited();
    setVisibility("hidden");
    connectTo(OTHER_BUILD);
    expect(reloads).toBe(0);

    closeEditorFile(A);
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});
