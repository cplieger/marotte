// The Remote environments section paints kiro-cli's pushed sandbox list and sends each row's action to the route
// internal/agent/environments.go serves.
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { setupWorker } from "msw/browser";

const opened: string[] = [];
vi.mock("./confirm.js", () => ({ confirm: (): Promise<boolean> => Promise.resolve(true) }));

import { renderEnvironments } from "./settings-environments.js";
import { BUS_SHELL_TARGET, onBus } from "./bus.js";

onBus(BUS_SHELL_TARGET, ({ id, label }) => {
  if (label !== null) {
    opened.push(id);
  }
});
import type { EnvironmentsView } from "./wire/types.gen.js";

const calls: string[] = [];
const worker = setupWorker(
  http.post("/api/environments/:id/:verb", ({ params }) => {
    calls.push(`POST ${String(params["id"])}/${String(params["verb"])}`);
    return HttpResponse.json({ outcome: "accepted", status: "PENDING" });
  }),
  http.delete("/api/environments/:id", ({ params }) => {
    calls.push(`DELETE ${String(params["id"])}`);
    return HttpResponse.json({ outcome: "accepted", status: "DELETING" });
  }),
);

const listed: EnvironmentsView = {
  availability: "available",
  sandboxes: [
    {
      id: "env-1",
      display_name: "dev box",
      status: "RUNNING",
      created_at: "2026-12-01T10:00:00Z",
      idle_timeout_minutes: 60,
    },
    { id: "env-2", display_name: "spare", status: "STOPPED", created_at: "2026-12-02T10:00:00Z" },
  ],
};

beforeAll(async () => {
  await worker.start({ quiet: true, onUnhandledFrame: "error" });
});
afterAll(() => {
  worker.stop();
});
afterEach(() => {
  calls.length = 0;
  opened.length = 0;
  document.body.replaceChildren();
});

function mount(v: EnvironmentsView): HTMLElement {
  const root = document.createElement("div");
  document.body.appendChild(root);
  renderEnvironments(root, v);
  return root;
}

function buttonOf(root: HTMLElement, id: string, label: string): HTMLButtonElement {
  const row = root.querySelector<HTMLElement>(`[data-environment-id="${id}"]`);
  const b = Array.from(row?.querySelectorAll("button") ?? []).find((x) => x.textContent === label);
  if (b === undefined) {
    throw new Error(`no ${label} on ${id}`);
  }
  return b;
}

describe("the Remote environments section", () => {
  it("draws one row per sandbox, with Stop for a running one and Resume for a stopped one", () => {
    const root = mount(listed);
    expect(root.hidden).toBe(false);
    expect(root.querySelectorAll("[data-environment-id]")).toHaveLength(2);
    expect(root.textContent).toContain("stops after 60 idle minutes");
    expect(() => buttonOf(root, "env-1", "Stop")).not.toThrow();
    expect(() => buttonOf(root, "env-2", "Resume")).not.toThrow();
  });

  it("is hidden while kiro-cli reports the list unavailable", () => {
    const root = mount(listed);
    renderEnvironments(root, {
      availability: "unavailable",
      reason: "signedOut",
      message: "No one is signed in.",
      sandboxes: [],
    });
    expect(root.hidden).toBe(true);
    expect(root.childElementCount).toBe(0);
  });

  it("sends each row action to its sandbox's route", async () => {
    const root = mount(listed);
    buttonOf(root, "env-1", "Stop").click();
    buttonOf(root, "env-2", "Resume").click();
    buttonOf(root, "env-2", "Delete").click();
    buttonOf(root, "env-1", "Open shell").click();
    await vi.waitFor(() => expect(calls).toHaveLength(4));
    expect(calls).toEqual(
      expect.arrayContaining([
        "POST env-1/stop",
        "POST env-2/resume",
        "DELETE env-2",
        "POST env-1/shell",
      ]),
    );
    await vi.waitFor(() => expect(opened).toEqual(["env-1"]));
  });
});
