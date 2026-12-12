// The flow editor's mapping onto a stored rule (triggers/design.md §13.3). A flow is one branch
// (an AND root) or a top-level OR of branches; a branch is one event slot (an event, or an OR of
// events) ANDed with states. One branch stores its states as the condition; several store an
// `any` of one `all` per branch, each led by a `triggered_by` naming the branch's triggers.
import { leafPhrase } from "./rule-phrase.js";
import type {
  CondOp,
  RuleCatalog,
  RuleCond,
  RuleLeaf,
  RuleSpec,
  RuleTrigger,
} from "./wire/types.gen.js";

export interface FlowEvent {
  readonly kind: "event";
  readonly id: string;
  readonly trigger: RuleTrigger;
}

export interface FlowState {
  readonly kind: "state";
  readonly id: string;
  readonly leaf: RuleLeaf;
}

export interface FlowGroup {
  readonly kind: "group";
  readonly id: string;
  readonly op: CondOp;
  readonly children: readonly FlowNode[];
}

export type FlowNode = FlowEvent | FlowState | FlowGroup;

let seq = 0;

/** A node id no other node of this page holds. */
export function flowNodeId(): string {
  seq++;
  return `f${String(seq)}`;
}

const eventNode = (trigger: RuleTrigger): FlowEvent => ({
  kind: "event",
  id: flowNodeId(),
  trigger,
});

function condNode(c: RuleCond): FlowNode {
  if (c.leaf !== undefined) {
    return { kind: "state", id: flowNodeId(), leaf: c.leaf };
  }
  return {
    kind: "group",
    id: flowNodeId(),
    op: c.op ?? "all",
    children: (c.children ?? []).map(condNode),
  };
}

function group(op: CondOp, children: readonly FlowNode[]): FlowGroup {
  return { kind: "group", id: flowNodeId(), op, children };
}

/** An event slot of `triggers`: the event, or an OR of them. */
function slotOf(triggers: readonly RuleTrigger[]): FlowNode[] {
  const events = triggers.map(eventNode);
  return events.length > 1 ? [group("any", events)] : events;
}

/** The branches a stored `any` names, when it is the canonical branch form: every child an `all`
 *  led by a `triggered_by` whose sets partition the rule's triggers. */
function branchesOf(spec: RuleSpec): { triggers: RuleTrigger[]; states: RuleCond[] }[] | null {
  const root = spec.condition;
  if (root?.op !== "any" || root.children === undefined || root.children.length === 0) {
    return null;
  }
  const byId = new Map(spec.triggers.map((t) => [t.id, t]));
  const seen = new Set<string>();
  const out: { triggers: RuleTrigger[]; states: RuleCond[] }[] = [];
  for (const b of root.children) {
    const [lead, ...states] = b.children ?? [];
    const ids =
      lead?.leaf?.kind === "triggered_by" && lead.leaf.not !== true
        ? lead.leaf.by?.triggers
        : undefined;
    if (b.op !== "all" || ids === undefined || ids.length === 0) {
      return null;
    }
    const triggers: RuleTrigger[] = [];
    for (const id of ids) {
      const t = byId.get(id);
      if (t === undefined || seen.has(id)) {
        return null;
      }
      seen.add(id);
      triggers.push(t);
    }
    out.push({ triggers, states });
  }
  return seen.size === spec.triggers.length ? out : null;
}

/** The flow a stored rule draws. Any valid rule has one: a rule in neither canonical form draws as
 *  one branch of every event AND the stored tree, which is what the engine evaluates. */
export function flowOf(spec: RuleSpec): FlowGroup {
  const branches = branchesOf(spec);
  if (branches !== null) {
    return group(
      "any",
      branches.map((b) => group("all", [...slotOf(b.triggers), ...b.states.map(condNode)])),
    );
  }
  const c = spec.condition;
  if (c === undefined && spec.triggers.length > 1) {
    return group("any", spec.triggers.map(eventNode));
  }
  let states: FlowNode[] = [];
  if (c?.op === "all" && (c.children?.length ?? 0) > 1) {
    states = (c.children ?? []).map(condNode);
  } else if (c !== undefined) {
    states = [condNode(c)];
  }
  return group("all", [...slotOf(spec.triggers), ...states]);
}

