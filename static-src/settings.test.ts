// Tests for settings.ts's diagnostics surface: the pure version extractor and the initDiagnostics
// DOM flow (copyable textarea + version row + Copy button + clipboard fallback), plus the
// chat-retention row's Keep-forever reveal. settings.ts's many feature-module imports are stubbed
// so the module loads in isolation; only runDiagnostics + bindLoadingState are given behaviour.
// A mock export set to `undefined` exists because Browser Mode links ESM for real, so every name
// the graph imports must be present; `undefined` is what the node runner gave it.

import { vi, describe, it, expect, beforeEach } from "vitest";
import { settingsPayload } from "./__test-helpers__/settings.js";
import type { SettingsSwitch } from "./persist.js";

const H = vi.hoisted(() => ({
  mockRun: vi.fn(),
  mockBind: vi.fn(),
  mockCleanup: vi.fn(),
  mockApplyTheme: vi.fn(),
  mockKiroDispatch: vi.fn(),
  mockDefaultModelDispatch:
    vi.fn<
      (
        args: { model: string },
        opts?: { onError?: (err: { message: string }) => void },
      ) => Promise<unknown>
    >(),
  mockInitGitBadge: vi.fn(),
  mockInitGitPanel: vi.fn(),
  mockOpenConfigFile: vi.fn(() => Promise.resolve()),
  mockHeapDispatch: vi.fn<(args: { mib: number }) => Promise<unknown>>(),
  mockAgentMemoryDispatch: vi.fn<(args: { mib: number }) => Promise<unknown>>(),
  /** Whether persist.adoptWriteAnswer takes a write's answer: false for one the page does not adopt. */
  adopts: true,
}));

vi.mock("./actions/tools.js", () => ({
  runDiagnostics: { dispatch: (...a: unknown[]) => H.mockRun(...a) },
}));
vi.mock("./actions/index.js", () => ({
  bindLoadingState: (...a: unknown[]) => H.mockBind(...a),
  registerCleanup: (...a: unknown[]) => H.mockCleanup(...a),
  debouncedDispatch: vi.fn(() =>
    Object.assign(() => undefined, { isPending: () => false, flush: vi.fn() }),
  ),
  subscribeByName: vi.fn(() => () => undefined),
  // retention.js defines an action at module scope. Browser Mode links this factory for real, so a
  // name anywhere in the graph has to exist on it.
  defineAction: vi.fn(() => ({ dispatch: vi.fn() })),
  apiAction: vi.fn(() => ({ dispatch: vi.fn() })),
  retryNetwork: vi.fn(),
}));
vi.mock("./actions/settings.js", () => ({
  DEFAULT_MODEL_KEY: "chat.defaultModel",
  saveSteering: {},
  logout: {},
  setKiroSetting: { dispatch: (...a: unknown[]) => H.mockKiroDispatch(...a) },
  setDefaultModel: {
    dispatch: (args: { model: string }, opts?: { onError?: (err: { message: string }) => void }) =>
      H.mockDefaultModelDispatch(args, opts),
  },
  setEngineHeap: { dispatch: (args: { mib: number }) => H.mockHeapDispatch(args) },
  setAgentCommandMemory: { dispatch: (args: { mib: number }) => H.mockAgentMemoryDispatch(args) },
  setAdditionalDirectories: { dispatch: vi.fn() },
}));
vi.mock("./api-client.js", () => ({
  // null, as apiGet answers a failed read.
  apiGet: vi.fn(() => Promise.resolve(null)),
  apiGetTyped: vi.fn(),
}));
vi.mock("./wire/decoders.gen.js", () => ({ decodeWhoamiResponse: vi.fn() }));
// governance.ts reaches the SSE bus and its decoders, which the partial decoder mock above does not
// carry; the lock painter has its own suite.
vi.mock("./governance.js", () => ({
  onGovernanceChange: vi.fn(),
  paintSettingLocks: vi.fn(),
  writeSwitch: (input: HTMLInputElement, value: boolean) => {
    input.checked = value;
  },
}));
vi.mock("./save-indicator.js", () => ({
  showSaving: vi.fn(),
  showSaved: vi.fn(),
  showError: vi.fn(),
  STEERING_SAVE_KEY: "steering",
}));
vi.mock("./persist.js", () => ({
  loadSettings: vi.fn(),
  refreshSettings: vi.fn(),
  patchSettings: vi.fn(() => Promise.resolve({ outcome: "unchanged" })),
  adoptWriteAnswer: () => H.adopts,
  newestSettings: vi.fn(),
  settingsAsShown: vi.fn(() => null),
}));
// Feature modules settings.ts wires in initUI — inert stubs so the import graph loads without side
// effects (initUI is never called here).
vi.mock("./modals.js", () => ({
  initAllModals: undefined,
}));
vi.mock("./tabs.js", () => ({
  toggleSettingsView: undefined,
  toggleGitView: undefined,
}));
// The badge, not the git view: `initPostAuthUI` wires only this at boot now, and the real module
// reaches git-status-store.ts, whose `apiAction` import this file's partial `./actions/index.js`
// factory does not provide.
vi.mock("./git-badge.js", () => ({ initGitBadge: H.mockInitGitBadge }));
// The git VIEW.
vi.mock("./git.js", () => ({ initGitPanel: H.mockInitGitPanel, loadGitRepos: vi.fn() }));
vi.mock("./versions.js", () => ({
  loadVersions: vi.fn(),
  getVersions: () => ({ marotte: "", kiroCli: "" }),
}));
vi.mock("./editor-openers.js", () => ({ openConfigFile: H.mockOpenConfigFile }));
vi.mock("./editor-core.js", () => ({
  restoreEditorTabs: undefined,
}));
vi.mock("./tools.js", () => ({
  loadToolsList: undefined,
  initTools: undefined,
}));
vi.mock("./notify.js", () => ({
  restoreNotifications: undefined,
}));
vi.mock("./theme.js", () => ({
  initThemeToggle: undefined,
  applyThemeChoice: H.mockApplyTheme,
}));
vi.mock("./settings-tabs.js", () => ({
  initSettingsTabs: undefined,
}));
vi.mock("./permissions-ui.js", () => ({
  loadNativePolicy: undefined,
  initNativePolicyUI: undefined,
  initPermissionsUI: undefined,
}));
vi.mock("./mcp-ui.js", () => ({
  initMCP: undefined,
}));
vi.mock("./settings-integrations.js", () => ({
  initIntegrationsPanel: undefined,
  loadIntegrationsPanel: undefined,
}));
vi.mock("./knowledge.js", () => ({
  initKnowledge: undefined,
  loadKnowledge: undefined,
}));
vi.mock("./settings-notifications.js", () => ({
  initNotificationToggles: undefined,
}));

const {
  adoptThemeFromSettings,
  applyGeneralPanel,
  extractDiagnosticVersion,
  initDiagnostics,
  initExperimentalToggles,
  initGeneralPanelControls,
  initPostAuthUI,
  loadDefaultModel,
  typedMiB,
  shellTimeoutMs,
  themeStorage,
  _resetThemeForTest,
} = await import("./settings.js");
const { setCatalogOutputStyles } = await import("./output-style.js");
const { setCatalogModels } = await import("./model-list.js");
const { apiGet } = await import("./api-client.js");
const { BUS_CATALOG_MODELS, emitBus } = await import("./bus.js");

/** Wire the General panel's listeners once, then seed it — the two halves the `settings_updated`
 *  arm keeps apart, in the order boot runs them. */
function initRetention(s: Parameters<typeof applyGeneralPanel>[0]): void {
  initGeneralPanelControls();
  applyGeneralPanel(s);
}

async function flush(): Promise<void> {
  for (let i = 0; i < 6; i++) {
    await Promise.resolve();
  }
}

function seedDom(): void {
  document.body.innerHTML = `
    <div class="section-option">
      <button id="diagnostics-run" class="btn">Run diagnostics</button>
      <p id="diagnostics-status" class="section-hint" hidden></p>
    </div>`;
}

function stubClipboard(writeText: () => Promise<void>): void {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
}

function clickRun(): void {
  document.getElementById("diagnostics-run")?.dispatchEvent(new MouseEvent("click"));
}

beforeEach(() => {
  vi.clearAllMocks();
  seedDom();
});

/** persist.patchSettings for a write the server refuses: it puts each switch back, then answers failed. */
function failAndRollBack(
  _patch: unknown,
  ...switches: SettingsSwitch[]
): Promise<{ outcome: "failed" }> {
  for (const { el } of switches) {
    el.checked = !el.checked;
  }
  return Promise.resolve({ outcome: "failed" });
}
describe("extractDiagnosticVersion", () => {
  it("reads q-details.version (the Amazon-Q-derived schema)", () => {
    expect(extractDiagnosticVersion('{"q-details":{"version":"2.12.0"}}')).toBe("2.12.0");
  });

  it("falls back to a top-level version field", () => {
    expect(extractDiagnosticVersion('{"version":"1.2.3"}')).toBe("1.2.3");
  });

  it("reads a top-level kiro_cli string", () => {
    expect(extractDiagnosticVersion('{"kiro_cli":"2.12.0"}')).toBe("2.12.0");
  });

  it("returns '' for a non-JSON report", () => {
    expect(extractDiagnosticVersion("signal: killed")).toBe("");
  });

  it("returns '' when no recognisable version is present", () => {
    expect(extractDiagnosticVersion('{"system":{"os":"linux"}}')).toBe("");
  });
});

