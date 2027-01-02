// A step's reader of the run log is told of its own step's frames and of no other step's, and reads
// that step's turns in the order they opened.

import { describe, it, expect, afterEach } from "vitest";
import { effect } from "@cplieger/reactive";
import type { Entry } from "./types.js";
import {
  applyRunDelta,
  appendRunEntry,
  forgetRun,
  openRunEntry,
  openRunTurn,
  runStepHoles,
  runStepSwitches,
  runStepTurns,
} from "./run-store.js";

const WF = "wf_step_log";
const A = "wf:lane-a:build";
const B = "wf:lane-b:build";

function turnOpen(turn: string, path: string, n: number): Entry {
  return {
    id: `${turn}-0`,
    turn,
    lane: "",
    kind: "turn_open",
    seq: 0,
    ts: 0,
    payload: { source: "workflow_step", node_path: path, n },
  };
}

function text(turn: string, seq: number): Entry {
  return { id: `${turn}-${String(seq)}`, turn, lane: "", kind: "text", seq, ts: 0, payload: {} };
}

/** How many times an effect reading `path`'s turns runs while `act` writes the log. */
function passesOver(path: string, act: () => void): number {
  let passes = 0;
  const stop = effect(() => {
    runStepTurns(WF, path);
    passes++;
  });
  passes = 0;
  act();
  stop();
  return passes;
}

afterEach(() => {
  forgetRun(WF);
});

describe("a step's view of the run log", () => {
  it("runs for its own step's frames and not for another step's", () => {
    openRunTurn(WF, turnOpen("ta", A, 1));
    openRunTurn(WF, turnOpen("tb", B, 2));
    openRunEntry(WF, { turn: "tb", id: "tb-1", kind: "text", text: "", n: 0, lane: "" });

    expect(
      passesOver(A, () => {
        for (let n = 1; n <= 50; n++) {
          applyRunDelta(WF, "tb", "tb-1", "", n, "x");
        }
        appendRunEntry(WF, text("tb", 1));
      }),
    ).toBe(0);
    expect(
      passesOver(B, () => {
        appendRunEntry(WF, text("tb", 2));
      }),
    ).toBe(1);
  });

  it("holds the step's turns in their opened order, whatever order they arrive in", () => {
    openRunTurn(WF, turnOpen("t3", A, 3));
    openRunTurn(WF, turnOpen("t2", B, 2));
    openRunTurn(WF, turnOpen("t1", A, 1));

    expect(runStepTurns(WF, A).map(([id]) => id)).toEqual(["t1", "t3"]);
    expect(runStepTurns(WF, B).map(([id]) => id)).toEqual(["t2"]);
  });

  it("names a hole in its own turns, telling its reader", () => {
    openRunTurn(WF, turnOpen("ta", A, 1));
    openRunTurn(WF, turnOpen("tb", B, 2));

    expect(
      passesOver(A, () => {
        appendRunEntry(WF, text("ta", 5));
      }),
    ).toBe(1);
    expect(runStepHoles(WF, A)).toEqual(["ta"]);
    expect(runStepHoles(WF, B)).toEqual([]);
  });
});

describe("the model switch in force on a step", () => {
  const fallback = (turn: string, seq: number, payload: object, lane = ""): Entry => ({
    id: `${turn}-${String(seq)}`,
    turn,
    lane,
    kind: "model_fallback",
    seq,
    ts: 0,
    payload: { trigger: "refusal", ...payload },
  });
  const held = (path: string): unknown => runStepSwitches(WF).get(path);

  it("is the step's newest applied one, never a decline, a retry or its sub-agent's", () => {
    openRunTurn(WF, turnOpen("ta", A, 1));
    expect(held(A)).toBeUndefined();
    appendRunEntry(WF, fallback("ta", 1, { from: "a", to: "b", scope: "session" }));
    appendRunEntry(WF, fallback("ta", 2, { from: "b", to: "c", scope: "session" }));
    appendRunEntry(WF, fallback("ta", 3, { from: "c", reason: "noServedTarget" }));
    appendRunEntry(WF, fallback("ta", 4, { from: "c", to: "c" }));
    appendRunEntry(WF, fallback("ta", 5, { from: "x", to: "y" }, "sub-1"));
    expect(held(A)).toEqual({ from: "b", to: "c" });
    expect(held(B)).toBeUndefined();
  });

  it("outlives its turn only when it holds for the session", () => {
    openRunTurn(WF, turnOpen("ta", A, 1));
    openRunTurn(WF, turnOpen("tb", B, 2));
    appendRunEntry(WF, fallback("ta", 1, { from: "a", to: "b", scope: "session" }));
    appendRunEntry(WF, fallback("tb", 1, { from: "a", to: "b", scope: "turn" }));
    openRunTurn(WF, turnOpen("ta2", A, 3));
    openRunTurn(WF, turnOpen("tb2", B, 4));
    expect(held(A)).toEqual({ from: "a", to: "b" });
    expect(held(B)).toBeUndefined();
  });

  it("wakes its reader when it moves and not for a step's text", () => {
    openRunTurn(WF, turnOpen("ta", A, 1));
    let passes = 0;
    const stop = effect(() => {
      runStepSwitches(WF);
      passes++;
    });
    passes = 0;
    appendRunEntry(WF, text("ta", 1));
    expect(passes).toBe(0);
    appendRunEntry(WF, fallback("ta", 2, { from: "a", to: "b" }));
    expect(passes).toBe(1);
    stop();
  });
});
