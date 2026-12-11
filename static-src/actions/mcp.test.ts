import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("../toast.js", () =>
  import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock()),
);

vi.mock("../api-client.js", () => ({
  apiGetOrError: vi.fn(),
  API_TIMEOUT_MS: 30_000,
  withTimeout: (signal: AbortSignal | undefined) => signal ?? new AbortController().signal,
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  CancellableSlot: class {
    start() {
      return new AbortController().signal;
    }
    // eslint-disable-next-line @typescript-eslint/no-empty-function
    abort() {}
  },
  apiGetTyped: vi.fn().mockResolvedValue(null),
}));

vi.mock("../mcp-state.js", () => ({
  updateConfiguredEntry: vi.fn(),
  removeConfiguredEntry: vi.fn(),
  insertConfiguredEntry: vi.fn(),
  mcpState: { refetchServers: vi.fn() },
}));

import {
  mcpState,
  updateConfiguredEntry,
  removeConfiguredEntry,
  insertConfiguredEntry,
} from "../mcp-state.js";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import {
  toggleServer,
  deleteServer,
  importServers,
  summariseImport,
  decodeImportResult,
  removeIdentityProvider,
} from "./mcp.js";
import type { ImportServersResult } from "./mcp.js";
import type { Server } from "../mcp-state.js";

const mockFetch = vi.fn();
const mockUpdate = vi.mocked(updateConfiguredEntry);
const mockRemove = vi.mocked(removeConfiguredEntry);
const mockInsert = vi.mocked(insertConfiguredEntry);
const mockRefetch = vi.mocked(mcpState.refetchServers);

function makeServer(id: string, enabled = true): Server {
  return { id, name: `srv-${id}`, transport: "stdio", enabled, created_at: 1000, updated_at: 1000 };
}

beforeEach(() => {
  resetActionFramework();
  mockFetch.mockReset();
  mockRefetch.mockClear();
  vi.stubGlobal("fetch", mockFetch);
});

// A 500 may have changed the list, so the screen keeps no guess: it reads the server's list again.
describe("a toggle or a removal whose answer may have run", () => {
  const serverError = () =>
    Promise.resolve(new Response(JSON.stringify({ error: "save failed" }), { status: 500 }));

  it("reads the list again after a toggle", async () => {
    mockUpdate.mockReturnValue(makeServer("a", true));
    mockFetch.mockImplementation(serverError);
    const o = await toggleServer.dispatch({ id: "a", enabled: false }).outcome;
    expect(o.status === "error" && o.error.mayHaveRun).toBe(true);
    expect(mockRefetch).toHaveBeenCalledOnce();
  });

  it("reads the list again after a removal", async () => {
    mockRemove.mockReturnValue([makeServer("b"), 1]);
    mockFetch.mockImplementation(serverError);
    const o = await deleteServer.dispatch({ id: "b" }).outcome;
    expect(o.status === "error" && o.error.mayHaveRun).toBe(true);
    expect(mockRefetch).toHaveBeenCalledOnce();
  });

  it("does not read it again after a refusal, which rolls back", async () => {
    mockUpdate.mockReturnValue(makeServer("a", true));
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "no" }), { status: 409 }));
    await toggleServer.dispatch({ id: "a", enabled: false }).outcome;
    expect(mockRefetch).not.toHaveBeenCalled();
  });
});

describe("toggleServer optimistic + rollback", () => {
  it("calls updateConfiguredEntry optimistically", async () => {
    mockUpdate.mockReturnValue(makeServer("a", true));
    mockFetch.mockResolvedValue(new Response("{}", { status: 200 }));
    await toggleServer.dispatch({ id: "a", enabled: false });
    expect(mockUpdate).toHaveBeenCalledWith("a", { enabled: false });
  });

  it("restores previous enabled state on a refusal", async () => {
    const prev = makeServer("a", true);
    mockUpdate.mockReturnValue(prev);
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "fail" }), { status: 409 }));
    await toggleServer.dispatch({ id: "a", enabled: false });
    expect(mockUpdate).toHaveBeenCalledTimes(2);
    expect(mockUpdate).toHaveBeenLastCalledWith("a", { enabled: true });
  });

  it("toggles disabled server to enabled", async () => {
    mockUpdate.mockReturnValue(makeServer("c", false));
    mockFetch.mockResolvedValue(new Response("{}", { status: 200 }));
    await toggleServer.dispatch({ id: "c", enabled: true });
    expect(mockUpdate).toHaveBeenCalledWith("c", { enabled: true });
  });

  it("rolls back enable on a refusal", async () => {
    const prev = makeServer("c", false);
    mockUpdate.mockReturnValue(prev);
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "fail" }), { status: 409 }));
    await toggleServer.dispatch({ id: "c", enabled: true });
    expect(mockUpdate).toHaveBeenLastCalledWith("c", { enabled: false });
  });
});