describe("initDiagnostics", () => {
  it("renders the full report into a copyable textarea + version row", async () => {
    const report = '{"q-details":{"version":"2.12.0"}}';
    H.mockRun.mockResolvedValue({ report });
    const writeText = vi.fn(() => Promise.resolve());
    stubClipboard(writeText);

    initDiagnostics();
    clickRun();
    await flush();

    const result = document.querySelector<HTMLTextAreaElement>(".diagnostics-result");
    expect(result).not.toBeNull();
    expect(result?.value).toBe(report);
    expect(result?.hidden).toBe(false);
    expect(result?.readOnly).toBe(true);

    const version = document.querySelector<HTMLElement>(".diagnostics-version");
    expect(version?.hidden).toBe(false);
    expect(version?.textContent).toBe("kiro-cli 2.12.0");

    const status = document.getElementById("diagnostics-status");
    expect(status?.getAttribute("aria-live")).toBe("polite");
    expect(status?.textContent).toContain("Report ready");
    expect(writeText).toHaveBeenCalledWith(report);
  });

  it("keeps the report available when the clipboard is blocked", async () => {
    const report = "plain diagnostics text";
    H.mockRun.mockResolvedValue({ report });
    stubClipboard(() => Promise.reject(new Error("blocked")));

    initDiagnostics();
    clickRun();
    await flush();

    expect(document.querySelector<HTMLTextAreaElement>(".diagnostics-result")?.value).toBe(report);
    expect(document.querySelector<HTMLTextAreaElement>(".diagnostics-result")?.hidden).toBe(false);
    // No version row for a non-JSON report.
    expect(document.querySelector<HTMLElement>(".diagnostics-version")?.hidden).toBe(true);
    expect(document.getElementById("diagnostics-status")?.textContent).toContain(
      "Copy it from the box below",
    );
  });

  it("surfaces an error status and hides the result on failure", async () => {
    H.mockRun.mockResolvedValue({ error: "diagnostic command failed" });
    stubClipboard(() => Promise.resolve());

    initDiagnostics();
    clickRun();
    await flush();

    expect(document.getElementById("diagnostics-status")?.textContent).toBe(
      "diagnostic command failed",
    );
    expect(document.querySelector<HTMLTextAreaElement>(".diagnostics-result")?.hidden).toBe(true);
  });

  it("copies the report via the Copy button", async () => {
    const report = "some report";
    H.mockRun.mockResolvedValue({ report });
    const writeText = vi.fn(() => Promise.resolve());
    stubClipboard(writeText);

    initDiagnostics();
    clickRun();
    await flush();
    writeText.mockClear();

    document
      .querySelector<HTMLButtonElement>(".diagnostics-copy")
      ?.dispatchEvent(new MouseEvent("click"));
    await flush();
    expect(writeText).toHaveBeenCalledWith(report);
    expect(document.getElementById("diagnostics-status")?.textContent).toBe(
      "Copied report to clipboard.",
    );
  });

  // The Copy control takes the run button's own slot, so hiding goes through the `.hidden` utility
  // for both: `.btn`/`.btn-small` each declare `display`, and an author-origin `display` beats the
  // UA's `[hidden]` rule at any specificity.
  it("offers no Copy control until a report exists", () => {
    initDiagnostics();

    const run = document.getElementById("diagnostics-run");
    const copy = document.querySelector<HTMLButtonElement>(".diagnostics-copy");
    expect(copy).not.toBeNull();
    expect(copy?.classList.contains("hidden")).toBe(true);
    expect(run?.classList.contains("hidden")).toBe(false);
    // One slot, so the two controls are siblings in the run row.
    expect(copy?.parentElement).toBe(run?.parentElement);
  });

  it("swaps Copy into the run button's slot once the report lands", async () => {
    H.mockRun.mockResolvedValue({ report: "some report" });
    stubClipboard(() => Promise.resolve());

    initDiagnostics();
    clickRun();
    await flush();

    expect(
      document.querySelector<HTMLButtonElement>(".diagnostics-copy")?.classList.contains("hidden"),
    ).toBe(false);
    expect(document.getElementById("diagnostics-run")?.classList.contains("hidden")).toBe(true);
  });

  it("returns the run button after the slot expires, keeping the report", async () => {
    vi.useFakeTimers();
    try {
      H.mockRun.mockResolvedValue({ report: "some report" });
      stubClipboard(() => Promise.resolve());

      initDiagnostics();
      clickRun();
      await flush();

      vi.advanceTimersByTime(15 * 60 * 1000);

      expect(document.getElementById("diagnostics-run")?.classList.contains("hidden")).toBe(false);
      expect(
        document
          .querySelector<HTMLButtonElement>(".diagnostics-copy")
          ?.classList.contains("hidden"),
      ).toBe(true);
      // The textarea is the report's only store, so the timer never drops it.
      const result = document.querySelector<HTMLTextAreaElement>(".diagnostics-result");
      expect(result?.hidden).toBe(false);
      expect(result?.value).toBe("some report");
    } finally {
      vi.useRealTimers();
    }
  });

  it("releases the slot timer on unload", async () => {
    H.mockRun.mockResolvedValue({ report: "some report" });
    stubClipboard(() => Promise.resolve());

    initDiagnostics();
    clickRun();
    await flush();

    const release = H.mockCleanup.mock.calls.at(-1)?.[0] as (() => void) | undefined;
    expect(typeof release).toBe("function");
    expect(() => release?.()).not.toThrow();
  });
});

// Keep forever means -1, which has no day count, so the Days-kept field is HIDDEN rather than
// disabled — a greyed-out field still showing the last number reads as the value in force. The
// number survives in the DOM, so unchecking restores it instead of falling back to a default.
describe("the chat-retention row", () => {
  function seedRetentionDom(): void {
    document.body.innerHTML = `
      <div class="section-option">
        <label class="toggle">
          <input type="checkbox" id="chat-retention-forever">
          <span class="toggle-slider"></span>
        </label>
        <div><span class="section-option-label">Keep forever</span></div>
      </div>
      <div class="section-option section-option-fixed" id="chat-retention-days-row">
        <div class="section-field">
          <label for="chat-retention-days" class="section-option-label">Days kept</label>
          <input type="number" id="chat-retention-days" class="rf-input rf-number" min="0" max="90" value="1">
        </div>
      </div>`;
  }

  function daysRow(): HTMLElement {
    return document.getElementById("chat-retention-days-row")!;
  }

  function daysInput(): HTMLInputElement {
    return document.getElementById("chat-retention-days") as HTMLInputElement;
  }

  function foreverInput(): HTMLInputElement {
    return document.getElementById("chat-retention-forever") as HTMLInputElement;
  }

  function toggleForever(checked: boolean): void {
    foreverInput().checked = checked;
    foreverInput().dispatchEvent(new Event("change"));
  }

  beforeEach(() => {
    seedRetentionDom();
  });

  it("shows the Days-kept row for a day count", () => {
    initRetention(settingsPayload({ chat_retention_days: 14 }));

    expect(foreverInput().checked).toBe(false);
    expect(daysRow().classList.contains("hidden")).toBe(false);
    expect(daysInput().value).toBe("14");
  });

  it("hides the Days-kept row when the stored value is forever", () => {
    initRetention(settingsPayload({ chat_retention_days: -1 }));

    expect(foreverInput().checked).toBe(true);
    expect(daysRow().classList.contains("hidden")).toBe(true);
    // Hidden, never disabled: a disabled field greys out the last number and presents it as the
    // value in force.
    expect(daysInput().disabled).toBe(false);
  });

  // The seed half runs again on every `settings_updated`, which is what makes a retention window
  // chosen on another device reach THIS screen's controls rather than only its behaviour.
  it("follows a remote change and still writes once per click", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ chat_retention_days: 14 }));

    applyGeneralPanel(settingsPayload({ chat_retention_days: -1 }));
    expect(foreverInput().checked).toBe(true);
    expect(daysRow().classList.contains("hidden")).toBe(true);

    toggleForever(false);
    expect(patchSettings).toHaveBeenCalledTimes(1);
  });

  it("paints the settings as shown and falls back to the number the server holds", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ chat_retention_days: 14 }));
    daysInput().value = "";

    applyGeneralPanel(
      settingsPayload({ chat_retention_days: 14 }),
      settingsPayload({ chat_retention_days: -1 }),
    );
    expect(foreverInput().checked, "the write not yet committed").toBe(true);

    toggleForever(false);
    expect(patchSettings).toHaveBeenLastCalledWith({ chat_retention_days: 14 }, expect.anything());
  });

  it("does not rewrite the day box while the reader is in it", () => {
    initRetention(settingsPayload({ chat_retention_days: 14 }));
    daysInput().focus();
    daysInput().value = "3";

    applyGeneralPanel(settingsPayload({ chat_retention_days: 30 }));

    expect(daysInput().value, "a half-typed number survives an unrelated remote change").toBe("3");
  });

  it("hides the row on check and restores it, with its number, on uncheck", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ chat_retention_days: 30 }));

    toggleForever(true);
    expect(daysRow().classList.contains("hidden")).toBe(true);
    expect(patchSettings).toHaveBeenLastCalledWith({ chat_retention_days: -1 }, expect.anything());

    toggleForever(false);
    expect(daysRow().classList.contains("hidden")).toBe(false);
    expect(daysInput().value).toBe("30");
    expect(patchSettings).toHaveBeenLastCalledWith({ chat_retention_days: 30 }, expect.anything());
  });

  it("shows the Days-kept row again when the write that hid it fails", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ chat_retention_days: 30 }));
    vi.mocked(patchSettings).mockImplementationOnce(failAndRollBack);

    toggleForever(true);

    await vi.waitFor(() => {
      expect(daysRow().classList.contains("hidden")).toBe(false);
    });
    expect(foreverInput().checked).toBe(false);
  });
});

// Agent capabilities: the switch paints the stored value and its flip writes the key the server reads.
describe("the Model fallback switch", () => {
  it("shows the stored value and writes model_fallback_enabled on a flip", async () => {
    const { patchSettings } = await import("./persist.js");
    document.body.innerHTML = `<input type="checkbox" id="flag-model-fallback">`;
    const box = document.getElementById("flag-model-fallback") as HTMLInputElement;
    initRetention(settingsPayload({ model_fallback_enabled: true }));
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));

    expect(patchSettings).toHaveBeenLastCalledWith(
      { model_fallback_enabled: false },
      { el: box, key: "model_fallback_enabled", on: true },
    );
  });
});

describe("the Retry after the rate limit switch", () => {
  it("shows the stored value and writes rate_limit_retry_enabled on a flip", async () => {
    const { patchSettings } = await import("./persist.js");
    document.body.innerHTML = `<input type="checkbox" id="flag-rate-limit-retry">`;
    const box = document.getElementById("flag-rate-limit-retry") as HTMLInputElement;
    initRetention(settingsPayload({ rate_limit_retry_enabled: true }));
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));

    expect(patchSettings).toHaveBeenLastCalledWith(
      { rate_limit_retry_enabled: false },
      { el: box, key: "rate_limit_retry_enabled", on: true },
    );
  });
});

describe("the Messages between chats switch", () => {
  it("shows the stored value and writes chat_messaging_enabled on a flip", async () => {
    const { patchSettings } = await import("./persist.js");
    document.body.innerHTML = `<input type="checkbox" id="flag-chat-messaging">`;
    const box = document.getElementById("flag-chat-messaging") as HTMLInputElement;
    initRetention(settingsPayload({ chat_messaging_enabled: true }));
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));

    expect(patchSettings).toHaveBeenLastCalledWith(
      { chat_messaging_enabled: false },
      { el: box, key: "chat_messaging_enabled", on: true },
    );
  });
});

describe("the Search other chats switch", () => {
  it("shows the stored value and writes chat_awareness_enabled on a flip", async () => {
    const { patchSettings } = await import("./persist.js");
    document.body.innerHTML = `<input type="checkbox" id="flag-chat-awareness">`;
    const box = document.getElementById("flag-chat-awareness") as HTMLInputElement;
    initRetention(settingsPayload({ chat_awareness_enabled: true }));
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));

    expect(patchSettings).toHaveBeenLastCalledWith(
      { chat_awareness_enabled: false },
      { el: box, key: "chat_awareness_enabled", on: true },
    );
  });
});

describe("the Chats can start chats switch", () => {
  it("shows the stored value and writes chat_local_sessions_enabled on a flip", async () => {
    const { patchSettings } = await import("./persist.js");
    document.body.innerHTML = `<input type="checkbox" id="flag-chat-local-sessions">`;
    const box = document.getElementById("flag-chat-local-sessions") as HTMLInputElement;
    initRetention(settingsPayload({ chat_local_sessions_enabled: true }));
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));

    expect(patchSettings).toHaveBeenLastCalledWith(
      { chat_local_sessions_enabled: false },
      { el: box, key: "chat_local_sessions_enabled", on: true },
    );
  });
});

describe("the Default v2 switch", () => {
  it("shows the stored value and writes default_v2_enabled on a flip", async () => {
    const { patchSettings } = await import("./persist.js");
    document.body.innerHTML = `<input type="checkbox" id="flag-default-v2">`;
    const box = document.getElementById("flag-default-v2") as HTMLInputElement;
    initRetention(settingsPayload({ default_v2_enabled: true }));
    expect(box.checked).toBe(true);

    box.checked = false;
    box.dispatchEvent(new Event("change"));

    expect(patchSettings).toHaveBeenLastCalledWith(
      { default_v2_enabled: false },
      { el: box, key: "default_v2_enabled", on: true },
    );
  });
});

