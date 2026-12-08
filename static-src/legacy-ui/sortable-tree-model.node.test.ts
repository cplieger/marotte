import { describe, expect, it, vi } from "vitest";

import {
  indent,
  groupingsFor,
  makeGroup,
  moveDown,
  moveTo,
  moveUp,
  outdent,
  slotsFor,
} from "./sortable-tree-model.js";
import type { Refuse, Tree, TreeGroup } from "./sortable-tree-model.js";

import {
  TOO_DEEP,
  TOO_MANY,
  TWO_EVENTS,
  fixture,
  stateAlone,
  group,
  make,
  refuse,
  row,
} from "./__test-helpers__/sortable-tree-fixture.js";

function groups(g: TreeGroup): TreeGroup[] {
  return [g, ...g.children.flatMap((c) => (c.kind === "group" ? groups(c) : []))];
}

function ids(tree: Tree, groupId: string): string[] {
  const g = groups(tree).find((x) => x.id === groupId);
  if (g === undefined) {
    throw new Error(`no group ${groupId}`);
  }
  return g.children.map((c) => c.id);
}

function moved(outcome: ReturnType<typeof moveTo>): Tree {
  if (outcome.kind !== "moved") {
    throw new Error(`refused: ${outcome.reason}`);
  }
  return outcome.tree;
}

describe("moving a row or a group", () => {
  it("reorders inside a group", () => {
    const tree = moved(moveTo(fixture(), "st:a", "or:1", 1, refuse));
    expect(ids(tree, "or:1")).toEqual(["st:b", "st:a", "and:2"]);
  });

  it("moves into a nested group and reports the landing depth", () => {
    const out = moveTo(fixture(), "st:overage", "and:2", 0, refuse);
    expect(out).toMatchObject({ kind: "moved", at: { parentId: "and:2", index: 0, depth: 2 } });
    const tree = moved(out);
    expect(ids(tree, "and:2")).toEqual(["st:overage", "st:c", "or:3"]);
    expect(ids(tree, "and:root")).not.toContain("st:overage");
  });

  it("moves out of a nested group", () => {
    const tree = moved(moveTo(fixture(), "st:c", "and:root", 1, refuse));
    expect(ids(tree, "and:root").slice(0, 3)).toEqual(["ev:pr", "st:c", "st:overage"]);
    expect(ids(tree, "and:2")).toEqual(["or:3"]);
  });

  it("moves between nested groups", () => {
    const tree = moved(moveTo(fixture(), "st:d", "or:1", 0, refuse));
    expect(ids(tree, "or:1")[0]).toBe("st:d");
    expect(ids(tree, "or:3")).toEqual(["and:4"]);
  });

  it("nests a whole group, its members with it", () => {
    const tree = moved(moveTo(fixture(), "or:3", "or:1", 0, refuse));
    expect(ids(tree, "or:1")).toEqual(["or:3", "st:a", "st:b", "and:2"]);
    expect(ids(tree, "or:3")).toEqual(["st:d", "and:4"]);
    expect(ids(tree, "and:2")).toEqual(["st:c"]);
  });

  it("leaves the tree it was given unchanged", () => {
    const tree = fixture();
    const before = structuredClone(tree);
    moved(moveTo(tree, "st:d", "or:1", 0, refuse));
    expect(tree).toEqual(before);
  });

  it("keeps every group the move does not change as the same object", () => {
    const tree = fixture();
    const after = moved(moveTo(tree, "st:a", "or:1", 1, refuse));
    const same = (t: Tree, id: string): TreeGroup | undefined => groups(t).find((g) => g.id === id);
    expect(same(after, "and:2")).toBe(same(tree, "and:2"));
    expect(same(after, "or:ev")).toBe(same(tree, "or:ev"));
    expect(same(after, "or:1")).not.toBe(same(tree, "or:1"));
  });

  it("refuses a group moved into itself or a group inside it", () => {
    const inside = { kind: "refused", reason: "A group can't go inside itself" };
    expect(moveTo(fixture(), "or:1", "or:3", 0, refuse)).toEqual(inside);
    expect(moveTo(fixture(), "or:1", "or:1", 0, refuse)).toEqual(inside);
  });

  it("hands the consumer the candidate tree and the move", () => {
    const spy = vi.fn<Refuse>(() => null);
    moveTo(fixture(), "st:a", "or:1", 1, spy);
    expect(spy).toHaveBeenCalledOnce();
    const [candidate, move] = spy.mock.calls[0] ?? [];
    expect(ids(candidate as Tree, "or:1")).toEqual(["st:b", "st:a", "and:2"]);
    expect(move).toEqual({ id: "st:a", parentId: "or:1", index: 1 });
  });
});

