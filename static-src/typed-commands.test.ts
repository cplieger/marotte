// The typed-command table. Small on purpose, and what matters is the BOUNDARY:
// everything the table does not claim must fall through untouched, or marotte
// starts silently swallowing text KAS itself parses.
import { describe, it, expect, vi, beforeEach, afterEach, onTestFinished } from "vitest";
import type * as NoticeSubject from "./notice-subject.js";
import type * as Persist from "./persist.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { compactionEntry, runAt, turnEntry } from "./__test-helpers__/run-order.js";
import { stateLive } from "./__test-helpers__/liveness.js";
import { _resetForTest as resetLiveness } from "./turn-liveness.js";

let runVersion = 0;

/** The server's run order for chatID: a running turn when busy, else nothing. */
function setBusy(chatID: string, busy: boolean): void {
  runVersion += 1;
  store.applyRun(
    chatID,
    busy
      ? runAt(runVersion, [turnEntry("t-live")], { cancel: "t-live", send: "steer" })
      : runAt(runVersion, []),
  );
}

const dispatch = vi.fn();
/** What edit_context answers, the dispatches it was sent, and the knowledge actions and confirms. */
const kas = vi.hoisted(() => ({
  compactOutcome: { status: "success", value: undefined } as unknown,
  editOutcome: { status: "success", value: { lines: [] } } as unknown,
  edits: [] as unknown[],
  add: vi.fn((_args: unknown): unknown => ({ status: "success", value: {} })),
  reindex: vi.fn((_args: unknown): unknown => ({ status: "success", value: {} })),
  cancel: vi.fn((_args: unknown): unknown => ({ status: "success", value: {} })),
  remove: vi.fn(),
  clear: vi.fn(),
  confirmRemove: vi.fn((_name: string) => Promise.resolve(true)),
  confirmClear: vi.fn(() => Promise.resolve(true)),
}));
vi.mock("./actions/chat.js", () => ({
  compactChat: {
    dispatch: (args: unknown) => {
      dispatch(args);
      return { outcome: Promise.resolve(kas.compactOutcome) };
    },
  },
  editContext: {
    dispatch: (args: unknown) => {
      kas.edits.push(args);
      return { outcome: Promise.resolve(kas.editOutcome) };
    },
  },
}));
vi.mock("./actions/knowledge.js", () => ({
  addKnowledge: { dispatch: (a: unknown) => ({ outcome: Promise.resolve(kas.add(a)) }) },
  reindexKnowledge: { dispatch: (a: unknown) => ({ outcome: Promise.resolve(kas.reindex(a)) }) },
  cancelKnowledgeIndexing: {
    dispatch: (a: unknown) => ({ outcome: Promise.resolve(kas.cancel(a)) }),
  },
  removeKnowledge: { dispatch: kas.remove },
  clearKnowledge: { dispatch: kas.clear },
}));
vi.mock("./knowledge.js", () => ({
  confirmRemoveKnowledge: kas.confirmRemove,
  confirmClearKnowledge: kas.confirmClear,
}));

const toastLevels: string[] = [];

const toasts: string[] = [];
const toastChats: string[] = [];
// `real` hands the notice on to the real chatNotice too, for a case asserting the rendered toast.
const notices = vi.hoisted(() => ({ real: false }));
vi.mock("./notice-subject.js", async (importOriginal) => {
  const real = await importOriginal<typeof NoticeSubject>();
  return {
    chatNotice: (chatID: string, msg: string, level: "info" | "error" | "success" = "info") => {
      toastChats.push(chatID);
      toasts.push(msg);
      toastLevels.push(level);
      return notices.real ? real.chatNotice(chatID, msg, level) : () => undefined;
    },
  };
});

// `shared` routes loadSettings to the real shared read.
const memoryMode = vi.hoisted(() => ({ value: "off" as string | null, shared: false }));
vi.mock("./persist.js", async (importOriginal) => {
  const real = await importOriginal<typeof Persist>();
  return {
    ...real,
    loadSettings: vi.fn(() =>
      memoryMode.shared
        ? real.loadSettings()
        : Promise.resolve(
            memoryMode.value === null ? null : { memory: { mode: memoryMode.value } },
          ),
    ),
  };
});
const applyRoute = vi.hoisted(() => vi.fn(() => Promise.resolve()));
vi.mock("./route-apply.js", () => ({ applyRoute }));
const createSession = vi.hoisted(() => vi.fn(() => Promise.resolve("c-new")));
vi.mock("./chat.js", () => ({ createSession }));
const owners = vi.hoisted(() => ({
  openModelCard: vi.fn(),
  pickModel: vi.fn(),
  openModeCard: vi.fn(),
  openContextCard: vi.fn(),
  openSetting: vi.fn(),
  setComposerValue: vi.fn(),
  models: [] as { model_id: string; model_name: string }[],
}));
vi.mock("./model-switcher.js", () => ({
  openModelCard: owners.openModelCard,
  pickModel: owners.pickModel,
}));
vi.mock("./role-picker.js", () => ({ openModeCard: owners.openModeCard }));
vi.mock("./context-card.js", () => ({ openContextCard: owners.openContextCard }));
vi.mock("./settings-highlight.js", () => ({ openSetting: owners.openSetting }));
vi.mock("./model-list.js", () => ({
  getCachedModels: () => owners.models,
  MODEL_AUTO: "auto",
}));
vi.mock("./composer-value.js", () => ({ setComposerValue: owners.setComposerValue }));
const giveBackComposerText = vi.hoisted(() => vi.fn());
vi.mock("./composer-state.js", () => ({ giveBackComposerText }));