describe("the Messages per exchange row", () => {
  beforeEach(() => {
    document.body.innerHTML = `
      <input type="checkbox" id="flag-chat-messaging">
      <div id="chat-message-limit-row"><input type="number" id="chat-message-delivery-limit"></div>`;
  });

  const row = (): HTMLElement => document.getElementById("chat-message-limit-row") as HTMLElement;
  const messaging = (): HTMLInputElement =>
    document.getElementById("flag-chat-messaging") as HTMLInputElement;

  it("shows only while Messages between chats is on, and paints the stored limit", () => {
    applyGeneralPanel(
      settingsPayload({ chat_messaging_enabled: true, chat_message_delivery_limit: 120 }),
    );
    expect(row().classList.contains("hidden")).toBe(false);
    expect((document.getElementById("chat-message-delivery-limit") as HTMLInputElement).value).toBe(
      "120",
    );
    applyGeneralPanel(settingsPayload({ chat_messaging_enabled: false }));
    expect(row().classList.contains("hidden")).toBe(true);
  });

  it("follows the switch as it flips", () => {
    initRetention(settingsPayload({ chat_messaging_enabled: false }));
    expect(row().classList.contains("hidden")).toBe(true);
    messaging().checked = true;
    messaging().dispatchEvent(new Event("change"));
    expect(row().classList.contains("hidden")).toBe(false);
  });
});

describe("the Move long commands automatically row", () => {
  beforeEach(() => {
    document.body.innerHTML = `
      <input type="checkbox" id="flag-background-jobs">
      <div id="background-jobs-auto-move-row"><input type="checkbox" id="flag-background-jobs-auto-move"></div>`;
  });

  const row = (): HTMLElement =>
    document.getElementById("background-jobs-auto-move-row") as HTMLElement;
  const jobs = (): HTMLInputElement =>
    document.getElementById("flag-background-jobs") as HTMLInputElement;

  it("shows only while Background jobs is on, and paints the stored value", () => {
    applyGeneralPanel(settingsPayload({ background_jobs: true, background_jobs_auto_move: false }));
    expect(row().classList.contains("hidden")).toBe(false);
    expect(
      (document.getElementById("flag-background-jobs-auto-move") as HTMLInputElement).checked,
    ).toBe(false);
    applyGeneralPanel(settingsPayload({ background_jobs: false }));
    expect(row().classList.contains("hidden")).toBe(true);
  });

  it("follows the switch as it flips", () => {
    initRetention(settingsPayload({ background_jobs: false }));
    expect(row().classList.contains("hidden")).toBe(true);
    jobs().checked = true;
    jobs().dispatchEvent(new Event("change"));
    expect(row().classList.contains("hidden")).toBe(false);
  });
});

describe("the config.json door in Settings > General", () => {
  it("opens config.json from the config directory", () => {
    document.body.innerHTML = `<button type="button" id="settings-open-config">config.json</button>`;
    initGeneralPanelControls();

    document.getElementById("settings-open-config")?.click();

    expect(H.mockOpenConfigFile.mock.calls).toEqual([["config.json"]]);
  });
});

// The theme's authority is a config.json key; the localStorage blob holds a pre-paint CACHE of it.
// This is the policy joining the two, and each case here is a way that policy can be wrong in a
// manner a reader would notice:

describe("the theme, between config.json and its paint cache", () => {
  beforeEach(async () => {
    localStorage.clear();
    _resetThemeForTest();
    // The real controller's set() calls back through the storage adapter, and that call is the ONLY
    // path to the write-back guard. A mock that merely records the call would make every case below
    // vacuous — measured: with the guard deleted the suite stayed green until this line existed.
    H.mockApplyTheme.mockReset();
    H.mockApplyTheme.mockImplementation((choice: unknown) => {
      themeStorage.set(choice as string);
    });
    const { patchSettings } = await import("./persist.js");
    vi.mocked(patchSettings).mockClear();
  });

  it("adopts the server's theme and refreshes the cache", async () => {
    const { cachedTheme } = await import("./device-view.js");
    adoptThemeFromSettings(settingsPayload({ theme: "light" }));

    expect(cachedTheme()).toBe("light");
    expect(H.mockApplyTheme).toHaveBeenCalledWith("light");
  });

  it("does not write an adopted value back, which is what would loop", async () => {
    const { patchSettings } = await import("./persist.js");
    adoptThemeFromSettings(settingsPayload({ theme: "dark" }));
    expect(patchSettings).not.toHaveBeenCalled();
  });

  it("carries the cache across ONCE when the server has no theme", async () => {
    const { cacheTheme } = await import("./device-view.js");
    const { patchSettings } = await import("./persist.js");
    cacheTheme("light");

    adoptThemeFromSettings(settingsPayload({}));

    // Written through, so the value stops being cache-only and starts travelling to every other
    // device — which is exactly what it could not do before.
    expect(patchSettings).toHaveBeenCalledWith({ theme: "light" });
  });

  it("carries nothing across when the cache is empty too", async () => {
    const { patchSettings } = await import("./persist.js");
    adoptThemeFromSettings(settingsPayload({}));
    expect(patchSettings).not.toHaveBeenCalled();
  });

  it("does not re-adopt the cache on a LATER payload with no theme", async () => {
    const { cacheTheme } = await import("./device-view.js");
    const { patchSettings } = await import("./persist.js");
    // The reader chose a theme, then cleared it. A second adoption of the cache would bring the
    // cleared value back, which is the difference between a cache and a migration path.
    adoptThemeFromSettings(settingsPayload({ theme: "dark" }));
    vi.mocked(patchSettings).mockClear();
    cacheTheme("dark");

    adoptThemeFromSettings(settingsPayload({}));

    expect(patchSettings).not.toHaveBeenCalled();
  });

  it("repaints when another device's choice arrives, and only when it differs", () => {
    adoptThemeFromSettings(settingsPayload({ theme: "dark" }));
    expect(H.mockApplyTheme).toHaveBeenCalledTimes(1);

    // The writer's own echo. Repainting anyway would be a second theme transition for a change this
    // device made itself.
    adoptThemeFromSettings(settingsPayload({ theme: "dark" }));
    expect(H.mockApplyTheme).toHaveBeenCalledTimes(1);

    adoptThemeFromSettings(settingsPayload({ theme: "light" }));
    expect(H.mockApplyTheme).toHaveBeenLastCalledWith("light");
  });

  it("goes back to the theme the page shows when a chosen theme's write fails", async () => {
    const { cachedTheme } = await import("./device-view.js");
    const { patchSettings, settingsAsShown } = await import("./persist.js");
    adoptThemeFromSettings(settingsPayload({ theme: "dark" }));
    vi.mocked(patchSettings).mockResolvedValueOnce({ outcome: "failed" });
    vi.mocked(settingsAsShown).mockReturnValueOnce(settingsPayload({ theme: "dark" }));

    themeStorage.set("light");
    await vi.waitFor(() => {
      expect(H.mockApplyTheme).toHaveBeenLastCalledWith("dark");
    });
    expect(cachedTheme()).toBe("dark");
    expect(patchSettings, "putting it back writes nothing").toHaveBeenCalledTimes(1);
  });

  it("ignores a value that is not one of the three choices", async () => {
    const { cachedTheme } = await import("./device-view.js");
    adoptThemeFromSettings(settingsPayload({ theme: "chartreuse" }));
    expect(cachedTheme()).toBeNull();
    expect(H.mockApplyTheme).not.toHaveBeenCalled();
  });
});

// The experimental flags each report against their OWN key.

describe("initExperimentalToggles", () => {
  /** Resolvers for the dispatches made so far, in order. */
  let answer: ((r: unknown) => void)[];

  function seedFlagsDom(): void {
    document.body.innerHTML = `
      <input type="checkbox" id="flag-hooks-status">
      <input type="checkbox" id="flag-telemetry">
      <input type="checkbox" id="flag-disable-inherit-resources">`;
  }

  function box(id: string): HTMLInputElement {
    return document.getElementById(id) as HTMLInputElement;
  }

  function toggle(id: string, checked: boolean): void {
    box(id).checked = checked;
    box(id).dispatchEvent(new Event("change"));
  }

  /** Wire the toggles and wait out the initial read, so a late arrival of it cannot land between
   *  a test's own toggle and its assertion. The default mock answers no value for any key, and
   *  `hooks.showStatus`'s own default is ON, so it is what says the read has landed. */
  async function initFlags(): Promise<void> {
    initExperimentalToggles();
    await vi.waitFor(() => {
      expect(box("flag-hooks-status").checked).toBe(true);
    });
  }

  beforeEach(() => {
    answer = [];
    H.mockKiroDispatch.mockImplementation(
      () =>
        new Promise((resolve) => {
          answer.push(resolve);
        }),
    );
    seedFlagsDom();
  });

  it("spins the flag's own key when it is flipped", async () => {
    const { showSaving } = await import("./save-indicator.js");
    await initFlags();

    toggle("flag-telemetry", false);

    expect(showSaving).toHaveBeenCalledExactlyOnceWith("telemetry.enabled");
  });

  it("reports each flag against its own key when an earlier write answers late", async () => {
    const { showSaved } = await import("./save-indicator.js");
    await initFlags();

    toggle("flag-telemetry", false);
    toggle("flag-hooks-status", false);
    expect(H.mockKiroDispatch).toHaveBeenCalledTimes(2);

    // The first flag answers while the second is still outstanding.
    answer[0]?.({});
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalledWith("telemetry.enabled");
    });

    answer[1]?.({});
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalledWith("hooks.showStatus");
    });
    expect(showSaved).toHaveBeenCalledTimes(2);
  });

  it("does not report a flag a newer write of the same flag has overtaken", async () => {
    const { showSaved } = await import("./save-indicator.js");
    await initFlags();

    toggle("flag-telemetry", false);
    toggle("flag-telemetry", true);
    expect(H.mockKiroDispatch).toHaveBeenCalledTimes(2);

    // Both answer; only the newer one owns the slot, so a broken guard shows up as a second call
    // rather than as a missing one.
    answer[0]?.({});
    answer[1]?.({});
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalled();
    });
    expect(showSaved).toHaveBeenCalledExactlyOnceWith("telemetry.enabled");
  });

  it("names the flag's own key when its write fails", async () => {
    const { showError } = await import("./save-indicator.js");
    await initFlags();

    toggle("flag-disable-inherit-resources", true);
    answer[0]?.(null);

    await vi.waitFor(() => {
      expect(showError).toHaveBeenCalledExactlyOnceWith("chat.disableInheritingDefaultResources");
    });
  });

  // ONE request for every flag, naming them all.
  it("reads every flag and the default model in one request", async () => {
    const { apiGet } = await import("./api-client.js");
    await initFlags();

    expect(apiGet).toHaveBeenCalledTimes(1);
    const url = vi.mocked(apiGet).mock.calls[0]?.[0] ?? "";
    const asked = new URL(url, "http://localhost").searchParams.get("keys")?.split(",") ?? [];
    expect(asked).toEqual([
      "hooks.showStatus",
      "telemetry.enabled",
      "chat.disableInheritingDefaultResources",
      "chat.defaultModel",
    ]);
  });

  // The answer is read BY KEY, not by position: the server sorts the document it returns, so a
  // reader that trusted request order would flip two checkboxes.
  it("adopts each flag's value by key rather than by response order", async () => {
    const { apiGet } = await import("./api-client.js");
    vi.mocked(apiGet).mockResolvedValueOnce({
      settings: {
        "chat.disableInheritingDefaultResources": "true",
        "hooks.showStatus": "false",
        "telemetry.enabled": "false",
      },
    });

    initExperimentalToggles();

    await vi.waitFor(() => {
      expect(box("flag-hooks-status").checked).toBe(false);
    });
    expect(box("flag-telemetry").checked).toBe(false);
    expect(box("flag-disable-inherit-resources").checked).toBe(true);
  });

  // The endpoint answers "" for a key `cli.json` does not carry, and the three rows do not share a
  // polarity, so one blanket rule claims default-resource inheritance is disabled while it is not.
  it("renders an absent key at that row's own default, not at one shared rule", async () => {
    const { apiGet } = await import("./api-client.js");
    vi.mocked(apiGet).mockResolvedValueOnce({ settings: {} });

    initExperimentalToggles();

    await vi.waitFor(() => {
      expect(box("flag-hooks-status").checked).toBe(true);
    });
    expect(box("flag-telemetry").checked).toBe(true);
    expect(box("flag-disable-inherit-resources").checked).toBe(false);
  });

  // The loader runs on every General-tab activation. Each listener it left behind meant another
  // identical PUT per click, and each of those is a `kiro-cli settings` SPAWN on the server.
  it("leaves one listener per checkbox however many times the panel is opened", async () => {
    await initFlags();
    await initFlags();
    await initFlags();

    toggle("flag-telemetry", false);

    expect(H.mockKiroDispatch).toHaveBeenCalledTimes(1);
  });

  // A read that failed (a 502 when kiro-cli cannot list, a slow catalog past the client's budget) says nothing about
  // the switches, so a value read earlier stays rather than each row's default.
  it("keeps the switches a failed read cannot speak for", async () => {
    const { apiGet } = await import("./api-client.js");
    vi.mocked(apiGet).mockResolvedValueOnce({ settings: { "telemetry.enabled": "false" } });
    initExperimentalToggles();
    await vi.waitFor(() => {
      expect(box("flag-telemetry").checked).toBe(false);
    });

    vi.mocked(apiGet).mockResolvedValueOnce(null);
    initExperimentalToggles();
    await new Promise((r) => setTimeout(r, 0));

    expect(box("flag-telemetry").checked).toBe(false);
  });

  it("discards a superseded read rather than painting it over a newer one", async () => {
    const { apiGet } = await import("./api-client.js");
    let releaseFirst = (): void => {
      /* replaced below */
    };
    const first = new Promise<unknown>((resolve) => {
      releaseFirst = () => {
        resolve({ settings: { "telemetry.enabled": "false" } });
      };
    });
    vi.mocked(apiGet).mockReturnValueOnce(first as Promise<never>);
    vi.mocked(apiGet).mockResolvedValueOnce({ settings: { "telemetry.enabled": "true" } });

    initExperimentalToggles();
    initExperimentalToggles();
    await vi.waitFor(() => {
      expect(box("flag-telemetry").checked).toBe(true);
    });

    releaseFirst();
    await first;
    await new Promise((r) => setTimeout(r, 0));

    expect(box("flag-telemetry").checked).toBe(true);
  });
});

