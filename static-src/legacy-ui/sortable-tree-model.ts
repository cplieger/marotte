// A tree of rows and groups that the user reorders and nests. Every function is pure: it takes a
// tree, returns a new one or a refusal, and leaves the tree it was given unchanged. The consumer
// owns the shape rules through `Refuse`, which sees each candidate tree before it is accepted.

export interface TreeRow {
  readonly kind: "row";
  readonly id: string;
  readonly label: string;
}

export interface TreeGroup {
  readonly kind: "group";
  readonly id: string;
  readonly label: string;
  readonly children: readonly TreeNode[];
}

export type TreeNode = TreeRow | TreeGroup;

/** The root group. It is never moved. */
export type Tree = TreeGroup;

/** A node's new place: `index` counts in the parent's children once the node has left its old
 *  place. */
export interface Move {
  readonly id: string;
  readonly parentId: string;
  readonly index: number;
}

/** The consumer's verdict on a candidate tree: the reason it is refused, or null. */
export type Refuse = (candidate: Tree, move: Move) => string | null;

/** The id and label of the group a drop on a row's centre makes of `target` and `moving`, the
 *  id one no node in `tree`, the tree before the move, has; a taken id throws. */
export type MakeGroup = (
  target: TreeNode,
  moving: TreeNode,
  tree: Tree,
) => { readonly id: string; readonly label: string };

export interface Landing {
  readonly parentId: string;
  readonly index: number;
  /** The landing group's depth, the root at 0. */
  readonly depth: number;
}

export type Outcome =
  | { readonly kind: "moved"; readonly tree: Tree; readonly at: Landing }
  | { readonly kind: "refused"; readonly reason: string };

export interface Slot extends Landing {
  /** The slot's plain name, "Top of “…”" or "After “…”". A name two slots share adds the name of
   *  the group it is in ("… in “…”"), then a number when that is shared too. */
  readonly name: string;
  /** The consumer's reason, or null when the move is allowed. */
  readonly refused: string | null;
}

interface Place {
  readonly parent: TreeGroup;
  readonly index: number;
  readonly depth: number;
}

function placeOf(tree: Tree, id: string): Place | null {
  const walk = (g: TreeGroup, depth: number): Place | null => {
    for (const [index, c] of g.children.entries()) {
      if (c.id === id) {
        return { parent: g, index, depth: depth + 1 };
      }
      if (c.kind === "group") {
        const found = walk(c, depth + 1);
        if (found !== null) {
          return found;
        }
      }
    }
    return null;
  };
  return walk(tree, 0);
}

function nodePlace(tree: Tree, id: string): Place & { readonly node: TreeNode } {
  const place = placeOf(tree, id);
  const node = place?.parent.children[place.index];
  if (place === null || node === undefined) {
    throw new Error(`sortable-tree: no movable node ${id}`);
  }
  return { ...place, node };
}

function groupDepth(tree: Tree, id: string): number | null {
  if (tree.id === id) {
    return 0;
  }
  const place = placeOf(tree, id);
  return place?.parent.children[place.index]?.kind === "group" ? place.depth : null;
}

function contains(node: TreeNode, id: string): boolean {
  return node.id === id || (node.kind === "group" && node.children.some((c) => contains(c, id)));
}

/** The tree with each group rebuilt by `edit`, which answers the group's new children or null
 *  to keep them. A group's children are rebuilt before the group, so the nodes `edit` adds are
 *  not edited again. A group nothing changed in stays the same object. */
function rebuild(g: TreeGroup, edit: (g: TreeGroup) => readonly TreeNode[] | null): TreeGroup {
  const kids = g.children.map((c) => (c.kind === "group" ? rebuild(c, edit) : c));
  const inner = kids.every((c, i) => c === g.children[i]) ? g : { ...g, children: kids };
  const edited = edit(inner);
  return edited === null ? inner : { ...inner, children: edited };
}

