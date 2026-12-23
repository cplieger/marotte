// A server the agent reports that this page does not configure gets a read-only row with a provenance chip.
import { describe, expect, it, vi, beforeEach } from "vitest";

// The status fetch and the config list are the inputs to the read-only name list. Each read is stamped at the next
// `mcp_status` version, shared with the frames below: the mirror is module state that outlives a case.
const statusResponse = { servers: [] as Record<string, unknown>[] };
let statusVersion = 0;
function nextStatusStamp(): SubjectStamp {
  statusVersion++;
  return { kind: "mcp_status", ref: "", version: String(statusVersion) };
}
const standingResponse = { standing: [] as Record<string, unknown>[], load_errors: {} };
// The real signature, generics included: tsconfig.test.json checks the factory against Partial<typeof module>.
vi.mock(import("./api-client.js"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    apiGetTyped: async <T>(path: string, decode: Decoder<T>): Promise<T | null> =>
      path === "/api/mcp/status"
        ? decode({ ...statusResponse, subject: nextStatusStamp() })
        : path === "/api/config/standing"
          ? decode(standingResponse)
          : null,
  };
});
// vi.hoisted: a vi.mock factory is hoisted above top-level consts.
const { signInDispatch } = vi.hoisted(() => ({
  signInDispatch: vi.fn(() => Promise.resolve(null)),
}));
vi.mock(import("./actions/mcp.js"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    signInServer: { dispatch: signInDispatch } as unknown as typeof actual.signInServer,
  };
});
// Only the two members mcp-ui.ts calls at module scope are replaced.
vi.mock(import("./actions/index.js"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    // registerCleanup returns its unregister function.
    registerCleanup:
      (_fn: () => void): (() => void) =>
      () => {
        /* noop: the singleton cleanup registry is process-wide */
      },
  };
});

import type { Decoder } from "./api-client.js";
import { dispatch } from "./bus.js";
import type { ServerEvent } from "./types.js";
import {
  applyOriginChip,
  carriesLiveReport,
  initMCP,
  mountForeignRow,
  mountRow,
  renderForeignMeta,
} from "./mcp-ui.js";
import {
  discoverySignalFor,
  identityProviderStatus,
  mcpState,
  prewarmSignalFor,
  servers,
  statusSignalFor,
  unconfiguredNames,
} from "./mcp-state.js";
import type { RuntimeStatus, Server } from "./mcp-state.js";
import { configStanding, refreshConfigStanding } from "./config-standing.js";
import type { MCPOrigin, MCPPrewarmState, SubjectStamp } from "./wire/types.gen.js";

function status(over: Partial<RuntimeStatus> = {}): RuntimeStatus {
  return { name: "s", origin: "power", state: "connected", ...over } as RuntimeStatus;
}

function configured(name: string): Server {
  return {
    id: `id-${name}`,
    name,
    transport: "stdio",
    enabled: true,
    created_at: 0,
    updated_at: 0,
  };
}

/** Lets the controller's queueMicrotask and fetch settle. */
async function settle(): Promise<void> {
  await new Promise((r) => setTimeout(r, 0));
  await new Promise((r) => setTimeout(r, 0));
}

