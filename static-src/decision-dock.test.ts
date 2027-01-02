// The dock's queue, not its cards: a second request must not overwrite the first, a background chat's ask must not
// vanish, a replayed ask must not stack, and one request id is answered once. Every lookup is scoped to the LIVE card
// (`:scope > .dock-card`) because an answered card stays on screen for a phase. The phase timer is the dock's only
// clock (the page links no stylesheet, so no transition event fires), so timers are faked.

import { vi, describe, it, expect, beforeEach, afterEach, beforeAll, afterAll } from "vitest";
import { userEvent } from "vitest/browser";
import { join } from "@cplieger/keyenc";
import type * as ComposerState from "./composer-state.js";

// The store is real: the chat-switch trigger is an effect over the real `activeSession` computed.
vi.mock("./editor-openers.js", () => ({
  // Present-but-undefined so Browser Mode's real ESM linking succeeds for a name another module imports.
  openFile: undefined,
  openFileDiff: undefined,
  openFileGitDiff: vi.fn(),
}));
// Mocked to be asserted: the attribution toast is the observable half of a card collapsing under the reader.
const { mockToastInfo, mockGiveBack } = vi.hoisted(() => ({
  mockToastInfo: vi.fn(),
  mockGiveBack: vi.fn(),
}));
// Mocked to be asserted: where words that never reached the agent go.
vi.mock("./composer-state.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ComposerState>()),
  giveBackComposerText: mockGiveBack,
}));
// The canonical factory: failure-notice.ts, in this graph, imports `errorWithAction`.
vi.mock("./toast.js", () =>
  import("./__test-helpers__/toast-mock.js").then((m) => ({
    ...m.toastMock(),
    info: mockToastInfo,
  })),
);

import {
  mountChatDecisionDock,
  mountDecisionDock,
  mountRunDecisionDock,
  rerenderDocks,
  pushDecision,
  reofferDecisions,
  dropDecisions,
  collapseSettledDecision,
  dropRunRequests,
  dropTurnDecisions,
  DOCK_PHASE_MS,
  hasPendingDecision,
  runPendingAsks,
  _resetForTest,
  type AnswerOutcome,
} from "./decision-dock.js";
import { BUS_USER_INPUT_ANSWERED, onBus } from "./bus.js";
import { loadCSS, mountAppCSS, ruleContaining } from "./__test-helpers__/css-rules.js";
import { clampObservationCount } from "./clamp-text.js";
// Read directly (`loadCSS` globs `*.css`; MANIFEST has no extension): its file order is a cascade fact for the
// reduced-motion disarm below.
import cssManifest from "./css/MANIFEST?raw";
import { appendEntry, setSessions, setActive } from "./store.js";
import { makeEntry, makeSession, makeToolCall, makeTurn } from "./__test-helpers__/model.js";
import type { PermissionNeededPayload, Session } from "./types.js";
import type { PermissionAnswer } from "./permission.js";
import { _resetRunAsksForTest, applyRunAsks } from "./run-asks.js";
import type { RunAsk, RunAsksPayload } from "./wire/types.gen.js";

function stepAsk(over: Partial<RunAsk> = {}): RunAsk {
  return {
    ask_id: "ask:7",
    node_id: "review",
    node_path: ["wf_1", "review"],
    step_session_id: "sess-1",
    agent_name: "reviewer",
    text: "Ship it?",
    text_source: "asked",
    ...over,
  };
}

let seq = 0;

/** The server's `run_asks` for one run, as the handler applies it. */
function snapshot(chatID: string, asks: RunAsk[], over: Partial<RunAsksPayload> = {}): void {
  seq++;
  applyRunAsks({
    workflow_id: "wf_1",
    chat_id: chatID,
    epoch: "e1",
    seq,
    reachable: true,
    asks,
    ...over,
  });
}

function session(id: string): Session {
  return {
    id,
    name: id,
    model: "",
    acp_session_id: "",
    current_mode_id: "",
    usage: {
      context_pct: 0,
      context_size: 0,
      credits: 0,
      last_turn_ms: 0,
    },
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
  };
}

function host(): HTMLElement {
  return document.getElementById("decision-dock") as HTMLElement;
}

function perm(over: Partial<PermissionNeededPayload> = {}): PermissionNeededPayload {
  return {
    request_id: 1,
    options: [
      { option_id: "allow_once", name: "Allow", kind: "allow_once" },
      { option_id: "reject_once", name: "Reject", kind: "reject_once" },
    ],
    title: "ls -la",
    kind: "execute",
    ...over,
  };
}

/** The server's side of a delivered answer, in its order: `decision_settled` lands, then the command answers. */
function deliveredHere(
  chatID: string,
  kind: "permission" | "elicitation" | "user_input",
  requestID: number,
) {
  return vi.fn((): Promise<AnswerOutcome> => {
    collapseSettledDecision(chatID, kind, requestID, "user");
    return Promise.resolve("answered");
  });
}

/** An answer still on its way: the test decides what the server makes of it. */
function inFlight() {
  let settle: (outcome: AnswerOutcome) => void = () => undefined;
  const submit = vi.fn(
    () =>
      new Promise<AnswerOutcome>((resolve) => {
        settle = resolve;
      }),
  );
  return { submit, answer: (outcome: AnswerOutcome) => settle(outcome) };
}

function pushPerm(
  chatID: string,
  requestID: number,
  submit: (answer: PermissionAnswer) => Promise<AnswerOutcome> = deliveredHere(
    chatID,
    "permission",
    requestID,
  ),
): typeof submit {
  pushDecision({
    kind: "permission",
    chatID,
    requestID,
    payload: perm({ request_id: requestID }),
    submit,
  });
  return submit;
}

/** The live cards: `:scope >` excludes an answered one, which sits inside `.dock-outgoing`. */
function liveCards(h: HTMLElement = host()): HTMLElement[] {
  return [...h.querySelectorAll<HTMLElement>(":scope > .dock-card")];
}

function liveCard(h: HTMLElement = host()): HTMLElement | null {
  return h.querySelector<HTMLElement>(":scope > .dock-card");
}

/** Scoped likewise: a stale depth row inside `.dock-outgoing` sits earlier in document order. */
function liveDepth(h: HTMLElement = host()): HTMLElement | null {
  return h.querySelector<HTMLElement>(":scope > .dock-depth");
}

function outgoings(h: HTMLElement = host()): HTMLElement[] {
  return [...h.querySelectorAll<HTMLElement>(".dock-outgoing")];
}

function clickButton(label: string, h: HTMLElement = host()): void {
  const scope: HTMLElement = liveCard(h) ?? h;
  const btn = [...scope.querySelectorAll<HTMLButtonElement>("button")].find(
    (b) => b.textContent === label,
  );
  btn?.click();
}

/** The response went out on the click, but `.hidden` and the answered card's removal land at the phase's end. */
function settleMotion(): void {
  vi.advanceTimersByTime(Math.max(...Object.values(DOCK_PHASE_MS)) + 1);
}

beforeEach(() => {
  // Only the two functions the dock uses; faking Date and performance would reach the reactive graph.
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  _resetForTest();
  _resetRunAsksForTest();
  mockToastInfo.mockClear();
  mockGiveBack.mockClear();
  document.body.innerHTML = `<div id="decision-dock" class="hidden"></div>`;
  setSessions([session("c1"), session("c2")]);
  setActive("c1");
  mountDecisionDock(host());
});

afterEach(() => {
  // `restoreMocks` does not undo fake timers, and a leaked fake clock breaks every later file in this worker.
  vi.useRealTimers();
});

describe("a card that has just come", () => {
  it("takes no press of a person until they had time to read it", async () => {
    const clock = vi.spyOn(performance, "now").mockReturnValue(10_000);
    const first = pushPerm("c1", 1);
    const second = pushPerm("c1", 2);
    const allow = (): HTMLElement =>
      [...(liveCard()?.querySelectorAll("button") ?? [])].find((b) => b.textContent === "Allow")!;
    clock.mockReturnValue(20_000);

    await userEvent.click(allow());
    expect(first).toHaveBeenCalledTimes(1);

    clock.mockReturnValue(20_300);
    await userEvent.click(allow());
    expect(second).not.toHaveBeenCalled();

    clock.mockReturnValue(20_600);
    await userEvent.click(allow());
    expect(second).toHaveBeenCalledTimes(1);
  });

  it("takes no second half of a slow double click", async () => {
    vi.spyOn(performance, "now").mockImplementation(
      (() => {
        let t = 10_000;
        return () => (t += 700);
      })(),
    );
    // Without motion the next card stands where the answered one stood, so the second click hits its button.
    vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("prefers-reduced-motion") }));
    const first = pushPerm("c1", 1);
    const second = pushPerm("c1", 2);

    await userEvent.dblClick(
      [...(liveCard()?.querySelectorAll("button") ?? [])].find((b) => b.textContent === "Allow")!,
    );

    expect(first).toHaveBeenCalledTimes(1);
    expect(second).not.toHaveBeenCalled();
  });
});