function events(n: FlowNode): FlowEvent[] {
  if (n.kind === "event") {
    return [n];
  }
  return n.kind === "group" ? n.children.flatMap(events) : [];
}

const onlyEvents = (n: FlowNode): boolean =>
  n.kind === "event" ||
  (n.kind === "group" && n.op === "any" && n.children.every((c) => c.kind === "event"));

/** The branches a flow holds, each as its members; null for a root OR of events, which is one
 *  branch storing no condition. */
function branchMembers(flow: FlowGroup): (readonly FlowNode[])[] | null {
  if (flow.op === "all") {
    return [flow.children];
  }
  if (flow.children.every(onlyEvents)) {
    return null;
  }
  return flow.children.map((c) => (c.kind === "group" && c.op === "all" ? c.children : [c]));
}

/** A stored condition of state members; null when they hold none. Empty groups are dropped. */
function stateCond(n: FlowNode): RuleCond | null {
  if (n.kind === "state") {
    return { leaf: n.leaf };
  }
  if (n.kind === "event") {
    return null;
  }
  const children = n.children.map(stateCond).filter((c): c is RuleCond => c !== null);
  return children.length === 0 ? null : { op: n.op, children };
}

const isSlot = (n: FlowNode): boolean => events(n).length > 0;

interface Stored {
  readonly triggers: RuleTrigger[];
  readonly condition: RuleCond | null;
}

function store(flow: FlowGroup): Stored {
  const all = events(flow);
  const branches = branchMembers(flow);
  const states = (members: readonly FlowNode[]): RuleCond[] =>
    members
      .filter((m) => !isSlot(m))
      .map(stateCond)
      .filter((c): c is RuleCond => c !== null);
  if (branches === null || branches.length === 1) {
    const parts = branches === null ? [] : states(branches[0] ?? []);
    const condition =
      parts.length > 1 ? { op: "all" as const, children: parts } : (parts[0] ?? null);
    return { triggers: all.map((e) => e.trigger), condition };
  }
  const triggers = all.map((e) => e.trigger);
  const children = branches.map((members) => {
    const by: RuleCond = {
      leaf: {
        by: { triggers: members.flatMap(events).map((e) => e.trigger.id) },
        kind: "triggered_by",
      },
    };
    return { op: "all" as const, children: [by, ...states(members)] };
  });
  return { triggers, condition: { op: "any", children } };
}

/** `spec` with the flow's triggers and condition, every other field as it was. */
export function withFlow(spec: RuleSpec, flow: FlowGroup): RuleSpec {
  const { triggers, condition } = store(flow);
  const out: RuleSpec = { ...spec, triggers };
  if (condition === null) {
    delete out.condition;
  } else if ("condition" in spec) {
    out.condition = condition;
  } else {
    return { condition, ...out };
  }
  return out;
}

const TWO_EVENTS =
  "These two never happen at the same moment. Join them with OR, or replace one with a check from Add → Something is true.";
const NO_EVENT = "Add something that happens, so the rule knows when to check.";
const NESTED_EVENT =
  "Things that happen go at the top of a branch, or in an OR of things that happen.";

function firstLeaf(n: FlowNode): RuleLeaf | null {
  if (n.kind === "state") {
    return n.leaf;
  }
  if (n.kind === "event") {
    return null;
  }
  for (const c of n.children) {
    const l = firstLeaf(c);
    if (l !== null) {
      return l;
    }
  }
  return null;
}

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

