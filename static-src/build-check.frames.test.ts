// A page that noted another server process applies no further frame, that process's `connected`
// and pending set included: the page is reloading, and what the person typed stays until it does.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { dispatch } from "./bus.js";
import { _resetForTest, checkingBuild } from "./build-check.js";
import {
  _resetForTest as resetDock,
  hasPendingDecision,
  mountDecisionDock,
  pushDecision,
} from "./decision-dock.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import { noteServerEpoch } from "./server-epoch.js";
import { setActive, setSessions } from "./store.js";
import { _resetForTest as resetUnsaved, unsavedOwners } from "./unsaved.js";
import { ensureBannerStack } from "./__test-helpers__/build-skew.js";
import { makeSession } from "./__test-helpers__/model.js";

// scroll.ts, in the handlers' graph, binds the transcript's scroller when it loads.
document.body.innerHTML =
  '<div id="messages-wrap"><div id="messages"></div></div><div id="scroll-bottom"><span></span></div>';
await import("./handlers/system.js");

const EPOCH_A = "0123456789abcdef";
const EPOCH_B = "fedcba9876543210";
const ANSWER_HOLD = "an answer to a question";

const route = checkingBuild(dispatch);

/** The connect hook's first two frames, from a server on this page's build. */
function connectHook(): void {
  route({
    type: "connected",
    chat_id: "",
    payload: {
      busy_rev: { epoch: "test", n: 1 },
      busy_stated: false,
      live_runs_stated: false,
      live_runs_version: "0",
      build: __BUILD_STAMP__,
    },
  });
  route({ type: "pending_snapshot", chat_id: "", payload: { items: [] } });
}

/** An open question in the dock with `text` typed as its answer. */
function typedAnswer(text: string): HTMLTextAreaElement {
  pushDecision({
    kind: "user_input",
    chatID: "c1",
    runID: "",
    requestID: 3,
    payload: { request_id: 3, question: "Which region?" },
    submit: vi.fn(),
  });
  const box = dock.querySelector<HTMLTextAreaElement>(".dock-ask-text");
  if (box === null) {
    throw new Error("no answer box");
  }
  box.value = text;
  box.dispatchEvent(new Event("input", { bubbles: true }));
  return box;
}

let dock: HTMLElement;

beforeEach(() => {
  ensureBannerStack();
  resetDock();
  setSessions([makeSession({ id: "c1" })]);
  setActive("c1");
  dock = document.createElement("div");
  dock.id = "decision-dock";
  dock.className = "hidden";
  document.body.appendChild(dock);
  mountDecisionDock(dock);
  _setReloadForTest(() => undefined);
  // No server is behind this page: the `connected` handler's reads are refused.
  vi.stubGlobal("fetch", () => Promise.resolve(new Response("{}", { status: 404 })));
  noteServerEpoch(EPOCH_A);
});

afterEach(() => {
  _resetForTest();
  resetPageReload();
  resetUnsaved();
  resetDock();
  dock.remove();
  vi.unstubAllGlobals();
});

describe("the connect hook of the page's own process", () => {
  it("replaces the dock's questions with its pending set", () => {
    typedAnswer("eu-west-3");

    connectHook();

    expect(hasPendingDecision("c1")).toBe(false);
  });
});

describe("the connect hook of another process", () => {
  it("keeps the open question, its typed answer and the answer's hold", () => {
    const box = typedAnswer("eu-west-3");
    expect(unsavedOwners()).toEqual([ANSWER_HOLD]);

    noteServerEpoch(EPOCH_B);
    connectHook();

    expect(hasPendingDecision("c1")).toBe(true);
    expect(dock.querySelector(".dock-ask-text")).toBe(box);
    expect(box.value).toBe("eu-west-3");
    expect(unsavedOwners()).toEqual([ANSWER_HOLD]);
  });
});