describe("the dock's visibility", () => {
  it("stays hidden and empty until something asks", () => {
    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().children.length).toBe(0);
  });

  it("reveals on a decision and hides again once answered", () => {
    pushPerm("c1", 1);
    expect(host().classList.contains("hidden")).toBe(false);
    expect(liveCard()).not.toBeNull();

    clickButton("Allow");
    // `.hidden` lands at the collapse's end: `display: none !important` cannot be animated out.
    settleMotion();
    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().children.length).toBe(0);
  });
});

describe("the queue", () => {
  it("shows one at a time and advances on answer, instead of losing the first", () => {
    const first = pushPerm("c1", 1);
    const second = pushPerm("c1", 2);

    expect(liveCards().length).toBe(1);
    expect(liveDepth()?.textContent).toBe("1 more waiting");

    clickButton("Allow");
    expect(first).toHaveBeenCalledWith({ optionID: "allow_once" });
    expect(second).not.toHaveBeenCalled();

    // The answered card is still on screen behind the new head for the advance.
    expect(liveCards().length).toBe(1);
    expect(liveDepth()?.classList.contains("hidden")).toBe(true);
    clickButton("Reject");
    expect(second).toHaveBeenCalledWith({ optionID: "reject_once" });
  });

  it("answers a request at most once", () => {
    const submit = pushPerm("c1", 1);
    const allow = [...host().querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent === "Allow",
    );
    // The card is detached by the first click; its retained handle must not reply twice on one request id.
    allow?.click();
    allow?.click();
    expect(submit).toHaveBeenCalledTimes(1);
  });

  it("ignores a re-delivered request (SSE reconnect replays unanswered asks)", () => {
    pushPerm("c1", 7);
    pushPerm("c1", 7);
    expect(liveDepth()?.classList.contains("hidden")).toBe(true);
  });
});

describe("a permission card's tool input", () => {
  it("fills in place when the tool call lands after the card", () => {
    setSessions([makeSession({ id: "c1", turns: [makeTurn({ id: "t-1" })] }), session("c2")]);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      requestID: 5,
      payload: perm({ request_id: 5, title: "Write a.md", kind: "edit", tool_call_id: "tc-9" }),
      submit: deliveredHere("c1", "permission", 5),
    });
    const card = liveCard();
    expect(card?.querySelector(".approval-input")).toBeNull();

    appendEntry(
      "c1",
      makeEntry({
        id: "tc-9",
        turn: "t-1",
        seq: 1,
        kind: "tool_call",
        payload: makeToolCall({ id: "tc-9", input: { path: "a.md" } }),
      }),
    );

    expect(liveCard()).toBe(card);
    expect(card?.querySelector(".approval-input")?.textContent).toBe('{\n  "path": "a.md"\n}');
  });
});

describe("per-chat routing", () => {
  it("holds a background chat's ask instead of dropping it, and shows it on switch", () => {
    const bg = pushPerm("c2", 1);
    expect(host().classList.contains("hidden")).toBe(true);

    setActive("c2");
    expect(host().classList.contains("hidden")).toBe(false);
    clickButton("Allow");
    expect(bg).toHaveBeenCalledWith({ optionID: "allow_once" });
  });

  it("keeps an unanswered ask across a switch away and back", () => {
    pushPerm("c1", 1);
    setActive("c2");
    settleMotion();
    expect(host().classList.contains("hidden")).toBe(true);
    setActive("c1");
    expect(liveCard()).not.toBeNull();
  });

  it("dropDecisions clears a chat's asks without answering them", () => {
    const submit = pushPerm("c1", 1);
    dropDecisions("c1");
    settleMotion();
    expect(host().classList.contains("hidden")).toBe(true);
    expect(submit).not.toHaveBeenCalled();
  });
});

describe("turn approval", () => {
  const files = [
    { path: "a.ts", action_id: "act-1" },
    { path: "b.ts", action_id: "act-2" },
  ];

  it("sends a decision for every offered action, because an omitted id is a rollback", () => {
    const submit = deliveredHere("c1", "permission", 5);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      requestID: 5,
      payload: perm({ request_id: 5, title: "Review changes", files }),
      submit,
    });
    clickButton("Keep selected");
    expect(submit).toHaveBeenCalledWith({
      optionID: "allow_once",
      fileDecisions: { "act-1": true, "act-2": true },
    });
  });

  it("an unchecked row becomes a false decision, not an absent one", () => {
    const submit = deliveredHere("c1", "permission", 5);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      requestID: 5,
      payload: perm({ request_id: 5, title: "Review changes", files }),
      submit,
    });
    const boxes = liveCard()?.querySelectorAll<HTMLInputElement>(".dock-file-check") ?? [];
    expect(boxes.length).toBe(2);
    boxes[1]?.click();
    clickButton("Keep selected");
    expect(submit).toHaveBeenCalledWith({
      optionID: "allow_once",
      fileDecisions: { "act-1": true, "act-2": false },
    });
  });

  it("groups files sharing one action id into a single undividable row", () => {
    const submit = deliveredHere("c1", "permission", 6);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      requestID: 6,
      payload: perm({
        request_id: 6,
        title: "Review changes",
        // KAS keys the decision map by action, so these two paths cannot disagree.
        files: [
          { path: "old.py", action_id: "ren-1" },
          { path: "new.py", action_id: "ren-1" },
        ],
      }),
      submit,
    });
    expect(liveCard()?.querySelectorAll(".dock-file-row").length).toBe(1);
    expect(liveCard()?.querySelectorAll(".dock-file-check").length).toBe(1);
    expect(host().querySelector(".dock-file-atomic")).not.toBeNull();
    clickButton("Keep selected");
    expect(submit).toHaveBeenCalledWith({
      optionID: "allow_once",
      fileDecisions: { "ren-1": true },
    });
  });

  it("Roll back all answers with the reject option and no map", () => {
    const submit = deliveredHere("c1", "permission", 5);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      requestID: 5,
      payload: perm({ request_id: 5, title: "Review changes", files }),
      submit,
    });
    clickButton("Roll back all");
    expect(submit).toHaveBeenCalledWith({ optionID: "reject_once" });
  });
});

describe("the spec page's dock", () => {
  function mountSpecHost(chat: () => string): HTMLElement {
    const el = document.createElement("div");
    el.className = "hidden";
    document.body.appendChild(el);
    mountChatDecisionDock(el, chat);
    return el;
  }

  it("renders the named chat's ask, whether or not that chat is active", () => {
    // This dock filters on the chat its host was mounted for, not the active chat, so a background spec page shows its
    // checkpoint.
    setSessions([session("c1"), session("c2")]);
    setActive("c2");
    const specHost = mountSpecHost(() => "c1");
    pushDecision({
      kind: "permission",
      chatID: "c1",
      requestID: 21,
      payload: perm({ request_id: 21 }),
      submit: vi.fn(),
    });
    expect(specHost.classList.contains("hidden")).toBe(false);
    expect(liveCard(specHost)).not.toBeNull();
    expect(host().classList.contains("hidden")).toBe(true);
  });

  it("shows nothing for another chat's ask", () => {
    const specHost = mountSpecHost(() => "c1");
    pushDecision({
      kind: "permission",
      chatID: "c-other",
      requestID: 22,
      payload: perm({ request_id: 22 }),
      submit: vi.fn(),
    });
    expect(specHost.classList.contains("hidden")).toBe(true);
  });

  it("shows nothing while its getter answers empty, and re-keys when it fills", () => {
    // A getter because re-parenting changes the id; an empty answer must match no decision rather than every chat-less one.
    let shown = "";
    const specHost = mountSpecHost(() => shown);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      requestID: 23,
      payload: perm({ request_id: 23 }),
      submit: vi.fn(),
    });
    expect(specHost.classList.contains("hidden")).toBe(true);
    shown = "c1";
    rerenderDocks();
    expect(specHost.classList.contains("hidden")).toBe(false);
  });
});