const { handleTypedCommand, terminalCommandRefusal, MAROTTE_COMMANDS } =
  await import("./typed-commands.js");
const store = await import("./store.js");
const persist = await import("./persist.js");

beforeEach(() => {
  resetLiveness();
  dispatch.mockReset();
  kas.compactOutcome = { status: "success", value: undefined };
  toasts.length = 0;
  toastChats.length = 0;
  toastLevels.length = 0;
  kas.edits.length = 0;
  for (const fn of [kas.add, kas.reindex, kas.cancel, kas.remove, kas.clear]) {
    fn.mockClear();
  }
  kas.confirmRemove.mockClear();
  kas.confirmClear.mockClear();
});

describe("handleTypedCommand", () => {
  function seedConversation(): void {
    store.setSessions([
      {
        id: "c1",
        name: "test",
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
        turn_count: 1,
        has_more: false,
        working_label: "Thinking",
      },
    ]);
  }

  it("claims /compact and dispatches the native verb", () => {
    seedConversation();
    expect(handleTypedCommand("c1", "/compact")).toBe(true);
    expect(dispatch).toHaveBeenCalledWith({ chatID: "c1" });
  });

  it("tolerates surrounding whitespace and case", () => {
    seedConversation();
    expect(handleTypedCommand("c1", "  /COMPACT  ")).toBe(true);
    expect(dispatch).toHaveBeenCalledTimes(1);
  });

  // Mid-turn the server puts the press on the run order, which runs it when the turn ends.
  it("dispatches /compact mid-turn", () => {
    seedConversation();
    setBusy("c1", true);
    expect(handleTypedCommand("c1", "/compact")).toBe(true);
    expect(dispatch).toHaveBeenCalledExactlyOnceWith({ chatID: "c1" });
    expect(toasts).toEqual([]);
  });

  // kiro-cli's own summary inside a running turn sets the header's compacting; the server queues the press behind
  // that turn.
  it("dispatches /compact during kiro-cli's summary inside a turn", () => {
    seedConversation();
    store.upsertHeader({
      id: "c1",
      name: "test",
      run: runAt(++runVersion, [turnEntry("t-live")], { cancel: "t-live", send: "steer" }),
      usage: { context_pct: 0, context_size: 0, credits: 0, last_turn_ms: 0 },
      turn_count: 1,
      created_at: 0,
      updated_at: 0,
      compacting: true,
    });
    expect(handleTypedCommand("c1", "/compact")).toBe(true);
    expect(dispatch).toHaveBeenCalledExactlyOnceWith({ chatID: "c1" });
    expect(toasts).toEqual([]);
  });

  it("refuses /compact while a compaction waits on the run order", () => {
    seedConversation();
    store.applyRun(
      "c1",
      runAt(++runVersion, [turnEntry("t-live"), compactionEntry("compact-1")], {
        cancel: "t-live",
        send: "steer",
      }),
    );
    expect(handleTypedCommand("c1", "/compact")).toBe(true);
    expect(dispatch).not.toHaveBeenCalled();
    expect(toasts).toEqual(["A compaction is already queued."]);
  });

  it("refuses /compact while the chat's compaction runs", () => {
    seedConversation();
    store.upsertHeader({
      id: "c1",
      name: "test",
      run: runAt(++runVersion, []),
      usage: { context_pct: 0, context_size: 0, credits: 0, last_turn_ms: 0 },
      turn_count: 1,
      created_at: 0,
      updated_at: 0,
      compacting: true,
    });
    expect(handleTypedCommand("c1", "/compact")).toBe(true);
    expect(dispatch).not.toHaveBeenCalled();
    expect(toasts).toEqual(["The context is already being compacted."]);
  });

  it("refuses /compact on a chat with no conversation", () => {
    store.setSessions([]);
    expect(handleTypedCommand("c1", "/compact")).toBe(true);
    expect(dispatch).not.toHaveBeenCalled();
    expect(toasts).toEqual(["Send a message first, then compact the conversation"]);
  });

  // kiro-cli's /compact <text> sends the text as the summary's instructions.
  it("claims /compact <text> and compacts with it", () => {
    seedConversation();
    expect(handleTypedCommand("c1", "/compact   keep the API notes  ")).toBe(true);
    expect(dispatch).toHaveBeenCalledExactlyOnceWith({
      chatID: "c1",
      instructions: "keep the API notes",
    });
  });

  // KAS caps the instructions at 4000 UTF-16 units, a JS string's length.
  it("refuses /compact <text> past 4000 characters and keeps it", () => {
    seedConversation();
    const longest = `/compact ${"é".repeat(4000)}`;
    const over = `/compact ${"😀".repeat(2000)}x`;
    expect(handleTypedCommand("c1", over)).toBe(false);
    expect(dispatch).not.toHaveBeenCalled();
    expect(terminalCommandRefusal(over)).toEqual({
      notice:
        "marotte's /compact takes instructions of at most 4000 characters, so this was not sent to the agent.",
      keepText: true,
    });
    expect(handleTypedCommand("c1", longest)).toBe(true);
    expect(dispatch).toHaveBeenCalledOnce();
  });

  it("refuses /compact <text> while a compaction waits and keeps the text", async () => {
    seedConversation();
    store.applyRun(
      "c1",
      runAt(++runVersion, [turnEntry("t-live"), compactionEntry("compact-1")], {
        cancel: "t-live",
        send: "steer",
      }),
    );
    giveBackComposerText.mockClear();
    expect(handleTypedCommand("c1", "/compact keep the API notes")).toBe(true);
    expect(dispatch).not.toHaveBeenCalled();
    expect(toasts).toEqual(["A compaction is already queued."]);
    await vi.waitFor(() => {
      expect(giveBackComposerText).toHaveBeenCalledExactlyOnceWith(
        "c1",
        "/compact keep the API notes",
      );
    });
  });

  it("gives /compact <text> back when the server refuses the compaction", async () => {
    seedConversation();
    kas.compactOutcome = { status: "error", error: { status: 409, code: "compact_queued" } };
    giveBackComposerText.mockClear();
    expect(handleTypedCommand("c1", "/compact keep the API notes")).toBe(true);
    expect(dispatch).toHaveBeenCalledOnce();
    await vi.waitFor(() => {
      expect(giveBackComposerText).toHaveBeenCalledExactlyOnceWith(
        "c1",
        "/compact keep the API notes",
      );
    });
  });

  it("keeps nothing back when the server takes /compact <text>", async () => {
    seedConversation();
    giveBackComposerText.mockClear();
    expect(handleTypedCommand("c1", "/compact keep the API notes")).toBe(true);
    expect(dispatch).toHaveBeenCalledOnce();
    // A macrotask: the outcome's handler and any lazy import have run by then.
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(giveBackComposerText).not.toHaveBeenCalled();
  });

  // `/rewind` is a command; `/rewind the auth change` is a sentence that begins with
  // one, and guessing which was meant is how a table like this starts lying.
  it("does not claim a verb with arguments", () => {
    expect(handleTypedCommand("c1", "/rewind the auth change")).toBe(false);
    expect(dispatch).not.toHaveBeenCalled();
  });

  it.each([
    ["ordinary prose", "please compact the context"],
    ["a bare slash", "/"],
    ["an unknown verb", "/frobnicate"],
    ["a path that looks like a command", "/usr/bin/env"],
    ["empty", ""],
  ])("falls through for %s", (_desc, text) => {
    expect(handleTypedCommand("c1", text)).toBe(false);
    expect(dispatch).not.toHaveBeenCalled();
  });

  // Slash text KAS parses itself must reach KAS. marotte deliberately does not
  // enumerate that list — it is KAS's and it moves.
  it("leaves other slash commands to KAS", () => {
    expect(handleTypedCommand("c1", "/goal")).toBe(false);
    expect(dispatch).not.toHaveBeenCalled();
  });

  it("does not claim a name the table only inherits", () => {
    expect(handleTypedCommand("c1", "/constructor")).toBe(false);
    expect(handleTypedCommand("c1", "/toString")).toBe(false);
  });

  it("refuses /tangent on a chat with no conversation", () => {
    expect(handleTypedCommand("c-none", "/tangent")).toBe(true);
    expect(toasts).toEqual(["Send a message first, then start a tangent from it"]);
    expect(toastChats).toEqual(["c-none"]);
  });

  it("refuses without a chat", () => {
    expect(handleTypedCommand("", "/compact")).toBe(false);
    expect(dispatch).not.toHaveBeenCalled();
  });
});

