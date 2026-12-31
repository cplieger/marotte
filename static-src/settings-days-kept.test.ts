// Settings > General "Days kept" and "Keep forever" over the shipped markup: what a change saves. A wrong number here
// deletes chats.
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import indexHtml from "../static/index.html?raw";
import { settingsPayload } from "./__test-helpers__/settings.js";
import { patchSettings, settingsAsShown } from "./persist.js";
import { applyGeneralPanel, initGeneralPanelControls } from "./settings.js";
import type * as Persist from "./persist.js";

vi.mock("./persist.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Persist>()),
  patchSettings: vi.fn(() => Promise.resolve({ outcome: "saved" })),
  settingsAsShown: vi.fn(() => null),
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
  vi.mocked(patchSettings).mockClear();
});

/** What the last change saved. */
const saved = (): unknown => vi.mocked(patchSettings).mock.lastCall?.[0];

function keepForever(on: boolean): void {
  forever().checked = on;
  change(forever());
  if (on) {
    stored(-1);
  }
}

describe("Days kept", () => {
  // First, while the page has met no number of days.
  it("starts at the most days it offers when Keep forever goes off", () => {
    stored(-1);
    keepForever(false);
    expect(saved()).toEqual({ chat_retention_days: 90 });
    expect(days().value).toBe("90");
  });

  it.each(["", "-3", "2.5", "1e-324"])(
    "saves nothing for %j, and shows the stored days again",
    (typed) => {
      stored(14);
      days().value = typed;
      change(days());
      expect(patchSettings).not.toHaveBeenCalled();
      expect(days().value).toBe("14");
    },
  );

  it.each([0, 30])("saves %i", (n) => {
    stored(14);
    days().value = String(n);
    change(days());
    expect(saved()).toEqual({ chat_retention_days: n });
  });

  it("goes back to the days before Keep forever, whatever the box holds", () => {
    stored(14);
    keepForever(true);
    days().value = "";
    keepForever(false);
    expect(saved()).toEqual({ chat_retention_days: 14 });
    expect(days().value).toBe("14");
  });

  it("goes back to the days another device chose while the box was in use", () => {
    stored(0);
    days().focus();
    stored(30);
    days().blur();
    keepForever(true);
    keepForever(false);
    expect(saved()).toEqual({ chat_retention_days: 30 });
  });

  it("goes back to the days typed right before Keep forever", () => {
    stored(14);
    days().value = "60";
    change(days());
    keepForever(true);
    keepForever(false);
    expect(saved()).toEqual({ chat_retention_days: 60 });
  });
});
