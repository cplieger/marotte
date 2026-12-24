import { describe, it, expect } from "vitest";
import { bandAround, gapTurnAt, isTurnGap, viewItems } from "./card-band.js";
import { TURN_GAP_PX } from "./block-heights.js";

const ids = ["a", "b", "c", "d", "e", "f", "g"];
const flat = (): number => 100;

describe("bandAround", () => {
  it("grows each side until its priced height reaches the reach", () => {
    // One card plus its gap is 112px, so two reach 200px.
    expect(bandAround(ids, 3, 200, flat)).toEqual({ from: 1, to: 6 });
  });

  it("stops at either end of the list", () => {
    expect(bandAround(ids, 0, 10_000, flat)).toEqual({ from: 0, to: ids.length });
    expect(bandAround(ids, 6, 1, flat)).toEqual({ from: 5, to: 7 });
  });

  it("holds only the anchor at no reach", () => {
    expect(bandAround(ids, 2, 0, flat)).toEqual({ from: 2, to: 3 });
  });
});

describe("viewItems", () => {
  it("keeps banded turns and stands each other run in one gap priced with its inner gaps", () => {
    const turns = ids.map((id) => ({ id }));
    const items = viewItems(turns, new Set(["c", "d"]), (id) => (id === "a" ? 50 : 100));
    const shape = items.map((i) => (isTurnGap(i) ? { gap: i.turnIDs, px: i.px } : i.id));
    expect(shape).toEqual([
      { gap: ["a", "b"], px: 150 + TURN_GAP_PX },
      "c",
      "d",
      { gap: ["e", "f", "g"], px: 300 + 2 * TURN_GAP_PX },
    ]);
  });

  it("keys a gap by its first turn, so a run that grows at its end keeps its box", () => {
    const short = viewItems([{ id: "a" }, { id: "b" }, { id: "c" }], new Set(["c"]), flat);
    const long = viewItems(
      [{ id: "a" }, { id: "b" }, { id: "x" }, { id: "c" }],
      new Set(["c"]),
      flat,
    );
    const key = (items: readonly object[]): string | undefined => {
      const first = items[0];
      return first !== undefined && isTurnGap(first) ? first.key : undefined;
    };
    expect(key(long)).toBe(key(short));
  });

  it("draws no gap when every turn is banded", () => {
    expect(viewItems([{ id: "a" }, { id: "b" }], new Set(["a", "b"]), flat).some(isTurnGap)).toBe(
      false,
    );
  });
});

describe("gapTurnAt", () => {
  it("answers the turn priced at an offset, each card owning the gap below it", () => {
    expect(gapTurnAt(["a", "b", "c"], 0, flat)).toBe("a");
    expect(gapTurnAt(["a", "b", "c"], 100 + TURN_GAP_PX - 1, flat)).toBe("a");
    expect(gapTurnAt(["a", "b", "c"], 100 + TURN_GAP_PX, flat)).toBe("b");
  });

  it("answers the last turn past the end", () => {
    expect(gapTurnAt(["a", "b"], 10_000, flat)).toBe("b");
  });
});
