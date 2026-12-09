// The flow editor's mapping (triggers/design.md §13.3): a stored rule reads back as a flow of
// events and states joined by AND and OR, and the flow writes back the same rule; a flow the
// engine cannot store is refused with its reason, its limits counted as stored (§5.4).
import { describe, it, expect } from "vitest";
import { flowOf, flowRefusal, withFlow, type FlowGroup, type FlowNode } from "./rule-flow-map.js";
import { CATALOG } from "./__test-helpers__/rule-phrases.js";
import type { CondOp, RuleCond, RuleLeaf, RuleSpec, RuleTrigger } from "./wire/types.gen.js";

const trig = (id: string, minutes = 120): RuleTrigger => ({
  every: { anchor: "last", minutes },
  id,
  kind: "every",
});
const busy: RuleCond = { leaf: { kind: "bot_busy", not: true } };
const waiting: RuleCond = { leaf: { kind: "bot_waiting" } };
const lastRan: RuleCond = { leaf: { kind: "rule_last_ran", rule: { minutes: 360 } } };
const by = (...triggers: string[]): RuleCond => ({
  leaf: { by: { triggers }, kind: "triggered_by" },
});
const all = (...children: RuleCond[]): RuleCond => ({ op: "all", children });
const any = (...children: RuleCond[]): RuleCond => ({ op: "any", children });

// The key order the server writes, so a JSON comparison is byte for byte.
function spec(triggers: RuleTrigger[], condition?: RuleCond): RuleSpec {
  return {
    ...(condition === undefined ? {} : { condition }),
    name: "Check in on the goal",
    prompt: "p",
    triggers,
    enabled: true,
  };
}

/** A flow by what it holds: an event by its trigger id, a state by its leaf kind ("!" for its
 *  negative), a group by its joiner. */
function shapeOf(n: FlowNode): unknown {
  switch (n.kind) {
    case "event":
      return `e:${n.trigger.id}`;
    case "state":
      return `s:${n.leaf.kind}${n.leaf.not === true ? "!" : ""}`;
    case "group":
      return { [n.op]: n.children.map(shapeOf) };
  }
}

let seq = 0;
const ev = (id: string): FlowNode => ({ kind: "event", id: `n${++seq}`, trigger: trig(id) });
const st = (leaf: RuleLeaf = { kind: "bot_busy", not: true }): FlowNode => ({
  kind: "state",
  id: `n${++seq}`,
  leaf,
});
const group = (op: CondOp, ...children: FlowNode[]): FlowGroup => ({
  kind: "group",
  id: `n${++seq}`,
  op,
  children,
});
const AND = (...c: FlowNode[]): FlowGroup => group("all", ...c);
const OR = (...c: FlowNode[]): FlowGroup => group("any", ...c);
const states = (n: number): FlowNode[] => Array.from({ length: n }, () => st());