// The post-auth door, and what it may NOT reach.

describe("initPostAuthUI", () => {
  it("wires the sidebar badge and not the git view", async () => {
    // The badge is boot-visible chrome in the toolbar, so the one `status-all` scan its
    // subscription starts is a read for something on screen.
    initPostAuthUI();

    expect(H.mockInitGitBadge).toHaveBeenCalledTimes(1);
    expect(H.mockInitGitPanel).not.toHaveBeenCalled();
  });
});

// NOT TESTED, and the absence is deliberate rather than an oversight: that `initUI` issues no `GET
// /api/steering`.

// What a message sent while a turn runs does, for every chat: steer, the default, or queue.
describe("the Default model row", () => {
  const select = (): HTMLSelectElement =>
    document.getElementById("default-model") as HTMLSelectElement;
  const pin = (): HTMLElement => document.getElementById("default-model-pin") as HTMLElement;
  const PIN_FILE = ".kiro/settings/cli.json";

  function answers(...payloads: unknown[]): void {
    for (const p of payloads) {
      vi.mocked(apiGet).mockResolvedValueOnce(p);
    }
  }

  beforeEach(() => {
    document.body.innerHTML = `<select id="default-model"></select><p id="default-model-pin" hidden></p>`;
    setCatalogModels([
      { model_id: "m-a", model_name: "Model A" },
      { model_id: "m-b", model_name: "Model B" },
    ]);
    initGeneralPanelControls();
  });

  it("lists Kiro default, then the served models, on the saved default", async () => {
    answers({ settings: { "chat.defaultModel": "m-b" } });
    initExperimentalToggles();
    await flush();

    expect([...select().options].map((o) => [o.value, o.textContent])).toEqual([
      ["", "Kiro default"],
      ["m-a", "Model A"],
      ["m-b", "Model B"],
    ]);
    expect(select().value).toBe("m-b");
    expect(select().disabled).toBe(false);
    expect(pin().hidden).toBe(true);
  });

  it("writes the model picked, and Kiro default as no model", async () => {
    answers({ settings: {} });
    H.mockDefaultModelDispatch.mockResolvedValue({});
    initExperimentalToggles();
    await flush();

    select().value = "m-a";
    select().dispatchEvent(new Event("change"));
    select().value = "";
    select().dispatchEvent(new Event("change"));

    expect(H.mockDefaultModelDispatch.mock.calls.map(([a]) => a)).toEqual([
      { model: "m-a" },
      { model: "" },
    ]);
  });

  it("is disabled and names the file when the workspace pins the default", async () => {
    answers({
      settings: { "chat.defaultModel": "m-a" },
      pinned: { "chat.defaultModel": PIN_FILE },
    });
    initExperimentalToggles();
    await flush();

    expect(select().value).toBe("m-a");
    expect(select().disabled).toBe(true);
    expect(pin().hidden).toBe(false);
    expect(pin().textContent).toContain(PIN_FILE);
  });

  // The row hands the server's refusal to its save slot, which announces it; the dispatch's own error callback is
  // the only carrier of that reason.
  it("announces a refused write's reason on its save slot", async () => {
    const { showError } = await import("./save-indicator.js");
    answers({ settings: {} }, { settings: {} });
    const reason = "This account is not offered the model m-a.";
    H.mockDefaultModelDispatch.mockImplementationOnce((_args, opts) => {
      opts?.onError?.({ message: reason });
      return Promise.resolve(null);
    });
    initExperimentalToggles();
    await flush();

    select().value = "m-a";
    select().dispatchEvent(new Event("change"));
    await flush();

    expect(showError).toHaveBeenCalledWith("chat.defaultModel", reason);
  });

  it("rereads on a refused write, so a pin found meanwhile disables the row", async () => {
    answers(
      { settings: {} },
      { settings: { "chat.defaultModel": "m-b" }, pinned: { "chat.defaultModel": PIN_FILE } },
    );
    H.mockDefaultModelDispatch.mockResolvedValue(null);
    initExperimentalToggles();
    await flush();

    select().value = "m-a";
    select().dispatchEvent(new Event("change"));
    await flush();

    expect(select().disabled).toBe(true);
    expect(select().value).toBe("m-b");
    expect(pin().textContent).toContain(PIN_FILE);
  });

  it("keeps a saved model the catalog does not list as an option", async () => {
    answers({ settings: { "chat.defaultModel": "m-old" } });
    initExperimentalToggles();
    await flush();

    expect(select().value).toBe("m-old");
  });

  // Another tab's save that lands while this tab's write is in flight is read again once the write settles, in
  // either order of the read and the write's answer, so the row ends on the stored value.
  it.each(["read first", "write first"] as const)(
    "ends on another tab's later save when a read races this tab's write (%s)",
    async (order) => {
      answers({ settings: { "chat.defaultModel": "m-a" } });
      initExperimentalToggles();
      await flush();
      let settleWrite = (_: unknown): void => {
        /* replaced below */
      };
      H.mockDefaultModelDispatch.mockReturnValueOnce(
        new Promise((resolve) => {
          settleWrite = resolve;
        }),
      );
      let answerRead = (_: unknown): void => {
        /* replaced below */
      };
      vi.mocked(apiGet).mockReturnValueOnce(
        new Promise<unknown>((resolve) => {
          answerRead = resolve;
        }) as Promise<never>,
      );
      vi.mocked(apiGet).mockResolvedValueOnce({ settings: { "chat.defaultModel": "m-c" } });

      select().value = "m-b";
      select().dispatchEvent(new Event("change"));
      loadDefaultModel();
      if (order === "read first") {
        answerRead({ settings: { "chat.defaultModel": "m-c" } });
        await flush();
        settleWrite({});
      } else {
        settleWrite({});
        await flush();
        answerRead({ settings: { "chat.defaultModel": "m-a" } });
      }
      await flush();
      await flush();

      expect(select().value).toBe("m-c");
    },
  );

  // The unavailable verdict was the server's against the old catalog: a catalog now offering the model asks again.
  it("drops the not-offered label once a changed catalog offers the model", async () => {
    answers({ settings: { "chat.defaultModel": "m-c" }, unavailable: ["chat.defaultModel"] });
    initExperimentalToggles();
    await flush();
    expect(select().selectedOptions[0]?.textContent).toContain("not offered");
    // Every earlier test's panel wiring hears the catalog too, so each reread gets the new verdict.
    vi.mocked(apiGet).mockResolvedValue({ settings: { "chat.defaultModel": "m-c" } });

    setCatalogModels([
      { model_id: "m-a", model_name: "Model A" },
      { model_id: "m-c", model_name: "Model C" },
    ]);
    emitBus(BUS_CATALOG_MODELS);
    await flush();

    expect(select().value).toBe("m-c");
    expect(select().selectedOptions[0]?.textContent).toBe("Model C");
  });

  // A hidden model's entitlement moves the catalog version and not the picker list: the verdict is asked again.
  it("asks again when the catalog version moves with the saved model still hidden", async () => {
    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "7");
    answers({ settings: { "chat.defaultModel": "m-h" }, unavailable: ["chat.defaultModel"] });
    initExperimentalToggles();
    await flush();
    expect(select().selectedOptions[0]?.textContent).toContain("not offered");
    vi.mocked(apiGet).mockResolvedValue({ settings: { "chat.defaultModel": "m-h" } });

    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "8");
    emitBus(BUS_CATALOG_MODELS);
    await flush();

    expect(select().value).toBe("m-h");
    expect(select().selectedOptions[0]?.textContent).toBe("m-h");
  });

  // An all-hidden first catalog lists nothing to judge a verdict asked before any version by: it is asked once.
  it("asks once when the first versioned catalog hides every model", async () => {
    answers({ settings: { "chat.defaultModel": "m-h" } });
    initExperimentalToggles();
    await flush();
    expect(select().selectedOptions[0]?.textContent).toBe("m-h");
    answers({ settings: { "chat.defaultModel": "m-h" }, unavailable: ["chat.defaultModel"] });
    const reads = vi.mocked(apiGet).mock.calls.length;

    setCatalogModels([], "7");
    emitBus(BUS_CATALOG_MODELS);
    await flush();
    emitBus(BUS_CATALOG_MODELS);
    await flush();

    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(1);
    expect(select().selectedOptions[0]?.textContent).toContain("not offered");
  });

  // An all-hidden first catalog landing while the first read is out judges nothing: the read's verdict is asked again.
  it("asks once when an all-hidden first catalog lands during the first read", async () => {
    answers({ settings: {} });
    initExperimentalToggles();
    await flush();
    let answerRead = (_: unknown): void => {
      /* replaced below */
    };
    vi.mocked(apiGet).mockReturnValueOnce(
      new Promise<unknown>((resolve) => {
        answerRead = resolve;
      }) as Promise<never>,
    );
    initExperimentalToggles();
    const reads = vi.mocked(apiGet).mock.calls.length;
    answers({ settings: { "chat.defaultModel": "m-h" }, unavailable: ["chat.defaultModel"] });

    setCatalogModels([], "7");
    emitBus(BUS_CATALOG_MODELS);
    await flush();
    answerRead({ settings: { "chat.defaultModel": "m-h" } });
    await flush();
    await flush();
    // The answer's own arrival judges it: the reread and the corrected label come before any further catalog event.
    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(1);
    expect(select().selectedOptions[0]?.textContent).toContain("not offered");

    emitBus(BUS_CATALOG_MODELS);
    await flush();

    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(1);
  });

  /** A read of the saved default whose answer the test gives later. */
  function heldRead(): (payload: unknown) => void {
    let answer = (_: unknown): void => {
      /* replaced below */
    };
    vi.mocked(apiGet).mockReturnValueOnce(
      new Promise<unknown>((resolve) => {
        answer = resolve;
      }) as Promise<never>,
    );
    return (payload) => {
      answer(payload);
    };
  }

  // Catalogs landing while a read is out leave its verdict asked at an older stamp: the answer is asked again at the
  // latest stamp, whose full list serves the hidden model.
  it("asks again at the latest stamp when catalogs land while a read is out", async () => {
    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "6");
    const answerRead = heldRead();
    initExperimentalToggles();
    const reads = vi.mocked(apiGet).mock.calls.length;
    setCatalogModels([], "7");
    emitBus(BUS_CATALOG_MODELS);
    await flush();
    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "8");
    emitBus(BUS_CATALOG_MODELS);
    await flush();
    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(0);
    vi.mocked(apiGet).mockResolvedValue({ settings: { "chat.defaultModel": "m-h" } });

    answerRead({ settings: { "chat.defaultModel": "m-h" }, unavailable: ["chat.defaultModel"] });
    await flush();
    await flush();

    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(1);
    expect(select().selectedOptions[0]?.textContent).toBe("m-h");
    emitBus(BUS_CATALOG_MODELS);
    await flush();
    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(1);
  });

  // A failed reread keeps the last good paint and leaves the stamp unjudged, so the next event at that stamp retries,
  // within a bound.
  it("retries a failed reread at the same stamp, a bounded number of times", async () => {
    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "6");
    answers({ settings: { "chat.defaultModel": "m-h" }, unavailable: ["chat.defaultModel"] });
    initExperimentalToggles();
    await flush();
    vi.mocked(apiGet).mockResolvedValue(null);
    const reads = vi.mocked(apiGet).mock.calls.length;

    setCatalogModels([], "7");
    for (let i = 0; i < 5; i++) {
      emitBus(BUS_CATALOG_MODELS);
      await flush();
    }

    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(3);
    expect(select().selectedOptions[0]?.textContent).toContain("not offered");
    vi.mocked(apiGet).mockResolvedValue({ settings: { "chat.defaultModel": "m-h" } });
    setCatalogModels([], "8");
    emitBus(BUS_CATALOG_MODELS);
    await flush();
    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(4);
    expect(select().selectedOptions[0]?.textContent).toBe("m-h");
  });

  // A first read that failed leaves the saved default unknown, so the next catalog asks for it.
  it("asks again on the next catalog after a failed first read", async () => {
    vi.mocked(apiGet).mockResolvedValueOnce(null);
    initExperimentalToggles();
    await flush();
    const reads = vi.mocked(apiGet).mock.calls.length;
    vi.mocked(apiGet).mockResolvedValue({
      settings: { "chat.defaultModel": "m-h" },
      unavailable: ["chat.defaultModel"],
    });

    setCatalogModels([], "c/7");
    emitBus(BUS_CATALOG_MODELS);
    await flush();

    expect(vi.mocked(apiGet).mock.calls.length - reads).toBeGreaterThanOrEqual(1);
    expect(select().selectedOptions[0]?.textContent).toContain("not offered");
  });

  // A restarted server counts its catalog from its own start: an equal counter under another epoch is another
  // catalog, so a verdict asked under the old epoch is asked again.
  it("asks again when an equal catalog version arrives under another epoch", async () => {
    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "e1/7");
    answers({ settings: { "chat.defaultModel": "m-h" }, unavailable: ["chat.defaultModel"] });
    initExperimentalToggles();
    await flush();
    const reads = vi.mocked(apiGet).mock.calls.length;
    vi.mocked(apiGet).mockResolvedValue({ settings: { "chat.defaultModel": "m-h" } });

    setCatalogModels([], "e2/7");
    emitBus(BUS_CATALOG_MODELS);
    await flush();

    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(1);
    expect(select().selectedOptions[0]?.textContent).toBe("m-h");
  });

  // The first list agreeing with a verdict asked before any version adopts it, so a later move asks again.
  it("asks again when the version moves after a first catalog agreed with the verdict", async () => {
    answers({ settings: { "chat.defaultModel": "m-h" }, unavailable: ["chat.defaultModel"] });
    initExperimentalToggles();
    await flush();
    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "7");
    emitBus(BUS_CATALOG_MODELS);
    await flush();
    const reads = vi.mocked(apiGet).mock.calls.length;
    answers({ settings: { "chat.defaultModel": "m-h" } });

    setCatalogModels([{ model_id: "m-a", model_name: "Model A" }], "8");
    emitBus(BUS_CATALOG_MODELS);
    await flush();

    expect(vi.mocked(apiGet).mock.calls.length - reads).toBe(1);
    expect(select().selectedOptions[0]?.textContent).toBe("m-h");
  });
});

