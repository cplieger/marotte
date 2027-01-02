// The organization gateway: its block in Settings > General (state, key, a masked field that PUTs {url, key}) and the
// "Enter gateway key" action on the newest turn the gateway refused for its key, through the real paint.
import { afterEach, describe, it, expect, vi } from "vitest";
import { FRAME_BUDGET_MS } from "./__test-helpers__/frame-budget.js";
import type { GovernanceStatePayload, TurnState } from "./types.js";
import type { Entry, GovernanceGateway } from "./wire/types.gen.js";
import { makeSession } from "./__test-helpers__/model.js";
import type * as Scroll from "./scroll.js";
import type * as ApiClient from "./api-client.js";
import type * as Status from "./status.js";
import type * as SettingsHighlight from "./settings-highlight.js";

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
  document.body.appendChild(d);
}
const section = document.createElement("div");
section.id = "general-governance-section";
section.hidden = true;
document.body.appendChild(section);

vi.mock("./scroll.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Scroll>()),
  ...(await import("./__test-helpers__/scroll-mock.js")).scrollMock,
}));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGet: vi.fn(() => Promise.resolve(null)),
  apiGetTyped: vi.fn(() => Promise.resolve(null)),
}));
vi.mock("./status.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Status>()),
  setSignInMark: vi.fn(),
}));
const { openSetting } = vi.hoisted(() => ({ openSetting: vi.fn() }));
vi.mock("./settings-highlight.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SettingsHighlight>()),
  openSetting,
}));

const { mountChatView, activeTranscriptView } = await import("./messages.js");
const { formatShortDate } = await import("./locale-time.js");
const { initGovernance, GATEWAY_KEY_INPUT_ID } = await import("./governance.js");
const bus = await import("./bus.js");
const { setSessions, setActive, setPainted, bumpMessages } = await import("./store.js");

mountChatView();
initGovernance();

const GATEWAY_URL = "https://gw.example.com/v1";

function govern(gateway: GovernanceGateway | undefined): void {
  bus.dispatch({ type: "governance_state", chat_id: "", payload: stateOf(gateway) });
}

function stateOf(gateway: GovernanceGateway | undefined): GovernanceStatePayload {
  return {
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
    ...(gateway === undefined ? {} : { gateway }),
  };
}

const grace: GovernanceGateway = {
  state: "grace",
  url: GATEWAY_URL,
  enforced_date: "2027-01-15",
  key_stored: false,
};

afterEach(() => {
  vi.unstubAllGlobals();
  openSetting.mockClear();
});

