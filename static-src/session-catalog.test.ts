// The ONE reader of `GET /api/config-template`.

import { describe, it, expect, beforeEach, vi } from "vitest";
import type { ConfigTemplateResponse } from "./wire/types.gen.js";
import type { ModelInfo, Session } from "./types.js";

const reads: string[] = [];
let reply: ConfigTemplateResponse | null = null;

vi.mock("./api-client.js", () => ({
  apiGetTyped: vi.fn((path: string) => {
    reads.push(path);
    return Promise.resolve(reply);
  }),
}));

// The sinks, recorded rather than driven: each owns its own behaviour, and what this file
// decides is which of them the one reader still reaches.
const mockSetCatalogModes = vi.fn();
const mockSetCatalogModels = vi.fn();
const mockSetCatalogPhase = vi.fn();
const mockRefreshContextUI = vi.fn();
const mockSetCatalogOutputStyles = vi.fn();
vi.mock("./roles.js", () => ({ setCatalogModes: mockSetCatalogModes }));
vi.mock("./model-list.js", () => ({
  setCatalogModels: mockSetCatalogModels,
  setCatalogPhase: mockSetCatalogPhase,
  MODEL_AUTO: "auto",
}));
vi.mock("./context-ui.js", () => ({ refreshContextUI: mockRefreshContextUI }));
vi.mock("./output-style.js", () => ({ setCatalogOutputStyles: mockSetCatalogOutputStyles }));

// The store's context-size table is REAL: the seed's whole mechanism is that the table is filled
// from the model descriptions this same answer carried, so a mock of it would pin the wiring and
// not the seed.
vi.mock("./store.js", { spy: true });

const store = await import("./store.js");
const { MODEL_CONTEXT_SIZES } = store;
const { fetchCatalog, rereadRefusedCatalog } = await import("./session-catalog.js");
const { BUS_CATALOG_MODELS, onBus } = await import("./bus.js");

/** A catalog answer with the lists the wire declares non-null. */
function catalog(over: Partial<ConfigTemplateResponse> = {}): ConfigTemplateResponse {
  return { catalog: "ready", modes: [], models: [], output_styles: [], ...over };
}

/** One model whose description states its window, which is the only place a context size is
 *  stated on this wire. */
function model(id: string, description = "200k context"): ConfigTemplateResponse["models"][number] {
  return { id, name: id, description };
}

/** A usage block whose only interesting field is the window size. */
function usage(contextSize: number): Session["usage"] {
  return {
    context_pct: 0,
    context_size: contextSize,
    credits: 0,
    last_turn_ms: 0,
  };
}

/** An active chat, with only the fields the seed reads. */
function session(over: Partial<Session> = {}): Session {
  return {
    id: "c1",
    model: "m-big",
    usage: usage(0),
    ...over,
  } as Session;
}

beforeEach(() => {
  reads.length = 0;
  reply = null;
  vi.mocked(store.getActive).mockReturnValue(undefined);
  // The table is module state shared with the real store, so each case starts from an empty one.
  MODEL_CONTEXT_SIZES.clear();
});

