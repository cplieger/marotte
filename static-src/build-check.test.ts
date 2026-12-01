// A page from one build talking to a server of another: it stops reading routes, reloads itself
// while hidden, and shows a Reload banner while visible; unsaved input holds the automatic reload.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { signal } from "@cplieger/reactive";
import { apiAction } from "./actions/index.js";
import { apiGet, apiPost } from "./api-client.js";
import { dispatch, onSSE } from "./bus.js";
import { ensureForges } from "./forge-store.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import { connectTo, nextTask } from "./__test-helpers__/build-skew.js";
import { holdUnsaved, _resetForTest as resetUnsaved } from "./unsaved.js";

const OTHER_BUILD = "ffffffffffffffff";
const UPDATED = "marotte was updated. Reload to keep working.";
const SAVE_FIRST = "marotte was updated. Save your changes, then reload.";

const settledWith = vi.fn();
const readRows = apiAction<undefined, unknown>({
  name: "build-check-test.read_rows",
  effect: "read",
  request: () => ({ method: "GET", path: "/api/rows" }),
  onSuccess: settledWith,
  onError: settledWith,
});
const saveRow = apiAction<undefined, unknown>({
  name: "build-check-test.save_row",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/rows", body: {} }),
});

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

function reloadButton(): HTMLElement | null {
  return (
    [...document.querySelectorAll<HTMLElement>("#banner-stack .banner *")].find(
      (n) => n.textContent === "Reload" && (n.tagName === "BUTTON" || n.tagName === "A"),
    ) ?? null
  );
}

/** The stack banner-stack.ts binds once per document, so it is made once and kept. */
function ensureBannerStack(): void {
  if (document.getElementById("banner-stack") !== null) {
    return;
  }
  const made = document.createElement("div");
  made.id = "banner-stack";
  document.body.appendChild(made);
}

function dialog(): HTMLDialogElement | null {
  return document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");
}