describe("applyOriginChip", () => {
  it("stays hidden for the user's own server", () => {
    const chip = document.createElement("span");
    applyOriginChip(chip, { origin: "user" });
    expect(chip.hidden).toBe(true);
    expect(chip.textContent).toBe("");
  });

  it("names the Power a server came from", () => {
    const chip = document.createElement("span");
    applyOriginChip(chip, { origin: "power" });
    expect(chip.hidden).toBe(false);
    expect(chip.textContent).toContain("Power");
    // The row has no edit or remove control, so the tooltip says what the reader can do.
    expect(chip.dataset["tooltip"]).toContain("cannot edit or remove");
  });

  it("says an unattributable server is not managed here", () => {
    const chip = document.createElement("span");
    applyOriginChip(chip, { origin: "unknown" });
    expect(chip.hidden).toBe(false);
    expect(chip.textContent).toContain("not managed here");
  });

  it("names the Power by its name when the wire carries one", () => {
    const chip = document.createElement("span");
    applyOriginChip(chip, { origin: "power", originPower: "aws-infra" });
    expect(chip.textContent).toBe("from the aws-infra Power");
  });

  it("points a workspace server at the file that defines it", () => {
    const chip = document.createElement("span");
    applyOriginChip(chip, { origin: "workspace", originRoot: "/workspace/app" });
    expect(chip.hidden).toBe(false);
    expect(chip.textContent).toBe("from the workspace config");
    expect(chip.dataset["tooltip"]).toContain("/workspace/app/.kiro/settings/mcp.json");
  });

  it("says a bundled server ships with Kiro", () => {
    const chip = document.createElement("span");
    applyOriginChip(chip, { origin: "bundled" });
    expect(chip.hidden).toBe(false);
    expect(chip.textContent).toBe("bundled with Kiro");
  });

  it("clears a stale chip when the origin becomes user", () => {
    const chip = document.createElement("span");
    applyOriginChip(chip, { origin: "power" });
    applyOriginChip(chip, { origin: "user" });
    expect(chip.hidden).toBe(true);
    expect(chip.textContent).toBe("");
    expect(chip.hasAttribute("data-tooltip")).toBe(false);
  });
});

describe("carriesLiveReport", () => {
  it("puts marotte's own live report on marotte's row", () => {
    for (const state of ["connected", "needs_auth", "failed"] as const) {
      expect(carriesLiveReport(status({ origin: "user", state }), true)).toBe(true);
    }
  });

  it("keeps another config's server off marotte's row", () => {
    // That server has its own read-only row; Reconnect there acts on it.
    for (const origin of ["workspace", "power", "bundled", "unknown"] as const) {
      expect(carriesLiveReport(status({ origin, state: "connected" }), true)).toBe(false);
    }
  });

  it("puts any origin's live report on a read-only row", () => {
    for (const origin of ["workspace", "power", "bundled", "unknown"] as const) {
      expect(carriesLiveReport(status({ origin, state: "connected" }), false)).toBe(true);
    }
  });

  it("is not a live report when nothing is running", () => {
    for (const state of ["idle", "disabled"] as const) {
      expect(carriesLiveReport(status({ origin: "user", state }), true)).toBe(false);
      expect(carriesLiveReport(status({ origin: "workspace", state }), false)).toBe(false);
    }
  });
});

function action(row: HTMLElement, verb: string): HTMLButtonElement | null {
  for (const b of row.querySelectorAll<HTMLButtonElement>(".mcp-row-actions button")) {
    if ((b.getAttribute("aria-label") ?? "").startsWith(`${verb} `)) {
      return b;
    }
  }
  return null;
}

function shown(b: HTMLButtonElement | null): boolean {
  return b !== null && !b.hidden;
}