function without(tree: Tree, id: string): Tree {
  return rebuild(tree, (g) =>
    g.children.some((c) => c.id === id) ? g.children.filter((c) => c.id !== id) : null,
  );
}

function insert(tree: Tree, node: TreeNode, parentId: string, index: number): Tree {
  return rebuild(tree, (g) =>
    g.id === parentId ? [...g.children.slice(0, index), node, ...g.children.slice(index)] : null,
  );
}

function judge(candidate: Tree, move: Move, depth: number, refuse: Refuse): Outcome {
  const reason = refuse(candidate, move);
  if (reason !== null) {
    return { kind: "refused", reason };
  }
  return {
    kind: "moved",
    tree: candidate,
    at: { parentId: move.parentId, index: move.index, depth },
  };
}

export const INSIDE_ITSELF = "A group can't go inside itself";

/** Moves the node `id` to `index` in the group `parentId`, its members with it when it is a
 *  group. */
export function moveTo(
  tree: Tree,
  id: string,
  parentId: string,
  index: number,
  refuse: Refuse,
): Outcome {
  const { node } = nodePlace(tree, id);
  if (contains(node, parentId)) {
    return { kind: "refused", reason: INSIDE_ITSELF };
  }
  const rest = without(tree, id);
  const depth = groupDepth(rest, parentId);
  if (depth === null) {
    throw new Error(`sortable-tree: no group ${parentId}`);
  }
  return judge(insert(rest, node, parentId, index), { id, parentId, index }, depth, refuse);
}

/** Replaces `targetId` with a new group holding the target, then the moving node. */
export function makeGroup(
  tree: Tree,
  movingId: string,
  targetId: string,
  refuse: Refuse,
  make: MakeGroup,
): Outcome {
  const { node: moving } = nodePlace(tree, movingId);
  if (contains(moving, targetId)) {
    return { kind: "refused", reason: "Can't group an item with itself" };
  }
  const rest = without(tree, movingId);
  const { node: target, depth } = nodePlace(rest, targetId);
  const made = make(target, moving, tree);
  if (made.id === tree.id || placeOf(tree, made.id) !== null) {
    throw new Error(`sortable-tree: group id ${made.id} is taken`);
  }
  const grouped: TreeGroup = {
    kind: "group",
    id: made.id,
    label: made.label,
    children: [target, moving],
  };
  const candidate = rebuild(rest, (g) =>
    g.children.some((c) => c.id === targetId)
      ? g.children.map((c) => (c.id === targetId ? grouped : c))
      : null,
  );
  return judge(candidate, { id: movingId, parentId: made.id, index: 1 }, depth, refuse);
}

export function moveUp(tree: Tree, id: string, refuse: Refuse): Outcome {
  const { parent, index } = nodePlace(tree, id);
  if (index === 0) {
    return { kind: "refused", reason: "Already at the top" };
  }
  return moveTo(tree, id, parent.id, index - 1, refuse);
}

export function moveDown(tree: Tree, id: string, refuse: Refuse): Outcome {
  const { parent, index } = nodePlace(tree, id);
  if (index === parent.children.length - 1) {
    return { kind: "refused", reason: "Already at the bottom" };
  }
  return moveTo(tree, id, parent.id, index + 1, refuse);
}

/** Into the group just above, at its end, or into a new group with the row just above. */
export function indent(tree: Tree, id: string, refuse: Refuse, make: MakeGroup): Outcome {
  const { parent, index } = nodePlace(tree, id);
  const above = parent.children[index - 1];
  if (above === undefined) {
    return { kind: "refused", reason: "Nothing above to indent into" };
  }
  if (above.kind === "group") {
    return moveTo(tree, id, above.id, above.children.length, refuse);
  }
  return makeGroup(tree, id, above.id, refuse, make);
}