describe("handleTypedCommand /memories", () => {
  beforeEach(() => {
    applyRoute.mockClear();
  });

  it("says Memory is off instead of opening Docs", async () => {
    memoryMode.value = "off";
    expect(handleTypedCommand("c1", "/memories")).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual([
        "Memory is off. Turn it on in Settings > General to review memories.",
      ]);
    });
    expect(toastChats).toEqual(["c1"]);
    expect(applyRoute).not.toHaveBeenCalled();
  });

  it.each([
    ["Memory is on", "learn"],
    ["the settings cannot be read", null],
  ])("opens Docs on Memories when %s", async (_desc, mode) => {
    memoryMode.value = mode;
    expect(handleTypedCommand("c1", "/memories")).toBe(true);
    await vi.waitFor(() => {
      expect(applyRoute).toHaveBeenCalledWith({ kind: "docs", tab: "memories" });
    });
    expect(toasts).toEqual([]);
  });
});

// The real shared read, the network held: a read older than settings the page already holds must not decide.
describe("handleTypedCommand /memories over the shared settings read", () => {
  let gets: ((revision: number, mode: string) => void)[] = [];

  beforeEach(() => {
    applyRoute.mockClear();
    gets = [];
    persist.__testResetTracking();
    memoryMode.shared = true;
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            gets.push((revision, mode) => {
              resolve(
                Response.json(
                  settingsPayload({ settings_revision: revision, memory: { mode, lock: null } }),
                ),
              );
            });
          }),
      ),
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    memoryMode.shared = false;
  });

  it("decides from the read sent after a newer settings event, not the older one it joined", async () => {
    void persist.loadSettings();
    persist.noteSettingsEvent({ settings_epoch: 0, settings_revision: 2 });
    void persist.refreshSettings();
    expect(handleTypedCommand("c1", "/memories")).toBe(true);
    await vi.waitFor(() => {
      expect(gets).toHaveLength(1);
    });
    gets[0]?.(1, "learn");
    await vi.waitFor(() => {
      expect(gets).toHaveLength(2);
    });
    gets[1]?.(2, "off");
    await vi.waitFor(() => {
      expect(toasts).toEqual([
        "Memory is off. Turn it on in Settings > General to review memories.",
      ]);
    });
    expect(applyRoute).not.toHaveBeenCalled();
  });

  it("opens Memories as for an unread setting when the read answers below the held revision", async () => {
    expect(persist.adoptSettings(settingsPayload({ settings_revision: 2 }))).toBe(true);
    expect(handleTypedCommand("c1", "/memories")).toBe(true);
    await vi.waitFor(() => {
      expect(gets).toHaveLength(1);
    });
    gets[0]?.(1, "off");
    await vi.waitFor(() => {
      expect(applyRoute).toHaveBeenCalledWith({ kind: "docs", tab: "memories" });
    });
    expect(toasts).toEqual([]);
  });
});

