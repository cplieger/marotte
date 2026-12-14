import { describe, it, expect, vi, beforeEach } from "vitest";
import { IN_DOUBT } from "../__test-helpers__/in-doubt.js";

import { resetActionFramework, headerValue } from "./__test-helpers__/action-test-setup.js";

vi.mock("../toast.js", () =>
  import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock()),
);

vi.mock("../api-client.js", () => ({
  apiBlobOrError: vi.fn(),
  apiGetOrError: vi.fn(),
  // Inert: present only so real-ESM linking succeeds.
  apiGet: undefined,
  // Inert: present only so real-ESM linking succeeds.
  apiGetTyped: undefined,
  API_TIMEOUT_MS: 30_000,
  withTimeout: (signal: AbortSignal | undefined) => signal ?? new AbortController().signal,
}));

vi.mock("../upload.js", () => ({
  uploadFiles: vi.fn(),
}));

import { getActionLog as recentLog } from "@cplieger/reactive/actions";
import * as toast from "../toast.js";
import { uploadFiles } from "../upload.js";

const mockFetch = vi.fn();

/** The Retry the nth error toast offered. */
function retryOf(n: number): { onClick: () => void } {
  const retry = vi.mocked(toast.error).mock.calls[n]?.[1] as { onClick: () => void } | undefined;
  expect(retry).toBeDefined();
  return retry!;
}

beforeEach(() => {
  resetActionFramework();
  mockFetch.mockReset();
  vi.stubGlobal("fetch", mockFetch);
});

describe("files.create_file", () => {
  it("POSTs touch action to /api/files/action", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    const { createFile } = await import("./files.js");
    await createFile.dispatch({ dir: "/src", name: "index.ts" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/files/action`);
    expect(opts.method).toBe("POST");
    expect(JSON.parse(opts.body as string)).toEqual({ action: "touch", path: "/src/index.ts" });
  });

  it("toasts error on failure", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "refused" }), { status: 403 }),
    );
    const { createFile } = await import("./files.js");
    await createFile.dispatch({ dir: "/", name: "x" });
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("create file"), undefined);
  });
});

// A second apply after a lost answer could make a second entry, so a create is resent only by the
// person's Retry, never automatically.
describe("a create lost to the network", () => {
  for (const which of ["createFile", "createFolder"] as const) {
    it(`${which} sends once and offers Retry, as the create may have run`, async () => {
      mockFetch
        .mockRejectedValueOnce(new TypeError("Failed to fetch"))
        .mockResolvedValueOnce(new Response(JSON.stringify({}), { status: 200 }));
      const actions = await import("./files.js");
      expect(await actions[which].dispatch({ dir: "/", name: "a" })).toBeNull();
      expect(mockFetch).toHaveBeenCalledTimes(1);
      expect(toast.error).toHaveBeenCalledWith(
        expect.stringContaining(IN_DOUBT),
        expect.objectContaining({ onClick: expect.any(Function) }),
      );
    });
  }
});

describe("a create on a name already taken", () => {
  for (const which of ["createFile", "createFolder"] as const) {
    it(`${which} answers taken on a 409 and created on a 200, toasting neither`, async () => {
      const actions = await import("./files.js");
      mockFetch.mockResolvedValueOnce(
        new Response('{"error":"x already exists","code":"name_taken"}', { status: 409 }),
      );
      expect(await actions[which].dispatch({ dir: "/", name: "x" })).toBe("taken");
      mockFetch.mockResolvedValueOnce(new Response("{}", { status: 200 }));
      expect(await actions[which].dispatch({ dir: "/", name: "x 2" })).toBe("created");
      expect(toast.error).not.toHaveBeenCalled();
    });

    // A Retry whose first attempt the server is still running gets the idempotency layer's 409:
    // the name may well be about to exist, so the create fails rather than moving to the next name.
    it(`${which} fails on the 409 of a Retry that found its first attempt still running`, async () => {
      const actions = await import("./files.js");
      mockFetch
        .mockRejectedValueOnce(new TypeError("Failed to fetch"))
        .mockResolvedValueOnce(
          new Response('{"error":"request already in progress"}', { status: 409 }),
        );
      expect(await actions[which].dispatch({ dir: "/", name: "x" })).toBeNull();
      retryOf(0).onClick();
      await vi.waitFor(() => expect(toast.error).toHaveBeenCalledTimes(2));
      expect(mockFetch).toHaveBeenCalledTimes(2);
      const error =
        which === "createFile" ? actions.CREATE_FILE_ERROR : actions.CREATE_FOLDER_ERROR;
      expect(vi.mocked(toast.error).mock.calls[1]![0]).toContain(error);
    });
  }
});

describe("files.create_folder", () => {
  it("POSTs mkdir action to /api/files/action", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    const { createFolder } = await import("./files.js");
    await createFolder.dispatch({ dir: "/project", name: "utils" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/files/action`);
    expect(JSON.parse(opts.body as string)).toEqual({ action: "mkdir", path: "/project/utils" });
  });
});

