// A configured row states whether a credential is supplied: the masked export keeps each pair's name and the slice
// length, so presence is knowable. Mock shape as mcp-origin.test.ts.
import { describe, expect, it, vi } from "vitest";

import type * as McpActions from "./actions/mcp.js";

// vi.hoisted: a vi.mock factory is hoisted above top-level consts.
const { orgSignIn, openEditDispatch } = vi.hoisted(() => ({
  orgSignIn: vi.fn(() => Promise.resolve(null)),
  openEditDispatch: vi.fn((_id: string) => Promise.resolve(null)),
}));
vi.mock("./actions/mcp.js", async (importOriginal) => {
  const actual = await importOriginal<typeof McpActions>();
  return {
    ...actual,
    signInOrganization: { dispatch: orgSignIn } as never,
    openEdit: { ...actual.openEdit, dispatch: openEditDispatch } as never,
  };
});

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

import { credentialSummary, ignoredText, mountRow, refsPhrase, renderMeta } from "./mcp-ui.js";
import type { KeyPair, RuntimeStatus, Server } from "./mcp-state.js";
import { SECRET_MASK, clientSecretsAvailable, mcpState } from "./mcp-state.js";
import type { MCPIdentityProviderStatus, MCPServerStatus } from "./wire/types.gen.js";
import { holdForPage } from "./__test-helpers__/page-holds.js";

holdForPage("mcp_status");
holdForPage("mcp_identity_provider");

function server(over: Partial<Server> = {}): Server {
  return {
    id: "id-s",
    name: "s",
    transport: "http",
    enabled: true,
    url: "https://ex/mcp",
    created_at: 0,
    updated_at: 0,
    ...over,
  };
}

const pairs = (...names: string[]): KeyPair[] =>
  names.map((name) => ({ name, value: SECRET_MASK }));

function status(over: Partial<RuntimeStatus> = {}): RuntimeStatus {
  return { name: "s", origin: "user", state: "connected", ...over } as RuntimeStatus;
}

describe("credentialSummary", () => {
  it("says so when the record holds nothing", () => {
    // Silence would be indistinguishable from an unread row, so the absence is stated.
    expect(credentialSummary(server())).toBe("no credentials");
  });

  it("counts a masked pair by its NAME, never its value", () => {
    // A saved secret returns as the mask, so a value test would read every stored credential as absent.
    expect(credentialSummary(server({ headers: pairs("Authorization") }))).toBe("1 header");
  });

  it("agrees with itself on singular and plural", () => {
    expect(credentialSummary(server({ env: pairs("A") }))).toBe("1 environment variable");
    expect(credentialSummary(server({ env: pairs("A", "B") }))).toBe("2 environment variables");
    expect(credentialSummary(server({ headers: pairs("A", "B") }))).toBe("2 headers");
  });

  it("skips a blank-named pair, which is the form's own empty row", () => {
    // renderKeyPairList seeds one blank row that collectKeyPairs drops, so a record can carry one.
    expect(credentialSummary(server({ headers: [{ name: "  ", value: "" }] }))).toBe(
      "no credentials",
    );
  });

  it("reports an OAuth client from any of its members", () => {
    // The oauth members are not masked, so either present means a configured client.
    expect(credentialSummary(server({ oauth_client_id: "abc" }))).toBe("OAuth client configured");
    expect(
      credentialSummary(server({ oauth_client_metadata_url: "https://example.com/c.json" })),
    ).toBe("OAuth client configured");
    expect(credentialSummary(server({ oauth_client_id: "", oauth_client_metadata_url: "" }))).toBe(
      "no credentials",
    );
  });

  it("reports every kind the record holds rather than picking one", () => {
    // A hand-edited mcp.json can carry both; scoping by transport would hide half.
    expect(
      credentialSummary(
        server({ env: pairs("A"), headers: pairs("B", "C"), oauth_client_id: "x" }),
      ),
    ).toBe("1 environment variable, 2 headers, OAuth client configured");
  });
});

