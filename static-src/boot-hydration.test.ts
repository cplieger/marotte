// A manual refresh must not lose the server's connect hook (handshake plus the asks and
// waiting-status snapshots, sent once per connection) or reopen tabs the user closed. The
// stream opens before GET /api/chats resolves, and every chat-scoped consumer bails on an
// unknown chat, so the hook must be held until hydration. Opening the stream after
// hydration instead would lose frames: a fresh hello has no replay.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { flushFrames } from "./frame-dispatch.js";
import { init, markHydrated, _resetForTest } from "./sse-adapter.js";
import { createScriptedFetch, type ScriptedFetch } from "./__test-helpers__/sse-fetch.js";
import { until } from "./__test-helpers__/until.js";

vi.mock("./store-load.js", () => ({
  loadList: vi.fn(),
  loadMessages: vi.fn(),
  requestTurnRange: vi.fn(),
  scheduleListRetry: vi.fn(),
  confirmChatExists: vi.fn(() => Promise.resolve("unresolved")),
  serverMayAnswer: vi.fn(() => false),
  chatListLoaded: vi.fn(() => false),
}));
vi.mock("./tabs-sync.js", () => ({ listTabs: vi.fn() }));
// Browser Mode links ESM for real, so every imported name must exist. Each reader answers
// the EMPTY value, so no assertion passes on a live run production did not supply.
vi.mock("./run-store.js", () => ({
  refetchLiveRuns: vi.fn(),
  // The adapter's `run_turn` arm asks past what this client holds, so the name has to exist
  // on the mock or the module graph does not link (a mock is linked, not read off an object).
  runTurnHeldSeq: vi.fn(() => undefined),
  adoptConnectRuns: vi.fn(),
  invalidateRun: vi.fn(),
  rereadHeldRuns: vi.fn(),
  forgetRun: vi.fn(),
  applyLiveRunFrame: vi.fn(),
  openRunTurn: vi.fn(),
  openRunEntry: vi.fn(),
  appendRunEntry: vi.fn(),
  // The open tails a whole-turn read REPLACES, reached by the range read in this graph.
  mergeRunOpenEntries: vi.fn(),
  clearRunHole: vi.fn(),
  registerLiveRunObserver: vi.fn(),
  registerRunStateDemand: vi.fn(),
  liveRunsForChat: vi.fn(() => []),
  liveRunIDsForChat: vi.fn(() => []),
  peekLiveRun: vi.fn(() => undefined),
  peekRunState: vi.fn(() => undefined),
  runState: vi.fn(() => undefined),
  runChatID: vi.fn(() => ""),
  runLabelOf: vi.fn(() => ""),
}));
vi.mock("./session-catalog.js", () => ({ fetchCatalog: vi.fn() }));
vi.mock("./send-state.js", () => ({ setSSEStatus: vi.fn() }));
vi.mock("./actions/index.js", () => ({ registerCleanup: vi.fn() }));
vi.mock("./forge-store.js", () => ({
  notifyStreamConnected: vi.fn(),
  readForges: vi.fn(),
  ensureForges: vi.fn(),
  forgeRows: () => null,
  forgeRowsFailed: () => false,
  usablePairs: () => [],
  usableAccount: () => undefined,
  onRowsApplied: vi.fn(),
  ensureListing: vi.fn(),
  refreshListing: vi.fn(),
  readMoreListing: vi.fn(),
}));

describe("the adapter holds frames until the chat store is hydrated", () => {
  let scripted: ScriptedFetch;
  let seen: string[];

  beforeEach(() => {
    scripted = createScriptedFetch();
    scripted.respond("/api/events/alive", () => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", scripted.fetch);
    seen = [];
  });

  /** Let the written bytes cross the stream reader, since a frame still in flight cannot prove it
   *  was held: a keepalive written after them is acknowledged once the parser has passed them on. */
  async function settle(conn: NonNullable<ScriptedFetch["connections"][number]>): Promise<void> {
    const acks = (): number =>
      scripted.requests.filter((r) => r.url === "/api/events/alive").length;
    const before = acks();
    conn.named("heartbeat", "{}");
    await until(() => acks() > before, "the heartbeat written after the frames to be acknowledged");
  }

  function boot(): void {
    init(
      (evt) => {
        seen.push(evt.type);
      },
      () => undefined,
    );
  }

  afterEach(() => {
    _resetForTest();
    vi.useRealTimers();
  });

  async function opened(): Promise<NonNullable<ScriptedFetch["connections"][number]>> {
    await until(() => scripted.connections.length === 1, "the first connection");
    const conn = scripted.connections[0];
    if (conn === undefined) {
      throw new Error("no connection");
    }
    conn.hello();
    return conn;
  }

  it("delivers nothing before markHydrated, then everything in arrival order", async () => {
    boot();
    const conn = await opened();
    conn.frame({
      type: "connected",
      payload: {
        busy_rev: { epoch: "test", n: 1 },
        busy_stated: false,
        live_runs_stated: false,
        live_runs_version: "0",
        build: "",
      },
    });
    conn.frame({ type: "pending_snapshot", payload: { items: [] } });
    conn.frame({
      type: "permission_needed",
      chat_id: "chat-1",
      payload: { request_id: 1, options: [] },
    });
    await settle(conn);
    // Nothing has reached the store yet: this is the whole point.
    expect(seen).toEqual([]);

    markHydrated();
    // The release applies as one frame batch. Order is preserved, and order is load-bearing: an
    // entry_delta released before the entry_opened it extends is a hole, which costs a range read.
    await until(() => seen.length === 3, "the held frames to apply");
    expect(seen).toEqual(["connected", "pending_snapshot", "permission_needed"]);
  });

  it("passes frames straight through once hydrated", async () => {
    boot();
    const conn = await opened();
    markHydrated();
    conn.frame({
      type: "entry_delta",
      chat_id: "chat-1",
      payload: { turn: "t1", entry_id: "e1", lane: "", delta: "x", n: 1 },
    });
    await until(() => seen.length === 1, "the frame to be delivered");
    expect(seen).toEqual(["entry_delta"]);
  });

  it("markHydrated is idempotent and does not re-deliver", async () => {
    boot();
    const conn = await opened();
    conn.frame({ type: "pending_snapshot", payload: { items: [] } });
    await settle(conn);
    markHydrated();
    markHydrated();
    markHydrated();
    flushFrames();
    flushFrames();
    expect(seen).toEqual(["pending_snapshot"]);
  });

  it("releases what it held if hydration never reports in", async () => {
    // Fake timers that advance with the clock: the watchdog must be jumpable, the stream needs
    // real ticks.
    vi.useFakeTimers({ shouldAdvanceTime: true });
    boot();
    const conn = await opened();
    conn.frame({ type: "pending_snapshot", payload: { items: [] } });
    await settle(conn);
    expect(seen).toEqual([]);

    // The gate is an ordering aid: a hydration that never lands must not wedge the stream.
    vi.advanceTimersByTime(25_000);
    expect(seen).toEqual(["pending_snapshot"]);
  });
});
