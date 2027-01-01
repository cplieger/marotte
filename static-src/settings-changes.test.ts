import { afterAll, beforeAll, beforeEach, expect, it, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import { initSettingsChanges } from "./settings-changes.js";

const host = document.createElement("div");

beforeAll(() => {
  const general = new DOMParser()
    .parseFromString(indexHtml, "text/html")
    .querySelector('[data-settings-panel="general"]');
  host.append(document.importNode(general as Element, true));
  document.body.append(host);
  initSettingsChanges();
});
beforeEach(() => {
  vi.spyOn(globalThis, "fetch").mockImplementation((path) => {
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
  });
});
afterAll(() => {
  host.remove();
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