describe("a server marotte owns", () => {
  beforeEach(async () => {
    servers.clear();
    statusResponse.servers = [];
    await mcpState.refetchStatus();
  });

  async function report(...entries: Record<string, unknown>[]): Promise<void> {
    const kept: unknown[] = [];
    statusResponse.servers = entries;
    kept.push(mcpState.refetchStatus());
    await settle();
    await Promise.all(kept);
  }

  it("is editable while idle, with nothing to reconnect", async () => {
    const s = configured("idle-one");
    servers.setAll([s]);
    await report();

    const row = mountRow(s, s.id);
    expect(shown(action(row, "Edit"))).toBe(true);
    expect(shown(action(row, "Remove"))).toBe(true);
    expect(shown(action(row, "Reconnect"))).toBe(false);
  });

  it("is editable while disabled", async () => {
    const s = { ...configured("off-one"), enabled: false };
    servers.setAll([s]);
    await report({ name: "off-one", state: "disabled", origin: "user" });

    const row = mountRow(s, s.id);
    expect(shown(action(row, "Edit"))).toBe(true);
    expect(shown(action(row, "Remove"))).toBe(true);
    expect(row.querySelector(".mcp-row-meta-text")?.textContent).toBe("Disabled");
  });

  it("is editable while running, and carries the running server's status", async () => {
    const s = configured("live-one");
    servers.setAll([s]);
    await report({ name: "live-one", state: "connected", origin: "user" });

    const row = mountRow(s, s.id);
    expect(shown(action(row, "Edit"))).toBe(true);
    expect(shown(action(row, "Remove"))).toBe(true);
    expect(shown(action(row, "Reconnect"))).toBe(true);
    expect(row.querySelector(".mcp-dot")?.classList.contains("connected")).toBe(true);
  });

  it("stays editable when a workspace server shadows it, which gets its own row", async () => {
    const s = configured("mine");
    servers.setAll([s]);
    await report({
      name: "mine",
      state: "connected",
      origin: "workspace",
      origin_root: "/workspace/app",
      shadows: true,
    });

    const own = mountRow(s, s.id);
    expect(shown(action(own, "Edit"))).toBe(true);
    expect(shown(action(own, "Remove"))).toBe(true);
    // Reconnect acts on the running server, which is not this definition.
    expect(shown(action(own, "Reconnect"))).toBe(false);
    expect(own.querySelector(".mcp-row-meta-text")?.textContent).toContain("Not in use");

    expect(unconfiguredNames.value).toEqual(["mine"]);
    const theirs = mountForeignRow("mine");
    expect(shown(action(theirs, "Reconnect"))).toBe(true);
    expect(action(theirs, "Edit")).toBeNull();
    expect(action(theirs, "Remove")).toBeNull();
  });
});

describe("a server marotte does not own", () => {
  beforeEach(async () => {
    servers.clear();
    statusResponse.servers = [];
    await mcpState.refetchStatus();
  });

  it("is a read-only row: no edit, no delete, no toggle", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    // A `user` stamp on a name marotte does not hold arrives as `unknown`, as a spoofed stamp would.
    statusResponse.servers = [{ name: "theirs", state: "connected", origin: "unknown" }];
    kept.push(mcpState.refetchStatus());
    await settle();

    expect(unconfiguredNames.value).toEqual(["theirs"]);
    const row = mountForeignRow("theirs");
    expect(action(row, "Edit")).toBeNull();
    expect(action(row, "Remove")).toBeNull();
    expect(row.querySelector("input[type=checkbox]")).toBeNull();
    expect(shown(action(row, "Reconnect"))).toBe(true);
    await Promise.all(kept);
  });

  it("offers no Reconnect once the agent stops running it", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [{ name: "theirs", state: "disabled", origin: "power" }];
    kept.push(mcpState.refetchStatus());
    await settle();

    expect(shown(action(mountForeignRow("theirs"), "Reconnect"))).toBe(false);
    await Promise.all(kept);
  });
});

