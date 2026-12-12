import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("../toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...(await import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock())),
}));

import { getActionLog, type Action } from "@cplieger/reactive/actions";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import { connectPAT, detectForge } from "./forge.js";
import { importServers, relayOAuthCallback, saveServer, setClientSecret } from "./mcp.js";
import { createKey } from "./ssh.js";

const NEEDLE = "s3cr3t-needle-value";

// Every action whose arguments carry a credential. One that drops `sensitive: true` keeps the needle in the log.
const CREDENTIAL_ACTIONS: readonly [Action<never, unknown>, unknown][] = [
  [
    setClientSecret as Action<never, unknown>,
    { server: "s", url: "https://a.example", clientId: "c", secret: NEEDLE },
  ],
  [
    relayOAuthCallback as Action<never, unknown>,
    { server: "s", redirect_url: `http://localhost/cb?code=${NEEDLE}` },
  ],
  [
    saveServer as Action<never, unknown>,
    { id: "", body: { env: [{ name: "TOKEN", value: NEEDLE }] } },
  ],
  [importServers as Action<never, unknown>, { mcpServers: { s: { env: { TOKEN: NEEDLE } } } }],
  [
    connectPAT as Action<never, unknown>,
    { kind: "github", host: "github.com", token: NEEDLE, options: {} },
  ],
  [detectForge as Action<never, unknown>, { host: "github.com", token: NEEDLE, options: {} }],
  [createKey as Action<never, unknown>, { name: "k", privateKey: NEEDLE }],
];

const mockFetch = vi.fn();

beforeEach(() => {
  resetActionFramework();
  mockFetch.mockReset();
  vi.stubGlobal("fetch", mockFetch);
});

describe("credential-bearing actions", () => {
  for (const [action, args] of CREDENTIAL_ACTIONS) {
    it(`${action.name} keeps no argument in the action log, on success or refusal`, async () => {
      for (const status of [200, 400]) {
        mockFetch.mockResolvedValueOnce(
          new Response(JSON.stringify({ error: `refused ${NEEDLE}` }), {
            status,
            headers: { "Content-Type": "application/json" },
          }),
        );
        await action.dispatch(args as never).outcome;
      }
      const entries = getActionLog().filter((e) => e.name === action.name);
      expect(entries.length).toBeGreaterThan(0);
      expect(JSON.stringify(entries)).not.toContain(NEEDLE);
    });
  }
});
