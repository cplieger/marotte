// A page whose server process changed under it: an /api answer names the process in
// `Marotte-Epoch`, and one naming another process than the page's first stops reads and takes the
// build-change path to a reload, which no later answer ends.

import { describe, it, expect, vi, beforeAll, beforeEach, afterEach } from "vitest";

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  error: vi.fn(),
}));

import { signal } from "@cplieger/reactive";
import { initActions } from "./actions/boot.js";
import { apiAction } from "./actions/index.js";
import { downloadFiles } from "./actions/files.js";
import { cloneRepo } from "./actions/forge.js";
import { previewMemoryImport } from "./actions/memory.js";
import { copyClipboard } from "./actions/messages.js";
import { grantPreview } from "./actions/preview.js";
import { ensureTool } from "./actions/tools.js";
import { apiBlobOrError, apiGet, apiGetOrError, apiPost, apiPostRawOrError } from "./api-client.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import {
  connectTo,
  ensurePageLine,
  nextTask,
  pageLineText,
} from "./__test-helpers__/build-skew.js";
import { restartAsked } from "./server-epoch.js";
import { error as toastError } from "./toast.js";
import { send } from "./transport.js";
import { holdUnsaved, _resetForTest as resetUnsaved } from "./unsaved.js";

const EPOCH_A = "0123456789abcdef";
const EPOCH_B = "fedcba9876543210";
const OTHER_BUILD = "ffffffffffffffff";
const RESTARTED = "marotte restarted. Reload to keep working.";
const RESTARTED_SAVE_FIRST = "marotte restarted. Save your changes, then reload.";
const UPDATED = "marotte was updated. Reload to keep working.";

const readSettled = vi.fn();
const readRows = apiAction<undefined, unknown>({
  name: "build-check-restart-test.read_rows",
  effect: "read",
  request: () => ({ method: "GET", path: "/api/rows" }),
  onSuccess: readSettled,
  onError: readSettled,
});
const saveRow = apiAction<undefined, unknown>({
  name: "build-check-restart-test.save_row",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/rows", body: {} }),
});

/** The process answering, as its `Marotte-Epoch`; null answers with no header, as a proxy's 502. */
let serving: string | null = EPOCH_A;
let status = 200;
let body = '{"n":1}';
let reloads = 0;
let requests: { method: string; url: string }[] = [];
let visibility: DocumentVisibilityState = "visible";

function setVisibility(v: DocumentVisibilityState): void {
  visibility = v;
  document.dispatchEvent(new Event("visibilitychange"));
}

/** The page's first answer, from process A, so the page belongs to A. */
async function startOnA(): Promise<void> {
  serving = EPOCH_A;
  expect(await apiGet("/api/chats")).toEqual({ n: 1 });
  requests = [];
}

beforeAll(() => {
  initActions();
});

beforeEach(() => {
  serving = EPOCH_A;
  status = 200;
  body = '{"n":1}';
  reloads = 0;
  requests = [];
  visibility = "visible";
  readSettled.mockClear();
  vi.mocked(toastError).mockClear();
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push({ method: init?.method ?? "GET", url: String(input) });
    const headers = new Headers({ "content-type": "application/json" });
    if (serving !== null) {
      headers.set("Marotte-Epoch", serving);
    }
    const sent = status === 409 ? '{"error":"refused","code":"conflict"}' : body;
    return Promise.resolve(new Response(sent, { status, headers }));
  });
  ensurePageLine();
  _setReloadForTest(() => {
    reloads++;
  });
});