describe("sign-in follows the live report onto either row", () => {
  beforeEach(async () => {
    servers.clear();
    statusResponse.servers = [];
    await mcpState.refetchStatus();
  });

  const signIn = (row: HTMLElement) => ({
    button: row.querySelector<HTMLButtonElement>(".mcp-sign-in-btn"),
    pill: row.querySelector<HTMLElement>(".mcp-oauth-pill"),
    hint: row.querySelector(".mcp-sign-in-hint"),
    relay: row.querySelector("details"),
  });

  it("puts a shadowing server's sign-in on its own row, not marotte's", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const s = configured("mine");
    servers.setAll([s]);
    statusResponse.servers = [
      {
        name: "mine",
        state: "signing_in",
        origin: "workspace",
        origin_root: "/workspace/app",
        shadows: true,
        oauth_url: "https://auth.example.com/authorize",
      },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();

    const own = signIn(mountRow(s, s.id));
    expect(own.pill).toBeNull();
    expect(own.relay).toBeNull();

    const theirs = signIn(mountForeignRow("mine"));
    expect(theirs.pill?.getAttribute("href")).toBe("https://auth.example.com/authorize");
    expect(theirs.relay).not.toBeNull();
    await Promise.all(kept);
  });

  it("offers Sign in on an unowned server waiting for it, then its consent page, and drops the relay once spent", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [{ name: "theirs", state: "needs_auth", origin: "power" }];
    kept.push(mcpState.refetchStatus());
    await settle();

    const row = mountForeignRow("theirs");
    expect(signIn(row).button?.textContent).toBe("Sign in");
    // No consent page a passive status names can complete, so a waiting row shows no link and no paste box.
    expect(signIn(row).pill).toBeNull();
    expect(signIn(row).relay).toBeNull();

    statusResponse.servers = [
      {
        name: "theirs",
        state: "signing_in",
        origin: "power",
        oauth_url: "https://auth.example.com/authorize",
      },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();
    expect(signIn(row).button).toBeNull();
    expect(signIn(row).pill?.textContent).toBe("Open sign-in page");
    expect(signIn(row).pill?.getAttribute("href")).toBe("https://auth.example.com/authorize");
    expect(signIn(row).hint?.textContent).toContain("60 seconds");
    expect(signIn(row).relay).not.toBeNull();

    statusResponse.servers = [
      {
        name: "theirs",
        state: "signing_in",
        origin: "power",
        oauth_url: "https://auth.example.com/authorize",
        relayed: true,
      },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();
    expect(signIn(row).pill).not.toBeNull();
    expect(signIn(row).relay).toBeNull();

    statusResponse.servers = [{ name: "theirs", state: "connected", origin: "power" }];
    kept.push(mcpState.refetchStatus());
    await settle();
    expect(signIn(row).pill).toBeNull();
    expect(signIn(row).hint).toBeNull();
    expect(signIn(row).button).toBeNull();
    await Promise.all(kept);
  });

  it.each([
    "https://auth.example.com@evil.example/authorize",
    "https://auth.exam\tple.com/authorize",
    "\\\\evil.example/authorize",
  ])("links no consent page the link gate refuses: %j", async (oauthURL) => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [
      { name: "theirs", state: "signing_in", origin: "power", oauth_url: oauthURL },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();

    const pill = signIn(mountForeignRow("theirs")).pill;
    expect(pill?.textContent).toBe("Invalid OAuth URL");
    expect(pill?.tagName).toBe("SPAN");
    expect(pill?.hasAttribute("href")).toBe(false);
    await Promise.all(kept);
  });

  it("keeps Sign in on a row whose last sign-in kiro-cli refused, and says why", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [
      { name: "theirs", state: "needs_auth", origin: "power", error: "listener busy" },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();

    expect(statusSignalFor("theirs").value).toMatchObject({
      state: "needs_auth",
      error: "listener busy",
    });
    const row = mountForeignRow("theirs");
    expect(signIn(row).button).not.toBeNull();
    expect(row.textContent).toContain("listener busy");
    await Promise.all(kept);
  });

  it("offers Sign in on marotte's own row waiting for it", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const s = configured("mine");
    servers.setAll([s]);
    statusResponse.servers = [{ name: "mine", state: "needs_auth", origin: "user" }];
    kept.push(mcpState.refetchStatus());
    await settle();

    const own = signIn(mountRow(s, s.id));
    expect(own.button).not.toBeNull();
    expect(own.pill).toBeNull();

    signInDispatch.mockClear();
    own.button?.click();
    expect(signInDispatch).toHaveBeenCalledTimes(1);
    expect(signInDispatch.mock.calls[0]).toEqual([{ server: "mine" }]);
    await Promise.all(kept);
  });
});