describe("the run tab's dock", () => {
  function mountRunHost(run: () => string): HTMLElement {
    const el = document.createElement("div");
    el.id = "run-dock";
    el.className = "hidden";
    document.body.appendChild(el);
    mountRunDecisionDock(el, run);
    return el;
  }

  it("renders the run's ask in sync with its chat's dock", () => {
    // One decision object, two hosts, one answer clearing both.
    setSessions([session("c1")]);
    setActive("c1");
    const runHost = mountRunHost(() => "wf_2");

    const submit = deliveredHere("c1", "permission", 5);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      runID: "wf_2",
      requestID: 5,
      payload: perm({ request_id: 5 }),
      submit,
    });

    expect(liveCard()).not.toBeNull();
    expect(liveCard(runHost)).not.toBeNull();

    // Each host owns its own phase, so both have to be let through it.
    liveCard()?.querySelector<HTMLButtonElement>("button")?.click();
    expect(submit).toHaveBeenCalledTimes(1);
    settleMotion();
    expect(host().classList.contains("hidden")).toBe(true);
    expect(runHost.classList.contains("hidden")).toBe(true);
  });

  it("shows nothing for another run's ask", () => {
    const runHost = mountRunHost(() => "wf_3");
    pushDecision({
      kind: "permission",
      chatID: "c1",
      runID: "wf_OTHER",
      requestID: 9,
      payload: perm({ request_id: 9 }),
      submit: vi.fn(),
    });
    expect(runHost.classList.contains("hidden")).toBe(true);
  });

  it("re-keys when the shared view shows a different run", () => {
    // One #run-dock serves every run tab; the run id is a getter and a tab switch re-renders through rerenderDocks.
    let shown = "wf_a";
    const runHost = mountRunHost(() => shown);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      runID: "wf_b",
      requestID: 11,
      payload: perm({ request_id: 11 }),
      submit: vi.fn(),
    });
    expect(runHost.classList.contains("hidden")).toBe(true);
    shown = "wf_b";
    rerenderDocks();
    expect(runHost.classList.contains("hidden")).toBe(false);
  });

  // The transcript's run card reads this: it has no surface to answer on and needs which step is blocked.
  describe("runPendingAsks", () => {
    it("joins the run's requests and names the steps", () => {
      pushDecision({
        kind: "permission",
        chatID: "c1",
        runID: "wf_1",
        requestID: 1,
        payload: perm({ request_id: 1, node_id: "build", title: "Run git push" }),
        submit: vi.fn(),
      });
      pushDecision({
        kind: "permission",
        chatID: "c1",
        runID: "wf_1",
        requestID: 2,
        payload: perm({ request_id: 2, node_id: "test" }),
        submit: vi.fn(),
      });
      const a = runPendingAsks("wf_1");
      expect(a.count).toBe(2);
      expect(a.asked.map((x) => x.nodeID).sort()).toEqual(["build", "test"]);
      expect(a.label).toBe("Run git push");
    });

    it("counts an ask the wire could not attribute to a step", () => {
      pushDecision({
        kind: "permission",
        chatID: "c1",
        runID: "wf_1",
        requestID: 3,
        payload: perm({ request_id: 3 }),
        submit: vi.fn(),
      });
      const a = runPendingAsks("wf_1");
      expect(a.count).toBe(1);
      expect(a.asked).toEqual([{ nodeID: "", sessionID: "", answer: false, text: "ls -la" }]);
    });

    it("ignores a chat's own ask and another run's", () => {
      pushDecision({
        kind: "permission",
        chatID: "c1",
        requestID: 4,
        payload: perm({ request_id: 4, node_id: "build" }),
        submit: vi.fn(),
      });
      pushDecision({
        kind: "permission",
        chatID: "c1",
        runID: "wf_OTHER",
        requestID: 5,
        payload: perm({ request_id: 5 }),
        submit: vi.fn(),
      });
      expect(runPendingAsks("wf_1").count).toBe(0);
      expect(runPendingAsks("").count).toBe(0);
    });

    it("clears once the ask is answered", () => {
      const host = mountRunHost(() => "wf_1");
      pushDecision({
        kind: "permission",
        chatID: "c1",
        runID: "wf_1",
        requestID: 6,
        payload: perm({ request_id: 6, node_id: "build" }),
        submit: deliveredHere("c1", "permission", 6),
      });
      expect(runPendingAsks("wf_1").count).toBe(1);
      host.querySelector<HTMLButtonElement>("button")?.click();
      expect(runPendingAsks("wf_1").count).toBe(0);
    });
  });

  it("lets the run tab answer an ask sitting BEHIND the chat's own head", () => {
    // An answer guards on membership, not head position: each request id is its own JSON-RPC exchange, so answering out
    // of queue order is correct and refusing it would leave a dead button in the run tab.
    setSessions([session("c1")]);
    setActive("c1");
    const runHost = mountRunHost(() => "wf_4");

    const chatSubmit = pushPerm("c1", 20);
    const stepSubmit = deliveredHere("c1", "permission", 21);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      runID: "wf_4",
      requestID: 21,
      payload: perm({ request_id: 21 }),
      submit: stepSubmit,
    });

    runHost.querySelector<HTMLButtonElement>("button")?.click();
    expect(stepSubmit).toHaveBeenCalledTimes(1);
    expect(chatSubmit).not.toHaveBeenCalled();
    expect(liveCard()).not.toBeNull();
  });
});

// A workflow step's question takes no card in any dock: kiro-cli hands it to the launching agent, and the run tab's
// composer answers it. The run-asks store still says the run waits, which its run card and dots read.

describe("a workflow step's question", () => {
  function mountRunHost(run: () => string): HTMLElement {
    const el = document.createElement("div");
    el.id = "run-dock";
    el.className = "hidden";
    document.body.appendChild(el);
    mountRunDecisionDock(el, run);
    return el;
  }

  const reParked = stepAsk({
    ask_id: "ask:8",
    node_id: "build",
    node_path: ["wf_1", "build"],
    step_session_id: "sess-2",
    text: "Build it?",
    text_source: "last_message",
  });

  it("draws no card in the launching chat, whether the step asked or re-parked on plain text", () => {
    snapshot("c1", [stepAsk(), reParked]);
    settleMotion();
    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().children.length).toBe(0);
    expect(runPendingAsks("wf_1").count).toBe(2);
  });

  it("draws no card on the run tab's dock, where the run composer answers it", () => {
    const runHost = mountRunHost(() => "wf_1");
    snapshot("c1", [stepAsk()]);
    expect(runHost.classList.contains("hidden")).toBe(true);
    expect(runPendingAsks("wf_1").count).toBe(1);
  });

  it("does not mark the launching chat as holding a decision", () => {
    snapshot("c1", [stepAsk()]);
    expect(hasPendingDecision("c1")).toBe(false);
  });

  it("leaves a permission card from the same run alone, and is not counted behind it", () => {
    snapshot("c1", [stepAsk(), reParked]);
    pushDecision({
      kind: "permission",
      chatID: "c1",
      runID: "wf_1",
      requestID: 3,
      payload: perm({ request_id: 3, node_id: "build" }),
      submit: vi.fn(),
    });
    expect(liveCards().length).toBe(1);
    expect(liveCard()?.classList.contains("dock-permission")).toBe(true);
    expect(liveDepth()?.classList.contains("hidden")).toBe(true);
    expect(hasPendingDecision("c1")).toBe(true);
  });

  describe("runPendingAsks", () => {
    it("addresses a step question by session, path and id, and joins the run's requests", () => {
      snapshot("c1", [stepAsk()]);
      pushDecision({
        kind: "permission",
        chatID: "c1",
        runID: "wf_1",
        requestID: 1,
        payload: perm({ request_id: 1, node_id: "build" }),
        submit: vi.fn(),
      });
      const a = runPendingAsks("wf_1");
      expect(a.count).toBe(2);
      expect(a.asked).toEqual([
        {
          nodeID: "review",
          sessionID: "sess-1",
          answer: true,
          path: join("wf_1", "review"),
          askID: "ask:7",
          text: "Ship it?",
        },
        { nodeID: "build", sessionID: "", answer: false, text: "ls -la" },
      ]);
      expect(a.label).toBe("Ship it?");
    });

    it("labels a question with no text with the fallback", () => {
      snapshot("c1", [stepAsk({ text: "", text_source: "unseen" })]);
      expect(runPendingAsks("wf_1").label).toBe("A step is waiting for an answer");
    });

    it("ignores another run's questions", () => {
      snapshot("c1", [stepAsk()], { workflow_id: "wf_OTHER" });
      expect(runPendingAsks("wf_1").count).toBe(0);
      expect(runPendingAsks("").count).toBe(0);
    });

    it("drops the question once the run's snapshot no longer holds it, however it was answered", () => {
      snapshot("c1", [stepAsk()]);
      snapshot("c1", []);
      expect(runPendingAsks("wf_1").count).toBe(0);
    });
  });

  it("is left alone by the run's request sweep, which the server's final snapshot ends", () => {
    snapshot("c1", [stepAsk()]);
    dropRunRequests("wf_1");
    expect(runPendingAsks("wf_1").count).toBe(1);
  });
});

