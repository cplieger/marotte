// The `connected` handshake and its thinking reconcile, the BUS_RECONCILE body, the connect-hook
// snapshots, page resume and mode_changed. The REAL store: liveness is the LOG, so a running turn
// is opened and a settled chat carries `last_turn_outcome`. store-load.ts and tabs.ts stay mocked.

import { vi, describe, it, expect, beforeEach, afterEach } from "vitest";
// First: the run store links the bus (its live-runs mirror), whose mock factory below reads this
// helper while the imports after it are still evaluating.
import { fireSSE, createBusMock } from "./__test-helpers__/sse-capture.js";
import {
  setSessions,
  setActive,
  get,
  upsertHeader,
  setThinking,
  appendEntry,
  defaultUsage,
  isThinking,
  openTurn,
  recordSteerQueued,
  steerCount,
  tabStatusFor,
  transcriptStale,
} from "../store.js";
import { observeStamp, _resetForTest as resetVersions } from "../subject-versions.js";
import {
  additionalDirectories,
  workspaceRoot,
  _resetForTest as resetWorkspace,
  setWorkspaceRoot,
} from "../workspace.js";
import { settingsPayload } from "../__test-helpers__/settings.js";
import { IDLE_RUN } from "../run-order.js";
import { isLive, owed, stamp, _resetForTest as resetLiveness } from "../turn-liveness.js";
import { nextRev } from "../__test-helpers__/liveness.js";
import { liveRunsForChat, registerLiveRunObserver, runChatID } from "../run-store.js";
import { nextRunsVersion } from "../__test-helpers__/live-runs.js";
import type { Session } from "../types.js";
import type { Entry, RunAsk, RunAsksPayload, SteerQueuedPayload } from "../wire/types.gen.js";
import { _resetRunAsksForTest, runAskPosition, runAsksOf } from "../run-asks.js";
import { pushTargetTag, runAskTarget } from "../push-subject.js";
// The two modules the factories below spread rather than replace. Type-only, so neither
// adds a runtime edge the `vi.mock` would have to reach around.
import type * as RunStore from "../run-store.js";
import type * as ApiClient from "../api-client.js";

vi.mock("../store-load.js", () => ({
  loadList: (signal?: AbortSignal) => mockLoadList(signal),
  loadMessages: mockLoadMessages,
  rereadLiveness: mockReread,
  scheduleListRetry: () => mockScheduleListRetry(),
}));
const mockReread = vi.fn((_id: string) => Promise.resolve(true));
const mockLoadList = vi.fn((_signal?: AbortSignal) => Promise.resolve(true));
const mockLoadMessages = vi.fn((_id: string) => Promise.resolve(true));
// A spy, because the LADDER is store-load.test.ts's subject (it owns the reach gate, the delays and
// the bound); what this file owns is that the door consults it and only on a failure.
const mockScheduleListRetry = vi.fn();

const mockCloseTab = vi.fn();
const mockHasTab = vi.fn(() => true);
// The gate itself is tabs.test.ts's subject; what this file owns is that the gap and the resume
// reach it, once, and after the epoch bump.
const mockRefreshActiveView = vi.fn();
vi.mock("../tabs.js", () => ({
  // Undefined: present only so real-ESM linking succeeds.
  activateTab: undefined,
  // navigate.js's `openSpec` (the spec tab's door) imports these three beside
  // `activateTab` and the `tabIdFor` below, and Browser Mode links for real, so
  // one missing name fails this whole file's import.
  openTab: undefined,
  parentChatRef: undefined,
  setTabParent: undefined,
  getActiveTabId: undefined,
  getActiveTabKind: undefined,
  getActiveTabRoute: undefined,
  openEditorView: undefined,
  setGitTab: undefined,
  setSettingsTab: undefined,
  setTabDirty: undefined,
  openGitView: undefined,
  openSettingsView: undefined,
  closeTab: mockCloseTab,
  hasTab: mockHasTab,
  refreshActiveView: mockRefreshActiveView,
  // No-ops, not undefined: the gap handler (via turn-teardown.ts) CALLS both once per session.
  tabIdFor: vi.fn(() => ""),
  setTabStatus: vi.fn(),
}));

vi.mock("../settings.js", () => ({
  syncSettings: vi.fn(() => Promise.resolve({})),
  // The settings_updated handler adopts the payload's theme, which is what
  // makes a theme chosen on another device land here live.
  adoptThemeFromSettings: vi.fn(),
  // …and re-seeds the General panel's own controls, which is the same thing for
  // retention, the agent capabilities and the debug level.
  applyGeneralPanel: vi.fn(),
  loadDefaultModel: vi.fn(),
}));
vi.mock("../permissions-ui.js", () => ({ applyPermissionsPanel: vi.fn() }));
vi.mock("../session-context.js", () => ({
  restoreEffortDefaults: vi.fn(),
}));
vi.mock("../status.js", () => ({
  // Present-but-undefined, for the reason above.
  updateContextBar: undefined,
}));
vi.mock("../retention.js", () => ({ adoptRetention: vi.fn() }));

// A call count is the assertion: the catalog rides no frame, so a gap is the only signal that it
// may have changed during the outage.
const mockFetchCatalog = vi.fn(() => Promise.resolve());
const mockRereadRefusedCatalog = vi.fn();
vi.mock("../session-catalog.js", () => ({
  fetchCatalog: mockFetchCatalog,
  rereadRefusedCatalog: mockRereadRefusedCatalog,
}));
const { mockRereadUnavailableSteps } = vi.hoisted(() => ({ mockRereadUnavailableSteps: vi.fn() }));
vi.mock("../run-step-transcript.js", () => ({
  rereadUnavailableSteps: mockRereadUnavailableSteps,
}));

// The engine banner's store is a boundary: the event and the gap hand it the status, and it paints.
const { mockAdoptEngineStatus, mockReconcileEngineStatus } = vi.hoisted(() => ({
  mockAdoptEngineStatus: vi.fn(),
  mockReconcileEngineStatus: vi.fn(() => Promise.resolve()),
}));
vi.mock("../engine-status.js", () => ({
  adoptEngineStatus: mockAdoptEngineStatus,
  reconcileEngineStatus: mockReconcileEngineStatus,
}));

// PARTIAL: the two run re-reads are spies, so a read the reconcile or the engine's return issues (or
// must not) is observable, while `adoptConnectRuns` is REAL, since the state it seeds is what the
// connect door owns. `vi.hoisted` for the api-client pair's reason below.
const { mockRereadHeldRuns, mockRereadUnansweredRuns } = vi.hoisted(() => ({
  mockRereadHeldRuns: vi.fn(),
  mockRereadUnansweredRuns: vi.fn(),
}));
vi.mock("../run-store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof RunStore>()),
  rereadHeldRuns: mockRereadHeldRuns,
  rereadUnansweredRuns: mockRereadUnansweredRuns,
}));

