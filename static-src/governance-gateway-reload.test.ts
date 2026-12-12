// The grace warning's dismissal across a page load: localStorage keeps it, the governance module starts fresh.
import { describe, it, expect, vi } from "vitest";
import type { GovernanceStatePayload } from "./types.js";
import type { GovernanceGateway } from "./wire/types.gen.js";
import type * as Governance from "./governance.js";

const stack = document.createElement("div");
stack.id = "banner-stack";
document.body.appendChild(stack);

// The newest module's handler only, as after a reload: an earlier instance's listener would otherwise still run.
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

let bootSeq = 0;

/** `vi.resetModules()` does not re-evaluate a module in Browser Mode, so busting the specifier mints a fresh one. */
async function loadPage(): Promise<void> {
  bootSeq++;
  const mod = (await import(
    /* @vite-ignore */ `./governance.ts?boot=${String(bootSeq)}`
  )) as typeof Governance;
  mod.initGovernance();
}

function govern(gateway: GovernanceGateway): void {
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
    gateway,
  };
  handlers.get("governance_state")?.("", payload);
}

const grace: GovernanceGateway = {
  state: "grace",
  url: "https://gw.example.com/v1",
  enforced_date: "2027-01-15",
  key_stored: false,
};

const shownBanners = (): HTMLElement[] => [...stack.querySelectorAll<HTMLElement>(".banner")];

describe("the grace warning after a reload", () => {
  it("stays dismissed for the same date and shows again for a new one", async () => {
    localStorage.clear();
    await loadPage();
    govern(grace);
    shownBanners()[0]?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();
    expect(shownBanners()).toEqual([]);

    await loadPage();
    govern(grace);
    expect(shownBanners()).toEqual([]);

    await loadPage();
    govern({ ...grace, enforced_date: "2027-03-01" });
    expect(shownBanners()).toHaveLength(1);
    expect(shownBanners()[0]?.querySelector(".banner-msg")?.textContent).toMatch(
      /^Your organization requires a gateway key from /u,
    );
  });

  it("forgets a dismissal of a date it moved off, so moving back shows it again", async () => {
    localStorage.clear();
    await loadPage();
    govern(grace);
    shownBanners()[0]?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();

    await loadPage();
    govern({ ...grace, enforced_date: "2027-03-01" });
    shownBanners()[0]?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();

    await loadPage();
    govern(grace);
    expect(shownBanners()).toHaveLength(1);
  });
});