// `/drop` is the one verb that asks the engine for nothing. That is its whole
// contract, so the tests assert BOTH halves: the composer leaves steer mode, and
// no command travels.
describe("handleTypedCommand /drop", () => {
  function seedThinking(...ids: string[]): void {
    store.setSessions(
      ids.map((id) => ({
        id,
        name: "test",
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
        thinking: false,
        working_label: "Thinking",
      })),
    );
    store.setActive(ids[0] ?? "");
    for (const id of ids) {
      setBusy(id, true);
    }
  }

  it("refuses /rewind mid-turn", () => {
    seedThinking("c1");
    expect(handleTypedCommand("c1", "/rewind")).toBe(true);
    expect(toasts).toEqual(["Rewind is unavailable while the agent is working."]);
    expect(toastChats).toEqual(["c1"]);
  });

  it("returns the composer to prompt mode", () => {
    seedThinking("c1");
    expect(store.isBusy("c1")).toBe(true);
    expect(handleTypedCommand("c1", "/drop")).toBe(true);
    // This is what makes the next Send a PROMPT rather than a steer: submit.ts
    // branches on exactly this read.
    expect(store.isBusy("c1")).toBe(false);
  });

  // A turn the server states in flight (one the agent started, or one whose close never arrived) is what `isBusy`
  // reads besides the run order, so `/drop` has to waive it too.
  it("returns the composer to prompt mode beside an open turn that never streamed", () => {
    seedThinking("c1");
    setBusy("c1", false);
    store.openTurn("c1", {
      id: "t-wake-open",
      turn: "t-wake",
      kind: "turn_open",
      seq: 0,
      ts: 1,
      payload: { source: "wire_turn_start", n: 1 },
    });
    stateLive("c1", true);
    expect(store.isBusy("c1")).toBe(true);
    expect(handleTypedCommand("c1", "/drop")).toBe(true);
    expect(store.isBusy("c1")).toBe(false);
    expect(toasts.at(-1)).toContain("not told to stop");
  });

  it("dispatches no command, so it needs nothing from the engine", () => {
    seedThinking("c1");
    handleTypedCommand("c1", "/drop");
    expect(dispatch).not.toHaveBeenCalled();
  });

  it("says the agent was not told to stop", () => {
    seedThinking("c1");
    handleTypedCommand("c1", "/drop");
    expect(toasts.at(-1)).toContain("not told to stop");
  });

  it("claims the verb on an idle chat rather than sending it to the model", () => {
    seedThinking("c1");
    setBusy("c1", false);
    expect(handleTypedCommand("c1", "/drop")).toBe(true);
    expect(toasts.at(-1)).toContain("No turn is running");
  });

  it("touches only the named chat", () => {
    seedThinking("c1", "c2");
    handleTypedCommand("c2", "/drop");
    expect(store.isBusy("c1")).toBe(true);
    expect(store.isBusy("c2")).toBe(false);
  });

  it("does not claim /drop with arguments", () => {
    seedThinking("c1");
    expect(handleTypedCommand("c1", "/drop this turn")).toBe(false);
    expect(store.isBusy("c1")).toBe(true);
  });
});

