import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { decodeSections } from "./settings-calls.js";
import { agreesToDaysKept, whatGoes } from "./settings-fewer-days.js";
import { saveOne } from "./settings-save-one.js";

const dialog = (): HTMLDialogElement | null =>
  document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");
const press = (name: string): void => {
  dialog()?.querySelector<HTMLButtonElement>(`.uip-ask-${name}`)?.click();
};

/** What the server holds, and what it was sent. */
let days = 30;
let waits: string[] = [];
let check: () => Response;
const checked: unknown[] = [];
const saved: [tag: string | null, body: unknown][] = [];

beforeEach(() => {
  days = 30;
  waits = [];
  checked.length = 0;
  saved.length = 0;
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    const { pathname } = new URL(String(path), location.href);
    if (pathname.endsWith("/sections")) {
      return Promise.resolve(Response.json({ tag: "all", waits, sections: [] }));
    }
    if (pathname.endsWith("/check")) {
      checked.push(JSON.parse(String(init?.body)));
      return Promise.resolve(check());
    }
    if (init?.method === "PUT") {
      const tag = new Headers(init.headers).get("If-Match");
      saved.push([tag, JSON.parse(String(init.body))]);
      return Promise.resolve(
        tag === `"d${String(days)}"`
          ? Response.json({ value: {}, tag: "new" })
          : Response.json({ code: "stale_version", message: "another now" }, { status: 412 }),
      );
    }
    return Promise.resolve(
      Response.json({
        value: { chat_retention_days: days, nightly_backup: true },
        tag: `d${String(days)}`,
      }),
    );
  });
});
afterEach(() => {
  vi.restoreAllMocks();
});

const save = (n: number): Promise<boolean> =>
  saveOne("chats", "chat_retention_days", n, agreesToDaysKept);

const loses = (count: number): Response =>
  Response.json({
    warnings: [
      {
        code: "save_deletes",
        count,
        oldest_at: new Date(new Date().getFullYear(), 2, 3, 12).toISOString(),
      },
    ],
  });

it("says what goes and from when, and saves only what the person agrees to", async () => {
  check = () => loses(212);
  const refused = save(3);
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("Keep chats and workflows for 3 days?");
    expect(dialog()?.innerText).toMatch(
      /This deletes 212 chats and workflows, the oldest from (Mar 3|3 Mar)\. Nothing is deleted before tomorrow, \d{1,2}:\d{2}.*\. Until then you can set it back\./,
    );
  });
  press("cancel");
  expect(await refused).toBe(false);
  expect(saved).toEqual([]);

  const agreed = save(3);
  await vi.waitFor(() => {
    expect(dialog()).not.toBeNull();
  });
  press("ok");
  expect(await agreed).toBe(true);
  expect(checked[0]).toEqual({ value: { chat_retention_days: 3, nightly_backup: true } });
  expect(saved).toEqual([['"d30"', { value: { chat_retention_days: 3, nightly_backup: true } }]]);
});

it("asks again when somebody has changed the days since the question", async () => {
  check = () => loses(days);
  const agreed = save(3);
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("deletes 30 chats");
  });
  days = 60; // another page
  press("ok");
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("deletes 60 chats");
  });
  press("cancel");
  expect(await agreed).toBe(false);
  expect(saved.map(([tag]) => tag)).toEqual(['"d30"']);
});

it("asks nothing when nothing goes or a yes is still to come, and asks when nobody could count", async () => {
  check = () => Response.json({ warnings: [] });
  expect(await save(3)).toBe(true);

  waits = ["deletes"];
  check = () => loses(212);
  expect(await save(3)).toBe(true);

  waits = [];
  check = () => Response.json({ code: "internal_error", message: "no" }, { status: 500 });
  const agreed = save(3);
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain(
      "What is older goes then; how much could not be counted. Nothing is deleted before tomorrow",
    );
  });
  press("cancel");
  expect(await agreed).toBe(false);
});

it("says so when the list of the sections has no number", () => {
  const list = decodeSections({
    tag: "t",
    waits: ["deletes"],
    sections: [
      {
        name: "chats",
        effects: [],
        deletes: [{ field: "chat_retention_days", count: 2_147_483_647 }],
      },
    ],
  });
  expect(
    whatGoes("chats", list.losses.get("chat_retention_days") ?? { count: 0, oldestAt: null }),
  ).toContain("could not be counted");
});