describe("the row's meta line", () => {
  it("puts the credential fact AHEAD of the source", () => {
    // The line ellipsises and the source is its long segment, so the credential fact leads.
    const meta = renderMeta(server({ headers: pairs("Authorization") }), status());
    expect(meta).toBe("1 header · https://ex/mcp");
    expect(meta.indexOf("1 header")).toBeLessThan(meta.indexOf("https://ex/mcp"));
  });

  it("leads with the state a reader has to act on", () => {
    expect(renderMeta(server(), status({ state: "failed", error: "spawn ENOENT" }))).toBe(
      "Failed to start. spawn ENOENT · no credentials · https://ex/mcp",
    );
    expect(renderMeta(server(), status({ state: "needs_auth" } as Partial<RuntimeStatus>))).toBe(
      "Waiting for sign-in · no credentials · https://ex/mcp",
    );
    expect(
      renderMeta(
        server(),
        status({ state: "needs_auth", error: "listener busy" } as Partial<RuntimeStatus>),
      ),
    ).toBe("Sign-in failed. listener busy · no credentials · https://ex/mcp");
    expect(
      renderMeta(
        server(),
        status({ state: "signing_in", oauth_url: "", relayed: false } as Partial<RuntimeStatus>),
      ),
    ).toBe("Signing in · no credentials · https://ex/mcp");
  });

  it("names the failure without a dangling separator when KAS gave no reason", () => {
    // An empty reason would render a bare em dash, so the server substitutes a stand-in.
    expect(renderMeta(server(), status({ state: "failed", error: "" }))).toBe(
      "Failed to start · no credentials · https://ex/mcp",
    );
  });

  it("carries no state phrase for a settled row", () => {
    // The dot already says connected or idle; a phrase would push the rest out of the track.
    expect(renderMeta(server(), status())).toBe("no credentials · https://ex/mcp");
    expect(renderMeta(server(), status({ state: "idle" } as Partial<RuntimeStatus>))).toBe(
      "no credentials · https://ex/mcp",
    );
  });

  it("says only Disabled for a disabled server", () => {
    // Nothing else on the line is true of a server that is not running.
    expect(renderMeta(server({ enabled: false, headers: pairs("Authorization") }), status())).toBe(
      "Disabled",
    );
  });

  it("says a row is not in use when another config defines the running server", () => {
    // KAS runs the workspace's server under this name, so this row's facts describe nothing in use.
    expect(
      renderMeta(
        server({ headers: pairs("Authorization") }),
        status({ origin: "workspace", originRoot: "/workspace/app", shadows: true }),
      ),
    ).toBe("Not in use: the workspace config defines a server with this name");
    expect(
      renderMeta(server(), status({ origin: "power", originPower: "aws-infra", shadows: true })),
    ).toBe("Not in use: the aws-infra Power defines a server with this name");
  });

  it("reads a stdio server's source off its command", () => {
    // No `url` key: `exactOptionalPropertyTypes` refuses an explicit undefined on an optional field.
    const stdio: Server = {
      id: "id-s",
      name: "s",
      transport: "stdio",
      enabled: true,
      command: "npx",
      created_at: 0,
      updated_at: 0,
    };
    expect(renderMeta(stdio, status())).toBe("no credentials · npx");
  });
});

