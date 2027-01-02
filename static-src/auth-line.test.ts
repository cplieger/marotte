// The card's auth row and its separator are ONE fact, and a refused logout restores the
// VERDICT. The row is an ERROR row: `signed_in` renders empty and hides, and the two
// remaining arms explain the blank address. `setAuthLine` writes row and separator
// together. `signed_out` and `unavailable` both blank the address, so only the whole
// verdict is restorable. `settings.ts` is real here; its heavy graph is mocked.
import { vi, describe, it, expect, beforeEach } from "vitest";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { signedIn } from "./__test-helpers__/identity.js";
import type * as BannerStack from "./banner-stack.js";

/** What GET /api/whoami answers; null is no answer. */
const mockGetTyped = vi.hoisted(() => vi.fn(async (): Promise<unknown> => null));

// Everything `settings.ts` reaches that touches network, shell, file browser or chat view.
vi.mock("./modals.js", () => ({ initAllModals: vi.fn(), showLoginModal: vi.fn() }));
// The COMPLETE tabs mock: Browser Mode links ESM for real, so a partial factory fails once
// the graph widens (see __test-helpers__/tabs-mock.ts).
vi.mock("./tabs.js", async () => ({
  ...(await import("./__test-helpers__/tabs-mock.js")).tabsMock(),
}));
vi.mock("./git-badge.js", () => ({ initGitBadge: vi.fn() }));
vi.mock("./shell.js", () => ({ restoreShell: vi.fn() }));
vi.mock("./tools.js", () => ({ initTools: vi.fn(), loadToolsList: vi.fn() }));
// The real opener links the editor graph, past this file's mocks.
vi.mock("./editor-openers.js", () => ({ openFile: vi.fn(), openConfigFile: vi.fn() }));
vi.mock("./notify.js", () => ({ restoreNotifications: vi.fn() }));
vi.mock("./permissions-ui.js", () => ({
  initPermissionsUI: vi.fn(),
  initNativePolicyUI: vi.fn(),
  loadNativePolicy: vi.fn(),
}));
vi.mock("./mcp-ui.js", () => ({ initMCP: vi.fn() }));
vi.mock("./knowledge.js", () => ({ initKnowledge: vi.fn(), loadKnowledge: vi.fn() }));
vi.mock("./settings-steering.js", () => ({
  initSteeringEditor: vi.fn(),
  loadSteeringDoc: vi.fn(),
}));
vi.mock("./settings-notifications.js", () => ({ initNotificationToggles: vi.fn() }));
vi.mock("./settings-integrations.js", () => ({
  initIntegrationsPanel: vi.fn(),
  loadIntegrationsPanel: vi.fn(),
}));
vi.mock("./api-client.js", () => ({
  apiGet: vi.fn(async () => null),
  apiPost: vi.fn(),
  apiGetTyped: mockGetTyped,
}));
vi.mock("./governance.js", () => ({
  onGovernanceChange: vi.fn(),
  paintSettingLocks: vi.fn(),
  writeSwitch: (input: HTMLInputElement, value: boolean) => {
    input.checked = value;
  },
}));
vi.mock("./actions/tools.js", () => ({ runDiagnostics: vi.fn() }));

const mockResetAccountUsage = vi.fn();
vi.mock("./account-usage.js", () => ({
  resetAccountUsage: () => mockResetAccountUsage(),
  loadAccountUsage: vi.fn(),
}));

vi.mock("./toast.js", () => import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock()));

// The sign-in banner is signin-health.ts's; this file reads only the auth row it words.
vi.mock("./banner-stack.js", async (importOriginal) => ({
  ...(await importOriginal<typeof BannerStack>()),
  showBanner: vi.fn(),
  clearBannerCodes: vi.fn(),
}));

const mockFetch = vi.fn();

const { renderIdentity, currentIdentity } = await import("./settings.js");
const { logout } = await import("./actions/settings.js");
const { adoptSignInHealth, apiKeySignsIn } = await import("./signin-health.js");