describe("the mid-turn send choice", () => {
  const select = (): HTMLSelectElement =>
    document.getElementById("interrupt-mode") as HTMLSelectElement;

  beforeEach(() => {
    document.body.innerHTML = `<select id="interrupt-mode">
      <option value="steer">Steer the running turn</option>
      <option value="queue">Queue for after the turn</option>
    </select>`;
  });

  it.each(["steer", "queue"] as const)("seeds the choice from interrupt_mode = %s", (mode) => {
    select().value = mode === "steer" ? "queue" : "steer";
    applyGeneralPanel(settingsPayload({ interrupt_mode: mode }));
    expect(select().value).toBe(mode);
  });

  it("writes interrupt_mode when the reader picks the other", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ interrupt_mode: "steer" }));
    select().value = "queue";
    select().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenCalledExactlyOnceWith({ interrupt_mode: "queue" });
  });
});

describe("the payload-link guard switch", () => {
  const box = (): HTMLInputElement =>
    document.getElementById("flag-guard-payload-links") as HTMLInputElement;

  beforeEach(() => {
    document.body.innerHTML = `<input type="checkbox" id="flag-guard-payload-links">`;
  });

  it.each([true, false])("seeds the switch from guard_payload_links = %s", (on) => {
    box().checked = !on;
    applyGeneralPanel(settingsPayload({ guard_payload_links: on }));
    expect(box().checked).toBe(on);
  });

  it("writes guard_payload_links when the reader flips it", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ guard_payload_links: true }));
    box().checked = false;
    box().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenCalledExactlyOnceWith(
      { guard_payload_links: false },
      { el: box(), key: "guard_payload_links", on: true },
    );
  });
});

describe("the step-log prune switch", () => {
  const box = (): HTMLInputElement =>
    document.getElementById("flag-prune-step-logs") as HTMLInputElement;

  beforeEach(() => {
    document.body.innerHTML = `<input type="checkbox" id="flag-prune-step-logs">`;
  });

  it.each([true, false])("seeds the switch from prune_step_logs = %s", (on) => {
    box().checked = !on;
    applyGeneralPanel(settingsPayload({ prune_step_logs: on }));
    expect(box().checked).toBe(on);
  });

  it("writes prune_step_logs when the reader flips it", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ prune_step_logs: true }));
    box().checked = false;
    box().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenCalledExactlyOnceWith(
      { prune_step_logs: false },
      { el: box(), key: "prune_step_logs", on: true },
    );
  });
});

describe("the wait-for-MCP-servers switch", () => {
  const box = (): HTMLInputElement =>
    document.getElementById("mcp-wait-for-ready") as HTMLInputElement;

  beforeEach(() => {
    document.body.innerHTML = `<input type="checkbox" id="mcp-wait-for-ready">`;
  });

  it.each([true, false])("seeds the switch from mcp_wait_for_ready = %s", (on) => {
    box().checked = !on;
    applyGeneralPanel(settingsPayload({ mcp_wait_for_ready: on }));
    expect(box().checked).toBe(on);
  });

  it("writes mcp_wait_for_ready when the reader flips it", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ mcp_wait_for_ready: false }));
    box().checked = true;
    box().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenCalledExactlyOnceWith(
      { mcp_wait_for_ready: true },
      { el: box(), key: "mcp_wait_for_ready", on: true },
    );
  });
});

describe("the automatic-compaction switch and slider", () => {
  const toggle = (): HTMLInputElement =>
    document.getElementById("flag-auto-compaction") as HTMLInputElement;
  const range = (): HTMLInputElement =>
    document.getElementById("auto-compact-pct") as HTMLInputElement;
  const row = (): HTMLElement => document.getElementById("auto-compact-row") as HTMLElement;

  beforeEach(() => {
    document.body.innerHTML = `
      <input type="checkbox" id="flag-auto-compaction">
      <div id="auto-compact-row">
        <output id="auto-compact-pct-value"></output>
        <input type="range" id="auto-compact-pct" min="1" max="2" step="1">
        <p id="auto-compact-rejected" class="hidden"></p>
      </div>`;
  });

  it("ships a fallback slider matching the server's range and a hint saying who compacts and when", async () => {
    const { default: page } = await import("../static/index.html?raw");
    const doc = new DOMParser().parseFromString(page, "text/html");
    const shipped = doc.getElementById("auto-compact-pct");
    expect([
      shipped?.getAttribute("min"),
      shipped?.getAttribute("max"),
      shipped?.getAttribute("step"),
    ]).toEqual(["50", "80", "5"]);
    expect(shipped?.getAttribute("aria-describedby")?.split(" ")).toEqual([
      "auto-compact-hint",
      "auto-compact-rejected",
    ]);
    expect(doc.getElementById("auto-compact-hint")?.textContent).toContain(
      "kiro-cli summarizes the older messages during the turn that reaches this point",
    );
    expect(doc.getElementById("auto-compact-rejected")?.classList.contains("hidden")).toBe(true);
  });

  it("takes the slider's range from the server", () => {
    applyGeneralPanel(
      settingsPayload({
        auto_compact_pct: 70,
        auto_compact_pct_range: { min: 55, max: 80, step: 5 },
      }),
    );
    expect([range().min, range().max, range().step, range().value]).toEqual([
      "55",
      "80",
      "5",
      "70",
    ]);
  });

  it("names a stored value the server refused beside the slider, and clears it once a value fits", () => {
    const rejected = (): HTMLElement =>
      document.getElementById("auto-compact-rejected") as HTMLElement;
    applyGeneralPanel(
      settingsPayload({ auto_compact_pct: 80, rejected_keys: ["auto_compact_pct"] }),
    );
    expect(rejected().classList.contains("hidden")).toBe(false);
    expect(rejected().textContent).toBe(
      "The saved value is outside 50–80%, so 80% is used until you pick one.",
    );
    applyGeneralPanel(settingsPayload({ auto_compact_pct: 75, rejected_keys: [] }));
    expect(rejected().classList.contains("hidden")).toBe(true);
    expect(rejected().textContent).toBe("");
  });

  it("leaves the slider's message alone for another key's misfit", () => {
    const rejected = (): HTMLElement =>
      document.getElementById("auto-compact-rejected") as HTMLElement;
    applyGeneralPanel(settingsPayload({ rejected_keys: ["theme"] }));
    expect(rejected().classList.contains("hidden")).toBe(true);
  });

  it("hides the slider while the switch is off and publishes the policy", async () => {
    const { compactionPolicy } = await import("./context-indicator.js");
    applyGeneralPanel(settingsPayload({ auto_compaction_enabled: false, auto_compact_pct: 70 }));
    expect(toggle().checked).toBe(false);
    expect(row().classList.contains("hidden")).toBe(true);
    expect(compactionPolicy.value).toEqual({ enabled: false, pct: 70 });
  });

  it("shows the slider at the stored value while the switch is on", () => {
    applyGeneralPanel(settingsPayload({ auto_compaction_enabled: true, auto_compact_pct: 75 }));
    expect(row().classList.contains("hidden")).toBe(false);
    expect(range().value).toBe("75");
  });

  it("writes the value on change and not while dragging", async () => {
    const { patchSettings } = await import("./persist.js");
    const { compactionPolicy } = await import("./context-indicator.js");
    initRetention(settingsPayload({ auto_compaction_enabled: true, auto_compact_pct: 80 }));
    vi.mocked(patchSettings).mockClear();
    range().value = "65";
    range().dispatchEvent(new Event("input"));
    expect(patchSettings).not.toHaveBeenCalled();
    expect(compactionPolicy.value).toEqual({ enabled: true, pct: 65 });
    range().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenCalledExactlyOnceWith({ auto_compact_pct: 65 });
  });

  it("writes the switch and hides the slider when the reader turns it off", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ auto_compaction_enabled: true, auto_compact_pct: 80 }));
    vi.mocked(patchSettings).mockClear();
    toggle().checked = false;
    toggle().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenCalledExactlyOnceWith(
      { auto_compaction_enabled: false },
      { el: toggle(), key: "auto_compaction_enabled", on: true },
    );
    expect(row().classList.contains("hidden")).toBe(true);
  });

  it("shows the slider and the policy again when the write that turned the switch off fails", async () => {
    const { patchSettings } = await import("./persist.js");
    const { compactionPolicy } = await import("./context-indicator.js");
    initRetention(settingsPayload({ auto_compaction_enabled: true, auto_compact_pct: 80 }));
    vi.mocked(patchSettings).mockImplementationOnce(failAndRollBack);
    toggle().checked = false;
    toggle().dispatchEvent(new Event("change"));

    await vi.waitFor(() => {
      expect(row().classList.contains("hidden")).toBe(false);
    });
    expect(toggle().checked).toBe(true);
    expect(compactionPolicy.value).toEqual({ enabled: true, pct: 80 });
  });
});

