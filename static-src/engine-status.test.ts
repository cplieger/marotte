import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type * as ApiClient from "./api-client.js";
import type * as BannerStack from "./banner-stack.js";
import type * as Confirm from "./confirm.js";
import type { Confirmation } from "./confirm.js";
import type * as SettingsActions from "./actions/settings.js";
import type { EngineBusy, EngineStatus } from "./wire/types.gen.js";
import indexHtml from "../static/index.html?raw";

vi.mock("./banner-stack.js", async (importOriginal) => ({
  ...(await importOriginal<typeof BannerStack>()),
  showBanner: vi.fn(),
  clearBannerCodes: vi.fn(),
}));

const { mockConfirm, mockRestart, mockGet } = vi.hoisted(() => ({
  mockConfirm: vi.fn<(q: Confirmation) => Promise<boolean>>(),
  mockRestart: vi.fn<(args: undefined) => Promise<unknown>>(),
  mockGet: vi.fn<(path: string) => Promise<unknown>>(),
}));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: mockConfirm,
}));
vi.mock("./actions/settings.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SettingsActions>()),
  restartEngine: { dispatch: mockRestart },
}));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTyped: mockGet,
}));

import {
  adoptEngineStatus,
  initEngineStatus,
  isNewerStatus,
  paintEngineRows,
  reasonRow,
  reconcileEngineStatus,
  requestRestart,
  restartConfirmText,
  restartPendingText,
} from "./engine-status.js";
import { showBanner, clearBannerCodes } from "./banner-stack.js";
import { BUS_ENGINE_READY, onBus } from "./bus.js";

const mockedShow = vi.mocked(showBanner);
const mockedClear = vi.mocked(clearBannerCodes);

const BOOT = 1_760_000_000_000;
let boot = BOOT;
let seq = 0;

/** A status newer than every one built before it, unless `over` names its version. */
function status(over: Partial<EngineStatus> = {}): EngineStatus {
  seq += 1;
  return {
    version: { boot_ms: boot, seq },
    since: "2026-10-16T00:00:00Z",
    state: "ready",
    busy: { turns: [], runs: [], jobs: [] },
    restart: { pending: false, reasons: [], config_unreadable: false },
    unavailable: false,
    untrusted: false,
    ...over,
  };
}

/** The banner codes shown so far, in call order. */
function shownCodes(): string[] {
  return mockedShow.mock.calls.map((c) => c[1]);
}

function openRead(): (s: EngineStatus | null) => void {
  let answer: (s: EngineStatus | null) => void = () => undefined;
  mockGet.mockReturnValueOnce(
    new Promise((resolve) => {
      answer = resolve;
    }),
  );
  return (s) => {
    answer(s);
  };
}