describe("reading a stored rule as a flow, and writing it back unchanged", () => {
  const cases: readonly { name: string; spec: RuleSpec; flow: unknown }[] = [
    { name: "one event, no states", spec: spec([trig("T1")]), flow: { all: ["e:T1"] } },
    {
      name: "one event and one state",
      spec: spec([trig("T1")], busy),
      flow: { all: ["e:T1", "s:bot_busy!"] },
    },
    {
      name: "one event and an AND of states, drawn in the branch",
      spec: spec([trig("T1")], all(busy, waiting)),
      flow: { all: ["e:T1", "s:bot_busy!", "s:bot_waiting"] },
    },
    {
      name: "an AND of one state, kept as its group",
      spec: spec([trig("T1")], all(busy)),
      flow: { all: ["e:T1", { all: ["s:bot_busy!"] }] },
    },
    {
      name: "an OR of events and nested states",
      spec: spec([trig("T1"), trig("T2")], all(busy, any(waiting, lastRan))),
      flow: {
        all: [
          { any: ["e:T1", "e:T2"] },
          "s:bot_busy!",
          { any: ["s:bot_waiting", "s:rule_last_ran"] },
        ],
      },
    },
    {
      name: "several events with no states",
      spec: spec([trig("T1"), trig("T2")]),
      flow: { any: ["e:T1", "e:T2"] },
    },
    {
      name: "several branches, each with its own states",
      spec: spec(
        [trig("T1"), trig("T2"), trig("T3")],
        any(all(by("T1"), busy), all(by("T2", "T3"), waiting, lastRan)),
      ),
      flow: {
        any: [
          { all: ["e:T1", "s:bot_busy!"] },
          { all: [{ any: ["e:T2", "e:T3"] }, "s:bot_waiting", "s:rule_last_ran"] },
        ],
      },
    },
    {
      name: "branches of which one has no states",
      spec: spec([trig("T1"), trig("T2")], any(all(by("T1")), all(by("T2"), busy))),
      flow: { any: [{ all: ["e:T1"] }, { all: ["e:T2", "s:bot_busy!"] }] },
    },
    {
      name: "an OR of states in neither canonical form, drawn as every event AND the tree",
      spec: spec([trig("T1"), trig("T2")], any(busy, waiting)),
      flow: { all: [{ any: ["e:T1", "e:T2"] }, { any: ["s:bot_busy!", "s:bot_waiting"] }] },
    },
    {
      name: "branches leaving a trigger out, drawn as every event AND the tree",
      spec: spec([trig("T1"), trig("T2")], any(all(by("T1"), busy))),
      flow: {
        all: [{ any: ["e:T1", "e:T2"] }, { any: [{ all: ["s:triggered_by", "s:bot_busy!"] }] }],
      },
    },
    {
      name: "branches naming one trigger twice, drawn as every event AND the tree",
      spec: spec([trig("T1"), trig("T2")], any(all(by("T1"), busy), all(by("T1", "T2"), waiting))),
      flow: {
        all: [
          { any: ["e:T1", "e:T2"] },
          {
            any: [
              { all: ["s:triggered_by", "s:bot_busy!"] },
              { all: ["s:triggered_by", "s:bot_waiting"] },
            ],
          },
        ],
      },
    },
    {
      name: "a branch led by a negated trigger check, drawn as every event AND the tree",
      spec: spec(
        [trig("T1"), trig("T2")],
        any(
          all({ leaf: { by: { triggers: ["T1"] }, kind: "triggered_by", not: true } }, busy),
          all(by("T2"), waiting),
        ),
      ),
      flow: {
        all: [
          { any: ["e:T1", "e:T2"] },
          {
            any: [
              { all: ["s:triggered_by!", "s:bot_busy!"] },
              { all: ["s:triggered_by", "s:bot_waiting"] },
            ],
          },
        ],
      },
    },
    {
      name: "a branch that is an OR, drawn as every event AND the tree",
      spec: spec([trig("T1"), trig("T2")], any(any(by("T1"), busy), all(by("T2"), waiting))),
      flow: {
        all: [
          { any: ["e:T1", "e:T2"] },
          {
            any: [
              { any: ["s:triggered_by", "s:bot_busy!"] },
              { all: ["s:triggered_by", "s:bot_waiting"] },
            ],
          },
        ],
      },
    },
  ];

  it.each(cases)("draws $name", ({ spec: s, flow }) => {
    expect(shapeOf(flowOf(s))).toEqual(flow);
  });

  it.each(cases)("writes $name back byte for byte", ({ spec: s }) => {
    expect(JSON.stringify(withFlow(s, flowOf(s)))).toBe(JSON.stringify(s));
  });

  it("gives every node of a flow its own id", () => {
    const f = flowOf(spec([trig("T1"), trig("T2")], all(busy, any(waiting, lastRan))));
    const ids: string[] = [];
    const walk = (n: FlowNode): void => {
      ids.push(n.id);
      if (n.kind === "group") {
        n.children.forEach(walk);
      }
    };
    walk(f);
    expect(new Set(ids).size).toBe(ids.length);
  });
});

describe("writing an edited flow", () => {
  it("lists the events in flow order and stores a lone state as the condition", () => {
    const out = withFlow(spec([trig("T1")]), AND(st(), ev("T2")));
    expect(out.triggers.map((t) => t.id)).toEqual(["T2"]);
    expect(out.condition).toEqual(busy);
  });

  it("stores no condition when the branch has no state, dropping an emptied group", () => {
    const out = withFlow(spec([trig("T1")], busy), AND(ev("T1"), AND()));
    expect("condition" in out).toBe(false);
  });

  it("leads each branch with the triggers it holds, naming a new trigger by a placeholder", () => {
    const fresh: FlowNode = { kind: "event", id: "n-fresh", trigger: { ...trig(""), id: "" } };
    const out = withFlow(spec([trig("T1")]), OR(AND(fresh, st()), ev("T1")));
    const placeholder = out.triggers[0]?.id ?? "";
    expect(placeholder).toMatch(/^new:[A-Za-z0-9_-]{1,16}$/);
    expect(out.triggers.map((t) => t.id)).toEqual([placeholder, "T1"]);
    expect(out.condition).toEqual(any(all(by(placeholder), busy), all(by("T1"))));
  });

  it("leaves a new trigger's id empty when no branch names it", () => {
    const fresh: FlowNode = { kind: "event", id: "n-fresh", trigger: { ...trig(""), id: "" } };
    expect(withFlow(spec([trig("T1")]), AND(fresh, st())).triggers[0]?.id).toBe("");
  });
});