describe("the gateway block", () => {
  it("shows the grace state and PUTs the key for the painted url", async () => {
    const puts: { method: string | undefined; body: unknown }[] = [];
    vi.stubGlobal("fetch", (url: unknown, init?: RequestInit): Promise<Response> => {
      if (url === `${location.origin}/api/governance/gateway-key`) {
        puts.push({ method: init?.method, body: JSON.parse(String(init?.body)) });
        return Promise.resolve(new Response(null, { status: 204 }));
      }
      return Promise.resolve(new Response("", { status: 404 }));
    });
    govern(grace);

    expect(section.hidden).toBe(false);
    expect(section.textContent).toContain("Organization gateway");
    expect(section.textContent).toContain("Grace period, enforced from");
    expect(section.textContent).toContain(GATEWAY_URL);
    expect(section.textContent).toContain("Not stored");
    const input = document.getElementById(GATEWAY_KEY_INPUT_ID) as HTMLInputElement;
    expect(input.type).toBe("password");
    expect(section.textContent).not.toContain("Remove key");

    input.value = "gw-key";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.form?.requestSubmit();
    await vi.waitFor(() => {
      expect(puts).toEqual([{ method: "PUT", body: { url: GATEWAY_URL, key: "gw-key" } }]);
    });
    const { getActionLog } = await import("@cplieger/reactive/actions");
    await vi.waitFor(() => {
      const saves = getActionLog().filter((e) => e.name === "governance.set_gateway_key");
      expect(saves.some((e) => e.status === "success")).toBe(true);
      expect(JSON.stringify(saves)).not.toContain("gw-key");
    });
  });

  it("names who stored the key and offers Remove only during the grace period", () => {
    govern({ ...grace, key_stored: true, key_updated_by: "admin" });
    expect(section.textContent).toContain("Stored by your administrator");
    expect(section.textContent).toContain("Remove key");
    govern({ ...grace, state: "enforced", key_stored: true, key_updated_by: "admin" });
    expect(section.textContent).toContain("Enforced");
    expect(section.textContent).toContain("Stored by your administrator");
    expect(section.textContent).not.toContain("Remove key");
  });

  it("says the gateway rejected the stored key until kiro-cli reports it no longer", () => {
    const key = (): HTMLElement | undefined =>
      [...section.querySelectorAll("dd")].find((d) => d.textContent.includes("Stored by"));
    const stored = { ...grace, state: "enforced", key_stored: true };
    govern({ ...stored, key_rejected: true });
    expect(key()?.textContent).toBe("Rejected by the gateway, replace it. Stored by you");
    expect(key()?.className).toBe("governance-off");
    govern(stored);
    expect(key()?.textContent).toBe("Stored by you");
    expect(key()?.className).toBe("governance-on");
  });

  it("says a key change no engine was running to take reached nothing", async () => {
    const sentence = "The agent engine is not running. Try again once it is back.";
    vi.stubGlobal("fetch", (url: unknown): Promise<Response> =>
      Promise.resolve(
        url === `${location.origin}/api/governance/gateway-key`
          ? new Response(JSON.stringify({ error: sentence, code: "engine_down" }), { status: 503 })
          : new Response("", { status: 404 }),
      ),
    );
    govern({ ...grace, key_stored: true });
    const error = (): string | null | undefined =>
      document.getElementById("governance-gateway-error")?.textContent;
    const input = document.getElementById(GATEWAY_KEY_INPUT_ID) as HTMLInputElement;
    input.value = "gw-key";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.form?.requestSubmit();
    await vi.waitFor(() => {
      expect(error()).toBe(sentence);
    });
    govern({ ...grace, key_stored: true, key_updated_by: "user" });
    expect(error()).toBe("");
    [...section.querySelectorAll("button")].find((b) => b.textContent === "Remove key")?.click();
    await vi.waitFor(() => {
      expect(error()).toBe(sentence);
    });
  });

  it("is absent with no gateway in force", () => {
    govern(undefined);
    expect(document.getElementById(GATEWAY_KEY_INPUT_ID)).toBeNull();
  });
});

function governUnknown(): void {
  const payload: GovernanceStatePayload = {
    known: false,
    features: {
      mcp_enabled: false,
      web_tools_enabled: false,
      usage_analytics: false,
      content_collection: false,
      prompt_logging: false,
      code_reference_tracker: false,
      autonomous_agents: false,
    },
  };
  bus.dispatch({ type: "governance_state", chat_id: "", payload });
}

const shownBanners = (): HTMLElement[] => [
  ...document.querySelectorAll<HTMLElement>("#banner-stack > .banner"),
];

describe("the gateway banners", () => {
  it("re-read the state on a reconcile, so a device that missed the key's save drops a stale banner", async () => {
    govern({ ...grace, state: "enforced" });
    expect(shownBanners()).toHaveLength(1);
    const { apiGetTyped } = await import("./api-client.js");
    vi.mocked(apiGetTyped).mockResolvedValueOnce(
      stateOf({ ...grace, state: "enforced", key_stored: true }),
    );
    bus.emitBus(bus.BUS_RECONCILE, { cause: "test", signal: new AbortController().signal });
    await vi.waitFor(() => {
      expect(shownBanners()).toEqual([]);
    });
  });

  it("raises a standing error while enforced with no key, cleared once a key is stored", () => {
    govern(undefined);
    govern({ ...grace, state: "enforced" });
    const [banner, ...rest] = shownBanners();
    expect(rest).toEqual([]);
    expect(banner?.classList.contains("banner-error")).toBe(true);
    expect(banner?.querySelector(".banner-msg")?.textContent).toBe(
      "Your organization sends AI requests through its gateway and no gateway key is stored, so chats and workflows fail. Enter the key in Settings.",
    );
    expect(banner?.querySelector(".banner-dismiss")).toBeNull();
    banner?.querySelector<HTMLButtonElement>(".banner-link")?.click();
    expect(openSetting).toHaveBeenCalledWith("general", GATEWAY_KEY_INPUT_ID);

    govern({ ...grace, state: "enforced", key_stored: true });
    expect(shownBanners()).toEqual([]);
  });

  it("warns during the grace period with the date, and shows again when the date moves", () => {
    govern(undefined);
    govern(grace);
    const [banner] = shownBanners();
    expect(banner?.classList.contains("banner-warning")).toBe(true);
    const text = banner?.querySelector(".banner-msg")?.textContent ?? "";
    const day = new Date(2027, 0, 15);
    expect(text).toBe(
      `Your organization requires a gateway key from ${formatShortDate(day.getTime(), { year: true })}. Until then Kiro connects directly; enter the key in Settings before that date.`,
    );
    banner?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();
    expect(shownBanners()).toEqual([]);
    govern(grace);
    expect(shownBanners()).toEqual([]);

    govern({ ...grace, enforced_date: "2027-03-01" });
    const moved = shownBanners()[0]?.querySelector(".banner-msg")?.textContent;
    expect(moved).toMatch(/^Your organization requires a gateway key from /u);
    expect(moved).not.toBe(text);
  });

  it("words a grace period with no date, and clears with no gateway", () => {
    govern(undefined);
    const { enforced_date: _, ...undated } = grace;
    govern(undated);
    expect(shownBanners()[0]?.querySelector(".banner-msg")?.textContent).toBe(
      "Your organization is moving AI requests to its gateway. Enter its key in Settings.",
    );
    govern(undefined);
    expect(shownBanners()).toEqual([]);
  });

  it("keeps a grace dismissal through a snapshot that does not know the policy", () => {
    govern(undefined);
    govern(grace);
    shownBanners()[0]?.querySelector<HTMLButtonElement>(".banner-dismiss")?.click();
    governUnknown();
    govern(grace);
    expect(shownBanners()).toEqual([]);
  });
});

