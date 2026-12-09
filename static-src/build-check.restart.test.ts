// A page whose server process changed under it: an /api answer names the process in
// `Marotte-Epoch`, and one naming another process than the page's first stops reads and takes the
// build-change path to a reload, which no later answer ends.

import { describe, it, expect, vi, beforeAll, beforeEach, afterEach } from "vitest";
import { signal } from "@cplieger/reactive";
import { initActions } from "./actions/boot.js";
import { apiAction } from "./actions/index.js";
import { apiGet, apiGetOrError, apiPost } from "./api-client.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import { connectTo, ensureBannerStack, nextTask } from "./__test-helpers__/build-skew.js";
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
let reloads = 0;
let requests: { method: string; url: string }[] = [];
let visibility: DocumentVisibilityState = "visible";

function setVisibility(v: DocumentVisibilityState): void {
  visibility = v;
  document.dispatchEvent(new Event("visibilitychange"));
}

function bannerText(): string {
  return document.querySelector("#banner-stack .banner-msg")?.textContent ?? "";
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
  reloads = 0;
  requests = [];
  visibility = "visible";
  readSettled.mockClear();
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push({ method: init?.method ?? "GET", url: String(input) });
    const headers = new Headers({ "content-type": "application/json" });
    if (serving !== null) {
      headers.set("Marotte-Epoch", serving);
    }
    const body = status === 409 ? '{"error":"refused","code":"conflict"}' : '{"n":1}';
    return Promise.resolve(new Response(body, { status, headers }));
  });
  ensureBannerStack();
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
    expect(bannerText()).toBe(RESTARTED);
  });
});

describe("a write answered by another process", () => {
  it("settles with the answer the server sent, and stops reads", async () => {
    await startOnA();
    serving = EPOCH_B;

    expect(await apiPost("/api/file", { path: "/w/a.txt" })).toEqual({ n: 1 });
    expect(await saveRow.dispatch(undefined).outcome).toMatchObject({
      status: "success",
      value: { n: 1 },
    });
    status = 409;
    expect(await saveRow.dispatch(undefined).outcome).toMatchObject({
      status: "error",
      error: { status: 409 },
    });
    requests = [];
    expect(await apiGet("/api/chats")).toBeNull();
    expect(requests).toEqual([]);
    expect(bannerText()).toBe(RESTARTED);
  });
});

describe("an answer naming no process", () => {
  it("changes nothing", async () => {
    await startOnA();
    serving = null;

    expect(await apiGet("/api/chats")).toEqual({ n: 1 });
    serving = EPOCH_A;
    expect(await apiGet("/api/chats")).toEqual({ n: 1 });
    expect(requests).toHaveLength(2);
    expect(bannerText()).toBe("");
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
    expect(bannerText()).toBe(RESTARTED);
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
    expect(bannerText()).toBe(UPDATED);

    connectTo(__BUILD_STAMP__);
    expect(bannerText()).toBe(RESTARTED);
    expect(await apiGet("/api/chats")).toBeNull();
  });

  it("with unsaved input asks to save first and holds the hidden reload", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    await startOnA();
    serving = EPOCH_B;
    await apiPost("/api/file", {});
    expect(bannerText()).toBe(RESTARTED_SAVE_FIRST);

    setVisibility("hidden");
    await nextTask();
    expect(reloads).toBe(0);
    dirty.value = false;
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

    expect(bannerText()).toBe(RESTARTED);
    expect(await apiGet("/api/chats")).toBeNull();
  });
});
