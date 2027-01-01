import { afterAll, afterEach, beforeAll, beforeEach, expect, it, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import type * as FileDialog from "./file-dialog.js";
import type * as Toast from "./toast.js";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { adoptSettings } from "./persist.js";
import { initSettingsFile } from "./settings-file.js";

const m = vi.hoisted(() => ({
  pick: [] as ((files: FileList) => void)[],
  error: vi.fn(),
  info: vi.fn(),
}));
vi.mock("./file-dialog.js", async (importOriginal) => ({
  ...(await importOriginal<typeof FileDialog>()),
  openFileDialog: (_trigger: Element, onPick: (files: FileList) => void) => {
    m.pick.push(onPick);
  },
}));
vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  error: m.error,
  info: m.info,
}));

const host = document.createElement("div");
const dialog = (): HTMLDialogElement | null =>
  document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");

/** What the server holds, and the tag it goes by. */
let days = 30;
let tag = 1;

/** The answer to a file, as the server words it. */
const answer = (over: object = {}): Response =>
  Response.json({
    changed: {},
    after: {},
    unknown: {},
    tables: [],
    warnings: [],
    fields: {},
    secrets_missing: [],
    tag: `t${String(tag)}`,
    ...over,
  });
let check: () => Response = answer;

/** Each write sent, with its body. */
const sent: [call: string, body: unknown][] = [];

beforeAll(() => {
  const general = new DOMParser()
    .parseFromString(indexHtml, "text/html")
    .querySelector('[data-settings-panel="general"]');
  host.append(document.importNode(general as Element, true));
  document.body.append(host);
  adoptSettings(settingsPayload({ theme: "dark", settings_epoch: 1, settings_revision: 1 }));
  initSettingsFile();
});
afterAll(() => {
  host.remove();
});

beforeEach(() => {
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    const { pathname, search } = new URL(String(path), location.href);
    if (pathname === "/api/settings/import/check") {
      return Promise.resolve(check());
    }
    if (init?.method === "POST") {
      sent.push([pathname + search, JSON.parse(String(init.body))]);
      return Promise.resolve(
        search === `?tag=t${String(tag)}`
          ? Response.json({ sections: ["chats"] })
          : Response.json({ code: "stale_version", message: "others now" }, { status: 412 }),
      );
    }
    if (pathname === "/api/settings/changes") {
      const { searchParams } = new URL(String(path), location.href);
      return Promise.resolve(
        Response.json({
          ...(searchParams.has("cursor") ? {} : { next_cursor: "older" }),
          items: [
            {
              at: "2026-12-31T15:51:40+01:00",
              by: "program",
              section: "knowledge",
              fields: ["knowledge_chunking.size", "knowledge_chunking.overlap"],
            },
          ],
        }),
      );
    }
    return Promise.resolve(
      pathname === "/api/settings/chats"
        ? Response.json({
            value: { chat_retention_days: days, prune_step_logs: true, nightly_backup: true },
            tag: "a",
          })
        : Response.json({ code: "internal_error", message: "no" }, { status: 500 }),
    );
  });
});
afterEach(() => {
  vi.restoreAllMocks();
  m.error.mockClear();
  m.info.mockClear();
  sent.length = 0;
});

function bringIn(text: string): void {
  host.querySelector<HTMLButtonElement>("[id='settings-import']")?.click();
  const files = new DataTransfer();
  files.items.add(new File([text], "mine.json"));
  m.pick.pop()?.(files.files);
}

const other = {
  settings_file: 1,
  app: "marotte",
  sections: { chats: { chat_retention_days: 3, later: 1 } },
  tables: { remembered: [{ name: "theme", value: "light" }] },
};
const changes = (): Response =>
  answer({
    changed: { chats: ["chat_retention_days"], engine: [] },
    after: { chats: { chat_retention_days: 3, prune_step_logs: true, nightly_backup: true } },
    unknown: { chats: 1 },
    tables: [{ name: "remembered", removed: 1, added: 1 }],
    warnings: [{ code: "save_deletes", field: "chats.chat_retention_days", count: 12 }],
  });