/** Out of its group to just after it. */
export function outdent(tree: Tree, id: string, refuse: Refuse): Outcome {
  const { parent } = nodePlace(tree, id);
  if (parent.id === tree.id) {
    return { kind: "refused", reason: "Already at the top level" };
  }
  const { parent: grand, index } = nodePlace(tree, parent.id);
  return moveTo(tree, id, grand.id, index + 1, refuse);
}

/** Each name as it is when no other shares it, else its qualified form, numbered when that is
 *  shared too. */
function distinct(names: readonly (readonly [string, string])[]): string[] {
  const tally = (list: readonly string[]): Map<string, number> => {
    const seen = new Map<string, number>();
    for (const n of list) {
      seen.set(n, (seen.get(n) ?? 0) + 1);
    }
    return seen;
  };
  const bases = tally(names.map(([base]) => base));
  const picked = names.map(([base, qualified]) => (bases.get(base) === 1 ? base : qualified));
  const counts = tally(picked);
  const nth = new Map<string, number>();
  return picked.map((n) => {
    if (counts.get(n) === 1) {
      return n;
    }
    const i = (nth.get(n) ?? 0) + 1;
    nth.set(n, i);
    return `${n} (${String(i)})`;
  });
}

export interface Grouping {
  readonly targetId: string;
  /** "Group with “…”", qualified and numbered as a slot's name is when shared. */
  readonly name: string;
  /** The consumer's reason, or null when the grouping is allowed. */
  readonly refused: string | null;
}

/** Every row the node `movingId` can be grouped with by `makeGroup`, in document order, without
 *  anything inside it, each with the consumer's verdict. */
export function groupingsFor(
  tree: Tree,
  movingId: string,
  refuse: Refuse,
  make: MakeGroup,
): Grouping[] {
  const { node } = nodePlace(tree, movingId);
  const found: { readonly targetId: string; readonly refused: string | null }[] = [];
  const names: (readonly [string, string])[] = [];
  const walk = (g: TreeGroup): void => {
    for (const c of g.children) {
      if (contains(node, c.id)) {
        continue;
      }
      if (c.kind === "group") {
        walk(c);
        continue;
      }
      const base = `Group with “${c.label}”`;
      names.push([base, `${base} in “${g.label}”`]);
      const outcome = makeGroup(tree, movingId, c.id, refuse, make);
      found.push({ targetId: c.id, refused: outcome.kind === "refused" ? outcome.reason : null });
    }
  };
  walk(tree);
  const unique = distinct(names);
  return found.map((f, i) => ({ ...f, name: unique[i] ?? "" }));
}

/** Every place the node `movingId` can be dropped, in document order, without its current place
 *  and anything inside it, each with the consumer's verdict. */
export function slotsFor(tree: Tree, movingId: string, refuse: Refuse): Slot[] {
  const { node, parent: home, index: homeIndex } = nodePlace(tree, movingId);
  const rest = without(tree, movingId);
  const slots: Omit<Slot, "name">[] = [];
  const names: (readonly [string, string])[] = [];
  const walk = (g: TreeGroup, outer: TreeGroup | null, depth: number): void => {
    for (let index = 0; index <= g.children.length; index++) {
      if (g.id !== home.id || index !== homeIndex) {
        const move = { id: movingId, parentId: g.id, index };
        const before = g.children[index - 1];
        const top = `Top of “${g.label}”`;
        names.push(
          before === undefined
            ? [top, outer === null ? top : `${top} in “${outer.label}”`]
            : [`After “${before.label}”`, `After “${before.label}” in “${g.label}”`],
        );
        slots.push({
          parentId: g.id,
          index,
          depth,
          refused: refuse(insert(rest, node, g.id, index), move),
        });
      }
      const child = g.children[index];
      if (child?.kind === "group") {
        walk(child, g, depth + 1);
      }
    }
  };
  walk(rest, null, 0);
  const unique = distinct(names);
  return slots.map((s, i) => ({ ...s, name: unique[i] ?? "" }));
}