describe("the sign-in frames", () => {
  it("a consent page moves the row to signing in with its URL, and a new wait drops it", () => {
    const section = document.createElement("div");
    section.id = "mcp-section";
    const modal = document.createElement("div");
    modal.id = "mcp-modal";
    document.body.replaceChildren(section, modal);
    initMCP();

    dispatch({
      type: "mcp_status",
      payload: {
        server: "frames",
        status: {
          name: "frames",
          state: "signing_in",
          origin: "user",
          oauth_url: "https://auth.example.com/authorize?state=s",
        },
      },
      subject: nextStatusStamp(),
    } as ServerEvent);
    expect(statusSignalFor("frames").value).toMatchObject({
      state: "signing_in",
      oauth_url: "https://auth.example.com/authorize?state=s",
      relayed: false,
    });

    dispatch({
      type: "mcp_status",
      payload: {
        server: "frames",
        status: { name: "frames", state: "needs_auth", origin: "user" },
      },
      subject: nextStatusStamp(),
    } as ServerEvent);
    expect(statusSignalFor("frames").value).toEqual({
      name: "frames",
      origin: "user",
      state: "needs_auth",
    });

    dispatch({
      type: "mcp_status",
      payload: {
        server: "frames",
        status: { name: "frames", state: "needs_auth", origin: "user", error: "listener busy" },
      },
      subject: nextStatusStamp(),
    } as ServerEvent);
    expect(statusSignalFor("frames").value).toEqual({
      name: "frames",
      origin: "user",
      state: "needs_auth",
      error: "listener busy",
    });
    expect(document.body.textContent).toContain('Signing in to "frames" failed: listener busy');
  });

  it("an organization sign-in frame reaches the organization status", () => {
    const section = document.createElement("div");
    section.id = "mcp-section";
    const modal = document.createElement("div");
    modal.id = "mcp-modal";
    document.body.replaceChildren(section, modal);
    initMCP();

    dispatch({
      type: "mcp_identity_provider",
      payload: { known: true, status: { state: "signed-in", account: "ana@acme.example" } },
      subject: { kind: "mcp_identity_provider", ref: "", version: "1" },
    } as ServerEvent);

    expect(identityProviderStatus.value?.status?.account).toBe("ana@acme.example");
  });
});

describe("renderForeignMeta", () => {
  // "disabled" (the agent is not using it) must not read like "idle" (no chat is running).
  const cases: { state: RuntimeStatus["state"]; want: string }[] = [
    { state: "connected", want: "available to the agent" },
    { state: "needs_auth", want: "Waiting for sign-in" },
    { state: "signing_in", want: "Signing in" },
    { state: "disabled", want: "not using it" },
    { state: "idle", want: "Not connected" },
  ];
  for (const { state, want } of cases) {
    it(`${state} reads as "${want}"`, () => {
      expect(renderForeignMeta(status({ state } as Partial<RuntimeStatus>))).toContain(want);
    });
  }

  it("says why kiro-cli refused the last sign-in", () => {
    const text = renderForeignMeta(status({ state: "needs_auth", error: "listener busy" }));
    expect(text).toContain("Sign-in failed");
    expect(text).toContain("listener busy");
  });

  it("surfaces the failure reason", () => {
    expect(renderForeignMeta(status({ state: "failed", error: "spawn ENOENT" }))).toContain(
      "spawn ENOENT",
    );
  });
});

