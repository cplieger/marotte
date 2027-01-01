// Settings panel UI. Workspace preferences (notifications, theme, the file browser's
// path) live in server-side /api/settings; the three fields that are genuinely this SCREEN's live
// in device-view.ts.

import { initAllModals } from "./modals.js";
import { saidOr } from "./actions/server-sentence.js";
import { toggleSettingsView, toggleGitView } from "./tabs.js";
import { initGitBadge } from "./git-badge.js";
import { initTools, loadToolsList } from "./tools.js";
import { initCodeIntelStatus, loadCodeIntelStatus } from "./code-intel-status.js";
import { restoreNotifications } from "./notify.js";
import {
  adoptWriteAnswer,
  memoryAsShown,
  patchSettings,
  refreshSettings,
  settingsAsShown,
  showMemoryAnswer,
} from "./persist.js";
import type { EffectiveSettings } from "./persist.js";
import { dayCount } from "./retention.js";
import { agreesToDaysKept } from "./settings-fewer-days.js";
import { initSettingsChanges } from "./settings-changes.js";
import { saveOne } from "./settings-save-one.js";
import { initBackupSettings } from "./settings-backups.js";
import { initTimeZone } from "./settings-time-zone.js";
import { loadChatBackups } from "./chat-backups.js";
import type { DeviceMemory, KiroDefault } from "./wire/types.gen.js";
import { cacheTheme, cachedTheme } from "./device-view.js";
import type { ThemeChoice } from "./device-view.js";
import { applyThemeChoice, initThemeToggle } from "./theme.js";
import type { ThemeStorage } from "./legacy-ui/theme.js";
import { initSettingsTabs } from "./settings-tabs.js";
import { initIntegrationsPanel, loadIntegrationsPanel } from "./settings-integrations.js";
import { resolveIdentity, type IdentityVerdict } from "./identity.js";
import { initPermissionsUI, initNativePolicyUI, loadNativePolicy } from "./permissions-ui.js";
import { applyAgentDirs, initAgentDirsUI } from "./agent-dirs-ui.js";
import { initMCP } from "./mcp-ui.js";
import { initKnowledge, loadKnowledge } from "./knowledge.js";
import { initKnowledgeTuningControls, paintKnowledgeTuning } from "./knowledge-tuning.js";
import { initServerOptions, paintServerOptions } from "./server-options.js";
import { saveControl } from "./save-control.js";
import { apiGet } from "./api-client.js";
import { loadVersions, getVersions } from "./versions.js";
import { $, maybeEl } from "./dom.js";
import { effect, el, signal, touch } from "@cplieger/reactive";
import { adoptAPIKeySignIn, apiKeySignsIn, signInHealth } from "./signin-health.js";
import { memoryModeError, setMemoryMode } from "./actions/memory-mode.js";
import { skeletonTiming, type SkeletonTimingController } from "./legacy-ui/skeleton.js";
import { showKeyForm, showLoginModal } from "./modals.js";
import type { SignInState } from "./wire/types.gen.js";
import { initNotificationToggles } from "./settings-notifications.js";

import { showSaving, showSaved, showError } from "./save-indicator.js";
import {
  DEFAULT_MODEL_KEY,
  logout,
  removeAPIKey,
  setDefaultModel,
  setAgentCommandMemory,
  setEngineHeap,
  setKiroSetting,
} from "./actions/settings.js";
import { runDiagnostics } from "./actions/tools.js";
import { bindLoadingState, registerCleanup } from "./actions/index.js";
import { initSteeringEditor, loadSteeringDoc } from "./settings-steering.js";
import { compactionPolicy } from "./context-indicator.js";
import { onGovernanceChange, paintSettingLocks, writeSwitch } from "./governance.js";
import { paintOutputStyle, paintOutputStyleHint } from "./output-style.js";
import { resetAccountUsage } from "./account-usage.js";
import { getCachedModels, getCatalogModelsVersion } from "./model-list.js";
import { BUS_CATALOG_MODELS, onBus } from "./bus.js";
import { bindLoadingSpinner } from "./spinner.js";

// The kiro-cli settings endpoint does not go through persist.ts's settings state, so it keeps its own
// per-key write generation: only a key's newest write reports its outcome.
let kiroSeq = 0;
const kiroGen = new Map<string, number>();

/** Encapsulates the generation guard + showSaving/showSaved/showError lifecycle for dispatching
 *  a kiro-cli setting change. */
function dispatchKiroSetting(key: string, value: string, input: HTMLInputElement): void {
  showSaving(key);
  const gen = ++kiroSeq;
  kiroGen.set(key, gen);
  void setKiroSetting.dispatch({ key, value, input }, { silent: true }).then((r) => {
    if (kiroGen.get(key) !== gen) {
      return;
    }
    if (r === null) {
      showError(key);
    } else {
      showSaved(key);
    }
  });
}

export { loadSettings } from "./persist.js";

// The VALUE lives on the server. The cache lives in this browser's localStorage, owned byte-wise
// by device-view.ts, and the POLICY is here — beside the value it mirrors, which is the only place
// both halves are visible at once.

/** The theme the server last reported, or the cache before it has. Module state rather than a
 *  read of EffectiveSettings, because the toggle is constructed before the settings fetch
 *  resolves (rule 3). */
let themeChoice: ThemeChoice | null = null;

/** Separates "the server says no theme is set" from "the server has not answered", which is the
 *  distinction the one-time adoption below turns on. */
let themeLoaded = false;

/** Set while a server value is being pushed into the live controller. The controller has one
 *  write verb and it means "the user chose this", so adopting a value the server just sent would
 *  go straight back out as a PATCH — and on the settings_updated path that PATCH re-broadcasts
 *  settings_updated. */
let adoptingTheme = false;

function asThemeChoice(v: string | undefined): ThemeChoice | null {
  return v === "dark" || v === "light" || v === "system" ? v : null;
}

/** Push a choice into the live controller so the page repaints, without writing it back. */
function repaintTheme(choice: ThemeChoice): void {
  adoptingTheme = true;
  try {
    applyThemeChoice(choice);
  } finally {
    adoptingTheme = false;
  }
}

/** Fold a settings payload's theme in, and carry the cache across ONCE when the server has none. */
export function adoptThemeFromSettings(s: EffectiveSettings): void {
  const fromServer = asThemeChoice(s.theme);
  const first = !themeLoaded;
  themeLoaded = true;
  if (fromServer !== null) {
    if (themeChoice !== fromServer) {
      themeChoice = fromServer;
      cacheTheme(fromServer);
      repaintTheme(fromServer);
    }
    return;
  }
  if (!first) {
    // The server has no theme and this is not the first answer, so there is nothing to carry across
    // and nothing new to learn. Adopting the cache again would let a value the user has since
    // cleared come back.
    return;
  }
  const carried = cachedTheme();
  themeChoice = carried;
  if (carried !== null) {
    // Write it through so the value stops being cache-only and starts travelling to every other
    // device, which is what it could not do before.
    void patchSettings({ theme: carried });
  }
}

/** The theme choice in force: the server's once it has answered, the paint cache until then. */
function currentTheme(): ThemeChoice | null {
  if (!themeLoaded && themeChoice === null) {
    return cachedTheme();
  }
  return themeChoice;
}

/** Record a chosen theme: server first (the authority), cache second (the paint hint), in-memory
 *  third so a read before the PATCH lands is still right. */
function setTheme(choice: ThemeChoice): void {
  themeChoice = choice;
  themeLoaded = true;
  cacheTheme(choice);
  if (adoptingTheme) {
    return;
  }
  void patchSettings({ theme: choice }).then((r) => {
    // A failed write leaves the theme to what the page shows without it.
    const shown = r.outcome === "failed" ? settingsAsShown() : null;
    if (shown !== null) {
      adoptThemeFromSettings(shown);
    }
  });
}

/** The adapter legacy-ui/theme's createTheme persists through. Built here and INJECTED
 *  into initThemeToggle rather than reached from theme.ts, because this module already imports
 *  that one — a reverse import would be a cycle, and the direction is the reason this is a
 *  parameter. */
export const themeStorage: ThemeStorage = {
  get: () => currentTheme(),
  set: (value) => {
    setTheme(value === "light" || value === "system" ? value : "dark");
  },
};

/** @internal Test seam: forget the loaded theme so one case's choice is not the
 *  answer in the next. */
// deadset:ignore DS1102 -- test seam: resets the loaded theme choice
export function _resetThemeForTest(): void {
  themeChoice = null;
  themeLoaded = false;
  adoptingTheme = false;
}

/** Read the settings again after a settings_updated event and apply notification state only,
 *  without touching per-device UI state. Compare with restoreAll(), which also seeds the file
 *  browser path and the settings panels. Null means there is nothing to adopt
 *  (persist.refreshSettings). */