describe("a drop on a row's centre", () => {
  it("refuses a node grouped with itself or with a node inside it", () => {
    const itself = { kind: "refused", reason: "Can't group an item with itself" };
    expect(makeGroup(fixture(), "st:a", "st:a", refuse, make)).toEqual(itself);
    expect(makeGroup(fixture(), "or:1", "st:c", refuse, make)).toEqual(itself);
  });

  it("makes a group of the two at the target's place, target first", () => {
    const out = makeGroup(fixture(), "st:overage", "st:a", refuse, make);
    const tree = moved(out);
    const made = "and:new-st:a-st:overage";
    expect(ids(tree, "or:1")).toEqual([made, "st:b", "and:2"]);
    expect(ids(tree, made)).toEqual(["st:a", "st:overage"]);
    expect(out).toMatchObject({ at: { parentId: made, index: 1, depth: 2 } });
  });

  it("refuses a row dropped on itself", () => {
    expect(makeGroup(fixture(), "st:a", "st:a", refuse, make)).toMatchObject({ kind: "refused" });
  });

  it("is offered for every other row outside the moving node, each with the consumer's verdict", () => {
    expect(groupingsFor(fixture(), "or:1", refuse, make).map((g) => g.targetId)).toEqual([
      "ev:pr",
      "st:overage",
      "st:z",
      "ev:ci",
      "ev:rel",
      ...Array.from({ length: 12 }, (_, i) => `st:t${String(i)}`),
    ]);
    const offered = groupingsFor(fixture(), "st:overage", refuse, make);
    expect(offered.find((g) => g.targetId === "st:z")).toEqual({
      targetId: "st:z",
      name: "Group with “st:z”",
      refused: null,
    });
    expect(offered.find((g) => g.targetId === "st:e")?.refused).toBe(TOO_DEEP);
    expect(
      groupingsFor(fixture(), "ev:ci", refuse, make).find((g) => g.targetId === "ev:pr")?.refused,
    ).toBeNull();
  });

  it("throws on a group id the tree already has", () => {
    expect(() =>
      makeGroup(fixture(), "st:z", "st:a", refuse, () => ({ id: "or:1", label: "x" })),
    ).toThrow(/or:1/);
    expect(() =>
      makeGroup(fixture(), "or:1", "st:z", refuse, () => ({ id: "and:2", label: "x" })),
    ).toThrow(/and:2/);
  });

  it("the same pair grouped, ungrouped and grouped again gets a fresh id", () => {
    const once = moved(makeGroup(fixture(), "st:b", "st:a", refuse, make));
    const out = moved(outdent(once, "st:b", refuse));
    const again = moved(makeGroup(out, "st:b", "st:a", refuse, make));
    const all = groups(again).flatMap((g) => [g.id, ...g.children.map((c) => c.id)]);
    expect(new Set(all).size).toBe(all.length - groups(again).length + 1);
  });

  it("the new group's id is free of the moving group's members too", () => {
    const tree = group("and:root", [
      row("st:a"),
      group("or:g", [group("and:new-st:a-or:g", [row("st:b")])]),
    ]);
    const out = moved(makeGroup(tree, "or:g", "st:a", refuse, make));
    expect(out.children[0]?.id).toBe("and:new-st:a-or:g-2");
  });

  it("two events make an OR, anything else an AND", () => {
    expect(moved(makeGroup(fixture(), "ev:rel", "ev:pr", refuse, make)).children[0]?.id).toBe(
      "or:new-ev:pr-ev:rel",
    );
    expect(moved(makeGroup(fixture(), "st:z", "ev:pr", refuse, make)).children[0]?.id).toBe(
      "and:new-ev:pr-st:z",
    );
  });

  it("names a row by its group when another row shares its label", () => {
    const x = (id: string) => ({ kind: "row" as const, id, label: "x" });
    const tree = group("and:root", [
      { kind: "group", id: "g1", label: "A", children: [x("a"), row("p")] },
      { kind: "group", id: "g2", label: "B", children: [x("b"), row("q")] },
      row("m"),
    ]);
    expect(groupingsFor(tree, "m", refuse, make).map((g) => g.name)).toEqual([
      "Group with “x” in “A”",
      "Group with “p”",
      "Group with “x” in “B”",
      "Group with “q”",
    ]);
  });
});