function settingsRow(controlID: string): string {
  return `<div class="section-option"><input id="${controlID}" aria-describedby="${controlID}-hint"><div><p class="section-hint" id="${controlID}-hint">About it.</p></div></div>`;
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("a status that brings the engine to ready", () => {
  it("emits the ready event from another state or from none shown, never from ready", async () => {
    const seen = vi.fn();
    const off = onBus(BUS_ENGINE_READY, seen);
    try {
      adoptEngineStatus(status({ state: "down" }));
      seen.mockClear();
      adoptEngineStatus(status());
      expect(seen, "down, then ready").toHaveBeenCalledTimes(1);
      adoptEngineStatus(status());
      expect(seen, "ready, then ready").toHaveBeenCalledTimes(1);
      adoptEngineStatus(status({ state: "starting" }));
      const stale = status();
      adoptEngineStatus(status({ state: "restarting" }));
      adoptEngineStatus(stale);
      expect(seen, "an older ready status is not adopted").toHaveBeenCalledTimes(1);
      adoptEngineStatus(status({ state: "down" }));
      expect(seen, "restarting, then down").toHaveBeenCalledTimes(1);
      const answer = openRead();
      const reconciled = reconcileEngineStatus(new AbortController().signal);
      answer(status());
      await reconciled;
      expect(seen, "none shown, then ready").toHaveBeenCalledTimes(2);
    } finally {
      off();
    }
  });
});

describe("engine banner", () => {
  it("shows the pending banner with Restart now only while a restart is pending", () => {
    adoptEngineStatus(
      status({
        restart: { pending: true, reasons: ["knowledge_enabled"], config_unreadable: false },
      }),
    );
    expect(shownCodes()).toEqual(["engine_restart_pending"]);
    const [chatID, , message, , dismissible, link] = mockedShow.mock.calls[0]!;
    expect(chatID).toBe("*");
    expect(message).toBe(
      "Some settings apply after the agent engine restarts: Knowledge base search. It restarts by itself when nothing is running.",
    );
    expect(dismissible, "a pending change is a persistent indicator").toBe(false);
    expect(link?.label).toBe("Restart now");

    mockedShow.mockClear();
    adoptEngineStatus(status());
    expect(shownCodes(), "nothing pending shows nothing").toEqual([]);
    expect(mockedClear).toHaveBeenCalledWith("*", ["engine_restart_pending"]);
  });

  it("keeps the pending banner and its Restart now while config.json cannot be read", () => {
    adoptEngineStatus(
      status({
        restart: { pending: true, reasons: ["knowledge_enabled"], config_unreadable: true },
      }),
    );
    expect(shownCodes()).toEqual(["engine_restart_pending"]);
    const [, , message, , , link] = mockedShow.mock.calls[0]!;
    expect(message).toContain("config.json cannot be read, so the restart waits.");
    expect(message).toContain("Knowledge base search");
    expect(link?.label).toBe("Restart now");
  });

  for (const state of ["restarting", "down"] as const) {
    it(`says the engine is restarting, with no button, while ${state} with no last exit`, () => {
      adoptEngineStatus(
        status({
          state,
          restart: { pending: true, reasons: ["auto_routing"], config_unreadable: false },
        }),
      );
      expect(mockedShow).toHaveBeenCalledTimes(1);
      const [, code, message, , dismissible, link] = mockedShow.mock.calls[0]!;
      expect(code).toBe(state === "down" ? "engine_down" : "engine_restarting");
      expect(message).toBe("The agent engine is restarting.");
      expect(dismissible).toBe(false);
      expect(link, "a restart under way offers no button").toBeUndefined();
      expect(mockedClear.mock.calls.flatMap((c) => c[1])).toContain("engine_restart_pending");
    });
  }

  const at = "2026-10-16T00:00:00Z";
  it.each([
    [
      "no_space",
      "A disk the agent engine writes to is full (no space left on device). Free space, then choose Restart now in Settings.",
    ],
    [
      "task_limit",
      "The container refused the agent engine a new process or thread, usually a pids limit. Raise or remove the limit, then choose Restart now in Settings.",
    ],
    [
      "js_heap_oom",
      "The agent engine ran out of JavaScript memory. Raise Agent engine memory limit in Settings.",
    ],
  ])("names a down engine's %s cause and its remedy", (cause, want) => {
    adoptEngineStatus(
      status({ state: "down", last_exit: { at, reason: "crash", exit: "exit_code=1", cause } }),
    );
    const [, code, message] = mockedShow.mock.calls[0]!;
    expect(code).toBe("engine_down");
    expect(message).toBe(want);
  });

  it("words a failed start's exit status and its unworded cause", () => {
    adoptEngineStatus(
      status({
        state: "down",
        last_exit: {
          at,
          reason: "initialize_failed",
          exit: "exit_code=1",
          cause: "relay_write_timeout",
        },
      }),
    );
    expect(mockedShow.mock.calls[0]![2]).toBe(
      "The agent engine could not start (exit code 1). kiro-cli timed out writing to it.",
    );
  });

  it("words a failed start with no cause by its exit status", () => {
    adoptEngineStatus(
      status({
        state: "down",
        last_exit: { at, reason: "initialize_failed", exit: "exit_code=2" },
      }),
    );
    expect(mockedShow.mock.calls[0]![2]).toBe("The agent engine could not start (exit code 2).");
  });

  it("words a failed start's exit status before its known cause's remedy", () => {
    adoptEngineStatus(
      status({
        state: "down",
        last_exit: { at, reason: "initialize_failed", exit: "exit_code=2", cause: "no_space" },
      }),
    );
    expect(mockedShow.mock.calls[0]![2]).toBe(
      "The agent engine could not start (exit code 2). A disk the agent engine writes to is full (no space left on device). Free space, then choose Restart now in Settings.",
    );
  });

  it("names an untrusted start an older kiro-cli refused and its remedy", () => {
    adoptEngineStatus(
      status({
        state: "down",
        last_exit: {
          at,
          reason: "initialize_failed",
          exit: "exit_code=2",
          cause: "workspace_trust_unsupported",
        },
      }),
    );
    expect(mockedShow.mock.calls[0]![2]).toBe(
      "The agent engine could not start (exit code 2). Workspace trust set to Untrusted needs kiro-cli 3.9.0 or later. Choose Trusted in Settings, or install a newer kiro-cli.",
    );
  });

  it("names a start held because the saved Workspace trust cannot be read", () => {
    adoptEngineStatus(
      status({
        state: "down",
        last_exit: { at, reason: "initialize_failed", cause: "workspace_trust_unknown" },
      }),
    );
    expect(mockedShow.mock.calls[0]![2]).toBe(
      "The agent engine could not start. marotte cannot tell which Workspace trust you chose: config.json cannot be read, or its workspace_trust is neither trusted nor untrusted. The engine starts once config.json reads.",
    );
  });

  it("words a crash with a cause it does not know as restarting", () => {
    adoptEngineStatus(
      status({
        state: "down",
        last_exit: {
          at,
          reason: "crash",
          exit: "signal=killed",
          cause: "relay_write_timeout",
        },
      }),
    );
    expect(mockedShow.mock.calls[0]![2]).toBe("The agent engine is restarting.");
  });

  it("says kiro-cli is missing, never restarting, for an unavailable runtime", () => {
    adoptEngineStatus(status({ state: "down", unavailable: true }));
    const [, code, message] = mockedShow.mock.calls[0]!;
    expect(code).toBe("engine_down");
    expect(message).toBe(
      "kiro-cli is not installed or could not be found, so the agent engine cannot start. /healthz says why.",
    );
  });

  it("clears the restarting banner once the engine is ready again", () => {
    adoptEngineStatus(status());
    expect(mockedClear).toHaveBeenCalledWith("*", ["engine_restarting", "engine_down"]);
  });

  it("keeps the restarting banner through a retry's start until the engine is ready", () => {
    adoptEngineStatus(status({ state: "down" }));
    mockedClear.mockClear();
    mockedShow.mockClear();

    adoptEngineStatus(status({ state: "starting" }));

    const cleared = mockedClear.mock.calls.flatMap((c) => c[1]);
    expect(cleared, "the retry's start took the banner down").not.toContain("engine_down");
    expect(shownCodes(), "the retry's start showed a banner of its own").toEqual([]);
    adoptEngineStatus(status());
    expect(mockedClear).toHaveBeenCalledWith("*", ["engine_restarting", "engine_down"]);
  });

  it("shows no banner while the engine starts at boot", () => {
    adoptEngineStatus(status({ state: "starting" }));
    expect(shownCodes()).toEqual([]);
  });
});

describe("high throughput banner", () => {
  const code = "engine_high_throughput_off";
  const lead = "The agent engine runs without the high throughput optimizations.";

  it("names why the ready engine runs without the optimizations, as a standing warning", () => {
    adoptEngineStatus(status({ high_throughput_off: "node_version" }));
    expect(shownCodes()).toEqual([code]);
    const [chatID, , message, level, dismissible] = mockedShow.mock.calls[0]!;
    expect(chatID).toBe("*");
    expect(message).toBe(
      `${lead} This kiro-cli bundles a Node.js version the optimizations were not tested on, or its Node.js cannot report its version.`,
    );
    expect(level).toBe("warning");
    expect(dismissible, "it stands while the engine runs without them").toBe(false);
  });

  it("still shows the lead for a reason this client does not know", () => {
    adoptEngineStatus(status({ high_throughput_off: "a_newer_reason" }));
    const [, shown, message] = mockedShow.mock.calls[0]!;
    expect(shown).toBe(code);
    expect(message).toBe(lead);
  });

  it("clears once the engine runs with them, and while it is not ready", () => {
    adoptEngineStatus(status({ high_throughput_off: "node_version" }));
    mockedShow.mockClear();
    mockedClear.mockClear();
    adoptEngineStatus(status());
    expect(shownCodes()).toEqual([]);
    expect(mockedClear).toHaveBeenCalledWith("*", [code]);

    adoptEngineStatus(status({ high_throughput_off: "node_version" }));
    mockedShow.mockClear();
    mockedClear.mockClear();
    adoptEngineStatus(status({ state: "restarting", high_throughput_off: "node_version" }));
    expect(shownCodes()).not.toContain(code);
    expect(mockedClear).toHaveBeenCalledWith("*", [code]);
  });
});

describe("status ordering", () => {
  const pending = { pending: true, reasons: ["knowledge_enabled"], config_unreadable: false };

  it("keeps a pending banner when an older GET answer lands after the event", () => {
    const olderGet = status();
    adoptEngineStatus(status({ restart: pending }));
    mockedClear.mockClear();
    adoptEngineStatus(olderGet);
    expect(mockedClear, "the stale answer clears nothing").not.toHaveBeenCalled();
    adoptEngineStatus(status());
    expect(mockedClear).toHaveBeenCalledWith("*", ["engine_restart_pending"]);
  });

  it("takes a newer event over a GET answer adopted first", () => {
    adoptEngineStatus(status());
    mockedShow.mockClear();
    adoptEngineStatus(status({ restart: pending }));
    expect(shownCodes()).toEqual(["engine_restart_pending"]);
  });

  it("takes a later process at any seq and never an earlier one again", () => {
    const held = status();
    const restarted = status({ version: { boot_ms: boot + 5_000, seq: 1 } });
    expect(isNewerStatus(restarted, held)).toBe(true);
    expect(isNewerStatus(held, held), "the same snapshot again is not newer").toBe(false);
    expect(isNewerStatus(held, null)).toBe(true);
    const lateOld = status();
    expect(lateOld.version.seq, "the old process's answer carries a higher seq").toBeGreaterThan(1);
    expect(isNewerStatus(lateOld, restarted), "the replaced process's late answer").toBe(false);
  });

  it("keeps the restarted process's banner when a late answer from the old one lands", () => {
    const oldBoot = boot;
    boot += 10_000;
    adoptEngineStatus(status({ version: { boot_ms: boot, seq: 1 }, restart: pending }));
    mockedClear.mockClear();
    adoptEngineStatus(status({ version: { boot_ms: oldBoot, seq: seq + 1 } }));
    expect(mockedClear, "the replaced process's answer clears nothing").not.toHaveBeenCalled();
    adoptEngineStatus(status());
    expect(mockedClear).toHaveBeenCalledWith("*", ["engine_restart_pending"]);
  });

  /** The read it leaves open stands for the old process's answer to a read asked before the stream reached the
   *  replacement. */
  function reconcileWithOpenRead(): (s: EngineStatus) => Promise<void> {
    const answer = openRead();
    const done = reconcileEngineStatus(new AbortController().signal);
    return async (s) => {
      answer(s);
      await done;
    };
  }

  for (const [name, step] of [
    ["forward", 10_000],
    ["backwards", -10_000],
  ] as const) {
    it(`takes the replacement after a reconcile when the clock moved ${name}, and no late answer from the old process`, async () => {
      const oldBoot = boot;
      const lateOld = reconcileWithOpenRead();
      adoptEngineStatus(status({ restart: pending }));
      expect(shownCodes()).toEqual(["engine_restart_pending"]);

      boot = oldBoot + step;
      mockGet.mockResolvedValueOnce(status({ version: { boot_ms: boot, seq: 1 } }));
      mockedClear.mockClear();
      await reconcileEngineStatus(new AbortController().signal);
      expect(mockedClear, "the replacement's status is painted").toHaveBeenCalledWith("*", [
        "engine_restart_pending",
      ]);

      mockedShow.mockClear();
      await lateOld(status({ version: { boot_ms: oldBoot, seq: seq + 1 }, restart: pending }));
      expect(shownCodes(), "the old process's late answer paints nothing").toEqual([]);

      adoptEngineStatus(status({ version: { boot_ms: boot, seq: 2 }, restart: pending }));
      expect(shownCodes(), "the replacement's next event is taken").toEqual([
        "engine_restart_pending",
      ]);
      boot = Math.max(oldBoot, boot) + 10_000;
    });
  }

  describe("when the reconcile's read fails", () => {
    let host: HTMLDivElement;

    beforeEach(() => {
      host = document.createElement("div");
      host.innerHTML = `${settingsRow("flag-knowledge")}<button id="engine-restart"></button>`;
      document.body.append(host);
    });

    afterEach(() => {
      host.remove();
    });

    async function failReconcile(): Promise<void> {
      mockGet.mockResolvedValueOnce(null);
      await reconcileEngineStatus(new AbortController().signal);
    }

    it("clears the old process's banners and offers the Settings Restart now again", async () => {
      adoptEngineStatus(status({ state: "restarting" }));
      const btn = host.querySelector<HTMLButtonElement>("#engine-restart")!;
      expect(btn.disabled).toBe(true);
      mockedClear.mockClear();
      await failReconcile();
      expect(mockedClear).toHaveBeenCalledWith("*", [
        "engine_restart_pending",
        "engine_restarting",
        "engine_down",
      ]);
      expect(btn.disabled, "the old process's restart no longer disables it").toBe(false);
    });

    it("hides the old process's inline Restart now", async () => {
      adoptEngineStatus(status({ restart: pending }));
      const inline = (): Element | null =>
        host.querySelector("#flag-knowledge-engine-hint .engine-restart-now");
      expect(inline()?.classList.contains("hidden")).toBe(false);
      await failReconcile();
      expect(inline()?.classList.contains("hidden")).toBe(true);
    });
  });

  it("keeps an event taken while the reconcile's read was failing", async () => {
    const answer = openRead();
    const done = reconcileEngineStatus(new AbortController().signal);
    adoptEngineStatus(status({ restart: pending }));
    mockedClear.mockClear();
    answer(null);
    await done;
    expect(mockedClear, "the event's banner stays").not.toHaveBeenCalled();
  });
});

describe("Settings Restart now", () => {
  let btn: HTMLButtonElement;

  beforeEach(() => {
    btn = document.createElement("button");
    btn.id = "engine-restart";
    document.body.append(btn);
  });

  afterEach(() => {
    btn.remove();
  });

  for (const [state, disabled] of [
    ["starting", false],
    ["ready", false],
    ["down", false],
    ["restarting", true],
  ] as const) {
    it(`is ${disabled ? "disabled" : "offered"} while ${state}`, () => {
      adoptEngineStatus(status({ state }));
      expect(btn.disabled).toBe(disabled);
    });
  }

  it("stays offered while ready with config.json unreadable: the click is what re-reads it", () => {
    adoptEngineStatus(
      status({
        state: "ready",
        restart: { pending: true, reasons: ["engine_heap_mib"], config_unreadable: true },
      }),
    );
    expect(btn.disabled).toBe(false);
  });

  it("opens the confirmation when pressed", async () => {
    mockGet.mockResolvedValue(status());
    mockConfirm.mockResolvedValueOnce(false);
    initEngineStatus();
    btn.click();
    await vi.waitFor(() => {
      expect(mockConfirm).toHaveBeenCalledTimes(1);
    });
    mockGet.mockReset();
  });
});

describe("restart reasons", () => {
  it("map each engine-wide setting key to its Settings row", () => {
    expect(reasonRow("knowledge_enabled")?.controlID).toBe("flag-knowledge");
    expect(reasonRow("telemetry.enabled")?.controlID).toBe("flag-telemetry");
    expect(reasonRow("engine_heap_mib")?.controlID).toBe("engine-heap-mib");
    expect(reasonRow("agent_command_memory_mib")?.controlID).toBe("agent-command-memory-mib");
    expect(reasonRow("debug_logs")?.controlID).toBe("flag-debug-logs");
    expect(reasonRow("high_throughput_optimizations")?.controlID).toBe("flag-high-throughput");
    expect(reasonRow("workspace_trust")?.controlID).toBe("workspace-trust");
    expect(reasonRow("account_switch"), "the account has no Settings row").toBeNull();
    expect(reasonRow("kiro_cli_version")).toBeNull();
    expect(reasonRow("sign_out"), "the sign-out has no Settings row").toBeNull();
    // An inherited name must not read as a row.
    expect(reasonRow("constructor")).toBeNull();
  });

  // internal/agent/engine_opts.go's reason* constants that name a Settings key.
  it.each([
    "knowledge_enabled",
    "knowledge_index_type",
    "knowledge_include_patterns",
    "knowledge_exclude_patterns",
    "knowledge_max_files",
    "knowledge_chunking",
    "steering_reminders_enabled",
    "code_analysis_enabled",
    "code_intelligence_enabled",
    "code_review_enabled",
    "cloudformation_safety_check",
    "model_fallback_enabled",
    "auto_routing",
    "auto_delegation",
    "chat_message_delivery_limit",
    "engine_heap_mib",
    "agent_command_memory_mib",
    "debug_logs",
    "high_throughput_optimizations",
    "telemetry.enabled",
    "workspace_trust",
  ])("map the server's %s reason to a control the shipped page has", (key) => {
    const page = new DOMParser().parseFromString(indexHtml, "text/html");
    const row = reasonRow(key);
    expect(row, `${key} has a row`).not.toBeNull();
    expect(page.getElementById(row!.controlID), `#${row!.controlID} in index.html`).not.toBeNull();
  });

  it("render an account switch as the account sentence alone", () => {
    expect(restartPendingText(["account_switch"])).toBe(
      "The new Kiro account applies after the agent engine restarts. It restarts by itself when nothing is running.",
    );
  });

  it("render a sign-out as the sign-out sentence alone", () => {
    expect(restartPendingText(["sign_out"])).toBe(
      "The sign-out applies after the agent engine restarts: until then a reply that is running can still use the " +
        "account. It restarts by itself when nothing is running.",
    );
  });

  it("name Kiro reviewer as its switch on the shipped page does", () => {
    const page = new DOMParser().parseFromString(indexHtml, "text/html");
    expect(page.getElementById("flag-code-review")?.getAttribute("aria-label")).toBe(
      "Kiro reviewer",
    );
    expect(restartPendingText(["code_review_enabled"])).toContain(": Kiro reviewer.");
  });

  it("render an organization provider change as its sentence alone", () => {
    expect(restartPendingText(["identity_provider"])).toBe(
      "The organization sign-in change applies after the agent engine restarts. It restarts by itself when nothing " +
        "is running.",
    );
  });

  it("name a new kiro-cli version, and list several settings by name", () => {
    expect(
      restartPendingText(["model_fallback_enabled", "auto_delegation", "kiro_cli_version"]),
    ).toBe(
      "Some settings apply after the agent engine restarts: Model fallback and Smart helper models. " +
        "A new kiro-cli version applies after the agent engine restarts. It restarts by itself when nothing is running.",
    );
  });

  it("name a workspace trust change by its Settings row", () => {
    expect(restartPendingText(["workspace_trust"])).toBe(
      "Some settings apply after the agent engine restarts: Workspace trust. " +
        "It restarts by itself when nothing is running.",
    );
  });

  it("say the restart waits while config.json cannot be read, keeping the reason sentences", () => {
    expect(restartPendingText(["account_switch"], true)).toBe(
      "The new Kiro account applies after the agent engine restarts. config.json cannot be read, so the restart " +
        "waits. After you fix the file, choose Restart now, or send a message or change a setting and it restarts by " +
        "itself when nothing is running.",
    );
    expect(restartPendingText(["account_switch"], false)).toBe(
      restartPendingText(["account_switch"]),
    );
  });

  it("fall back to the plain sentence for a key this page does not know", () => {
    expect(restartPendingText(["knowledge_enabled", "new_setting"])).toBe(
      "Some settings apply after the agent engine restarts. It restarts by itself when nothing is running.",
    );
  });
});

describe("restart confirmation", () => {
  it("lists the busy chats and workflows by name", () => {
    expect(
      restartConfirmText({
        turns: [
          { chat_id: "c-1", name: "A" },
          { chat_id: "c-2", name: "B" },
        ],
        runs: [{ workflow_id: "wf_1", name: "W" }],
        jobs: [],
      }),
    ).toBe(
      "Restarting stops the reply in 2 chats: A and B, and pauses 1 workflow run: W, which resumes by itself.",
    );
    expect(
      restartConfirmText({
        turns: [],
        runs: [
          { workflow_id: "wf_1", name: "" },
          { workflow_id: "wf_2", name: "X" },
        ],
        jobs: [],
      }),
      "a run the server cannot name yet is never named by its id",
    ).toBe("Restarting pauses 2 workflow runs: X and a workflow, which resume by themselves.");
    expect(restartConfirmText({ turns: [{ chat_id: "c-1", name: "" }], runs: [], jobs: [] })).toBe(
      "Restarting stops the reply in 1 chat: Untitled chat.",
    );
    expect(restartConfirmText({ turns: [], runs: [], jobs: [] })).toBe(
      "Nothing is running, so nothing is interrupted.",
    );
  });

  it("names each background job a restart ends, with its chat", () => {
    expect(
      restartConfirmText({
        turns: [],
        runs: [],
        jobs: [{ chat_name: "Release", description: "npm run build" }],
      }),
    ).toBe("Restarting ends 1 background job: npm run build (Release).");
  });

  it("groups and counts many runs, naming each run's chat, and shows the named ones first", () => {
    const run = (n: number, name: string, chat?: string): EngineBusy["runs"][number] => ({
      workflow_id: `wf_${String(n)}`,
      name,
      ...(chat === undefined ? {} : { chat_name: chat }),
    });
    const runs = [
      ...Array.from({ length: 12 }, (_, i) => run(i, "", "marotte")),
      run(12, "Fix the run bar", "Findings cleanup"),
      run(13, "Review", "animap"),
      run(14, "Review", "animap"),
      run(15, "Docs"),
    ];
    expect(restartConfirmText({ turns: [], runs, jobs: [] })).toBe(
      "Restarting pauses 16 workflow runs: Fix the run bar (Findings cleanup), Review (animap) ×2, Docs, and 12 more, which resume by themselves.",
    );
  });

  it("counts the chats past the first few", () => {
    const turns = ["A", "B", "C", "D", "E"].map((name) => ({ chat_id: `c-${name}`, name }));
    expect(restartConfirmText({ turns, runs: [], jobs: [] })).toBe(
      "Restarting stops the reply in 5 chats: A, B, C, and 2 more.",
    );
  });

  it("reads what is running now, confirms it, then restarts", async () => {
    mockGet.mockResolvedValueOnce(
      status({ busy: { turns: [{ chat_id: "c-1", name: "A" }], runs: [], jobs: [] } }),
    );
    mockConfirm.mockResolvedValueOnce(true);
    await requestRestart();
    expect(mockGet.mock.calls[0]?.[0]).toBe("/api/engine");
    expect(mockConfirm).toHaveBeenCalledWith({
      title: "Restart the agent engine?",
      body: "Restarting stops the reply in 1 chat: A.",
      confirmLabel: "Restart now",
      variant: "destructive",
    });
    expect(mockRestart).toHaveBeenCalledTimes(1);
  });

  it("restarts nothing when the reader cancels", async () => {
    mockGet.mockResolvedValueOnce(status());
    mockConfirm.mockResolvedValueOnce(false);
    await requestRestart();
    expect(mockConfirm.mock.calls[0]?.[0].variant, "nothing running is not destructive").toBe(
      "normal",
    );
    expect(mockRestart).not.toHaveBeenCalled();
  });

  const runningIn = (name: string): EngineStatus["busy"] => ({
    turns: [{ chat_id: `c-${name}`, name }],
    runs: [],
    jobs: [],
  });

  it("lists the replacement's work when a reconcile overtakes the read", async () => {
    const oldBoot = boot;
    const oldAnswer = openRead();
    mockConfirm.mockResolvedValueOnce(false);
    const done = requestRestart();
    boot += 10_000;
    mockGet.mockResolvedValueOnce(
      status({ version: { boot_ms: boot, seq: 1 }, busy: runningIn("B") }),
    );
    await reconcileEngineStatus(new AbortController().signal);
    oldAnswer(status({ version: { boot_ms: oldBoot, seq: seq + 1 }, busy: runningIn("A") }));
    await done;
    expect(mockConfirm.mock.calls[0]?.[0].body).toBe("Restarting stops the reply in 1 chat: B.");
  });

  it("says it could not read what is running when a reconcile overtakes the read before the replacement answers", async () => {
    const oldAnswer = openRead();
    mockConfirm.mockResolvedValueOnce(false);
    const done = requestRestart();
    const replacementAnswer = openRead();
    const reconciled = reconcileEngineStatus(new AbortController().signal);
    oldAnswer(status({ busy: runningIn("A") }));
    await done;
    expect(mockConfirm.mock.calls[0]?.[0].body).toContain("could not read what is running");
    replacementAnswer(null);
    await reconciled;
  });

  it("lists the work of an event newer than the read's answer", async () => {
    const answer = openRead();
    mockConfirm.mockResolvedValueOnce(false);
    const olderAnswer = status();
    const done = requestRestart();
    adoptEngineStatus(status({ busy: runningIn("B") }));
    answer(olderAnswer);
    await done;
    expect(mockConfirm.mock.calls[0]?.[0].body).toBe("Restarting stops the reply in 1 chat: B.");
  });

  it("says it could not read what is running when the read fails", async () => {
    mockGet.mockResolvedValueOnce(null);
    mockConfirm.mockResolvedValueOnce(true);
    await requestRestart();
    expect(mockConfirm.mock.calls[0]?.[0].body).toContain("could not read what is running");
    expect(mockConfirm.mock.calls[0]?.[0].variant).toBe("destructive");
    expect(mockRestart).toHaveBeenCalledTimes(1);
  });
});

describe("engine-wide Settings rows", () => {
  let host: HTMLDivElement;

  beforeEach(() => {
    host = document.createElement("div");
    host.innerHTML =
      settingsRow("flag-knowledge") + settingsRow("auto-routing") + settingsRow("memory-mode");
    document.body.append(host);
  });

  afterEach(() => {
    host.remove();
  });

  it("gives every engine-wide row the restart hint once, described by its control", () => {
    paintEngineRows(null);
    paintEngineRows(null);
    const hint = document.getElementById("flag-knowledge-engine-hint");
    expect(hint?.textContent).toContain("Applies after the agent engine restarts.");
    expect(host.querySelectorAll("#flag-knowledge-engine-hint")).toHaveLength(1);
    expect(document.getElementById("flag-knowledge")?.getAttribute("aria-describedby")).toBe(
      "flag-knowledge-hint flag-knowledge-engine-hint",
    );
    expect(
      document.getElementById("memory-mode-engine-hint"),
      "a session-door row gets none",
    ).toBeNull();
  });

  it("shows the inline Restart now only on the rows whose change is pending", () => {
    paintEngineRows(
      status({ restart: { pending: true, reasons: ["auto_routing"], config_unreadable: false } }),
    );
    const visible = (id: string): boolean =>
      document
        .querySelector(`#${id}-engine-hint .engine-restart-now`)
        ?.classList.contains("hidden") === false;
    expect(visible("auto-routing")).toBe(true);
    expect(visible("flag-knowledge")).toBe(false);

    paintEngineRows(
      status({
        state: "restarting",
        restart: { pending: true, reasons: ["auto_routing"], config_unreadable: false },
      }),
    );
    expect(visible("auto-routing"), "no button while a restart is under way").toBe(false);

    paintEngineRows(status());
    expect(visible("auto-routing")).toBe(false);
  });

  it("confirms before restarting from a row", async () => {
    paintEngineRows(
      status({ restart: { pending: true, reasons: ["auto_routing"], config_unreadable: false } }),
    );
    mockGet.mockResolvedValueOnce(status());
    mockConfirm.mockResolvedValueOnce(true);
    document
      .querySelector<HTMLButtonElement>("#auto-routing-engine-hint .engine-restart-now")
      ?.click();
    await vi.waitFor(() => {
      expect(mockRestart).toHaveBeenCalledTimes(1);
    });
    expect(mockConfirm).toHaveBeenCalledTimes(1);
  });
});