describe("handleTypedCommand /tangent merge", () => {
  function seed(tangent: boolean): void {
    store.setSessions([
      {
        id: "c1",
        name: "test",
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
        turn_count: 1,
        has_more: false,
        working_label: "Thinking",
        tangent,
      },
    ]);
    store.setActive("c1");
  }

  it("claims the two-word verb with any spacing, and explains itself on an ordinary chat", () => {
    seed(false);
    expect(handleTypedCommand("c1", "/tangent   MERGE")).toBe(true);
    expect(toasts).toEqual([
      "This chat has no parent chat to merge into. Start a tangent with /tangent.",
    ]);
  });

  it("refuses mid-turn rather than queueing a summary behind the turn", () => {
    seed(true);
    setBusy("c1", true);
    expect(handleTypedCommand("c1", "/tangent merge")).toBe(true);
    expect(toasts).toEqual(["Wait for this turn to finish, then merge."]);
  });

  it("still leaves a sentence that starts with the verb alone", () => {
    seed(true);
    expect(handleTypedCommand("c1", "/tangent merge it all")).toBe(false);
  });
});

describe("handleTypedCommand /clear", () => {
  beforeEach(() => {
    createSession.mockClear();
  });

  it("claims /clear and opens a new chat", async () => {
    expect(handleTypedCommand("c1", "/clear")).toBe(true);
    await vi.waitFor(() => {
      expect(createSession).toHaveBeenCalledTimes(1);
    });
  });

  it("claims /clear mid-turn and leaves the running turn alone", async () => {
    store.setSessions([
      {
        id: "c1",
        name: "test",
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
        turn_count: 1,
        has_more: false,
        working_label: "Thinking",
      },
    ]);
    setBusy("c1", true);
    expect(handleTypedCommand("c1", "/CLEAR")).toBe(true);
    await vi.waitFor(() => {
      expect(createSession).toHaveBeenCalledTimes(1);
    });
    expect(store.isBusy("c1")).toBe(true);
    expect(dispatch).not.toHaveBeenCalled();
  });

  it("does not claim /clear with arguments", async () => {
    expect(handleTypedCommand("c1", "/clear the cache")).toBe(false);
    await Promise.resolve();
    expect(createSession).not.toHaveBeenCalled();
  });
});

// kiro-cli's inspect commands open the control that already draws their state.
describe("handleTypedCommand inspect verbs", () => {
  function seed(thinking: boolean): void {
    store.setSessions([
      {
        id: "c1",
        name: "test",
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
        turn_count: 1,
        has_more: false,
        working_label: "Thinking",
      },
    ]);
    setBusy("c1", thinking);
  }

  beforeEach(() => {
    for (const fn of [
      owners.openModelCard,
      owners.pickModel,
      owners.openModeCard,
      owners.openContextCard,
      owners.openSetting,
      owners.setComposerValue,
      applyRoute,
    ]) {
      fn.mockClear();
    }
    owners.models = [
      { model_id: "model-b-4.5", model_name: "Model B 4.5" },
      { model_id: "auto", model_name: "Auto" },
    ];
    seed(false);
  });

  it("opens the model card on /model and sends nothing", async () => {
    expect(handleTypedCommand("c1", "/model")).toBe(true);
    await vi.waitFor(() => {
      expect(owners.openModelCard).toHaveBeenCalledTimes(1);
    });
    expect(owners.pickModel).not.toHaveBeenCalled();
    expect(dispatch).not.toHaveBeenCalled();
    expect(toasts).toEqual([]);
  });

  it("opens the mode card on /agent", async () => {
    expect(handleTypedCommand("c1", "/Agent")).toBe(true);
    await vi.waitFor(() => {
      expect(owners.openModeCard).toHaveBeenCalledTimes(1);
    });
  });

  it.each(["/context", "/usage", "/stats"])("opens the context card on %s", async (text) => {
    expect(handleTypedCommand("c1", text)).toBe(true);
    await vi.waitFor(() => {
      expect(owners.openContextCard).toHaveBeenCalledTimes(1);
    });
    expect(toasts).toEqual([]);
  });

  // The composer clears its box right after a consumed send, so the `/` lands after that clear.
  it("puts / in the composer on /help, after the send clears the box", async () => {
    expect(handleTypedCommand("c1", "/help")).toBe(true);
    owners.setComposerValue("");
    await vi.waitFor(() => {
      expect(owners.setComposerValue.mock.calls).toEqual([[""], ["/"]]);
    });
  });

  it("opens Settings on Permissions for /tools", async () => {
    expect(handleTypedCommand("c1", "/tools")).toBe(true);
    await vi.waitFor(() => {
      expect(applyRoute).toHaveBeenCalledWith({ kind: "settings", tab: "permissions" });
    });
  });

  it("opens MCP integrations in Settings > Tools for /mcp", async () => {
    expect(handleTypedCommand("c1", "/mcp")).toBe(true);
    await vi.waitFor(() => {
      expect(owners.openSetting).toHaveBeenCalledWith("tools", "mcp-section");
    });
  });

  it("picks a listed model on /model <id>, matching the id in any case", async () => {
    expect(handleTypedCommand("c1", "/model  Model-B-4.5 ")).toBe(true);
    await vi.waitFor(() => {
      expect(owners.pickModel).toHaveBeenCalledWith("model-b-4.5", "c1");
    });
    expect(owners.openModelCard).not.toHaveBeenCalled();
    expect(toasts).toEqual(["Model set to model-b-4.5."]);
  });

  it("says a mid-turn /model <id> applies when the turn ends", async () => {
    seed(true);
    expect(handleTypedCommand("c1", "/model auto")).toBe(true);
    await vi.waitFor(() => {
      expect(owners.pickModel).toHaveBeenCalledWith("auto", "c1");
    });
    expect(toasts).toEqual(["The model switches to auto when this turn ends."]);
  });

  it("leaves /model <unlisted> to its refusal, which names the id and keeps the text", () => {
    expect(handleTypedCommand("c1", "/model model-e-9")).toBe(false);
    expect(owners.pickModel).not.toHaveBeenCalled();
    expect(terminalCommandRefusal("/model model-e-9")).toEqual({
      notice: "No model named model-e-9 is in the model list, so this was not sent to the agent.",
      keepText: true,
    });
  });

  it("does not match a model name, only its id", () => {
    expect(handleTypedCommand("c1", "/model Model B 4.5")).toBe(false);
    expect(owners.pickModel).not.toHaveBeenCalled();
  });

  it("leaves /agent create foo to its refusal, which keeps the text", () => {
    expect(handleTypedCommand("c1", "/agent create foo")).toBe(false);
    expect(owners.openModeCard).not.toHaveBeenCalled();
    expect(terminalCommandRefusal("/agent create foo")).toEqual({
      notice:
        "marotte's /agent takes no arguments, so this was not sent to the agent. Switch modes and agents with the mode pill in the prompt bar.",
      keepText: true,
    });
  });
});