describe("unconfiguredNames after a status fetch", () => {
  beforeEach(async () => {
    servers.clear();
    statusResponse.servers = [];
    await mcpState.refetchStatus();
  });

  it("lists a server the config list does not hold, and only that one", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    servers.setAll([configured("mine")]);
    statusResponse.servers = [
      { name: "mine", state: "connected", origin: "user" },
      { name: "from-a-power", state: "connected", origin: "power" },
      { name: "mystery", state: "disabled", origin: "unknown" },
    ];

    kept.push(mcpState.refetchStatus());
    await settle();

    // Sorted, so the assertion is on content.
    expect(unconfiguredNames.value).toEqual(["from-a-power", "mystery"]);
    await Promise.all(kept);
  });

  it("does not double-render a server that IS configured, whatever the origin says", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    // The two fetches are independent, so status can name a configured server; no second row for it.
    servers.setAll([configured("mine")]);
    statusResponse.servers = [{ name: "mine", state: "connected", origin: "power" }];

    kept.push(mcpState.refetchStatus());
    await settle();

    expect(unconfiguredNames.value).toEqual([]);
    await Promise.all(kept);
  });

  it("gives a workspace server its own row when it shadows a configured name", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    // The configured row says "Not in use"; the running workspace server needs its own row.
    servers.setAll([configured("mine")]);
    statusResponse.servers = [
      { name: "mine", state: "connected", origin: "workspace", shadows: true },
    ];

    kept.push(mcpState.refetchStatus());
    await settle();

    expect(unconfiguredNames.value).toEqual(["mine"]);
    await Promise.all(kept);
  });

  it("a config read that lands after the status updates the foreign list", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    // The two reads are independent, so the status can land first, while the config still holds the name.
    servers.setAll([configured("Z")]);
    statusResponse.servers = [{ name: "Z", state: "connected", origin: "power" }];
    kept.push(mcpState.refetchStatus());
    await settle();
    expect(unconfiguredNames.value).toEqual([]);

    servers.setAll([]);

    expect(unconfiguredNames.value).toEqual(["Z"]);
    await Promise.all(kept);
  });

  it("empties the list once the foreign server stops being reported", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [{ name: "gone-later", state: "connected", origin: "power" }];
    kept.push(mcpState.refetchStatus());
    await settle();
    expect(unconfiguredNames.value).toEqual(["gone-later"]);

    statusResponse.servers = [];
    kept.push(mcpState.refetchStatus());
    await settle();
    expect(unconfiguredNames.value).toEqual([]);
    await Promise.all(kept);
  });
});

describe("an mcp_status row's provenance", () => {
  it("keeps a foreign server's origin through a failure", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [{ name: "from-a-power", state: "connected", origin: "power" }];
    kept.push(mcpState.refetchStatus());
    await settle();

    // Falling back to "user" would present another config's server as the user's own.
    mcpState.applyStatusFrame(
      "from-a-power",
      {
        name: "from-a-power",
        state: "failed",
        origin: "power",
        error: "boom",
      },
      nextStatusStamp(),
    );

    const after = statusSignalFor("from-a-power").peek();
    expect(after.origin).toBe<MCPOrigin>("power");
    expect(after.state).toBe("failed");
    await Promise.all(kept);
  });

  it("keeps the workspace root and the shadow flag through a failure", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [
      {
        name: "shadowed",
        state: "connected",
        origin: "workspace",
        origin_root: "/workspace/app",
        shadows: true,
      },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();

    mcpState.applyStatusFrame(
      "shadowed",
      {
        name: "shadowed",
        state: "failed",
        origin: "workspace",
        origin_root: "/workspace/app",
        shadows: true,
        error: "boom",
      },
      nextStatusStamp(),
    );

    const after = statusSignalFor("shadowed").peek();
    expect(after.originRoot).toBe("/workspace/app");
    expect(after.shadows).toBe(true);
    await Promise.all(kept);
  });
});

describe("resource templates after a status fetch", () => {
  it("stores the templates a connected server advertises", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    statusResponse.servers = [
      {
        name: "tpl",
        state: "connected",
        origin: "user",
        resource_templates: [
          { name: "issue", uri_template: "gh://issues/{number}", mime_type: "text/plain" },
        ],
      },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();

    expect(discoverySignalFor("tpl").peek().resource_templates).toEqual([
      { name: "issue", uri_template: "gh://issues/{number}", mime_type: "text/plain" },
    ]);
    await Promise.all(kept);
  });
});

