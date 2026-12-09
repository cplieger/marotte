import { describe, it, expect, beforeEach, vi } from "vitest";
import { effect } from "@cplieger/reactive";
import {
  adaptStatus,
  servers,
  insertConfiguredEntry,
  removeConfiguredEntry,
  mcpState,
  standingFor,
  unreadableEntries,
  kasUnreadable,
  updateConfiguredEntry,
} from "./mcp-state.js";
import type { Server } from "./mcp-state.js";
import { refreshConfigStanding } from "./config-standing.js";

// Only the network edge is mocked: the decoder is real, so the fixture decodes as a GET /api/mcp body, and a body it
// refuses answers null as apiGetTyped does.
const wire = vi.hoisted(() => ({ body: {} as unknown }));
vi.mock(import("./api-client.js"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    apiGetTyped: <T>(_path: string, decode: (v: unknown) => T) => {
      try {
        return Promise.resolve(decode(wire.body));
      } catch {
        return Promise.resolve(null);
      }
    },
  } as unknown as typeof actual;
});

describe("the server list decoder", () => {
  it("keeps a record's wait_for_ready and timeout_ms", async () => {
    wire.body = {
      servers: [
        {
          id: "srv-w",
          name: "slow",
          transport: "stdio",
          enabled: true,
          created_at: 1,
          updated_at: 2,
          command: "uvx",
          wait_for_ready: true,
          timeout_ms: 120000,
        },
      ],
    };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(servers.get("srv-w")).toBeDefined();
    });
    expect(servers.get("srv-w")?.wait_for_ready).toBe(true);
    expect(servers.get("srv-w")?.timeout_ms).toBe(120000);
  });

  it("keeps a record's version_negotiation", async () => {
    wire.body = {
      servers: [
        {
          id: "srv-vn",
          name: "older",
          transport: "stdio",
          enabled: true,
          created_at: 1,
          updated_at: 2,
          command: "npx",
          version_negotiation: "legacy",
        },
      ],
    };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(servers.get("srv-vn")).toBeDefined();
    });
    expect(servers.get("srv-vn")?.version_negotiation).toBe("legacy");
  });

  it("keeps a record's oauth metadata URL, redirect, issuer and mode", async () => {
    // The raw-JSON box shows the decoded record, so a dropped field would also be cleared by a raw-edit save.
    wire.body = {
      servers: [
        {
          id: "srv-o",
          name: "cimd",
          transport: "http",
          enabled: true,
          created_at: 1,
          updated_at: 2,
          url: "https://mcp.example/mcp",
          oauth_client_metadata_url: "https://example.com/c.json",
          oauth_redirect_uri: ":7778",
          oauth_mode: "auto",
        },
        {
          id: "srv-c",
          name: "machine",
          transport: "http",
          enabled: true,
          created_at: 1,
          updated_at: 2,
          url: "https://mcp.example/mcp",
          oauth_client_id: "cid-1",
          oauth_issuer: "https://auth.example.com",
          oauth_mode: "client-credentials",
        },
      ],
    };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(servers.get("srv-o")).toBeDefined();
    });
    expect(servers.get("srv-o")?.oauth_client_metadata_url).toBe("https://example.com/c.json");
    expect(servers.get("srv-o")?.oauth_redirect_uri).toBe(":7778");
    expect(servers.get("srv-o")?.oauth_mode).toBe("auto");
    expect(servers.get("srv-c")?.oauth_issuer).toBe("https://auth.example.com");
    expect(servers.get("srv-c")?.oauth_mode).toBe("client-credentials");
  });

  it("keeps a record's oauth scopes", async () => {
    // formCarry carries the decoded list across a form save, so a dropped field would be cleared there.
    wire.body = {
      servers: [
        {
          id: "srv-s",
          name: "graph",
          transport: "http",
          enabled: true,
          created_at: 1,
          updated_at: 2,
          url: "https://mcp.example/mcp",
          oauth_scopes: ["read", "write"],
        },
      ],
    };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(servers.get("srv-s")).toBeDefined();
    });
    expect(servers.get("srv-s")?.oauth_scopes).toEqual(["read", "write"]);
  });

  it("keeps a record's unresolved_refs", async () => {
    wire.body = {
      servers: [
        {
          id: "srv-r",
          name: "gh",
          transport: "stdio",
          enabled: true,
          created_at: 1,
          updated_at: 2,
          command: "npx",
          unresolved_refs: [
            { name: "GITHUB_TOKEN", cause: "withheld" },
            { name: "env:X", cause: "unsupported" },
          ],
        },
      ],
    };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(servers.get("srv-r")).toBeDefined();
    });
    expect(servers.get("srv-r")?.unresolved_refs).toEqual([
      { name: "GITHUB_TOKEN", cause: "withheld" },
      { name: "env:X", cause: "unsupported" },
    ]);
  });

  it("refuses a reference with a cause it does not know", async () => {
    const rec = (cause: string) => ({
      servers: [
        {
          id: "srv-c",
          name: "c",
          transport: "stdio",
          enabled: true,
          created_at: 1,
          updated_at: 2,
          unresolved_refs: [{ name: "X", cause }],
        },
      ],
    });
    wire.body = rec("unset");
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(servers.get("srv-c")).toBeDefined();
    });
    wire.body = rec("expired");
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(servers.get("srv-c")).toBeUndefined();
    });
  });

  it("carries kiro-cli's file refusal, and none when the body omits it", async () => {
    wire.body = { servers: [], kas_unreadable: "it is saved as UTF-16; re-save it as UTF-8" };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(kasUnreadable.value).toBe("it is saved as UTF-16; re-save it as UTF-8");
    });
    wire.body = { servers: [] };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(kasUnreadable.value).toBe("");
    });
  });

  it("carries the count of unreadable record entries, and none when the body omits it", async () => {
    wire.body = { servers: [], unreadable: 2 };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(unreadableEntries.value).toBe(2);
    });
    wire.body = { servers: [] };
    mcpState.refetchServers();
    await vi.waitFor(() => {
      expect(unreadableEntries.value).toBe(0);
    });
  });
});

