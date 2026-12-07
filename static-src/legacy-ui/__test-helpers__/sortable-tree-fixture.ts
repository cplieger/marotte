// The flow every sortable-tree test moves things in, and the rules that stand in for a consumer's.

import type { MakeGroup, Refuse, Tree, TreeGroup, TreeNode } from "../sortable-tree-model.js";

export const row = (id: string): TreeNode => ({ kind: "row", id, label: id });

export const group = (id: string, children: TreeNode[]): TreeGroup => ({
  kind: "group",
  id,
  label: id,
  children,
});

/** An AND root holding an event, states, an OR of states nesting down to a group at depth 4, an
 *  OR of two events and a group of 12. */
export function fixture(): Tree {
  return group("and:root", [
    row("ev:pr"),
    row("st:overage"),
    group("or:1", [
      row("st:a"),
      row("st:b"),
      group("and:2", [row("st:c"), group("or:3", [row("st:d"), group("and:4", [row("st:e")])])]),
    ]),
    row("st:z"),
    group("or:ev", [row("ev:ci"), row("ev:rel")]),
    group(
      "and:twelve",
      Array.from({ length: 12 }, (_, i) => row(`st:t${String(i)}`)),
    ),
  ]);
}

export const TWO_EVENTS = "These two never happen at the same moment";
/** `TWO_EVENTS` as the list words it after a lead such as "Can't drop here: ". */
export const TWO_EVENTS_AFTER_LEAD = "these two never happen at the same moment";
export const TOO_DEEP = "Groups go 4 levels deep at most";
export const TOO_MANY = "A group holds at most 12 items";

/** Two events in one AND, a group past depth 4 counted from the root at 0, and a group of more
 *  than 12 are refused. */
export const refuse: Refuse = (candidate) => {
  const walk = (g: TreeGroup, depth: number): string | null => {
    if (depth > 4) {
      return TOO_DEEP;
    }
    if (g.children.length > 12) {
      return TOO_MANY;
    }
    const events = g.children.filter((c) => c.kind === "row" && c.id.startsWith("ev:"));
    if (g.id.startsWith("and:") && events.length > 1) {
      return TWO_EVENTS;
    }
    for (const c of g.children) {
      if (c.kind === "group") {
        const r = walk(c, depth + 1);
        if (r !== null) {
          return r;
        }
      }
    }
    return null;
  };
  return walk(candidate, 0);
};

export const make: MakeGroup = (target, moving) => ({
  id: `and:new-${target.id}-${moving.id}`,
  label: "new group",
});