/**
 * The card's three rows as `static/index.html` authors them, including `#st-auth-sep`,
 * which only `setAuthLine` in `settings.ts` reaches.
 */
function seedCard(): { row: HTMLElement; sep: HTMLElement; addr: HTMLElement } {
  document.body.innerHTML = `
    <button type="button" id="account-btn">
      <span id="status-dot"></span><span id="user-email"></span>
    </button>
    <span id="status-card">
      <span class="pill-detail" id="st-ws">-</span>
      <span class="pill-sep"></span>
      <span class="pill-detail" id="st-kiro">-</span>
      <span class="pill-sep" id="st-auth-sep" hidden></span>
      <span class="pill-detail" id="st-auth" hidden></span>
      <span class="pill-sep" id="st-signin-sep" hidden></span>
      <span class="pill-detail" id="st-signin-method" hidden></span>
      <span class="pill-detail" id="st-signin-url" hidden></span>
      <span class="pill-detail" id="st-signin-region" hidden></span>
      <span class="pill-detail" id="st-signin-profile" hidden></span>
    </span>
    <button type="button" id="logout-btn" data-tooltip="Log out" aria-label="Log out"></button>`;
  return {
    row: document.getElementById("st-auth") as HTMLElement,
    sep: document.getElementById("st-auth-sep") as HTMLElement,
    addr: document.getElementById("user-email") as HTMLElement,
  };
}

beforeEach(() => {
  // The action framework holds module state, so it is reset per case.
  resetActionFramework();
  mockFetch.mockReset();
  vi.stubGlobal("fetch", mockFetch);
  seedCard();
});

describe("the row and its separator are one fact", () => {
  it("hides BOTH for signed_in, because the address already says it", () => {
    const { row, sep, addr } = seedCard();
    renderIdentity(signedIn("someone@example.invalid"));
    expect(addr.textContent, "the address carries the statement").toBe("someone@example.invalid");
    expect(row.textContent, "the row says nothing").toBe("");
    expect(row.hidden, "so the row hides").toBe(true);
    expect(sep.hidden, "and its separator hides with it").toBe(true);
  });

  it.each([
    ["signed_out", { state: "signed_out" } as const, "not signed in"],
    ["unavailable", { state: "unavailable", reason: "whoami unreachable" } as const, "unknown"],
  ])("shows BOTH for %s, which is what explains the blank address", (_name, verdict, wording) => {
    const { row, sep, addr } = seedCard();
    renderIdentity(verdict);
    expect(addr.textContent, "these are exactly the arms that name nobody").toBe("");
    expect(row.textContent).toBe(wording);
    expect(row.hidden).toBe(false);
    expect(sep.hidden, "the separator appears with the row").toBe(false);
  });

  it("never leaves one visible without the other, across every transition", () => {
    // Every ordered pair of arms: a second writer would forget one element on ONE path.
    const { row, sep } = seedCard();
    const arms = [
      signedIn("a@b.invalid"),
      { state: "signed_out" },
      { state: "unavailable", reason: "x" },
    ] as const;
    for (const from of arms) {
      for (const to of arms) {
        renderIdentity(from);
        renderIdentity(to);
        expect(
          sep.hidden,
          `${from.state} -> ${to.state}: the separator disagreed with the row`,
        ).toBe(row.hidden);
      }
    }
  });
});

