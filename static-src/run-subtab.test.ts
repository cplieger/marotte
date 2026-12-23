// Opening a run's tab.

import { describe, it, expect, beforeEach, vi } from "vitest";
import type * as RunStore from "./run-store.js";

interface Opened {
  id: string;
  name: string;
  /** `parent` rather than `parentId`, and it names a TAB: `TabSubject.Parent` is a tab id, so a
   *  door resolves the launching CHAT to its open tab first. */
  opts: { parent?: string; owns?: boolean; activate?: boolean } | undefined;
}

const m = {
  opened: [] as Opened[],
  tabs: new Set<string>(),
  launchedBy: new Map<string, string>(),
};

vi.mock("./tabs.js", async () => ({
  // Complete and inert first: the run composer's steer stack reaches the chat notice path too.
  ...(await import("./__test-helpers__/tabs-mock.js")).tabsMock(),
  // Present-but-inert: the run tab renders the run CARD now, whose markdown bubble reaches the
  // linkifier and through it the editor openers, so these names are imported somewhere in this
  // graph. No case here opens a file, closes a tab, or reads which tab is on screen.
  openEditorView: vi.fn(),
  setTabDirty: vi.fn(),
  openGitView: vi.fn(),
  closeTab: vi.fn(),
  getActiveTabId: vi.fn(() => ""),
  // `(kind, ref)` in, opaque id out — and "" for "no tab". The fake answers with the readable id
  // the assertions name.
  tabIdFor: vi.fn((kind: string, ref: string) =>
    m.tabs.has(kind === "run" ? `run:${ref}` : ref) ? (kind === "run" ? `run:${ref}` : ref) : "",
  ),
  openRunTab: vi.fn(
    (
      workflowID: string,
      name: string,
      opts?: { parent?: string; owns?: boolean; activate?: boolean },
    ) => {
      m.opened.push({ id: workflowID, name, opts });
      m.tabs.add(`run:${workflowID}`);
      return Promise.resolve();
    },
  ),
  // Inert here: the run tab's own persisted parent (the post-reload answer for a chat-parented
  // run's launching chat) and the door the detail pane's "Open the conversation" link dispatches
  // through.
  parentChatRef: vi.fn(() => ""),
  hasTab: vi.fn(() => false),
  openTab: vi.fn(() => Promise.resolve("opened")),
}));

vi.mock("./decision-dock.js", () => ({
  // The card's second input beside `inspect`: which step is blocked on a person, which no node
  // status can say. None is here.
  runPendingAsks: vi.fn(() => ({ count: 0, asked: [], label: "" })),
  mountRunDecisionDock: vi.fn(),
  rerenderDocks: vi.fn(),
  hasPendingDecision: vi.fn(() => false),
}));

vi.mock("./run-store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof RunStore>()),
  invalidateRun: vi.fn(),
  // The affordance fetch, which showRun triggers alongside the state one. Inert here: this suite
  // pins the sub-tab's open/close rules, and `runControls` answering undefined renders no control
  // row at all.
  runControls: vi.fn(() => undefined),
  runState: vi.fn(() => undefined),
  runChatID: vi.fn((id: string) => m.launchedBy.get(id) ?? ""),
  // The write-back half of the pairing: `openRunView` teaches the store the chat it already knows,
  // so a History-opened finished run has a launching chat for the rest of the session.
  noteRunChat: vi.fn((id: string, chatID: string) => {
    if (id !== "" && chatID !== "") {
      m.launchedBy.set(id, chatID);
    }
  }),
  // The node PLAN, which the exec view is the first reader of: a repeat's bound and stop condition
  // come from there rather than from the state tree.
  runPlan: vi.fn(() => undefined),
  runIsLive: vi.fn(() => false),
  pauseDetailPhrase: vi.fn(() => undefined),
  appendRunEntry: vi.fn(),
  openRunTurn: vi.fn(),
  openRunEntry: vi.fn(),
  // The open tails a whole-turn read REPLACES, reached by the step GET in this graph.
  mergeRunOpenEntries: vi.fn(),
  clearRunHole: vi.fn(),
  // The log's two READERS, which the run view asks for the selected step's rows. Empty answers,
  // which is what a run nobody has painted holds.
  runStepTurns: vi.fn(() => []),
  runStepHoles: vi.fn(() => []),
  runTurnSource: vi.fn(() => ({ turns: new Map(), turn_order: [] })),
}));

vi.mock("./run-dots.js", () => ({ refreshRunDots: vi.fn(), trackRun: vi.fn() }));

vi.mock("./actions/runs.js", () => {
  const stub = { dispatch: vi.fn(() => Promise.resolve()) };
  return {
    cancelRun: stub,
    pauseRun: stub,
    resumeRun: stub,
    retryRun: stub,
    extendRunRepeat: stub,
    finishRunRepeat: stub,
    endRunStep: stub,
    messageRunStep: stub,
    removeRunStepSteer: stub,
    clearRunStepSteers: stub,
    // Linked by the step transcript read; no case here reads a step.
    runStepURL: undefined,
  };
});

const { openRunView } = await import("./run-view.js");

beforeEach(() => {
  m.opened.length = 0;
  m.tabs.clear();
  m.launchedBy.clear();
});

describe("the door into a run view", () => {
  // `openTab` activates an existing id unless told not to, and this path deliberately does not tell
  // it not to.
  it("focuses a tab that is already open rather than doing nothing", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    m.tabs.add("c-1");
    m.tabs.add("run:wf_open");
    m.launchedBy.set("wf_open", "c-1");

    kept.push(openRunView("wf_open", "publish-pr"));
    // It reaches openRunTab again with no `activate: false`, which is what makes openTab activate
    // the existing tab instead of returning silently.
    expect(m.opened).toHaveLength(1);
    expect(m.opened[0]?.opts?.activate).toBeUndefined();
    await Promise.all(kept);
  });

  it("finds the launching chat in the store when the caller does not know it", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    // The deep-link case: `/run/{id}` carries no parent, so the store answers.
    m.tabs.add("c-7");
    m.launchedBy.set("wf_6", "c-7");
    kept.push(openRunView("wf_6", "wf_6"));
    expect(m.opened[0]?.opts).toEqual({ parent: "c-7", owns: false });
    await Promise.all(kept);
  });

  it("prefers an explicit parent over the store's record", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    // Third and last argument: the parent CHAT.
    m.tabs.add("c-explicit");
    m.launchedBy.set("wf_7", "c-stored");
    kept.push(openRunView("wf_7", "n", "c-explicit"));
    expect(m.opened[0]?.opts?.parent).toBe("c-explicit");
    await Promise.all(kept);
  });

  it("stays top-level for a parentless run", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(openRunView("wf_8", "nightly"));
    // A review OWNS nothing whatever it nests under, so the flag travels even when the parent does
    // not: that is the field the two run forms differ in.
    expect(m.opened).toEqual([{ id: "wf_8", name: "nightly", opts: { owns: false } }]);
    await Promise.all(kept);
  });

  it("stays top-level when the launching chat is not open here", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    m.launchedBy.set("wf_9", "c-elsewhere");
    kept.push(openRunView("wf_9", "publish-pr"));
    // No parent, because the chat has no tab to nest under — and the review's own `owns: false`
    // still travels, which is what keeps its × from stopping the run.
    expect(m.opened[0]?.opts).toEqual({ owns: false });
    await Promise.all(kept);
  });
});