function sealed(turnID: string, seq: number, kind: Entry["kind"], payload: unknown): Entry {
  return {
    id: `${turnID}-e${String(seq)}`,
    turn: turnID,
    lane: "",
    kind,
    seq,
    ts: seq + 1,
    payload,
  } as Entry;
}

const KEY_SENTENCE = "Enter your gateway key to continue.";

function failedTurn(id: string, n: number, close: Record<string, unknown>): Entry[] {
  return [
    sealed(id, 0, "turn_open", { prompt: { id: `${id}-p`, text: "go" }, source: "prompt", n }),
    sealed(id, 1, "turn_close", close),
  ];
}

const keyFailure = { outcome: "failed", failure_reason: KEY_SENTENCE, failure_kind: "gateway_key" };

function cards(): HTMLElement[] {
  const root = activeTranscriptView();
  return root === null ? [] : [...root.querySelectorAll<HTMLElement>(":scope > .turn")];
}

async function mount(chatID: string, turnRows: Entry[][]): Promise<HTMLElement[]> {
  const turns = new Map<string, TurnState>();
  const order: string[] = [];
  for (const entries of turnRows) {
    const first = entries[0];
    if (first !== undefined) {
      turns.set(first.turn, { entries: [...entries], openEntries: new Map() });
      order.push(first.turn);
    }
  }
  setSessions([
    {
      ...makeSession({ id: chatID, name: chatID }),
      turns,
      turn_order: order,
      turn_count: order.length,
    },
  ]);
  setActive(chatID);
  setPainted(chatID);
  bumpMessages(chatID, "load");
  const deadline = Date.now() + FRAME_BUDGET_MS;
  while (cards().length !== order.length) {
    if (Date.now() > deadline) {
      throw new Error("timed out waiting for cards");
    }
    await new Promise((r) => setTimeout(r, 8));
  }
  return cards();
}

const button = (card: HTMLElement | undefined): HTMLButtonElement | null =>
  card?.querySelector<HTMLButtonElement>(":scope > .turn-notice-actions > button") ?? null;

describe("the gateway key failure row", () => {
  it("offers Enter gateway key on the newest turn, opening Settings at the key field", async () => {
    govern(grace);
    const [card] = await mount("c-gw", [failedTurn("t1", 1, keyFailure)]);
    expect(card?.querySelector(":scope > .turn-notice")?.textContent).toBe(KEY_SENTENCE);
    const btn = button(card);
    expect(btn?.textContent).toBe("Enter gateway key");
    btn?.click();
    expect(openSetting).toHaveBeenCalledWith("general", GATEWAY_KEY_INPUT_ID);
  });

  it("is not offered on an older turn", async () => {
    govern(grace);
    const [older] = await mount("c-gw-older", [
      failedTurn("t1", 1, keyFailure),
      failedTurn("t2", 2, { outcome: "completed" }),
    ]);
    expect(button(older)).toBeNull();
  });

  it("is not offered once the organization names no gateway", async () => {
    govern(undefined);
    const [card] = await mount("c-gw-gone", [failedTurn("t1", 1, keyFailure)]);
    expect(button(card)).toBeNull();
  });
});