// Replaced so a per-run read is OBSERVABLE (the connect adoption issues none, the fallback one).
// `vi.hoisted`: the static run-store import resolves this factory during linking, before plain consts.
const { mockApiGet, mockApiGetTyped } = vi.hoisted(() => ({
  mockApiGet: vi.fn(),
  mockApiGetTyped: vi.fn(),
}));
vi.mock("../api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGet: mockApiGet,
  apiGetTyped: mockApiGetTyped,
}));

// The rail is a boundary this test has no business driving: it FETCHES the session-wide
// turn index, and turn-rail.ts also pulls in scroll.ts, whose module-level initialisation
// demands a real #messages scroller. `invalidateTurnRails` is what the gap door calls.
const mockRefreshTurnRail = vi.fn(() => Promise.resolve());
const mockInvalidateTurnRails = vi.fn();
vi.mock("../turn-rail.js", () => ({
  refreshTurnRail: mockRefreshTurnRail,
  invalidateTurnRails: mockInvalidateTurnRails,
  pointTurnRail: vi.fn(),
  mountTurnRail: undefined,
  resetTurnRail: undefined,
}));

// `decodeEnvelope` and `dispatch` are REAL: pending_snapshot's job is pushing each item through
// that door.
import type * as Bus from "../bus.js";
import { stated, type LivenessSeed } from "../__test-helpers__/model.js";
const busHandlers = new Map<string, (...args: unknown[]) => void>();
const dispatched: unknown[] = [];
vi.mock("../bus.js", async (importOriginal) => {
  const real = await importOriginal<typeof Bus>();
  return createBusMock({
    // Undefined: present only so real-ESM linking succeeds.
    emitBus: undefined,
    lookupSSEDecoder: real.lookupSSEDecoder,
    decodeEnvelope: real.decodeEnvelope,
    dispatch: vi.fn((evt: unknown) => {
      dispatched.push(evt);
      // The one item whose handler this file loads: the run handlers' `run_asks`, so a snapshot's
      // run items reach the real store.
      const e = evt as { type: string; chat_id?: string; payload: unknown };
      if (e.type === "run_asks") {
        fireSSE(e.type, e.chat_id ?? "", e.payload);
      }
    }),
    onBus: vi.fn((event: string, handler: (...args: unknown[]) => void) => {
      busHandlers.set(event, handler);
    }),
    BUS_RECONCILE: "transport:reconcile",
    BUS_FRAME_GAP: "transport:gap",
    BUS_PAGE_RESUMED: "page:resumed",
    BUS_ENGINE_READY: "engine:ready",
  });
});

// The run handlers' tab-dot tracking reaches the tab strip, and their card verbs the send path,
// neither of which this file drives.
vi.mock("../run-dots.js", () => ({ trackRun: vi.fn() }));
vi.mock("../submit.js", () => ({
  forgetDeletedChat: vi.fn(),
  submitPrompt: vi.fn(),
  submitLabelled: vi.fn(),
}));

// Import after mocks so system.ts registers its handlers against the bus mock.
await import("./system.js");
await import("./run.js");

function makeSession(id: string, over: Partial<Session> & LivenessSeed = {}): Session {
  return stated(
    {
      id,
      name: "seeded",
      model: "",
      acp_session_id: "",
      current_mode_id: "",
      usage: defaultUsage(),
      turns: new Map(),
      turn_order: [],
      turn_count: 0,
      has_more: false,
      working_label: "Thinking",
      ...over,
    },
    over,
  );
}

function stepAsk(workflowID: string, over: Partial<RunAsk> = {}): RunAsk {
  return {
    ask_id: `${workflowID}:ask`,
    node_id: "review",
    node_path: [workflowID, "review"],
    step_session_id: `${workflowID}-sess`,
    agent_name: "reviewer",
    text: "Ship it?",
    text_source: "asked",
    ...over,
  };
}

let askSeq = 0;

function runAsksFrame(
  workflowID: string,
  asks: RunAsk[],
  chatID = "c-launcher",
  over: Partial<RunAsksPayload> = {},
): RunAsksPayload {
  askSeq++;
  return {
    workflow_id: workflowID,
    chat_id: chatID,
    epoch: "e1",
    seq: askSeq,
    reachable: true,
    asks,
    ...over,
  };
}

/** The tag a step question's banner carries, as the server's subject names it. */
function askTag(workflowID: string, a: RunAsk): string {
  return pushTargetTag(runAskTarget(runAskPosition(workflowID, a)));
}

function steerRow(id: string): SteerQueuedPayload {
  return { steer_id: id, text: "t", origin: "user", state: "queued" };
}

/** Open a turn in `chatID`'s resident log. LIVENESS IS THE LOG, so this is how a case
 *  says "this chat has a turn of its own running" — there is no marker to set. */
function openTurnOn(chatID: string, turnID = "t1"): void {
  const open: Entry = {
    id: `${turnID}-open`,
    turn: turnID,
    kind: "turn_open",
    seq: 0,
    ts: 1,
    payload: { source: "prompt", n: 1 },
  };
  openTurn(chatID, open);
}

function steerEntryOn(chatID: string, steerID: string, text: string, turnID = "t1"): void {
  appendEntry(chatID, {
    id: steerID,
    turn: turnID,
    kind: "steer",
    seq: 1,
    ts: 2,
    payload: { text, origin: "user", state: "read" },
  });
}

function entryIDs(chatID: string, turnID = "t1"): string[] {
  return (get(chatID)?.turns.get(turnID)?.entries ?? []).map((e) => e.id);
}

function fireReconcile(cause = "full:hello"): AbortSignal {
  const signal = new AbortController().signal;
  busHandlers.get("transport:reconcile")?.({ cause, signal });
  return signal;
}

function fireGap(at = stamp()): void {
  busHandlers.get("transport:gap")?.({ at });
}

function handshakeBusy(id: string): boolean {
  return isLive(id);
}

function fireResume(): void {
  busHandlers.get("page:resumed")?.(undefined);
}

beforeEach(() => {
  vi.clearAllMocks();
  mockLoadList.mockReturnValue(Promise.resolve(true));
  mockLoadMessages.mockReturnValue(Promise.resolve(true));
  // `mockReset` is on, so an implementation set at construction is gone by now. A null
  // answer is what a 404 gives, and what the real decoders' callers already handle.
  mockApiGet.mockResolvedValue(null);
  mockApiGetTyped.mockResolvedValue(null);
  dispatched.length = 0;
  _resetRunAsksForTest();
  setSessions([]);
  resetWorkspace();
  resetVersions();
  resetLiveness();
});

