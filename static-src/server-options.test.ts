import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { maybeEl } from "./dom.js";
import type * as Persist from "./persist.js";
import type { EffectiveSettings } from "./persist.js";
import type { EngineStatus } from "./wire/types.gen.js";

const patches: Partial<EffectiveSettings>[] = [];
let answer: EffectiveSettings | null = null;
vi.mock("./persist.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Persist>()),
  patchSettings: (p: Partial<EffectiveSettings>) => {
    patches.push(p);
    return Promise.resolve(null);
  },
  settingsAsShown: () => answer,
}));

const { initServerOptions, paintServerOptions } = await import("./server-options.js");
const { shownEngineStatus } = await import("./engine-status.js");

const ids = ["notify-contact", "browse-roots", "bridge-env", "acp-args", "tool-catalog-url"];
let host: HTMLDivElement;

beforeAll(() => {
  host = document.createElement("div");
  host.innerHTML =
    ids.map((id) => `<input id="${id}">`).join("") +
    '<p id="acp-args-left-out" class="hidden"></p>' +
    '<p id="tool-catalog-url-pending" class="hidden"></p>';
  document.body.append(host);
  initServerOptions();
});
afterAll(() => {
  host.remove();
});
beforeEach(() => {
  patches.length = 0;
  answer = settingsPayload();
  paintServerOptions(answer);
});

function box(id: string): HTMLInputElement {
  return maybeEl(id) as HTMLInputElement;
}

describe("the boxes that were environment variables", () => {
  it.each([
    ["notify-contact", " mailto:me@example.com ", { vapid_subject: "mailto:me@example.com" }],
    ["browse-roots", "/data , /srv/media,", { browse_roots: ["/data", "/srv/media"] }],
    ["bridge-env", "A_TOKEN", { bridge_env: ["A_TOKEN"] }],
    ["acp-args", " -v --future x ", { acp_args: "-v --future x" }],
    ["tool-catalog-url", "", { tool_catalog_url: "" }],
  ] as const)("%s saves what was typed", (id, typed, patch) => {
    box(id).value = typed;
    box(id).dispatchEvent(new Event("change"));
    expect(patches).toEqual([patch]);
  });

  it("shows what is saved, also after a refusal", async () => {
    answer = settingsPayload({ browse_roots: ["/data", "/srv"], acp_args: "-v" });
    paintServerOptions(answer);
    expect(box("browse-roots").value).toBe("/data, /srv");
    expect(box("acp-args").value).toBe("-v");
    box("browse-roots").value = "nowhere";
    box("browse-roots").dispatchEvent(new Event("change"));
    await vi.waitFor(() => {
      expect(box("browse-roots").value).toBe("/data, /srv");
    });
  });

  it("says when marotte runs on another address of the tool catalog than the saved one", () => {
    const line = maybeEl("tool-catalog-url-pending");
    paintServerOptions(settingsPayload({ tool_catalog_url_pending: true }));
    expect(line?.classList.contains("hidden")).toBe(false);
    paintServerOptions(settingsPayload());
    expect(line?.classList.contains("hidden")).toBe(true);
  });

  it("says when the engine runs without the flags", () => {
    const line = maybeEl("acp-args-left-out");
    const engine = shownEngineStatus as unknown as { value: Partial<EngineStatus> | null };
    expect(line?.classList.contains("hidden")).toBe(true);
    engine.value = { state: "ready", flags_left_out: true };
    expect(line?.classList.contains("hidden")).toBe(false);
    engine.value = null;
    expect(line?.classList.contains("hidden")).toBe(true);
  });
});
