import { describe, it, expect, vi, beforeEach } from "vitest";
import fc from "fast-check";
import indexHtml from "../static/index.html?raw";

// `tools.ts` reaches the editor openers and their whole graph; cut at that edge, since no case opens a file.
vi.mock("./editor-openers.js", () => ({
  openFile: vi.fn(),
  openConfigFile: vi.fn(),
  openFileDiff: vi.fn(),
  openFileInBackground: vi.fn(),
  openFileGitDiff: vi.fn(),
  fetchGitDiffSources: vi.fn(),
  activateFile: vi.fn(),
  refreshEditorFile: vi.fn(),
  closeEditorFile: vi.fn(),
}));
// `tools.ts` also reaches the tab store; cut there too, since no case navigates.
vi.mock("./tabs.js", async () => (await import("./__test-helpers__/tabs-mock.js")).tabsMock());
// The real lookups, so the remote form below runs on the production markup; `$` stays a stub for the modal handle.
vi.mock(import("./dom.js"), async (importOriginal) => ({
  ...(await importOriginal()),
  $: new Proxy(
    {},
    {
      get: (_t, key) =>
        (key === "mcpModal" ? document.getElementById("mcp-modal") : null) ??
        document.createElement("div"),
    },
  ) as never,
}));
vi.mock("./api-client.js", () => ({
  apiGet: async () => null,
  // Present-but-inert for real-ESM linking; no case calls them.
  apiGetTyped: vi.fn(),
}));
vi.mock("./modals.js", () => ({
  // Present-but-undefined for real-ESM linking.
  RollingOutput: undefined,
  openModal: undefined,
  closeModal: closeModalSpy,
}));
// vi.hoisted: a vi.mock factory is hoisted above top-level consts.
const {
  provider,
  saveDispatch,
  secrets,
  setSecretDispatch,
  setSecretOutcome,
  clearSecretDispatch,
  closeModalSpy,
} = vi.hoisted(() => {
  const setSecretOutcome: { value: unknown } = { value: { status: "success" } };
  return {
    provider: { set: false },
    saveDispatch: vi.fn((args: { id: string; body: Record<string, unknown> }) => ({
      outcome: Promise.resolve({
        status: "success",
        value: {
          id: args.id === "" ? "id-saved" : args.id,
          created_at: 0,
          updated_at: 0,
          ...args.body,
        },
      }),
    })),
    secrets: { available: false, stored: false, state: "idle" },
    setSecretOutcome,
    setSecretDispatch: vi.fn((_args: { server: string; secret: string }) => ({
      outcome: Promise.resolve(setSecretOutcome.value),
    })),
    clearSecretDispatch: vi.fn((_args: { server: string }) => Promise.resolve(null)),
    closeModalSpy: vi.fn(),
  };
});
vi.mock("./mcp-state.js", () => ({
  discoverySignalFor: () => ({ peek: () => ({ tools: [] }) }),
  identityProviderConfigured: () => provider.set,
  clientSecretsAvailable: { peek: () => secrets.available },
  statusSignalFor: () => ({
    peek: () =>
      secrets.stored
        ? { state: secrets.state, clientSecretStored: true }
        : { state: secrets.state },
  }),
  mcpState: {
    refetchServers: async () => {
      /* noop */
    },
    refetchStatus: async () => {
      /* noop */
    },
  },
  configured: [],
  // A function, not undefined: a registry row calls it, and nothing here configures a server.
  configuredServers: () => [],
  SECRET_MASK: "***",
}));
vi.mock("./mcp-pairs.js", () => ({
  renderKeyPairList: () => {
    /* noop */
  },
  appendKeyPair: () => {
    /* noop */
  },
  collectKeyPairs: () => [],
}));
vi.mock(import("./icons.js"), async (importOriginal) => {
  const actual = await importOriginal();
  return { ...actual };
});
vi.mock("./actions/mcp.js", () => ({
  // Present-but-undefined for real-ESM linking.
  MCP_API: undefined,
  validationFieldsOf: () => [],
  registryFailureOf: undefined,
  saveServer: { dispatch: saveDispatch },
  setClientSecret: { dispatch: setSecretDispatch },
  clearClientSecret: { dispatch: clearSecretDispatch },
  importServers: { dispatch: async () => ({}) },
  searchRegistry: { cancel: () => undefined },
}));

import { simplifyName } from "./mcp-panels-search.js";
import {
  cleanupModal,
  extractNpxPackage,
  initModal,
  offeredModes,
  renderImportNotes,
  setEditing,
} from "./mcp-panels.js";
import type { Server } from "./mcp-state.js";
import { unsavedOwners } from "./unsaved.js";