// The handshake alone states the workspace root (workspace.ts needs it for relative paths);
// recorded here because transport.ts's hook skips a page's first connection.
describe("connected handshake", () => {
  it("records the workspace root", () => {
    expect.assertions(1);
    fireSSE("connected", "", {
      workspace: "/workspace",
      floor: 1,
      head: 9,
      build: "",
      busy_rev: nextRev(),
    });
    expect(workspaceRoot()).toBe("/workspace");
  });

  it("ignores a handshake that carries no workspace", () => {
    // An older server, or a frame that lost the field: leaving the root unknown
    // makes the file request fail as it did before rather than being rewritten.
    expect.assertions(1);
    fireSSE("connected", "", { floor: 1, head: 9, build: "", busy_rev: nextRev() });
    expect(workspaceRoot()).toBe("");
  });

  it("ignores an empty workspace rather than recording it as the root", () => {
    expect.assertions(1);
    setWorkspaceRoot("/workspace");
    fireSSE("connected", "", { workspace: "", floor: 1, head: 9, build: "", busy_rev: nextRev() });
    expect(workspaceRoot()).toBe("/workspace");
  });

  it("ignores a non-string workspace", () => {
    expect.assertions(1);
    fireSSE("connected", "", { workspace: 42, floor: 1, head: 9, build: "", busy_rev: nextRev() });
    expect(workspaceRoot()).toBe("");
  });
});

// The handshake's two NEGATIVE statements: `busy` alone retracts the `thinking` of a turn
// that died with the previous process. Each is guarded by its STATED flag, since a scoped, capped
// or withheld list looks complete.

/** A `connected` frame; `busy_chats` names the busy rows, each stated at the handshake's revision. The two flags
 *  default TRUE here, which is the opposite of the wire default, so each case names the withholding it is about. */
function fireConnected(over: Record<string, unknown> = {}): void {
  const { busy_chats: names, ...rest } = over as { busy_chats?: string[] };
  const busyRev = nextRev();
  fireSSE("connected", "", {
    busy: (names ?? []).map((chat) => ({ chat, live: true, live_rev: busyRev })),
    busy_rev: busyRev,
    floor: 1,
    head: 9,
    busy_stated: true,
    live_runs_stated: true,
    live_runs: [],
    live_runs_version: nextRunsVersion(),
    build: "",
    ...rest,
  });
}

describe("the connect handshake retracts a thinking the server does not confirm", () => {
  it("retracts a thinking chat the busy set does not name", () => {
    setSessions([makeSession("a", { thinking: true }), makeSession("b", { thinking: true })]);
    fireConnected({ busy_chats: ["b"] });
    expect(isThinking("a"), "unconfirmed").toBe(false);
    expect(isThinking("b"), "the server says this one is busy").toBe(true);
  });

  it("retracts nothing when the set is not STATED, and still adopts the runs", () => {
    // A filtered or over-cap connect says nothing about omitted chats. The runs are OUTSIDE that gate:
    // the inventory is workspace-global with its own flag.
    setSessions([makeSession("a", { thinking: true })]);
    fireConnected({
      busy_stated: false,
      busy_chats: [],
      live_runs: [{ workflow_id: "wf-1", chat_id: "a", executing: true }],
    });
    expect(isThinking("a"), "no statement, no retraction").toBe(true);
    expect(
      liveRunsForChat("a").some((r) => r.executing),
      "the inventory landed anyway",
    ).toBe(true);
  });

  it("touches the retracted chat's own log not at all", () => {
    // NARROW: `busy_chats` omits a chat whose only open turn is a workflow STEP, so this clears
    // `thinking` only: no entry, no closed turn, no dropped window.
    setSessions([makeSession("a", { thinking: true })]);
    openTurnOn("a");
    fireConnected({ busy_chats: [] });
    expect(isThinking("a")).toBe(false);
    expect(entryIDs("a"), "still the only copy of the reply").toEqual(["t1-open"]);
    expect(get("a")?.turns.get("t1")?.closeAt, "and the turn is still open").toBeUndefined();
  });
});

describe("the connect handshake adopts a thinking the server DOES confirm", () => {
  it("adopts a busy chat this client has no latch for", () => {
    // `thinking` is latched from streamed frames alone and a page load replays none, so
    // without this the composer offers Send over a live turn until the agent's next delta.
    setSessions([makeSession("a"), makeSession("b")]);
    fireConnected({ busy_chats: ["a"] });
    expect(isThinking("a"), "the server says this turn is in flight").toBe(true);
    expect(isThinking("b"), "not named, so nothing to adopt").toBe(false);
  });

  it("states busy over an older idle page for the chat it adopts", () => {
    setSessions([makeSession("a", { turn_open: false, last_turn_outcome: "completed" })]);
    fireConnected({ busy_chats: ["a"] });
    expect(isThinking("a")).toBe(true);
    expect(isLive("a"), "the handshake's revision is above the seeded page's").toBe(true);
  });

  it("reaches the composer, and the dot reads the same statement the Bot row does", () => {
    setSessions([makeSession("a", { last_turn_outcome: "completed" })]);
    fireConnected({ busy_chats: ["a"] });
    expect(isThinking("a"), "the composer offers Cancel").toBe(true);
    expect(tabStatusFor(get("a")), "the handshake states the turn busy").toBe("working");
  });

  it("adopts nothing when the set is not STATED", () => {
    // A withheld list is withheld WHOLE, so it names no chat: adopting from one would
    // latch nothing while reading as a complete answer.
    setSessions([makeSession("a")]);
    fireConnected({ busy_stated: false, busy_chats: [] });
    expect(isThinking("a")).toBe(false);
  });

  it("leaves an already-thinking chat's retained status alone", () => {
    // On the TRANSITION only, like `latchThinking`: `setThinking(true)` clears carriers, and a live
    // turn's retained `waiting_on_user` must survive a reconnect.
    setSessions([makeSession("a", { thinking: true, agent_status: "waiting_on_user" })]);
    fireConnected({ busy_chats: ["a"] });
    expect(isThinking("a")).toBe(true);
    expect(get("a")?.agent_status, "somebody still owes this agent an answer").toBe(
      "waiting_on_user",
    );
  });
});

