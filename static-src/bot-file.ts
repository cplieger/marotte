// A Bot file read into a draft's form, and the words for a refused import.
import { fieldLabel, mintRuleID, mintTriggerID, type Form } from "./bot-editor.js";
import type { BotFile, RuleCond, RuleSpec } from "./wire/types.gen.js";

/** The largest file the server imports (`botfile.MaxFileBytes`); a larger one is refused unread. */
export const BOT_FILE_MAX_BYTES = 4 * 1024 * 1024;

export const FILE_TOO_BIG = `This file is over ${String(BOT_FILE_MAX_BYTES / (1024 * 1024))} MB, more than this marotte imports.`;

function renamed(c: RuleCond, ids: ReadonlyMap<string, string>): RuleCond {
  const to = (id: string): string => ids.get(id) ?? id;
  const leaf = c.leaf;
  return {
    ...c,
    ...(leaf === undefined
      ? {}
      : {
          leaf: {
            ...leaf,
            ...(leaf.by === undefined
              ? {}
              : { by: { ...leaf.by, triggers: leaf.by.triggers.map(to) } }),
            ...(leaf.event?.trigger === undefined
              ? {}
              : { event: { ...leaf.event, trigger: to(leaf.event.trigger) } }),
          },
        }),
    ...(c.children === undefined ? {} : { children: c.children.map((x) => renamed(x, ids)) }),
  };
}

function remintSpec(spec: RuleSpec): RuleSpec {
  const ids = new Map<string, string>();
  const triggers = spec.triggers.map((t) => {
    const id = mintTriggerID();
    ids.set(t.id, id);
    return { ...t, id };
  });
  return {
    ...spec,
    triggers,
    ...(spec.condition === undefined ? {} : { condition: renamed(spec.condition, ids) }),
  };
}

/** `file` as a new draft's form: every rule and trigger under a new id, every reference to a trigger renamed with it. */
export function remintFile(file: BotFile): Form {
  return {
    name: file.name,
    goal: file.goal,
    steering: file.steering ?? "",
    memory: file.memory,
    supervised: file.supervised,
    model: file.model,
    effort: file.effort ?? "",
    rules: file.rules.map((r) => ({ id: mintRuleID(), spec: remintSpec(r.spec) })),
  };
}

/** Where a refusal's path points, as the page names it: "rule 3, trigger 1: ", "Goal: ", or "" for the file. */
function placeOf(path: string): string {
  const rule = /^rules\[(\d+)\](?:\.triggers\[(\d+)\])?/.exec(path);
  if (rule !== null) {
    const [, n = "0", k] = rule;
    const trigger = k === undefined ? "" : `, trigger ${String(Number(k) + 1)}`;
    return `rule ${String(Number(n) + 1)}${trigger}: `;
  }
  const top = /^[a-z_]+/.exec(path)?.[0];
  return top === undefined ? "" : `${fieldLabel(top)}: `;
}

/** A refused import's line: its first error with its place and the count of the others, else `error`. */
export function importRefusal(
  fields: readonly { readonly field: string; readonly error: string }[],
  error: string,
): string {
  const [first, ...more] = fields;
  const said = first === undefined ? error : `${placeOf(first.field)}${first.error}`;
  const others = more.length === 0 ? "" : ` (and ${String(more.length)} more)`;
  return `Couldn't import this file: ${said}${others}`;
}