describe("the sign-in rows and Sign out", () => {
  function shown(id: string): string | null {
    const row = document.getElementById(id) as HTMLElement;
    return row.hidden ? null : row.textContent;
  }

  function logoutBtn(): HTMLButtonElement {
    return document.getElementById("logout-btn") as HTMLButtonElement;
  }

  it("shows the method, start URL, region and profile of a vault sign-in, and offers Sign out", () => {
    renderIdentity(signedIn(""));
    expect(shown("st-signin-method")).toBe("Logged in with IAM Identity Center");
    expect(shown("st-signin-url")).toBe("https://example.awsapps.com/start");
    expect(shown("st-signin-region")).toBe("us-east-1");
    expect(shown("st-signin-profile")).toBe("Team one");
    expect(shown("st-signin-sep"), "the separator shows with the rows").toBe("");
    expect(logoutBtn().disabled).toBe(false);
    expect(logoutBtn().getAttribute("data-tooltip")).toBe("Log out");
  });

  it("names the API key, which Log out then removes", () => {
    renderIdentity(
      signedIn("", {
        method: "API key",
        startUrl: "",
        region: "",
        profile: "",
        apiKey: true,
      }),
    );
    expect(shown("st-signin-method")).toBe("API key");
    expect(shown("st-signin-url"), "an unreported label hides").toBeNull();
    expect(shown("st-signin-region")).toBeNull();
    expect(shown("st-signin-profile")).toBeNull();
    expect(logoutBtn().disabled).toBe(false);
    expect(logoutBtn().getAttribute("data-tooltip")).toBe("Log out: remove the API key");
    expect(apiKeySignsIn().peek(), "the server refuses a sign-in here too").toBe(true);
  });

  it("lets an API key that cannot be read be removed", () => {
    renderIdentity({ state: "unavailable", reason: "It waits.", apiKey: true });
    expect(shown("st-auth"), "why it does not sign in").toBe("It waits.");
    expect(logoutBtn().getAttribute("data-tooltip")).toBe("Log out: remove the API key");
    expect(apiKeySignsIn().peek()).toBe(true);
  });

  it("asks again who is signed in once the sign-in moves under a key that waited", async () => {
    renderIdentity({ state: "unavailable", reason: "It waits.", apiKey: true });
    mockGetTyped.mockResolvedValueOnce({ state: "signed_in", auth: "API key", apiKey: true });
    adoptSignInHealth({ state: "ok", version: { boot_ms: 0, seq: 1 } });
    await vi.waitFor(() => {
      expect(shown("st-signin-method")).toBe("API key");
    });
    expect(shown("st-auth")).toBeNull();
  });

  it("hides every sign-in row and offers Sign out again for the arms that name nobody", () => {
    renderIdentity(signedIn("", { apiKey: true }));
    renderIdentity({ state: "signed_out" });
    for (const id of [
      "st-signin-sep",
      "st-signin-method",
      "st-signin-url",
      "st-signin-region",
      "st-signin-profile",
    ]) {
      expect(shown(id), id).toBeNull();
    }
    expect(logoutBtn().disabled).toBe(false);
    expect(apiKeySignsIn().peek()).toBe(false);
  });
});

describe("the account usage rows", () => {
  it("are reset only when the rendered account changes", () => {
    renderIdentity(signedIn("a@example.invalid"));
    mockResetAccountUsage.mockClear();

    renderIdentity(signedIn("a@example.invalid"));
    expect(mockResetAccountUsage, "a repeat of the same account").toHaveBeenCalledTimes(0);
    renderIdentity(signedIn("b@example.invalid"));
    expect(mockResetAccountUsage, "another email").toHaveBeenCalledTimes(1);
    renderIdentity(signedIn("b@example.invalid", { startUrl: "https://other.awsapps.com/start" }));
    expect(mockResetAccountUsage, "another start URL").toHaveBeenCalledTimes(2);
    renderIdentity(
      signedIn("b@example.invalid", {
        startUrl: "https://other.awsapps.com/start",
        region: "eu-west-1",
      }),
    );
    expect(mockResetAccountUsage, "another region").toHaveBeenCalledTimes(3);
    renderIdentity(
      signedIn("b@example.invalid", {
        startUrl: "https://other.awsapps.com/start",
        region: "eu-west-1",
        profile: "Team two",
      }),
    );
    expect(mockResetAccountUsage, "another profile").toHaveBeenCalledTimes(4);
    renderIdentity({ state: "signed_out" });
    expect(mockResetAccountUsage, "a sign-out").toHaveBeenCalledTimes(5);
    renderIdentity({ state: "signed_out" });
    expect(mockResetAccountUsage, "a repeat sign-out").toHaveBeenCalledTimes(5);
  });
});