describe("what the handshake says of a chat's own turn", () => {
  it("holds a busy chat the store does not hold yet, for the row it gets later", () => {
    setSessions([]);
    fireConnected({ busy_chats: ["b1"] });
    upsertHeader({
      id: "b1",
      name: "b1",
      run: IDLE_RUN,
      usage: defaultUsage(),
      turn_count: 1,
      created_at: 0,
      updated_at: 0,
    });
    expect(handshakeBusy("b1")).toBe(true);
  });

  it("replaces every fact on a newer stated handshake", () => {
    fireConnected({ busy_chats: ["b1"] });
    fireConnected({ busy_chats: ["b2"] });
    expect(handshakeBusy("b1")).toBe(false);
    expect(handshakeBusy("b2")).toBe(true);
  });

  it("keeps the facts through an unstated handshake, which is no evidence", () => {
    fireConnected({ busy_chats: ["b1"] });
    fireConnected({ busy_stated: false, busy_chats: [] });
    expect(handshakeBusy("b1")).toBe(true);
  });

  // A gap owes every chat a restatement.
  describe("what a gap owes", () => {
    it("re-reads no page at an unstated handshake no gap preceded, as at boot", () => {
      setSessions([makeSession("b-new")]);
      fireConnected({ busy_stated: false, busy_chats: [] });
      expect(mockReread).not.toHaveBeenCalled();
    });

    it("re-reads each owed row's page, Bot or not, when the handshake after the gap states nothing", () => {
      const bot = {
        state: "active" as const,
        idle_minutes: 0,
        rules: 0,
        rules_version: 0,
        spec_version: 0,
      };
      setSessions([makeSession("b-gone", { bot }), makeSession("c-plain")]);
      fireConnected({ busy_chats: ["b-gone", "c-plain"] });
      fireGap();
      fireConnected({ busy_stated: false, busy_chats: [] });
      expect(mockReread.mock.calls.map((c) => c[0]).sort()).toEqual(["b-gone", "c-plain"]);
      expect(mockLoadMessages, "the restating read has its own slot").not.toHaveBeenCalled();
    });

    it("re-reads an owed chat that had no row when its row is inserted", () => {
      setSessions([]);
      fireConnected({ busy_chats: ["b1"] });
      fireGap();
      fireConnected({ busy_stated: false, busy_chats: [] });
      expect(mockReread).not.toHaveBeenCalled();
      upsertHeader({
        id: "b1",
        name: "b1",
        run: IDLE_RUN,
        usage: defaultUsage(),
        turn_count: 1,
        created_at: 0,
        updated_at: 0,
      });
      expect(mockReread.mock.calls.map((c) => c[0])).toEqual(["b1"]);
    });

    it("owes every chat at a gap, and a stated handshake after it discharges them", () => {
      fireConnected({ busy_chats: ["b1"] });
      fireGap();
      expect(owed("b1")).toBe(true);
      expect(handshakeBusy("b1")).toBe(false);
      fireConnected({ busy_chats: ["b1"] });
      expect(owed("b1")).toBe(false);
      expect(handshakeBusy("b1")).toBe(true);
    });

    it("keeps the connection's own handshake, which follows its gap, through every reconcile", () => {
      fireGap();
      fireConnected({ busy_chats: ["b2"] });
      for (const cause of ["full:hello", "must_refetch", "full:visible", "full:hello"]) {
        fireReconcile(cause);
        expect(handshakeBusy("b2"), cause).toBe(true);
      }
    });

    it("clears a thinking latched before the gap, and keeps one latched after it", () => {
      setSessions([makeSession("a"), makeSession("b")]);
      setThinking("a", true);
      fireGap();
      setThinking("b", true);
      fireReconcile();
      expect(isThinking("a")).toBe(false);
      expect(isThinking("b")).toBe(true);
    });

    it("ignores a thinking stamped before the gap that is written after it", () => {
      setSessions([makeSession("a")]);
      const before = stamp();
      fireGap();
      setThinking("a", true, before);
      expect(isThinking("a")).toBe(false);
    });
  });
});

describe("the connect handshake adopts the live-run inventory off the frame", () => {
  it("seeds the inventory, the chat pairing and the observer", () => {
    // Three seeds per row: without the inventory a live-run chat is evicted, without the pairing the
    // run's tab opens at the strip's end, without the observer the tab keeps its placeholder label.
    const seen: string[] = [];
    registerLiveRunObserver((id) => seen.push(id));
    setSessions([makeSession("a")]);

    fireConnected({ live_runs: [{ workflow_id: "wf-1", chat_id: "a", executing: true }] });

    expect(liveRunsForChat("a")).toEqual([{ id: "wf-1", chat: "a", executing: true }]);
    expect(runChatID("wf-1")).toBe("a");
    expect(seen).toEqual(["wf-1"]);
  });

  it("issues no per-run read of its own", () => {
    // No cause: the mark's floor paints a live run's square from THIS frame, so a per-run `inspect` on
    // every reconnect would be pure cost.
    setSessions([makeSession("a")]);
    fireConnected({ live_runs: [{ workflow_id: "wf-1", chat_id: "a", executing: true }] });
    expect(mockApiGet).not.toHaveBeenCalled();
    expect(mockApiGetTyped).not.toHaveBeenCalled();
  });

  it("falls back to the endpoint when the inventory was WITHHELD", () => {
    // `live_runs_stated: false` means the lease store held more rows than the frame will
    // carry, so the list is withheld rather than truncated, and reading a withheld list as
    // empty would drop every live run.
    setSessions([makeSession("a")]);
    fireConnected({ live_runs_stated: false });
    expect(mockApiGetTyped).toHaveBeenCalledWith("/api/runs/live", expect.any(Function), undefined);
  });

  // A handshake can trail a frame the inventory already applied: its rows were read before it.
  it("changes nothing when its version is below what the inventory holds", () => {
    setSessions([makeSession("a")]);
    fireConnected({ live_runs: [{ workflow_id: "wf-new", chat_id: "a", executing: true }] });
    const held = liveRunsForChat("a");

    fireConnected({ live_runs: [], live_runs_version: "1" });

    expect(liveRunsForChat("a")).toEqual(held);
    expect(held).toEqual([{ id: "wf-new", chat: "a", executing: true }]);
  });
});