describe("terminalCommandRefusal", () => {
  it("names marotte's control for a kiro-cli command it has one for", () => {
    expect(terminalCommandRefusal("/effort")).toEqual({
      notice:
        "marotte has no /effort, so it was not sent to the agent. Switch the model and reasoning effort with the model pill in the prompt bar.",
      keepText: false,
    });
    expect(terminalCommandRefusal("  /HOOKS ")?.notice).toContain("Hooks tab of Kiro docs");
  });

  it("says only that it was not sent when marotte has no counterpart", () => {
    expect(terminalCommandRefusal("/feedback")?.notice).toBe(
      "marotte has no /feedback, so it was not sent to the agent.",
    );
  });

  it.each([
    ["/effort high", "effort"],
    ["/chat resume", "chat"],
    ["/code init", "code"],
  ])("refuses %s by its first word and keeps the text", (text, name) => {
    const refusal = terminalCommandRefusal(text);
    expect(refusal?.notice).toMatch(new RegExp(`^marotte has no /${name}, so it was not sent`));
    expect(refusal?.keepText).toBe(true);
  });

  it.each([
    ["/agent swap x", "agent"],
    ["/usage --billing", "usage"],
    ["/stats reset", "stats"],
    ["/help me", "help"],
    ["/tools trust-all", "tools"],
    ["/MCP list", "mcp"],
  ])("refuses %s, an argument form of a verb marotte serves bare", (text, name) => {
    const refusal = terminalCommandRefusal(text);
    expect(refusal?.notice).toMatch(
      new RegExp(`^marotte's /${name} takes no arguments, so this was not sent`),
    );
    expect(refusal?.keepText).toBe(true);
  });

  it("leaves the argument form of a verb that takes sentences to the agent", () => {
    expect(terminalCommandRefusal("/rewind the auth change")).toBeNull();
  });

  it.each([
    ["a name kiro-cli does not define", "/frobnicate"],
    ["a command KAS parses", "/goal"],
    ["prose", "help me with this"],
    ["prose that names a command later", "please run /model"],
    ["a name the table only inherits", "/constructor"],
    ["a path", "/model/weights.bin"],
    ["a bare slash", "/"],
  ])("answers nothing for %s", (_desc, text) => {
    expect(terminalCommandRefusal(text)).toBeNull();
  });

  it("never shadows a verb marotte serves", () => {
    for (const { name } of MAROTTE_COMMANDS) {
      expect(terminalCommandRefusal(`/${name}`), name).toBeNull();
    }
  });
});