describe("simplifyName", () => {
  const cases: { input: string; expected: string }[] = [
    { input: "@modelcontextprotocol/server-github", expected: "server-github" },
    { input: "my-server", expected: "my-server" },
    { input: "simple", expected: "simple" },
    { input: "@scope/pkg-name", expected: "pkg-name" },
    { input: "has spaces and !chars", expected: "has-spaces-and--chars" },
    { input: "---leading-trailing---", expected: "leading-trailing" },
    { input: "", expected: "server" },
    { input: "!!!@@@", expected: "server" },
    { input: "a".repeat(100), expected: "a".repeat(48) },
    { input: "@scope/" + "x".repeat(60), expected: "x".repeat(48) },
  ];

  for (const { input, expected } of cases) {
    it(`simplifyName(${JSON.stringify(input)}) => ${JSON.stringify(expected)}`, () => {
      expect(simplifyName(input)).toBe(expected);
    });
  }
});

describe("extractNpxPackage", () => {
  const stub = (args: string[], command = "npx"): Server => ({
    id: "x",
    name: "x",
    transport: "stdio",
    enabled: true,
    command,
    args,
    created_at: 0,
    updated_at: 0,
  });

  const cases: { label: string; args: string[]; expected: string }[] = [
    { label: "typical npx args", args: ["-y", "@scope/pkg"], expected: "@scope/pkg" },
    { label: "only package", args: ["my-pkg"], expected: "my-pkg" },
    { label: "--yes flag", args: ["--yes", "pkg"], expected: "pkg" },
    { label: "empty args", args: [], expected: "" },
    { label: "only flags", args: ["-y", "--yes"], expected: "" },
    { label: "whitespace-only arg then package", args: ["  ", "-y", "pkg"], expected: "pkg" },
    // No npm package the npm form could prefill, so `editModeFor` opens the raw panel for these records.
    { label: "an unknown flag past the package", args: ["-y", "--force", "pkg"], expected: "" },
    { label: "a path where a package spec belongs", args: ["-y", "./local/dir"], expected: "" },
    { label: "an uppercase package name", args: ["-y", "MyPkg"], expected: "" },
  ];

  for (const { label, args, expected } of cases) {
    it(label, () => {
      expect(extractNpxPackage(stub(args))).toBe(expected);
    });
  }

  for (const command of ["uvx", "docker", "/usr/local/bin/my-mcp", ""]) {
    it(`refuses a ${command === "" ? "commandless" : command} server`, () => {
      expect(extractNpxPackage(stub(["-y", "pkg"], command))).toBe("");
    });
  }

  it("refuses a remote server", () => {
    expect(extractNpxPackage({ ...stub(["-y", "pkg"]), transport: "http" })).toBe("");
  });
});

