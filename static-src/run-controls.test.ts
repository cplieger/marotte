// The run-control vocabulary's own rules.

import { describe, it, expect } from "vitest";
import {
  CONTROL_LABEL,
  asRunVerb,
  offeredVerbs,
  refusalSentences,
  retryOutcomeText,
} from "./run-controls.js";

describe("narrowing a verb off the wire", () => {
  it("accepts every verb this client has a button for", () => {
    for (const verb of ["pause", "resume", "extend", "finish_loop", "cancel", "retry"] as const) {
      expect(asRunVerb(verb)).toBe(verb);
      expect(CONTROL_LABEL[verb]).toBeTruthy();
    }
  });

  // Prototype keys are the same hazard through a different door: `CONTROL_LABEL["toString"]` is
  // truthy.
  it("rejects a word it has no button for, prototype keys included", () => {
    for (const name of ["", "delete", "some_future_verb", "toString", "constructor"]) {
      expect(asRunVerb(name)).toBeUndefined();
    }
  });

  it("drops the verbs it cannot name and keeps the server's row order", () => {
    expect(offeredVerbs(["retry", "some_future_verb", "cancel"])).toEqual(["retry", "cancel"]);
    // The server sends destructive last; re-sorting here would be this module deciding a thing it
    // was just relieved of.
    expect(offeredVerbs(["resume", "cancel"])).toEqual(["resume", "cancel"]);
    expect(offeredVerbs([])).toEqual([]);
  });
});

describe("the refusal sentences", () => {
  it("orders them by verb so the list does not reshuffle between fetches", () => {
    const refused = {
      cancel: "cancel sentence",
      retry: "retry sentence",
      pause: "pause sentence",
    };
    expect(refusalSentences(refused)).toEqual([
      "retry sentence",
      "pause sentence",
      "cancel sentence",
    ]);
  });

  it("places the repeat verbs between resume and pause", () => {
    const refused = {
      pause: "pause sentence",
      finish_loop: "finish sentence",
      extend: "extend sentence",
      resume: "resume sentence",
    };
    expect(refusalSentences(refused)).toEqual([
      "resume sentence",
      "extend sentence",
      "finish sentence",
      "pause sentence",
    ]);
  });

  // A sentence for a verb this client cannot NAME is still shown: it is the server's prose about
  // the RUN, not about a button, and dropping it would leave a reader with an empty row and no
  // reason — which is the state the whole answer exists to end.
  it("keeps a sentence for a verb it has no button for, last", () => {
    expect(
      refusalSentences({ some_future_verb: "future sentence", retry: "retry sentence" }),
    ).toEqual(["retry sentence", "future sentence"]);
  });

  it("has nothing to say for an absent or empty refusal map", () => {
    expect(refusalSentences(undefined)).toEqual([]);
    expect(refusalSentences({})).toEqual([]);
    // An empty sentence is not a sentence: rendering it would produce a blank paragraph where the
    // buttons were.
    expect(refusalSentences({ pause: "" })).toEqual([]);
  });
});

describe("reporting a retry's outcome", () => {
  it("states how many steps a real retry reset", () => {
    expect(retryOutcomeText(5)).toBe("Retrying 5 steps");
  });

  // Singular, because "Retrying 1 steps" is the kind of line that makes a reader distrust the
  // number beside it.
  it("agrees with itself about one step", () => {
    expect(retryOutcomeText(1)).toBe("Retrying 1 step");
  });
});