beforeEach(() => {
  reloads = 0;
  requests = [];
  visibility = "visible";
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push({ method: init?.method ?? "GET", url: String(input) });
    const body = String(input) === "/api/forges" ? '{"forges":[],"kinds":[]}' : "{}";
    return Promise.resolve(new Response(body, { headers: { "content-type": "application/json" } }));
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
  dialog()?.close();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("a server of this build, or one with no bundle", () => {
  it("keeps the page reading and never reloads it", async () => {
    connectTo(__BUILD_STAMP__);
    connectTo("");
    setVisibility("hidden");
    await nextTask();

    await apiGet("/api/chats");
    expect(requests).toEqual([{ method: "GET", url: "/api/chats" }]);
    expect(reloads).toBe(0);
    expect(bannerText()).toBe("");
  });
});

describe("a server of another build", () => {
  it("stops a visible page's reads, still sends its writes, and offers Reload", async () => {
    connectTo(OTHER_BUILD);

    expect(await apiGet("/api/chats")).toBeNull();
    await apiPost("/api/file", { path: "/w/a.txt" });
    expect(requests).toEqual([{ method: "POST", url: "/api/file" }]);
    expect(bannerText()).toBe(UPDATED);
    expect(reloads).toBe(0);

    reloadButton()?.click();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads a visible page at its next hide", async () => {
    connectTo(OTHER_BUILD);
    await nextTask();
    expect(reloads).toBe(0);

    setVisibility("hidden");
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads a hidden page at once, and only once across reconnects", async () => {
    setVisibility("hidden");
    connectTo(OTHER_BUILD);
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
    connectTo(OTHER_BUILD);
    setVisibility("visible");
    setVisibility("hidden");
    await nextTask();

    expect(reloads).toBe(1);
  });
});

describe("a server back on this page's build", () => {
  it("reopens reads, clears the banner and no longer reloads at a hide", async () => {
    connectTo(OTHER_BUILD);
    connectTo(__BUILD_STAMP__);

    await apiGet("/api/chats");
    expect(requests).toEqual([{ method: "GET", url: "/api/chats" }]);
    expect(bannerText()).toBe("");
    setVisibility("hidden");
    await nextTask();
    expect(reloads).toBe(0);
  });

  it("keeps the skew through a server that embeds no bundle", async () => {
    connectTo(OTHER_BUILD);
    connectTo("");

    expect(await apiGet("/api/chats")).toBeNull();
    expect(bannerText()).toBe(UPDATED);
  });

  it("stops the page again when the other build returns", async () => {
    connectTo(OTHER_BUILD);
    connectTo(__BUILD_STAMP__);
    connectTo(OTHER_BUILD);

    expect(await apiGet("/api/chats")).toBeNull();
    expect(requests).toEqual([]);
    expect(bannerText()).toBe(UPDATED);
    setVisibility("hidden");
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});

describe("an action's read on a page of another build", () => {
  beforeEach(() => {
    settledWith.mockClear();
  });

  it("is never sent and settles cancelled, with no success or error, while writes still send", async () => {
    connectTo(OTHER_BUILD);

    expect(await readRows.dispatch(undefined).outcome).toEqual({ status: "cancelled" });
    await saveRow.dispatch(undefined);
    expect(requests).toEqual([{ method: "POST", url: "/api/rows" }]);
    expect(settledWith).not.toHaveBeenCalled();
  });

  it("is cancelled when the build changes under it", async () => {
    vi.stubGlobal(
      "fetch",
      (input: RequestInfo | URL, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          requests.push({ method: init?.method ?? "GET", url: String(input) });
          init?.signal?.addEventListener("abort", () => {
            reject(new DOMException("aborted", "AbortError"));
          });
        }),
    );
    const read = readRows.dispatch(undefined);
    await vi.waitFor(() => {
      expect(requests).toHaveLength(1);
    });

    connectTo(OTHER_BUILD);
    expect(await read.outcome).toEqual({ status: "cancelled" });
    expect(settledWith).not.toHaveBeenCalled();
  });

  it("leaves a forges_changed frame unread", async () => {
    await ensureForges();
    expect(requests).toEqual([{ method: "GET", url: "/api/forges" }]);

    connectTo(OTHER_BUILD);
    dispatch({ type: "forges_changed", chat_id: "", payload: {} });
    await Promise.resolve();
    expect(requests).toEqual([{ method: "GET", url: "/api/forges" }]);
  });
});

describe("a connected frame of another build", () => {
  it("reaches the connected handlers with reads already stopped", async () => {
    const off = onSSE("connected", () => {
      void apiGet("/api/merges");
      void readRows.dispatch(undefined);
    });
    connectTo(OTHER_BUILD);
    off();

    await Promise.resolve();
    expect(requests).toEqual([]);
    expect(settledWith).not.toHaveBeenCalled();
  });
});

describe("unsaved input", () => {
  it("holds the hidden reload, shows the save line when visible, and still sends a save", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    setVisibility("hidden");
    connectTo(OTHER_BUILD);
    await nextTask();
    expect(reloads).toBe(0);

    setVisibility("visible");
    expect(bannerText()).toBe(SAVE_FIRST);
    await apiPost("/api/file", { path: "/w/a.txt" });
    expect(requests).toEqual([{ method: "POST", url: "/api/file" }]);

    setVisibility("hidden");
    await nextTask();
    expect(reloads).toBe(0);
  });

  it("asks before Reload drops it, and Cancel keeps the page", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    connectTo(OTHER_BUILD);

    reloadButton()?.click();
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    expect(dialog()?.querySelector(".uip-ask-title")?.textContent).toBe("Discard unsaved changes?");
    expect(dialog()?.textContent).toContain("unsaved edits to a.txt");

    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-cancel")?.click();
    await vi.waitFor(() => {
      expect(dialog()).toBeNull();
    });
    expect(reloads).toBe(0);
    expect(dirty.value).toBe(true);
    expect(bannerText()).toBe(SAVE_FIRST);
  });

  it("reloads once the person confirms the discard", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);
    connectTo(OTHER_BUILD);

    reloadButton()?.click();
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads nothing when the server is back on this build before the discard is confirmed", async () => {
    holdUnsaved("unsaved edits to a.txt", () => true);
    connectTo(OTHER_BUILD);

    reloadButton()?.click();
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    connectTo(__BUILD_STAMP__);
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(dialog()).toBeNull();
    });
    await nextTask();
    await nextTask();

    expect(reloads).toBe(0);
    expect(bannerText()).toBe("");
  });

  it("reloads a hidden page at once when the input is saved", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    setVisibility("hidden");
    connectTo(OTHER_BUILD);
    await nextTask();
    expect(reloads).toBe(0);

    dirty.value = false;
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads a hidden page at once when the last holder closes", async () => {
    const releaseA = holdUnsaved("a commit message", () => true);
    const releaseB = holdUnsaved("a new doc", () => true);
    setVisibility("hidden");
    connectTo(OTHER_BUILD);

    releaseA();
    await nextTask();
    expect(reloads).toBe(0);
    releaseB();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("goes back to the plain banner once the input is saved on a visible page", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    connectTo(OTHER_BUILD);
    expect(bannerText()).toBe(SAVE_FIRST);

    dirty.value = false;
    expect(bannerText()).toBe(UPDATED);
    await nextTask();
    expect(reloads).toBe(0);
  });
});