export async function syncSettings(): Promise<EffectiveSettings | null> {
  const s = await refreshSettings();
  // Applying notification state from nothing would silence or unsilence push on a network blip,
  // and from older settings it would roll back a newer write.
  if (s === null) {
    return null;
  }
  restoreNotifications(s);
  return s;
}

/** Restore the workspace prefs the loaded settings payload carries. Called once at startup, and
 *  only when the read answered, so per-device state does not belong here: a failed read never
 *  calls this. (Theme is applied separately by initThemeToggle() during initUI.) */
export function restoreAll(s: EffectiveSettings): void {
  // `ui-state.editor_files` existed only to recover a path from a synthetic `editor:<path>` id.

  restoreNotifications(s);
  // Theme is applied by initThemeToggle() (initUI), which constructs the createTheme controller —
  // it reads through the storage adapter above and applies the resolved theme on construction.
  initPermissionsUI(s);
  initAgentDirsUI();
  applyAgentDirs(s);
  initNativePolicyUI();
  applyGeneralPanel(s);
}

/** Paint the General panel's controls from shown (default s), and take the fallback numbers from s,
 *  the server's settings. Called at boot AND from the `settings_updated` arm, so a value chosen on
 *  another device reaches this screen's controls rather than only its behaviour. */
export function applyGeneralPanel(s: EffectiveSettings, shown: EffectiveSettings = s): void {
  for (const box of mibBoxes) {
    box.server = s;
  }
  applyChatRetention(shown);
  applyAgentCapabilities(shown);
  applyPanelSwitches(shown);
  for (const box of mibBoxes) {
    applyMiBBox(box, shown);
  }
  paintInterruptMode(shown);
  paintHistoryWindow(shown);
}

/** Register the General panel's `change` listeners. Once per page, from `initUI`: every one of
 *  them reads its control's own state at fire time, so none needs a payload. */
export function initGeneralPanelControls(): void {
  initChatRetentionControls();
  initAgentCapabilityControls();
  initPanelSwitchControls();
  for (const box of mibBoxes) {
    initMiBBox(box);
  }
  initInterruptModeControl();
  initHistoryWindowControl();
  initDefaultModelControl();
}

function paintInterruptMode(s: EffectiveSettings): void {
  const select = maybeEl<HTMLSelectElement>("interrupt-mode");
  if (select !== null) {
    select.value = s.interrupt_mode;
  }
}

function initInterruptModeControl(): void {
  const select = maybeEl<HTMLSelectElement>("interrupt-mode");
  select?.addEventListener("change", () => {
    const mode = select.value === "queue" ? "queue" : "steer";
    saveControl(select, { interrupt_mode: mode }, paintInterruptMode);
  });
}

function historyWindowLabel(hours: number): string {
  if (hours < 24) {
    return hours === 1 ? "1 hour" : `${String(hours)} hours`;
  }
  if (hours === 24) {
    return "24 hours";
  }
  if (hours === 168) {
    return "1 week";
  }
  return dayCount(hours / 24);
}

/** The server caps the window at Days kept where it uses it; the row reads Days kept from s so it
 *  follows a Days kept edit on this page before any settings_updated frame. */
function paintHistoryWindow(s: EffectiveSettings): void {
  const select = maybeEl<HTMLSelectElement>("history-window-hours");
  const note = maybeEl("history-window-hours-cap");
  if (select === null || note === null) {
    return;
  }
  const choices = s.history_window_choices.map(String);
  if ([...select.options].map((o) => o.value).join() !== choices.join()) {
    select.replaceChildren(
      ...s.history_window_choices.map((h) =>
        el("option", { value: String(h) }, historyWindowLabel(h)),
      ),
    );
  }
  select.value = String(s.history_window_hours);
  const days = s.chat_retention_days;
  const capHours = days > 0 ? days * 24 : Infinity;
  let capped = false;
  for (const option of select.options) {
    option.disabled = Number(option.value) > capHours;
    capped ||= option.disabled;
  }
  select.disabled = days === 0;
  if (days === 0) {
    note.replaceChildren(
      "Off while ",
      el("strong", {}, "Days kept"),
      " is 0, because a chat is deleted as soon as you close it.",
    );
  } else if (capped) {
    note.textContent = `Chat and run retention keeps closed chats ${dayCount(days)}, so the sidebar's History goes back ${dayCount(days)} at most.`;
  } else {
    // aria-describedby names this node, and a hidden node it names still feeds the description.
    note.replaceChildren();
  }
  note.hidden = days !== 0 && !capped;
}

function initHistoryWindowControl(): void {
  const select = maybeEl<HTMLSelectElement>("history-window-hours");
  select?.addEventListener("change", () => {
    saveControl(select, { history_window_hours: Number(select.value) }, paintHistoryWindow);
  });
}

// kiro-cli's cleanup.periodDays is pinned to 0/never — marotte owns retention end to end. The
// Days-kept number field carries 0 (off) .. N (keep N days); the Keep-forever checkbox overrides it
// to -1 (kept, never purged) and HIDES the Days-kept row.

/** The days last kept, which Keep forever goes back to; null while this page knows none. */
let lastDays: number | null = null;

function retentionEls(): {
  daysInput: HTMLInputElement;
  daysRow: HTMLElement | null;
  foreverInput: HTMLInputElement;
} | null {
  const daysInput = maybeEl<HTMLInputElement>("chat-retention-days");
  const foreverInput = maybeEl<HTMLInputElement>("chat-retention-forever");
  if (daysInput === null || foreverInput === null) {
    return null;
  }
  return { daysInput, daysRow: maybeEl("chat-retention-days-row"), foreverInput };
}

function paintDays(box: HTMLInputElement, shown: EffectiveSettings): void {
  if (shown.chat_retention_days >= 0) {
    lastDays = shown.chat_retention_days;
    box.value = String(lastDays);
  }
}

function applyChatRetention(s: EffectiveSettings): void {
  const els = retentionEls();
  if (els === null) {
    return;
  }
  // No coalesce: the field is required on the payload and the server resolved its default.
  const current = s.chat_retention_days;
  els.foreverInput.checked = current === -1;
  els.daysRow?.classList.toggle("hidden", current === -1);
  // Not while the reader is in the box: a remote change to any other key re-seeds the whole panel,
  // and rewriting a half-typed number under the caret is the one way that costs them work.
  if (document.activeElement !== els.daysInput) {
    paintDays(els.daysInput, s);
  } else if (current >= 0) {
    lastDays = current;
  }
}

function initChatRetentionControls(): void {
  const els = retentionEls();
  if (els === null) {
    return;
  }
  const { daysInput, daysRow, foreverInput } = els;
  /** Save `days`, asking first when something goes by them, and show what is saved. */
  const save = async (days: number): Promise<void> => {
    if (await saveOne("chats", "chat_retention_days", days, agreesToDaysKept)) {
      lastDays = days >= 0 ? days : lastDays;
    }
    const shown = settingsAsShown();
    if (shown !== null) {
      applyChatRetention(shown);
      paintDays(daysInput, shown);
      paintHistoryWindow(shown);
    }
  };

  daysInput.addEventListener("change", () => {
    if (foreverInput.checked) {
      return; // forever wins; the Days-kept row is hidden
    }
    // An empty box is no 0: 0 deletes each chat at its close.
    if (/^\d+$/.test(daysInput.value)) {
      void save(Number(daysInput.value));
      return;
    }
    const shown = settingsAsShown();
    if (shown !== null) {
      paintDays(daysInput, shown);
      paintHistoryWindow(shown);
    }
  });
  foreverInput.addEventListener("change", () => {
    daysRow?.classList.toggle("hidden", foreverInput.checked);
    if (foreverInput.checked) {
      void save(-1);
      return;
    }
    // With no number to go back to, the most the field offers.
    const days = lastDays ?? Number(daysInput.max);
    daysInput.value = String(days);
    void save(days);
  });
}

/** What the Instructions tab reads: the global-instructions document and the workspace knowledge
 *  bases. Fired once on the tab's first activation via the settings-tabs loader map. TWO lists
 *  left this panel, both because a `.kiro` inventory belongs on the page that shows `.kiro`
 *  inventories: the steering/skills/agents list, then the hooks dashboard. */
function loadInstructionsPanel(): void {
  loadSteeringDoc();
  loadKnowledge();
}

/** Fired once, on the panel's first activation, via the settings-tabs loader map. */
function loadGeneralPanel(): void {
  initExperimentalToggles();
  loadCodeIntelStatus();
  void loadChatBackups();
}