describe("the Compaction instructions box", () => {
  const box = (): HTMLTextAreaElement =>
    document.getElementById("compaction-instructions") as HTMLTextAreaElement;
  const count = (): HTMLOutputElement =>
    document.getElementById("compaction-instructions-count") as HTMLOutputElement;
  const rejected = (): HTMLElement =>
    document.getElementById("compaction-instructions-rejected") as HTMLElement;

  beforeEach(() => {
    document.body.innerHTML = `
      <output id="compaction-instructions-count"></output>
      <textarea id="compaction-instructions"></textarea>
      <p id="compaction-instructions-rejected" class="hidden"></p>`;
  });

  it("ships beside Global instructions, outside the Compact at row, with its hint and error line", async () => {
    const { default: page } = await import("../static/index.html?raw");
    const doc = new DOMParser().parseFromString(page, "text/html");
    const shipped = doc.getElementById("compaction-instructions");
    expect(shipped?.closest("[data-settings-panel]")?.getAttribute("data-settings-panel")).toBe(
      "instructions",
    );
    expect(shipped?.closest("#auto-compact-row")).toBeNull();
    expect(shipped?.getAttribute("maxlength")).toBe("4000");
    expect(shipped?.getAttribute("aria-describedby")?.split(" ")).toEqual([
      "compaction-instructions-hint",
      "compaction-instructions-rejected",
    ]);
    expect(doc.getElementById("compaction-instructions-hint")?.textContent).toContain(
      "An open chat takes a change at its next message.",
    );
    expect(doc.querySelector('[data-save-status="compaction_instructions"]')).not.toBeNull();
  });

  it("seeds the text, the cap and the count from the server, with Compact automatically off too", () => {
    applyGeneralPanel(
      settingsPayload({
        auto_compaction_enabled: false,
        compaction_instructions: "keep paths",
        compaction_instructions_max: 3000,
      }),
    );
    expect([box().value, box().maxLength, count().textContent]).toEqual([
      "keep paths",
      3000,
      "10 / 3000",
    ]);
  });

  it("leaves the text alone while the reader is in the box", () => {
    applyGeneralPanel(settingsPayload({ compaction_instructions: "first" }));
    box().focus();
    box().value = "typing";
    applyGeneralPanel(settingsPayload({ compaction_instructions: "remote" }));
    expect(box().value).toBe("typing");
  });

  it("counts while typing and writes the text on change", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({}));
    vi.mocked(patchSettings).mockClear();
    box().value = "keep the API notes";
    box().dispatchEvent(new Event("input"));
    expect(patchSettings).not.toHaveBeenCalled();
    expect(count().textContent).toBe("18 / 4000");
    box().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenCalledExactlyOnceWith({
      compaction_instructions: "keep the API notes",
    });
  });

  it("names a stored value the server refused, and clears it once one fits", () => {
    applyGeneralPanel(settingsPayload({ rejected_keys: ["compaction_instructions"] }));
    expect(rejected().classList.contains("hidden")).toBe(false);
    expect(rejected().textContent).toBe(
      "The saved instructions are not text of at most 4000 characters, so none are used until you save new ones.",
    );
    applyGeneralPanel(settingsPayload({ rejected_keys: [] }));
    expect(rejected().classList.contains("hidden")).toBe(true);
    expect(rejected().textContent).toBe("");
  });
});

describe("the agent-capability selects and the shell timeout", () => {
  const sel = (id: string): HTMLSelectElement => document.getElementById(id) as HTMLSelectElement;
  const box = (id: string): HTMLInputElement => document.getElementById(id) as HTMLInputElement;
  const timeout = (): HTMLInputElement =>
    document.getElementById("shell-command-timeout") as HTMLInputElement;
  const askRow = (): HTMLElement => document.getElementById("spec-planning-ask-row") as HTMLElement;

  beforeEach(() => {
    document.body.innerHTML = `
      <select id="spec-planning"><option value="off">Off</option><option value="quick">Quick</option><option value="full">Full</option></select>
      <div id="spec-planning-ask-row" class="hidden"><input type="checkbox" id="flag-spec-ask-first"></div>
      <select id="work-validation"><option value="">Default</option><option value="on">On</option><option value="off">Off</option></select>
      <p id="work-validation-default" class="hidden"></p>
      <select id="auto-routing"><option value="">Default</option><option value="on">On</option><option value="off">Off</option></select>
      <select id="auto-delegation"><option value="">Default</option><option value="on">On</option><option value="off">Off</option></select>
      <select id="cloudformation-safety"><option value="">Default</option><option value="on">Warn</option><option value="enforce">Block until you allow</option><option value="off">Off</option></select>
      <input type="checkbox" id="flag-workflows">
      <div id="workflow-launch-row">
        <select id="workflow-launch"><option value="when-asked">Only when asked</option><option value="large-tasks">Only for large tasks</option><option value="delegate-all">As much as possible</option></select>
      </div>
      <div id="workflow-creator-effort-row">
        <select id="workflow-creator-effort"><option value="">Default</option><option value="low">Low</option><option value="medium">Medium</option><option value="high">High</option><option value="xhigh">X-high</option><option value="max">Max</option></select>
      </div>
      <input type="checkbox" id="flag-code-review">
      <select id="code-review-launch"><option value="when-asked">Only when asked</option><option value="before-pr">All pull requests</option><option value="autofix">Fix until clean</option></select>
      <input type="number" id="shell-command-timeout">`;
  });

  it("paints the Kiro reviewer switch and When to review, disabled while the switch is off", () => {
    applyGeneralPanel(
      settingsPayload({ code_review_enabled: true, code_review_launch: "autofix" }),
    );
    expect(box("flag-code-review").checked).toBe(true);
    expect(sel("code-review-launch").value).toBe("autofix");
    expect(sel("code-review-launch").disabled).toBe(false);
    applyGeneralPanel(
      settingsPayload({ code_review_enabled: false, code_review_launch: "before-pr" }),
    );
    expect(box("flag-code-review").checked).toBe(false);
    expect(sel("code-review-launch").value).toBe("before-pr");
    expect(sel("code-review-launch").disabled).toBe(true);
  });

  it("stores the Kiro reviewer switch and When to review, enabling the choice as the switch turns on", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ code_review_enabled: false }));
    vi.mocked(patchSettings).mockClear();
    box("flag-code-review").checked = true;
    box("flag-code-review").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith(
      { code_review_enabled: true },
      expect.objectContaining({ key: "code_review_enabled" }),
    );
    expect(sel("code-review-launch").disabled).toBe(false);
    sel("code-review-launch").value = "before-pr";
    sel("code-review-launch").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ code_review_launch: "before-pr" });
  });

  const workflowLaunchRow = (): HTMLElement =>
    document.getElementById("workflow-launch-row") as HTMLElement;

  it("paints the stored Workflow use and shows its row only while Workflows is on", () => {
    applyGeneralPanel(
      settingsPayload({ workflows_enabled: true, workflow_launch: "delegate-all" }),
    );
    expect(sel("workflow-launch").value).toBe("delegate-all");
    expect(workflowLaunchRow().classList.contains("hidden")).toBe(false);
    applyGeneralPanel(
      settingsPayload({ workflows_enabled: false, workflow_launch: "large-tasks" }),
    );
    expect(sel("workflow-launch").value).toBe("large-tasks");
    expect(workflowLaunchRow().classList.contains("hidden")).toBe(true);
  });

  const effortRow = (): HTMLElement =>
    document.getElementById("workflow-creator-effort-row") as HTMLElement;

  it("paints the stored planning effort and shows its row only while Workflows is on", () => {
    applyGeneralPanel(
      settingsPayload({ workflows_enabled: true, workflow_creator_effort: "xhigh" }),
    );
    expect(sel("workflow-creator-effort").value).toBe("xhigh");
    expect(effortRow().classList.contains("hidden")).toBe(false);
    applyGeneralPanel(settingsPayload({ workflows_enabled: false, workflow_creator_effort: "" }));
    expect(sel("workflow-creator-effort").value).toBe("");
    expect(effortRow().classList.contains("hidden")).toBe(true);
  });

  it("stores a planning effort, Default included, without touching the spec rows", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ workflows_enabled: true, spec_planning: "off" }));
    vi.mocked(patchSettings).mockClear();
    sel("workflow-creator-effort").value = "max";
    sel("workflow-creator-effort").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ workflow_creator_effort: "max" });
    sel("workflow-creator-effort").value = "";
    sel("workflow-creator-effort").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ workflow_creator_effort: "" });
    expect(askRow().classList.contains("hidden"), "spec planning is still off").toBe(true);
  });

  it("keeps the ask-first row hidden when a Workflow use choice is made with spec planning off", () => {
    initRetention(settingsPayload({ workflows_enabled: true, spec_planning: "off" }));
    sel("workflow-launch").value = "large-tasks";
    sel("workflow-launch").dispatchEvent(new Event("change"));
    expect(askRow().classList.contains("hidden")).toBe(true);
  });

  it("hides the Workflow use row while a lock pins Workflows off", async () => {
    const { paintSettingLocks } = await import("./governance.js");
    vi.mocked(paintSettingLocks).mockImplementationOnce(() => {
      box("flag-workflows").checked = false;
    });
    applyGeneralPanel(settingsPayload({ workflows_enabled: true }));
    expect(workflowLaunchRow().classList.contains("hidden")).toBe(true);
  });

  it("stores a Workflow use choice and follows the Workflows switch as it flips", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload({ workflows_enabled: true }));
    vi.mocked(patchSettings).mockClear();
    sel("workflow-launch").value = "large-tasks";
    sel("workflow-launch").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ workflow_launch: "large-tasks" });
    box("flag-workflows").checked = false;
    box("flag-workflows").dispatchEvent(new Event("change"));
    expect(workflowLaunchRow().classList.contains("hidden")).toBe(true);
  });

  it("repaints the Workflow use row when governance moves the Workflows switch", async () => {
    const { onGovernanceChange } = await import("./governance.js");
    vi.mocked(onGovernanceChange).mockClear();
    initRetention(settingsPayload({ workflows_enabled: false }));
    const repaint = vi.mocked(onGovernanceChange).mock.lastCall?.[0];
    expect(repaint, "a governance listener").toBeDefined();
    box("flag-workflows").checked = true;
    repaint?.({} as Parameters<NonNullable<typeof repaint>>[0]);
    expect(workflowLaunchRow().classList.contains("hidden")).toBe(false);
  });

  it("seeds every select and shows the ask-first row only while spec planning is on", () => {
    applyGeneralPanel(
      settingsPayload({ spec_planning: "quick", terminal_command_timeout_ms: 300_000 }),
    );
    expect(sel("spec-planning").value).toBe("quick");
    expect(timeout().value).toBe("300");
    expect(askRow().classList.contains("hidden")).toBe(false);
  });

  it("leaves the timeout box empty when no timeout is set", () => {
    applyGeneralPanel(settingsPayload({ terminal_command_timeout_ms: 0 }));
    expect(timeout().value).toBe("");
    expect(askRow().classList.contains("hidden")).toBe(true);
  });

  it.each(["", "on", "enforce", "off"] as const)(
    "selects the stored CloudFormation check %j",
    (value) => {
      applyGeneralPanel(settingsPayload({ cloudformation_safety_check: value }));
      expect(sel("cloudformation-safety").value).toBe(value);
    },
  );

  it.each(["", "on", "off"] as const)(
    "selects the stored %j on every three-state control",
    (value) => {
      applyGeneralPanel(
        settingsPayload({ work_validation: value, auto_routing: value, auto_delegation: value }),
      );
      expect(sel("work-validation").value).toBe(value);
      expect(sel("auto-routing").value).toBe(value);
      expect(sel("auto-delegation").value).toBe(value);
    },
  );

  it("states what an unset Work validation resolves to and which layer set it", () => {
    applyGeneralPanel(
      settingsPayload({
        work_validation: "",
        kiro_defaults: {
          work_validation: { value: "on", layer: "kiro-service", layer_name: "Kiro" },
        },
      }),
    );
    const line = document.getElementById("work-validation-default") as HTMLElement;
    expect(line.textContent).toBe("Default: on, set by Kiro.");
    expect(line.classList.contains("hidden")).toBe(false);
    expect(sel("work-validation").options[0]?.textContent).toBe("Default (on)");
  });

  it("names KAS's built-in default when no layer states it", () => {
    applyGeneralPanel(
      settingsPayload({
        kiro_defaults: { work_validation: { value: "off", layer: "", layer_name: "" } },
      }),
    );
    expect(document.getElementById("work-validation-default")?.textContent).toBe(
      "Default: off, Kiro's built-in default.",
    );
  });

  it("hides the Default line once the reader has chosen, or while nothing is known", () => {
    applyGeneralPanel(
      settingsPayload({
        kiro_defaults: {
          work_validation: { value: "on", layer: "kiro-agent", layer_name: "Kiro Agent" },
        },
      }),
    );
    applyGeneralPanel(settingsPayload({ work_validation: "off" }));
    const line = document.getElementById("work-validation-default") as HTMLElement;
    expect(line.classList.contains("hidden")).toBe(true);
    expect(sel("work-validation").options[0]?.textContent).toBe("Default");
  });

  it("stores each three-state choice, Default included, and the CloudFormation check's enforce", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload());
    vi.mocked(patchSettings).mockClear();
    sel("auto-routing").value = "on";
    sel("auto-routing").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ auto_routing: "on" });
    sel("auto-delegation").value = "off";
    sel("auto-delegation").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ auto_delegation: "off" });
    sel("work-validation").value = "";
    sel("work-validation").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ work_validation: "" });
    sel("cloudformation-safety").value = "enforce";
    sel("cloudformation-safety").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ cloudformation_safety_check: "enforce" });
    sel("cloudformation-safety").value = "";
    sel("cloudformation-safety").dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ cloudformation_safety_check: "" });
  });

  it("writes seconds as milliseconds and clears the box on an empty entry", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload());
    vi.mocked(patchSettings).mockClear();
    timeout().value = "45";
    timeout().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ terminal_command_timeout_ms: 45_000 });
    timeout().value = "";
    timeout().dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ terminal_command_timeout_ms: 0 });
  });

  it.each([
    ["", 0],
    ["0", 0],
    ["-5", 0],
    ["abc", 0],
    ["1", 1000],
    ["1800", 1_800_000],
    ["5000", 1_800_000],
  ])("shellTimeoutMs(%j) is %i", (raw, want) => {
    expect(shellTimeoutMs(raw)).toBe(want);
  });
});

