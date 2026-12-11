import { describe, it, expect, vi, beforeEach } from "vitest";
import type * as Toast from "../toast.js";
import * as toast from "../toast.js";

import { resetActionFramework, headerValue } from "./__test-helpers__/action-test-setup.js";

vi.mock("../toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("../__test-helpers__/toast-mock.js")).toastMock(),
}));

const mockFetch = vi.fn();

beforeEach(() => {
  resetActionFramework();
  mockFetch.mockReset();
  vi.stubGlobal("fetch", mockFetch);
});

describe("docs.delete", () => {
  it("POSTs the row's path to the docs delete endpoint", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    const { deleteDoc } = await import("./docs.js");
    await deleteDoc.dispatch({ path: "/w/.kiro/steering/a.md", name: "a.md" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/workspace/kiro-docs/delete`);
    expect(JSON.parse(opts.body as string)).toEqual({ path: "/w/.kiro/steering/a.md" });
  });

  // A second apply finds nothing to delete, so a copy lost to the network is resent under its key.
  it("replays a delete under its key after a network error", async () => {
    mockFetch
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockResolvedValueOnce(new Response(JSON.stringify({}), { status: 200 }));
    const { deleteDoc } = await import("./docs.js");
    const o = await deleteDoc.dispatch({ path: "/w/.kiro/steering/a.md", name: "a.md" }).outcome;
    expect(o.status).toBe("success");
    const keys = mockFetch.mock.calls.map((c) =>
      headerValue(c[1] as RequestInit, "idempotency-key"),
    );
    expect(keys).toHaveLength(2);
    expect(keys[1]).toBe(keys[0]);
    expect(toast.error).not.toHaveBeenCalled();
  });

  // A delete, a recreate and a second delete of one path within the server's replay window
  // (idempotency.go idempotencyTTL) must reach the handler twice, so each gesture carries its own key.
  it("deleting a recreated doc sends a fresh key, so the second delete is not a replay", async () => {
    mockFetch.mockImplementation(() =>
      Promise.resolve(new Response(JSON.stringify({}), { status: 200 })),
    );
    const { deleteDoc } = await import("./docs.js");
    const args = { path: "/w/.kiro/steering/a.md", name: "a.md" };
    await deleteDoc.dispatch(args);
    await deleteDoc.dispatch(args);
    const keys = mockFetch.mock.calls.map((c) =>
      headerValue(c[1] as RequestInit, "idempotency-key"),
    );
    expect(keys[0]).toEqual(expect.any(String));
    expect(keys[1]).toEqual(expect.any(String));
    expect(keys[1]).not.toBe(keys[0]);
  });
});
