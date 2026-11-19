// A page from one build talking to a server of another: it stops reading routes, reloads itself
// while hidden, and shows a Reload banner while visible; unsaved input holds the automatic reload.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { signal } from "@cplieger/reactive";
import { apiGet, apiPost } from "./api-client.js";
import { noteServerBuild, _resetForTest, _setReloadForTest } from "./build-check.js";
import { holdUnsaved, _resetForTest as resetUnsaved } from "./unsaved.js";

const OTHER_BUILD = "ffffffffffffffff";
const UPDATED = "marotte was updated. Reload to keep working.";
const SAVE_FIRST = "marotte was updated. Save your changes, then reload.";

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
    return Promise.resolve(new Response("{}", { headers: { "content-type": "application/json" } }));
  });
  ensureBannerStack();
  _setReloadForTest(() => {
    reloads++;
  });
});

afterEach(() => {
  _resetForTest();
  resetUnsaved();
  dialog()?.close();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("a server of this build, or one with no bundle", () => {
  it("keeps the page reading and never reloads it", async () => {
    noteServerBuild(__BUILD_STAMP__);
    noteServerBuild("");
    setVisibility("hidden");

    await apiGet("/api/chats");
    expect(requests).toEqual([{ method: "GET", url: "/api/chats" }]);
    expect(reloads).toBe(0);
    expect(bannerText()).toBe("");
  });
});

describe("a server of another build", () => {
  it("stops a visible page's reads, still sends its writes, and offers Reload", async () => {
    noteServerBuild(OTHER_BUILD);

    expect(await apiGet("/api/chats")).toBeNull();
    await apiPost("/api/file", { path: "/w/a.txt" });
    expect(requests).toEqual([{ method: "POST", url: "/api/file" }]);
    expect(bannerText()).toBe(UPDATED);
    expect(reloads).toBe(0);

    reloadButton()?.click();
    expect(reloads).toBe(1);
  });

  it("reloads a visible page at its next hide", () => {
    noteServerBuild(OTHER_BUILD);
    expect(reloads).toBe(0);

    setVisibility("hidden");
    expect(reloads).toBe(1);
  });

  it("reloads a hidden page at once, and only once across reconnects", () => {
    setVisibility("hidden");
    noteServerBuild(OTHER_BUILD);
    noteServerBuild(OTHER_BUILD);
    setVisibility("visible");
    setVisibility("hidden");

    expect(reloads).toBe(1);
  });
});

describe("unsaved input", () => {
  it("holds the hidden reload, shows the save line when visible, and still sends a save", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    setVisibility("hidden");
    noteServerBuild(OTHER_BUILD);
    expect(reloads).toBe(0);

    setVisibility("visible");
    expect(bannerText()).toBe(SAVE_FIRST);
    await apiPost("/api/file", { path: "/w/a.txt" });
    expect(requests).toEqual([{ method: "POST", url: "/api/file" }]);

    setVisibility("hidden");
    expect(reloads).toBe(0);
  });

  it("asks before Reload drops it, and Cancel keeps the page", async () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    noteServerBuild(OTHER_BUILD);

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
    noteServerBuild(OTHER_BUILD);

    reloadButton()?.click();
    await vi.waitFor(() => {
      expect(dialog()).not.toBeNull();
    });
    dialog()?.querySelector<HTMLButtonElement>(".uip-ask-ok")?.click();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("reloads a hidden page at once when the input is saved", () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    setVisibility("hidden");
    noteServerBuild(OTHER_BUILD);
    expect(reloads).toBe(0);

    dirty.value = false;
    expect(reloads).toBe(1);
  });

  it("reloads a hidden page at once when the last holder closes", () => {
    const releaseA = holdUnsaved("a commit message", () => true);
    const releaseB = holdUnsaved("a new doc", () => true);
    setVisibility("hidden");
    noteServerBuild(OTHER_BUILD);

    releaseA();
    expect(reloads).toBe(0);
    releaseB();
    expect(reloads).toBe(1);
  });

  it("goes back to the plain banner once the input is saved on a visible page", () => {
    const dirty = signal(true);
    holdUnsaved("unsaved edits to a.txt", () => dirty.value);
    noteServerBuild(OTHER_BUILD);
    expect(bannerText()).toBe(SAVE_FIRST);

    dirty.value = false;
    expect(bannerText()).toBe(UPDATED);
    expect(reloads).toBe(0);
  });
});
