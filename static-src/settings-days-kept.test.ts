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
  days().value = days().defaultValue;
});

describe("Days kept", () => {
  it.each(["", "-3", "2.5"])("saves nothing for %j, and shows the stored days again", (typed) => {
    stored(14);
    days().value = typed;
    change(days());
    expect(patchSettings).not.toHaveBeenCalled();
    expect(days().value).toBe("14");
  });

  it.each([0, 30])("saves %i", (n) => {
    stored(14);
    days().value = String(n);
    change(days());
    expect(vi.mocked(patchSettings).mock.calls[0]?.[0]).toEqual({ chat_retention_days: n });
  });

  it("starts at the most days it offers when Keep forever goes off", () => {
    stored(-1);
    forever().checked = false;
    change(forever());
    expect(vi.mocked(patchSettings).mock.calls[0]?.[0]).toEqual({ chat_retention_days: 90 });
    expect(days().max).toBe("90");
  });

  it("does not take an emptied box for 0 when Keep forever goes off", () => {
    stored(14);
    forever().checked = true;
    change(forever());
    days().value = "";
    forever().checked = false;
    change(forever());
    expect(vi.mocked(patchSettings).mock.calls[1]?.[0]).toEqual({ chat_retention_days: 14 });
  });
});