describe("the output style select", () => {
  // kiro-cli 2.37.0's outputStyle select, as GET /api/config-template serves it.
  const STYLES = [
    { id: "default", name: "Default", description: "Use Kiro's standard response style." },
    {
      id: "proactive",
      name: "Proactive",
      description:
        "Start work immediately and make reasonable assumptions about routine decisions.",
    },
    {
      id: "concise",
      name: "Concise",
      description: "Keep responses brief and conversational unless the task needs more structure.",
    },
    {
      id: "explanatory",
      name: "Explanatory",
      description:
        "Add brief Insight blocks that explain non-obvious code and implementation choices.",
    },
    {
      id: "learning",
      name: "Learning",
      description: "Explain choices and leave small, meaningful pieces of code for you to write.",
    },
  ];
  const LEARNING_HINT =
    "Explain choices and leave small, meaningful pieces of code for you to write. From your next message on.";
  const select = (): HTMLSelectElement =>
    document.getElementById("output-style") as HTMLSelectElement;
  const hint = (): string => document.getElementById("output-style-hint")?.textContent ?? "";

  beforeEach(() => {
    // Static/index.html's markup before any catalog lands.
    document.body.innerHTML = `
      <select id="output-style"><option value="default" selected>Default</option></select>
      <p id="output-style-hint">Default uses Kiro's standard response style.</p>`;
  });

  it("paints the output styles the catalog serves and keeps the stored one, catalog first", () => {
    setCatalogOutputStyles(STYLES);
    applyGeneralPanel(settingsPayload({ output_style: "learning" }));

    expect(Array.from(select().options, (o) => o.value)).toEqual([
      "default",
      "proactive",
      "concise",
      "explanatory",
      "learning",
    ]);
    expect(Array.from(select().options, (o) => o.textContent)).toEqual(STYLES.map((s) => s.name));
    expect(select().value).toBe("learning");
    expect(hint()).toBe(LEARNING_HINT);
  });

  it("paints the output styles the catalog serves and keeps the stored one, settings first", async () => {
    const { settingsAsShown } = await import("./persist.js");
    const stored = settingsPayload({ output_style: "learning" });
    applyGeneralPanel(stored);
    expect(select().value).toBe("default");

    vi.mocked(settingsAsShown).mockReturnValueOnce(stored);
    setCatalogOutputStyles(STYLES);

    expect(select().options).toHaveLength(5);
    expect(select().value).toBe("learning");
    expect(hint()).toBe(LEARNING_HINT);
  });

  it("shows Default for a stored style the catalog does not serve, and writes nothing", async () => {
    const { patchSettings } = await import("./persist.js");
    setCatalogOutputStyles(STYLES);
    applyGeneralPanel(settingsPayload({ output_style: "verbose" }));

    expect(select().value).toBe("default");
    expect(hint()).toBe("Use Kiro's standard response style. From your next message on.");
    expect(patchSettings).not.toHaveBeenCalled();
  });

  it("keeps Default selectable when the catalog leaves it out", () => {
    setCatalogOutputStyles(STYLES.filter((s) => s.id !== "default"));
    applyGeneralPanel(settingsPayload({ output_style: "learning" }));
    expect(hint()).toBe(LEARNING_HINT);
    applyGeneralPanel(settingsPayload({ output_style: "verbose" }));

    expect(select().options[0]?.value).toBe("default");
    expect(select().value).toBe("default");
    expect(hint()).toBe("Default uses Kiro's standard response style.");
  });

  it("a style change writes output_style and shows that style's description", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload());
    setCatalogOutputStyles(STYLES);
    vi.mocked(patchSettings).mockClear();

    select().value = "explanatory";
    select().dispatchEvent(new Event("change"));

    expect(patchSettings).toHaveBeenLastCalledWith({ output_style: "explanatory" });
    expect(hint()).toBe(
      "Add brief Insight blocks that explain non-obvious code and implementation choices. From your next message on.",
    );
  });
});

describe("the agent engine memory limit", () => {
  function heap(): HTMLInputElement {
    return document.getElementById("engine-heap-mib") as HTMLInputElement;
  }

  function enter(value: string): void {
    heap().value = value;
    heap().dispatchEvent(new Event("change"));
  }

  beforeEach(() => {
    H.mockHeapDispatch.mockReset();
    H.adopts = true;
    document.body.innerHTML = `<input type="number" id="engine-heap-mib">`;
  });

  it("reads an empty box as the given value and refuses what is no whole number", () => {
    expect(typedMiB("", 0)).toBe(0);
    expect(typedMiB("  ", 0)).toBe(0);
    expect(typedMiB("2048", 0)).toBe(2048);
    expect(typedMiB(" 4096 ", 0)).toBe(4096);
    expect(typedMiB("1.5", 0)).toBeNull();
    expect(typedMiB("-1", 0)).toBeNull();
    expect(typedMiB("2e3", 0)).toBeNull();
    expect(typedMiB("abc", 0)).toBeNull();
    expect(typedMiB("", 8192)).toBe(8192);
  });

  it("shows the stored limit, empty for the default", () => {
    initRetention(settingsPayload({ engine_heap_mib: 3072 }));
    expect(heap().value).toBe("3072");
    applyGeneralPanel(settingsPayload({ engine_heap_mib: 0 }));
    expect(heap().value).toBe("");
  });

  it("writes the typed limit through its own action", async () => {
    const { showSaved } = await import("./save-indicator.js");
    H.mockHeapDispatch.mockResolvedValueOnce(settingsPayload({ engine_heap_mib: 2048 }));
    initRetention(settingsPayload());
    enter("2048");
    expect(H.mockHeapDispatch).toHaveBeenCalledWith({ mib: 2048 });
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalledWith("engine_heap_mib");
    });
    expect(heap().value).toBe("2048");
  });

  it("puts the server's value back when the write is refused", async () => {
    const { showError } = await import("./save-indicator.js");
    H.mockHeapDispatch.mockResolvedValueOnce(null);
    initRetention(settingsPayload({ engine_heap_mib: 3072 }));
    enter("999999");
    await vi.waitFor(() => {
      expect(showError).toHaveBeenCalledWith("engine_heap_mib");
    });
    expect(heap().value).toBe("3072");
  });

  /** Two edits in flight, answered in call order as the settings scope serializes them. */
  async function twoEdits(first: unknown, second: unknown): Promise<void> {
    let answerFirst!: (v: unknown) => void;
    let answerSecond!: (v: unknown) => void;
    H.mockHeapDispatch
      .mockReturnValueOnce(new Promise((r) => (answerFirst = r)))
      .mockReturnValueOnce(new Promise((r) => (answerSecond = r)));
    initRetention(settingsPayload({ engine_heap_mib: 3072 }));
    enter("2048");
    enter("4096");
    answerFirst(first);
    await Promise.resolve();
    answerSecond(second);
    await vi.waitFor(() => {
      expect(H.mockHeapDispatch).toHaveBeenCalledTimes(2);
    });
    await new Promise((r) => setTimeout(r, 0));
  }

  it("keeps a newer edit when an older one is refused", async () => {
    const { showError, showSaved } = await import("./save-indicator.js");
    vi.mocked(showError).mockClear();
    vi.mocked(showSaved).mockClear();
    await twoEdits(null, settingsPayload({ engine_heap_mib: 4096 }));
    expect(heap().value, "the refused older edit repaints nothing").toBe("4096");
    expect(showError).not.toHaveBeenCalledWith("engine_heap_mib");
    expect(showSaved).toHaveBeenCalledWith("engine_heap_mib");
  });

  it("goes back to the older saved edit when the newer one is refused", async () => {
    const { showError } = await import("./save-indicator.js");
    vi.mocked(showError).mockClear();
    await twoEdits(settingsPayload({ engine_heap_mib: 2048 }), null);
    expect(heap().value, "the server holds the older edit").toBe("2048");
    expect(showError).toHaveBeenCalledWith("engine_heap_mib");
  });

  it("shows newer settings' limit over a write's answer older than them", async () => {
    const { showSaved } = await import("./save-indicator.js");
    let answer!: (v: unknown) => void;
    H.mockHeapDispatch.mockReturnValueOnce(new Promise((r) => (answer = r)));
    initRetention(settingsPayload({ engine_heap_mib: 3072 }));
    enter("2048");
    applyGeneralPanel(settingsPayload({ engine_heap_mib: 4096 }));
    expect(heap().value, "the edit still saving owns the box").toBe("2048");
    H.adopts = false;
    answer(settingsPayload({ engine_heap_mib: 2048 }));
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalledWith("engine_heap_mib");
    });
    expect(heap().value).toBe("4096");
  });

  it("sends nothing for text that is no whole number", async () => {
    const { showError } = await import("./save-indicator.js");
    initRetention(settingsPayload({ engine_heap_mib: 0 }));
    enter("1.5");
    expect(H.mockHeapDispatch).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledWith("engine_heap_mib");
    expect(heap().value).toBe("");
  });
});