describe("files.rename", () => {
  it("POSTs rename action with original and new name", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    const { renameFile } = await import("./files.js");
    await renameFile.dispatch({ dir: "/src", original: "old.ts", newName: "new.ts" });
    const [url, opts] = mockFetch.mock.calls[0]!;
    expect(url).toBe(`${location.origin}/api/files/action`);
    expect(JSON.parse(opts.body as string)).toEqual({
      action: "rename",
      path: "/src/old.ts",
      name: "new.ts",
    });
  });

  it("includes Idempotency-Key header", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    const { renameFile } = await import("./files.js");
    await renameFile.dispatch({ dir: "/", original: "a", newName: "b" });
    expect(headerValue(mockFetch.mock.calls[0]![1], "idempotency-key")).toEqual(expect.any(String));
  });

  it("toasts error with truncated filename on failure", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "perm" }), { status: 403 }));
    const { renameFile } = await import("./files.js");
    await renameFile.dispatch({ dir: "/", original: "my-file.ts", newName: "x" });
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("my-file.ts"), undefined);
  });

  it("a refused rename's toast carries the server's sentence", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ error: "b.txt already exists", code: "name_taken" }), {
        status: 409,
      }),
    );
    const { renameFile } = await import("./files.js");
    await renameFile.dispatch({ dir: "/src", original: "a.txt", newName: "b.txt" });
    expect(toast.error).toHaveBeenCalledWith(
      'Could not rename "a.txt": b.txt already exists',
      undefined,
    );
  });

  it("falls back to the plain sentence with none, in marotte's in-doubt words", async () => {
    mockFetch.mockResolvedValue(new Response("", { status: 500 }));
    const { renameFile } = await import("./files.js");
    await renameFile.dispatch({ dir: "/src", original: "a.txt", newName: "b.txt" });
    expect(toast.error).toHaveBeenCalledWith(`Could not rename "a.txt": ${IN_DOUBT}`, undefined);
  });
});