describe("the remote form's Sign-in choice", () => {
  const remote = (over: Partial<Server> = {}): Server => ({
    id: "id-r",
    name: "linear",
    transport: "http",
    url: "https://mcp.linear.app/mcp",
    enabled: true,
    created_at: 0,
    updated_at: 0,
    ...over,
  });

  function modal(): void {
    const start = indexHtml.indexOf('<div id="mcp-modal"');
    const end = indexHtml.indexOf("<!-- Git output popup -->", start);
    const host = document.createElement("div");
    host.innerHTML = indexHtml.slice(start, end);
    document.body.replaceChildren(host);
  }

  function open(s: Server | null): { row: HTMLElement; select: HTMLSelectElement } {
    setEditing({ id: s?.id ?? "" });
    initModal({ mode: "remote", server: s });
    const select = document.querySelector<HTMLSelectElement>("#mcp-remote-oauth-mode");
    if (select === null) {
      throw new Error("no Sign-in choice on the remote form");
    }
    return { row: select.closest("label") as HTMLElement, select };
  }

  async function save(): Promise<Record<string, unknown>> {
    saveDispatch.mockClear();
    document.querySelector<HTMLFormElement>('form[data-mcp-mode="remote"]')?.requestSubmit();
    await Promise.resolve();
    return saveDispatch.mock.calls[0]?.[0].body ?? {};
  }

  const options = (select: HTMLSelectElement): string[] => [...select.options].map((o) => o.value);

  beforeEach(() => {
    provider.set = false;
    secrets.available = false;
    modal();
  });

  it("offers each sign-in only where it can work, or where the record already chose it", () => {
    // KAS's enterprise mode only fails without a provider and auto behaves as the browser; client credentials need
    // the credential store to hold the secret.
    expect(offeredModes(false, false, undefined)).toStrictEqual([""]);
    expect(offeredModes(false, false, "browser")).toStrictEqual([""]);
    expect(offeredModes(true, false, undefined)).toStrictEqual(["", "enterprise", "auto"]);
    expect(offeredModes(false, true, undefined)).toStrictEqual(["", "client-credentials"]);
    expect(offeredModes(true, true, undefined)).toStrictEqual([
      "",
      "enterprise",
      "auto",
      "client-credentials",
    ]);
    expect(offeredModes(false, false, "enterprise")).toStrictEqual(["", "enterprise"]);
    expect(offeredModes(false, false, "auto")).toStrictEqual(["", "auto"]);
    expect(offeredModes(false, false, "client-credentials")).toStrictEqual([
      "",
      "client-credentials",
    ]);
  });

  it("lists the offered sign-ins afresh on each open", () => {
    provider.set = true;
    expect(options(open(remote()).select)).toStrictEqual(["", "enterprise", "auto"]);
    provider.set = false;
    secrets.available = true;
    const { row, select } = open(remote());
    expect(row.classList.contains("hidden")).toBe(false);
    expect(options(select)).toStrictEqual(["", "client-credentials"]);
    expect(select.options[1]?.textContent).toBe("Client credentials, no browser");
  });

  it("hides on a server with no provider and the default sign-in", () => {
    expect(open(remote()).row.classList.contains("hidden")).toBe(true);
  });

  it("stays on a server whose stored choice the provider's removal left behind", () => {
    const { row, select } = open(remote({ oauth_mode: "enterprise" }));
    expect(row.classList.contains("hidden")).toBe(false);
    expect(select.value).toBe("enterprise");
  });

  it("sends the chosen organization sign-in", async () => {
    provider.set = true;
    const { row, select } = open(remote());
    expect(row.classList.contains("hidden")).toBe(false);
    select.value = "auto";
    expect(await save()).toMatchObject({ oauth_mode: "auto" });
  });

  it("drops a stored choice set back to the browser default", async () => {
    provider.set = true;
    open(remote({ oauth_mode: "enterprise" })).select.value = "";
    expect(await save()).not.toHaveProperty("oauth_mode");
  });

  it("keeps a stored value it does not show", async () => {
    // Update replaces the whole record, so a hidden control carries what is stored.
    open(remote({ oauth_mode: "browser" }));
    expect(await save()).toMatchObject({ oauth_mode: "browser" });
  });
});

