// Every generated subject kind has one golden case and a shown holder, and every holder's scenario
// has its delivery file beside this one.
import { describe, expect, it } from "vitest";

import { GOLDEN, HOLDERS } from "../__test-helpers__/subject-delivery.js";
import { SUBJECT_KINDS } from "../wire/topics.gen.js";

const files = Object.keys(import.meta.glob("./*.test.ts"));

describe("subject-delivery coverage", () => {
  it("has one golden case and one holder for every generated kind", () => {
    expect(
      GOLDEN.map((c) => c.kind),
      "the golden lists every generated kind once",
    ).toEqual([...SUBJECT_KINDS]);
    expect(Object.keys(HOLDERS).sort(), "every generated kind names its shown holder").toEqual(
      [...SUBJECT_KINDS].sort(),
    );
  });

  it("runs every holder's scenario in its own file", () => {
    const scenarios = [...new Set(Object.values(HOLDERS).map((h) => h.scenario))].sort();
    expect(
      files.filter((f) => f !== "./kinds.test.ts").sort(),
      "one subject-delivery/<scenario>.test.ts per holder scenario",
    ).toEqual(scenarios.map((s) => `./${s}.test.ts`));
  });
});
