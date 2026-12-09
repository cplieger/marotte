// The tab strip's per-open-row store subscriptions and the context-bar effect (chat.ts
// installStoreSubscribers), on the REAL store, asserted through the tab-write seam. The
// registry and dock are signal-backed fakes: what is pinned is the SUBSCRIPTION TOPOLOGY.
import { describe, it, expect, vi, beforeEach } from "vitest";

// Type-only, for the `importOriginal` below.

const h = vi.hoisted(() => ({
  renameTab: vi.fn(),
  setTabStatus: vi.fn(),
  tabIdFor: vi.fn((_kind: string, ref = "") => (ref === "" ? "" : `tb_${ref}`)),
  refreshContextUI: vi.fn(),
  loadList: vi.fn(),
  loadMissingChats: vi.fn(),
  // Placeholders, replaced with REAL signals by the async mock factories below
  // (they can await the reactive import; this hoisted block runs before it).
  openRefs: { value: [] as string[] },
  dockVersion: { value: 0 },
  pendingAsks: new Set<string>(),
}));

vi.mock("./tabs.js", async () => {
  const { signal } = await import("@cplieger/reactive");
  const { tabsMock } = await import("./__test-helpers__/tabs-mock.js");
  h.openRefs = signal<string[]>([]);
  return {
    ...tabsMock(),
    // A TRACKED read of which chat refs have an open tab; a test write stands in for the emit.
    openChatRefs: () => h.openRefs.value,
    refreshActiveView: vi.fn(),
    tabIdFor: h.tabIdFor,
    renameTab: h.renameTab,
    setTabStatus: h.setTabStatus,
  };
});

// The dock, shaped like the real module: one version signal, per-chat queues,
// so a row effect's read subscribes it to decisions arriving anywhere.
vi.mock("./decision-dock.js", async () => {
  const { signal } = await import("@cplieger/reactive");
  h.dockVersion = signal(0);
  return {
    hasPendingDecision: (chatID: string): boolean => {
      void h.dockVersion.value;
      return h.pendingAsks.has(chatID);
    },
    dropDecisions: vi.fn(),
  };
});

vi.mock("./context-ui.js", () => ({ refreshContextUI: h.refreshContextUI }));

// chat.ts's other first-hop dependencies, inert; never the store, whose signals are the
// subject. `confirmChatExists` and `loadOlderTurns` exist so real-ESM linking succeeds.
vi.mock("./store-load.js", () => ({
  loadList: h.loadList,
  loadMissingChats: h.loadMissingChats,
  loadMessages: vi.fn(),
  loadOlderTurns: vi.fn(),
  confirmChatExists: vi.fn(),
}));
vi.mock("./banner-stack.js", () => ({ ensureBound: vi.fn() }));
vi.mock("./submit.js", () => ({ submitPrompt: vi.fn(), submitLabelled: vi.fn() }));
vi.mock("./messages.js", () => ({
  mountChatView: vi.fn(),
  setLoadMore: vi.fn(),
  loadTurnRail: vi.fn(),
  pointTurnRail: vi.fn(),
  fadeInTranscript: vi.fn(),
  activeTranscriptView: vi.fn(() => null),
  transcriptViewFor: vi.fn(() => null),
  disposeChatView: vi.fn(),
  parkPaintedView: vi.fn(),
}));
vi.mock("./transcript-cover.js", () => ({
  dropCover: vi.fn(),
  holdCover: vi.fn(),
  releaseCover: vi.fn(),
  moveFocusOffTranscript: vi.fn(),
}));
vi.mock("./attachments.js", () => ({
  addAttachment: vi.fn(),
  addAttachmentTo: vi.fn(),
  attachmentGeneration: vi.fn(() => 0),
  toAttached: vi.fn(),
  unownedAttachmentPaths: vi.fn(() => []),
}));
vi.mock("./composer-state.js", () => ({
  adoptUnownedComposer: vi.fn(),
  saveComposerState: vi.fn(),
  restoreComposerState: vi.fn(),
  retargetComposer: vi.fn(),
  seedComposerState: vi.fn(),
  flushComposerDraft: vi.fn(),
  dropComposerState: vi.fn(),
}));
vi.mock("./dom.js", () => ({
  $: { messages: document.createElement("div"), promptInput: { focus: () => undefined } },
  // `paintPlaceholder` marks its host busy through this module; an absent export fails
  // COLLECTION.
  setBusy: (el: Element, busy: boolean) => {
    if (busy) {
      el.setAttribute("aria-busy", "true");
    } else {
      el.removeAttribute("aria-busy");
    }
  },
}));
vi.mock("./toast.js", () => import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock()));
// governance.ts, reached through the settings actions, imports `onSSE`; Browser
// Mode links for real, so the name has to exist.
vi.mock("./bus.js", () => ({
  onBus: vi.fn(),
  onSSE: undefined,
}));
vi.mock("./transport.js", () => ({ newOpID: () => "op-test" }));
vi.mock("./actions/chat.js", () => ({
  setMode: { dispatch: vi.fn() },
  forkChat: { dispatch: vi.fn() },
  createChat: { dispatch: vi.fn() },
  cancelTurn: { dispatch: vi.fn() },
}));

