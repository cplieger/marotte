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
    const { pathname } = new URL(String(path), location.href);
    if (init?.method === "POST") {
      sent.push([pathname, JSON.parse(String(init.body))]);
      return Promise.resolve(Response.json({ sections: ["chats"] }));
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
            value: { chat_retention_days: 30, prune_step_logs: true, nightly_backup: true },
            tag: "a",
          })
        : pathname === "/api/settings/engine"
          ? Response.json({ code: "internal_error", message: "no" }, { status: 500 })
          : Response.json({ code: "not_found", message: "no" }, { status: 404 }),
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

const file = (chats: object, theme = "dark"): object => ({
  settings_file: 1,
  app: "marotte",
  sections: { chats },
  tables: { remembered: [{ name: "theme", value: theme }] },
});

it("shows what a file changes, and sends it only after a yes", async () => {
  const other = file({ chat_retention_days: -1, prune_step_logs: true, later: 1 }, "light");
  for (const press of ["cancel", "ok"]) {
    bringIn(JSON.stringify(other));
    await vi.waitFor(() => {
      expect(dialog()?.querySelector("dl")?.innerText.split("\n")).toEqual([
        "Theme",
        "light, now dark",
        "Days kept",
        "forever, now 30 days",
      ]);
    });
    expect(dialog()?.innerText).toContain("settings that this version does not know");
    expect(sent).toEqual([]);
    dialog()?.querySelector<HTMLButtonElement>(`.uip-ask-${press}`)?.click();
    await vi.waitFor(() => {
      expect(dialog()).toBeNull();
    });
  }
  await vi.waitFor(() => {
    expect(sent).toEqual([["/api/settings/import", other]]);
  });
});

it.each([
  ["no JSON", "a: 1"],
  ["the file of another app", JSON.stringify({ ...file({}), app: "knell" })],
  ["no sections", JSON.stringify({ app: "marotte" })],
  ["a section that marotte does not have", JSON.stringify({ app: "marotte", sections: { x: {} } })],
])("takes in nothing of %s", async (_name, text) => {
  bringIn(text);
  await vi.waitFor(() => {
    expect(m.error).toHaveBeenCalledWith(expect.stringContaining("mine.json is no file of"));
  });
  expect(sent).toEqual([]);
  expect(dialog()).toBeNull();
});

it("blames marotte and not the file when a section cannot be read", async () => {
  bringIn(JSON.stringify({ app: "marotte", sections: { engine: {} } }));
  await vi.waitFor(() => {
    expect(m.error).toHaveBeenCalledWith(
      "mine.json was not read: marotte cannot read its settings right now. Try again.",
    );
  });
  expect(sent).toEqual([]);
});

it("says that a file with the settings of now changes nothing", async () => {
  bringIn(JSON.stringify(file({ chat_retention_days: 30 })));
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
