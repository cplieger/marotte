// remintFile: a Bot file read into a new draft's form, pure.
import { describe, it, expect } from "vitest";
import { remintFile } from "./bot-file.js";
import type { BotFile, RuleCond, RuleSpec } from "./wire/types.gen.js";

const RULE_ID = /^[a-z2-7]{26}$/;
const TRIGGER_ID = /^[a-z2-7]{13}$/;

/** Two rules whose conditions name their triggers by id, at the top, nested, and through an event field. */
const FILE: BotFile = {
  format: "marotte-bot",
  version: "1.0",
  name: "CI watcher",
  goal: "Keep CI green.",
  steering: "Answer in English.",
  memory: true,
  model: "claude-sonnet-4.5",
  effort: "high",
  supervised: false,
  rules: [
    {
      id: "r7k2mq4xwz3a5b6c7d8e9f0g1h",
      spec: {
        name: "Weekday mornings",
        enabled: true,
        prompt: "Look at the queue.",
        triggers: [
          { id: "t-morning", kind: "at", at: { days: "weekdays", time: "09:00" } },
          { id: "t-every", kind: "every", every: { minutes: 120, anchor: "idle" } },
        ],
        condition: {
          op: "any",
          children: [
            { leaf: { kind: "triggered_by", by: { triggers: ["t-morning"] } } },
            {
              op: "all",
              children: [
                { leaf: { kind: "triggered_by", by: { triggers: ["t-every", "t-morning"] } } },
                {
                  leaf: {
                    kind: "event_field",
                    event: { field: "x", op: "is", value: "y", trigger: "t-every" },
                  },
                },
              ],
            },
          ],
        },
      },
    },
    {
      id: "rule-two",
      spec: {
        name: "Hourly",
        enabled: false,
        prompt: "Check in.",
        triggers: [{ id: "t-hour", kind: "every", every: { minutes: 60 } }],
        condition: { leaf: { kind: "triggered_by", by: { triggers: ["t-hour"] } } },
      },
    },
  ],
};

/** Every trigger id a condition names, in order. */
function named(c: RuleCond | undefined): string[] {
  if (c === undefined) {
    return [];
  }
  const own = [
    ...(c.leaf?.by?.triggers ?? []),
    ...(c.leaf?.event?.trigger === undefined ? [] : [c.leaf.event.trigger]),
  ];
  return own.concat((c.children ?? []).flatMap(named));
}

function ids(rules: readonly { readonly id: string; readonly spec: RuleSpec }[]): string[] {
  return rules.flatMap((r) => [r.id, ...r.spec.triggers.map((t) => t.id)]);
}

describe("remintFile", () => {
  it("gives every rule and trigger a new id of the shape the page mints", () => {
    const form = remintFile(FILE);
    expect(form.rules).toHaveLength(2);
    for (const r of form.rules) {
      expect(r.id).toMatch(RULE_ID);
      for (const t of r.spec.triggers) {
        expect(t.id).toMatch(TRIGGER_ID);
      }
    }
    const fresh = ids(form.rules);
    expect(new Set(fresh).size).toBe(fresh.length);
    expect(fresh.filter((id) => ids(FILE.rules).includes(id))).toEqual([]);
  });

  it("renames every triggered_by and event-field reference with its trigger", () => {
    const form = remintFile(FILE);
    const [a, b] = form.rules;
    const [morning, every] = a?.spec.triggers ?? [];
    expect(named(a?.spec.condition)).toEqual([morning?.id, every?.id, morning?.id, every?.id]);
    expect(named(b?.spec.condition)).toEqual([b?.spec.triggers[0]?.id]);
  });

  it("keeps everything else the file holds, in its order", () => {
    const form = remintFile(FILE);
    expect({ ...form, rules: [] }).toEqual({
      name: "CI watcher",
      goal: "Keep CI green.",
      steering: "Answer in English.",
      memory: true,
      supervised: false,
      model: "claude-sonnet-4.5",
      effort: "high",
      rules: [],
    });
    const [a, b] = form.rules;
    const m = a?.spec.triggers[0]?.id ?? "";
    const e = a?.spec.triggers[1]?.id ?? "";
    const h = b?.spec.triggers[0]?.id ?? "";
    expect(a?.spec).toEqual({
      name: "Weekday mornings",
      enabled: true,
      prompt: "Look at the queue.",
      triggers: [
        { id: m, kind: "at", at: { days: "weekdays", time: "09:00" } },
        { id: e, kind: "every", every: { minutes: 120, anchor: "idle" } },
      ],
      condition: {
        op: "any",
        children: [
          { leaf: { kind: "triggered_by", by: { triggers: [m] } } },
          {
            op: "all",
            children: [
              { leaf: { kind: "triggered_by", by: { triggers: [e, m] } } },
              {
                leaf: {
                  kind: "event_field",
                  event: { field: "x", op: "is", value: "y", trigger: e },
                },
              },
            ],
          },
        ],
      },
    });
    expect(b?.spec).toEqual({
      name: "Hourly",
      enabled: false,
      prompt: "Check in.",
      triggers: [{ id: h, kind: "every", every: { minutes: 60 } }],
      condition: { leaf: { kind: "triggered_by", by: { triggers: [h] } } },
    });
  });

  it("reads an absent steering and effort as empty", () => {
    const { steering: _s, effort: _e, ...rest } = FILE;
    const form = remintFile(rest);
    expect(form.steering).toBe("");
    expect(form.effort).toBe("");
  });

  it("shares no id between two reads of one file", () => {
    const first = ids(remintFile(FILE).rules);
    const second = ids(remintFile(FILE).rules);
    expect(first.filter((id) => second.includes(id))).toEqual([]);
  });

  it("leaves the file it read unchanged", () => {
    const before = structuredClone(FILE);
    remintFile(FILE);
    expect(FILE).toEqual(before);
  });
});
