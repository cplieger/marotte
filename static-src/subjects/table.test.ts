// The subject table: every kind the server registers (the generated list) has one entry, which is
// both its digest arms (whether the page holds the projection a stamp certifies, and the read a
// moved stamp earns), and a kind this page does not know has none.
import { describe, expect, it } from "vitest";

import { SUBJECT_KINDS } from "../wire/topics.gen.js";
import { subjectEntry } from "./table.js";

describe("the subject table", () => {
  it("has exactly one entry per generated kind", () => {
    for (const kind of SUBJECT_KINDS) {
      const entry = subjectEntry(kind);
      expect(entry, `${kind} has an entry`).toBeDefined();
      expect(typeof entry?.held, `${kind} answers whether its projection is held`).toBe("function");
      expect(typeof entry?.read, `${kind} names the read a moved stamp earns`).toBe("function");
    }
  });

  it("answers no entry for a kind the server does not register, nor an inherited name", () => {
    expect(subjectEntry("probe_unregistered")).toBeUndefined();
    expect(subjectEntry("constructor")).toBeUndefined();
    expect(subjectEntry("run"), "the run store's subjects are not digest kinds").toBeUndefined();
    expect(subjectEntry("run_passes")).toBeUndefined();
  });
});