describe("the remote form's client secret", () => {
  const remote = (over: Partial<Server> = {}): Server => ({
    id: "id-r",
    name: "slack",
    transport: "http",
    url: "https://mcp.slack.com/mcp",
    oauth_client_id: "cid-1",
    enabled: true,
    created_at: 0,
    updated_at: 0,
    ...over,
  });

  const field = (): HTMLInputElement =>
    document.querySelector<HTMLInputElement>("#mcp-remote-oauth-client-secret") as HTMLInputElement;
  const byInput = (id: string): HTMLInputElement => document.getElementById(id) as HTMLInputElement;
  const hidden = (id: string): boolean =>
    document.getElementById(id)?.classList.contains("hidden") ?? true;

  function open(s: Server | null): void {
    const start = indexHtml.indexOf('<div id="mcp-modal"');
    const end = indexHtml.indexOf("<!-- Git output popup -->", start);
    const host = document.createElement("div");
    host.innerHTML = indexHtml.slice(start, end);
    document.body.replaceChildren(host);
    setEditing({ id: s?.id ?? "" });
    initModal({ mode: "remote", server: s });
  }

  function submit(): void {
    document.querySelector<HTMLFormElement>('form[data-mcp-mode="remote"]')?.requestSubmit();
  }

  beforeEach(() => {
    secrets.available = true;
    secrets.stored = false;
    secrets.state = "idle";
    setSecretOutcome.value = { status: "success" };
    saveDispatch.mockClear();
    setSecretDispatch.mockClear();
    clearSecretDispatch.mockClear();
    closeModalSpy.mockClear();
  });

  it("is a labelled password field, hidden when marotte holds no credential store", () => {
    secrets.available = false;
    open(remote());
    expect(field().type).toBe("password");
    expect(field().closest("label")?.textContent).toContain("OAuth client secret");
    expect(hidden("mcp-remote-client-secret-row")).toBe(true);
    secrets.available = true;
    open(remote());
    expect(hidden("mcp-remote-client-secret-row")).toBe(false);
  });

  it("opens empty, and says Stored only when the server's status row does", () => {
    open(remote());
    expect(field().value).toBe("");
    expect(hidden("mcp-remote-client-secret-stored")).toBe(true);
    field().value = "typed";
    secrets.stored = true;
    // The modal is reused: a second open must not show what the first one typed.
    initModal({ mode: "remote", server: remote() });
    expect(field().value).toBe("");
    expect(hidden("mcp-remote-client-secret-stored")).toBe(false);
  });

  it("stores a typed secret exactly as typed after the server saves, never on the record", async () => {
    open(remote());
    field().value = " csecret-1 ";
    submit();
    await vi.waitFor(() => {
      expect(setSecretDispatch).toHaveBeenCalledTimes(1);
    });
    expect(setSecretDispatch.mock.calls[0]?.[0]).toStrictEqual({
      server: "slack",
      url: "https://mcp.slack.com/mcp",
      clientId: "cid-1",
      issuer: "",
      secret: " csecret-1 ",
    });
    expect(JSON.stringify(saveDispatch.mock.calls[0]?.[0].body)).not.toContain("csecret-1");
  });

  it("sends nothing to the secret store when the field is left blank", async () => {
    open(remote());
    field().value = "  ";
    submit();
    await vi.waitFor(() => {
      expect(saveDispatch).toHaveBeenCalledTimes(1);
    });
    await Promise.resolve();
    expect(setSecretDispatch).not.toHaveBeenCalled();
  });

  it("refuses a secret with no OAuth client ID, which kiro-cli files it under", () => {
    open(remote({ oauth_client_id: "" }));
    field().value = "csecret-1";
    submit();
    expect(saveDispatch).not.toHaveBeenCalled();
    expect(document.getElementById("mcp-remote-error")?.textContent).toContain("OAuth client ID");
  });

  it("binds a typed secret to the url and client ID the save sent", async () => {
    open(remote());
    byInput("mcp-remote-url").value = " https://new.slack.com/mcp ";
    byInput("mcp-remote-oauth-client-id").value = " cid-2 ";
    field().value = "csecret-1";
    submit();
    await vi.waitFor(() => {
      expect(setSecretDispatch).toHaveBeenCalledTimes(1);
    });
    expect(setSecretDispatch.mock.calls[0]?.[0]).toMatchObject({
      url: "https://new.slack.com/mcp",
      clientId: "cid-2",
    });
  });

  it("removes a stored secret for the client the form opened on", () => {
    secrets.stored = true;
    open(remote());
    byInput("mcp-remote-url").value = "https://edited.slack.com/mcp";
    document.getElementById("mcp-remote-client-secret-remove")?.click();
    expect(clearSecretDispatch.mock.calls[0]?.[0]).toStrictEqual({
      server: "slack",
      url: "https://mcp.slack.com/mcp",
      clientId: "cid-1",
      issuer: "",
    });
  });

  it("closes only once the typed secret is stored", async () => {
    open(remote());
    field().value = "csecret-1";
    submit();
    await vi.waitFor(() => {
      expect(closeModalSpy).toHaveBeenCalledTimes(1);
    });
    expect(setSecretDispatch).toHaveBeenCalledTimes(1);
  });

  it("stays open on the saved server, with the typed secret and kiro-cli's reason, when the secret is refused", async () => {
    setSecretOutcome.value = {
      status: "error",
      error: { message: "the agent engine is not running" },
    };
    open(null);
    byInput("mcp-remote-name").value = "slack";
    byInput("mcp-remote-url").value = "https://mcp.slack.com/mcp";
    byInput("mcp-remote-oauth-client-id").value = "cid-1";
    field().value = "csecret-1";
    submit();
    await vi.waitFor(() => {
      expect(document.getElementById("mcp-remote-error")?.textContent).toBe(
        "The server is saved, but its client secret is not stored: the agent engine is not running",
      );
    });
    expect(closeModalSpy).not.toHaveBeenCalled();
    expect(document.getElementById("mcp-modal-title")?.textContent).toBe("Edit integration");
    expect(field().value).toBe("csecret-1");
    expect(unsavedOwners()).toContain("an integration being connected");
    // A retry updates the saved server instead of creating a second one.
    setSecretOutcome.value = { status: "success" };
    submit();
    await vi.waitFor(() => {
      expect(closeModalSpy).toHaveBeenCalledTimes(1);
    });
    expect(saveDispatch.mock.calls.map((c) => c[0].id)).toStrictEqual(["", "id-saved"]);
    expect(setSecretDispatch).toHaveBeenCalledTimes(2);
  });

  it.each([
    [
      "a failure",
      { status: "error", error: { message: "Bad gateway", status: 502, mayHaveRun: true } },
    ],
    ["a cancellation", { status: "cancelled", mayHaveRun: true }],
  ])(
    "does not say the secret is not stored after %s that may have stored it",
    async (_label, outcome) => {
      setSecretOutcome.value = outcome;
      open(null);
      byInput("mcp-remote-name").value = "slack";
      byInput("mcp-remote-url").value = "https://mcp.slack.com/mcp";
      byInput("mcp-remote-oauth-client-id").value = "cid-1";
      field().value = "csecret-1";
      submit();
      await vi.waitFor(() => {
        expect(document.getElementById("mcp-remote-error")?.textContent).toBe(
          "The server is saved, but storing its client secret did not finish: it may have gone through, so check before you try again",
        );
      });
      expect(field().value).toBe("csecret-1");
    },
  );

  it("says a save cancelled after it may have run may have gone through", async () => {
    saveDispatch.mockImplementationOnce(() => ({
      outcome: Promise.resolve({ status: "cancelled", mayHaveRun: true }) as never,
    }));
    open(null);
    byInput("mcp-remote-name").value = "slack";
    byInput("mcp-remote-url").value = "https://mcp.slack.com/mcp";
    submit();
    await vi.waitFor(() => {
      expect(document.getElementById("mcp-remote-error")?.textContent).toBe(
        "Save failed. It may have gone through, so check before you try again.",
      );
    });
  });

  it("says a cancelled secret that never ran is not stored", async () => {
    setSecretOutcome.value = { status: "cancelled" };
    open(null);
    byInput("mcp-remote-name").value = "slack";
    byInput("mcp-remote-url").value = "https://mcp.slack.com/mcp";
    byInput("mcp-remote-oauth-client-id").value = "cid-1";
    field().value = "csecret-1";
    submit();
    await vi.waitFor(() => {
      expect(document.getElementById("mcp-remote-error")?.textContent).toBe(
        "The server is saved, but its client secret is not stored: the request was cancelled",
      );
    });
  });

  it("holds the page while a field differs from its opening value", () => {
    open(remote());
    expect(unsavedOwners()).not.toContain("an integration being connected");
    byInput("mcp-remote-url").value = "https://edited.slack.com/mcp";
    byInput("mcp-remote-url").dispatchEvent(new Event("input", { bubbles: true }));
    expect(unsavedOwners()).toContain("an integration being connected");
    byInput("mcp-remote-url").value = "https://mcp.slack.com/mcp";
    byInput("mcp-remote-url").dispatchEvent(new Event("input", { bubbles: true }));
    expect(unsavedOwners()).not.toContain("an integration being connected");
  });

  it("shows a fixed message for a paste that is not JSON, never the pasted text, and clears it on close", () => {
    setEditing({ id: "" });
    open(null);
    initModal({ mode: "raw", server: null });
    const raw = document.getElementById("mcp-raw-input") as HTMLTextAreaElement;
    const err = document.getElementById("mcp-raw-error") as HTMLParagraphElement;
    raw.value = '{"mcpServers":{"x":{"oauth":{"clientSecret":"raw-s3cret}}}}';
    document.getElementById("mcp-raw-save")?.click();
    expect(err.textContent).toBe("This is not valid JSON. Check its quotes, commas and brackets.");
    expect(err.classList.contains("hidden")).toBe(false);
    cleanupModal();
    expect(err.textContent).toBe("");
    expect(err.classList.contains("hidden")).toBe(true);
  });

  it("drops a typed secret and a raw paste when the modal closes, so another mode cannot reattach them", () => {
    open(remote());
    field().value = "csecret-1";
    const raw = document.getElementById("mcp-raw-input") as HTMLTextAreaElement;
    raw.value = '{"mcpServers":{"x":{"env":{"TOKEN":"raw-secret"}}}}';
    // The close callback initMCP hangs on the modal: it runs on save, cancel and every other dismissal.
    cleanupModal();
    setEditing({ id: "" });
    initModal({ mode: "search", server: null });
    expect(field().value).toBe("");
    expect(raw.value).not.toContain("raw-secret");
  });
});