describe("the unfilled-reference phrase", () => {
  it("names each reference by its cause", () => {
    expect(
      refsPhrase(server({ unresolved_refs: [{ name: "GITHUB_TOKEN", cause: "withheld" }] })),
    ).toBe("${GITHUB_TOKEN} is withheld from kiro-cli");
    expect(refsPhrase(server({ unresolved_refs: [{ name: "WORK_DIR", cause: "unset" }] }))).toBe(
      "${WORK_DIR} is not set",
    );
    expect(
      refsPhrase(server({ unresolved_refs: [{ name: "env:API_KEY", cause: "unsupported" }] })),
    ).toBe("${env:API_KEY} is not Kiro syntax");
  });

  it("names two references and counts the rest", () => {
    const s = server({
      unresolved_refs: [
        { name: "A", cause: "unset" },
        { name: "B", cause: "withheld" },
        { name: "C", cause: "unset" },
      ],
    });
    expect(refsPhrase(s)).toBe("${A} is not set, ${B} is withheld from kiro-cli, +1 more");
  });

  it("is empty for a server with none", () => {
    expect(refsPhrase(server())).toBe("");
    expect(refsPhrase(server({ unresolved_refs: [] }))).toBe("");
  });

  it("sits between the state phrase and the credential summary", () => {
    const s = server({
      headers: pairs("Authorization"),
      unresolved_refs: [{ name: "GITHUB_TOKEN", cause: "withheld" }],
    });
    expect(renderMeta(s, status({ state: "failed", error: "401" }))).toBe(
      "Failed to start. 401 · ${GITHUB_TOKEN} is withheld from kiro-cli · 1 header · https://ex/mcp",
    );
  });
});

describe("a server that signs in through the organization", () => {
  // kiro-cli's two reasons the organization sign-in remedies arrive as needs_org_sign_in; any other stays failed.
  const needs = { name: "s", origin: "user", state: "needs_org_sign_in" } as const;
  const failed = { name: "s", origin: "user", state: "failed", error: "sign in first" } as const;

  it("names the provider it waits on, in kiro-cli's words", () => {
    expect(
      renderMeta(
        server(),
        status({ ...needs, enterprise: { reason: "idp-sign-in-required" } }),
        false,
        "Acme",
      ),
    ).toBe("Needs organization sign-in (Acme) · no credentials · https://ex/mcp");
    expect(
      renderMeta(
        server(),
        status({ ...needs, enterprise: { reason: "idp-session-expired" } }),
        false,
        "Acme",
      ),
    ).toBe("Organization sign-in expired (Acme) · no credentials · https://ex/mcp");
  });

  it("says what the organization refused, and that Reconnect checks again", () => {
    expect(
      renderMeta(
        server(),
        status({
          ...failed,
          enterprise: { reason: "denied", server_description: "Ask IT for access" },
        }),
        false,
        "Acme",
      ),
    ).toBe(
      "Not granted by your organization: Ask IT for access. Reconnect to check again · no credentials · https://ex/mcp",
    );
  });

  it("notes a connected server signed in through the provider", () => {
    expect(renderMeta(server(), status({ enterprise: {} }), false, "Acme")).toBe(
      "Signed in through Acme · no credentials · https://ex/mcp",
    );
  });

  it("keeps its own failure text for a reason kiro-cli added later", () => {
    expect(
      renderMeta(server(), status({ ...failed, enterprise: { reason: "quota" } }), false, "Acme"),
    ).toBe("Failed to start. sign in first · no credentials · https://ex/mcp");
  });
});