describe("BUS_RECONCILE handler", () => {
  it("leaves every thinking latch to the frame gap", () => {
    setSessions([makeSession("a")]);
    setThinking("a", true);
    fireReconcile();
    expect(isThinking("a")).toBe(true);
  });

  it("reloads the header list", () => {
    setSessions([makeSession("a")]);
    fireReconcile();
    expect(mockLoadList).toHaveBeenCalled();
  });

  it("re-reads the default model, which a gap's lost settings_updated would have moved", async () => {
    const { loadDefaultModel } = await import("../settings.js");
    fireReconcile();
    expect(loadDefaultModel).toHaveBeenCalledTimes(1);
  });

  it("arms the bounded retry when that reload failed", async () => {
    // The gap has already dropped every claim this client held, so a failed reload
    // leaves the sidebar on rows it was licensed to drop — and on a stream that stayed
    // up there is no later `connected` to re-read it.
    setSessions([makeSession("a")]);
    mockLoadList.mockReturnValue(Promise.resolve(false));
    fireReconcile();
    await mockLoadList();
    expect(mockScheduleListRetry).toHaveBeenCalledTimes(1);
  });

  it("arms nothing when the reload landed", async () => {
    setSessions([makeSession("a")]);
    fireReconcile();
    await mockLoadList();
    expect(mockScheduleListRetry).not.toHaveBeenCalled();
  });

  // The live-runs mirror re-reads itself on the reconcile (mirror.test.ts), so a read here would be
  // a second one.
  it("leaves the live-runs inventory's re-read to its mirror", () => {
    setSessions([makeSession("a")]);
    fireReconcile();
    expect(mockApiGetTyped.mock.calls.map((c) => c[0])).not.toContain("/api/runs/live");
  });

  // The revalidation that emitted the reconcile already re-read every held run (sse-adapter.test.ts).
  it("a reconcile re-reads no run itself", () => {
    setSessions([makeSession("a")]);
    fireReconcile();

    expect(mockRereadHeldRuns).not.toHaveBeenCalled();
  });

  it("passes the run's signal to the list read and the catalog read", () => {
    setSessions([makeSession("a")]);
    const signal = fireReconcile();
    expect(mockLoadList).toHaveBeenCalledWith(signal);
    expect(mockFetchCatalog).toHaveBeenCalledWith({ signal });
  });

  // The engine_status event fires only on a change, so one lost in the gap would leave a stale banner.
  it("re-reads the engine status under the run's signal", () => {
    setSessions([makeSession("a")]);
    const signal = fireReconcile();
    expect(mockReconcileEngineStatus).toHaveBeenCalledWith(signal);
  });

  it("drops every held turn-rail index, which no stamp certifies", () => {
    setSessions([makeSession("a")]);
    fireReconcile();
    expect(mockInvalidateTurnRails).toHaveBeenCalledTimes(1);
  });

  // The catalog rides no frame and is fetched at boot and login only, so a gap must re-read it.
  it("re-reads the mode/model catalog, which no frame announces", () => {
    setSessions([makeSession("a")]);
    fireReconcile();
    expect(mockFetchCatalog).toHaveBeenCalledTimes(1);
  });

  // A reconcile closes NO tab: membership by set difference over two separate fetches races. It
  // re-reads the tab collection (app.ts → `listTabs`); the coordinator closes deleted chats' tabs.
  it("closes NO tab, whatever the chat list came back holding", async () => {
    expect.assertions(2);
    setSessions([makeSession("s1")]);
    mockHasTab.mockReturnValue(true);

    fireReconcile();
    // Flush the loadList continuation, the one place a close could be dispatched from.
    await mockLoadList();

    expect(mockLoadList).toHaveBeenCalled();
    expect(mockCloseTab).not.toHaveBeenCalled();
  });

  it("does not ask the tab store what is open either", async () => {
    // The other half: with no set to difference against, the handler has no reason
    // to enumerate the strip at all. `getOpenTabIDs` went with the reconcile, so
    // there is nothing left here to reach it with.
    expect.assertions(2);
    setSessions([makeSession("s1")]);
    fireReconcile();
    await mockLoadList();
    expect(mockHasTab).not.toHaveBeenCalled();
    expect(mockCloseTab).not.toHaveBeenCalled();
  });

  // ONE refresh, whatever kind of tab is on screen: the handler asks the projection
  // for the active VIEW instead of the store for the active CHAT, so the git, docs,
  // files, run and editor kinds are healed by the same line the chat kind is.
  it("refreshes the active view exactly once", () => {
    setSessions([makeSession("active-chat")]);
    setActive("active-chat");
    fireReconcile();
    expect(mockRefreshActiveView).toHaveBeenCalledTimes(1);
  });

  // `getActiveId()` (the last chat) and the active TAB diverge, so the store's "active" chat is a
  // BACKGROUND view that heals at its next activation.
  it("refetches no chat window of its own, even one the store still calls active", () => {
    setSessions([makeSession("bg-1"), makeSession("last-viewed"), makeSession("bg-2")]);
    setActive("last-viewed");
    fireReconcile();
    expect(mockLoadMessages).not.toHaveBeenCalled();
    expect(mockRefreshTurnRail).not.toHaveBeenCalledWith("last-viewed");
    expect(mockRefreshActiveView).toHaveBeenCalledTimes(1);
  });

  // Nothing else in this handler reaches the dispatcher, so a resume's whole effect on it
  // is this one call. It forgets NOTHING: the chat kinds are answered by the adapter's
  // digest, and the views whose kind has no subject read stale on their own.
  it("refreshes the active view on a page resume, and forgets no held version", () => {
    const fresh = makeSession("a", { residency: "loaded" });
    setSessions([fresh]);
    observeStamp({ kind: "chat", ref: "a", version: "1" });
    fireResume();
    expect(mockRefreshActiveView).toHaveBeenCalledTimes(1);
    expect(transcriptStale(get("a")!)).toBe(false);
  });

  // The stream clears held versions before this body runs, and the hello's snapshot frames replace
  // the dock sets, so clearing them here would race those frames.
  it("leaves the decision dock and the steers to the snapshot frames", async () => {
    const { pushDecision, hasPendingDecision, _resetForTest } = await import("../decision-dock.js");
    _resetForTest();
    setSessions([makeSession("a")]);
    pushDecision({
      kind: "permission",
      chatID: "a",
      runID: "",
      requestID: 1,
      payload: { request_id: 1, title: "run a command", options: [] } as never,
      submit: vi.fn(),
    });
    recordSteerQueued("a", { id: "steer-a", text: "one", origin: "user" });

    fireReconcile();

    expect(hasPendingDecision("a")).toBe(true);
    expect(steerCount("a")).toBe(1);
  });

  it("clears this client's own memory and owes the server's statements a restatement", () => {
    // A gap asserts nothing about outcomes (the server's `last_turn_outcome`); a page's `live` is kept but owed, so
    // the dot reads idle until a handshake or a page read after the gap restates it.
    setSessions([
      makeSession("a", { thinking: true, last_turn_outcome: "completed" }),
      makeSession("b", { thinking: true, turn_open: true }),
    ]);

    fireGap();

    expect(isThinking("a"), "this client's memory of a stream, gone").toBe(false);
    expect(get("a")?.last_turn_outcome, "the server's verdict, untouched").toBe("completed");
    expect(owed("b"), "the page's busy is owed a restatement").toBe(true);
    expect(isLive("b"), "so it reads idle until then").toBe(false);
  });
});