describe("what the flow refuses", () => {
  const TWO =
    "These two never happen at the same moment. Join them with OR, or replace one with a check from Add → Something is true.";
  const ALONE =
    "“This Bot is not working” can't start the rule on its own. Put it under AND with something that happens.";
  const NONE = "Add something that happens, so the rule knows when to check.";
  const NESTED = "Things that happen go at the top of a branch, or in an OR of things that happen.";

  it.each([
    { name: "two events in one AND", flow: AND(ev("T1"), ev("T2")), reason: TWO },
    {
      name: "two event slots in one AND",
      flow: AND(OR(ev("T1"), ev("T2")), ev("T3"), st()),
      reason: TWO,
    },
    { name: "a state alone in a branch", flow: OR(ev("T1"), st()), reason: ALONE },
    { name: "a flow of states only", flow: AND(st()), reason: NONE },
    { name: "an empty flow", flow: AND(), reason: NONE },
    {
      name: "an event inside a state group",
      flow: AND(ev("T1"), AND(ev("T2"), st())),
      reason: NESTED,
    },
    {
      name: "an event in an OR with a state",
      flow: AND(ev("T1"), OR(st(), ev("T2"))),
      reason: NESTED,
    },
    {
      name: "an event slot nested below an OR",
      flow: AND(OR(ev("T1"), OR(ev("T2"), ev("T3")))),
      reason: NESTED,
    },
    {
      name: "a branch whose event sits a level down",
      flow: AND(AND(ev("T1"), st())),
      reason: NESTED,
    },
  ])("refuses $name", ({ flow, reason }) => {
    expect(flowRefusal(flow, CATALOG)).toBe(reason);
  });

  it.each([
    { name: "one event", flow: AND(ev("T1")) },
    { name: "an event and states", flow: AND(ev("T1"), st(), OR(st(), st())) },
    { name: "an OR of events and a state", flow: AND(OR(ev("T1"), ev("T2")), st()) },
    { name: "an OR of events", flow: OR(ev("T1"), ev("T2")) },
    { name: "branches", flow: OR(AND(ev("T1"), st()), ev("T2")) },
  ])("accepts $name", ({ flow }) => {
    expect(flowRefusal(flow, CATALOG)).toBeNull();
  });

  // Groups nested `levels` deep below a branch's root AND, which is the stored root.
  const nested = (levels: number): FlowNode => {
    let inner: FlowNode = st();
    for (let i = 0; i < levels; i++) {
      inner = group(i % 2 === 0 ? "all" : "any", st(), inner);
    }
    return inner;
  };

  it("accepts a group at depth 4, the deepest legal", () => {
    expect(flowRefusal(AND(ev("T1"), st(), nested(4)), CATALOG)).toBeNull();
  });

  it("refuses a group at depth 5", () => {
    expect(flowRefusal(AND(ev("T1"), st(), nested(5)), CATALOG)).toBe(
      "Groups go 4 levels deep at most",
    );
  });

  it("counts depth as stored, a branch's groups starting one level down", () => {
    expect(flowRefusal(OR(AND(ev("T1"), nested(3)), ev("T2")), CATALOG)).toBeNull();
    expect(flowRefusal(OR(AND(ev("T1"), nested(4)), ev("T2")), CATALOG)).toBe(
      "Groups go 4 levels deep at most",
    );
  });

  it("refuses a group of 13", () => {
    expect(flowRefusal(AND(ev("T1"), ...states(12)), CATALOG)).toBeNull();
    expect(flowRefusal(AND(ev("T1"), ...states(13)), CATALOG)).toBe(
      "A group holds at most 12 items",
    );
  });

  it("counts a branch's lead among its group's items", () => {
    expect(flowRefusal(OR(AND(ev("T1"), ...states(12)), ev("T2")), CATALOG)).toBe(
      "A group holds at most 12 items",
    );
  });

  it("refuses a 25th check", () => {
    expect(flowRefusal(AND(ev("T1"), AND(...states(12)), AND(...states(12))), CATALOG)).toBeNull();
    expect(flowRefusal(AND(ev("T1"), AND(...states(12)), AND(...states(12)), st()), CATALOG)).toBe(
      "A rule has at most 24 checks",
    );
  });

  it("counts each branch's lead as a check", () => {
    expect(
      flowRefusal(OR(AND(ev("T1"), AND(...states(12)), AND(...states(11))), ev("T2")), CATALOG),
    ).toBe("A rule has at most 24 checks");
  });

  it("refuses a 9th thing that happens", () => {
    const events = (n: number) => Array.from({ length: n }, (_, i) => ev(`T${i}`));
    expect(flowRefusal(OR(...events(8)), CATALOG)).toBeNull();
    expect(flowRefusal(OR(...events(9)), CATALOG)).toBe("A rule has at most 8 things that happen");
  });
});
