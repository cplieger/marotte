import { describe, expect, it, vi } from "vitest";

// The network edge answers each read when the case says so, so read order is the case's.
const net = vi.hoisted(() => ({
  pending: [] as ((body: unknown) => void)[],
}));
vi.mock(import("./api-client.js"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    apiGetTyped: <T>(_path: string, decode: (v: unknown) => T): Promise<T | null> =>
      new Promise((resolve) => {
        net.pending.push((body) => {
          resolve(body === null ? null : decode(body));
        });
      }),
  } as unknown as typeof actual;
});
const bus = vi.hoisted(() => ({
  sse: new Map<string, () => void>(),
  busHandlers: new Map<string, () => void>(),
}));
vi.mock(import("./bus.js"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    onSSE: ((type: string, fn: () => void) => {
      bus.sse.set(type, fn);
      return () => undefined;
    }) as unknown as typeof actual.onSSE,
    onBus: ((type: string, fn: () => void) => {
      bus.busHandlers.set(type, fn);
      return () => undefined;
    }) as unknown as typeof actual.onBus,
  };
});

import { BUS_PAGE_RESUMED, BUS_RECONCILE } from "./bus.js";
import {
  STANDING_RETRY_MIN_MS,
  STANDING_RETRY_MAX_MS,
  configStanding,
  notLoaded,
  notLoadedText,
  refreshConfigStanding,
} from "./config-standing.js";

function answer(i: number, body: unknown): void {
  const reply = net.pending[i];
  if (reply === undefined) {
    throw new Error(`no read ${String(i)} is out`);
  }
  reply(body);
}

const disabled = (key: string, layer: string): Record<string, unknown> => ({
  type: "mcp-server",
  key,
  kind: "disabled",
  decided_by: layer,
  decided_by_name: layer,
});

