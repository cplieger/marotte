import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { lostWays } from "./lost-store.js";

const dialog = (): HTMLDialogElement | null =>
  document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");
const press = (name: string): void => {
  dialog()?.querySelector<HTMLButtonElement>(`.uip-ask-${name}`)?.click();
};

let sent: string[] = [];
let ways: HTMLElement;

beforeEach(() => {
  sent = [];
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    sent.push(`${init?.method ?? "GET"} ${String(path)}`);
    return Promise.resolve(new Response(null, { status: 204 }));
  });
  ways = lostWays();
  document.body.append(ways);
});
afterEach(() => {
  ways.remove();
  vi.restoreAllMocks();
});

it("names the commands that bring a backup back", () => {
  expect(ways.textContent).toContain("marotte store backups");
  expect(ways.textContent).toContain("marotte store restore NAME NAME");
});

it("begins with nothing only after a yes that says what is gone", async () => {
  const fresh = ways.querySelector("button");
  expect(fresh?.textContent).toBe("Start fresh");
  fresh?.click();
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("no chats, no settings and no sign-ins");
  });
  press("cancel");
  await vi.waitFor(() => {
    expect(dialog()).toBeNull();
  });
  expect(sent).toEqual([]);

  fresh?.click();
  await vi.waitFor(() => {
    expect(dialog()).not.toBeNull();
  });
  press("ok");
  await vi.waitFor(() => {
    expect(sent).toHaveLength(1);
  });
  expect(sent[0]).toMatch(/^POST .*\/api\/store\/start-fresh$/);
});