describe("the remote form's client credentials", () => {
  const ISSUER = "https://auth.example.com";
  const remote = (over: Partial<Server> = {}): Server => ({
    id: "id-m",
    name: "machine",
    transport: "http",
    url: "https://mcp.example.com/mcp",
    oauth_client_id: "cid-1",
    oauth_issuer: ISSUER,
    oauth_mode: "client-credentials",
    enabled: true,
    created_at: 0,
    updated_at: 0,
    ...over,
  });

  const input = (id: string): HTMLInputElement => document.getElementById(id) as HTMLInputElement;
  const secret = (): HTMLInputElement => input("mcp-remote-oauth-client-secret");
  const select = (): HTMLSelectElement =>
    input("mcp-remote-oauth-mode") as unknown as HTMLSelectElement;
  const text = (id: string): string => document.getElementById(id)?.textContent ?? "";
  const hidden = (id: string): boolean =>
    document.getElementById(id)?.classList.contains("hidden") ?? true;

  function open(s: Server | null): void {
    const start = indexHtml.indexOf('<div id="mcp-modal"');
    const end = indexHtml.indexOf("<!-- Git output popup -->", start);
    const host = document.createElement("div");
    host.innerHTML = indexHtml.slice(start, end);
    document.body.replaceChildren(host);
    setEditing({ id: s?.id ?? "" });
    initModal({ mode: "remote", server: s });
  }

  function choose(mode: string): void {
    select().value = mode;
    select().dispatchEvent(new Event("change"));
  }

  function type(id: string, value: string): void {
    input(id).value = value;
    input(id).dispatchEvent(new Event("input"));
  }

  async function submit(): Promise<Record<string, unknown> | undefined> {
    document.querySelector<HTMLFormElement>('form[data-mcp-mode="remote"]')?.requestSubmit();
    await Promise.resolve();
    await Promise.resolve();
    return saveDispatch.mock.calls[0]?.[0].body;
  }

  beforeEach(() => {
    provider.set = false;
    secrets.available = true;
    secrets.stored = false;
    secrets.state = "idle";
    setSecretOutcome.value = { status: "success" };
    saveDispatch.mockClear();
    setSecretDispatch.mockClear();
    clearSecretDispatch.mockClear();
  });

  it("is offered only where marotte holds a credential store, unless the record already chose it", () => {
    secrets.available = false;
    provider.set = true;
    open(null);
    expect([...select().options].map((o) => o.value)).not.toContain("client-credentials");
    open(remote());
    expect(select().value).toBe("client-credentials");
  });

  it("labels the issuer, client ID and secret required under client credentials, and hides the issuer under organization sign-in only", () => {
    provider.set = true;
    open(remote({ oauth_mode: "browser", oauth_issuer: "" }));
    expect(hidden("mcp-remote-oauth-issuer-row")).toBe(false);
    expect(text("mcp-remote-oauth-issuer-aux")).toBe("(optional, advanced)");
    expect(text("mcp-remote-oauth-client-id-aux")).toBe("(optional, advanced)");
    expect(text("mcp-remote-client-secret-aux")).toBe("(optional, advanced)");
    expect(secret().placeholder).toBe("Only for a confidential client");
    choose("client-credentials");
    expect(text("mcp-remote-oauth-issuer-aux")).toBe("(required)");
    expect(text("mcp-remote-oauth-client-id-aux")).toBe("(required)");
    expect(text("mcp-remote-client-secret-aux")).toBe("(required)");
    expect(secret().placeholder).toBe(
      "The secret your authorization server issued for this client",
    );
    choose("auto");
    expect(hidden("mcp-remote-oauth-issuer-row")).toBe(false);
    choose("enterprise");
    expect(hidden("mcp-remote-oauth-issuer-row")).toBe(true);
  });

  it("saves the trimmed issuer in the record and in the secret's body", async () => {
    open(null);
    input("mcp-remote-name").value = "machine";
    input("mcp-remote-url").value = "https://mcp.example.com/mcp";
    input("mcp-remote-oauth-client-id").value = "cid-1";
    choose("client-credentials");
    type("mcp-remote-oauth-issuer", `  ${ISSUER}  `);
    secret().value = "csecret-1";
    expect(await submit()).toMatchObject({
      oauth_mode: "client-credentials",
      oauth_issuer: ISSUER,
    });
    await vi.waitFor(() => {
      expect(setSecretDispatch).toHaveBeenCalledTimes(1);
    });
    expect(setSecretDispatch.mock.calls[0]?.[0]).toMatchObject({
      issuer: ISSUER,
      secret: "csecret-1",
    });
  });

  it("sends no issuer under organization sign-in, where kiro-cli ignores it", async () => {
    provider.set = true;
    open(remote({ oauth_mode: "auto" }));
    choose("enterprise");
    expect(await submit()).not.toHaveProperty("oauth_issuer");
  });

  it("drops a carried redirect URI under client credentials and organization sign-in only", async () => {
    provider.set = true;
    for (const [mode, kept] of [
      ["client-credentials", false],
      ["enterprise", false],
      ["auto", true],
    ] as const) {
      saveDispatch.mockClear();
      secrets.stored = true;
      open(remote({ oauth_mode: "browser", oauth_redirect_uri: "localhost:7778" }));
      choose(mode);
      const body = await submit();
      expect(saveDispatch, mode).toHaveBeenCalledTimes(1);
      expect(body?.["oauth_mode"], mode).toBe(mode);
      expect(body?.["oauth_redirect_uri"] === "localhost:7778", mode).toBe(kept);
    }
  });

  for (const [label, edit] of [
    ["on a new server", null],
    ["after a url change", ["mcp-remote-url", "https://other.example.com/mcp"]],
    ["after a client ID change", ["mcp-remote-oauth-client-id", "cid-2"]],
  ] as const) {
    it(`refuses a save with no typed secret ${label}`, async () => {
      secrets.stored = true;
      if (edit === null) {
        open(null);
        input("mcp-remote-name").value = "machine";
        input("mcp-remote-url").value = "https://mcp.example.com/mcp";
        input("mcp-remote-oauth-client-id").value = "cid-1";
        choose("client-credentials");
        type("mcp-remote-oauth-issuer", ISSUER);
      } else {
        open(remote());
        type(edit[0], edit[1]);
      }
      expect(await submit()).toBeUndefined();
      expect(text("mcp-remote-error")).toBe("Client credentials need the OAuth client secret.");
      expect(secret().getAttribute("aria-invalid")).toBe("true");
    });
  }

  it("refuses a save with no typed secret when the live status reports none stored", async () => {
    secrets.state = "failed";
    open(remote());
    expect(await submit()).toBeUndefined();
  });

  it("saves with no typed secret when one is stored for the same url and client ID", async () => {
    // A browser record whose stored secret the live status reports, switched to client credentials.
    secrets.state = "connected";
    secrets.stored = true;
    open(remote({ oauth_mode: "browser" }));
    choose("client-credentials");
    expect(await submit()).toMatchObject({ oauth_mode: "client-credentials" });
    expect(setSecretDispatch).not.toHaveBeenCalled();
  });

  it("saves with no typed secret on a client-credentials record with no live report", async () => {
    open(remote());
    expect(await submit()).toMatchObject({ oauth_mode: "client-credentials" });
  });

  it("stores no secret on an issuer change, which kiro-cli refuses until the row asks again", async () => {
    secrets.state = "connected";
    secrets.stored = true;
    open(remote());
    secret().value = "csecret-1";
    type("mcp-remote-oauth-issuer", "https://auth.example.com/");
    expect(secret().disabled).toBe(false);
    type("mcp-remote-oauth-issuer", "https://login.example.com");
    expect(secret().disabled).toBe(true);
    expect(secret().value).toBe("");
    expect(hidden("mcp-remote-client-secret-hint")).toBe(true);
    expect(hidden("mcp-remote-client-secret-moved")).toBe(false);
    expect(text("mcp-remote-client-secret-moved")).toBe(
      "kiro-cli asks for the client secret again on this server's row once it reconnects with the new authorization server.",
    );
    expect(await submit()).toMatchObject({ oauth_issuer: "https://login.example.com" });
    await Promise.resolve();
    expect(setSecretDispatch).not.toHaveBeenCalled();
    type("mcp-remote-oauth-issuer", ISSUER);
    expect(secret().disabled).toBe(false);
    expect(hidden("mcp-remote-client-secret-moved")).toBe(true);
  });

  for (const [label, issuerTyped, stored] of [
    ["is cleared", "", true],
    ["changes on a server with no stored secret", "https://login.example.com", false],
  ] as const) {
    it(`stores the secret when the issuer ${label}`, async () => {
      secrets.state = "connected";
      secrets.stored = stored;
      open(remote({ oauth_mode: "browser" }));
      type("mcp-remote-oauth-issuer", issuerTyped);
      expect(secret().disabled).toBe(false);
      expect(hidden("mcp-remote-client-secret-moved")).toBe(true);
      secret().value = "csecret-1";
      await submit();
      await vi.waitFor(() => {
        expect(setSecretDispatch).toHaveBeenCalledTimes(1);
      });
      expect(setSecretDispatch.mock.calls[0]?.[0]).toMatchObject({ issuer: issuerTyped });
    });
  }

  for (const [label, field2, value] of [
    ["URL", "mcp-remote-url", "https://other.example.com/mcp"],
    ["client ID", "mcp-remote-oauth-client-id", "cid-2"],
    ["issuer", "mcp-remote-oauth-issuer", "https://login.example.com"],
  ] as const) {
    it(`clears a typed secret when the ${label} it was typed for changes`, async () => {
      open(null);
      type("mcp-remote-name", "machine");
      type("mcp-remote-url", "https://mcp.example.com/mcp");
      type("mcp-remote-oauth-client-id", "cid-1");
      choose("client-credentials");
      type("mcp-remote-oauth-issuer", ISSUER);
      type("mcp-remote-oauth-client-secret", "csecret-1");
      expect(hidden("mcp-remote-client-secret-cleared")).toBe(true);
      type(field2, value);
      expect(secret().value).toBe("");
      expect(hidden("mcp-remote-client-secret-cleared")).toBe(false);
      expect(await submit()).toBeUndefined();
      expect(setSecretDispatch).not.toHaveBeenCalled();
      type("mcp-remote-oauth-client-secret", "csecret-2");
      expect(hidden("mcp-remote-client-secret-cleared")).toBe(true);
    });
  }

  it("keeps a typed secret when a field left empty is filled in after it", () => {
    open(null);
    type("mcp-remote-url", "https://mcp.example.com/mcp");
    type("mcp-remote-oauth-client-secret", "csecret-1");
    type("mcp-remote-oauth-client-id", "cid-1");
    choose("client-credentials");
    type("mcp-remote-oauth-issuer", ISSUER);
    expect(secret().value).toBe("csecret-1");
    expect(hidden("mcp-remote-client-secret-cleared")).toBe(true);
  });

  it("stores the secret when an issuer is added to a record that had none", async () => {
    open(remote({ oauth_mode: "browser", oauth_issuer: "" }));
    type("mcp-remote-oauth-issuer", ISSUER);
    secret().value = "csecret-1";
    await submit();
    await vi.waitFor(() => {
      expect(setSecretDispatch).toHaveBeenCalledTimes(1);
    });
    expect(setSecretDispatch.mock.calls[0]?.[0]).toMatchObject({ issuer: ISSUER });
  });

  it("removes a stored secret naming the issuer the record holds", () => {
    secrets.stored = true;
    open(remote());
    document.getElementById("mcp-remote-client-secret-remove")?.click();
    expect(clearSecretDispatch.mock.calls[0]?.[0]).toStrictEqual({
      server: "machine",
      url: "https://mcp.example.com/mcp",
      clientId: "cid-1",
      issuer: ISSUER,
    });
  });
});