// The connect hook's pending set: WHOLE, possibly empty, replaced atomically; each item
// re-dispatches through the real envelope door and handler.

describe("pending_snapshot handler", () => {
  it("drops every unanswered ask, because the snapshot carries every live one", async () => {
    // An ask whose answering frame this client never saw (answered on another device
    // while this one was away) leaves no frame behind; only the whole current set takes
    // it off the screen.
    const { pushDecision, hasPendingDecision, _resetForTest } = await import("../decision-dock.js");
    _resetForTest();
    setSessions([makeSession("a")]);
    pushDecision({
      kind: "permission",
      chatID: "a",
      runID: "",
      requestID: 1,
      payload: { request_id: 1, title: "run a command", options: [] } as never,
      submit: vi.fn(),
    });
    expect(hasPendingDecision("a")).toBe(true);

    fireSSE("pending_snapshot", "", { items: [] });
    expect(hasPendingDecision("a")).toBe(false);
  });

  it("forgets the step questions of a run whose chat has no row here", async () => {
    const { runPendingAsks } = await import("../decision-dock.js");
    fireSSE("run_asks", "c-launcher", runAsksFrame("wf_1", [stepAsk("wf_1")]));
    expect(runPendingAsks("wf_1").count).toBe(1);

    fireSSE("pending_snapshot", "", { items: [] });
    expect(runPendingAsks("wf_1").count).toBe(0);
  });

  it("clears every session's steers, because the snapshot re-offers the waiting ones", () => {
    // A chip saying "the agent hasn't read this" is an assertion about the server; the
    // snapshot is the server saying which are still waiting, under their own ids.
    setSessions([makeSession("a"), makeSession("b", { thinking: true })]);
    recordSteerQueued("a", { id: "steer-a", text: "one", origin: "user" });
    recordSteerQueued("b", { id: "steer-b", text: "two", origin: "user" });

    fireSSE("pending_snapshot", "", { items: [] });
    expect(steerCount("a")).toBe(0);
    expect(steerCount("b")).toBe(0);
  });

  it("clears every run step's dock too, which no session row reaches", async () => {
    const { recordStepSteerQueued, stepSteers } = await import("../run-step-steers.js");
    recordStepSteerQueued("wf_1", "root/review", { id: "steer-s", text: "one", origin: "user" });
    expect(stepSteers("wf_1", "root/review")).toHaveLength(1);

    fireSSE("pending_snapshot", "", { items: [] });
    expect(stepSteers("wf_1", "root/review")).toEqual([]);
  });

  it("clears the dock and touches no steer entry, because an entry is a fact", () => {
    // A steer's transcript fact is its own `steer` ENTRY, appended where it landed and
    // carrying `state`. The dock holds CLAIMS about the server, which the snapshot
    // replaces; the log holds what happened, which it may not rewrite.
    setSessions([makeSession("a")]);
    setActive("a");
    openTurnOn("a");
    steerEntryOn("a", "steer-read", "read one");
    recordSteerQueued("a", { id: "steer-waiting", text: "unresolved", origin: "user" });

    fireSSE("pending_snapshot", "", { items: [] });

    expect(steerCount("a"), "the dock is forgotten").toBe(0);
    expect(entryIDs("a"), "the record survives").toEqual(["t1-open", "steer-read"]);
  });

  it("re-dispatches every item through the envelope door, in order, after the clears", () => {
    setSessions([makeSession("a")]);
    fireSSE("pending_snapshot", "", {
      items: [
        { type: "permission_needed", chat_id: "a", payload: { request_id: 1, options: [] } },
        { type: "steer_queued", chat_id: "a", payload: steerRow("s1") },
      ],
    });
    expect(dispatched.map((e) => (e as { type: string }).type)).toEqual([
      "permission_needed",
      "steer_queued",
    ]);
    expect((dispatched[0] as { chat_id?: string }).chat_id).toBe("a");
  });

  it("drops one malformed item and keeps dispatching the rest", () => {
    const errors = vi.spyOn(console, "error").mockImplementation(() => undefined);
    fireSSE("pending_snapshot", "", {
      items: [{ chat_id: "a" }, { type: "steer_queued", chat_id: "a", payload: steerRow("s1") }],
    });
    expect(dispatched.map((e) => (e as { type: string }).type)).toEqual(["steer_queued"]);
    expect(errors).toHaveBeenCalledTimes(1);
  });

  it("retracts every chat, run and step-question banner the snapshot does not name, whether or not this tab held the ask", async () => {
    // a's and wf_1's asks were answered elsewhere, so their banners come down (a never rendered here);
    // b's request and wf_2's step question are re-offered and stay. The registration is faked to
    // observe the closed tags.
    const { pushDecision, _resetForTest } = await import("../decision-dock.js");
    const { _setRegistrationForTest } = await import("../notify.js");
    _resetForTest();
    const closed: string[] = [];
    const waiting = stepAsk("wf_2");
    const kept = askTag("wf_2", waiting);
    const gone = askTag("wf_1", stepAsk("wf_1"));
    _setRegistrationForTest(() =>
      Promise.resolve({
        getNotifications: () =>
          Promise.resolve(
            ["marotte:a", "marotte:b", "marotte:run:wf_1", kept, gone, "marotte:pr:x#1"].map(
              (tag) => ({ tag, close: () => closed.push(tag) }) as unknown as Notification,
            ),
          ),
      }),
    );
    try {
      setSessions([makeSession("a"), makeSession("b")]);
      pushDecision({
        kind: "permission",
        chatID: "b",
        runID: "",
        requestID: 1,
        payload: { request_id: 1, title: "run a command", options: [] } as never,
        submit: vi.fn(),
      });
      fireSSE("pending_snapshot", "", {
        items: [
          { type: "permission_needed", chat_id: "b", payload: { request_id: 1, options: [] } },
          { type: "run_asks", chat_id: "c", payload: runAsksFrame("wf_2", [waiting], "c") },
        ],
      });
      await vi.waitFor(() => {
        expect(closed).toEqual(["marotte:a", "marotte:run:wf_1", gone]);
      });
    } finally {
      _setRegistrationForTest(null);
    }
  });

  it("keeps a step's permission banner under the RUN's tag, which is the tag it was shown under", async () => {
    // A step's ask is tagged `askTarget(chatID, run_id)` (the run's slot), so the sweep must compute
    // the same tag.
    const { _setRegistrationForTest } = await import("../notify.js");
    const closed: string[] = [];
    _setRegistrationForTest(() =>
      Promise.resolve({
        getNotifications: () =>
          Promise.resolve(
            ["marotte:a", "marotte:run:wf_3"].map(
              (tag) => ({ tag, close: () => closed.push(tag) }) as unknown as Notification,
            ),
          ),
      }),
    );
    try {
      setSessions([makeSession("a")]);
      fireSSE("pending_snapshot", "", {
        items: [
          {
            type: "permission_needed",
            chat_id: "a",
            payload: { request_id: 1, run_id: "wf_3", node_id: "review", options: [] },
          },
        ],
      });
      await vi.waitFor(() => {
        expect(closed).toEqual(["marotte:a"]);
      });
    } finally {
      _setRegistrationForTest(null);
    }
  });
});