describe("currentIdentity", () => {
  it("answers what renderIdentity last rendered", () => {
    // The export exists for the logout rollback, which receives the VALUE; nothing else
    // retains the verdict.
    seedCard();
    const v = signedIn("someone@example.invalid");
    renderIdentity(v);
    expect(currentIdentity()).toEqual(v);
    const u = { state: "unavailable", reason: "whoami unreachable" } as const;
    renderIdentity(u);
    expect(currentIdentity()).toEqual(u);
  });
});

describe("logout through the REAL action", () => {
  it("leaves the row and its separator visible on success", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    const { row, sep, addr } = seedCard();
    renderIdentity(signedIn("someone@example.invalid"));

    await logout.dispatch({ render: renderIdentity, prev: currentIdentity() });

    expect(addr.textContent, "the address clears").toBe("");
    expect(row.textContent).toBe("not signed in");
    expect(row.hidden, "and the row is what explains the blank").toBe(false);
    expect(sep.hidden).toBe(false);
  });

  it("restores UNKNOWN, not 'not signed in', when a logout from unavailable is refused", async () => {
    // `signed_out` and `unavailable` both render an empty address, so restoring an address
    // could not tell which to restore.
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "nope", code: "sign_out_not_saved" }), { status: 500 }),
    );
    const { row, sep } = seedCard();
    renderIdentity({ state: "unavailable", reason: "whoami unreachable" });
    expect(row.textContent, "the premise: the row reads unknown").toBe("unknown");

    await logout.dispatch({ render: renderIdentity, prev: currentIdentity() });

    expect(row.textContent, "the refusal restores the verdict it replaced").toBe("unknown");
    expect(row.hidden).toBe(false);
    expect(sep.hidden).toBe(false);
    expect(currentIdentity().state).toBe("unavailable");
  });

  it("restores the SIGNED-IN verdict, address and all, on a refusal", async () => {
    // The third arm, so all three are covered and the case above cannot pass by
    // rollback simply doing nothing.
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "nope", code: "sign_out_not_saved" }), { status: 500 }),
    );
    const { row, sep, addr } = seedCard();
    renderIdentity(signedIn("someone@example.invalid"));

    await logout.dispatch({ render: renderIdentity, prev: currentIdentity() });

    expect(addr.textContent).toBe("someone@example.invalid");
    expect(row.hidden, "signed_in hides the row again").toBe(true);
    expect(sep.hidden).toBe(true);
  });
});

describe("the row while the Kiro sign-in is not working", () => {
  let seq = 0;
  function health(state: "ok" | "failing" | "signed_out" | "none"): void {
    seq += 1;
    adoptSignInHealth({ state, version: { boot_ms: 1, seq } });
  }

  it("names a failing or ended sign-in for a signed-in account, and hides again once it works", () => {
    const { row, sep } = seedCard();
    renderIdentity(signedIn("someone@example.invalid"));
    health("failing");
    expect(row.textContent).toBe("Kiro sign-in failing");
    expect(row.hidden).toBe(false);
    expect(sep.hidden).toBe(false);
    health("signed_out");
    expect(row.textContent).toBe("Kiro sign-in ended");
    health("ok");
    expect(row.textContent).toBe("");
    expect(row.hidden).toBe(true);
    expect(sep.hidden).toBe(true);
  });

  it("keeps the verdict's own words for an account that is not signed in", () => {
    const { row } = seedCard();
    health("failing");
    renderIdentity({ state: "signed_out" });
    expect(row.textContent).toBe("not signed in");
    health("ok");
  });
});