// Property-based.

describe("simplifyName property", () => {
  const VALID_PATTERN = /^[A-Za-z0-9_-]+$/;

  it("always produces a non-empty string matching /^[A-Za-z0-9_-]+$/ with length ≤ 48", () => {
    fc.assert(
      fc.property(fc.string(), (input) => {
        const result = simplifyName(input);
        expect(result.length).toBeGreaterThan(0);
        expect(result.length).toBeLessThanOrEqual(48);
        expect(result).toMatch(VALID_PATTERN);
      }),
      { numRuns: 1000 },
    );
  });

  it("preserves alphanumeric content from the last path segment", () => {
    fc.assert(
      fc.property(
        fc.string({ minLength: 1 }).filter((s) => {
          // Alphanumeric content that does not simplify to "server" on its own.
          if (!/[A-Za-z0-9]/.test(s)) {
            return false;
          }
          const afterSlash = s.slice(s.lastIndexOf("/") + 1);
          const cleaned = afterSlash
            .replace(/[^A-Za-z0-9_-]/g, "-")
            .replace(/^-+|-+$/g, "")
            .slice(0, 48);
          return cleaned !== "" && cleaned !== "server";
        }),
        (input) => {
          const result = simplifyName(input);
          expect(result).not.toBe("server");
        },
      ),
      { numRuns: 500 },
    );
  });
});

describe("renderImportNotes", () => {
  it("lists each note in the order given, its key as code, then the text and its server", () => {
    const box = renderImportNotes([
      { server: "github", key: "cwd", text: "Not stored: marotte has no working-directory field." },
      { key: "$schema", text: "Not stored: a schema pointer, not configuration." },
    ]);
    const items = [...box.querySelectorAll("li")];
    expect(items.map((li) => li.querySelector("code")?.textContent)).toEqual(["cwd", "$schema"]);
    expect(items.map((li) => li.textContent)).toEqual([
      "cwd: Not stored: marotte has no working-directory field. (github)",
      "$schema: Not stored: a schema pointer, not configuration.",
    ]);
    expect(items.every((li) => li.firstChild?.nodeName === "CODE")).toBe(true);
  });
});