describe("deleteServer optimistic + rollback", () => {
  it("calls removeConfiguredEntry optimistically", async () => {
    const entry = makeServer("b");
    mockRemove.mockReturnValue([entry, 1]);
    mockFetch.mockResolvedValue(new Response(null, { status: 204 }));
    await deleteServer.dispatch({ id: "b" });
    expect(mockRemove).toHaveBeenCalledWith("b");
  });

  it("reinserts entry at original index on a refusal", async () => {
    const entry = makeServer("b");
    mockRemove.mockReturnValue([entry, 1]);
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "fail" }), { status: 409 }));
    await deleteServer.dispatch({ id: "b" });
    expect(mockInsert).toHaveBeenCalledWith(entry, 1);
  });
});

describe("importServers", () => {
  it("posts the pasted block unchanged to the import route", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ results: [{ name: "github", outcome: "created" }] }), {
        status: 200,
      }),
    );
    const block = { mcpServers: { github: { command: "npx", args: ["-y", "pkg"] } } };
    await importServers.dispatch(block);

    expect(mockFetch).toHaveBeenCalledTimes(1);
    const [url, init] = mockFetch.mock.calls[0] as [string, RequestInit];
    expect(url).toBe(`${location.origin}/api/mcp/import`);
    expect(init.method).toBe("POST");
    // Unchanged: the server owns the translation.
    expect(JSON.parse(init.body as string)).toEqual(block);
  });

  it("reports the outcome instead of failing on an already-configured server", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ results: [{ name: "github", outcome: "unchanged" }] }), {
        status: 200,
      }),
    );
    const o = await importServers.dispatch({ mcpServers: {} }).outcome;
    expect(o.status).toBe("success");
  });
});

describe("decodeImportResult", () => {
  it("keeps each well-formed note in order and drops the rest", () => {
    const got = decodeImportResult({
      results: [{ name: "x", outcome: "created" }, { outcome: "rewritten" }],
      notes: [
        { server: "x", key: "cwd", text: "Not stored." },
        { key: 3, text: "bad key" },
        "a bare string",
        { server: "", key: "$schema", text: "Not stored." },
      ],
    });
    expect(got).toEqual({
      results: [{ outcome: "created" }],
      notes: [
        { server: "x", key: "cwd", text: "Not stored." },
        { key: "$schema", text: "Not stored." },
      ],
    });
  });

  it("reads a body with neither list as empty", () => {
    expect(decodeImportResult(null)).toEqual({ results: [], notes: [] });
  });
});

describe("summariseImport", () => {
  const cases: { label: string; input: ImportServersResult | null; want: string }[] = [
    {
      label: "one created",
      input: { results: [{ outcome: "created" }], notes: [] },
      want: "Connected 1 integration.",
    },
    {
      label: "several created",
      input: {
        results: [{ outcome: "created" }, { outcome: "created" }],
        notes: [],
      },
      want: "Connected 2 integrations.",
    },
    {
      label: "a re-paste says so rather than claiming a rewrite",
      input: { results: [{ outcome: "unchanged" }], notes: [] },
      want: "1 already configured.",
    },
    {
      label: "mixed",
      input: {
        results: [{ outcome: "created" }, { outcome: "unchanged" }],
        notes: [],
      },
      want: "Connected 1 integration. 1 already configured.",
    },
    {
      label: "one note is counted, since the box lists it",
      input: { results: [{ outcome: "created" }], notes: [{ key: "cwd", text: "Not stored." }] },
      want: "Connected 1 integration. 1 key was not taken as pasted.",
    },
    {
      label: "several notes are counted",
      input: {
        results: [{ outcome: "created" }],
        notes: [
          { key: "a", text: "x" },
          { key: "b", text: "y" },
          { key: "c", text: "z" },
        ],
      },
      want: "Connected 1 integration. 3 keys were not taken as pasted.",
    },
    { label: "nothing", input: { results: [], notes: [] }, want: "Nothing to connect." },
    { label: "null result", input: null, want: "Nothing to connect." },
  ];

  for (const { label, input, want } of cases) {
    it(label, () => {
      expect(summariseImport(input)).toBe(want);
    });
  }
});

// internal/mcp writeErr: a provider change refused before it was written ran nothing.
describe("removeIdentityProvider on a sign-in it could not reset", () => {
  it("fails once, with the server's sentence and no may-have-run words", async () => {
    const sentence =
      "the previous organization sign-in could not be deleted, so the provider was not changed";
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: sentence, code: "sign_in_not_reset" }), { status: 500 }),
    );
    const o = await removeIdentityProvider.dispatch().outcome;
    expect(mockFetch).toHaveBeenCalledTimes(1);
    expect(o).toMatchObject({ status: "error", error: { message: sentence } });
    expect(o.status === "error" && o.error.mayHaveRun).not.toBe(true);
  });
});