export function initUI(): void {
  initThemeToggle(themeStorage);

  $.settingsBtn.addEventListener("click", () => {
    void toggleSettingsView();
  });

  // settings-tabs.ts owns when each panel's loader runs.
  initSettingsTabs({
    general: loadGeneralPanel,
    tools: loadToolsList,
    permissions: loadNativePolicy,
    instructions: loadInstructionsPanel,
    integrations: loadIntegrationsPanel,
  });
  initSteeringEditor();
  initIntegrationsPanel();
  initGeneralPanelControls();
  initSettingsChanges();
  initTimeZone();
  initBackupSettings();
  initLogoutButton();
  initNotificationToggles();
  initDiagnostics();

  initTools();
  initCodeIntelStatus();
  initMCP();
  initKnowledge();
  initAllModals();

  $.gitBtn.addEventListener("click", () => {
    void toggleGitView();
  });
}

/** Post-auth UI init: the reads that must not fire on a login screen. */
export function initPostAuthUI(): void {
  void loadAbout();
  initGitBadge();
}

function initLogoutButton(): void {
  maybeEl("st-use-key")?.addEventListener("click", showKeyForm);
  bindLoadingState("settings.logout", $.logoutBtn);
  bindLoadingState("settings.remove_api_key", $.logoutBtn);
  $.logoutBtn.addEventListener("click", () => {
    // The callback is injected because settings.ts imports that action, so importing renderIdentity
    // there would close a cycle.
    if (keyedBy(lastVerdict)) {
      void removeAPIKey.dispatch(undefined).then((r) => {
        if (r !== null) {
          void resolveIdentity().then(renderIdentity);
        }
      });
      return;
    }
    void logout.dispatch({ render: renderIdentity, prev: currentIdentity() });
  });
}

/** It does not fetch: `versions.ts` owns GET /api/version, because the sidebar status card names
 *  both values too and a second request for the same two strings is a second thing that can
 *  disagree. */
async function loadAbout(): Promise<void> {
  await loadVersions();
  const v = getVersions();
  const marotteEl = maybeEl("about-marotte");
  const kiroEl = maybeEl("about-kirocli");
  if (marotteEl !== null) {
    marotteEl.textContent = v.marotte === "" ? "—" : v.marotte;
  }
  if (kiroEl !== null) {
    kiroEl.textContent = v.kiroCli === "" ? "—" : v.kiroCli;
  }
  const moved = maybeEl("moved-variables");
  if (moved !== null) {
    moved.classList.toggle("hidden", v.moved.length === 0);
    const words = moved.querySelector(".banner-msg") ?? moved;
    words.textContent =
      v.moved.length === 0
        ? ""
        : "These environment variables do nothing any more: " +
          v.moved.map((m) => `${m.name} (now ${m.place})`).join("; ") +
          ". Enter here what they said, then remove them from marotte's environment.";
  }
}

/** Pull a kiro-cli / KAS version out of a diagnostics report so the About panel can surface it
 *  as a dedicated row. The report is the raw `kiro-cli diagnostic --format json-pretty` output;
 *  the version lives under `q-details.version` in the Amazon-Q-derived schema, with a few
 *  fallbacks for forks that name it differently (or a server that folds it in top-level). */
export function extractDiagnosticVersion(report: string): string {
  let parsed: unknown;
  try {
    parsed = JSON.parse(report);
  } catch {
    return "";
  }
  const paths: readonly string[][] = [
    ["q-details", "version"],
    ["kiro_cli", "version"],
    ["kiro-cli", "version"],
    ["cli", "version"],
    ["version"],
    ["kiro_cli"],
    ["kas"],
  ];
  for (const path of paths) {
    const v = digPath(parsed, path);
    if (typeof v === "string" && v.trim() !== "") {
      return v.trim();
    }
  }
  return "";
}

function digPath(obj: unknown, path: readonly string[]): unknown {
  let cur: unknown = obj;
  for (const key of path) {
    if (typeof cur !== "object" || cur === null) {
      return undefined;
    }
    cur = (cur as Record<string, unknown>)[key];
  }
  return cur;
}

/** Copy `text` to the clipboard, resolving to whether it worked. The clipboard API rejects on a
 *  non-secure-context self-host (plain-http LAN IP) or in an iframe, so the caller falls back to
 *  the always-present textarea. */