describe("the configuration standing store", () => {
  it("keeps the newest read's answer when an older read lands last", async () => {
    refreshConfigStanding();
    refreshConfigStanding();
    answer(1, { standing: [disabled("srv", "Workspace")], load_errors: {} });
    await vi.waitFor(() => {
      expect(configStanding.peek().servers.get("srv")?.decided_by).toBe("Workspace");
    });
    answer(0, { standing: [], load_errors: {} });
    await Promise.resolve();
    await Promise.resolve();
    expect(configStanding.peek().servers.get("srv")?.decided_by).toBe("Workspace");
  });

  it("keeps the last answer when a read fails", async () => {
    net.pending = [];
    refreshConfigStanding();
    answer(0, null);
    await Promise.resolve();
    await Promise.resolve();
    expect(configStanding.peek().servers.get("srv")?.decided_by).toBe("Workspace");
    // A read that lands cancels the retry the failure scheduled, so none fires in a later case.
    refreshConfigStanding();
    answer(1, { standing: [disabled("srv", "Workspace")], load_errors: {} });
    await vi.waitFor(() => {
      expect(configStanding.peek().servers.get("srv")).toBeDefined();
    });
  });

  it("keeps the first standing KAS lists for a key", async () => {
    net.pending = [];
    refreshConfigStanding();
    answer(0, {
      standing: [disabled("dup", "Workspace"), disabled("dup", "Machine Administrator")],
      load_errors: {},
    });
    await vi.waitFor(() => {
      expect(configStanding.peek().servers.get("dup")?.decided_by).toBe("Workspace");
    });
  });

  // The change a failed read was sent for is announced once, so the store retries it itself, and at once on a resume.
  it("retries a failed newest read with a growing wait, and at once on a page resume", async () => {
    vi.useFakeTimers();
    try {
      net.pending = [];
      refreshConfigStanding();
      answer(0, null);
      await vi.advanceTimersByTimeAsync(STANDING_RETRY_MIN_MS - 1);
      expect(net.pending).toHaveLength(1);
      await vi.advanceTimersByTimeAsync(1);
      expect(net.pending).toHaveLength(2);
      answer(1, null);
      await vi.advanceTimersByTimeAsync(2 * STANDING_RETRY_MIN_MS - 1);
      expect(net.pending).toHaveLength(2);
      bus.busHandlers.get(BUS_PAGE_RESUMED)?.();
      expect(net.pending).toHaveLength(3);
      answer(2, { standing: [disabled("late", "Workspace")], load_errors: {} });
      await vi.advanceTimersByTimeAsync(0);
      expect(configStanding.peek().servers.get("late")?.decided_by).toBe("Workspace");
      await vi.advanceTimersByTimeAsync(STANDING_RETRY_MAX_MS);
      expect(net.pending).toHaveLength(3);
      bus.busHandlers.get(BUS_PAGE_RESUMED)?.();
      expect(net.pending).toHaveLength(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("re-reads on config_standing_changed and on every stream gap", () => {
    net.pending = [];
    bus.sse.get("config_standing_changed")?.();
    expect(net.pending).toHaveLength(1);
    bus.busHandlers.get(BUS_RECONCILE)?.();
    expect(net.pending).toHaveLength(2);
  });
});

describe("notLoaded", () => {
  const scope = "ws/.kiro";
  const skill = `${scope}/skills/a/SKILL.md`;
  const before = "2026-11-20T00:59:00Z";
  const after = "2026-11-20T01:01:00Z";
  const row = (path: string, modified_at: string | undefined, category = "skill") =>
    modified_at === undefined ? { category, path } : { category, path, modified_at };

  async function read(loaded: unknown): Promise<void> {
    net.pending = [];
    refreshConfigStanding();
    answer(0, { standing: [], load_errors: {}, ...(loaded === null ? {} : { loaded }) });
    await vi.waitFor(() => {
      expect(configStanding.peek().loaded === null).toBe(loaded === null);
    });
  }

  it("judges nothing before kiro-cli's first read", async () => {
    await read(null);
    expect(notLoaded(row(skill, before))).toBe(false);
  });

  it("marks a skill or agent row under the scope that the read did not load, once its file predates the read", async () => {
    await read({ scope, keys: [`${scope}/agents/ok.json`], read_at: "2026-11-20T01:00:00Z" });
    expect(notLoaded(row(skill, before))).toBe(true);
    expect(notLoaded(row(`${scope}/agents/gone.json`, before, "agent"))).toBe(true);
    expect(notLoaded(row(skill, after)), "a file written after the read").toBe(false);
    expect(notLoaded(row(skill, undefined)), "a file with no known mtime").toBe(false);
    expect(notLoaded(row(`${scope}/agents/ok.json`, before, "agent")), "a loaded file").toBe(false);
    expect(notLoaded(row("ws/repo/.kiro/skills/a/SKILL.md", before)), "another tree").toBe(false);
    expect(notLoaded(row("ws/.kiro-old/skills/a/SKILL.md", before)), "a look-alike tree").toBe(
      false,
    );
    expect(notLoaded(row(`${scope}/steering/s.md`, before, "steering")), "a steering doc").toBe(
      false,
    );
  });

  it("judges nothing when the read named no scope", async () => {
    await read({ scope: "", keys: [], read_at: "2026-11-20T01:00:00Z" });
    expect(notLoaded(row(skill, before))).toBe(false);
  });
});

describe("notLoadedText", () => {
  it("prefers kiro-cli's own error, then the file's broken rule, then a generic sentence", () => {
    const err = { at: "2026-10-16T00:00:00Z", reason_code: "invalid_json", error: "bad json" };
    const doc = {
      category: "agent",
      path: "ws/.kiro/agents/a.json",
      kas_refusal: "agent_cli_only",
    };
    expect(notLoadedText(doc, err)).toBe("kiro-cli could not load this agent: bad json");
    expect(notLoadedText(doc)).toBe(
      "kiro-cli did not load this agent: a .json agent with allowedTools or toolsSettings also needs a permissions block",
    );
    expect(notLoadedText({ ...doc, kas_refusal: "a_future_code" })).toBe(
      "kiro-cli did not load this file",
    );
    expect(notLoadedText({ category: "skill", path: "x" })).toBe("kiro-cli did not load this file");
  });
});