describe("the keyboard moves", () => {
  it("Move up and Move down swap with the neighbour", () => {
    expect(ids(moved(moveUp(fixture(), "st:b", refuse)), "or:1")).toEqual([
      "st:b",
      "st:a",
      "and:2",
    ]);
    expect(ids(moved(moveDown(fixture(), "st:a", refuse)), "or:1")).toEqual([
      "st:b",
      "st:a",
      "and:2",
    ]);
  });

  it("Move up at the top and Move down at the bottom move nothing and say why", () => {
    expect(moveUp(fixture(), "st:a", refuse)).toEqual({
      kind: "refused",
      reason: "Already at the top",
    });
    expect(moveDown(fixture(), "and:2", refuse)).toEqual({
      kind: "refused",
      reason: "Already at the bottom",
    });
  });

  it("Indent goes into the group just above, at its end", () => {
    const out = indent(fixture(), "st:z", refuse, make);
    expect(out).toMatchObject({ kind: "moved", at: { parentId: "or:1", index: 3, depth: 1 } });
    expect(ids(moved(out), "or:1")).toEqual(["st:a", "st:b", "and:2", "st:z"]);
  });

  it("Indent under a row makes a new group with the row above", () => {
    const tree = moved(indent(fixture(), "st:b", refuse, make));
    const made = "and:new-st:a-st:b";
    expect(ids(tree, "or:1")).toEqual([made, "and:2"]);
    expect(ids(tree, made)).toEqual(["st:a", "st:b"]);
  });

  it("Indent with nothing above moves nothing", () => {
    expect(indent(fixture(), "ev:pr", refuse, make)).toEqual({
      kind: "refused",
      reason: "Nothing above to indent into",
    });
  });

  it("Outdent goes out of its group to just after it", () => {
    const out = outdent(fixture(), "st:c", refuse);
    expect(out).toMatchObject({ kind: "moved", at: { parentId: "or:1", index: 3, depth: 1 } });
    expect(ids(moved(out), "or:1")).toEqual(["st:a", "st:b", "and:2", "st:c"]);
  });

  it("Outdent at the top level moves nothing", () => {
    expect(outdent(fixture(), "st:z", refuse)).toEqual({
      kind: "refused",
      reason: "Already at the top level",
    });
  });
});

describe("the drop slots", () => {
  it("names every slot, counts its depth from the root at 0 and leaves out the current place", () => {
    const tree = fixture();
    const slots = slotsFor(tree, "st:z", refuse);
    for (const s of slots) {
      expect(s.depth, s.name).toBe(
        {
          "and:root": 0,
          "or:1": 1,
          "and:2": 2,
          "or:3": 3,
          "and:4": 4,
          "or:ev": 1,
          "and:twelve": 1,
        }[s.parentId],
      );
      expect(s.name).not.toBe("");
    }
    expect(slots.find((s) => s.parentId === "and:4" && s.index === 0)).toMatchObject({
      depth: 4,
      name: "Top of “and:4”",
    });
    expect(slots.find((s) => s.parentId === "or:1" && s.index === 2)?.name).toBe("After “st:b”");
    expect(slots.some((s) => s.parentId === "and:root" && s.index === 3)).toBe(false);
    expect(new Set(slots.map((s) => s.name)).size).toBe(slots.length);
  });

  it("tells apart slots whose plain names are shared", () => {
    const tree = group("and:root", [
      { ...group("g:1", [{ ...row("a"), label: "x" }]), label: "AND" },
      { ...group("g:2", [{ ...row("b"), label: "x" }]), label: "AND" },
      { ...group("g:3", [{ ...group("g:4", []), label: "AND" }]), label: "AND" },
      row("m"),
    ]);
    const names = slotsFor(tree, "m", refuse).map((s) => s.name);
    expect(new Set(names).size).toBe(names.length);
    expect(names).toContain("Top of “and:root”");
    expect(names).toContain("After “x” in “AND” (1)");
    expect(names).toContain("After “x” in “AND” (2)");
    expect(names).toContain("Top of “AND” in “and:root” (1)");
    expect(names).toContain("Top of “AND” in “AND”");
  });

  it("offers no slot inside the group being moved", () => {
    const slots = slotsFor(fixture(), "or:1", refuse);
    expect(slots.filter((s) => ["or:1", "and:2", "or:3", "and:4"].includes(s.parentId))).toEqual(
      [],
    );
  });
});

describe("a move the consumer refuses", () => {
  it("two events in one AND: the reason comes back and nothing moves", () => {
    expect(moveTo(fixture(), "ev:ci", "and:root", 0, refuse)).toEqual({
      kind: "refused",
      reason: TWO_EVENTS,
    });
    const slots = slotsFor(fixture(), "ev:ci", refuse);
    expect(slots.filter((s) => s.parentId === "and:root").map((s) => s.refused)).toSatisfy(
      (r: unknown[]) => r.length > 0 && r.every((x) => x === TWO_EVENTS),
    );
    expect(slots.find((s) => s.parentId === "or:ev")?.refused).toBeNull();
  });

  it("a state in an OR with an event is refused with the state's name", () => {
    expect(moveTo(fixture(), "st:z", "or:ev", 0, refuse)).toEqual({
      kind: "refused",
      reason: stateAlone("st:z"),
    });
  });

  it("a group landing at depth 5 is refused", () => {
    expect(moveTo(fixture(), "or:ev", "and:4", 0, refuse)).toEqual({
      kind: "refused",
      reason: TOO_DEEP,
    });
    expect(slotsFor(fixture(), "or:ev", refuse).find((s) => s.parentId === "and:4")?.refused).toBe(
      TOO_DEEP,
    );
  });

  it("a thirteenth item in a group is refused", () => {
    expect(moveTo(fixture(), "st:z", "and:twelve", 0, refuse)).toEqual({
      kind: "refused",
      reason: TOO_MANY,
    });
    expect(indent(fixture(), "st:z", refuse, make)).toMatchObject({ kind: "moved" });
  });
});