// A client holding a run's question that misses the run's final `run_asks` (it was offline, its tab
// slept, or the server restarted): the next connect's pending set is the whole truth, so the
// question leaves the store and both of its banners close.

describe("a client that missed a run's final run_asks", () => {
  /** A page notification as `showNotice` raises one, recorded so its close is observable. */
  class PageNotification {
    static readonly permission = "granted";
    static readonly raised: PageNotification[] = [];
    closed = false;
    readonly tag: string;
    constructor(_title: string, opts: { tag: string }) {
      this.tag = opts.tag;
      PageNotification.raised.push(this);
    }
    addEventListener(): void {
      // No click or close is driven here.
    }
    close(): void {
      this.closed = true;
    }
  }

  let tray: { tag: string; closed: boolean }[] = [];
  /** A fresh notice id per hold: a page decides one id once. */
  let held = 0;

  beforeEach(async () => {
    const notify = await import("../notify.js");
    PageNotification.raised.length = 0;
    vi.stubGlobal("Notification", PageNotification);
    notify.setNotificationsEnabled(true);
    tray = [];
    notify._setRegistrationForTest(() =>
      Promise.resolve({
        getNotifications: () =>
          Promise.resolve(
            tray
              .filter((n) => !n.closed)
              .map(
                (n) =>
                  ({
                    tag: n.tag,
                    close: () => {
                      n.closed = true;
                    },
                  }) as unknown as Notification,
              ),
          ),
      }),
    );
  });

  afterEach(async () => {
    const notify = await import("../notify.js");
    notify._setRegistrationForTest(null);
    notify.setNotificationsEnabled(false);
    vi.unstubAllGlobals();
  });

  /** Hold ask A of wf_1, launched from c1, with its page banner and its tray banner up. */
  async function holdAskA(): Promise<RunAsk> {
    const { showNotice } = await import("../notify.js");
    setSessions([makeSession("c1")]);
    const a = stepAsk("wf_1");
    fireSSE("run_asks", "c1", runAsksFrame("wf_1", [a], "c1"));
    const subject = `runask:${runAskPosition("wf_1", a)}`;
    expect(
      showNotice({
        id: `n-c1-${String(++held)}`,
        kind: "permission",
        title: "c1",
        body: "Ship it?",
        subject,
        raised_at: Date.now(),
      }),
    ).toBe(true);
    tray.push({ tag: askTag("wf_1", a), closed: false });
    return a;
  }

  async function heldEverywhere(held: boolean): Promise<void> {
    const { runPendingAsks } = await import("../decision-dock.js");
    expect(runAsksOf("wf_1") !== undefined).toBe(held);
    expect(runPendingAsks("wf_1").count).toBe(held ? 1 : 0);
  }

  it("drops the question and closes both banners once the run's cell is gone", async () => {
    await holdAskA();
    await heldEverywhere(true);

    fireSSE("pending_snapshot", "", { items: [] });

    await heldEverywhere(false);
    await vi.waitFor(() => {
      expect(PageNotification.raised.map((n) => n.closed)).toEqual([true]);
      expect(tray.map((n) => n.closed)).toEqual([true]);
    });
  });

  it("does the same after a restart, whose new epoch no longer names the run", async () => {
    await holdAskA();
    const other = stepAsk("wf_9");
    tray.push({ tag: askTag("wf_9", other), closed: false });

    // The new process holds another run it has not read yet: named, unreachable, no asks.
    fireSSE("pending_snapshot", "", {
      items: [
        {
          type: "run_asks",
          chat_id: "c-launcher",
          payload: runAsksFrame("wf_9", [], "c-launcher", {
            epoch: "e2",
            seq: 1,
            reachable: false,
          }),
        },
      ],
    });

    await heldEverywhere(false);
    expect(runAsksOf("wf_9")?.reachable).toBe(false);
    await vi.waitFor(() => {
      expect(PageNotification.raised.map((n) => n.closed)).toEqual([true]);
      // wf_1's banner closes; wf_9's stays until the run is read.
      expect(tray.map((n) => n.closed)).toEqual([true, false]);
    });
  });

  it("keeps the question's banners while the snapshot names its run unreadable", async () => {
    const a = await holdAskA();

    fireSSE("pending_snapshot", "", {
      items: [
        {
          type: "run_asks",
          chat_id: "c1",
          payload: runAsksFrame("wf_1", [a], "c1", { reachable: false }),
        },
      ],
    });

    await heldEverywhere(true);
    await Promise.resolve();
    expect(PageNotification.raised.map((n) => n.closed)).toEqual([false]);
    expect(tray.map((n) => n.closed)).toEqual([false]);
  });
});

// The retained waiting-status set REPLACES every chat's agent status.

describe("status_snapshot handler", () => {
  it("sets the status of every chat a row names", () => {
    setSessions([makeSession("a"), makeSession("b")]);
    fireSSE("status_snapshot", "", {
      rows: [{ chat_id: "a", status: "waiting_on_user", description: "needs a key" }],
    });
    expect(get("a")?.agent_status).toBe("waiting_on_user");
  });

  it("clears the status of every chat no row names", () => {
    setSessions([
      makeSession("a", { agent_status: "waiting_on_user" }),
      makeSession("b", { agent_status: "in_progress" }),
    ]);
    fireSSE("status_snapshot", "", { rows: [] });
    expect(get("a")?.agent_status ?? "").toBe("");
    expect(get("b")?.agent_status ?? "").toBe("");
  });

  it("ignores a row for a chat the store does not hold", () => {
    setSessions([makeSession("a")]);
    expect(() =>
      fireSSE("status_snapshot", "", { rows: [{ chat_id: "ghost", status: "waiting_on_user" }] }),
    ).not.toThrow();
    expect(get("a")?.agent_status ?? "").toBe("");
  });
});

describe("mode_changed handler", () => {
  it("reflects the new mode id on the chat", () => {
    setSessions([makeSession("chat-1", { current_mode_id: "" })]);
    fireSSE("mode_changed", "chat-1", { mode_id: "plan" });
    expect(get("chat-1")?.current_mode_id).toBe("plan");
  });

  it("ignores an empty mode id (current mode unchanged)", () => {
    setSessions([makeSession("chat-1", { current_mode_id: "build" })]);
    fireSSE("mode_changed", "chat-1", { mode_id: "" });
    expect(get("chat-1")?.current_mode_id).toBe("build");
  });

  // No empty-chat case: `setCurrentMode`'s missing-session guard no-ops it whatever this handler's
  // guard does, so a case could not fail.
});