// `/context` forms run KAS's own context verb on the chat's session and show its answer as notices.
describe("handleTypedCommand /context forms", () => {
  function answer(value: unknown): void {
    kas.editOutcome = { status: "success", value };
  }

  it("runs /context add <path> through editContext and shows KAS's message", async () => {
    answer({
      lines: [
        { path: "/w/docs/spec.md", message: "Added '/w/docs/spec.md' to context", success: true },
      ],
    });
    expect(handleTypedCommand("c1", "/context add docs/spec.md")).toBe(true);
    expect(kas.edits).toEqual([
      { chatID: "c1", subcommand: "add", paths: ["docs/spec.md"], force: false },
    ]);
    await vi.waitFor(() => {
      expect(toasts).toEqual(["Added '/w/docs/spec.md' to context"]);
    });
    expect(toastLevels).toEqual(["info"]);
    expect(terminalCommandRefusal("/context add docs/spec.md")).not.toBeNull();
  });

  it("parses quotes and --force on /context add", () => {
    answer({ lines: [] });
    expect(handleTypedCommand("c1", `/context ADD "my file.md" --force 'b c.md' -f`)).toBe(true);
    expect(kas.edits).toEqual([
      { chatID: "c1", subcommand: "add", paths: ["my file.md", "b c.md"], force: true },
    ]);
  });

  it("sends a quoted flag as a path, and rm as remove", () => {
    answer({ lines: [] });
    expect(handleTypedCommand("c1", `/context rm "--force"`)).toBe(true);
    expect(kas.edits).toEqual([
      { chatID: "c1", subcommand: "remove", paths: ["--force"], force: false },
    ]);
  });

  it("shows a batch as one notice in order, an error when any line was refused", async () => {
    answer({
      lines: [
        { path: "/w/a", message: "Path not found: /w/a", success: false },
        { path: "/w/b", message: "Added '/w/b' to context", success: true },
        { path: "/w/*.md", message: "Not sent: name each file.", success: false },
      ],
    });
    expect(handleTypedCommand("c1", "/context add a b *.md")).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual([
        "/w/a: Path not found: /w/a; /w/b: Added '/w/b' to context; /w/*.md: Not sent: name each file.",
      ]);
    });
    expect(toastLevels).toEqual(["error"]);
  });

  // A generic failure that mentions a path the batch also names still says which line failed.
  it("labels each batch line with its own path", async () => {
    const generic = "Could not change the context; try /context show.";
    answer({
      lines: [
        { path: "/", message: generic, success: false },
        { path: "/context", message: generic, success: false },
      ],
    });
    notices.real = true;
    onTestFinished(() => {
      notices.real = false;
    });
    expect(handleTypedCommand("c1", "/context add / /context")).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual([`/: ${generic}; /context: ${generic}`]);
    });
    await vi.waitFor(() => {
      expect(document.body.textContent).toContain(`/: ${generic}; /context: ${generic}`);
    });
  });

  // The toast stack holds 3 visible and 20 queued, so a notice per path would drop most of a 40-path batch.
  it("keeps every result of a full 40-path batch", async () => {
    const lines = Array.from({ length: 40 }, (_, i) => ({
      path: `/w/f${String(i)}`,
      message: `Added '/w/f${String(i)}' to context`,
      success: true,
    }));
    answer({ lines });
    expect(
      handleTypedCommand("c1", `/context add ${lines.map((_, i) => `f${String(i)}`).join(" ")}`),
    ).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toHaveLength(1);
    });
    for (const l of lines) {
      expect(toasts[0]).toContain(l.message);
    }
  });

  it("lists the pinned files on /context show, a missing one marked", async () => {
    answer({
      lines: [{ message: "", success: true }],
      entries: [
        { path: "docs/a.md", category: "file", matched: true },
        { path: "later.md", category: "file", matched: false },
      ],
    });
    expect(handleTypedCommand("c1", "/context show")).toBe(true);
    expect(kas.edits).toEqual([{ chatID: "c1", subcommand: "show", paths: [], force: false }]);
    await vi.waitFor(() => {
      expect(toasts).toEqual(["Pinned to this chat's context: docs/a.md, later.md (not found)."]);
    });
  });

  it("counts the pinned files past the tenth", async () => {
    const entries = Array.from({ length: 12 }, (_, i) => ({
      path: `f${String(i)}`,
      category: "file",
      matched: true,
    }));
    answer({ lines: [{ message: "", success: true }], entries });
    expect(handleTypedCommand("c1", "/context show")).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual([
        "Pinned to this chat's context: f0, f1, f2, f3, f4, f5, f6, f7, f8, f9, and 2 more.",
      ]);
    });
  });

  it("says nothing is pinned on an empty /context show", async () => {
    answer({ lines: [{ message: "", success: true }] });
    expect(handleTypedCommand("c1", "/context show")).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual([
        "No files are pinned to this chat's context. Pin one with /context add <path>.",
      ]);
    });
  });

  it("shows a refused edit in the server's words", async () => {
    kas.editOutcome = {
      status: "error",
      error: { message: "this Bot's context is its memory file", status: 409 },
    };
    expect(handleTypedCommand("c1", "/context clear")).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual(["This Bot's context is its memory file"]);
    });
    expect(toastLevels).toEqual(["error"]);
  });

  it.each([
    "/context frob",
    "/context add",
    "/context remove --force",
    "/context clear now",
    "/context show -f",
    `/context add "unclosed`,
    `/context "add" a.md`,
  ])("refuses /context words it does not take and keeps the text: %s", (text) => {
    expect(handleTypedCommand("c1", text)).toBe(false);
    expect(kas.edits).toEqual([]);
    expect(terminalCommandRefusal(text)).toEqual({
      notice:
        "marotte's /context takes add <path>, remove <path>, clear or show, so this was not sent to the agent. /context alone shows this chat's context use.",
      keepText: true,
    });
  });
});

