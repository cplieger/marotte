import { describe, it, expect, vi, beforeEach } from "vitest";

import type * as ApiClient from "../api-client.js";
import type * as Toast from "../toast.js";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";

vi.mock("../toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("../__test-helpers__/toast-mock.js")).toastMock(),
}));

vi.mock("../api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiPostRawOrError: vi.fn(),
}));

import { apiPostRawOrError } from "../api-client.js";
import { previewMemoryImport } from "./memory.js";

beforeEach(() => {
  resetActionFramework();
  vi.mocked(apiPostRawOrError).mockReset();
});

describe("memory.import_preview", () => {
  it("posts the raw text and waits past the server's stall-extended call bound", async () => {
    vi.mocked(apiPostRawOrError).mockResolvedValue({
      ok: true,
      status: 200,
      data: { added: [] },
      headers: new Headers(),
    });
    const res = await previewMemoryImport.dispatch({ content: '{"a":1}' });
    expect(res).toEqual({ added: [] });
    const call = vi.mocked(apiPostRawOrError).mock.calls[0];
    expect(call?.slice(0, 3)).toEqual([
      "/api/memory/import-preview",
      '{"a":1}',
      "text/plain; charset=utf-8",
    ]);
    // memoryCallTimeout (45 s) plus the bridge's stallExtendCeiling (120 s).
    expect(call?.[4]).toBeGreaterThan(165_000);
  });

  it("resolves null on the server's refusal", async () => {
    vi.mocked(apiPostRawOrError).mockResolvedValue({
      ok: false,
      status: 400,
      error: "import has more than 5000 lines.",
    });
    expect(await previewMemoryImport.dispatch({ content: "{}" })).toBeNull();
  });
});