// The gap door and the turn_closed door share one core: clear `thinking`, repaint the tab dot.

describe("the gap runs the shared turn teardown, the reconcile the rail drop", () => {
  it("reaches every chat, and asks for no per-chat rail read", () => {
    setSessions([makeSession("chat-1", { thinking: true }), makeSession("chat-2")]);
    setActive("");

    fireGap();
    fireReconcile();

    expect(isThinking("chat-1")).toBe(false);
    // And every chat, not only the active one: a gap describes the connection.
    expect(isThinking("chat-2")).toBe(false);
    // The rail left the shared teardown: a reconcile makes every chat's index equally
    // unsupportable, which `invalidateTurnRails` records, so no per-chat GET goes out
    // here — each rail heals on activation.
    expect(mockRefreshTurnRail).not.toHaveBeenCalled();
    expect(mockInvalidateTurnRails).toHaveBeenCalledTimes(1);
  });
});

// `adoptRetention` and the session-door capability reads carry the EFFECT; this re-seeds the
// controls on a second device (as `syncSettings` does for notifications).
describe("settings_updated re-seeds the General panel", () => {
  it("hands the refetched payload to applyGeneralPanel and the retention state", async () => {
    const { syncSettings, applyGeneralPanel } = await import("../settings.js");
    const { adoptRetention } = await import("../retention.js");
    const { applyPermissionsPanel } = await import("../permissions-ui.js");
    const { restoreEffortDefaults } = await import("../session-context.js");
    const payload = settingsPayload({
      chat_retention_days: -1,
      effort_defaults: { "model-a-5": "low" },
    });
    vi.mocked(syncSettings).mockResolvedValueOnce(payload);

    fireSSE("settings_updated", "", { settings_epoch: 0, settings_revision: 0 });
    await vi.waitFor(() => {
      expect(applyGeneralPanel).toHaveBeenCalledWith(payload, payload);
    });
    expect(adoptRetention).toHaveBeenCalledWith(payload);
    expect(applyPermissionsPanel).toHaveBeenCalledWith(payload);
    // A pick saved on another device, or in the kiro-cli terminal, reaches this tab's pill.
    expect(restoreEffortDefaults).toHaveBeenCalledWith({ "model-a-5": "low" });
  });

  it("re-reads the default model once the refetch lands, so an open Bot page's (default) mark moves", async () => {
    const { syncSettings, loadDefaultModel } = await import("../settings.js");
    vi.mocked(syncSettings).mockResolvedValueOnce(settingsPayload({}));

    fireSSE("settings_updated", "", { settings_epoch: 0, settings_revision: 0 });
    expect(loadDefaultModel).not.toHaveBeenCalled();
    await vi.waitFor(() => {
      expect(loadDefaultModel).toHaveBeenCalledTimes(1);
    });
  });

  it("adopts the refetched additional directories as linkable roots", async () => {
    const { syncSettings } = await import("../settings.js");
    vi.mocked(syncSettings).mockResolvedValueOnce(
      settingsPayload({ additional_directories: ["/data"] }),
    );

    fireSSE("settings_updated", "", { settings_epoch: 0, settings_revision: 0 });
    await vi.waitFor(() => {
      expect(additionalDirectories()).toEqual(["/data"]);
    });
  });

  it("adopts the refetched Messages between chats switch, both ways", async () => {
    const { syncSettings } = await import("../settings.js");
    const { chatMessagingOn } = await import("../chat-messaging.js");
    for (const enabled of [true, false]) {
      vi.mocked(syncSettings).mockResolvedValueOnce(
        settingsPayload({ chat_messaging_enabled: enabled }),
      );
      fireSSE("settings_updated", "", { settings_epoch: 0, settings_revision: 0 });
      await vi.waitFor(() => {
        expect(chatMessagingOn.value).toBe(enabled);
      });
    }
  });

  it("seeds nothing when the refetch failed, and refuses rather than throwing", async () => {
    const { syncSettings, applyGeneralPanel } = await import("../settings.js");
    // Null is a failed fetch: seeding from it would clear every control. Every route past the guard
    // dereferences `s` first, so the case also watches for an unhandled rejection.
    vi.mocked(syncSettings).mockResolvedValueOnce(null);
    const rejected: unknown[] = [];
    const onReject = (e: PromiseRejectionEvent): void => {
      rejected.push(e.reason);
    };
    window.addEventListener("unhandledrejection", onReject);
    try {
      fireSSE("settings_updated", "", { settings_epoch: 0, settings_revision: 0 });
      // Two task boundaries: the rejection is raised inside the refetch's own `.then`, so
      // the event is delivered a task after the microtask that produced it.
      await new Promise((r) => setTimeout(r, 0));
      await new Promise((r) => setTimeout(r, 0));

      expect(applyGeneralPanel).not.toHaveBeenCalled();
      expect(vi.mocked((await import("../retention.js")).adoptRetention)).not.toHaveBeenCalled();
      expect(rejected, "the refusal is a return, not a throw").toEqual([]);
    } finally {
      window.removeEventListener("unhandledrejection", onReject);
    }
  });
});

describe("engine_status", () => {
  it("hands the whole status to the engine store", () => {
    const status = {
      since: "2026-10-16T00:00:00Z",
      state: "restarting",
      busy: { turns: [], runs: [], jobs: [] },
      restart: { pending: false, reasons: [], config_unreadable: false },
    };
    fireSSE("engine_status", "", status);
    expect(mockAdoptEngineStatus).toHaveBeenCalledWith(status);
  });

  // A status only reaches the store: the store says when the engine is back, on the bus.
  it("reads nothing itself", () => {
    fireSSE("engine_status", "", { state: "ready" });
    expect(mockRereadRefusedCatalog).not.toHaveBeenCalled();
    expect(mockRereadUnansweredRuns).not.toHaveBeenCalled();
    expect(mockRereadUnavailableSteps).not.toHaveBeenCalled();
  });

  it("re-asks the catalog, the held runs and the run steps whose newest read missed when the engine is back", () => {
    busHandlers.get("engine:ready")?.();
    expect(mockRereadRefusedCatalog).toHaveBeenCalledTimes(1);
    expect(mockRereadUnansweredRuns).toHaveBeenCalledTimes(1);
    expect(mockRereadUnavailableSteps).toHaveBeenCalledTimes(1);
  });
});