describe("files.delete (batch)", () => {
  it("sends parallel delete requests for each file", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    const listEl = document.createElement("div");
    const { deleteFilesBatch } = await import("./files.js");
    await deleteFilesBatch.dispatch({ dir: "/src", names: ["a.ts", "b.ts"], listEl });
    expect(mockFetch).toHaveBeenCalledTimes(2);
    const bodies = mockFetch.mock.calls.map((c) => JSON.parse(c[1].body as string));
    expect(bodies).toContainEqual({ action: "delete", path: "/src/a.ts" });
    expect(bodies).toContainEqual({ action: "delete", path: "/src/b.ts" });
  });

  it("applies optimistic exit class and rolls back on failure", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "fail" }), { status: 500 }));
    const listEl = document.createElement("div");
    const row = document.createElement("div");
    row.dataset["name"] = "target.ts";
    listEl.appendChild(row);

    const { deleteFilesBatch } = await import("./files.js");
    await deleteFilesBatch.dispatch({ dir: "/", names: ["target.ts"], listEl });
    expect(row.classList.contains("fb-row-exiting")).toBe(false);
  });

  /** Answers each delete by its path: `failing` maps a path to its refusal, every other path deletes. */
  function answerDeletes(failing: Record<string, { status: number; error: string }>): void {
    mockFetch.mockImplementation((_url: string, init: RequestInit) => {
      const { path } = JSON.parse(init.body as string) as { path: string };
      const f = failing[path];
      return Promise.resolve(
        f === undefined
          ? new Response("{}", { status: 200 })
          : new Response(JSON.stringify({ error: f.error }), { status: f.status }),
      );
    });
  }

  it("deletes the rest when one fails, and names only the failed one with its own reason", async () => {
    answerDeletes({ "/w/b.txt": { status: 403, error: "b.txt is written through its editor" } });
    const { deleteFilesBatch } = await import("./files.js");
    await deleteFilesBatch.dispatch({
      dir: "/w",
      names: ["a.txt", "b.txt", "c.txt"],
      listEl: document.createElement("div"),
    });
    expect(mockFetch).toHaveBeenCalledTimes(3);
    const words = vi.mocked(toast.error).mock.calls[0]?.[0] ?? "";
    expect(words).toMatch(/1 of 3/);
    expect(words).toMatch(/b\.txt\W+b\.txt is written through its editor/);
    expect(words).not.toContain("a.txt");
    expect(words).not.toContain("c.txt");
  });

  it("gives each failed item its own reason", async () => {
    answerDeletes({
      "/w/b.txt": { status: 403, error: "first reason" },
      "/w/c.txt": { status: 500, error: "second reason" },
    });
    const { deleteFilesBatch } = await import("./files.js");
    await deleteFilesBatch.dispatch({
      dir: "/w",
      names: ["a.txt", "b.txt", "c.txt"],
      listEl: document.createElement("div"),
    });
    const words = vi.mocked(toast.error).mock.calls[0]?.[0] ?? "";
    expect(words).toMatch(/b\.txt\W+first reason/);
    expect(words).toMatch(/c\.txt\W+second reason/);
  });

  it("names the first five failures and counts the rest", async () => {
    const names = Array.from({ length: 8 }, (_, i) => `f${String(i)}.txt`);
    answerDeletes(
      Object.fromEntries(names.map((n) => [`/w/${n}`, { status: 403, error: `no ${n}` }])),
    );
    const { deleteFilesBatch } = await import("./files.js");
    await deleteFilesBatch.dispatch({ dir: "/w", names, listEl: document.createElement("div") });
    const words = vi.mocked(toast.error).mock.calls[0]?.[0] ?? "";
    expect(words).toMatch(/8 of 8/);
    expect(words).toContain("f4.txt: no f4.txt");
    expect(words).not.toContain("f5.txt");
    expect(words).toMatch(/and 3 more$/);
  });

  it("keeps at most six deletes in flight", async () => {
    let inFlight = 0;
    let most = 0;
    mockFetch.mockImplementation(async () => {
      inFlight++;
      most = Math.max(most, inFlight);
      await new Promise((r) => setTimeout(r, 1));
      inFlight--;
      return new Response("{}", { status: 200 });
    });
    const { deleteFilesBatch } = await import("./files.js");
    await deleteFilesBatch.dispatch({
      dir: "/w",
      names: Array.from({ length: 40 }, (_, i) => `f${String(i)}.txt`),
      listEl: document.createElement("div"),
    });
    expect(mockFetch).toHaveBeenCalledTimes(40);
    expect(most).toBe(6);
  });

  /** A fetch that settles only when `answer` is called or its signal aborts. */
  function holdDeletes(): { started: { path: string; answer: () => void }[] } {
    const started: { path: string; answer: () => void }[] = [];
    mockFetch.mockImplementation(
      (_url: string, init: RequestInit) =>
        new Promise<Response>((resolve, reject) => {
          const { path } = JSON.parse(init.body as string) as { path: string };
          init.signal?.addEventListener("abort", () => {
            reject(init.signal?.reason as Error);
          });
          started.push({
            path,
            answer: () => {
              resolve(new Response("{}", { status: 200 }));
            },
          });
        }),
    );
    return { started };
  }

  it("gives each delete its own deadline, so a late one is not cut by an early one's", async () => {
    const deadlines: AbortController[] = [];
    const timeout = vi.spyOn(AbortSignal, "timeout").mockImplementation(() => {
      const c = new AbortController();
      deadlines.push(c);
      return c.signal;
    });
    try {
      const { started } = holdDeletes();
      const { deleteFilesBatch } = await import("./files.js");
      const names = Array.from({ length: 7 }, (_, i) => `f${String(i)}.txt`);
      const done = deleteFilesBatch.dispatch({
        dir: "/w",
        names,
        listEl: document.createElement("div"),
      });
      await vi.waitFor(() => {
        expect(started).toHaveLength(6);
      });
      deadlines[0]?.abort(new DOMException("deadline", "TimeoutError"));
      await vi.waitFor(() => {
        expect(started).toHaveLength(7);
      });
      for (const s of started.slice(1)) {
        s.answer();
      }
      await done;
      expect(deadlines).toHaveLength(7);
      const words = vi.mocked(toast.error).mock.calls[0]?.[0] ?? "";
      expect(words).toMatch(/Could not delete 1 of 7 items: f0\.txt: Request timed out/);
    } finally {
      timeout.mockRestore();
    }
  });

  it("starts no more deletes once the batch is cancelled", async () => {
    const { started } = holdDeletes();
    const { deleteFilesBatch } = await import("./files.js");
    const names = Array.from({ length: 20 }, (_, i) => `f${String(i)}.txt`);
    const done = deleteFilesBatch.dispatch({
      dir: "/w",
      names,
      listEl: document.createElement("div"),
    });
    await vi.waitFor(() => {
      expect(started).toHaveLength(6);
    });
    deleteFilesBatch.cancel();
    expect(await done).toBeNull();
    expect(mockFetch).toHaveBeenCalledTimes(6);
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("is not retryable", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ error: "fail" }), { status: 500 }));
    const listEl = document.createElement("div");
    const { deleteFilesBatch } = await import("./files.js");
    await deleteFilesBatch.dispatch({ dir: "/", names: ["x"], listEl });
    const log = recentLog();
    expect(log[0]?.status).toBe("error");
  });
});