import { installStoreSubscribers } from "./chat.js";
import { setSessions, setActive, setThinking, setTurnOpen, setName } from "./store.js";
import type { Session } from "./types.js";
import { stated, type LivenessSeed } from "./__test-helpers__/model.js";
import { newerPage } from "./__test-helpers__/liveness.js";

/** The fixture's `ChatHeader.updated_at`, which the row effect forwards to
 *  `setTabStatus` as the age its outcome phrase renders. */
const UPDATED_AT = 1_700_000_000_000;

function session(id: string, over: Partial<Session> & LivenessSeed = {}): Session {
  return stated(
    {
      id,
      name: `Chat ${id}`,
      updated_at: UPDATED_AT,
      model: "auto",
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
      ...over,
    },
    over,
  );
}

/** Every strip writer's calls, one list, so "nothing was written" is one
 *  assertion instead of two that can drift apart. */
function stripWrites(): unknown[][] {
  return [...h.renameTab.mock.calls, ...h.setTabStatus.mock.calls];
}

function clearStripSpies(): void {
  h.renameTab.mockClear();
  h.setTabStatus.mockClear();
  h.refreshContextUI.mockClear();
}

beforeEach(() => {
  // The store is module state shared across this file's tests; the previous
  // test's install is torn down by the next installStoreSubscribers call.
  h.pendingAsks.clear();
  h.openRefs.value = [];
  h.loadList.mockReset();
  h.loadMissingChats.mockReset();
  setSessions([]);
  setActive("");
  expect(stripWrites()).toEqual([]);
});

describe("per-row effects write only their own row", () => {
  it("repaints exactly one row when one background chat's status flips", () => {
    setSessions([session("a"), session("b")]);
    setActive("b");
    h.openRefs.value = ["a", "b"];
    installStoreSubscribers();
    clearStripSpies();

    // A LIVENESS statement: `working` derives from an open turn, never from `thinking`.
    setTurnOpen("a", true, ...newerPage());

    expect(h.setTabStatus.mock.calls).toEqual([["tb_a", "working", UPDATED_AT]]);
    expect(h.renameTab.mock.calls).toEqual([["tb_a", "Chat a"]]);
  });

  it("triggers nothing for a closed-history session (no open tab)", () => {
    setSessions([session("a"), session("closed")]);
    setActive("a");
    h.openRefs.value = ["a"];
    installStoreSubscribers();
    clearStripSpies();

    setThinking("closed", true);
    setName("closed", "renamed while closed");

    expect(stripWrites()).toEqual([]);
    expect(h.refreshContextUI).not.toHaveBeenCalled();
  });

  it("repaints a background row when its decision arrives, and only that row", () => {
    setSessions([session("a"), session("b")]);
    setActive("b");
    h.openRefs.value = ["a", "b"];
    installStoreSubscribers();
    clearStripSpies();

    h.pendingAsks.add("a");
    h.dockVersion.value = 1;

    // The dock's version signal is global, so BOTH row effects re-run — but the
    // pending ask lands on a's dot only, and b repaints its unchanged state.
    expect(h.setTabStatus).toHaveBeenCalledWith("tb_a", "input", UPDATED_AT);
    expect(h.setTabStatus).not.toHaveBeenCalledWith("tb_b", "input", UPDATED_AT);
  });

  // The ask LEAVING must re-run the row: a run's ask is filed under the launching chat.
  it("writes the recovered state when a background chat's ask is cleared", () => {
    // `done` comes from the HEADER's `last_turn_outcome`, the dot's one verdict source.
    setSessions([session("a", { last_turn_outcome: "completed" }), session("b")]);
    setActive("b");
    h.openRefs.value = ["a", "b"];
    h.pendingAsks.add("a");
    installStoreSubscribers();
    clearStripSpies();

    h.pendingAsks.delete("a");
    h.dockVersion.value = h.dockVersion.value + 1;

    expect(h.setTabStatus.mock.calls).toEqual([
      ["tb_a", "done", UPDATED_AT],
      ["tb_b", "idle", UPDATED_AT],
    ]);
  });
});