describe("a decision another surface answered", () => {
  // Only the first answer across surfaces is accepted, so every other surface's card must retire.

  function mountRunHost(run: () => string): HTMLElement {
    const el = document.createElement("div");
    el.id = "run-dock";
    el.className = "hidden";
    document.body.appendChild(el);
    mountRunDecisionDock(el, run);
    return el;
  }

  it("collapses the card and says a person answered elsewhere", () => {
    const submit = pushPerm("c1", 1);
    expect(liveCard()).not.toBeNull();

    collapseSettledDecision("c1", "permission", 1, "user");
    settleMotion();

    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().children.length).toBe(0);
    expect(submit).not.toHaveBeenCalled();
    expect(mockToastInfo).toHaveBeenCalledWith(
      "c1: The permission request was answered in another window.",
    );
  });

  it("says a machine answered when the unattended floor did", () => {
    // The reader of a collapsing card must learn a deadline decided it, not a colleague.
    pushDecision({
      kind: "user_input",
      chatID: "c1",
      requestID: 3,
      payload: { request_id: 3, question: "Which region?" },
      submit: vi.fn(),
    });
    collapseSettledDecision("c1", "user_input", 3, "unattended");

    expect(mockToastInfo).toHaveBeenCalledWith(
      "c1: The agent's question was answered automatically because nobody was watching.",
    );
  });

  it("a steer-settled card says the message declined it", () => {
    // The reader's own message settled it, so the toast must not say another window or nobody answered.
    pushPerm("c1", 5);
    collapseSettledDecision("c1", "permission", 5, "steer");
    pushDecision({
      kind: "user_input",
      chatID: "c1",
      requestID: 6,
      payload: { request_id: 6, question: "Which region?" },
      submit: vi.fn(),
    });
    collapseSettledDecision("c1", "user_input", 6, "steer");

    expect(mockToastInfo).toHaveBeenCalledWith(
      "c1: The permission request was declined because you sent a message instead.",
    );
    expect(mockToastInfo).toHaveBeenCalledWith(
      "c1: The agent's question was dismissed because you sent a message instead.",
    );
  });

  it("says why when the bridge the ask came from ended", () => {
    // Nobody answered: the card must not claim an answer, and must say nothing can receive one now.
    const submit = pushPerm("c1", 4);
    collapseSettledDecision("c1", "permission", 4, "ended");
    settleMotion();

    expect(host().children.length).toBe(0);
    expect(submit).not.toHaveBeenCalled();
    expect(mockToastInfo).toHaveBeenCalledWith(
      "c1: The permission request was closed because the agent session that asked it ended, so nothing is listening for an answer.",
    );
  });

  it("stays quiet about a card the reader never saw", () => {
    const head = pushPerm("c1", 1);
    pushPerm("c1", 2);

    collapseSettledDecision("c1", "permission", 2, "user");

    expect(mockToastInfo).not.toHaveBeenCalled();
    expect(liveCards().length).toBe(1);
    expect(liveDepth()?.classList.contains("hidden")).toBe(true);
    clickButton("Allow");
    expect(head).toHaveBeenCalledTimes(1);
  });

  it("ignores a request it is not holding", () => {
    // A settlement for an ask this surface does not hold must not announce or disturb another ask.
    pushPerm("c1", 1);
    collapseSettledDecision("c1", "permission", 999, "user");
    collapseSettledDecision("c-unknown", "permission", 1, "user");

    expect(mockToastInfo).not.toHaveBeenCalled();
    expect(liveCard()).not.toBeNull();
  });

  it("answers the settled ask's run attribution, and nothing for an ask it never held", () => {
    // The settle frame names the chat the ask travelled on, the banner was tagged by the run; only the dock knows both.
    pushDecision({
      kind: "permission",
      chatID: "c1",
      runID: "wf_1",
      requestID: 7,
      payload: perm({ request_id: 7 }),
      submit: vi.fn(),
    });
    pushPerm("c1", 8);

    expect(collapseSettledDecision("c1", "permission", 7, "user")).toBe("wf_1");
    expect(collapseSettledDecision("c1", "permission", 8, "user")).toBe("");
    expect(collapseSettledDecision("c1", "permission", 8, "user")).toBeUndefined();
  });

  it("matches on kind as well as request id", () => {
    // A card is keyed by kind too, so a settlement of another kind collapses nothing.
    const submit = pushPerm("c1", 1);
    collapseSettledDecision("c1", "elicitation", 1, "user");

    expect(liveCard()).not.toBeNull();
    expect(mockToastInfo).not.toHaveBeenCalled();
    clickButton("Allow");
    expect(submit).toHaveBeenCalledTimes(1);
  });

  it("retires the ask on the run tab too, from one event", () => {
    setSessions([session("c1")]);
    setActive("c1");
    const runHost = mountRunHost(() => "wf_9");
    pushDecision({
      kind: "permission",
      chatID: "c1",
      runID: "wf_9",
      requestID: 30,
      payload: perm({ request_id: 30 }),
      submit: vi.fn(),
    });
    expect(runHost.classList.contains("hidden")).toBe(false);

    collapseSettledDecision("c1", "permission", 30, "user");
    settleMotion();

    expect(runHost.classList.contains("hidden")).toBe(true);
    expect(host().classList.contains("hidden")).toBe(true);
  });
});

describe("an answer the server has not settled yet", () => {
  // Only the server knows whether the answer reached the agent, so the card stays until it says.

  it("keeps the card on screen, inert, and takes no second answer", () => {
    const { submit } = inFlight();
    pushPerm("c1", 1, submit);
    settleMotion();

    clickButton("Allow");
    clickButton("Allow");

    expect(submit).toHaveBeenCalledTimes(1);
    expect(liveCard()?.inert).toBe(true);
    expect(liveCard()?.getAttribute("aria-busy")).toBe("");
    expect(host().dataset["dockPhase"]).toBeUndefined();
  });

  it("retires it on the server's settlement without telling this surface it answered elsewhere", () => {
    const { submit, answer } = inFlight();
    pushPerm("c1", 1, submit);
    clickButton("Allow");

    collapseSettledDecision("c1", "permission", 1, "user");
    answer("answered");
    settleMotion();

    expect(host().children.length).toBe(0);
    expect(mockToastInfo).not.toHaveBeenCalled();
  });

  it("says why when the session that asked ended while the answer was in flight", () => {
    const { submit } = inFlight();
    pushPerm("c1", 1, submit);
    clickButton("Allow");

    collapseSettledDecision("c1", "permission", 1, "ended");
    settleMotion();

    expect(host().children.length).toBe(0);
    expect(mockToastInfo).toHaveBeenCalledWith(
      "c1: The permission request was closed because the agent session that asked it ended, so nothing is listening for an answer.",
    );
  });

  it("hands the card back, answerable, when the answer did not reach the agent", async () => {
    const first = inFlight();
    const submit = vi.fn(first.submit);
    pushPerm("c1", 1, submit);
    clickButton("Allow");

    first.answer("failed");
    await Promise.resolve();
    await Promise.resolve();

    expect(liveCard()?.inert).toBe(false);
    expect(liveCard()?.hasAttribute("aria-busy")).toBe(false);
    clickButton("Reject");
    expect(submit).toHaveBeenCalledTimes(2);
    expect(submit).toHaveBeenLastCalledWith({ optionID: "reject_once" });
  });

  it("keeps the words typed into a card whose answer failed", async () => {
    const { submit, answer } = inFlight();
    pushDecision({
      kind: "user_input",
      chatID: "c1",
      requestID: 3,
      payload: { request_id: 3, question: "Which region?" },
      submit,
    });
    const box = liveCard()?.querySelector<HTMLTextAreaElement>(".dock-ask-text");
    if (box === null || box === undefined) {
      throw new Error("no answer box");
    }
    box.value = "eu-west-3";
    clickButton("Send");

    answer("failed");
    await Promise.resolve();
    await Promise.resolve();

    expect(liveCard()?.querySelector<HTMLTextAreaElement>(".dock-ask-text")).toBe(box);
    expect(box.value).toBe("eu-west-3");
  });

  it("keeps a withdrawn answer's card inert until the settlement that won retires it", async () => {
    const { submit, answer } = inFlight();
    pushPerm("c1", 1, submit);
    clickButton("Allow");

    answer("withdrawn");
    await Promise.resolve();
    await Promise.resolve();

    expect(liveCard()?.inert).toBe(true);
    collapseSettledDecision("c1", "permission", 1, "ended");
    settleMotion();
    expect(host().children.length).toBe(0);
    expect(mockToastInfo).toHaveBeenCalledWith(
      "c1: The permission request was closed because the agent session that asked it ended, so nothing is listening for an answer.",
    );
  });

  it("retires the card at once when another surface holds the ask", async () => {
    const { submit, answer } = inFlight();
    pushPerm("c1", 1, submit);
    clickButton("Allow");

    answer("superseded");
    await Promise.resolve();
    await Promise.resolve();
    settleMotion();

    expect(host().children.length).toBe(0);
    expect(mockToastInfo).not.toHaveBeenCalled();
  });

  it("marks an in-flight card inert on a host that renders it later", () => {
    const { submit } = inFlight();
    pushPerm("c2", 1, submit);
    setActive("c2");
    clickButton("Allow");
    setActive("c1");
    settleMotion();

    setActive("c2");

    expect(liveCard()?.inert).toBe(true);
  });
});