describe("the organization Sign in on a row", () => {
  let statusVersion = 0;
  let idpVersion = 0;

  function report(row: MCPServerStatus): void {
    statusVersion++;
    mcpState.applyStatusFrame(row.name, row, {
      kind: "mcp_status",
      ref: "",
      version: String(statusVersion),
    });
  }

  function organization(st: MCPIdentityProviderStatus, signingIn = false): void {
    idpVersion++;
    mcpState.applyIdentityProviderFrame(
      { known: true, status: st, signing_in: signingIn },
      { kind: "mcp_identity_provider", ref: "", version: String(idpVersion) },
    );
  }

  const orgButton = (row: HTMLElement): HTMLButtonElement | null =>
    row.querySelector<HTMLButtonElement>(".mcp-org-sign-in-btn");

  it("shows 'Needs organization sign-in (Acme)' with a Sign in that starts the organization sign-in", () => {
    organization({ state: "signed-out", issuer: "https://acme.okta.com", display_name: "Acme" });
    const s = server({ name: "org-a" });
    report({
      ...needsRow("org-a", "needs_org_sign_in"),
      enterprise: { reason: "idp-sign-in-required" },
    });
    const row = mountRow(s, s.id);

    expect(row.querySelector(".mcp-row-meta-text")?.textContent).toBe(
      "Needs organization sign-in (Acme) · no credentials · https://ex/mcp",
    );
    expect(row.querySelector<HTMLElement>(".mcp-dot")?.dataset["tooltip"]).toBe(
      "Needs organization sign-in",
    );
    const btn = orgButton(row);
    expect(btn?.textContent).toBe("Sign in");
    btn?.click();
    expect(orgSignIn).toHaveBeenCalledTimes(1);
  });

  it("offers none while the organization sign-in runs, or for a server it refused", () => {
    organization({ state: "signing-in", display_name: "Acme" }, true);
    const waiting = server({ id: "id-org-b", name: "org-b" });
    report({
      ...needsRow("org-b", "needs_org_sign_in"),
      enterprise: { reason: "idp-sign-in-required" },
    });
    expect(orgButton(mountRow(waiting, waiting.id))).toBeNull();

    organization({ state: "signed-in", display_name: "Acme" });
    const denied = server({ id: "id-org-c", name: "org-c" });
    report({ ...needsRow("org-c", "failed"), enterprise: { reason: "denied" } });
    expect(orgButton(mountRow(denied, denied.id))).toBeNull();
  });

  function needsRow(name: string, state: "needs_org_sign_in" | "failed"): MCPServerStatus {
    return { name, origin: "user", state, error: "sign in first" };
  }
});

describe("a row whose authorization server refused its OAuth client", () => {
  let version = 1000;
  function report(row: MCPServerStatus): void {
    version++;
    mcpState.applyStatusFrame(row.name, row, {
      kind: "mcp_status",
      ref: "",
      version: String(version),
    });
  }
  const addSecret = (row: HTMLElement): HTMLButtonElement | undefined =>
    [...row.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent === "Add client secret",
    );
  const refused = (name: string): MCPServerStatus => ({
    name,
    origin: "user",
    state: "failed",
    error: "store its client secret in the MCP server's settings and retry",
    client_secret_required: true,
  });

  it("offers Add client secret, which opens that server's form", () => {
    clientSecretsAvailable.value = true;
    const s = server({ id: "id-cs-a", name: "cs-a", oauth_client_id: "cid" });
    report(refused("cs-a"));
    const btn = addSecret(mountRow(s, s.id));
    expect(btn).toBeDefined();
    btn?.click();
    expect(openEditDispatch).toHaveBeenCalledWith("id-cs-a");
  });

  it("offers none without a credential store, or for any other failure", () => {
    clientSecretsAvailable.value = false;
    const noStore = server({ id: "id-cs-b", name: "cs-b" });
    report(refused("cs-b"));
    expect(addSecret(mountRow(noStore, noStore.id))).toBeUndefined();

    clientSecretsAvailable.value = true;
    const other = server({ id: "id-cs-c", name: "cs-c" });
    report({ name: "cs-c", origin: "user", state: "failed", error: "spawn ENOENT" });
    expect(addSecret(mountRow(other, other.id))).toBeUndefined();
  });
});

describe("the ignored-keys line", () => {
  it("names every key kiro-cli ignores, in its order, and is empty without any", () => {
    expect(ignoredText(status({ ignoredFields: ["autoApprove", "disabledTool"] }))).toBe(
      "Kiro ignores: autoApprove, disabledTool",
    );
    expect(ignoredText(status())).toBe("");
  });

  it("stays off the meta line, which ellipsises", () => {
    expect(renderMeta(server(), status({ ignoredFields: ["autoApprove"] }))).toBe(
      "no credentials · https://ex/mcp",
    );
  });
});
