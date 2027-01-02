// Settings > General "Days kept" and "Keep forever" over the shipped markup: what a change saves. A wrong number here
// deletes chats.
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import indexHtml from "../static/index.html?raw";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { settingsAsShown } from "./persist.js";
import { applyGeneralPanel, initGeneralPanelControls } from "./settings.js";
import { agreesToDaysKept } from "./settings-fewer-days.js";
import type * as Persist from "./persist.js";
import type * as SaveOne from "./settings-save-one.js";

const m = vi.hoisted(() => ({ saveOne: vi.fn(() => Promise.resolve(true)) }));
vi.mock("./persist.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Persist>()),
  settingsAsShown: vi.fn(() => null),
}));

vi.mock("./settings-save-one.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SaveOne>()),
  saveOne: m.saveOne,
}));

const host = document.createElement("div");

beforeAll(() => {
  const page = new DOMParser().parseFromString(indexHtml, "text/html");
  const general = page.querySelector('[data-settings-panel="general"]');
  if (general === null) {
    throw new Error("index.html has no General panel");
  }
  host.appendChild(document.importNode(general, true));
  document.body.appendChild(host);
  initGeneralPanelControls();
});

afterAll(() => {
  host.remove();
});

function box(id: string): HTMLInputElement {
  const b = host.querySelector<HTMLInputElement>(`input[id='${id}']`);
  if (b === null) {
    throw new Error(`no #${id} in the General panel`);
  }
  return b;
}

const days = (): HTMLInputElement => box("chat-retention-days");
const forever = (): HTMLInputElement => box("chat-retention-forever");

function stored(n: number): void {
  const s = settingsPayload({ chat_retention_days: n });
  vi.mocked(settingsAsShown).mockReturnValue(s);
  applyGeneralPanel(s);
}

function change(b: HTMLInputElement): void {
  b.dispatchEvent(new Event("change"));
}

beforeEach(() => {
  m.saveOne.mockClear();
});

/** What the last change saved. */
const saved = (): unknown =>
  (m.saveOne.mock.lastCall as unknown as unknown[] | undefined)?.slice(0, 3);
const keeps = (n: number): unknown[] => ["chats", "chat_retention_days", n];

async function keepForever(on: boolean): Promise<void> {
  forever().checked = on;
  change(forever());
  if (on) {
    stored(-1);
  } else {
    await Promise.resolve(); // the question before fewer days
  }
}

describe("Days kept", () => {
  // First, while the page has met no number of days.
  it("starts at the most days it offers when Keep forever goes off", async () => {
    stored(-1);
    await keepForever(false);
    expect(saved()).toEqual(keeps(90));
    expect(days().value).toBe("90");
  });

  it.each(["", "-3", "2.5", "1e-324"])(
    "saves nothing for %j, and shows the stored days again",
    (typed) => {
      stored(14);
      days().value = typed;
      change(days());
      expect(m.saveOne).not.toHaveBeenCalled();
      expect(days().value).toBe("14");
    },
  );

  it.each([0, 30])("saves %i, and asks the server what goes by it", (n) => {
    stored(14);
    days().value = String(n);
    change(days());
    expect(saved()).toEqual(keeps(n));
    expect((m.saveOne.mock.lastCall as unknown as unknown[])[3]).toBe(agreesToDaysKept);
  });

  it("shows the days of before when they are not saved", async () => {
    stored(14);
    m.saveOne.mockResolvedValue(false);
    days().value = "3";
    change(days());
    await vi.waitFor(() => {
      expect(days().value).toBe("14");
    });
    stored(-1);
    await keepForever(false);
    await vi.waitFor(() => {
      expect(forever().checked).toBe(true);
    });
    m.saveOne.mockResolvedValue(true);
  });

  it("goes back to the days before Keep forever, whatever the box holds", async () => {
    stored(14);
    await keepForever(true);
    days().value = "";
    await keepForever(false);
    expect(saved()).toEqual(keeps(14));
    expect(days().value).toBe("14");
  });

  it("goes back to the days another device chose while the box was in use", async () => {
    stored(0);
    days().focus();
    stored(30);
    days().blur();
    await keepForever(true);
    await keepForever(false);
    expect(saved()).toEqual(keeps(30));
  });

  it("goes back to the days typed right before Keep forever", async () => {
    stored(14);
    days().value = "60";
    change(days());
    await keepForever(true);
    await keepForever(false);
    expect(saved()).toEqual(keeps(60));
  });
});
