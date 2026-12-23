import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { setupWorker } from "msw/browser";
import { settingsPayload } from "./__test-helpers__/settings.js";
import type { ModelInfo } from "./types.js";
import type { ModelPicker } from "./wire/types.gen.js";

import { ManageModelsSlot, arrangeModels, shownModels } from "./model-picker-row.js";

// A write's answer refetches the settings it changed (persist.ts); nothing here reads them.
const worker = setupWorker(http.get("/api/settings", () => HttpResponse.json(settingsPayload({}))));
let sent: unknown[] = [];

beforeAll(async () => {
  await worker.start({ quiet: true, onUnhandledFrame: "error" });
});

afterEach(() => {
  worker.resetHandlers();
  sent = [];
  document.body.replaceChildren();
});

afterAll(async () => {
  const kept: unknown[] = [];
  kept.push(worker.stop());
  await Promise.all(kept);
});

/** Answers each write with the list it asked for, and records the body. */
function echo(): void {
  worker.use(
    http.put("/api/model-picker", async ({ request }) => {
      const body = (await request.json()) as Partial<ModelPicker>;
      sent.push(body);
      return HttpResponse.json({ hidden: body.hidden ?? [], order: body.order ?? [] });
    }),
  );
}

const catalog: ModelInfo[] = [
  { model_id: "auto", model_name: "Auto" },
  { model_id: "model-k", model_name: "Kilo", is_default: true },
  { model_id: "model-a", model_name: "Alpha" },
  { model_id: "model-b", model_name: "Bravo" },
  { model_id: "model-c", model_name: "Charlie" },
];

const ids = (models: readonly ModelInfo[]): string[] => models.map((m) => m.model_id);

describe("arrangeModels and shownModels", () => {
  it("puts the pinned and unordered models first, then the account's order", () => {
    const picker = { hidden: [], order: ["model-c", "model-k", "model-a"] };
    expect(ids(arrangeModels(catalog, picker))).toEqual([
      "auto",
      "model-k",
      "model-b",
      "model-c",
      "model-a",
    ]);
  });

  it("keeps a hidden model the chat is on, and every pinned one", () => {
    const picker = { hidden: ["auto", "model-k", "model-a", "model-b"], order: [] };
    expect(ids(shownModels(catalog, picker, "model-b"))).toEqual([
      "auto",
      "model-k",
      "model-b",
      "model-c",
    ]);
  });
});

describe("the Manage models panel", () => {
  function mount(picker: ModelPicker): { settled: ReturnType<typeof vi.fn> } {
    const card = document.createElement("div");
    const main = document.createElement("div");
    const after = document.createElement("div");
    main.append(after);
    card.append(main);
    document.body.append(card);
    const settled = vi.fn();
    new ManageModelsSlot(settled).sync({ card, main, after }, picker, catalog);
    return { settled };
  }

  function row(id: string): HTMLElement {
    const found = document.querySelector<HTMLElement>(`#model-picker-panel [data-model="${id}"]`);
    expect(found, `a row for ${id}`).not.toBeNull();
    return found as HTMLElement;
  }

  it("hides a model by writing the whole hidden list", async () => {
    echo();
    const { settled } = mount({ hidden: ["model-a"], order: [] });
    row("model-c").querySelector<HTMLInputElement>('input[type="checkbox"]')?.click();
    await vi.waitFor(() => {
      expect(settled).toHaveBeenCalled();
    });
    expect(sent).toEqual([{ hidden: ["model-a", "model-c"] }]);
  });

  it("moves a model by writing the whole order", async () => {
    echo();
    const { settled } = mount({ hidden: [], order: [] });
    row("model-c")
      .querySelector<HTMLButtonElement>('button[aria-label="Move Charlie up"]')
      ?.click();
    await vi.waitFor(() => {
      expect(settled).toHaveBeenCalled();
    });
    expect(sent).toEqual([{ order: ["model-a", "model-c", "model-b"] }]);
  });

  // model-x is in the account's order but not this client's catalog, and the pinned model-k is never movable here.
  it("keeps each saved id this client cannot move at its place in the order", async () => {
    echo();
    const { settled } = mount({
      hidden: [],
      order: ["model-c", "model-x", "model-a", "model-k", "model-b"],
    });
    row("model-c")
      .querySelector<HTMLButtonElement>('button[aria-label="Move Charlie down"]')
      ?.click();
    await vi.waitFor(() => {
      expect(settled).toHaveBeenCalled();
    });
    expect(sent).toEqual([{ order: ["model-a", "model-x", "model-c", "model-k", "model-b"] }]);
  });

  it("fixes Kiro's default and Auto in place, always shown", () => {
    mount({ hidden: [], order: [] });
    for (const id of ["auto", "model-k"]) {
      const box = row(id).querySelector<HTMLInputElement>('input[type="checkbox"]');
      expect(box?.checked).toBe(true);
      expect(box?.disabled).toBe(true);
      for (const btn of row(id).querySelectorAll<HTMLButtonElement>("button")) {
        expect(btn.hidden).toBe(true);
      }
    }
  });
});
