import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { loadView } from "./lazy-view.js";

const VIEW = "#a-view";
let host: HTMLElement;

beforeEach(() => {
  host = document.createElement("div");
  host.id = "a-view";
  host.innerHTML = "<p>shipped</p>";
  document.body.append(host);
});

afterEach(() => {
  host.remove();
});

function note(): HTMLElement | null {
  return host.querySelector(".view-load-error");
}

async function shown(): Promise<HTMLElement> {
  await vi.waitFor(() => {
    expect(note()).not.toBeNull();
  });
  return note() as HTMLElement;
}

describe("loadView", () => {
  it("shows nothing of its own while the load succeeds", async () => {
    const load = vi.fn(() => Promise.resolve());
    loadView(VIEW, load);
    await vi.waitFor(() => {
      expect(load).toHaveBeenCalledOnce();
    });
    await Promise.resolve();
    expect(note()).toBeNull();
    expect(host.classList.contains("view-unloaded")).toBe(false);
  });

  it("states a failure once, and Retry runs every failed load in order until they arrive", async () => {
    let up = false;
    const ran: string[] = [];
    const loadNamed = (name: string) => () => {
      ran.push(name);
      return up ? Promise.resolve() : Promise.reject(new TypeError("no network"));
    };
    loadView(VIEW, loadNamed("show"));
    loadView(VIEW, loadNamed("refresh"));
    const first = await shown();
    await vi.waitFor(() => {
      expect(host.querySelectorAll(".view-load-error")).toHaveLength(1);
    });
    expect(first.getAttribute("role")).toBe("alert");
    expect(host.classList.contains("view-unloaded")).toBe(true);

    ran.length = 0;
    (await shown()).querySelector("button")?.click();
    await vi.waitFor(() => {
      expect(ran).toEqual(["show", "refresh"]);
    });
    await shown();

    ran.length = 0;
    up = true;
    (await shown()).querySelector("button")?.click();
    await vi.waitFor(() => {
      expect(note()).toBeNull();
    });
    expect(ran).toEqual(["show", "refresh"]);
    expect(host.classList.contains("view-unloaded")).toBe(false);
    expect(host.textContent).toBe("shipped");
  });

  it("a later load that arrives ends the failure of an earlier one", async () => {
    loadView(VIEW, () => Promise.reject(new TypeError("no network")));
    await shown();
    loadView(VIEW, () => Promise.resolve());
    await vi.waitFor(() => {
      expect(note()).toBeNull();
    });
    expect(host.classList.contains("view-unloaded")).toBe(false);
  });
});
