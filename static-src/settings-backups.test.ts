import { afterAll, beforeEach, expect, it, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { adoptSettings } from "./persist.js";
import { initBackupSettings } from "./settings-backups.js";

const page = new DOMParser().parseFromString(indexHtml, "text/html");
const host = document.importNode(page.getElementById("general-backup-section")!, true);
document.body.append(host);
initBackupSettings();
afterAll(() => {
  host.remove();
});

const field = <T extends HTMLElement>(id: string): T => document.getElementById(id) as T;
const dialog = (): HTMLDialogElement | null =>
  document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");

const stored = { hour: 2, nightly: 5, by_hand: 2, by_key: 0 };
let saved: unknown[] = [];
let revision = 0;

const shown = (): ReturnType<typeof settingsPayload> => {
  revision += 1;
  return settingsPayload({
    settings_epoch: 1,
    settings_revision: revision,
    backup_hour: stored.hour,
    backups_nightly: stored.nightly,
    backups_by_hand: stored.by_hand,
  });
};

beforeEach(() => {
  saved = [];
  Object.assign(stored, { hour: 2, nightly: 5, by_hand: 2 });
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    const { pathname } = new URL(String(path), location.href);
    if (pathname.endsWith("/sections")) {
      return Promise.resolve(Response.json({ tag: "t", waits: [], sections: [] }));
    }
    const value = (): typeof stored =>
      (JSON.parse(String(init?.body)) as { value: typeof stored }).value;
    if (pathname.endsWith("/backups/check")) {
      const gone = Math.max(0, 5 - value().nightly);
      return Promise.resolve(
        Response.json({
          warnings:
            gone === 0
              ? []
              : [{ code: "save_deletes", field: "nightly", count: gone, oldest_at: "" }],
        }),
      );
    }
    if (pathname.endsWith("/settings/backups")) {
      if (init?.method === "PUT") {
        saved.push(value());
        Object.assign(stored, value());
      }
      return Promise.resolve(Response.json({ value: stored, tag: "b" }));
    }
    return Promise.resolve(Response.json(shown()));
  });
  adoptSettings(shown());
});

function change(id: string, value: string): void {
  const control = field<HTMLInputElement>(id);
  control.value = value;
  control.dispatchEvent(new Event("change"));
}

it("shows and saves the hour", async () => {
  const hour = field<HTMLSelectElement>("backup-hour");
  expect([hour.options.length, hour.value]).toEqual([24, "2"]);
  change("backup-hour", "4");
  await vi.waitFor(() => {
    expect(saved).toEqual([{ hour: 4, nightly: 5, by_hand: 2, by_key: 0 }]);
  });
});

it("asks before fewer, and leaves the number as it was after a no", async () => {
  expect(field<HTMLInputElement>("backups-nightly").value).toBe("5");
  change("backups-nightly", "3");
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("Keep 3 nightly backups?");
  });
  expect(dialog()?.innerText).toContain("This deletes 2 backups. Nothing is deleted before");
  dialog()?.querySelector<HTMLButtonElement>(".uip-ask-cancel")?.click();
  await vi.waitFor(() => {
    expect(field<HTMLInputElement>("backups-nightly").value).toBe("5");
  });
  expect(saved).toEqual([]);

  change("backups-by-hand", "9");
  await vi.waitFor(() => {
    expect(saved).toEqual([{ hour: 2, nightly: 5, by_hand: 9, by_key: 0 }]);
  });
});

it("refuses a number that cannot be", async () => {
  change("backups-nightly", "0");
  await Promise.resolve();
  expect(saved).toEqual([]);
  expect(field<HTMLInputElement>("backups-nightly").value).toBe("5");
});
