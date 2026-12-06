// A saved effort level adopted from another tab or the kiro-cli terminal reaches a chat that has not chosen a level:
// a settings_updated frame through handlers/system.ts repaints the mounted pill (this file's effect calls
// refreshContextUI on the active session) and the open model card's slider, the real seed store between them.

import { vi, describe, it, expect, beforeAll } from "vitest";
// First: the bus mock's factory reads this helper while the imports below are still evaluating.
import { fireSSE, createBusMock } from "./handlers/__test-helpers__/sse-capture.js";
import { effect } from "@cplieger/reactive";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { setActive, setSessions, defaultUsage, get } from "./store.js";
import { setCatalogModels } from "./model-list.js";
import type { Session } from "./types.js";

// Hoisted above the imports: scroll.ts, which turn-rail.ts imports, demands the chat scroller's elements as it loads.
vi.hoisted(() => {
  for (const id of [
    "messages",
    "messages-wrap",
    "messages-wrap-outer",
    "chat-view",
    "scroll-bottom",
    "banner-stack",
  ]) {
    const d = document.createElement("div");
    d.id = id;
    document.body.append(d);
  }
});

const mocks = vi.hoisted(() => ({
  syncSettings: vi.fn(),
  onExpand: { fn: null as null | (() => void) },
}));

vi.mock("./bus.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...createBusMock({
    onBus: vi.fn(),
    BUS_RECONCILE: "transport:reconcile",
    BUS_PAGE_RESUMED: "page:resumed",
    BUS_ENGINE_READY: "engine:ready",
    BUS_CATALOG_MODELS: "catalog:models",
  }),
}));
vi.mock("./settings.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  syncSettings: mocks.syncSettings,
  adoptThemeFromSettings: vi.fn(),
  applyGeneralPanel: vi.fn(),
  loadDefaultModel: vi.fn(),
  currentIdentity: () => ({
    state: "signed_in",
    email: "",
    method: "",
    startUrl: "",
    region: "",
    apiKey: false,
  }),
}));
vi.mock("./permissions-ui.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  applyPermissionsPanel: vi.fn(),
}));
vi.mock("./retention.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  adoptRetention: vi.fn(),
}));
// The card opens through the expander, which this file drives by its onExpand.
vi.mock("./pill-expand.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  makeExpandable: (_pill: HTMLElement, _content: HTMLElement, opts?: { onExpand?: () => void }) => {
    mocks.onExpand.fn = opts?.onExpand ?? null;
  },
  collapseAll: vi.fn(),
}));
vi.mock("./turn-rail.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  refreshTurnRail: vi.fn(() => Promise.resolve()),
  invalidateTurnRails: vi.fn(),
  pointTurnRail: vi.fn(),
  mountTurnRail: undefined,
  resetTurnRail: undefined,
}));
vi.mock("./store-load.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  loadList: vi.fn(() => Promise.resolve(true)),
  loadMessages: vi.fn(() => Promise.resolve(true)),
  scheduleListRetry: vi.fn(),
}));
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  // Undefined: present only so real-ESM linking succeeds.
  activateTab: undefined,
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
  closeTab: vi.fn(),
  hasTab: vi.fn(() => true),
  refreshActiveView: vi.fn(),
  tabIdFor: vi.fn(() => ""),
  setTabStatus: vi.fn(),
}));

await import("./handlers/system.js");
const { refreshContextUI } = await import("./context-ui.js");
const { initModelSwitcher } = await import("./model-switcher.js");

function session(): Session {
  return {
    id: "c-1",
    name: "seeded",
    model: "m1",
    acp_session_id: "",
    current_mode_id: "",
    usage: { ...defaultUsage(), context_pct: 10, context_size: 200_000 },
    turns: new Map(),
    turn_order: [],
    turn_count: 1,
    has_more: false,
    thinking: false,
    working_label: "Thinking",
  };
}

/** The real context bar paints on its next frame: wait for the pill to name level, in its text and in the button's
 *  accessible name. */
async function pillShows(level: string): Promise<void> {
  await vi.waitFor(() => {
    expect(document.getElementById("ctx-effort-pill")?.textContent).toBe(`· ${level}`);
  });
  expect(document.getElementById("switch-model-btn")?.getAttribute("aria-label")).toBe(
    `Switch model, currently m1 at ${level} reasoning effort`,
  );
}

function slider(): HTMLElement {
  const found = [...document.querySelectorAll<HTMLElement>('[role="slider"]')];
  expect(found, "the card renders exactly one slider").toHaveLength(1);
  return found[0] as HTMLElement;
}

/** Deliver a settings_updated frame whose refetch carries `level` as m1's saved effort. */
async function savedElsewhere(level: string): Promise<void> {
  mocks.syncSettings.mockResolvedValueOnce(settingsPayload({ effort_defaults: { m1: level } }));
  fireSSE("settings_updated", "", { settings_epoch: 0, settings_revision: 0 });
  await vi.waitFor(() => {
    expect(slider().dataset["level"]).toBe(level);
  });
}

beforeAll(() => {
  // The context bar's own elements, as index.html mounts them, so the real renderer paints the pill.
  document.body.insertAdjacentHTML(
    "beforeend",
    `<button id="context-indicator"><span id="context-label"></span></button>
     <span id="ctx-tokens"></span><span id="ctx-credits"></span><span id="ctx-turns"></span>
     <span id="ctx-last-turn"></span><span id="ctx-entries"></span><span id="ctx-tools"></span>
     <span id="ctx-compact-row"><span id="ctx-compact-at"></span></span>
     <span id="ctx-metering" class="hidden" role="group"></span>
     <button id="switch-model-btn"><span id="ctx-model-pill"></span><span id="ctx-effort-pill" class="hidden"></span></button>
     <div id="model-switch-list"></div>`,
  );
  setCatalogModels([
    {
      model_id: "m1",
      model_name: "M1",
      effort_tiers: ["low", "medium", "high"],
      default_effort_level: "medium",
    },
  ]);
  setSessions([session()]);
  setActive("c-1");
  initModelSwitcher(() => Promise.resolve());
});

describe("a saved effort level adopted from elsewhere", () => {
  it("repaints the mounted pill and the open slider of a chat with no level of its own", async () => {
    const stop = effect(() => {
      const s = get("c-1");
      if (s !== undefined) {
        refreshContextUI(s);
      }
    });
    mocks.onExpand.fn?.();
    await savedElsewhere("low");
    await pillShows("low");

    await savedElsewhere("high");

    await pillShows("high");
    expect(slider().getAttribute("aria-valuetext")).toMatch(/high/i);
    stop();
  });
});