// `/knowledge` forms run the Custom instructions panel's own actions and confirms.
describe("handleTypedCommand /knowledge forms", () => {
  beforeEach(() => {
    owners.openSetting.mockClear();
  });

  it.each(["/knowledge", "/Knowledge show"])("opens the knowledge list on %s", async (text) => {
    expect(handleTypedCommand("c1", text)).toBe(true);
    await vi.waitFor(() => {
      expect(owners.openSetting).toHaveBeenCalledWith("instructions", "knowledge-section");
    });
    expect(terminalCommandRefusal("/knowledge")).toBeNull();
  });

  it("adds a path, its name left to the server, and shows the server's message", async () => {
    kas.add.mockReturnValueOnce({ status: "success", value: { message: "Indexing 'docs'" } });
    expect(handleTypedCommand("c1", "/knowledge add docs")).toBe(true);
    expect(kas.add).toHaveBeenCalledWith({ path: "docs" });
    await vi.waitFor(() => {
      expect(toasts).toEqual(["Indexing 'docs'"]);
    });
  });

  it("adds a named base, a quoted name one word", () => {
    expect(handleTypedCommand("c1", `/knowledge add "Project docs" refs/book`)).toBe(true);
    expect(kas.add).toHaveBeenCalledWith({ name: "Project docs", path: "refs/book" });
  });

  it("shows a refused add in the server's words", async () => {
    kas.add.mockReturnValueOnce({
      status: "error",
      error: { message: "path does not exist", status: 400 },
    });
    expect(handleTypedCommand("c1", "/knowledge add nope")).toBe(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual(["Path does not exist"]);
    });
    expect(toastLevels).toEqual(["error"]);
  });

  it("routes update and cancel by name", () => {
    expect(handleTypedCommand("c1", "/knowledge update docs")).toBe(true);
    expect(handleTypedCommand("c1", "/knowledge cancel docs")).toBe(true);
    expect(kas.reindex).toHaveBeenCalledWith({ name: "docs" });
    expect(kas.cancel).toHaveBeenCalledWith({ name: "docs" });
  });

  it("routes /knowledge forms to the panel's actions and confirms", async () => {
    let answerClear: (ok: boolean) => void = () => undefined;
    kas.confirmClear.mockImplementationOnce(
      () =>
        new Promise<boolean>((resolve) => {
          answerClear = resolve;
        }),
    );
    expect(handleTypedCommand("c1", "/knowledge clear")).toBe(true);
    await vi.waitFor(() => {
      expect(kas.confirmClear).toHaveBeenCalledTimes(1);
    });
    expect(toasts).toEqual([]);
    answerClear(true);
    await vi.waitFor(() => {
      expect(toasts).toEqual(["Removed every knowledge base."]);
    });

    expect(handleTypedCommand("c1", "/knowledge remove docs")).toBe(true);
    await vi.waitFor(() => {
      expect(kas.confirmRemove).toHaveBeenCalledWith("docs");
    });
    expect(kas.remove).not.toHaveBeenCalled();
    expect(kas.clear).not.toHaveBeenCalled();
  });

  it("says nothing when the confirm is declined", async () => {
    kas.confirmRemove.mockResolvedValueOnce(false);
    expect(handleTypedCommand("c1", "/knowledge remove docs")).toBe(true);
    await vi.waitFor(() => {
      expect(kas.confirmRemove).toHaveBeenCalledTimes(1);
    });
    await Promise.resolve();
    expect(toasts).toEqual([]);
  });

  it.each([
    "/knowledge frob",
    "/knowledge add",
    "/knowledge add a b c",
    "/knowledge remove",
    "/knowledge update a b",
    "/knowledge clear all",
    "/knowledge show docs",
  ])("refuses /knowledge words it does not take and keeps the text: %s", (text) => {
    expect(handleTypedCommand("c1", text)).toBe(false);
    expect(kas.add).not.toHaveBeenCalled();
    expect(terminalCommandRefusal(text)).toEqual({
      notice:
        "marotte's /knowledge takes add [<name>] <path>, update <name>, remove <name>, cancel <name>, clear or show, so this was not sent to the agent.",
      keepText: true,
    });
  });
});
