// The catalog read end to end: a config-template answer that lists a model twice reaches every
// picker's list (getCachedModels) once, under its first name, through the real reader and model-list.
import { describe, expect, it, vi } from "vitest";
import type * as ApiClient from "./api-client.js";
import type * as ContextUI from "./context-ui.js";
import type * as OutputStyle from "./output-style.js";
import type * as Roles from "./roles.js";
import type { ConfigTemplateResponse } from "./wire/types.gen.js";

let reply: ConfigTemplateResponse | null = null;
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTyped: vi.fn(() => Promise.resolve(reply)),
}));
vi.mock("./roles.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Roles>()),
  setCatalogModes: vi.fn(),
}));
vi.mock("./context-ui.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ContextUI>()),
  refreshContextUI: vi.fn(),
}));
vi.mock("./output-style.js", async (importOriginal) => ({
  ...(await importOriginal<typeof OutputStyle>()),
  setCatalogOutputStyles: vi.fn(),
}));

const { fetchCatalog } = await import("./session-catalog.js");
const { getCachedModels } = await import("./model-list.js");

describe("a catalogue that lists a model twice", () => {
  it("reaches the pickers' list once, under its first entry", async () => {
    reply = {
      catalog: "ready",
      modes: [],
      output_styles: [],
      models: [
        { id: "m1", name: "One" },
        { id: "model-a", name: "Model A" },
        { id: "m1", name: "One again" },
      ],
    };
    await fetchCatalog();
    expect(getCachedModels().map((m) => [m.model_id, m.model_name])).toEqual([
      ["m1", "One"],
      ["model-a", "Model A"],
    ]);
  });
});