describe("files.upload", () => {
  it("calls uploadFiles and toasts success with count", async () => {
    vi.mocked(uploadFiles).mockImplementation(({ onComplete }) => {
      onComplete!(["a.ts", "b.ts"]);
    });
    const { upload } = await import("./files.js");
    const files = {
      length: 2,
      item: () => null,
      0: new File([""], "a.ts"),
      1: new File([""], "b.ts"),
    } as unknown as FileList;
    const r = await upload.dispatch({ files, targetDir: "/uploads" });
    expect(r).toEqual(["a.ts", "b.ts"]);
    expect(toast.success).toHaveBeenCalledWith("Uploaded 2 files");
  });

  it("toasts error on upload failure", async () => {
    vi.mocked(uploadFiles).mockImplementation(({ onError }) => {
      onError!("Network error", []);
    });
    const { upload } = await import("./files.js");
    const files = { length: 1, item: () => null, 0: new File([""], "x") } as unknown as FileList;
    const r = await upload.dispatch({ files, targetDir: "/" });
    expect(r).toBeNull();
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("Upload failed"), undefined);
  });

  it("carries the partial batch to the caller, which is not rolled back", async () => {
    vi.mocked(uploadFiles).mockImplementation(({ onError }) => {
      onError!("3 of 5 uploaded, then big.zip failed: upload too large", [
        "/uploads/a.txt",
        "/uploads/b.txt",
        "/uploads/c.txt",
      ]);
    });
    const { upload, partialUploadOf } = await import("./files.js");
    const files = { length: 5, item: () => null } as unknown as FileList;
    let seen: string[] = [];
    await upload.dispatch(
      { files, targetDir: "/uploads" },
      {
        onError: (err) => {
          seen = partialUploadOf(err.cause);
        },
      },
    );
    expect(seen).toEqual(["/uploads/a.txt", "/uploads/b.txt", "/uploads/c.txt"]);
    expect(toast.error).toHaveBeenCalledWith(
      expect.stringContaining("then big.zip failed"),
      undefined,
    );
  });
});

describe("partialUploadOf", () => {
  it("returns nothing for every other failure shape, so callers need no branch", async () => {
    const { partialUploadOf } = await import("./files.js");
    expect(partialUploadOf(undefined)).toEqual([]);
    expect(partialUploadOf(null)).toEqual([]);
    expect(partialUploadOf(new Error("boom"))).toEqual([]);
    expect(partialUploadOf({ uploaded: "not-a-list" })).toEqual([]);
    expect(partialUploadOf({ uploaded: ["a", 7, "b"] })).toEqual(["a", "b"]);
  });
});

