import { describe, it, expect, vi, beforeAll, afterAll, beforeEach } from "vitest";
import type * as ApiClient from "./api-client.js";
import type * as BannerStack from "./banner-stack.js";
import type * as Confirm from "./confirm.js";
import type { Confirmation } from "./confirm.js";
import type * as Persist from "./persist.js";
import type { PatchAnswer } from "./persist.js";
import type * as SettingsActions from "./actions/settings.js";
import type { EngineStatus } from "./wire/types.gen.js";
import indexHtml from "../static/index.html?raw";
import { settingsPayload } from "./__test-helpers__/settings.js";

vi.mock("./banner-stack.js", async (importOriginal) => ({
  ...(await importOriginal<typeof BannerStack>()),
  showBanner: vi.fn(),
  clearBannerCodes: vi.fn(),
}));

const { mockConfirm, mockRestart, mockGet, mockPatch, calls } = vi.hoisted(() => ({
  mockConfirm: vi.fn<(q: Confirmation) => Promise<boolean>>(),
  mockRestart: vi.fn<(args: undefined) => Promise<unknown>>(),
  mockGet: vi.fn<(path: string) => Promise<unknown>>(),
  mockPatch: vi.fn<(patch: object) => Promise<PatchAnswer>>(),
  calls: [] as string[],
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
vi.mock("./persist.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Persist>()),
  patchSettings: mockPatch,
}));

import { adoptEngineStatus } from "./engine-status.js";
import { shownSettingsSignal } from "./persist.js";
import { initWorkspaceTrust, notAppliedText } from "./workspace-trust.js";

let seq = 0;

/** A status newer than every one built before it. */
function status(over: Partial<EngineStatus> = {}): EngineStatus {
  seq += 1;
  return {
    version: { boot_ms: 1_760_000_000_000, seq },
    since: "2026-10-16T00:00:00Z",
    state: "ready",
    busy: { turns: [], runs: [], jobs: [] },
    restart: { pending: false, reasons: [], config_unreadable: false },
    unavailable: false,
    untrusted: false,
    ...over,
  };
}

/** What the engine says right after a trust write that busy work holds back from its automatic restart. */
const heldByWork = (): EngineStatus =>
  status({
    busy: { turns: [{ chat_id: "c-a", name: "A" }], runs: [], jobs: [] },
    restart: { pending: true, reasons: ["workspace_trust"], config_unreadable: false },
  });

/** Answer the confirm's status read, then the read after the write, each once. */
function reads(beforeConfirm: EngineStatus, afterWrite: EngineStatus | null): void {
  for (const s of [beforeConfirm, afterWrite]) {
    mockGet.mockImplementationOnce(() => {
      calls.push("read");
      return Promise.resolve(s);
    });
  }
}

/** Let the change handler finish whatever follows the read after the write. */
async function settled(): Promise<void> {
  await vi.waitFor(() => {
    expect(mockGet).toHaveBeenCalledTimes(2);
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
}

const select = (): HTMLSelectElement =>
  document.getElementById("workspace-trust") as HTMLSelectElement;
const applied = (): HTMLElement =>
  document.getElementById("workspace-trust-applied") as HTMLElement;

function choose(value: string): void {
  select().value = value;
  select().dispatchEvent(new Event("change"));
}

beforeAll(() => {
  const page = new DOMParser().parseFromString(indexHtml, "text/html");
  const row = page.getElementById("workspace-trust")?.closest(".section-option");
  document.body.replaceChildren(document.importNode(row!, true));
  initWorkspaceTrust();
});

afterAll(() => {
  document.body.replaceChildren();
});

beforeEach(() => {
  calls.length = 0;
  mockConfirm.mockReset().mockImplementation(() => {
    calls.push("confirm");
    return Promise.resolve(true);
  });
  mockPatch.mockReset().mockImplementation((patch) => {
    calls.push(`patch ${JSON.stringify(patch)}`);
    return Promise.resolve({ outcome: "committed", settings: settingsPayload(patch) });
  });
  mockRestart.mockReset().mockImplementation(() => {
    calls.push("restart");
    return Promise.resolve(true);
  });
  mockGet.mockReset().mockImplementation(() => {
    calls.push("read");
    return Promise.resolve(status());
  });
  shownSettingsSignal.value = settingsPayload({ workspace_trust: "trusted" });
  adoptEngineStatus(status());
});

describe("the Workspace trust row", () => {
  it("ships a labelled select with a save slot, a hint and the applied line", () => {
    expect(select().labels?.[0]?.textContent).toBe("Workspace trust");
    expect([...select().options].map((o) => o.value)).toEqual(["trusted", "untrusted"]);
    expect(select().getAttribute("aria-describedby")?.split(" ")).toEqual(
      expect.arrayContaining(["workspace-trust-hint", "workspace-trust-applied"]),
    );
    expect(document.querySelector('[data-save-status="workspace_trust"]')).not.toBeNull();
    expect(applied().classList.contains("hidden")).toBe(true);
  });

  // The asks are the agent's, and what still loads is named, so the reader does not take Untrusted for a sandbox.
  it("names what still loads and what the mode leaves alone", () => {
    const hint = document.getElementById("workspace-trust-hint")?.textContent ?? "";
    expect(hint).toContain(
      "The steering in ~/.kiro/steering and the MCP servers you add in marotte still load.",
    );
    expect(hint).toContain("Every agent shell, MCP and power call asks first");
    expect(hint).toContain("The browser Shell and marotte's own file operations are not affected.");
  });

  it("paints the stored choice", () => {
    shownSettingsSignal.value = settingsPayload({ workspace_trust: "untrusted" });
    expect(select().value).toBe("untrusted");
    shownSettingsSignal.value = settingsPayload({ workspace_trust: "trusted" });
    expect(select().value).toBe("trusted");
  });

  it("confirms, saves, then restarts the engine busy work holds, in that order", async () => {
    reads(
      status({ busy: { turns: [{ chat_id: "c-a", name: "A" }], runs: [], jobs: [] } }),
      heldByWork(),
    );
    choose("untrusted");
    await vi.waitFor(() => {
      expect(calls).toEqual([
        "read",
        "confirm",
        'patch {"workspace_trust":"untrusted"}',
        "read",
        "restart",
      ]);
    });
    const q = mockConfirm.mock.calls[0]?.[0];
    expect(q?.title).toBe("Change workspace trust?");
    expect(q?.confirmLabel).toBe("Change and restart");
    expect(q?.variant).toBe("destructive");
    expect(q?.body).toMatch(/^Untrusted loads nothing from your workspace folders/);
    // The asks are the agent's: the browser Shell and marotte's own operations never ask.
    expect(q?.body).toContain("every agent shell, MCP and power call asks first");
    expect(q?.body).toContain(
      "The browser Shell and marotte's own file operations are not affected",
    );
    expect(q?.body).toMatch(/repository workflow recipe stop launching\. /);
    expect(q?.body).toMatch(/Restarting stops the reply in 1 chat: A\.$/);
  });

  it("names what Trusted brings back when switching to it", async () => {
    shownSettingsSignal.value = settingsPayload({ workspace_trust: "untrusted" });
    reads(status({ untrusted: true }), heldByWork());
    choose("trusted");
    await vi.waitFor(() => {
      expect(calls.at(-1)).toBe("restart");
    });
    expect(mockConfirm.mock.calls[0]?.[0].body).toMatch(/^Trusted loads/);
    expect(mockPatch).toHaveBeenCalledWith({ workspace_trust: "trusted" });
  });

  it("wakes a down engine's respawn, which would otherwise wait out its backoff on the old trust", async () => {
    reads(status({ state: "down" }), status({ state: "down" }));
    choose("untrusted");
    await vi.waitFor(() => {
      expect(calls).toEqual([
        "read",
        "confirm",
        'patch {"workspace_trust":"untrusted"}',
        "read",
        "restart",
      ]);
    });
  });

  // Each row builds its status inside the test: one built at collection time is older than beforeEach's, so
  // readEngineStatus would keep the newer one and the row would test nothing.
  it.each<[string, () => EngineStatus | null]>([
    ["already restarting", () => status({ ...heldByWork(), state: "restarting" })],
    ["quiet, so the automatic restart has it", () => status({ restart: heldByWork().restart })],
    ["no longer waiting on the trust", () => status({ busy: heldByWork().busy })],
    ["unreadable", () => null],
  ])("restarts nothing when the engine after the write is %s", async (_case, after) => {
    reads(status(), after());
    choose("untrusted");
    await settled();
    expect(calls).toEqual(["read", "confirm", 'patch {"workspace_trust":"untrusted"}', "read"]);
    expect(mockRestart).not.toHaveBeenCalled();
    expect(select().value).toBe("untrusted");
  });

  it("puts the select back and writes nothing on cancel", async () => {
    mockConfirm.mockImplementationOnce(() => Promise.resolve(false));
    choose("untrusted");
    await vi.waitFor(() => {
      expect(select().value).toBe("trusted");
    });
    expect(mockConfirm).toHaveBeenCalledTimes(1);
    expect(mockPatch).not.toHaveBeenCalled();
    expect(mockRestart).not.toHaveBeenCalled();
  });

  it("puts the select back and restarts nothing when the write fails", async () => {
    mockPatch.mockImplementationOnce(() => Promise.resolve({ outcome: "failed" }));
    choose("untrusted");
    await vi.waitFor(() => {
      expect(mockPatch).toHaveBeenCalledTimes(1);
    });
    await vi.waitFor(() => {
      expect(select().value).toBe("trusted");
    });
    expect(mockRestart).not.toHaveBeenCalled();
  });

  it("says the running engine still has the other trust until it restarts", () => {
    shownSettingsSignal.value = settingsPayload({ workspace_trust: "untrusted" });
    expect(applied().classList.contains("hidden")).toBe(false);
    expect(applied().textContent).toBe("Not applied yet: the agent engine is still Trusted.");
    adoptEngineStatus(status({ untrusted: true }));
    expect(applied().classList.contains("hidden")).toBe(true);
    shownSettingsSignal.value = settingsPayload({ workspace_trust: "trusted" });
    expect(applied().textContent).toBe("Not applied yet: the agent engine is still Untrusted.");
  });
});

describe("notAppliedText", () => {
  it("says nothing before the setting is known, with no engine, or when they agree", () => {
    expect(notAppliedText(undefined, status())).toBeNull();
    expect(notAppliedText(undefined, null)).toBeNull();
    expect(notAppliedText("untrusted", status({ unavailable: true }))).toBeNull();
    expect(notAppliedText("trusted", status())).toBeNull();
    expect(notAppliedText("untrusted", status({ untrusted: true }))).toBeNull();
  });

  // A status read still in flight, or one that failed, says nothing about the running trust, so the row does not
  // let the stored choice pass for the applied one.
  it("says the running mode is not known while no engine status is read", () => {
    expect(notAppliedText("untrusted", null)).toBe("Running mode not known yet.");
    expect(notAppliedText("trusted", null)).toBe("Running mode not known yet.");
  });
});