describe("a configured row's prompts & resources disclosure", () => {
  it("counts and lists prompts, resources and templates as plain rows", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const s = configured("tpl-row");
    servers.setAll([s]);
    statusResponse.servers = [
      {
        name: "tpl-row",
        state: "connected",
        origin: "user",
        resources: [{ name: "projects", uri: "resource://projects" }],
        resource_templates: [
          {
            name: "inbox",
            uri_template: "resource://inbox/{agent}",
            description: "One agent's inbox",
          },
          { name: "broken", uri_template: "resource://bad/{agent" },
        ],
      },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();

    const row = mountRow(s, s.id);
    const box = row.querySelector<HTMLElement>(".mcp-discovery");
    expect(box?.hidden).toBe(false);
    expect(box?.querySelector(".mcp-discovery-summary")?.textContent).toBe(
      "Prompts & resources (3)",
    );
    const groups = [...(box?.querySelectorAll(".mcp-disc-group") ?? [])].map((g) => g.textContent);
    expect(groups).toEqual(["Resources", "Resource templates"]);

    const names = [...(box?.querySelectorAll(".mcp-disc-item-name") ?? [])].map(
      (n) => n.textContent,
    );
    expect(names).toEqual(["projects", "inbox", "broken"]);

    // Listed, not actionable: the composer reaches them (a slash command, a `#mcp:` mention).
    expect(box?.querySelectorAll("button, form, input")).toHaveLength(0);
    const inbox = [...(box?.querySelectorAll(".mcp-disc-item") ?? [])].at(1);
    expect(inbox?.querySelector(".mcp-disc-item-desc")?.textContent).toBe("One agent's inbox");
    const broken = [...(box?.querySelectorAll(".mcp-disc-item") ?? [])].at(-1);
    expect(broken?.querySelector(".mcp-disc-item-name")?.textContent).toBe("broken");
    await Promise.all(kept);
  });
});

describe("a configured row's served skills", () => {
  it("lists served skills and skipped skills", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const s = configured("skills-row");
    servers.setAll([s]);
    statusResponse.servers = [
      {
        name: "skills-row",
        state: "connected",
        origin: "user",
        skills: [{ handle: "mcp/skills-row::write", name: "write", description: "Write docs" }],
        skipped_skills: [{ reason: "over-size-limit", name: "huge" }, { reason: "invalid" }],
        skills_error: "timed out",
      },
    ];
    kept.push(mcpState.refetchStatus());
    await settle();

    const box = mountRow(s, s.id).querySelector<HTMLElement>(".mcp-discovery");
    expect(box?.hidden).toBe(false);
    expect(box?.querySelector(".mcp-mode-hint")?.textContent).toBe(
      " Kiro skipped skills: huge (over-size-limit), invalid, list failed: timed out",
    );
    expect(box?.querySelector(".mcp-discovery-summary")?.textContent).toBe(
      "Prompts, resources & skills (1)",
    );
    const groups = [...(box?.querySelectorAll(".mcp-disc-group") ?? [])].map((g) => g.textContent);
    expect(groups).toEqual(["Skills"]);
    expect(box?.querySelector(".mcp-disc-item-name")?.textContent).toBe("mcp/skills-row::write");
    expect(box?.querySelector(".mcp-disc-item-desc")?.textContent).toBe("Write docs");
    await Promise.all(kept);
  });
});