afterEach(() => {
  _resetForTest();
  resetPageReload();
  resetUnsaved();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("a read answered by another process", () => {
  it("settles cancelled through api-client, stops reads and reloads a hidden page", async () => {
    await startOnA();
    setVisibility("hidden");
    serving = EPOCH_B;

    expect(await apiGetOrError("/api/chats")).toMatchObject({ ok: false, code: "cancelled" });
    expect(await apiGet("/api/chats")).toBeNull();
    expect(requests).toEqual([{ method: "GET", url: "/api/chats" }]);
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("settles an action's read cancelled, with no success or error", async () => {
    await startOnA();
    serving = EPOCH_B;

    expect(await readRows.dispatch(undefined).outcome).toEqual({ status: "cancelled" });
    expect(readSettled).not.toHaveBeenCalled();
    expect(pageLineText()).toBe(RESTARTED);
  });
});

describe("a read sent as a POST", () => {
  const GRANT = {
    url: "/preview/tok/index.html",
    tab_url: "/preview/tab/tok/index.html",
    base: "/preview/tok/",
    expires_at: "2026-10-03T12:00:00Z",
    epoch: "e1",
    stamp: "s1",
    hint: { preset: "phone", source: "meta" },
  };

  async function stopOnB(): Promise<void> {
    await startOnA();
    serving = EPOCH_B;
    expect(await apiGet("/api/chats")).toBeNull();
    requests = [];
  }

  it("in flight when another process answers settles a preview grant with that answer", async () => {
    await startOnA();
    serving = EPOCH_B;
    body = JSON.stringify(GRANT);

    expect(await grantPreview.dispatch("/w/demo/index.html").outcome).toMatchObject({
      status: "success",
      value: { kind: "granted", grant: GRANT },
    });
    expect(pageLineText()).toBe(RESTARTED);
  });

  it("is not sent once reads stop: a preview grant settles cancelled with no grant", async () => {
    await stopOnB();
    body = JSON.stringify(GRANT);

    const grant = grantPreview.dispatch("/w/demo/index.html");
    expect(await grant).toBeNull();
    expect(await grant.outcome).toEqual({ status: "cancelled" });
    expect(requests).toEqual([]);
  });

  it("is not sent once reads stop: a raw-body read and a binary read settle cancelled", async () => {
    await stopOnB();
    const signal = new AbortController().signal;

    expect(
      await apiPostRawOrError("/api/memory/import-preview", "{}", "text/plain", signal, 1000),
    ).toMatchObject({ ok: false, code: "cancelled" });
    expect(
      await apiBlobOrError("POST", "/api/files/download", { paths: ["/w/a"] }, signal, 1000),
    ).toMatchObject({ ok: false, code: "cancelled" });
    expect(requests).toEqual([]);
  });

  it("is not sent once reads stop: an import preview and a download settle cancelled, unsaid", async () => {
    await stopOnB();

    expect(await previewMemoryImport.dispatch({ content: "{}" }).outcome).toEqual({
      status: "cancelled",
    });
    expect(await downloadFiles.dispatch({ paths: ["/w/a"] }).outcome).toEqual({
      status: "cancelled",
    });
    expect(requests).toEqual([]);
    expect(toastError).not.toHaveBeenCalled();
  });

  it("answered by another process settles an import preview and a download cancelled, unsaid", async () => {
    await startOnA();
    serving = EPOCH_B;
    expect(await previewMemoryImport.dispatch({ content: "{}" }).outcome).toEqual({
      status: "cancelled",
    });

    _resetForTest();
    await startOnA();
    serving = EPOCH_B;
    expect(await downloadFiles.dispatch({ paths: ["/w/a"] }).outcome).toEqual({
      status: "cancelled",
    });
    expect(requests).toHaveLength(1);
    expect(toastError).not.toHaveBeenCalled();
  });

  it("does not stop a copy, which reads nothing from the server", async () => {
    await stopOnB();
    const writeText = vi.fn(() => Promise.resolve());
    vi.spyOn(navigator, "clipboard", "get").mockReturnValue({ writeText } as unknown as Clipboard);

    expect(await copyClipboard.dispatch("text").outcome).toMatchObject({ status: "success" });
    expect(writeText).toHaveBeenCalledWith("text");
  });

  it("answered by another process settles a raw-body read and a binary read cancelled", async () => {
    await startOnA();
    serving = EPOCH_B;
    const signal = new AbortController().signal;

    expect(
      await apiPostRawOrError("/api/memory/import-preview", "{}", "text/plain", signal, 1000),
    ).toMatchObject({ ok: false, code: "cancelled" });
    expect(
      await apiBlobOrError("POST", "/api/files/download", { paths: ["/w/a"] }, signal, 1000),
    ).toMatchObject({ ok: false, code: "cancelled" });
  });
});

describe("a write answered by another process", () => {
  async function readsAreStopped(): Promise<void> {
    requests = [];
    expect(await apiGet("/api/chats")).toBeNull();
    expect(requests).toEqual([]);
    expect(pageLineText()).toBe(RESTARTED);
  }

  it("as the first answer from it settles an action with its success, and stops reads", async () => {
    await startOnA();
    serving = EPOCH_B;

    expect(await saveRow.dispatch(undefined).outcome).toMatchObject({
      status: "success",
      value: { n: 1 },
    });
    await readsAreStopped();
  });

  it("as the first answer from it settles an action with its refusal, and stops reads", async () => {
    await startOnA();
    serving = EPOCH_B;
    status = 409;

    expect(await saveRow.dispatch(undefined).outcome).toMatchObject({
      status: "error",
      error: { status: 409 },
    });
    status = 200;
    await readsAreStopped();
  });

  it("as the first answer from it settles api-client's write with its body, and stops reads", async () => {
    await startOnA();
    serving = EPOCH_B;

    expect(await apiPost("/api/file", { path: "/w/a.txt" })).toEqual({ n: 1 });
    await readsAreStopped();
  });

  it("still sending its body holds a hidden page's reload until the write settles", async () => {
    await startOnA();
    setVisibility("hidden");
    let finish = (): void => undefined;
    const held = new ReadableStream<Uint8Array>({
      start(ctrl) {
        finish = () => {
          ctrl.enqueue(new TextEncoder().encode('{"n":2}'));
          ctrl.close();
        };
      },
    });
    vi.stubGlobal("fetch", () =>
      Promise.resolve(
        new Response(held, {
          status: 200,
          headers: { "content-type": "application/json", "Marotte-Epoch": EPOCH_B },
        }),
      ),
    );

    const saved = saveRow.dispatch(undefined).outcome;
    await vi.waitFor(() => {
      expect(pageLineText()).toBe(RESTARTED);
    });
    await nextTask();
    expect(reloads).toBe(0);
    finish();

    expect(await saved).toMatchObject({ status: "success", value: { n: 2 } });
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("as a command settles with the command's answer, and stops reads", async () => {
    await startOnA();
    serving = EPOCH_B;

    expect(await send({ type: "cancel", chat_id: "c1" })).toMatchObject({ ok: true });
    await readsAreStopped();
  });

  it("as a clone's stream settles with the stream's verdict, and stops reads", async () => {
    await startOnA();
    serving = EPOCH_B;
    body = '{"progress":"Receiving objects"}\n{"output":"cloned demo"}\n';
    const progress: string[] = [];

    expect(
      await cloneRepo.dispatch({
        url: "https://example.com/demo.git",
        onProgress: (p: string) => progress.push(p),
      }).outcome,
    ).toMatchObject({ status: "success", value: { output: "cloned demo" } });
    expect(progress).toEqual(["Receiving objects"]);
    body = '{"n":1}';
    await readsAreStopped();
  });

  it("as a tool install settles with the install's answer, and stops reads", async () => {
    await startOnA();
    serving = EPOCH_B;
    body = '{"job":null}';

    expect(await ensureTool.dispatch({ name: "ripgrep" }).outcome).toMatchObject({
      status: "success",
      value: { job: null },
    });
    body = '{"n":1}';
    await readsAreStopped();
  });
});

describe("an answer naming no process", () => {
  it("changes nothing: the page stays bound to its process", async () => {
    await startOnA();
    serving = null;

    expect(await apiGet("/api/chats")).toEqual({ n: 1 });
    expect(pageLineText()).toBe("");
    serving = EPOCH_B;
    expect(await apiGet("/api/chats")).toBeNull();
    expect(pageLineText()).toBe(RESTARTED);
  });
});

describe("a restart", () => {
  it("is not ended by a connected frame on the page's build", async () => {
    await startOnA();
    serving = EPOCH_B;
    await apiPost("/api/file", {});

    connectTo(__BUILD_STAMP__);
    requests = [];
    expect(await apiGet("/api/chats")).toBeNull();
    expect(requests).toEqual([]);
    expect(pageLineText()).toBe(RESTARTED);
    setVisibility("hidden");
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("onto another build says the build changed, and the restart outlives the build skew", async () => {
    await startOnA();
    serving = EPOCH_B;
    connectTo(OTHER_BUILD);
    await apiPost("/api/file", {});
    expect(pageLineText()).toBe(UPDATED);

    connectTo(__BUILD_STAMP__);
    expect(pageLineText()).toBe(RESTARTED);
    expect(await apiGet("/api/chats")).toBeNull();
  });

  it("with unsaved input asks to save first and holds the hidden reload", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    await startOnA();
    serving = EPOCH_B;
    await apiPost("/api/file", {});
    expect(pageLineText()).toBe(RESTARTED_SAVE_FIRST);

    setVisibility("hidden");
    await nextTask();
    expect(reloads).toBe(0);
    dirty.value = false;
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("that this page asked for reloads it also while it is shown", async () => {
    await startOnA();
    restartAsked.value = true;
    await nextTask();
    expect(reloads).toBe(0);
    serving = EPOCH_B;
    await apiGet("/api/chats");
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("happens once: a third process changes nothing more", async () => {
    await startOnA();
    serving = EPOCH_B;
    await apiPost("/api/file", {});
    serving = "1111111111111111";
    await apiPost("/api/file", {});
    serving = EPOCH_A;
    await apiPost("/api/file", {});

    expect(pageLineText()).toBe(RESTARTED);
    expect(await apiGet("/api/chats")).toBeNull();
  });
});