describe("adaptStatus", () => {
  const cases = [
    {
      // A false flag is absent, so a row with no client-secret story reads as before.
      name: "a refused OAuth client and a stored secret carry their flags",
      input: {
        name: "slack",
        state: "failed",
        error: "refused",
        client_secret_required: true,
        client_secret_stored: true,
      },
      expected: {
        name: "slack",
        origin: "user",
        state: "failed",
        error: "refused",
        clientSecretRequired: true,
        clientSecretStored: true,
      },
    },
    {
      name: "false client-secret flags are dropped",
      input: {
        name: "slack",
        state: "connected",
        client_secret_required: false,
        client_secret_stored: false,
      },
      expected: { name: "slack", origin: "user", state: "connected" },
    },
    {
      name: "connected state preserves name",
      input: { name: "github", state: "connected" },
      expected: { name: "github", origin: "user", state: "connected" },
    },
    {
      // A waiting server carries no link: no consent page a passive status names can complete.
      name: "needs_auth drops any oauth_url",
      input: { name: "linear", state: "needs_auth", oauth_url: "https://auth.example.com" },
      expected: { name: "linear", origin: "user", state: "needs_auth" },
    },
    {
      name: "signing_in with oauth_url preserves url",
      input: { name: "linear", state: "signing_in", oauth_url: "https://auth.example.com" },
      expected: {
        name: "linear",
        origin: "user",
        state: "signing_in",
        oauth_url: "https://auth.example.com",
        relayed: false,
      },
    },
    {
      name: "signing_in without oauth_url defaults to empty string",
      input: { name: "sentry", state: "signing_in" },
      expected: {
        name: "sentry",
        origin: "user",
        state: "signing_in",
        oauth_url: "",
        relayed: false,
      },
    },
    {
      name: "signing_in carries a delivered relay through",
      input: { name: "sentry", state: "signing_in", oauth_url: "https://a.example", relayed: true },
      expected: {
        name: "sentry",
        origin: "user",
        state: "signing_in",
        oauth_url: "https://a.example",
        relayed: true,
      },
    },
    {
      name: "failed with error preserves error",
      input: { name: "pg", state: "failed", error: "connection refused" },
      expected: { name: "pg", origin: "user", state: "failed", error: "connection refused" },
    },
    {
      name: "failed without error defaults to empty string",
      input: { name: "redis", state: "failed" },
      expected: { name: "redis", origin: "user", state: "failed", error: "" },
    },
    {
      name: "idle state",
      input: { name: "slack", state: "idle" },
      expected: { name: "slack", origin: "user", state: "idle" },
    },
    {
      name: "unknown state falls through to idle",
      input: { name: "custom", state: "reconnecting" },
      expected: { name: "custom", origin: "user", state: "idle" },
    },
    {
      name: "empty name preserved as-is",
      input: { name: "", state: "connected" },
      expected: { name: "", origin: "user", state: "connected" },
    },
    // Sent only for a server marotte did not configure; "off" and "no chat is running" are different rows.
    {
      name: "disabled state is a state of its own, not idle",
      input: { name: "off-server", state: "disabled", origin: "power" },
      expected: { name: "off-server", origin: "power", state: "disabled" },
    },
    // The origin drives edit affordances, so each value is pinned.
    {
      name: "a power's origin is carried through",
      input: { name: "from-power", state: "connected", origin: "power" },
      expected: { name: "from-power", origin: "power", state: "connected" },
    },
    {
      name: "an unattributable origin is carried through",
      input: { name: "mystery", state: "connected", origin: "unknown" },
      expected: { name: "mystery", origin: "unknown", state: "connected" },
    },
    // Both fall back to "user", keeping the status on the config row it names.
    {
      name: "an absent origin falls back to user",
      input: { name: "old-server", state: "connected" },
      expected: { name: "old-server", origin: "user", state: "connected" },
    },
    {
      name: "an unrecognised origin falls back to user",
      input: { name: "weird", state: "connected", origin: "sideloaded" },
      expected: { name: "weird", origin: "user", state: "connected" },
    },
    {
      name: "a workspace origin carries the root that defines it",
      input: {
        name: "ws",
        state: "connected",
        origin: "workspace",
        origin_root: "/workspace/app",
      },
      expected: {
        name: "ws",
        origin: "workspace",
        originRoot: "/workspace/app",
        state: "connected",
      },
    },
    {
      name: "a bundled origin is carried through",
      input: { name: "kiro-docs", state: "connected", origin: "bundled" },
      expected: { name: "kiro-docs", origin: "bundled", state: "connected" },
    },
    {
      name: "a power origin carries the Power's name",
      input: { name: "aws", state: "connected", origin: "power", origin_power: "aws-infra" },
      expected: { name: "aws", origin: "power", originPower: "aws-infra", state: "connected" },
    },
    {
      name: "a server waiting on the organization sign-in keeps its state and kiro-cli's reason",
      input: {
        name: "corp",
        state: "needs_org_sign_in",
        origin: "user",
        error: "Sign in to your organization to use this server.",
        enterprise: { reason: "idp-sign-in-required" },
      },
      expected: {
        name: "corp",
        origin: "user",
        enterprise: { reason: "idp-sign-in-required" },
        state: "needs_org_sign_in",
      },
    },
    {
      name: "the keys kiro-cli ignores ride every state",
      input: { name: "x", state: "failed", error: "boom", ignored_fields: ["autoApprove", "cwd"] },
      expected: {
        name: "x",
        origin: "user",
        ignoredFields: ["autoApprove", "cwd"],
        state: "failed",
        error: "boom",
      },
    },
    {
      name: "an empty ignored list is no list",
      input: { name: "x", state: "connected", ignored_fields: [] },
      expected: { name: "x", origin: "user", state: "connected" },
    },
    {
      name: "a shadowing server says so",
      input: { name: "mine", state: "connected", origin: "workspace", shadows: true },
      expected: { name: "mine", origin: "workspace", shadows: true, state: "connected" },
    },
  ] as const;

  for (const { name, input, expected } of cases) {
    it(name, () => {
      expect(adaptStatus(input as Parameters<typeof adaptStatus>[0])).toEqual(expected);
    });
  }
});

