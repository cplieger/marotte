// A saved effort level adopted from another tab or the kiro-cli terminal (settings_updated hands it to
// restoreEffortDefaults) repaints the mounted pill of a chat that has not chosen a level: the real seed store and the
// real pill label, inside the active-session effect the chat view runs (chat.ts installStoreSubscribers).

import { vi, describe, it, expect } from "vitest";
import { effect } from "@cplieger/reactive";
import type { Session } from "./types.js";

const mocks = vi.hoisted(() => ({ updateContextBar: vi.fn() }));

vi.mock("./status.js", () => ({ updateContextBar: mocks.updateContextBar }));
vi.mock("./model-list.js", () => ({
  getCachedModels: () => [
    {
      model_id: "m1",
      model_name: "M1",
      effort_tiers: ["low", "medium", "high"],
      default_effort_level: "medium",
    },
  ],
}));

const { refreshContextUI } = await import("./context-ui.js");
const { restoreEffortDefaults } = await import("./session-context.js");

function session(): Session {
  return {
    id: "c-1",
    model: "m1",
    turn_count: 1,
    turns: new Map(),
    turn_order: [],
    usage: { context_pct: 10, context_size: 200_000, credits: 0, last_turn_ms: 0 },
  } as unknown as Session;
}

function lastEffort(): unknown {
  const calls = mocks.updateContextBar.mock.calls;
  return (calls[calls.length - 1]?.[0] as Record<string, unknown> | undefined)?.["effort"];
}

describe("a saved effort level adopted from elsewhere", () => {
  it("repaints the mounted pill of a chat with no level of its own", () => {
    restoreEffortDefaults({ m1: "low" });
    const s = session();
    const stop = effect(() => {
      refreshContextUI(s);
    });
    const before = lastEffort();

    restoreEffortDefaults({ m1: "high" });

    expect(before).not.toBe(lastEffort());
    expect(String(lastEffort())).toMatch(/high/i);
    stop();
  });
});
