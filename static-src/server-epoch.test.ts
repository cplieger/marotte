// The page's process as server-epoch.ts records it, with a counting sink in place of build-check.ts's
// (this file imports no banner), so a sink called twice or an epoch unbound by a blank answer fails.

import { afterEach, describe, expect, it } from "vitest";
import { _resetForTest, noteServerEpoch, setEpochChangeSink } from "./server-epoch.js";

const EPOCH_A = "0123456789abcdef";
const EPOCH_B = "fedcba9876543210";
const EPOCH_C = "1111111111111111";

let calls = 0;
setEpochChangeSink(() => {
  calls++;
});

afterEach(() => {
  calls = 0;
  _resetForTest();
});

describe("the page's process", () => {
  it("changes once: a third process and the page's own again call the sink no more", () => {
    noteServerEpoch(EPOCH_A);
    noteServerEpoch(EPOCH_B);
    noteServerEpoch(EPOCH_C);
    noteServerEpoch(EPOCH_A);
    noteServerEpoch(EPOCH_B);
    expect(calls).toBe(1);
  });

  it("is neither bound nor unbound by an answer naming no process", () => {
    noteServerEpoch("");
    noteServerEpoch(EPOCH_A);
    noteServerEpoch("");
    noteServerEpoch(EPOCH_A);
    expect(calls).toBe(0);
    noteServerEpoch(EPOCH_B);
    expect(calls).toBe(1);
  });
});