describe("the one catalog reader", () => {
  it("reads /api/config-template and seeds both vocabularies", async () => {
    reply = catalog({
      modes: [{ id: "vibe", name: "Default" }],
      models: [model("m-big")],
    });

    await fetchCatalog();

    expect(reads).toEqual(["/api/config-template"]);
    expect(mockSetCatalogModes).toHaveBeenCalledWith(reply.modes);
    expect(mockSetCatalogModels).toHaveBeenCalledTimes(1);
  });

  it("seeds the active chat's context size from the descriptions it just landed", async () => {
    // The first seed carried over from the deleted reader. Nothing else fills this: `usage_update`
    // has no emit site in any KAS build marotte has run against, so every chat file persists
    // `context_size: 0` and the client derives it from the model's description string.
    const active = session();
    vi.mocked(store.getActive).mockReturnValue(active);
    reply = catalog({ models: [model("m-big", "200k context")] });

    await fetchCatalog();

    expect(active.usage.context_size).toBe(200_000);
    expect(mockRefreshContextUI).toHaveBeenCalledWith(active);
  });

  // A model id is server text: one spelled like an Object.prototype member is just an unknown id.
  it("reads no window for a model id the prototype also names", async () => {
    const active = session({ model: "constructor" });
    vi.mocked(store.getActive).mockReturnValue(active);
    reply = catalog({ models: [model("m-big", "200k context")] });

    await fetchCatalog();

    expect(active.usage.context_size).toBe(0);
  });

  it("seeds a model whose id the prototype also names", async () => {
    const active = session({ model: "toString" });
    vi.mocked(store.getActive).mockReturnValue(active);
    reply = catalog({ models: [model("toString", "200k context")] });

    await fetchCatalog();

    expect(active.usage.context_size).toBe(200_000);
  });

  it("leaves a context size that is already stated alone", async () => {
    const active = session({
      usage: usage(111),
    });
    vi.mocked(store.getActive).mockReturnValue(active);
    reply = catalog({ models: [model("m-big", "200k context")] });

    await fetchCatalog();

    expect(active.usage.context_size).toBe(111);
  });

  it("repaints no pill when no chat is active", async () => {
    reply = catalog({ models: [model("m-big")] });

    await fetchCatalog();

    expect(mockRefreshContextUI).not.toHaveBeenCalled();
  });

  it("never replaces a landed vocabulary with an EMPTY list", async () => {
    // An empty list is the absence of a vocabulary rather than a value, and each list arrives empty
    // on its own — the effort tiers ride the model, and KAS resolves its model list asynchronously,
    // so a merely cold cache reports ready with nothing in it.
    reply = catalog();

    await fetchCatalog();

    expect(mockSetCatalogModes).not.toHaveBeenCalled();
    expect(mockSetCatalogModels).not.toHaveBeenCalled();
  });

  it("replaces the model list with an empty one when the server says every model is hidden", async () => {
    reply = catalog({ models_all_hidden: true });

    await fetchCatalog();

    expect(mockSetCatalogModels).toHaveBeenCalledWith([], "");
  });

  // A restarted server counts its catalog from its own start, so the stamp carries the epoch beside the version.
  it("stamps the model list with the epoch and the version", async () => {
    reply = catalog({
      models_all_hidden: true,
      subject: { kind: "catalog", ref: "", version: "7", epoch: "e2" },
    });

    await fetchCatalog();

    expect(mockSetCatalogModels).toHaveBeenCalledWith([], "e2/7");
  });

  it("hands the served output styles to the Settings select, and never an empty list", async () => {
    const styles = [{ id: "learning", name: "Learning", description: "Leaves code for you." }];
    reply = catalog({ output_styles: styles });
    await fetchCatalog();
    expect(mockSetCatalogOutputStyles).toHaveBeenCalledExactlyOnceWith(styles);

    mockSetCatalogOutputStyles.mockClear();
    reply = catalog();
    await fetchCatalog();
    expect(mockSetCatalogOutputStyles).not.toHaveBeenCalled();
  });

  it("carries the model's default effort tier, which a control silently loses", async () => {
    reply = catalog({
      models: [{ id: "m-big", name: "Big", default_effort_level: "high" }],
    });

    await fetchCatalog();

    const models = mockSetCatalogModels.mock.calls[0]?.[0] as ModelInfo[] | undefined;
    expect(models?.[0]?.default_effort_level).toBe("high");
  });

  it("carries the model's tier list, which the Run and Schedule forms offer", async () => {
    reply = catalog({
      models: [
        { id: "m-big", name: "Big", effort_tiers: ["low", "high"] },
        { id: "m-auto", name: "Auto", effort_tiers: [] },
      ],
    });

    await fetchCatalog();

    const models = mockSetCatalogModels.mock.calls[0]?.[0] as ModelInfo[] | undefined;
    expect(models?.[0]?.effort_tiers).toEqual(["low", "high"]);
    expect(models?.[1]).not.toHaveProperty("effort_tiers");
  });

  it("tells the bus once a model list lands, after the model list holds it", async () => {
    const seen: number[] = [];
    const off = onBus(BUS_CATALOG_MODELS, () => {
      seen.push(mockSetCatalogModels.mock.calls.length);
    });
    reply = catalog();
    await fetchCatalog();
    expect(seen).toEqual([]);
    reply = catalog({ models: [model("m-big")] });
    await fetchCatalog();
    off();
    expect(seen).toEqual([1]);
  });

  it("carries whether the model's thinking can be turned off", async () => {
    reply = catalog({
      models: [
        { id: "m-think", name: "Think", thinking_toggleable: true },
        { id: "m-fixed", name: "Fixed" },
      ],
    });

    await fetchCatalog();

    // The slider's Off stop keys on this field alone.
    const models = mockSetCatalogModels.mock.calls[0]?.[0] as ModelInfo[] | undefined;
    expect(models?.[0]?.thinking_toggleable).toBe(true);
    expect(models?.[1]?.thinking_toggleable).toBeUndefined();
  });

  it("carries whether the model starts with thinking off", async () => {
    reply = catalog({
      models: [
        { id: "m-off", name: "Off", thinking_toggleable: true, thinking_default_off: true },
        { id: "m-on", name: "On", thinking_toggleable: true },
      ],
    });

    await fetchCatalog();

    // The slider reads this when the chat chose nothing and the session reported nothing.
    const models = mockSetCatalogModels.mock.calls[0]?.[0] as ModelInfo[] | undefined;
    expect(models?.[0]?.thinking_default_off).toBe(true);
    expect(models?.[1]?.thinking_default_off).toBeUndefined();
  });
});

describe("the engine's return", () => {
  it("re-asks a catalog whose newest read was refused, and not one that answered", async () => {
    vi.useFakeTimers();
    try {
      reply = catalog({ catalog: "unavailable" });
      const loop = fetchCatalog();
      await vi.advanceTimersByTimeAsync(0);
      expect(reads, "the refused read").toEqual(["/api/config-template"]);
      reply = catalog({ models: [model("m-big")] });
      rereadRefusedCatalog();
      await vi.advanceTimersByTimeAsync(0);
      expect(reads, "re-asked at once, before the retry's wait").toHaveLength(2);
      await vi.runAllTimersAsync();
      await loop;
      const before = reads.length;
      rereadRefusedCatalog();
      await vi.advanceTimersByTimeAsync(0);
      expect(reads, "a catalog that answered is not re-asked").toHaveLength(before);
    } finally {
      vi.useRealTimers();
    }
  });
});