// The server replays any answer it cached under a key (internal/server/idempotency.go idempotencyTTL),
// so a key must name one user gesture: a retry of that gesture reuses it, a repeat of it must not.
describe("idempotency keys name one gesture, not its arguments", () => {
  const ok = (): Response => new Response(JSON.stringify({}), { status: 200 });

  async function keysOf(dispatches: (() => Promise<unknown>)[]): Promise<(string | undefined)[]> {
    mockFetch.mockImplementation(() => Promise.resolve(ok()));
    for (const d of dispatches) {
      await d();
    }
    return mockFetch.mock.calls.map((c) => headerValue(c[1] as RequestInit, "idempotency-key"));
  }

  it("New file twice in one folder sends two keys, so the second create is not a replay", async () => {
    const { createFile } = await import("./files.js");
    const args = { dir: "/w", name: "new file" };
    const [first, second] = await keysOf([
      () => createFile.dispatch(args),
      () => createFile.dispatch(args),
    ]);
    expect(first).toEqual(expect.any(String));
    expect(second).toEqual(expect.any(String));
    expect(second).not.toBe(first);
  });

  it("New folder twice in one folder sends two keys", async () => {
    const { createFolder } = await import("./files.js");
    const args = { dir: "/w", name: "new folder" };
    const [first, second] = await keysOf([
      () => createFolder.dispatch(args),
      () => createFolder.dispatch(args),
    ]);
    expect(first).toEqual(expect.any(String));
    expect(second).not.toBe(first);
  });

  it("renaming A to B, back to A, then to B again sends a fresh key for the third rename", async () => {
    const { renameFile } = await import("./files.js");
    const ab = { dir: "/w", original: "a.txt", newName: "b.txt" };
    const ba = { dir: "/w", original: "b.txt", newName: "a.txt" };
    const keys = await keysOf([
      () => renameFile.dispatch(ab),
      () => renameFile.dispatch(ba),
      () => renameFile.dispatch(ab),
    ]);
    expect(keys[0]).toEqual(expect.any(String));
    expect(keys[2]).not.toBe(keys[0]);
  });

  it("the Retry of one create reuses its key, so the server can replay it", async () => {
    mockFetch.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValueOnce(ok());
    const { createFile } = await import("./files.js");
    await createFile.dispatch({ dir: "/w", name: "new file" });
    retryOf(0).onClick();
    await vi.waitFor(() => expect(mockFetch).toHaveBeenCalledTimes(2));
    const keys = mockFetch.mock.calls.map((c) =>
      headerValue(c[1] as RequestInit, "idempotency-key"),
    );
    expect(keys).toHaveLength(2);
    expect(keys[0]).toEqual(expect.any(String));
    expect(keys[1]).toBe(keys[0]);
  });
});

describe("files.delete dedupe key", () => {
  /** Dispatch a batch delete and report how many fetches ran (a deduped dispatch never fetches). */
  async function dispatchBoth(first: string[], second: string[]): Promise<number> {
    mockFetch.mockImplementation(
      () =>
        new Promise((resolve) => {
          setTimeout(() => {
            resolve(new Response(JSON.stringify({}), { status: 200 }));
          }, 0);
        }),
    );
    const { deleteFilesBatch } = await import("./files.js");
    const listEl = document.createElement("div");
    const a = deleteFilesBatch.dispatch({ dir: "/w", names: first, listEl });
    const b = deleteFilesBatch.dispatch({ dir: "/w", names: second, listEl });
    await Promise.all([a, b]);
    return mockFetch.mock.calls.length;
  }

  it("does not collapse the batch [\u201ca,b\u201d] into the batch [\u201ca\u201d,\u201cb\u201d]", async () => {
    // A ","-joined list cannot tell one comma-bearing name from two; the nested join can, so both
    // dispatches run (3 fetches: 1 + 2).
    const oldKey = (names: string[]): string => `files.delete:${names.slice().sort().join(",")}`;
    expect(oldKey(["a,b"])).toBe(oldKey(["a", "b"]));

    expect(await dispatchBoth(["a,b"], ["a", "b"])).toBe(3);
  });

  it("still dedupes an identical batch regardless of order", async () => {
    expect(await dispatchBoth(["a", "b"], ["b", "a"])).toBe(2);
  });
});