describe("words typed into the agent's question", () => {
  function ask(
    question = "Which database?",
    submit: (action: "answered" | "dismissed", answer?: string) => Promise<AnswerOutcome> = () =>
      Promise.resolve("answered"),
  ): void {
    pushDecision({
      kind: "user_input",
      chatID: "c1",
      requestID: 7,
      payload: {
        request_id: 7,
        question,
        options: [{ title: "SQLite", sub_options: [{ title: "with WAL" }] }, { title: "Postgres" }],
      },
      submit,
    });
  }

  function box(): HTMLTextAreaElement {
    return liveCard()?.querySelector("textarea") as HTMLTextAreaElement;
  }

  it("are there again after a look at another chat, and are answered with", () => {
    const submit = vi.fn(() => Promise.resolve<AnswerOutcome>("answered"));
    ask("Which database?", submit);
    box().value = "the one we have";
    setActive("c2");
    settleMotion();
    expect(liveCard()).toBeNull();
    setActive("c1");
    expect(box().value).toBe("the one we have");

    clickButton("Send");
    expect(submit).toHaveBeenCalledExactlyOnceWith("answered", "the one we have");
  });

  it("go with the choice they are a note to, and are not given back once the agent has them", async () => {
    const submit = vi.fn(() => Promise.resolve<AnswerOutcome>("answered"));
    ask("Which database?", submit);
    box().value = "the one we have";
    clickButton("Postgres");
    expect(submit).toHaveBeenCalledExactlyOnceWith("answered", "Postgres", "the one we have");
    await Promise.resolve();
    collapseSettledDecision("c1", "user_input", 7, "user");
    expect(mockGiveBack).not.toHaveBeenCalled();
  });

  it("stay through a gap in the stream that offers the question again, in the same card", () => {
    ask();
    box().value = "the one we have";
    const card = liveCard();
    reofferDecisions(() => {
      ask();
    });
    expect(liveCard()).toBe(card);
    expect(box().value).toBe("the one we have");
    expect(mockGiveBack).not.toHaveBeenCalled();
  });

  it("go to the draft when the gap ended the question, and never into another one with its number", () => {
    ask();
    box().value = "the one we have";
    reofferDecisions(() => {
      ask("Delete the old files?");
    });
    settleMotion();
    expect(box().value).toBe("");
    expect(mockGiveBack).toHaveBeenCalledExactlyOnceWith("c1", "the one we have");
  });

  it("wait through a gap with their answer on its way, and are the person's again when it fails", async () => {
    const { submit, answer } = inFlight();
    ask("Which database?", submit);
    box().value = "the one we have";
    clickButton("Send");
    reofferDecisions(() => {
      ask();
    });
    expect(liveCard()?.inert).toBe(true);
    answer("failed");
    await Promise.resolve();
    expect(liveCard()?.inert).toBe(false);
    expect(box().value).toBe("the one we have");
    expect(mockGiveBack).not.toHaveBeenCalled();
  });

  it("are not given back when the agent has them and only its word of it was lost in the gap", async () => {
    ask();
    box().value = "the one we have";
    clickButton("Send");
    await Promise.resolve();
    reofferDecisions(() => undefined);
    expect(mockGiveBack).not.toHaveBeenCalled();
  });

  it("never lock the same question asked anew after a restart", async () => {
    ask();
    clickButton("Skip");
    await Promise.resolve();
    reofferDecisions(() => {
      ask();
    });
    settleMotion();
    expect(liveCard()?.inert).toBe(false);
  });

  it.each(["superseded", "withdrawn", "failed"] as const)(
    "go to the draft once when another window's answer won over them: %s",
    async (outcome) => {
      const { submit, answer } = inFlight();
      ask("Which database?", submit);
      box().value = "the one we have";
      clickButton("Send");
      collapseSettledDecision("c1", "user_input", 7, "user");
      expect(mockGiveBack).not.toHaveBeenCalled();
      answer(outcome);
      await Promise.resolve();
      expect(mockGiveBack).toHaveBeenCalledExactlyOnceWith("c1", "the one we have");
    },
  );

  it("go to the draft from both places that show the question", () => {
    const second = document.createElement("div");
    document.body.append(second);
    mountChatDecisionDock(second, () => "c1");
    ask();
    box().value = "here";
    (liveCard(second)?.querySelector("textarea") as HTMLTextAreaElement).value = "there";
    dropTurnDecisions("c1");
    expect(mockGiveBack.mock.calls).toEqual([
      ["c1", "here"],
      ["c1", "there"],
    ]);
  });

  it.each([
    ["another window answered", () => void collapseSettledDecision("c1", "user_input", 7, "user")],
    ["the turn ended", () => void dropTurnDecisions("c1")],
  ])("go to the draft when %s", (_name, end) => {
    ask();
    box().value = " half a tho ";
    end();
    expect(mockGiveBack).toHaveBeenCalledExactlyOnceWith("c1", "half a tho");
  });

  it("go to the draft from a card that is not on the page, too", () => {
    ask();
    box().value = "half a tho";
    setActive("c2");
    settleMotion();
    collapseSettledDecision("c1", "user_input", 7, "moot");
    expect(mockGiveBack).toHaveBeenCalledExactlyOnceWith("c1", "half a tho");
  });

  it("go to the draft on Skip, and nowhere once the agent has them", () => {
    ask("Which database?", deliveredHere("c1", "user_input", 7));
    box().value = "the one we have";
    clickButton("Send");
    expect(mockGiveBack).not.toHaveBeenCalled();

    settleMotion();
    ask("Which database?", deliveredHere("c1", "user_input", 7));
    box().value = "or none";
    clickButton("Skip");
    expect(mockGiveBack).toHaveBeenCalledExactlyOnceWith("c1", "or none");
  });

  it("go nowhere when the chat itself is gone", () => {
    ask();
    box().value = "half a tho";
    dropDecisions("c1");
    expect(mockGiveBack).not.toHaveBeenCalled();
  });
});

describe("an answered agent question on the bus", () => {
  // Announces rather than calls: `spec-view.ts` imports this module, so the reverse edge would close a cycle.

  function pushAsk(
    chatID = "c1",
    submit: (
      action: "answered" | "dismissed",
      answer?: string,
    ) => Promise<AnswerOutcome> = deliveredHere(chatID, "user_input", 7),
  ): typeof submit {
    pushDecision({
      kind: "user_input",
      chatID,
      requestID: 7,
      payload: {
        request_id: 7,
        question: "The spec is ready to implement. Run the tasks now?",
        options: [
          { title: "Run required tasks" },
          { title: "Run required and optional tasks" },
          { title: "Not now" },
        ],
      },
      submit,
    });
    return submit;
  }

  function clickOption(title: string): void {
    const scope = liveCard();
    const btn = [...(scope?.querySelectorAll<HTMLButtonElement>(".user-input-option") ?? [])].find(
      (b) => b.querySelector(".user-input-option-title")?.textContent === title,
    );
    btn?.click();
  }

  it("carries the chat and the answer verbatim, once the agent has it", async () => {
    const seen: { chatID: string; answer: string }[] = [];
    const order: string[] = [];
    const off = onBus(BUS_USER_INPUT_ANSWERED, (p) => {
      order.push("bus");
      seen.push(p);
    });
    // The composer's dock shows the active chat's queue.
    setActive("c2");
    const submit = pushAsk(
      "c2",
      vi.fn((): Promise<AnswerOutcome> => {
        order.push("submit");
        return Promise.resolve("answered");
      }),
    );

    clickOption("Run required and optional tasks");
    await Promise.resolve();
    off();

    // Verbatim: the spec page matches the option's own title.
    expect(seen).toEqual([{ chatID: "c2", answer: "Run required and optional tasks" }]);
    expect(submit).toHaveBeenCalledWith("answered", "Run required and optional tasks");
    // The agent has the answer before any consumer acts on it.
    expect(order).toEqual(["submit", "bus"]);
  });

  it("announces nothing for an answer that did not reach the agent", async () => {
    const seen: unknown[] = [];
    const off = onBus(BUS_USER_INPUT_ANSWERED, (p) => seen.push(p));
    pushAsk(
      "c1",
      vi.fn((): Promise<AnswerOutcome> => Promise.resolve("failed")),
    );

    clickOption("Run required tasks");
    await Promise.resolve();
    await Promise.resolve();
    off();

    expect(seen).toEqual([]);
  });

  it("announces nothing for an answer the ask was withdrawn under", async () => {
    const seen: unknown[] = [];
    const off = onBus(BUS_USER_INPUT_ANSWERED, (p) => seen.push(p));
    pushAsk(
      "c1",
      vi.fn((): Promise<AnswerOutcome> => Promise.resolve("withdrawn")),
    );

    clickOption("Run required tasks");
    await Promise.resolve();
    await Promise.resolve();
    off();

    expect(seen).toEqual([]);
  });

  it("announces nothing for a dismissal", async () => {
    const seen: unknown[] = [];
    const off = onBus(BUS_USER_INPUT_ANSWERED, (p) => seen.push(p));
    const submit = pushAsk();

    clickButton("Skip");
    await Promise.resolve();
    off();

    expect(submit).toHaveBeenCalledWith("dismissed", undefined);
    expect(seen).toEqual([]);
  });

  it("announces once however many times the answered card is clicked", async () => {
    // The emit follows the one answer the in-flight guard lets through: an answered card keeps its listeners for the
    // leaving phase, so a hoisted emit would send a second Run all.
    const seen: unknown[] = [];
    const off = onBus(BUS_USER_INPUT_ANSWERED, (p) => seen.push(p));
    const submit = pushAsk();
    const btn = [
      ...(liveCard()?.querySelectorAll<HTMLButtonElement>(".user-input-option") ?? []),
    ][0];
    if (btn === undefined) {
      throw new Error("no option button");
    }

    btn.click();
    btn.click();
    await Promise.resolve();
    off();

    expect(btn.isConnected).toBe(true);
    expect(submit).toHaveBeenCalledTimes(1);
    expect(seen).toHaveLength(1);
  });
});

