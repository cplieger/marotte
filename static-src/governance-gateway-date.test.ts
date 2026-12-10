// The grace warning's date west of UTC. Its own file: the zone is set before any date formatter is built, since a
// built formatter keeps the zone it was built in.
import { describe, it, expect, vi, afterAll } from "vitest";
import { cdp } from "vitest/browser";
import type { GovernanceStatePayload } from "./types.js";

const stack = document.createElement("div");
stack.id = "banner-stack";
document.body.appendChild(stack);

const { handlers } = vi.hoisted(() => ({
  handlers: new Map<string, (chatID: string, payload: unknown) => void>(),
}));
vi.mock("./bus.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  BUS_RECONCILE: "transport:reconcile",
  onBus: () => () => undefined,
  onSSE: (type: string, fn: (chatID: string, payload: unknown) => void) => {
    handlers.set(type, fn);
    return () => undefined;
  },
}));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  apiGetTyped: vi.fn(() => Promise.resolve(null)),
}));
vi.mock("./settings-highlight.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  openSetting: vi.fn(),
}));

await cdp().send("Emulation.setTimezoneOverride", { timezoneId: "America/Los_Angeles" });
afterAll(async () => {
  await cdp().send("Emulation.setTimezoneOverride", { timezoneId: "" });
});
const { initGovernance } = await import("./governance.js");
const { formatShortDate } = await import("./locale-time.js");
initGovernance();

describe("the grace warning's date", () => {
  it("is the calendar day kiro-cli names, read as UTC midnight it would be the day before", () => {
    expect(new Date(2027, 0, 15).getTimezoneOffset(), "the zone override applies").toBeGreaterThan(
      0,
    );
    const payload: GovernanceStatePayload = {
      known: true,
      is_enterprise: true,
      features: {
        mcp_enabled: true,
        web_tools_enabled: true,
        usage_analytics: false,
        content_collection: false,
        prompt_logging: false,
        code_reference_tracker: false,
        autonomous_agents: true,
      },
      gateway: {
        state: "grace",
        url: "https://gw.example.com/v1",
        enforced_date: "2027-01-15",
        key_stored: false,
      },
    };
    handlers.get("governance_state")?.("", payload);
    const text = stack.querySelector(".banner-msg")?.textContent ?? "";
    const jan15 = formatShortDate(new Date(2027, 0, 15, 12).getTime(), { year: true });
    expect(text).toContain(`a gateway key from ${jan15}.`);
  });
});
