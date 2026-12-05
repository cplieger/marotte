// A saved effort level adopted from another tab or the kiro-cli terminal reaches a chat that has not chosen a level:
// a settings_updated frame through handlers/system.ts repaints the mounted pill (inside the active-session effect
// chat.ts installStoreSubscribers runs) and the open model card's slider, the real seed store between them.

import { vi, describe, it, expect, beforeAll } from "vitest";
// First: the bus mock's factory reads this helper while the imports below are still evaluating.
import { fireSSE, createBusMock } from "./handlers/__test-helpers__/sse-capture.js";
import { effect } from "@cplieger/reactive";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { setActive, setSessions, defaultUsage, get } from "./store.js";
import { setCatalogModels } from "./model-list.js";
import type { Session } from "./types.js";

const mocks = vi.hoisted(() => ({
  updateContextBar: vi.fn(),
  syncSettings: vi.fn(),
  onExpand: { fn: null as null | (() => void) },
}));

vi.mock("./bus.js", () =>
  createBusMock({
    onBus: vi.fn(),
    BUS_RECONCILE: "transport:reconcile",
    BUS_PAGE_RESUMED: "page:resumed",
    BUS_ENGINE_READY: "engine:ready",
    BUS_CATALOG_MODELS: "catalog:models",
  }),
);
vi.mock("./status.js", () => ({ updateContextBar: mocks.updateContextBar }));
vi.mock("./settings.js", () => ({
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
vi.mock("./permissions-ui.js", () => ({ applyPermissionsPanel: vi.fn() }));
vi.mock("./retention.js", () => ({ adoptRetention: vi.fn() }));
// The card opens through the expander, which this file drives by its onExpand.
vi.mock("./pill-expand.js", () => ({
  makeExpandable: (_pill: HTMLElement, _content: HTMLElement, opts?: { onExpand?: () => void }) => {
    mocks.onExpand.fn = opts?.onExpand ?? null;
  },
  collapseAll: vi.fn(),
}));
// turn-rail.ts pulls in scroll.ts, whose module initialisation demands a real #messages scroller.
vi.mock("./turn-rail.js", () => ({
  refreshTurnRail: vi.fn(() => Promise.resolve()),
  invalidateTurnRails: vi.fn(),
  pointTurnRail: vi.fn(),
  mountTurnRail: undefined,
  resetTurnRail: undefined,
}));
vi.mock("./store-load.js", () => ({
  loadList: vi.fn(() => Promise.resolve(true)),
  loadMessages: vi.fn(() => Promise.resolve(true)),
  scheduleListRetry: vi.fn(),
}));
vi.mock("./tabs.js", () => ({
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

function lastEffort(): string {
  const calls = mocks.updateContextBar.mock.calls;
  return String((calls[calls.length - 1]?.[0] as Record<string, unknown> | undefined)?.["effort"]);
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
  const pill = document.createElement("button");
  pill.id = "switch-model-btn";
  const card = document.createElement("div");
  card.id = "model-switch-list";
  document.body.append(pill, card);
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
    expect(lastEffort()).toMatch(/low/i);

    await savedElsewhere("high");

    expect(lastEffort()).toMatch(/high/i);
    expect(slider().getAttribute("aria-valuetext")).toMatch(/high/i);
    stop();
  });
});