async function copyToClipboard(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

/** How long the Copy control holds the run button's slot before the button comes back. Long
 *  enough to paste the report into an issue and return for a second copy; past it a reader wants
 *  a fresh report rather than a stale one, and the textarea keeps this one either way. */
const COPY_SLOT_MS = 15 * 60 * 1000;

/** Wires the "Run diagnostics" button. Shows a spinner (keeping the label) while kiro-cli
 *  collects its report, then renders the FULL report into a readonly, selectable textarea — the
 *  report can be large and the clipboard is unreachable on non-HTTPS self-hosts, so a truncated
 *  ephemeral string is never the only surface. */
export function initDiagnostics(): void {
  const btn = maybeEl<HTMLButtonElement>("diagnostics-run");
  const status = maybeEl<HTMLParagraphElement>("diagnostics-status");
  if (btn === null || status === null) {
    return;
  }

  // Announce the transient status transitions (collecting / ready / error) to assistive tech.
  // Setting the live-region role here keeps announcements working regardless of the static markup.
  status.setAttribute("role", "status");
  status.setAttribute("aria-live", "polite");

  // The run ROW is the `.section-option` holding the button and the status line. The report surface
  // stacks below it in the section's own flex column, whose gap spaces it — which is what leaves
  // the row free for the Copy control to take the button's place in.
  const row = status.parentElement ?? btn.parentElement;
  const versionRow = el("p", {
    className: "section-hint diagnostics-version",
  }) as HTMLParagraphElement;
  versionRow.hidden = true;

  const result = el("textarea", {
    className: "diagnostics-result",
    "aria-label": "Diagnostics report",
    spellcheck: "false",
  }) as HTMLTextAreaElement;
  result.readOnly = true;
  result.hidden = true;

  const copyBtn = el(
    "button",
    { type: "button", className: "btn-small diagnostics-copy" },
    "Copy report",
  ) as HTMLButtonElement;

  // `#diagnostics-run` is a deep-link target (runtime-health.ts) and cannot be removed from the
  // DOM, so the two controls SHARE the slot and hiding goes through the `.hidden` utility for both:
  // `.btn` and `.btn-small` each declare `display`, and an author-origin `display` beats the UA's
  // `[hidden]` rule at any specificity.
  const showCopy = (on: boolean): void => {
    copyBtn.classList.toggle("hidden", !on);
    btn.classList.toggle("hidden", on);
  };

  btn.after(copyBtn);
  showCopy(false);
  row?.after(versionRow, result);

  // One timer, cleared before it is re-armed, and released on unload — the only disposal hook there
  // is, since `initDiagnostics` runs once per page and the Settings tab has no per-view teardown.
  let slotTimer: ReturnType<typeof setTimeout> | undefined;
  registerCleanup(() => {
    clearTimeout(slotTimer);
  });

  copyBtn.addEventListener("click", () => {
    void copyToClipboard(result.value).then((ok) => {
      if (ok) {
        status.hidden = false;
        status.textContent = "Copied report to clipboard.";
      } else {
        // Select the text so the keyboard shortcut copies the whole report.
        result.focus();
        result.select();
        status.hidden = false;
        status.textContent = "Press Ctrl/Cmd+C to copy the selected report.";
      }
    });
  });

  bindLoadingSpinner("tools.run_diagnostics", btn);

  // eslint-disable-next-line @typescript-eslint/no-misused-promises
  btn.addEventListener("click", async () => {
    status.hidden = false;
    status.textContent = "Collecting diagnostics\u2026";
    result.hidden = true;
    versionRow.hidden = true;
    const out = await runDiagnostics.dispatch(undefined);
    if (out === null || out.error !== undefined) {
      status.textContent = out?.error ?? "Diagnostics failed. Check server logs.";
      return;
    }
    const report = out.report ?? "";
    // Full report in a selectable, newline-preserving textarea (the durable surface), plus a
    // version row when the payload carries one.
    result.value = report;
    result.hidden = false;
    const version = extractDiagnosticVersion(report);
    if (version !== "") {
      versionRow.textContent = `kiro-cli ${version}`;
      versionRow.hidden = false;
    }
    clearTimeout(slotTimer);
    showCopy(true);
    slotTimer = setTimeout(() => {
      showCopy(false);
    }, COPY_SLOT_MS);
    // Clipboard copy is a convenience; the textarea below works regardless.
    const copied = await copyToClipboard(report);
    status.textContent = copied
      ? `Report ready. Copied ${report.length.toLocaleString()} characters to your clipboard.`
      : "Report ready. Copy it from the box below.";
  });
}

/** The card's auth line, and it is only ever an ERROR now: a signed-in account's is HEALTH_LINE's. */
const AUTH_LINE: Readonly<Record<IdentityVerdict["state"], string>> = {
  signed_in: "",
  signed_out: "not signed in",
  unavailable: "unknown",
};

/** The verdict this module last rendered, held so the logout action can restore it on a refusal. */
let lastVerdict: IdentityVerdict = { state: "unavailable", reason: "not resolved yet" };

/** A signed-in account's auth row while the Kiro sign-in is not working. */
const HEALTH_LINE: Readonly<Partial<Record<SignInState, string>>> = {
  failing: "Kiro sign-in failing",
  signed_out: "Kiro sign-in ended",
};

let healthBound = false;

/** Repaint the auth row whenever the sign-in health moves; bound on the first render, which is when the card has
 *  a verdict to word. */
function bindHealthLine(): void {
  if (healthBound) {
    return;
  }
  healthBound = true;
  effect(() => {
    touch(signInHealth());
    paintAuthLine();
    if (lastVerdict.state === "unavailable" && lastVerdict.apiKey === true) {
      // The key signs in now, or another one is there.
      void resolveIdentity().then((v) => {
        if (v.state === "signed_in") {
          renderIdentity(v);
        }
      });
    }
  });
}

function paintAuthLine(): void {
  const state = signInHealth().peek()?.state ?? "none";
  const unhealthy = lastVerdict.state === "signed_in" ? HEALTH_LINE[state] : undefined;
  // A saved key that does not sign in says why.
  const why =
    lastVerdict.state === "unavailable" && lastVerdict.apiKey === true ? lastVerdict.reason : null;
  setAuthLine(unhealthy ?? why ?? AUTH_LINE[lastVerdict.state]);
}

const TEXT_SIGN_OUT = "Log out";
const TEXT_REMOVE_API_KEY = "Log out: remove the API key";

/** Whether an API key is saved, which signs in instead of an account; one that cannot be read counts. */
function keyedBy(v: IdentityVerdict): boolean {
  return v.state !== "signed_out" && (v.apiKey ?? false);
}

/** Paint the sidebar identity row, the status card's auth and sign-in lines, and Sign out. Takes the VERDICT rather
 *  than an email because three answers reach it and only one carries an address. */
export function renderIdentity(v: IdentityVerdict): void {
  if (accountOf(v) !== accountOf(lastVerdict)) {
    resetAccountUsage();
  }
  lastVerdict = v;
  const account = v.state === "signed_in" ? v : null;
  $.userEmail.textContent = account?.email ?? "";
  paintAuthLine();
  bindHealthLine();
  setSignInRows(
    account === null ? [] : [account.method, account.startUrl, account.region, account.profile],
  );
  const keyed = keyedBy(v);
  adoptAPIKeySignIn(keyed);
  const useKey = maybeEl("st-use-key");
  if (useKey !== null) {
    useKey.textContent = keyed ? "Enter another API key" : "Use an API key";
  }
  $.logoutBtn.setAttribute("data-tooltip", keyed ? TEXT_REMOVE_API_KEY : TEXT_SIGN_OUT);
}

/** The account a verdict names, as one comparable key; the usage rows belong to it. */
function accountOf(v: IdentityVerdict): string {
  return v.state === "signed_in"
    ? JSON.stringify([v.state, v.email, v.startUrl, v.region, v.profile])
    : v.state;
}

/** ONE writer of the sign-in rows and their separator: method, start URL, region and profile, each hidden when
 *  empty. */
function setSignInRows([
  method = "",
  url = "",
  region = "",
  profile = "",
]: readonly string[]): void {
  const rows: readonly [HTMLElement, string][] = [
    [$.stSignInMethod, method],
    [$.stSignInURL, url],
    [$.stSignInRegion, region],
    [$.stSignInProfile, profile],
  ];
  for (const [row, text] of rows) {
    row.textContent = text;
    row.hidden = text === "";
  }
  $.stSignInSep.hidden = rows.every(([, text]) => text === "");
}

/** What `renderIdentity` last rendered. Exported for the logout action's rollback, which
 *  receives the VALUE rather than this accessor — the action takes `{ render, prev }`, so it
 *  never reads module state of its own. */
export function currentIdentity(): IdentityVerdict {
  return lastVerdict;
}

/** ONE writer of the auth row AND its separator. Two elements, one fact: a hidden row above a
 *  visible separator leaves the card with a rule pointing at nothing, and that is a defect a
 *  second writer reintroduces by forgetting one of them. */
function setAuthLine(text: string): void {
  $.stAuth.textContent = text;
  $.stAuth.hidden = text === "";
  $.stAuthSep.hidden = text === "";
}

/** What GET /api/kiro-settings answers: the requested keys and their values, as one document.
 *  ONE REQUEST FOR EVERY FLAG, because the server reads them all in one `kiro-cli settings list`
 *  subprocess. `pinned` names the workspace file that decides a key, for a key one does. */
interface KiroSettingsPayload {
  settings?: Record<string, string>;
  pinned?: Record<string, string>;
  /** Keys whose saved model the account's full model list lacks, so a new chat opens on Kiro's default. */
  unavailable?: string[];
}

/** What the Default model row shows: the saved model ("" for Kiro default) and the workspace file
 *  pinning it ("" when none does). */
let defaultModelShown = { model: "", pin: "", unavailable: false };

/** The model a new chat opens on, as last read or saved: kiro-cli's saved default, "" for Kiro default or for a saved
 *  model the account is not offered. */
export const savedDefaultModel = signal("");

function showDefaultModel(shown: typeof defaultModelShown): void {
  defaultModelShown = shown;
  savedDefaultModel.value = shown.unavailable ? "" : shown.model;
}

/** Discards a superseded read, as togglesGen does for the switches. */
let defaultModelGen = 0;
/** The pick a write in flight carries, painted over every read and catalog repaint until it settles; null when none. */
let defaultModelPending: string | null = null;
/** Numbers writes apart from reads, so a reread during a write never strands the write's indicator. */
let defaultModelWrites = 0;

/** Kiro default, then every model the catalog lists, then the saved model when the catalog does not
 *  list it, so the row never shows a value it has no option for. */
function paintDefaultModel(): void {
  const select = maybeEl<HTMLSelectElement>("default-model");
  const pin = maybeEl("default-model-pin");
  if (select === null || pin === null) {
    return;
  }
  const { pin: file } = defaultModelShown;
  const model = defaultModelPending ?? defaultModelShown.model;
  const unavailable = defaultModelPending === null && defaultModelShown.unavailable;
  const models = getCachedModels();
  const options = [
    el("option", { value: "" }, "Kiro default"),
    ...models
      .filter((m) => !(unavailable && m.model_id === model))
      .map((m) => el("option", { value: m.model_id }, m.model_name || m.model_id)),
  ];
  if (unavailable) {
    options.push(
      el("option", { value: model }, `${model} (not offered, so new chats use Kiro default)`),
    );
  } else if (model !== "" && !models.some((m) => m.model_id === model)) {
    options.push(el("option", { value: model }, model));
  }
  select.replaceChildren(...options);
  select.value = model;
  select.disabled = file !== "";
  pin.textContent = file === "" ? "" : `Set by this workspace's ${file}. Change it there.`;
  pin.hidden = file === "";
}

/** The catalog stamp the shown verdict was asked at, committed when its read succeeds; "" before any. */
let defaultModelVerdictStamp = "";
/** Whether a read of the saved default was asked, and whether one succeeded: an asked read that never succeeded
 *  leaves an empty model unknown, not Kiro default. A page that never showed the row asks nothing. */
let defaultModelAsked = false;
let defaultModelRead = false;
/** The read whose answer judges the verdict next, 0 when none is out. */
let defaultModelReadOut = 0;
/** Failed reads at defaultModelFailedStamp: a catalog event at that stamp asks again only below the bound. */
let defaultModelFailures = 0;
let defaultModelFailedStamp = "";
const DEFAULT_MODEL_RETRIES = 3;

/** Whether the shown verdict on the saved default needs the server again. A model the picker lists is judged
 *  locally: listed means served, so only a not-offered verdict disagrees. A model the picker lacks may be served
 *  hidden, which only the full list knows: its verdict is asked once per catalog stamp. An unversioned catalog keeps
 *  the local rule that a non-empty list lacking the model disagrees with an offered verdict. */
function defaultModelVerdictStale(): boolean {
  if (defaultModelPending !== null) {
    return false;
  }
  if (!defaultModelRead) {
    return defaultModelAsked;
  }
  const { model, unavailable } = defaultModelShown;
  if (model === "") {
    return false;
  }
  const models = getCachedModels();
  const stamp = getCatalogModelsVersion();
  if (models.some((m) => m.model_id === model)) {
    return unavailable && (stamp === "" || stamp !== defaultModelVerdictStamp);
  }
  if (stamp === "") {
    return models.length > 0 && !unavailable;
  }
  return stamp !== defaultModelVerdictStamp;
}

/** One read of the saved default: its generation and the catalog stamp it is asked at. */
interface DefaultModelRead {
  readonly gen: number;
  readonly stamp: string;
}

function beginDefaultModelRead(): DefaultModelRead {
  const read = { gen: ++defaultModelGen, stamp: getCatalogModelsVersion() };
  defaultModelReadOut = read.gen;
  defaultModelAsked = true;
  return read;
}

/** Adopt a read's saved default, the workspace's pin and the stamp it was asked at, unless a newer read or write
 *  superseded it. A failed read keeps the last good paint and counts toward the retry bound at its stamp. */
function adoptDefaultModel(read: DefaultModelRead, payload: KiroSettingsPayload | null): void {
  const settles = read.gen === defaultModelReadOut;
  if (settles) {
    defaultModelReadOut = 0;
  }
  if (read.gen !== defaultModelGen || defaultModelPending !== null) {
    return;
  }
  if (payload === null) {
    if (defaultModelFailedStamp !== read.stamp) {
      defaultModelFailedStamp = read.stamp;
      defaultModelFailures = 0;
    }
    defaultModelFailures++;
    return;
  }
  showDefaultModel({
    model: payload.settings?.[DEFAULT_MODEL_KEY] ?? "",
    pin: payload.pinned?.[DEFAULT_MODEL_KEY] ?? "",
    unavailable: payload.unavailable?.includes(DEFAULT_MODEL_KEY) === true,
  });
  defaultModelRead = true;
  defaultModelVerdictStamp = read.stamp;
  defaultModelFailures = 0;
  paintDefaultModel();
  // A catalog that landed during the read was heard while the verdict was still unknown, so it is judged now.
  if (getCatalogModelsVersion() !== read.stamp) {
    judgeDefaultModelVerdict();
  }
}

/** Ask the server again when the shown verdict is stale and no read is out, within the retry bound at a stamp whose
 *  reads failed. */
function judgeDefaultModelVerdict(): void {
  if (defaultModelReadOut !== 0 || !defaultModelVerdictStale()) {
    return;
  }
  if (
    defaultModelFailedStamp === getCatalogModelsVersion() &&
    defaultModelFailures >= DEFAULT_MODEL_RETRIES
  ) {
    return;
  }
  loadDefaultModel();
}

/** Read the saved default and the workspace's pin, then adopt them into the Default model row and
 *  savedDefaultModel; a superseded read is dropped. */
export function loadDefaultModel(): void {
  const read = beginDefaultModelRead();
  void apiGet<KiroSettingsPayload>(`/api/kiro-settings?keys=${DEFAULT_MODEL_KEY}`).then(
    (payload) => {
      adoptDefaultModel(read, payload);
    },
  );
}

function initDefaultModelControl(): void {
  const select = maybeEl<HTMLSelectElement>("default-model");
  if (select === null) {
    return;
  }
  // A changed catalog can offer or withdraw the saved model, so the server judges it again (loadDefaultModel).
  onBus(BUS_CATALOG_MODELS, () => {
    paintDefaultModel();
    judgeDefaultModelVerdict();
  });
  select.addEventListener("change", () => {
    const model = select.value;
    showSaving(DEFAULT_MODEL_KEY);
    const write = ++defaultModelWrites;
    defaultModelPending = model;
    // A read already in flight answers from before this write.
    const genAtWrite = ++defaultModelGen;
    let reason = "";
    void setDefaultModel
      .dispatch(
        { model },
        {
          silent: true,
          onError: (err) => {
            reason = saidOr(err, "Could not save the default model");
          },
        },
      )
      .then((r) => {
        if (write !== defaultModelWrites) {
          return;
        }
        defaultModelPending = null;
        // A read started during the write (settings_updated) was dropped or answers from either side of it, so
        // none is adopted and one sent now is the authority: another tab may have saved after this write.
        const readDuringWrite = defaultModelGen !== genAtWrite;
        defaultModelGen++;
        if (r === null) {
          showError(DEFAULT_MODEL_KEY, reason);
          // A refusal leaves kiro-cli's value, and a workspace pin found meanwhile disables the row.
          loadDefaultModel();
          return;
        }
        showDefaultModel({ model, pin: "", unavailable: false });
        paintDefaultModel();
        showSaved(DEFAULT_MODEL_KEY);
        if (readDuringWrite) {
          loadDefaultModel();
        }
      });
  });
}

// experimentalFlags is the kiro-cli flags the UI exposes; a row here creates the toggle and its
// get/put wiring. A key belongs here only if it has a kiro-cli-SIDE role: KAS's ACP path reads no
// kiro-cli setting, so a write here reaches the TUI and the index builder, never a marotte chat.
const experimentalFlags: readonly {
  key: string;
  inputID: string;
  /** Must match the key's Seed in the server's allowedKiroSettings, or kiro-cli's own default for a key
   *  with none, because an unset key and a failed read both arrive as "". Per row, because the three
   *  polarities are not uniform. */
  defaultOn: boolean;
  inverted?: boolean;
}[] = [
  { key: "hooks.showStatus", inputID: "flag-hooks-status", defaultOn: true },
  { key: "telemetry.enabled", inputID: "flag-telemetry", defaultOn: true },
  // Checked = disable inheritance of default steering/skills/AGENTS.md by custom agents (kiro-cli
  // 2.10+). Not inverted: on = true = disabled.
  {
    key: "chat.disableInheritingDefaultResources",
    inputID: "flag-disable-inherit-resources",
    defaultOn: false,
  },
];

/** The panel's loader is reached on every settings activation, and the read behind it is a `kiro-cli
 *  settings` SPAWN with no signal, no dedupe and no coalescing of its own, so a superseded answer
 *  must be discarded rather than painted over a newer one. */
let togglesGen = 0;

/** The loader runs on every General-tab activation, so without it each activation stacked another
 *  `change` listener on every checkbox — and one click then cost N identical PUTs, each a `kiro-cli
 *  settings` spawn. */
let togglesAC: AbortController | null = null;

/** The switches a successful read has painted, which a failed read leaves alone. */
const togglesRead = new WeakSet<HTMLInputElement>();

export function initExperimentalToggles(): void {
  const inputs = experimentalFlags.map((flag) => maybeEl<HTMLInputElement>(flag.inputID));
  // The Default model row rides the same read.
  const wanted = [...experimentalFlags.map((flag) => flag.key), DEFAULT_MODEL_KEY].join(",");
  const gen = ++togglesGen;
  const modelRead = beginDefaultModelRead();
  togglesAC?.abort();
  togglesAC = new AbortController();
  const { signal } = togglesAC;
  void apiGet<KiroSettingsPayload>(`/api/kiro-settings?keys=${encodeURIComponent(wanted)}`).then(
    (payload) => {
      adoptDefaultModel(modelRead, payload);
      if (gen !== togglesGen) {
        return;
      }
      const values = payload?.settings ?? {};
      for (let i = 0; i < experimentalFlags.length; i++) {
        const input = inputs[i] ?? null;
        // A failed read keeps a value an earlier read painted: its default would present a guess as saved.
        if (input === null || (payload === null && togglesRead.has(input))) {
          continue;
        }
        if (payload !== null) {
          togglesRead.add(input);
        }
        // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
        const flag = experimentalFlags[i]!;
        const v = values[flag.key] ?? "";
        const isOn = v === "" ? flag.defaultOn : v === "true";
        writeSwitch(input, flag.inverted ? !isOn : isOn);
      }
      paintSettingLocks();
    },
  );
  for (let i = 0; i < experimentalFlags.length; i++) {
    // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
    const flag = experimentalFlags[i]!;
    const input = inputs[i] ?? null;
    if (input === null) {
      continue;
    }
    input.addEventListener(
      "change",
      () => {
        const wireValue = flag.inverted
          ? input.checked
            ? "false"
            : "true"
          : input.checked
            ? "true"
            : "false";
        dispatchKiroSetting(flag.key, wireValue, input);
      },
      { signal },
    );
  }
}

// Toggles that look like the kiro-cli flags above and are a different mechanism: they write MAROTTE
// settings through /api/settings, and internal/agent resolves each at the engine spawn or at each session
// door into the lever KAS reads.
const agentCapabilities: readonly {
  key:
    | "knowledge_enabled"
    | "model_fallback_enabled"
    | "rate_limit_retry_enabled"
    | "spec_planning_ask_first"
    | "steering_reminders_enabled"
    | "code_analysis_enabled"
    | "code_intelligence_enabled"
    | "code_review_enabled"
    | "background_jobs"
    | "background_jobs_auto_move"
    | "workflows_enabled"
    | "chat_messaging_enabled"
    | "chat_awareness_enabled"
    | "chat_local_sessions_enabled"
    | "content_collection_enabled";
  inputID: string;
}[] = [
  { key: "knowledge_enabled", inputID: "flag-knowledge" },
  { key: "model_fallback_enabled", inputID: "flag-model-fallback" },
  { key: "rate_limit_retry_enabled", inputID: "flag-rate-limit-retry" },
  { key: "spec_planning_ask_first", inputID: "flag-spec-ask-first" },
  { key: "steering_reminders_enabled", inputID: "flag-steering-reminders" },
  { key: "code_analysis_enabled", inputID: "flag-code-analysis" },
  { key: "code_intelligence_enabled", inputID: "flag-code-intelligence" },
  { key: "code_review_enabled", inputID: "flag-code-review" },
  { key: "background_jobs", inputID: "flag-background-jobs" },
  { key: "background_jobs_auto_move", inputID: "flag-background-jobs-auto-move" },
  { key: "workflows_enabled", inputID: "flag-workflows" },
  { key: "chat_messaging_enabled", inputID: "flag-chat-messaging" },
  { key: "chat_awareness_enabled", inputID: "flag-chat-awareness" },
  { key: "chat_local_sessions_enabled", inputID: "flag-chat-local-sessions" },
  { key: "content_collection_enabled", inputID: "flag-content-collection" },
];

/** The select-shaped agent capabilities, each with the values the server accepts
 *  (settings.ValidSpecPlanning and its siblings). A value outside the list, from a newer build,
 *  leaves the control as it is. */
const agentChoices: readonly {
  key:
    | "spec_planning"
    | "workflow_launch"
    | "workflow_creator_effort"
    | "code_review_launch"
    | "knowledge_index_type";
  selectID: string;
  values: readonly string[];
}[] = [
  { key: "spec_planning", selectID: "spec-planning", values: ["off", "quick", "full"] },
  {
    key: "workflow_launch",
    selectID: "workflow-launch",
    values: ["when-asked", "large-tasks", "delegate-all"],
  },
  {
    key: "workflow_creator_effort",
    selectID: "workflow-creator-effort",
    values: ["", "low", "medium", "high", "xhigh", "max"],
  },
  {
    key: "code_review_launch",
    selectID: "code-review-launch",
    values: ["when-asked", "before-pr", "autofix"],
  },
  { key: "knowledge_index_type", selectID: "knowledge-index-type", values: ["", "fast", "best"] },
];

const FEATURE_CHOICES = ["", "on", "off"] as const;

/** The follow-kiro-cli agent features as a Default / On / Off select (CloudFormation adds enforce):
 *  Default ("") sends nothing, so kiro-cli decides, and stays reachable after a choice. `defaultID`
 *  names the line stating what Default resolves to, for a key the server reports in `kiro_defaults`. */
const agentFeatureChoices: readonly {
  key:
    | "work_validation"
    | "default_v2"
    | "auto_routing"
    | "auto_delegation"
    | "cloudformation_safety_check";
  selectID: string;
  values: readonly string[];
  defaultID?: string;
}[] = [
  {
    key: "work_validation",
    selectID: "work-validation",
    values: FEATURE_CHOICES,
    defaultID: "work-validation-default",
  },
  { key: "default_v2", selectID: "default-v2", values: FEATURE_CHOICES },
  { key: "auto_routing", selectID: "auto-routing", values: FEATURE_CHOICES },
  { key: "auto_delegation", selectID: "auto-delegation", values: FEATURE_CHOICES },
  {
    key: "cloudformation_safety_check",
    selectID: "cloudformation-safety",
    values: [...FEATURE_CHOICES, "enforce"],
  },
];

function kiroDefaultLine(d: KiroDefault): string {
  return d.layer === ""
    ? `Default: ${d.value}, Kiro's built-in default.`
    : `Default: ${d.value}, set by ${d.layer_name === "" ? d.layer : d.layer_name}.`;
}

function paintFeatureChoice(
  choice: (typeof agentFeatureChoices)[number],
  s: EffectiveSettings,
): void {
  const select = maybeEl<HTMLSelectElement>(choice.selectID);
  const value = s[choice.key];
  if (select !== null && choice.values.includes(value)) {
    select.value = value;
  }
  if (choice.defaultID === undefined) {
    return;
  }
  const line = maybeEl(choice.defaultID);
  const resolved = value === "" ? s.kiro_defaults[choice.key] : undefined;
  if (line !== null) {
    line.textContent = resolved === undefined ? "" : kiroDefaultLine(resolved);
    line.classList.toggle("hidden", resolved === undefined);
  }
  const option = select?.querySelector<HTMLOptionElement>('option[value=""]');
  if (option !== null && option !== undefined) {
    option.textContent = resolved === undefined ? "Default" : `Default (${resolved.value})`;
  }
}

/** KAS's bounds for the shell timeout, in seconds (the stored value is ms). */
const SHELL_TIMEOUT_MAX_S = 1800;

/** The stored milliseconds for a typed number of seconds: 0 (unset) for an empty or non-positive
 *  entry, else clamped into KAS's 1..1800 s. */
export function shellTimeoutMs(raw: string): number {
  const s = Math.round(Number(raw.trim()));
  if (raw.trim() === "" || !Number.isFinite(s) || s <= 0) {
    return 0;
  }
  return Math.min(s, SHELL_TIMEOUT_MAX_S) * 1000;
}

/** The count a typed number asks for, clamped into 1..max; null for an empty or unreadable entry,
 *  which sends nothing because these settings have no unset value. */
function boundedCount(raw: string, max: number): number | null {
  const n = Math.round(Number(raw.trim()));
  if (raw.trim() === "" || !Number.isFinite(n)) {
    return null;
  }
  return Math.min(Math.max(n, 1), max);
}

/** Each max mirrors the server's check: settings.ValidChatMessageDeliveryLimit (kiro-cli's own bound)
 *  for the delivery limit, and settings.ValidKnowledgeMaxFiles, which has no upper bound, for the
 *  knowledge file limit. */
const countInputs = [
  { inputID: "chat-message-delivery-limit", key: "chat_message_delivery_limit", max: 500 },
  { inputID: "knowledge-max-files", key: "knowledge_max_files", max: Number.MAX_SAFE_INTEGER },
] as const;

function paintCountInputs(s: EffectiveSettings): void {
  for (const cap of countInputs) {
    const input = maybeEl<HTMLInputElement>(cap.inputID);
    if (input !== null && document.activeElement !== input) {
      input.value = String(s[cap.key]);
    }
  }
}

function initCountControls(): void {
  for (const cap of countInputs) {
    const input = maybeEl<HTMLInputElement>(cap.inputID);
    input?.addEventListener("change", () => {
      const n = boundedCount(input.value, cap.max);
      if (n === null) {
        const shown = settingsAsShown();
        if (shown !== null) {
          input.value = String(shown[cap.key]);
        }
        return;
      }
      input.value = String(n);
      saveControl(input, { [cap.key]: n }, (shown) => {
        input.value = String(shown[cap.key]);
      });
    });
  }
}

/** The ask-first switch only means something while spec planning is on. */
function paintSpecPlanning(mode: string): void {
  maybeEl("spec-planning-ask-row")?.classList.toggle("hidden", mode === "off");
}

/** Each sub-row only means something while its parent switch shows on, a lock's value included:
 *  Workflow use and planning effort under Workflows, the delivery limit under Messages between chats,
 *  automatic moves under Background jobs. */
function paintSubRows(): void {
  const workflows = maybeEl<HTMLInputElement>("flag-workflows")?.checked === true;
  maybeEl("workflow-launch-row")?.classList.toggle("hidden", !workflows);
  maybeEl("workflow-creator-effort-row")?.classList.toggle("hidden", !workflows);
  const review = maybeEl<HTMLInputElement>("flag-code-review")?.checked === true;
  const launch = maybeEl<HTMLSelectElement>("code-review-launch");
  if (launch !== null) {
    launch.disabled = !review;
  }
  const messaging = maybeEl<HTMLInputElement>("flag-chat-messaging")?.checked === true;
  maybeEl("chat-message-limit-row")?.classList.toggle("hidden", !messaging);
  const jobs = maybeEl<HTMLInputElement>("flag-background-jobs")?.checked === true;
  maybeEl("background-jobs-auto-move-row")?.classList.toggle("hidden", !jobs);
}

/** The Memory dropdown's values, mirroring marotte.DeviceMemoryOff and its siblings. */
const MEMORY_MODES = ["off", "read_only", "read_write", "learn"] as const;

/** kiro-cli offers read_write without learning only to a device already in it, so the option exists only then. */
function syncReadWriteOption(memory: HTMLSelectElement, current: string | undefined): void {
  const existing = memory.querySelector<HTMLOptionElement>('option[value="read_write"]');
  if (current !== "read_write") {
    existing?.remove();
  } else if (existing === null) {
    memory
      .querySelector('option[value="learn"]')
      ?.after(el("option", { value: "read_write" }, "Use and create when asked"));
  }
}

const MEMORY_SIGN_IN_WORDS = "Sign in to Kiro to change Memory.";
const MEMORY_READING_WORDS = "Reading…";

/** The Memory row's own state: the server's last answer (null until its engine reported a view, which the wire
 *  carries as an absent memory), whether the
 *  read has outlasted the skeleton delay, and a refused write's message. */
const memoryRow: {
  server: DeviceMemory | null;
  reading: SkeletonTimingController | null;
  slow: boolean;
  error: string;
} = { server: null, reading: null, slow: false, error: "" };

function memorySelect(): HTMLSelectElement | null {
  return maybeEl<HTMLSelectElement>("memory-mode");
}

function applyAgentCapabilities(s: EffectiveSettings): void {
  for (const cap of agentCapabilities) {
    const input = maybeEl<HTMLInputElement>(cap.inputID);
    if (input !== null) {
      writeSwitch(input, s[cap.key]);
    }
  }
  for (const choice of agentFeatureChoices) {
    paintFeatureChoice(choice, s);
  }
  paintMemory(s);
  for (const choice of agentChoices) {
    paintAgentChoice(choice, s);
  }
  paintOutputStyle(s.output_style);
  paintSpecPlanning(s.spec_planning);
  const timeout = shellTimeoutInput();
  // Not while the reader is in the box, for retention's reason.
  if (timeout !== null && document.activeElement !== timeout) {
    paintShellTimeout(timeout, s);
  }
  paintCountInputs(s);
  paintKnowledgeTuning(s);
  paintServerOptions(s);
  applyAutoCompaction(s);
  applyCompactionInstructions(s);
  paintSettingLocks();
  paintSubRows();
}

function paintMemory(s: EffectiveSettings): void {
  const memory = memorySelect();
  if (memory === null) {
    return;
  }
  memoryRow.server = s.memory ?? null;
  // A mode from a newer kiro-cli leaves the control as it is rather than selecting nothing.
  const choice = memoryAsShown();
  syncReadWriteOption(memory, choice?.mode);
  if (choice !== null && (MEMORY_MODES as readonly string[]).includes(choice.mode)) {
    memory.value = choice.mode;
  }
  if (memoryRow.server === null) {
    memoryRow.reading ??= skeletonTiming(() => {
      memoryRow.slow = true;
      paintMemoryState();
    });
  } else if (memoryRow.reading !== null) {
    const reading = memoryRow.reading;
    memoryRow.reading = null;
    reading.cancel();
    memoryRow.slow = false;
  }
  paintMemoryState();
}

/** Whether the engine's Kiro sign-in is known to be absent, so kiro-cli refuses a Memory write. */
function memorySignedOut(): boolean {
  const state = signInHealth().peek()?.state;
  return (state === "none" || state === "signed_out") && !apiKeySignsIn().peek();
}

/** Paint the line under the Memory dropdown and whether it can change: a lock, then a missing sign-in, then a read
 *  slower than the skeleton delay, then a refused write. */
function paintMemoryState(): void {
  const memory = memorySelect();
  const line = maybeEl("memory-mode-state");
  const reason = maybeEl("memory-mode-reason");
  const signIn = maybeEl<HTMLButtonElement>("memory-mode-sign-in");
  if (memory === null || line === null || reason === null || signIn === null) {
    return;
  }
  const lock = memoryRow.server?.lock ?? null;
  const signedOut = lock === null && memorySignedOut();
  const reading = memoryRow.server === null && memoryRow.slow;
  let text = memoryRow.error;
  if (lock !== null) {
    text = `Locked by ${lock.name}.`;
  } else if (signedOut) {
    text = MEMORY_SIGN_IN_WORDS;
  } else if (reading) {
    text = MEMORY_READING_WORDS;
  }
  memory.disabled = lock !== null || signedOut || reading;
  reason.textContent = text;
  signIn.classList.toggle("hidden", !signedOut);
  line.classList.toggle("hidden", text === "");
}

function initMemoryControl(): void {
  const memory = memorySelect();
  if (memory === null) {
    return;
  }
  maybeEl("memory-mode-sign-in")?.addEventListener("click", showLoginModal);
  effect(() => {
    touch(signInHealth());
    touch(apiKeySignsIn());
    paintMemoryState();
  });
  memory.addEventListener("change", () => {
    const mode = memory.value;
    // Not yet read: kiro-cli's current rows are unknown, so a write could skip a member it must change.
    if (memoryRow.server === null) {
      const shown = memoryAsShown();
      if (shown !== null) {
        memory.value = shown.mode;
      }
      return;
    }
    memoryRow.error = "";
    paintMemoryState();
    void setMemoryMode.dispatch(
      { mode },
      {
        silent: true,
        onSuccess: (row) => {
          showMemoryAnswer(row);
        },
        onError: (err) => {
          memoryRow.error = memoryModeError({ mode }, err);
        },
        onSettled: () => {
          const shown = settingsAsShown();
          if (shown !== null) {
            paintMemory(shown);
          }
        },
      },
    );
  });
}

function paintAgentChoice(choice: (typeof agentChoices)[number], s: EffectiveSettings): void {
  const select = maybeEl<HTMLSelectElement>(choice.selectID);
  if (select !== null && choice.values.includes(s[choice.key])) {
    select.value = s[choice.key];
  }
}

function shellTimeoutInput(): HTMLInputElement | null {
  return maybeEl<HTMLInputElement>("shell-command-timeout");
}

function paintShellTimeout(timeout: HTMLInputElement, s: EffectiveSettings): void {
  timeout.value =
    s.terminal_command_timeout_ms > 0 ? String(s.terminal_command_timeout_ms / 1000) : "";
}

function initAgentCapabilityControls(): void {
  for (const cap of agentCapabilities) {
    const input = maybeEl<HTMLInputElement>(cap.inputID);
    if (input === null) {
      continue;
    }
    input.addEventListener("change", () => {
      paintSubRows();
      // The settled write may have repainted the switch.
      void patchSettings({ [cap.key]: input.checked }, { el: input, key: cap.key, on: true }).then(
        paintSubRows,
      );
    });
  }
  onGovernanceChange(paintSubRows);
  for (const choice of agentFeatureChoices) {
    const select = maybeEl<HTMLSelectElement>(choice.selectID);
    select?.addEventListener("change", () => {
      saveControl(select, { [choice.key]: select.value }, (shown) => {
        paintFeatureChoice(choice, shown);
      });
    });
  }
  initMemoryControl();
  for (const choice of agentChoices) {
    const select = maybeEl<HTMLSelectElement>(choice.selectID);
    select?.addEventListener("change", () => {
      if (choice.key === "spec_planning") {
        paintSpecPlanning(select.value);
      }
      saveControl(select, { [choice.key]: select.value }, (shown) => {
        paintAgentChoice(choice, shown);
        paintSpecPlanning(shown.spec_planning);
      });
    });
  }
  const style = maybeEl<HTMLSelectElement>("output-style");
  style?.addEventListener("change", () => {
    paintOutputStyleHint(style.value);
    saveControl(style, { output_style: style.value }, (shown) => {
      paintOutputStyle(shown.output_style);
    });
  });
  const timeout = shellTimeoutInput();
  timeout?.addEventListener("change", () => {
    const ms = shellTimeoutMs(timeout.value);
    timeout.value = ms > 0 ? String(ms / 1000) : "";
    saveControl(timeout, { terminal_command_timeout_ms: ms }, (shown) => {
      paintShellTimeout(timeout, shown);
    });
  });
  initCountControls();
  initKnowledgeTuningControls();
  initServerOptions();
  initAutoCompactionControls();
  initCompactionInstructions();
}

// A switch and, while it is on, a slider. Both write /api/settings; the server resolves them at
// each session door, so a change reaches an open chat when it next opens.
// `compactionPolicy` is updated at once, so the ring follows the setting without a reload.

function autoCompactionEls(): {
  toggle: HTMLInputElement;
  row: HTMLElement;
  range: HTMLInputElement;
  value: HTMLOutputElement;
  rejected: HTMLElement;
} | null {
  const toggle = maybeEl<HTMLInputElement>("flag-auto-compaction");
  const row = maybeEl("auto-compact-row");
  const range = maybeEl<HTMLInputElement>("auto-compact-pct");
  const value = maybeEl<HTMLOutputElement>("auto-compact-pct-value");
  const rejected = maybeEl("auto-compact-rejected");
  if (toggle === null || row === null || range === null || value === null || rejected === null) {
    return null;
  }
  return { toggle, row, range, value, rejected };
}

/** The sentence for a stored point the server refused (EffectiveSettings.rejected_keys), "" when it took it. */
function rejectedPctText(s: EffectiveSettings): string {
  if (!s.rejected_keys.includes("auto_compact_pct")) {
    return "";
  }
  const { min, max } = s.auto_compact_pct_range;
  return `The saved value is outside ${String(min)}–${String(max)}%, so ${String(s.auto_compact_pct)}% is used until you pick one.`;
}

/** Show the slider row only while the switch is on, and the value beside the range. `.hidden`
 *  rather than `hidden`: `.section-option` declares `display: flex`. */
function paintAutoCompaction(enabled: boolean, pct: number): void {
  const els = autoCompactionEls();
  if (els !== null) {
    els.row.classList.toggle("hidden", !enabled);
    els.value.textContent = `${String(pct)}%`;
  }
  compactionPolicy.value = { enabled, pct };
}

function applyAutoCompaction(s: EffectiveSettings): void {
  const els = autoCompactionEls();
  if (els !== null) {
    // The range is the server's (settings.AutoCompactPctRange), set before the value so the value is not clamped.
    const { min, max, step } = s.auto_compact_pct_range;
    els.range.min = String(min);
    els.range.max = String(max);
    els.range.step = String(step);
    const rejected = rejectedPctText(s);
    els.rejected.textContent = rejected;
    els.rejected.classList.toggle("hidden", rejected === "");
    els.toggle.checked = s.auto_compaction_enabled;
    // Not while the reader is dragging it: a remote change to another key re-seeds the whole panel.
    if (document.activeElement !== els.range) {
      els.range.value = String(s.auto_compact_pct);
    }
  }
  paintAutoCompaction(s.auto_compaction_enabled, s.auto_compact_pct);
}

function initAutoCompactionControls(): void {
  const els = autoCompactionEls();
  if (els === null) {
    return;
  }
  const { toggle, range } = els;
  toggle.addEventListener("change", () => {
    paintAutoCompaction(toggle.checked, Number(range.value));
    void patchSettings(
      { auto_compaction_enabled: toggle.checked },
      { el: toggle, key: "auto_compaction_enabled", on: true },
    ).then(() => {
      // The settled write may have repainted the switch.
      paintAutoCompaction(toggle.checked, Number(range.value));
    });
  });
  // `input` repaints the readout while dragging; only `change`, the released gesture, writes.
  range.addEventListener("input", () => {
    paintAutoCompaction(toggle.checked, Number(range.value));
  });
  range.addEventListener("change", () => {
    saveControl(range, { auto_compact_pct: Number(range.value) }, (shown) => {
      range.value = String(shown.auto_compact_pct);
      paintAutoCompaction(shown.auto_compaction_enabled, shown.auto_compact_pct);
    });
  });
}

// Settings > Custom instructions. The text rides every chat door, so an open chat takes a change at its next message.

function compactionInstructionsEls(): {
  box: HTMLTextAreaElement;
  count: HTMLOutputElement;
  rejected: HTMLElement;
} | null {
  const box = maybeEl<HTMLTextAreaElement>("compaction-instructions");
  const count = maybeEl<HTMLOutputElement>("compaction-instructions-count");
  const rejected = maybeEl("compaction-instructions-rejected");
  if (box === null || count === null || rejected === null) {
    return null;
  }
  return { box, count, rejected };
}

/** The count in the unit the server's cap and maxlength both use, UTF-16 code units. */
function paintCompactionCount(box: HTMLTextAreaElement, count: HTMLOutputElement): void {
  count.textContent = `${String(box.value.length)} / ${String(box.maxLength)}`;
}

function applyCompactionInstructions(s: EffectiveSettings): void {
  const els = compactionInstructionsEls();
  if (els === null) {
    return;
  }
  const { box, count, rejected } = els;
  box.maxLength = s.compaction_instructions_max;
  const refused = s.rejected_keys.includes("compaction_instructions")
    ? `The saved instructions are not text of at most ${String(s.compaction_instructions_max)} characters, so none are used until you save new ones.`
    : "";
  rejected.textContent = refused;
  rejected.classList.toggle("hidden", refused === "");
  // Not while the reader is in the box, for retention's reason.
  if (document.activeElement !== box) {
    box.value = s.compaction_instructions;
  }
  paintCompactionCount(box, count);
}

function initCompactionInstructions(): void {
  const els = compactionInstructionsEls();
  if (els === null) {
    return;
  }
  const { box, count } = els;
  box.addEventListener("input", () => {
    paintCompactionCount(box, count);
  });
  box.addEventListener("change", () => {
    saveControl(box, { compaction_instructions: box.value }, (shown) => {
      box.value = shown.compaction_instructions;
      paintCompactionCount(box, count);
    });
  });
}

// Each writes one /api/settings boolean, never the kiro-cli settings endpoint. The MCP wait switch
// lives on Settings > Tools; the others on General.
const panelSwitches: readonly {
  key:
    | "debug_logs"
    | "guard_payload_links"
    | "high_throughput_optimizations"
    | "mcp_wait_for_ready"
    | "nightly_backup"
    | "prune_step_logs";
  inputID: string;
}[] = [
  { key: "guard_payload_links", inputID: "flag-guard-payload-links" },
  { key: "prune_step_logs", inputID: "flag-prune-step-logs" },
  { key: "nightly_backup", inputID: "flag-nightly-backup" },
  { key: "debug_logs", inputID: "flag-debug-logs" },
  { key: "high_throughput_optimizations", inputID: "flag-high-throughput" },
  { key: "mcp_wait_for_ready", inputID: "mcp-wait-for-ready" },
];

function applyPanelSwitches(s: EffectiveSettings): void {
  for (const sw of panelSwitches) {
    const input = maybeEl<HTMLInputElement>(sw.inputID);
    if (input !== null) {
      input.checked = s[sw.key];
    }
  }
}

function initPanelSwitchControls(): void {
  for (const sw of panelSwitches) {
    const input = maybeEl<HTMLInputElement>(sw.inputID);
    if (input === null) {
      continue;
    }
    input.addEventListener("change", () => {
      void patchSettings({ [sw.key]: input.checked }, { el: input, key: sw.key, on: true });
    });
  }
}

/** The MiB for a typed value: empty for an empty box, the whole number otherwise, or null for text that is no
 *  whole number. The server owns the bounds. */
export function typedMiB(raw: string, empty: number): number | null {
  const t = raw.trim();
  if (t === "") {
    return empty;
  }
  return /^\d+$/.test(t) ? Number(t) : null;
}

/** A MiB box that saves on change through its own action. */
interface MiBBox {
  readonly key: "engine_heap_mib" | "agent_command_memory_mib";
  readonly inputID: string;
  readonly save: { dispatch(args: { mib: number }): Promise<EffectiveSettings | null> };
  /** The value an empty box saves, from the server's settings. */
  readonly empty: (s: EffectiveSettings) => number;
  /** The box's text for a value. */
  readonly text: (mib: number) => string;
  /** The server's last settings, which a refused entry goes back to. */
  server: EffectiveSettings | null;
  /** The newest edit still saving, which owns the box and the indicator: only its answer paints. */
  edit: { readonly gen: number; readonly mib: number } | null;
  edits: number;
}

const heapBox: MiBBox = {
  key: "engine_heap_mib",
  inputID: "engine-heap-mib",
  save: setEngineHeap,
  empty: () => 0,
  text: (mib) => (mib > 0 ? String(mib) : ""),
  server: null,
  edit: null,
  edits: 0,
};

/** 0 is off, so the box always shows a number; an empty box saves this machine's default. */
const agentMemoryBox: MiBBox = {
  key: "agent_command_memory_mib",
  inputID: "agent-command-memory-mib",
  save: setAgentCommandMemory,
  empty: (s) => s.agent_command_memory_default_mib,
  text: String,
  server: null,
  edit: null,
  edits: 0,
};

const mibBoxes = [heapBox, agentMemoryBox];

function paintMiBBox(box: MiBBox, input: HTMLInputElement, mib: number | undefined): void {
  input.value = mib === undefined ? "" : box.text(mib);
}

function applyMiBBox(box: MiBBox, s: EffectiveSettings): void {
  const input = maybeEl<HTMLInputElement>(box.inputID);
  // Not while the reader is in the box, for retention's reason, nor over an edit still saving.
  if (input !== null && document.activeElement !== input && box.edit === null) {
    paintMiBBox(box, input, s[box.key]);
  }
}

function initMiBBox(box: MiBBox): void {
  const input = maybeEl<HTMLInputElement>(box.inputID);
  input?.addEventListener("change", () => {
    const serverMiB = (): number | undefined => box.server?.[box.key];
    const mib =
      box.server === null ? typedMiB(input.value, 0) : typedMiB(input.value, box.empty(box.server));
    if (mib === null) {
      showError(box.key);
      paintMiBBox(box, input, box.edit?.mib ?? serverMiB());
      return;
    }
    const edit = { gen: ++box.edits, mib };
    box.edit = edit;
    showSaving(box.key);
    void box.save.dispatch({ mib }).then((r) => {
      // An answer the page does not adopt leaves box.server to the settings it holds.
      const current = r !== null && adoptWriteAnswer(r);
      if (current) {
        box.server = r;
      }
      if (box.edit?.gen !== edit.gen) {
        return;
      }
      box.edit = null;
      // A saved empty box shows the default the server chose for it.
      paintMiBBox(box, input, serverMiB());
      if (r === null) {
        showError(box.key);
        return;
      }
      showSaved(box.key);
    });
  });
}