// A module singleton, reset per test; these exercise the real splice/fallback/dedup logic.
describe("configured-server mutation helpers", () => {
  beforeEach(() => {
    servers.clear();
  });

  function makeServer(id: string, name = `srv-${id}`): Server {
    return {
      id,
      name,
      transport: "stdio",
      enabled: true,
      created_at: 1000,
      updated_at: 1000,
    };
  }

  const orderedIds = (): string[] => servers.items().map((s) => s.id);

  it("insertConfiguredEntry inserts at the given index", () => {
    const a = makeServer("a");
    const b = makeServer("b");
    const c = makeServer("c");
    servers.setAll([a, c]);
    insertConfiguredEntry(b, 1);
    expect(orderedIds()).toEqual(["a", "b", "c"]);
  });

  it("insertConfiguredEntry falls back to id ordering when atIndex is out of range / omitted", () => {
    const a = makeServer("a");
    const b = makeServer("b");
    const c = makeServer("c");

    // Omitted: id position (b sorts between a and c).
    servers.setAll([a, c]);
    insertConfiguredEntry(b);
    expect(orderedIds()).toEqual(["a", "b", "c"]);

    // atIndex past the end falls back to id ordering.
    servers.clear();
    servers.setAll([a, c]);
    insertConfiguredEntry(b, 99);
    expect(orderedIds()).toEqual(["a", "b", "c"]);

    // Negative atIndex falls back to id ordering.
    servers.clear();
    servers.setAll([a, c]);
    insertConfiguredEntry(b, -1);
    expect(orderedIds()).toEqual(["a", "b", "c"]);
  });

  it("insertConfiguredEntry is idempotent when the id already exists", () => {
    const a = makeServer("a");
    const b = makeServer("b");
    const c = makeServer("c");
    servers.setAll([a, b, c]);

    // Same id, different name, and a hint that would otherwise move it.
    insertConfiguredEntry(makeServer("b", "CHANGED"), 0);

    // has(id) early-return: order and stored value unchanged.
    expect(orderedIds()).toEqual(["a", "b", "c"]);
    expect(servers.size).toBe(3);
    expect(servers.get("b")).toEqual(b);
  });

  it("insert preserves per-entity signal identity + does not re-fire unchanged rows", () => {
    const a = makeServer("a");
    const b = makeServer("b");
    servers.setAll([a]);

    const sigA = servers.signalFor("a");
    if (sigA === undefined) {
      throw new Error("signalFor('a') missing after setAll");
    }

    let aRuns = 0;
    const dispose = effect(() => {
      void sigA.value;
      aRuns++;
    });
    expect(aRuns).toBe(1); // Initial run.

    // Only the order changes; setAll writes a's value back as the same reference, so its per-entity signal does not fire.
    insertConfiguredEntry(b, 0);

    expect(aRuns).toBe(1); // a's effect did not re-fire.
    expect(orderedIds()).toEqual(["b", "a"]); // Structure did change.
    expect(servers.signalFor("a")).toBe(sigA); // Same signal object, reused.

    dispose();
  });

  it("removeConfiguredEntry returns [entry, index]; reinserting at that index restores order", () => {
    const a = makeServer("a");
    const b = makeServer("b");
    const c = makeServer("c");
    servers.setAll([a, b, c]);

    const removed = removeConfiguredEntry("b");
    expect(removed).toEqual([b, 1]);
    expect(orderedIds()).toEqual(["a", "c"]);

    if (removed === undefined) {
      throw new Error("expected removed tuple");
    }
    insertConfiguredEntry(removed[0], removed[1]);
    expect(orderedIds()).toEqual(["a", "b", "c"]);

    expect(removeConfiguredEntry("missing")).toBeUndefined();
  });

  it("updateConfiguredEntry patches in place and returns the previous snapshot", () => {
    const a = makeServer("a");
    servers.setAll([a]);

    const prev = updateConfiguredEntry("a", { enabled: false });
    expect(prev).toEqual(a);
    expect(servers.get("a")).toEqual({ ...a, enabled: false });
    expect(updateConfiguredEntry("missing", { enabled: false })).toBeUndefined();
  });
});