// Motion: the phases, dispatch order, and that an advance never takes the tray through zero. These pin the state
// machine, not wall-clock timing; the phase window is pinned at the bottom of this file.

describe("the enter phase", () => {
  it("grows from collapsed with the content in place, then cleans up after itself", () => {
    pushPerm("c1", 1);

    expect(host().dataset["dockPhase"]).toBe("entering");
    // Un-hidden for the whole phase: the box has to be laid out to animate.
    expect(host().classList.contains("hidden")).toBe(false);
    expect(liveCard()).not.toBeNull();
    expect(outgoings().length).toBe(0);

    settleMotion();
    expect(host().dataset["dockPhase"]).toBeUndefined();
    expect(host().classList.contains("hidden")).toBe(false);
    expect(liveCard()).not.toBeNull();
  });
});

describe("the exit phase", () => {
  it("keeps the answered card on screen while the tray shrinks, and hides only at the end", () => {
    pushPerm("c1", 1);
    settleMotion();

    clickButton("Allow");

    expect(host().dataset["dockPhase"]).toBe("leaving");
    // The host must not be `.hidden` yet, or `display: none` ends the animation on its first frame.
    expect(host().classList.contains("hidden")).toBe(false);
    expect(outgoings().length).toBe(1);
    expect(outgoings()[0]?.querySelector(".dock-card")).not.toBeNull();
    expect(liveCard()).toBeNull();

    settleMotion();
    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().children.length).toBe(0);
    expect(host().dataset["dockPhase"]).toBeUndefined();
  });
});

describe("the advance phase", () => {
  it("morphs between two cards instead of collapsing and re-growing", () => {
    pushPerm("c1", 1);
    pushPerm("c1", 2);
    settleMotion();

    clickButton("Allow");

    expect(host().dataset["dockPhase"]).toBe("advancing");
    // One of each, coexisting, so a frame with neither is unreachable.
    expect(outgoings().length).toBe(1);
    expect(liveCards().length).toBe(1);
    expect(host().classList.contains("hidden")).toBe(false);

    settleMotion();
    expect(outgoings().length).toBe(0);
    expect(liveCards().length).toBe(1);
  });

  it("never adds .hidden at any point — requirement 3, watched rather than sampled", async () => {
    pushPerm("c1", 1);
    pushPerm("c1", 2);
    settleMotion();

    // Collected raw: `oldValue` is the only trustworthy reading, since `r.target`'s className is the current one by
    // callback time.
    const records: MutationRecord[] = [];
    const obs = new MutationObserver((batch) => {
      records.push(...batch);
    });
    obs.observe(host(), {
      attributes: true,
      attributeFilter: ["class"],
      attributeOldValue: true,
    });

    clickButton("Allow");
    expect(host().classList.contains("hidden")).toBe(false);
    await Promise.resolve();
    settleMotion();
    await Promise.resolve();
    records.push(...obs.takeRecords());
    obs.disconnect();

    const held = [...records.map((r) => r.oldValue ?? ""), host().className];
    expect(held.filter((cls) => cls.split(/\s+/).includes("hidden"))).toEqual([]);
    expect(liveCard()).not.toBeNull();
  });

  it("updates the LIVE depth row mid-advance, not the answered card's stale one", () => {
    pushPerm("c1", 1);
    pushPerm("c1", 2);
    pushPerm("c1", 3);
    settleMotion();
    expect(liveDepth()?.textContent).toBe("2 more waiting");

    clickButton("Allow");
    expect(liveDepth()?.textContent).toBe("1 more waiting");

    // A depth change for the same head updates in place (a rebuild discards typing). The answered card is prepended, so an
    // unscoped lookup would write into the outgoing card.
    collapseSettledDecision("c1", "permission", 3, "user");

    expect(liveDepth()?.textContent).toBe("");
    expect(liveDepth()?.classList.contains("hidden")).toBe(true);
    expect(liveCards().length).toBe(1);
  });

  it("does not drop the next decision, and it is answerable", () => {
    const first = pushPerm("c1", 1);
    const second = pushPerm("c1", 2);
    settleMotion();

    clickButton("Allow");
    expect(first).toHaveBeenCalledTimes(1);
    clickButton("Reject");
    expect(second).toHaveBeenCalledWith({ optionID: "reject_once" });
  });
});

describe("the dispatch is never gated on the animation", () => {
  it("submits in the same tick as the click, before any timer runs", () => {
    const submit = pushPerm("c1", 1);
    settleMotion();

    clickButton("Allow");
    // The click dispatches synchronously; the server's settlement starts the animation, never the reverse.
    expect(submit).toHaveBeenCalledTimes(1);
    expect(submit).toHaveBeenCalledWith({ optionID: "allow_once" });
    expect(host().dataset["dockPhase"]).toBe("leaving");
  });
});

describe("interruption and cleanup", () => {
  it("survives rapid Allow-Allow-Allow with nothing half-faded left over", () => {
    const subs = [pushPerm("c1", 1), pushPerm("c1", 2), pushPerm("c1", 3)];
    settleMotion();

    clickButton("Allow");
    expect(outgoings().length).toBe(1);
    expect(liveCards().length).toBe(1);

    clickButton("Allow");
    expect(outgoings().length).toBe(1);
    expect(liveCards().length).toBe(1);

    clickButton("Allow");
    expect(outgoings().length).toBe(1);
    expect(liveCards().length).toBe(0);

    for (const s of subs) {
      expect(s).toHaveBeenCalledTimes(1);
    }

    settleMotion();
    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().children.length).toBe(0);
    expect(document.querySelectorAll(".dock-outgoing").length).toBe(0);
    expect(host().dataset["dockPhase"]).toBeUndefined();
    expect(host().style.height).toBe("");
    expect(host().style.marginBlockEnd).toBe("");
    expect(host().style.transition).toBe("");
  });

  it("re-enters when a decision arrives mid-exit instead of completing the exit", () => {
    pushPerm("c1", 1);
    settleMotion();
    clickButton("Allow");
    expect(host().dataset["dockPhase"]).toBe("leaving");

    // The exit's timer must not hide a dock that has content again.
    pushPerm("c1", 2);
    expect(host().dataset["dockPhase"]).toBe("entering");
    expect(liveCard()).not.toBeNull();

    settleMotion();
    expect(host().classList.contains("hidden")).toBe(false);
    expect(liveCard()).not.toBeNull();
    expect(outgoings().length).toBe(0);
  });

  it("neutralises the answered card so it is neither read again nor focusable", () => {
    pushPerm("c1", 1);
    pushPerm("c1", 2);
    settleMotion();
    liveCard()?.querySelector<HTMLButtonElement>("button")?.focus();

    clickButton("Allow");

    const [out] = outgoings();
    expect(out?.getAttribute("aria-hidden")).toBe("true");
    expect(out?.hasAttribute("inert")).toBe(true);
    expect(out?.contains(document.activeElement)).toBe(false);
  });

  it("takes no second answer from a handle retained on the answered card", () => {
    const first = pushPerm("c1", 1);
    const second = pushPerm("c1", 2);
    settleMotion();

    const allow = liveCard()?.querySelector<HTMLButtonElement>("button");
    allow?.click();
    // A scripted click dispatches through `inert`, so the answer's membership check is the guard; `user-input.ts` keeps
    // no reporter in module state so the outgoing card cannot answer the incoming decision.
    allow?.click();
    expect(first).toHaveBeenCalledTimes(1);
    expect(second).not.toHaveBeenCalled();
  });

  it("_resetForTest leaves no timer that can fire into a later test", () => {
    const dock = host();
    pushPerm("c1", 1);
    settleMotion();
    clickButton("Allow");
    expect(dock.dataset["dockPhase"]).toBe("leaving");

    _resetForTest();
    // The host is deliberately not hidden, so a surviving timer would show as a stray `.hidden`.
    expect(dock.querySelectorAll(".dock-outgoing").length).toBe(0);
    expect(dock.dataset["dockPhase"]).toBeUndefined();

    settleMotion();
    expect(dock.classList.contains("hidden")).toBe(false);
  });
});

