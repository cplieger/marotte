import { createRoot, effect } from "@cplieger/reactive";
import { describe, it, expect, beforeEach } from "vitest";

import { getEffortDefaultFor, restoreEffortDefaults } from "./session-context.js";

describe("the effort seed — the level a new chat opens on, per model", () => {
  // The seed is WRITTEN by the server, inside the set_effort command that justifies it, so this
  // module only ever adopts and reads it. There is no setter to test: a level the session refused
  // must not be remembered, and only the command knows whether it took.
  beforeEach(() => {
    restoreEffortDefaults({});
  });

  it("answers the level adopted for that model", () => {
    restoreEffortDefaults({ "model-a-5": "max" });
    expect(getEffortDefaultFor("model-a-5")).toBe("max");
  });

  it("keeps one level per model, so a pick on one retracts none of the others", () => {
    // The whole reason the seed is a map: one level for the app meant the only level remembered
    // anywhere was the one chosen most recently, so every other model silently reopened on its own
    // default tier.
    restoreEffortDefaults({ m1: "max", m2: "low" });

    expect(getEffortDefaultFor("m1")).toBe("max");
    expect(getEffortDefaultFor("m2")).toBe("low");
  });

  it("answers only for a model that has an entry", () => {
    restoreEffortDefaults({ "model-a-5": "max" });
    expect(getEffortDefaultFor("model-e-mini")).toBe("");
    expect(getEffortDefaultFor("")).toBe("");
  });

  it("an inherited member answers like a model with no entry", () => {
    // A model id is arbitrary text, and a bare record read hands back Object's own member for
    // `constructor` — which would reach the picker as a level.
    expect(getEffortDefaultFor("constructor")).toBe("");
    expect(getEffortDefaultFor("toString")).toBe("");
  });

  it("an absent payload leaves the cache alone", () => {
    // A settings document that says nothing about the seed is not a document saying nobody has
    // picked: nothing is remembered, so nothing is retracted.
    restoreEffortDefaults({ m1: "high" });
    restoreEffortDefaults(undefined);
    expect(getEffortDefaultFor("m1")).toBe("high");
  });
});

describe("a pick adopted from another tab or the kiro-cli terminal repaints its readers", () => {
  it("reruns an effect that read the level", () => {
    restoreEffortDefaults({ m1: "low" });
    const seen: string[] = [];
    const root = createRoot((dispose) => {
      effect(() => {
        seen.push(getEffortDefaultFor("m1"));
      });
      return dispose;
    });

    restoreEffortDefaults({ m1: "max" });
    root();

    expect(seen).toEqual(["low", "max"]);
  });
});
