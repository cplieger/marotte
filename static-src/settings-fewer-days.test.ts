import { afterEach, expect, it, vi } from "vitest";
import { agreesToFewerDays } from "./settings-fewer-days.js";

const dialog = (): HTMLDialogElement | null =>
  document.querySelector<HTMLDialogElement>("dialog.uip-ask[open]");

/** The body of the check sent. */
let checked: unknown;

function serve(check: () => Response): void {
  vi.spyOn(globalThis, "fetch").mockImplementation((path, init) => {
    if (String(path).endsWith("/check")) {
      checked = JSON.parse(String(init?.body));
      return Promise.resolve(check());
    }
    return Promise.resolve(
      Response.json({ value: { chat_retention_days: 30, nightly_backup: true }, tag: "a" }),
    );
  });
}

afterEach(() => {
  vi.restoreAllMocks();
});

it("says what goes a day later and saves only what the person agrees to", async () => {
  const oldest = new Date(new Date().getFullYear(), 2, 3, 12).toISOString();
  serve(() =>
    Response.json({ warnings: [{ code: "save_deletes", count: 212, oldest_at: oldest }] }),
  );
  for (const [press, want] of [
    ["cancel", false],
    ["ok", true],
  ] as const) {
    const agreed = agreesToFewerDays(3);
    await vi.waitFor(() => {
      expect(dialog()?.innerText).toContain("Keep chats and workflows for 3 days?");
      expect(dialog()?.innerText).toMatch(
        /A day from now this deletes 212 chats and workflows, the oldest from (Mar 3|3 Mar)\. Until then you can set it back\./,
      );
    });
    dialog()?.querySelector<HTMLButtonElement>(`.uip-ask-${press}`)?.click();
    expect(await agreed).toBe(want);
  }
  expect(checked).toEqual({ value: { chat_retention_days: 3, nightly_backup: true } });
});

it("asks nothing when nothing goes, and still asks when nobody could count", async () => {
  serve(() => Response.json({ warnings: [] }));
  expect(await agreesToFewerDays(3)).toBe(true);

  serve(() => Response.json({ code: "internal_error", message: "no" }, { status: 500 }));
  const agreed = agreesToFewerDays(3);
  await vi.waitFor(() => {
    expect(dialog()?.innerText).toContain("could not be counted");
  });
  dialog()?.querySelector<HTMLButtonElement>(".uip-ask-cancel")?.click();
  expect(await agreed).toBe(false);
});