describe("disabled by layer", () => {
  it("reports kiro-cli's standing for a server another layer switched off, and follows the next read", async () => {
    const seen: (string | undefined)[] = [];
    const stop = effect(() => {
      seen.push(standingFor("off-server")?.kind);
    });
    wire.body = {
      standing: [
        {
          type: "mcp-server",
          key: "off-server",
          kind: "disabled",
          decided_by: "workspace",
          decided_by_name: "Workspace",
          setting: "krn:::setting/mcp-server/off-server/enabled",
        },
        // A file item with the same key is a Docs row's, never a server's.
        {
          type: "agent",
          key: "on-server",
          kind: "displaced",
          decided_by: "user-local",
          decided_by_name: "Local Settings (~/.kiro)",
        },
      ],
      load_errors: {},
    };
    refreshConfigStanding();
    await vi.waitFor(() => {
      expect(standingFor("off-server")?.decided_by_name).toBe("Workspace");
    });
    expect(standingFor("on-server")).toBeUndefined();
    expect(seen.at(-1)).toBe("disabled");

    wire.body = { standing: [], load_errors: {} };
    refreshConfigStanding();
    await vi.waitFor(() => {
      expect(standingFor("off-server")).toBeUndefined();
    });
    expect(seen.at(-1)).toBeUndefined();
    stop();
  });
});