describe("row-effect lifecycle follows the tab projection", () => {
  it("paints a newly opened tab's row from the current store state", () => {
    setSessions([session("a", { turn_open: true })]);
    h.openRefs.value = [];
    installStoreSubscribers();
    clearStripSpies();

    h.openRefs.value = ["a"];

    expect(h.renameTab.mock.calls).toEqual([["tb_a", "Chat a"]]);
    expect(h.setTabStatus.mock.calls).toEqual([["tb_a", "working", UPDATED_AT]]);
  });

  it("disposes a closed tab's effect: no writes on later store churn", () => {
    setSessions([session("a")]);
    h.openRefs.value = ["a"];
    installStoreSubscribers();
    clearStripSpies();

    h.openRefs.value = [];
    setThinking("a", true);
    setName("a", "still churning");

    expect(stripWrites()).toEqual([]);
  });

  it("paints a row that opened before its store record arrived", () => {
    // A tab can land before the session list; the record arriving paints the row.
    h.openRefs.value = ["a"];
    installStoreSubscribers();
    clearStripSpies();

    setSessions([session("a")]);

    expect(h.setTabStatus.mock.calls).toEqual([["tb_a", "idle", UPDATED_AT]]);
  });

  it("a second install replaces the first: one flip still writes once", () => {
    setSessions([session("a")]);
    h.openRefs.value = ["a"];
    installStoreSubscribers();
    installStoreSubscribers();
    clearStripSpies();

    setTurnOpen("a", true, ...newerPage());

    expect(h.setTabStatus.mock.calls).toEqual([["tb_a", "working", UPDATED_AT]]);
  });
});

describe("the context bar tracks the active session only", () => {
  it("refreshes on activation and on the active chat's own change", () => {
    setSessions([session("a"), session("b")]);
    installStoreSubscribers();
    h.refreshContextUI.mockClear();

    setActive("a");
    expect(h.refreshContextUI).toHaveBeenCalledTimes(1);
    expect((h.refreshContextUI.mock.calls[0]?.[0] as Session).id).toBe("a");

    h.refreshContextUI.mockClear();
    setName("a", "renamed");
    expect(h.refreshContextUI).toHaveBeenCalledTimes(1);
    expect((h.refreshContextUI.mock.calls[0]?.[0] as Session).name).toBe("renamed");
  });

  it("ignores background session churn", () => {
    setSessions([session("a"), session("b")]);
    setActive("a");
    installStoreSubscribers();
    h.refreshContextUI.mockClear();

    setThinking("b", true);
    setName("b", "background rename");

    expect(h.refreshContextUI).not.toHaveBeenCalled();
  });

  it("refreshes with the new session on a switch", () => {
    setSessions([session("a"), session("b")]);
    setActive("a");
    installStoreSubscribers();
    h.refreshContextUI.mockClear();

    setActive("b");

    expect(h.refreshContextUI).toHaveBeenCalledTimes(1);
    expect((h.refreshContextUI.mock.calls[0]?.[0] as Session).id).toBe("b");
  });
});

describe("a chat tab whose chat the store lacks asks for the chat list", () => {
  it("asks once for every newly opened chat the store lacks, and for none it holds", () => {
    setSessions([session("a")]);
    installStoreSubscribers();

    h.openRefs.value = ["a", "b", "c"];

    expect(h.loadMissingChats.mock.calls).toEqual([[["b", "c"]]]);
    expect(h.loadList).not.toHaveBeenCalled();
  });

  it("asks for nothing when every opened chat is held", () => {
    setSessions([session("a"), session("b")]);
    installStoreSubscribers();

    h.openRefs.value = ["a", "b"];

    expect(h.loadMissingChats).not.toHaveBeenCalled();
  });

  it("asks only for the refs that gained a row, not again for one already asked for", () => {
    installStoreSubscribers();
    h.openRefs.value = ["b"];
    expect(h.loadMissingChats.mock.calls).toEqual([[["b"]]]);

    h.openRefs.value = ["b", "c"];

    expect(h.loadMissingChats.mock.calls).toEqual([[["b"]], [["c"]]]);
  });

  it("names the row once the read lands the chat", async () => {
    // The read lands after the effect returned, as the real flush's does.
    h.loadMissingChats.mockImplementation((ids: readonly string[]) => {
      queueMicrotask(() => {
        setSessions(ids.map((id) => session(id)));
      });
    });
    installStoreSubscribers();
    clearStripSpies();

    h.openRefs.value = ["b"];
    expect(h.renameTab).not.toHaveBeenCalled();
    await Promise.resolve();

    expect(h.renameTab.mock.calls).toEqual([["tb_b", "Chat b"]]);
  });
});