const shown = (): string[] | undefined => dialog()?.querySelector("dl")?.innerText.split("\n");
const press = (name: string): void => {
  dialog()?.querySelector<HTMLButtonElement>(`.uip-ask-${name}`)?.click();
};
const threeDays = (now: string): unknown =>
  expect.stringMatching(
    new RegExp(`^3 days, now ${now}\\. This deletes 12 chats and workflows\\. Nothing is deleted`),
  );

it("shows what a file changes, and sends it only after a yes to exactly that", async () => {
  check = changes;
  bringIn(JSON.stringify(other));
  await vi.waitFor(() => {
    expect(shown()).toEqual(["Theme", "light, now dark", "Days kept", threeDays("30 days")]);
  });
  expect(dialog()?.innerText).toContain("settings that this version does not know");
  press("cancel");
  await vi.waitFor(() => {
    expect(dialog()).toBeNull();
  });
  expect(sent).toEqual([]);

  bringIn(JSON.stringify(other));
  await vi.waitFor(() => {
    expect(dialog()).not.toBeNull();
  });
  days = 60; // somewhere else, while the question is open
  tag = 2;
  press("ok");
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("has just changed, so look at them again");
    expect(shown()).toContainEqual(threeDays("60 days"));
  });
  press("ok");
  await vi.waitFor(() => {
    expect(sent).toEqual([
      ["/api/settings/import?tag=t1", other],
      ["/api/settings/import?tag=t2", other],
    ]);
  });
  await vi.waitFor(() => {
    expect(dialog()).toBeNull();
  });
});

it.each([
  [
    "a file that the server refuses",
    (): Response =>
      Response.json({ code: "settings_file_foreign", message: "no" }, { status: 422 }),
    "mine.json is no file of marotte's settings that this version can read.",
  ],
  [
    "a file while the settings cannot be read",
    (): Response => Response.json({ code: "internal_error", message: "no" }, { status: 500 }),
    "mine.json was not read: marotte cannot read its settings right now. Try again.",
  ],
  [
    "a value that marotte does not take",
    (): Response => answer({ fields: { "chats.chat_retention_days": { code: "malformed" } } }),
    "mine.json has a value that marotte does not take: Days kept.",
  ],
  [
    "a section that cannot be read now",
    (): Response => answer({ changed: { engine: ["engine_heap_mib"] }, after: { engine: {} } }),
    "marotte cannot read its settings right now. Try again.",
  ],
  [
    "a file that is no JSON",
    answer,
    "mine.json is no file of marotte's settings that this version can read.",
    "a: 1",
  ],
])("takes in nothing of %s", async (_name, said, words, text?: string) => {
  check = said;
  bringIn(text ?? JSON.stringify(other));
  await vi.waitFor(() => {
    expect(m.error).toHaveBeenCalledWith(expect.stringContaining(words));
  });
  expect(sent).toEqual([]);
  expect(dialog()).toBeNull();
});

it("says that a file with the settings of now changes nothing", async () => {
  check = answer;
  bringIn(JSON.stringify(other));
  await vi.waitFor(() => {
    expect(m.info).toHaveBeenCalledWith(expect.stringContaining("nothing changes"));
  });
  expect(sent).toEqual([]);
});

it("lists what changed last by the names on the page", async () => {
  const box = host.querySelector<HTMLDetailsElement>("[id='settings-changes']");
  (box as HTMLDetailsElement).open = true;
  await vi.waitFor(() => {
    expect(box?.querySelector("li")?.textContent).toMatch(
      /Dec.*: Knowledge passage size, by a program$/,
    );
  });
  const more = box?.querySelector<HTMLButtonElement>("[id='settings-changes-more']");
  expect(more?.hidden).toBe(false);
  more?.click();
  await vi.waitFor(() => {
    expect(box?.querySelectorAll("li")).toHaveLength(2);
  });
  expect(more?.hidden).toBe(true);
});
