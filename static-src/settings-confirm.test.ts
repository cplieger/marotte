import { afterAll, afterEach, beforeEach, expect, it, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import type * as Tabs from "./tabs.js";
import type * as PageLine from "./page-line.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { adoptEngineStatus } from "./engine-status.js";
import { adoptSettings, patchSettings } from "./persist.js";
import { initSettingsConfirm } from "./settings-confirm.js";

const m = vi.hoisted(() => ({ setStanding: vi.fn(), openSettingsView: vi.fn() }));
vi.mock("./page-line.js", async (importOriginal) => ({
  ...(await importOriginal<typeof PageLine>()),
  setStanding: m.setStanding,
}));
vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Tabs>()),
  openSettingsView: m.openSettingsView,
}));

const host = document.createElement("div");
host.append(
  ...[
    ...new DOMParser()
      .parseFromString(indexHtml, "text/html")
      .querySelectorAll("[data-settings-panel]"),
  ].map((p) => document.importNode(p, true)),
);
document.body.append(host);
afterAll(() => {
  host.remove();
});

type Asked = [text: string | null, buttons?: { label: string; onClick: () => void }[]];
const asked = (): Asked => m.setStanding.mock.lastCall as Asked;
const press = (label: string): void => {
  asked()[1]
    ?.find((b) => b.label === label)
    ?.onClick();
};
const dialog = (): HTMLDialogElement | null =>
  document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");
const button = (name: string): void => {
  dialog()?.querySelector<HTMLButtonElement>(`.uip-ask-${name}`)?.click();
};

/** Each call sent, with the tag it goes by, and what the server holds. */
const sent: string[] = [];
let days = 7;

function answer(call: string, init: RequestInit | undefined): Response {
  switch (call) {
    case "GET /api/settings/sections":
      return Response.json({
        tag: `t${String(days)}`,
        waits: ["deletes", "trusts"],
        sections: [
          {
            name: "chats",
            effects: [{ effect: "deletes", fields: ["chat_retention_days"] }],
            deletes: [
              {
                field: "chat_retention_days",
                count: 12,
                oldest_at: `${String(new Date().getFullYear())}-11-21T12:00:00Z`,
              },
            ],
          },
          { name: "app", effects: [{ effect: "shares", fields: ["content_collection_enabled"] }] },
          {
            name: "security",
            effects: [
              {
                effect: "trusts",
                fields: ["workspace_trust", "additional_directories", "security_profile"],
              },
            ],
          },
        ],
      });
    case "GET /api/settings/chats":
      return Response.json({ value: { chat_retention_days: days }, tag: "a" });
    case "GET /api/settings/security":
      return Response.json({
        value: { workspace_trust: "untrusted", additional_directories: [], security_profile: "" },
        tag: "b",
      });
    case "GET /api/permissions/profile":
      return Response.json({ profiles: [], default: "delegated", saved_grants: false });
    case "POST /api/settings/confirm":
      return new Headers(init?.headers).get("If-Match") === `"t${String(days)}"`
        ? new Response(null, { status: 204 })
        : Response.json({ code: "stale_version", message: "others now" }, { status: 412 });
    case "PATCH /api/settings":
      return Response.json(
        settingsPayload({ confirmed: false, settings_epoch: 1, settings_revision: 3 }),
      );
    default:
      return Response.json(settingsPayload({ settings_epoch: 1, settings_revision: 9 }));
  }
}

beforeEach(() => {
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    const call = `${init?.method ?? "GET"} ${new URL(String(path), location.href).pathname}`;
    sent.push(call);
    return Promise.resolve(answer(call, init));
  });
  initSettingsConfirm();
});
afterEach(() => {
  vi.restoreAllMocks();
});

it("shows what waits for a yes, and sends the yes for exactly that", async () => {
  expect(asked()[0]).toBeNull();
  const waiting = { confirmed: false, settings_epoch: 1 };
  adoptSettings(settingsPayload({ ...waiting, settings_revision: 1, settings_fault: "unread" }));
  expect(asked()).toEqual([expect.stringContaining("cannot read its settings")]);

  adoptSettings(settingsPayload({ ...waiting, settings_revision: 2 }));
  await vi.waitFor(() => {
    expect(asked()[0]).toContain(
      "Until you do, it deletes nothing by age, trusts no folder, and starts no agent.",
    );
  });
  adoptEngineStatus({
    version: { boot_ms: 1, seq: 1 },
    since: "2026-10-16T00:00:00Z",
    state: "ready",
    busy: { turns: [], runs: [], jobs: [] },
    restart: { pending: false, reasons: [] },
    unavailable: false,
    untrusted: false,
  });
  await vi.waitFor(() => {
    expect(asked()[0]).toContain(
      "Until you do, it deletes nothing by age, trusts no folder, and starts nothing by itself.",
    );
  });
  press("Open settings");
  expect(m.openSettingsView).toHaveBeenCalledWith("general");

  sent.length = 0;
  void patchSettings({ debug_logs: true }); // still held back by its debounce
  press("Look at them");
  await vi.waitFor(() => {
    expect(dialog()?.querySelector("dl")?.innerText.split("\n")).toEqual([
      "Days kept",
      expect.stringMatching(
        /^7 days\. This deletes 12 chats and workflows, the oldest from (Nov 21|21 Nov)\. Nothing is deleted before tomorrow, \d{1,2}:\d{2}.*\.$/,
      ),
      "Workspace trust",
      "Untrusted",
      "Additional directories",
      "none",
      "Security profile for new chats",
      "Approve for me",
    ]);
  });
  expect(sent).toContain("PATCH /api/settings");
  expect(sent.indexOf("PATCH /api/settings"), "saved before the values are read").toBeLessThan(
    sent.indexOf("GET /api/settings/chats"),
  );
  days = 30; // somewhere else, while the question is open
  button("ok");
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("has just changed, so look at them again");
    expect(dialog()?.innerText).toContain("30 days");
  });
  expect(asked()[0]).not.toBeNull();
  button("ok");
  await vi.waitFor(() => {
    expect(asked()[0]).toBeNull();
  });
  expect(sent.filter((c) => c === "POST /api/settings/confirm")).toHaveLength(2);
});

it.each([
  ["unsaved", "cannot save its settings, as when the disk is full"],
  ["shut", "Until marotte starts again"],
] as const)("says what is wrong while the settings are %s", (fault, words) => {
  adoptSettings(
    settingsPayload({
      confirmed: false,
      settings_epoch: 1,
      settings_revision: fault === "shut" ? 21 : 20,
      settings_fault: fault,
    }),
  );
  expect(asked()).toEqual([expect.stringContaining(words)]);
});