function shapeRefusal(flow: FlowGroup, catalog: RuleCatalog): string | null {
  if (events(flow).length === 0) {
    return NO_EVENT;
  }
  for (const members of branchMembers(flow) ?? []) {
    let slots = 0;
    for (const m of members) {
      if (isSlot(m) && !onlyEvents(m)) {
        return NESTED_EVENT;
      }
      slots += isSlot(m) ? 1 : 0;
    }
    if (slots > 1) {
      return TWO_EVENTS;
    }
    const leaf =
      slots === 0 ? members.map(firstLeaf).find((l): l is RuleLeaf => l !== null) : undefined;
    if (leaf !== undefined) {
      const triggers = events(flow).map((e) => e.trigger);
      return `“${capitalize(leafPhrase(leaf, catalog, triggers))}” can't start the rule on its own. Put it under AND with something that happens.`;
    }
  }
  return null;
}

/** The deepest group, the largest group and the leaf count of a stored condition, its root at
 *  depth 0 as internal/rule's validate counts it. */
function measure(c: RuleCond, depth = 0): { depth: number; children: number; leaves: number } {
  if (c.leaf !== undefined) {
    return { depth: 0, children: 0, leaves: 1 };
  }
  const kids = (c.children ?? []).map((k) => measure(k, depth + 1));
  return {
    depth: Math.max(depth, ...kids.map((k) => k.depth)),
    children: Math.max(c.children?.length ?? 0, ...kids.map((k) => k.children)),
    leaves: kids.reduce((n, k) => n + k.leaves, 0),
  };
}

/** `g` with every group no item is left in removed, `g` itself kept. */
export function pruned(g: FlowGroup): FlowGroup {
  const children = g.children
    .map((c) => (c.kind === "group" ? pruned(c) : c))
    .filter((c) => c.kind !== "group" || c.children.length > 0);
  return { ...g, children };
}

function holds(n: FlowNode, id: string): boolean {
  return n.id === id || (n.kind === "group" && n.children.some((c) => holds(c, id)));
}

function dropNode(g: FlowGroup, id: string): FlowGroup {
  return {
    ...g,
    children: g.children
      .filter((c) => c.id !== id)
      .map((c) => (c.kind === "group" ? dropNode(c, id) : c)),
  };
}

/** `flow` without the node `id`, each group that leaves empty removed with it. */
export function without(flow: FlowGroup, id: string): FlowGroup {
  return pruned(dropNode(flow, id));
}

const BRANCH_EVENT = "A branch needs one event. Remove the branch instead.";

/** Why the node `id` cannot be removed from `flow`, or null when it can. */
export function removalRefusal(flow: FlowGroup, id: string, catalog: RuleCatalog): string | null {
  const why = flowRefusal(without(flow, id), catalog);
  if (why === null || flow.op !== "any") {
    return why;
  }
  const branch = (branchMembers(flow) ?? []).find((m) => m.some((x) => holds(x, id)));
  const slot = branch?.find(isSlot);
  return branch !== undefined &&
    branch.length > 1 &&
    slot !== undefined &&
    holds(slot, id) &&
    events(slot).length === 1
    ? BRANCH_EVENT
    : why;
}

/** Why the engine cannot store `flow`, the flow's shape first and then its limits counted as
 *  stored, or null when it can. */
export function flowRefusal(flow: FlowGroup, catalog: RuleCatalog): string | null {
  const shape = shapeRefusal(flow, catalog);
  if (shape !== null) {
    return shape;
  }
  const b = catalog.rule;
  const { triggers, condition } = store(flow);
  if (triggers.length > b.max_triggers) {
    return `A rule has at most ${String(b.max_triggers)} things that happen`;
  }
  if (condition === null) {
    return null;
  }
  const m = measure(condition);
  if (m.depth > b.max_group_depth) {
    return `Groups go ${String(b.max_group_depth)} levels deep at most`;
  }
  if (m.children > b.max_group_children) {
    return `A group holds at most ${String(b.max_group_children)} items`;
  }
  if (m.leaves > b.max_leaves) {
    return `A rule has at most ${String(b.max_leaves)} checks`;
  }
  return null;
}