describe("motion off: reduced motion and a background tab", () => {
  function reduceMotion(): void {
    vi.stubGlobal("matchMedia", (q: string) => ({
      matches: q.includes("prefers-reduced-motion"),
      media: q,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
  }

  it("swaps instantly on an exit, with the same DOM and the same response", () => {
    const submit = pushPerm("c1", 1);
    reduceMotion();

    clickButton("Allow");

    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().children.length).toBe(0);
    expect(host().dataset["dockPhase"]).toBeUndefined();
    expect(outgoings().length).toBe(0);
    expect(submit).toHaveBeenCalledTimes(1);
  });

  it("swaps instantly on an advance too", () => {
    pushPerm("c1", 1);
    const second = pushPerm("c1", 2);
    reduceMotion();

    clickButton("Allow");

    expect(host().dataset["dockPhase"]).toBeUndefined();
    expect(outgoings().length).toBe(0);
    expect(liveCards().length).toBe(1);
    clickButton("Reject");
    expect(second).toHaveBeenCalledWith({ optionID: "reject_once" });
  });

  it("takes no phase in a background tab, where setTimeout runs but animations do not", () => {
    // An accessor on the prototype, so spying on the instance does not work.
    const submit = pushPerm("c1", 1);
    vi.spyOn(Document.prototype, "hidden", "get").mockReturnValue(true);

    clickButton("Allow");

    expect(host().classList.contains("hidden")).toBe(true);
    expect(host().dataset["dockPhase"]).toBeUndefined();
    expect(outgoings().length).toBe(0);
    expect(submit).toHaveBeenCalledTimes(1);
  });
});

// A long question once pushed the answer row past the view with nothing to scroll. The clamp is the refinement; the
// card's ceiling is the guarantee, so geometry is asserted with the question open.

const PARAGRAPH =
  "The review found three call sites that disagree about whether a bridgeless chat is an " +
  "error or an ordinary idle state, and each one reports it to the reader differently. " +
  "Answering this decides which of the three becomes the one the other two adopt, and " +
  "which of the two error surfaces the losing pair stop writing to. ";
const LONG_QUESTION = `${PARAGRAPH}\n\n`.repeat(7);

const OPTIONS = Array.from({ length: 10 }, (_, i) => ({
  title: `Adopt the ${String(i + 1)}th call site's reading`,
  description: "Keeps that surface's wording and rewrites the other two to match it.",
}));

/** The agent's own prose question, the card the clamp and the ceiling serve. */
function proseAsk(chatID: string, question: string): void {
  pushDecision({
    kind: "user_input",
    chatID,
    requestID: 40,
    payload: { request_id: 40, question },
    submit: vi.fn(),
  });
}

function longAsk(chatID: string): void {
  proseAsk(chatID, LONG_QUESTION);
}

function question(h: HTMLElement = host()): HTMLElement | null {
  return liveCard(h)?.querySelector<HTMLElement>(".dock-ask-question") ?? null;
}

function opener(h: HTMLElement = host()): HTMLButtonElement | null {
  return liveCard(h)?.querySelector<HTMLButtonElement>(".dock-ask-more") ?? null;
}

describe("a question longer than the card", () => {
  it("clamps it and offers the opener", () => {
    longAsk("c1");
    expect(question()?.hasAttribute("data-clamped")).toBe(true);
    expect(opener()?.hidden).toBe(false);
    expect(opener()?.textContent).toBe("Show more");
  });

  it("keeps the whole question in the DOM, so opening it reveals rather than refetches", () => {
    longAsk("c1");
    expect(question()?.textContent).toBe(LONG_QUESTION);

    opener()?.click();
    expect(question()?.hasAttribute("data-clamped")).toBe(false);
    expect(opener()?.textContent).toBe("Show less");
  });

  it("leaves a SHORT question unclamped, so the opener is not permanent furniture", () => {
    proseAsk("c1", "Ship it?");
    expect(opener()?.hidden).toBe(true);
  });

  // The observer holds targets strongly and its zero-size callback may never arrive, so only the explicit release drops a
  // leaving card. A delta, not a count: every mounted dock's effect stays live and clamps.
  it("opens on one press after the card was off the page", () => {
    longAsk("c1");
    setActive("c2");
    settleMotion();
    setActive("c1");
    const more = liveCard()?.querySelector<HTMLButtonElement>(".dock-ask-more");
    more?.click();
    expect(more?.getAttribute("aria-expanded")).toBe("true");
  });

  it("releases the clamp when the card leaves", () => {
    const before = clampObservationCount();
    longAsk("c1");
    expect(clampObservationCount()).toBeGreaterThan(before);

    dropDecisions("c1");
    settleMotion();
    expect(clampObservationCount()).toBe(before);
  });
});

// Measured against the assembled cascade: whether the answer row survives both bounds is a layout fact.

describe("the card's ceiling keeps the answer row on screen", () => {
  let style: HTMLStyleElement;
  let disarm: HTMLStyleElement;

  beforeAll(() => {
    style = mountAppCSS();
    // Disarms the phase transition and entry animation, which otherwise make the first rect read a transition frame.
    // Mounted after `mountAppCSS` so it wins the equal-specificity tie.
    disarm = document.createElement("style");
    disarm.textContent =
      ".decision-dock { transition: none } .decision-dock > .dock-card { animation: none }";
    document.head.appendChild(disarm);
  });

  afterAll(() => {
    style.remove();
    disarm.remove();
  });

  /** The reported phone width: at 1280px the same question is four lines and overflows nothing. */
  function boundedHost(): HTMLElement {
    const frame = document.createElement("div");
    frame.style.width = "390px";
    const el = document.createElement("div");
    el.className = "decision-dock hidden";
    frame.appendChild(el);
    document.body.appendChild(frame);
    mountDecisionDock(el);
    return el;
  }

  interface Parts {
    readonly card: HTMLElement;
    readonly body: HTMLElement;
    readonly actions: HTMLElement;
  }

  function openCard(): Parts {
    const h = boundedHost();
    longAsk("c1");
    opener(h)?.click();
    // Show more slides open; the ceiling is a property of the opened card, so read it settled.
    for (const a of document.getAnimations()) {
      a.finish();
    }
    const card = liveCard(h);
    const body = card?.querySelector<HTMLElement>(".dock-ask-body");
    const actions = card?.querySelector<HTMLElement>(".dock-ask-actions");
    if (
      card === null ||
      card === undefined ||
      body === null ||
      body === undefined ||
      actions === null ||
      actions === undefined
    ) {
      throw new Error("no card");
    }
    return { card, body, actions };
  }

  // Premise: a shorter fixture, or one the region could contain, would pass with the bound deleted.
  it("the fixture is the reported length and overflows the region", () => {
    expect(LONG_QUESTION.length).toBeGreaterThan(2000);
    const { body } = openCard();
    expect(body.scrollHeight).toBeGreaterThan(400);
  });

  it("does not grow the card to fit the question", () => {
    const { card, body } = openCard();
    const max = Number.parseFloat(getComputedStyle(card).maxBlockSize);
    expect(Number.isFinite(max)).toBe(true);
    expect(card.getBoundingClientRect().height).toBeLessThanOrEqual(max + 1);
    // The box is shorter than its prose, so the bar cannot grow past the view.
    expect(card.getBoundingClientRect().height).toBeLessThan(body.scrollHeight);
  });

  it("never pushes the answer row out of the card", () => {
    const { card, actions } = openCard();
    expect(actions.getBoundingClientRect().bottom).toBeLessThanOrEqual(
      card.getBoundingClientRect().bottom + 1,
    );
  });

  // Two capped regions whose caps exceed the card's ceiling, so both must shrink for Skip to stay in the box.
  it("shrinks both regions rather than pushing Skip out", () => {
    const h = boundedHost();
    pushDecision({
      kind: "user_input",
      chatID: "c1",
      requestID: 9,
      payload: {
        request_id: 9,
        question: LONG_QUESTION,
        options: OPTIONS,
      },
      submit: vi.fn(),
    });
    const card = liveCard(h);
    const actions = card?.querySelector<HTMLElement>(".dock-ask-actions");
    const options = card?.querySelector<HTMLElement>(".user-input-options");
    if (
      card === null ||
      card === undefined ||
      actions === null ||
      actions === undefined ||
      options === null ||
      options === undefined
    ) {
      throw new Error("no card");
    }

    expect(options.scrollHeight).toBeGreaterThan(options.clientHeight);
    expect(actions.getBoundingClientRect().bottom).toBeLessThanOrEqual(
      card.getBoundingClientRect().bottom + 1,
    );

    // A textarea is a scroll container with an automatic minimum size of 0, so a hit test reads "can still type". Scrolled
    // into view first: `elementFromPoint` answers null outside the viewport, and two cards stack here.
    const box = card.querySelector<HTMLTextAreaElement>(".dock-ask-text");
    if (box === null) {
      throw new Error("no answer box");
    }
    card.scrollIntoView({ block: "center" });
    const r = box.getBoundingClientRect();
    expect(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)).toBe(box);
  });

  it("gives the question a real scroller rather than clipping it", () => {
    const { body } = openCard();
    expect(getComputedStyle(body).overflowY).toBe("auto");
    expect(body.scrollHeight).toBeGreaterThan(body.clientHeight);
  });
});

// The stylesheet as source (the page links none). See __test-helpers__/css-rules.ts.

describe("26-dock.css carries the phases the module names", () => {
  const dock = loadCSS("26-dock.css");

  it("declares the enter, exit and advance rules", () => {
    expect(
      /height var\(--dur-standard\)/.test(ruleContaining(dock, ".decision-dock", "top").body),
    ).toBe(true);
    expect(
      /animation: vk-slide-up/.test(
        ruleContaining(dock, '.decision-dock[data-dock-phase="entering"] > .dock-card').body,
      ),
    ).toBe(true);
    expect(
      /height var\(--dock-exit-dur\)/.test(
        ruleContaining(dock, '.decision-dock[data-dock-phase="leaving"]').body,
      ),
    ).toBe(true);
    expect(
      /height var\(--dur-exit\)/.test(
        ruleContaining(dock, '.decision-dock[data-dock-phase="advancing"]').body,
      ),
    ).toBe(true);
  });

  it("does not make the exit a display toggle", () => {
    // `.hidden` is an unlayered `display: none !important` that beats any animated rule, so the phase attribute carries
    // the motion and the class lands after.
    const leaving = ruleContaining(dock, '.decision-dock[data-dock-phase="leaving"]');
    expect(/display:/.test(leaving.body)).toBe(false);
  });

  it("takes the outgoing card out of flow only for the advance", () => {
    // In flow for the exit, so a shrinking box clips it; out of flow for the advance, so the two cards overlap.
    expect(/position:/.test(ruleContaining(dock, ".dock-outgoing").body)).toBe(false);
    expect(
      /position: absolute/.test(
        ruleContaining(dock, '.decision-dock[data-dock-phase="advancing"] > .dock-outgoing').body,
      ),
    ).toBe(true);
  });

  it("offsets the two advance halves in opposite directions", () => {
    expect(/translate: var\(--dock-shift\) 0/.test(dock)).toBe(true);
    expect(/translate: calc\(-1 \* var\(--dock-shift\)\) 0/.test(dock)).toBe(true);
  });

  it("is disarmed under reduced motion, which the global duration sweep cannot do", () => {
    // A zeroed animation runs to completion, and the sweep does not reach the module's inline pixel height.
    const a11y = loadCSS("40-a11y.css");
    expect(
      /transition: none/.test(
        ruleContaining(a11y, ".decision-dock[data-dock-phase]", "prefers-reduced-motion").body,
      ),
    ).toBe(true);
    expect(
      /display: none/.test(ruleContaining(a11y, ".dock-outgoing", "prefers-reduced-motion").body),
    ).toBe(true);
  });

  // The disarm must beat a live phase: a bare `.decision-dock` (0,1,0) loses to every phase rule (0,2,0), and a body
  // assertion cannot see that, so the cascade facts are pinned.
  it("spells the reduced-motion disarm specifically enough to beat a live phase", () => {
    const a11y = loadCSS("40-a11y.css");
    const disarm = ruleContaining(
      a11y,
      ".decision-dock[data-dock-phase]",
      "prefers-reduced-motion",
    ).selector;
    expect(disarm).toMatch(/\.decision-dock\[data-dock-phase/u);
  });

  it("keeps 40-a11y.css after 26-dock.css, which is what breaks the specificity tie", () => {
    // Both files are unlayered and the disarm ties at (0,2,0), so the MANIFEST order decides; swapping them re-arms motion.
    const order = cssManifest.split("\n").map((l) => l.trim());
    expect(order.indexOf("40-a11y.css")).toBeGreaterThan(order.indexOf("26-dock.css"));
  });
});

describe("the cleanup timer and the stylesheet agree on every duration", () => {
  // One timer per host is the only cleanup (no transitionend listener), so this number is duplicated with the CSS and a
  // one-sided retune must fail here.
  const dock = loadCSS("26-dock.css");

  function tokenMs(name: string): number {
    for (const file of ["26-dock.css", "01-tokens.css"]) {
      const hit = new RegExp(`\\${name}:\\s*([0-9.]+)s`).exec(loadCSS(file));
      if (hit?.[1] !== undefined) {
        return Number(hit[1]) * 1000;
      }
    }
    throw new Error(`no time token ${name}`);
  }

  function heightToken(body: string): string {
    const hit = /height (var\((--[a-z-]+)\))/.exec(body);
    expect(hit?.[2], `no height transition token in ${body}`).toBeDefined();
    return hit?.[2] ?? "";
  }

  it("matches DOCK_PHASE_MS to the transition each phase actually runs", () => {
    const pairs: [keyof typeof DOCK_PHASE_MS, string][] = [
      ["entering", heightToken(ruleContaining(dock, ".decision-dock", "top").body)],
      [
        "leaving",
        heightToken(ruleContaining(dock, '.decision-dock[data-dock-phase="leaving"]').body),
      ],
      [
        "advancing",
        heightToken(ruleContaining(dock, '.decision-dock[data-dock-phase="advancing"]').body),
      ],
    ];
    for (const [phase, token] of pairs) {
      expect(DOCK_PHASE_MS[phase], `${phase} vs ${token}`).toBe(tokenMs(token));
    }
  });

  it("keeps the enter and exit inside the bands the requirement names", () => {
    expect(DOCK_PHASE_MS.entering).toBeGreaterThanOrEqual(180);
    expect(DOCK_PHASE_MS.entering).toBeLessThanOrEqual(220);
    expect(DOCK_PHASE_MS.leaving).toBeGreaterThanOrEqual(110);
    expect(DOCK_PHASE_MS.leaving).toBeLessThanOrEqual(140);
    // The exit is faster: the tray must be gone before the reader reaches the box beneath it.
    expect(DOCK_PHASE_MS.leaving).toBeLessThan(DOCK_PHASE_MS.entering);
  });
});

// A permission request is a dock region, not a dialog: the reader must be able to
// leave it for the transcript the decision is about and come back, so nothing around
// the card is modal and Tab off its last control leaves the dock.
describe("the dock is not modal", () => {
  it("puts the permission card inside no dialog and no aria-modal region", () => {
    expect.assertions(3);
    pushPerm("c1", 1);
    const card = liveCard();
    expect(card).not.toBeNull();
    expect(card?.closest("dialog")).toBeNull();
    expect(card?.closest('[aria-modal="true"]')).toBeNull();
  });

  it("lets Tab move focus from the card's last control out of the dock", async () => {
    expect.assertions(2);
    const outside = document.createElement("button");
    outside.textContent = "outside";
    document.body.append(outside);
    pushPerm("c1", 1);
    const controls = [...(liveCard()?.querySelectorAll<HTMLButtonElement>("button") ?? [])];
    const last = controls.at(-1);
    expect(last).toBeDefined();
    last?.focus();
    await userEvent.tab();
    expect(document.activeElement).toBe(outside);
  });
});

describe("a turn's end", () => {
  it("dropTurnDecisions keeps an app view's elicitation", () => {
    for (const [requestID, fromAppView] of [
      [1, false],
      [2, true],
    ] as const) {
      pushDecision({
        kind: "elicitation",
        chatID: "c2",
        runID: "",
        requestID,
        payload: {
          request_id: requestID,
          mode: "form",
          message: "Pick",
          from_app_view: fromAppView,
        },
        submit: vi.fn(),
      });
    }

    dropTurnDecisions("c2");

    // The card's calls own the app view's ask, so only its `decision_settled` retires it.
    expect(collapseSettledDecision("c2", "elicitation", 1, "moot")).toBeUndefined();
    expect(collapseSettledDecision("c2", "elicitation", 2, "moot")).toBe("");
  });
});