describe("a server another layer switched off", () => {
  async function standing(...entries: Record<string, unknown>[]): Promise<void> {
    standingResponse.standing = entries;
    const before = configStanding.peek();
    refreshConfigStanding();
    await vi.waitFor(() => {
      expect(configStanding.peek()).not.toBe(before);
    });
  }

  const offByWorkspace = {
    type: "mcp-server",
    key: "kas-off",
    kind: "disabled",
    decided_by: "workspace",
    decided_by_name: "Workspace",
  };

  it("badges marotte's own row and a read-only row with the layer, and drops it when the server is back", async () => {
    const s = configured("kas-off");
    servers.setAll([s]);
    await standing(offByWorkspace);
    const own = mountRow(s, s.id);
    const theirs = mountForeignRow("kas-off");
    const other = mountForeignRow("kas-on");
    for (const row of [own, theirs]) {
      const badge = row.querySelector(".mcp-row-standing .docs-badge-standing");
      expect(badge?.textContent).toBe("Off by Workspace");
      expect(badge?.getAttribute("data-tooltip")).toBe("A Workspace setting switched this off.");
    }
    expect(other.querySelector(".docs-badge-standing")).toBeNull();

    await standing();
    expect(own.querySelector(".docs-badge-standing")).toBeNull();
    expect(theirs.querySelector(".docs-badge-standing")).toBeNull();
  });
});

describe("mcp_prewarm", () => {
  beforeEach(async () => {
    const section = document.createElement("div");
    section.id = "mcp-section";
    const modal = document.createElement("div");
    modal.id = "mcp-modal";
    document.body.replaceChildren(section, modal);
    initMCP();
    // initMCP's own server fetch answers empty; let it land before seeding.
    await settle();
  });

  // Each case uses its own ids: the badge signals outlive a case.
  function npx(id: string, pkg: string, prewarm: boolean): Server {
    return { ...configured(id), id, command: "npx", args: ["-y", pkg], prewarm };
  }
  function namedLike(id: string, pkg: string): Server {
    return { ...configured(pkg), id, command: "node", args: ["server.js"], prewarm: true };
  }
  function prewarmFrame(ids: string[], state: MCPPrewarmState): ServerEvent {
    return { type: "mcp_prewarm", payload: { package: "@scope/pkg", server_ids: ids, state } };
  }

  it("badges every server the frame names and no other", () => {
    servers.setAll([
      npx("p1-c", "@scope/pkg", false),
      npx("p1-a", "@scope/pkg", true),
      npx("p1-b", "@scope/pkg", true),
      namedLike("p1-d", "@scope/pkg"),
    ]);

    dispatch(prewarmFrame(["p1-a", "p1-b"], "installing"));

    expect(prewarmSignalFor("p1-a").value).toBe("installing");
    expect(prewarmSignalFor("p1-b").value).toBe("installing");
    expect(prewarmSignalFor("p1-c").value).toBe("none");
    expect(prewarmSignalFor("p1-d").value).toBe("none");
  });

  it("never badges a server only because its name is the package", () => {
    servers.setAll([namedLike("p2-d", "@scope/pkg"), npx("p2-a", "@scope/pkg", true)]);

    dispatch(prewarmFrame(["p2-a"], "installing"));

    expect(prewarmSignalFor("p2-d").value).toBe("none");
    expect(prewarmSignalFor("p2-a").value).toBe("installing");
  });

  it("clears every named badge on done and marks every one on failed", () => {
    servers.setAll([npx("p3-a", "@scope/pkg", true), npx("p3-b", "@scope/pkg", true)]);
    dispatch(prewarmFrame(["p3-a", "p3-b"], "installing"));

    dispatch(prewarmFrame(["p3-a", "p3-b"], "done"));
    expect(prewarmSignalFor("p3-a").value).toBe("none");
    expect(prewarmSignalFor("p3-b").value).toBe("none");

    dispatch(prewarmFrame(["p3-a", "p3-b"], "installing"));
    dispatch(prewarmFrame(["p3-b"], "failed"));
    expect(prewarmSignalFor("p3-a").value).toBe("installing");
    expect(prewarmSignalFor("p3-b").value).toBe("failed");
  });
});