describe("the agent command memory limit", () => {
  function box(): HTMLInputElement {
    return document.getElementById("agent-command-memory-mib") as HTMLInputElement;
  }

  function enter(value: string): void {
    box().value = value;
    box().dispatchEvent(new Event("change"));
  }

  beforeEach(() => {
    H.mockAgentMemoryDispatch.mockReset();
    H.adopts = true;
    document.body.innerHTML = `<input type="number" id="agent-command-memory-mib">`;
  });

  it("shows the limit in force, 0 included", () => {
    initRetention(settingsPayload({ agent_command_memory_mib: 8192 }));
    expect(box().value).toBe("8192");
    applyGeneralPanel(settingsPayload({ agent_command_memory_mib: 0 }));
    expect(box().value, "0 is off, a value of its own").toBe("0");
  });

  it("saves 0 as off and an empty box as this machine's default", async () => {
    const { showSaved } = await import("./save-indicator.js");
    initRetention(
      settingsPayload({ agent_command_memory_mib: 4096, agent_command_memory_default_mib: 6144 }),
    );
    H.mockAgentMemoryDispatch.mockResolvedValueOnce(
      settingsPayload({ agent_command_memory_mib: 0, agent_command_memory_default_mib: 6144 }),
    );
    enter("0");
    expect(H.mockAgentMemoryDispatch).toHaveBeenLastCalledWith({ mib: 0 });
    await vi.waitFor(() => {
      expect(showSaved).toHaveBeenCalledWith("agent_command_memory_mib");
    });
    H.mockAgentMemoryDispatch.mockResolvedValueOnce(
      settingsPayload({ agent_command_memory_mib: 6144, agent_command_memory_default_mib: 6144 }),
    );
    enter("");
    expect(H.mockAgentMemoryDispatch).toHaveBeenLastCalledWith({ mib: 6144 });
    await vi.waitFor(() => {
      expect(box().value).toBe("6144");
    });
  });

  it("puts the server's value back when the write is refused", async () => {
    const { showError } = await import("./save-indicator.js");
    H.mockAgentMemoryDispatch.mockResolvedValueOnce(null);
    initRetention(settingsPayload({ agent_command_memory_mib: 8192 }));
    enter("512");
    await vi.waitFor(() => {
      expect(showError).toHaveBeenCalledWith("agent_command_memory_mib");
    });
    expect(box().value).toBe("8192");
  });

  it("sends nothing for text that is no whole number", async () => {
    const { showError } = await import("./save-indicator.js");
    initRetention(settingsPayload({ agent_command_memory_mib: 8192 }));
    enter("1.5");
    expect(H.mockAgentMemoryDispatch).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledWith("agent_command_memory_mib");
    expect(box().value).toBe("8192");
  });
});

describe("the knowledge index rows", () => {
  beforeEach(() => {
    document.body.innerHTML = `
      <select id="knowledge-index-type"><option value="">Default</option><option value="best">Best</option><option value="fast">Fast</option></select>
      <input type="text" id="knowledge-include-patterns">
      <input type="text" id="knowledge-exclude-patterns">
      <input type="number" id="knowledge-max-files">
      <input type="number" id="knowledge-chunk-size">
      <input type="number" id="knowledge-chunk-overlap">`;
  });

  const box = (id: string): HTMLInputElement => document.getElementById(id) as HTMLInputElement;
  const enter = (id: string, text: string): void => {
    box(id).value = text;
    box(id).dispatchEvent(new Event("change"));
  };

  it("paints every stored value, each glob list as one comma-separated line", () => {
    applyGeneralPanel(
      settingsPayload({
        knowledge_index_type: "fast",
        knowledge_include_patterns: ["docs/**", "**/*.{md,txt}"],
        knowledge_exclude_patterns: ["**/test/**"],
        knowledge_max_files: 2500,
        knowledge_chunking: { size: 256, overlap: 32 },
      }),
    );
    expect((document.getElementById("knowledge-index-type") as HTMLSelectElement).value).toBe(
      "fast",
    );
    expect(box("knowledge-include-patterns").value).toBe("docs/**, **/*.{md,txt}");
    expect(box("knowledge-exclude-patterns").value).toBe("**/test/**");
    expect(box("knowledge-max-files").value).toBe("2500");
    expect(box("knowledge-chunk-size").value).toBe("256");
    expect(box("knowledge-chunk-overlap").value).toBe("32");
  });

  it("leaves the box the reader is typing in alone", () => {
    applyGeneralPanel(settingsPayload({ knowledge_chunking: { size: 512, overlap: 128 } }));
    box("knowledge-chunk-overlap").focus();
    box("knowledge-chunk-overlap").value = "9";
    applyGeneralPanel(settingsPayload({ knowledge_chunking: { size: 300, overlap: 100 } }));
    expect(box("knowledge-chunk-overlap").value).toBe("9");
    expect(box("knowledge-chunk-size").value).toBe("300");
    box("knowledge-chunk-overlap").blur();
  });

  it("stores an index type, Default included", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload());
    const select = document.getElementById("knowledge-index-type") as HTMLSelectElement;
    select.value = "fast";
    select.dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ knowledge_index_type: "fast" });
    select.value = "";
    select.dispatchEvent(new Event("change"));
    expect(patchSettings).toHaveBeenLastCalledWith({ knowledge_index_type: "" });
  });

  it.each([
    ["knowledge-include-patterns", "knowledge_include_patterns"],
    ["knowledge-exclude-patterns", "knowledge_exclude_patterns"],
  ] as const)("stores %s as a list, keeping brace sets whole", async (id, key) => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload());
    enter(id, " docs/** ,, **/*.{ts,js}");
    expect(patchSettings).toHaveBeenLastCalledWith({ [key]: ["docs/**", "**/*.{ts,js}"] });
    expect(box(id).value, "the box shows what was sent").toBe("docs/**, **/*.{ts,js}");
    enter(id, " ");
    expect(patchSettings, "an emptied box clears the list").toHaveBeenLastCalledWith({
      [key]: [],
    });
  });

  it("puts a refused glob list back to the stored one", async () => {
    const { settingsAsShown } = await import("./persist.js");
    vi.mocked(settingsAsShown).mockReturnValue(
      settingsPayload({ knowledge_include_patterns: ["docs/**"] }),
    );
    try {
      initRetention(settingsPayload({ knowledge_include_patterns: ["docs/**"] }));
      enter("knowledge-include-patterns", "src/**");
      await flush();
      expect(box("knowledge-include-patterns").value).toBe("docs/**");
    } finally {
      vi.mocked(settingsAsShown).mockReturnValue(null);
    }
  });

  it("stores the file limit as a whole number of at least 1", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload());
    enter("knowledge-max-files", "25000");
    expect(patchSettings).toHaveBeenLastCalledWith({ knowledge_max_files: 25000 });
    enter("knowledge-max-files", "0");
    expect(patchSettings).toHaveBeenLastCalledWith({ knowledge_max_files: 1 });
  });

  it("stores the passage size and overlap together from either box", async () => {
    const { patchSettings } = await import("./persist.js");
    initRetention(settingsPayload());
    enter("knowledge-chunk-size", "256");
    expect(patchSettings).toHaveBeenLastCalledWith({
      knowledge_chunking: { size: 256, overlap: 128 },
    });
    enter("knowledge-chunk-overlap", "0");
    expect(patchSettings).toHaveBeenLastCalledWith({
      knowledge_chunking: { size: 256, overlap: 0 },
    });
  });

  // settings.validKnowledgeChunking: a size of at least 64 words, an overlap from 0 to below the size.
  it.each([
    ["10", "8", { size: 64, overlap: 8 }],
    ["512", "512", { size: 512, overlap: 511 }],
    ["100", "-3", { size: 100, overlap: 0 }],
    ["40", "100", { size: 64, overlap: 63 }],
    ["300.4", "99.6", { size: 300, overlap: 100 }],
  ] as const)(
    "brings size %s and overlap %s into kiro-cli's bounds",
    async (size, overlap, want) => {
      const { patchSettings } = await import("./persist.js");
      initRetention(settingsPayload());
      box("knowledge-chunk-size").value = size;
      enter("knowledge-chunk-overlap", overlap);
      expect(patchSettings).toHaveBeenLastCalledWith({ knowledge_chunking: want });
      expect([box("knowledge-chunk-size").value, box("knowledge-chunk-overlap").value]).toEqual([
        String(want.size),
        String(want.overlap),
      ]);
    },
  );

  it.each([
    ["", "128"],
    ["512", ""],
    ["lots", "128"],
  ])(
    "sends nothing for size %j and overlap %j, and shows the stored pair",
    async (size, overlap) => {
      const { patchSettings, settingsAsShown } = await import("./persist.js");
      vi.mocked(settingsAsShown).mockReturnValue(
        settingsPayload({ knowledge_chunking: { size: 300, overlap: 30 } }),
      );
      try {
        initRetention(settingsPayload({ knowledge_chunking: { size: 300, overlap: 30 } }));
        vi.mocked(patchSettings).mockClear();
        box("knowledge-chunk-size").value = size;
        enter("knowledge-chunk-overlap", overlap);
        expect(patchSettings).not.toHaveBeenCalled();
        expect([box("knowledge-chunk-size").value, box("knowledge-chunk-overlap").value]).toEqual([
          "300",
          "30",
        ]);
      } finally {
        vi.mocked(settingsAsShown).mockReturnValue(null);
      }
    },
  );

  it("puts a refused passage size back to the stored pair", async () => {
    const { settingsAsShown } = await import("./persist.js");
    vi.mocked(settingsAsShown).mockReturnValue(
      settingsPayload({ knowledge_chunking: { size: 512, overlap: 128 } }),
    );
    try {
      initRetention(settingsPayload());
      enter("knowledge-chunk-size", "200");
      await flush();
      expect([box("knowledge-chunk-size").value, box("knowledge-chunk-overlap").value]).toEqual([
        "512",
        "128",
      ]);
    } finally {
      vi.mocked(settingsAsShown).mockReturnValue(null);
    }
  });
});
