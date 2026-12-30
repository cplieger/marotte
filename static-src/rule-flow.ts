// One rule's flow: its event and state items under AND and OR
// groups on the sortable list, each edit refused at its point when the engine could not store it
// (`rule-flow-map.ts` `flowRefusal`) and otherwise written back to the rule.
import { el, patch } from "@cplieger/reactive";
import { mintTriggerID } from "./bot-editor.js";
import { confirm } from "./confirm.js";
import { showContextMenu, type ContextMenuItem } from "./context-menu.js";
import { iconEl } from "./icon-el.js";
import { ICON_CIRCLE_CHECK_UI, ICON_CIRCLE_X_UI, ICON_MORE, ICON_ZAP } from "./icons.js";
import { announce } from "./legacy-ui/announce.js";
import { mountSortableTree } from "./sortable-tree.js";
import { indent, moveDown, moveUp, outdent } from "./sortable-tree-model.js";
import type { MakeGroup, Outcome, Tree, TreeGroup, TreeNode } from "./sortable-tree-model.js";
import {
  flowNodeId,
  flowOf,
  flowRefusal,
  pruned,
  removalRefusal,
  withFlow,
  without,
  type FlowEvent,
  type FlowGroup,
  type FlowNode,
  type FlowState,
} from "./rule-flow-map.js";
import { accountSite, leafPhrase, triggerPhrase } from "./rule-phrase.js";
import type {
  AtTrigger,
  CondOp,
  ConfiguredForge,
  EventLeaf,
  FieldOp,
  FieldType,
  LeafKind,
  RuleCatalog,
  RuleLeaf,
  RuleOpEntry,
  RuleParam,
  RuleSpec,
  RuleTrigger,
  TriggerKind,
  TriggerLimits,
} from "./wire/types.gen.js";

/** The connected git accounts, null while they are not read. */
export type GitAccounts = readonly ConfiguredForge[] | null;

interface RuleFlowOptions {
  readonly spec: RuleSpec;
  readonly catalog: RuleCatalog;
  readonly accounts: GitAccounts;
  /** Called with the whole rule after every accepted edit. */
  readonly onChange: (spec: RuleSpec) => void;
  /** Called when a control starts showing a value the rule cannot hold, with the message under it, and with null once
   *  it holds one again or leaves; `path` names the control ("trigger:<id>/at.time", "cond:<node>/time.from"). */
  readonly onInvalid?: (path: string, message: string | null) => void;
}

export interface RuleFlow {
  /** Draws `spec` changed outside the flow, or with other accounts, keeping each item that stayed in place and
   *  its focus. */
  update(spec: RuleSpec, accounts: GitAccounts): void;
  /** Shows a server's `error` at `path` (rule-relative, "triggers[0].every.minutes"): the control it marks, or null
   *  for a path the flow draws no field for. */
  showError(path: string, error: string): HTMLElement | null;
  dispose(): void;
}

type Unit = "minutes" | "hours" | "days";
const UNIT_MINUTES: Readonly<Record<Unit, number>> = { minutes: 1, hours: 60, days: 24 * 60 };
const unitFor = (m: number): Unit =>
  m % UNIT_MINUTES.days === 0 ? "days" : m % UNIT_MINUTES.hours === 0 ? "hours" : "minutes";

type MinutesBounds = Pick<RuleParam, "min" | "max"> | undefined;

/** The catalogue's bounds of an every trigger's interval. */
export function everyBounds(cat: RuleCatalog): MinutesBounds {
  return cat.kinds.find((k) => k.kind === "every")?.params.find((p) => p.name === "minutes");
}

/** What a field that holds m minutes, null for none, has to say, "" for a duration within its bounds. */
export function minutesError(m: number | null, bounds: MinutesBounds): string {
  const min = bounds?.min ?? 1;
  const max = bounds?.max ?? Infinity;
  if (m === null || m < min) {
    return `Enter ${String(min)} minutes or more`;
  }
  const unit = unitFor(max);
  return m > max ? `Enter ${String(max / UNIT_MINUTES[unit])} ${unit} or less` : "";
}

/** A trigger's fields a server's error is shown under, by path: its error line's key and its control. */
const TRIGGER_FIELDS: ReadonlyMap<string, { readonly error: string; readonly control: string }> =
  new Map([
    ["every.minutes", { error: "minutes", control: "number" }],
    ["git.connection", { error: "account", control: "account" }],
    ["limits.max_per_hour", { error: "per-hour", control: "per-hour" }],
  ]);

const WORD: Readonly<Record<CondOp, string>> = { all: "AND", any: "OR" };
const MONDAY_FIRST = [1, 2, 3, 4, 5, 6, 0];
const DAY_NAMES = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const WORK_WEEK = [1, 2, 3, 4, 5];
const MONTH_DAY_LAST = -1;

/** The kind select's words for a state, its operator's place marked by "…"; the catalogue has
 *  phrases for a filled item only. */
const LEAF_LABELS: Readonly<Partial<Record<LeafKind, string>>> = {
  bot_busy: "This Bot … working",
  bot_waiting: "This Bot … waiting on you",
  time_window: "The time … between two times",
  event_field: "A field of what happened …",
  rule_last_ran: "This rule …",
};

/** A leaf's operator choices other than an event field's: the positive, then the negative. */
const OPERATOR_WORDS: Readonly<Partial<Record<LeafKind, readonly [string, string]>>> = {
  rule_last_ran: ["last ran more than", "ran in the last"],
};

const capitalize = (s: string): string => s.charAt(0).toUpperCase() + s.slice(1);
const dropFills = (phrase: string): string => phrase.replace(/\s*\{\w+\}/g, "").trim();

function defaultLeaf(kind: LeafKind): RuleLeaf {
  switch (kind) {
    case "time_window":
      return { kind, time: { from: "08:00", to: "20:00", weekdays: WORK_WEEK } };
    case "rule_last_ran":
      return { kind, rule: { minutes: 6 * 60 } };
    case "event_field":
      return { kind, event: { field: "", op: "is", value: "" } };
    case "bot_busy":
    case "bot_waiting":
    case "triggered_by":
      return { kind };
  }
}

function defaultTrigger(kind: TriggerKind, id: string, cat: RuleCatalog): RuleTrigger {
  switch (kind) {
    case "every":
      return { id, kind, every: { anchor: "last", minutes: 60 } };
    case "at":
      return { id, kind, at: { days: "daily", time: "09:00" } };
    case "forge_reconnect": {
      const l = cat.limits;
      const limits: TriggerLimits = {
        hold: "fifo",
        hold_cap: l.default_hold_cap,
        max_per_hour: l.default_per_hour,
      };
      return { id, kind, git: {}, limits };
    }
  }
}

function nodesOf(g: FlowGroup, into = new Map<string, FlowNode>()): Map<string, FlowNode> {
  into.set(g.id, g);
  for (const c of g.children) {
    if (c.kind === "group") {
      nodesOf(c, into);
    } else {
      into.set(c.id, c);
    }
  }
  return into;
}

/** `next` with the ids of `prev`'s nodes at the same places and of the same kind. */
function keepIds<T extends FlowNode>(next: T, prev: FlowNode | undefined): T {
  if (prev?.kind !== next.kind) {
    return next;
  }
  if (next.kind !== "group" || prev.kind !== "group") {
    return { ...next, id: prev.id };
  }
  return {
    ...next,
    id: prev.id,
    children: next.children.map((c, i) => keepIds(c, prev.children[i])),
  };
}

/** `g` with `fn` applied to the node `id` wherever it is. */
function mapNode(g: FlowGroup, id: string, fn: (n: FlowNode) => FlowNode): FlowGroup {
  const children = g.children.map((c) =>
    c.id === id ? fn(c) : c.kind === "group" ? mapNode(c, id, fn) : c,
  );
  const self = { ...g, children };
  return g.id === id ? (fn(self) as FlowGroup) : self;
}

const sameRule = (a: RuleSpec, b: RuleSpec): boolean =>
  JSON.stringify([a.triggers, a.condition]) === JSON.stringify([b.triggers, b.condition]);

const reasonId = (id: string): string => `rule-flow-${id}-reason`;

export function mountRuleFlow(host: HTMLElement, opts: RuleFlowOptions): RuleFlow {
  const cat = opts.catalog;
  let spec = opts.spec;
  let accounts = opts.accounts;
  let flow = flowOf(spec);
  let nodes = nodesOf(flow);
  /** Groups the list made by a drop on a row's centre, until the flow holds them. */
  const made = new Map<string, CondOp>();
  const units = new Map<string, Unit>();
  const errors = new Map<string, string>();
  const refusals = new Map<string, string>();
  /** The text a control shows that the rule cannot hold, by error key, and the node and path it was reported under. */
  const raw = new Map<string, string>();
  const held = new Map<string, { readonly node: string; readonly path: string }>();
  const maxDepth = cat.rule.max_group_depth;
  const label = (n: FlowNode): string => {
    if (n.kind === "event") {
      return capitalize(triggerPhrase(n.trigger, cat));
    }
    return n.kind === "state" ? capitalize(leafPhrase(n.leaf, cat, spec.triggers)) : WORD[n.op];
  };
  const level = (depth: number): string => `level ${String(depth + 1)} of ${String(maxDepth + 1)}`;

  const treeOf = (g: FlowGroup): TreeGroup => ({
    kind: "group",
    id: g.id,
    label: label(g),
    children: g.children.map((c): TreeNode =>
      c.kind === "group" ? treeOf(c) : { kind: "row", id: c.id, label: label(c) },
    ),
  });

  const flowOfTree = (g: TreeGroup): FlowGroup => {
    const known = nodes.get(g.id);
    const op = known?.kind === "group" ? known.op : (made.get(g.id) ?? "all");
    const children = g.children.map((c): FlowNode => {
      const n = c.kind === "group" ? flowOfTree(c) : nodes.get(c.id);
      if (n === undefined) {
        throw new Error(`rule-flow: no item ${c.id}`);
      }
      return n;
    });
    return { kind: "group", id: g.id, op, children };
  };

  const refuse = (candidate: Tree): string | null => flowRefusal(flowOfTree(candidate), cat);

  const makeGroup: MakeGroup = (target, moving) => {
    const id = flowNodeId();
    const events = [target, moving].every((n) => nodes.get(n.id)?.kind === "event");
    const op: CondOp = events ? "any" : "all";
    made.set(id, op);
    return { id, label: WORD[op] };
  };

  const bar = el("div", { className: "rule-flow-root" });
  const listHost = el("div", { className: "rule-flow-list" });
  host.replaceChildren(bar, listHost);

  const adopt = (next: FlowGroup): void => {
    flow = pruned(next);
    nodes = nodesOf(flow);
    made.clear();
    for (const [key, h] of held) {
      if (!nodes.has(h.node)) {
        release(key);
      }
    }
  };

  /** Writes the flow into the rule and hands it on. */
  const write = (): void => {
    spec = withFlow(spec, flow);
    opts.onChange(spec);
  };

  /** Marks each node's element with its item kind, so the element holding the handle reads as
   *  the item it moves. */
  const mark = (): void => {
    for (const e of listHost.querySelectorAll<HTMLElement>("[data-sortable-node]")) {
      const kind = nodes.get(e.dataset["sortableNode"] ?? "")?.kind;
      e.classList.toggle("rule-flow-event", kind === "event");
      e.classList.toggle("rule-flow-state", kind === "state");
    }
  };

  const redraw = (): void => {
    patch(bar, joiner(flow, 0));
    list.update(treeOf(flow));
    mark();
  };

  /** Puts `next` in place and focuses what `focus` names; a flow the engine cannot store is
   *  refused, redrawing the one kept. */
  const commit = (next: FlowGroup, focus?: () => HTMLElement | null): boolean => {
    if (flowRefusal(next, cat) !== null) {
      redraw();
      return false;
    }
    adopt(next);
    write();
    redraw();
    const f = focus?.();
    f?.focus();
    return true;
  };

  const editNode = (id: string, fn: (n: FlowNode) => FlowNode): void => {
    commit(mapNode(flow, id, fn));
  };

  const setTrigger = (id: string, fn: (t: RuleTrigger) => RuleTrigger): void => {
    editNode(id, (n) => (n.kind === "event" ? { ...n, trigger: fn(n.trigger) } : n));
  };

  const setLeaf = (id: string, fn: (l: RuleLeaf) => RuleLeaf): void => {
    editNode(id, (n) => (n.kind === "state" ? { ...n, leaf: fn(n.leaf) } : n));
  };

  const setError = (key: string, error: string): void => {
    if ((errors.get(key) ?? "") === error) {
      return;
    }
    if (error === "") {
      errors.delete(key);
    } else {
      errors.set(key, error);
    }
    redraw();
  };

  /** Keeps `text` on screen under `message` and reports the control as holding no value. */
  const bad = (key: string, node: string, path: string, text: string, message: string): void => {
    raw.set(key, text);
    if (!held.has(key)) {
      held.set(key, { node, path });
    }
    opts.onInvalid?.(path, message);
    setError(key, message);
  };

  /** The control `key` holds a value again, or left. */
  function release(key: string): void {
    raw.delete(key);
    const h = held.get(key);
    if (h !== undefined) {
      held.delete(key);
      errors.delete(key);
      opts.onInvalid?.(h.path, null);
    }
  }

  const releaseNode = (id: string): void => {
    for (const key of [...errors.keys(), ...held.keys()]) {
      if (key.startsWith(`${id}-`)) {
        release(key);
        errors.delete(key);
      }
    }
  };

  const timeInput = (
    key: string,
    node: string,
    path: string,
    value: string,
    onset: (v: string) => void,
  ): HTMLElement =>
    withError(
      el("input", {
        type: "time",
        className: "rf-input",
        required: true,
        value: raw.get(key) ?? value,
        onchange: (e: Event) => {
          const v = (e.currentTarget as HTMLInputElement).value;
          if (/^\d\d:\d\d$/.test(v)) {
            release(key);
            onset(v);
          } else {
            bad(key, node, path, v, "Enter a time");
          }
        },
      }),
      key,
    );

  const q = (selector: string): HTMLElement | null => host.querySelector<HTMLElement>(selector);
  const kindOf = (id: string): HTMLElement | null =>
    q(`[data-sortable-node="${CSS.escape(id)}"] .rule-flow-kind`);
  const handleOf = (id: string): HTMLElement | null =>
    q(`[data-sortable-handle="${CSS.escape(id)}"]`);

  // ---- shared controls ----------------------------------------------------------------------

  const fieldId = (id: string, part: string): string => `rule-flow-${id}-${part}`;

  const labelled = (id: string, part: string, text: string, control: HTMLElement): HTMLElement => {
    control.id = fieldId(id, part);
    return el(
      "span",
      { className: "rule-flow-field" },
      el("label", { htmlFor: control.id, className: "rule-flow-label" }, text),
      control,
    );
  };

  const errorLine = (key: string): HTMLElement => {
    const error = errors.get(key) ?? "";
    return el(
      "p",
      { id: `rule-flow-${key}-error`, className: "section-hint field-error", hidden: error === "" },
      ...(error === "" ? [] : [iconEl(ICON_CIRCLE_X_UI), el("span", null, error)]),
    );
  };

  const withError = (control: HTMLElement, key: string): HTMLElement => {
    control.setAttribute("aria-describedby", `rule-flow-${key}-error`);
    if (errors.has(key)) {
      control.setAttribute("aria-invalid", "true");
    }
    return control;
  };

  const select = (
    choices: readonly (readonly [string, string])[],
    value: string,
    onpick: (v: string) => void,
    className = "rf-select",
  ): HTMLElement =>
    el(
      "select",
      {
        className,
        onchange: (e: Event) => {
          onpick((e.currentTarget as HTMLSelectElement).value);
        },
      },
      ...choices.map(([v, text]) => el("option", { value: v, selected: v === value }, text)),
    );

  const radios = (
    id: string,
    part: string,
    name: string,
    choices: readonly (readonly [string, string, string?])[],
    value: string,
    onpick: (v: string) => void,
  ): HTMLElement =>
    el(
      "div",
      { className: "rule-flow-choice", role: "radiogroup", "aria-label": name },
      ...choices.map(([v, text, help]) => {
        const helpId = help === undefined ? null : fieldId(id, `${part}-${v}-help`);
        return el(
          "span",
          { className: "rule-flow-option" },
          el(
            "label",
            null,
            el("input", {
              type: "radio",
              name: fieldId(id, part),
              value: v,
              checked: v === value,
              "aria-describedby": helpId,
              onchange: () => {
                onpick(v);
              },
            }),
            text,
          ),
          helpId === null ? null : el("span", { id: helpId, className: "section-hint" }, help),
        );
      }),
    );

  const weekdays = (days: readonly number[], ontoggle: (next: number[]) => void): HTMLElement =>
    el(
      "div",
      { className: "rule-flow-days", role: "group", "aria-label": "Days of the week" },
      ...MONDAY_FIRST.map((d) => {
        const on = days.includes(d);
        return el(
          "button",
          {
            type: "button",
            className: "btn-small rule-flow-day",
            "aria-pressed": String(on),
            "aria-label": DAY_NAMES[d],
            onclick: () => {
              const next = on ? days.filter((x) => x !== d) : [...days, d];
              if (next.length > 0) {
                ontoggle([...next].sort((a, b) => a - b));
              }
            },
          },
          cat.words.days[d] ?? "",
        );
      }),
    );

  /** A duration as a number and a unit; `bounds` are the stored minutes', checked on blur, and a blank number holds no
   *  value at all. */
  const duration = (
    id: string,
    path: string,
    name: string,
    minutes: number,
    bounds: MinutesBounds,
    onset: (m: number) => void,
  ): HTMLElement[] => {
    const unit = units.get(id) ?? unitFor(minutes);
    const key = `${id}-minutes`;
    const read = (input: HTMLInputElement): number | null => {
      const n = Number(input.value);
      return input.value.trim() === "" || !Number.isFinite(n) || n <= 0
        ? null
        : Math.round(n * UNIT_MINUTES[unit]);
    };
    const number = withError(
      el("input", {
        type: "number",
        className: "rf-input rule-flow-number",
        min: "1",
        inputmode: "numeric",
        value: raw.get(key) ?? String(minutes / UNIT_MINUTES[unit]),
        oninput: (e: Event) => {
          const input = e.currentTarget as HTMLInputElement;
          const m = read(input);
          if (m === null) {
            bad(key, id, path, input.value, minutesError(m, bounds));
            return;
          }
          release(key);
          if (errors.has(key) && minutesError(m, bounds) === "") {
            errors.delete(key);
          }
          onset(m);
        },
        onblur: (e: Event) => {
          const m = read(e.currentTarget as HTMLInputElement);
          setError(key, minutesError(m, bounds));
        },
      }),
      key,
    );
    const unitSelect = select(
      (Object.keys(UNIT_MINUTES) as Unit[]).map((u) => [u, u] as const),
      unit,
      (u) => {
        const next = u as Unit;
        const m = Math.round((minutes / UNIT_MINUTES[unit]) * UNIT_MINUTES[next]);
        units.set(id, next);
        release(key);
        if (minutesError(m, bounds) === "") {
          setError(key, "");
        }
        onset(m);
      },
    );
    return [
      labelled(id, "number", name, number),
      labelled(id, "unit", "Unit", unitSelect),
      errorLine(key),
    ];
  };

  // ---- event items --------------------------------------------------------------------------

  const kindSelect = (n: FlowEvent): HTMLElement => {
    const families = [...new Set(cat.kinds.map((k) => k.group))];
    return el(
      "select",
      {
        className: "rf-select rule-flow-kind",
        onchange: (e: Event) => {
          const kind = (e.currentTarget as HTMLSelectElement).value as TriggerKind;
          units.delete(n.id);
          releaseNode(n.id);
          setTrigger(n.id, (t) => defaultTrigger(kind, t.id, cat));
        },
      },
      ...families.map((group) =>
        el(
          "optgroup",
          { label: group },
          ...cat.kinds
            .filter((k) => k.group === group)
            .map((k) =>
              el("option", { value: k.kind, selected: k.kind === n.trigger.kind }, k.label),
            ),
        ),
      ),
    );
  };

  const atFields = (n: FlowEvent, at: AtTrigger): (HTMLElement | null)[] => {
    const setAt = (fn: (a: AtTrigger) => AtTrigger): void => {
      setTrigger(n.id, (t) => (t.at === undefined ? t : { ...t, at: fn(t.at) }));
    };
    const days = radios(
      n.id,
      "days",
      "Days",
      [
        ["daily", "Every day"],
        ["weekdays", "Some weekdays"],
        ["monthly", "A day of the month"],
      ],
      at.days,
      (v) => {
        setAt((a) => {
          const base = { time: a.time };
          if (v === "weekdays") {
            return { ...base, days: "weekdays", weekdays: WORK_WEEK };
          }
          return v === "monthly"
            ? { ...base, days: "monthly", month_day: 1 }
            : { ...base, days: "daily" };
        });
      },
    );
    const which =
      at.days === "weekdays"
        ? weekdays(at.weekdays ?? [], (weekdays) => {
            setAt((a) => ({ ...a, weekdays }));
          })
        : at.days === "monthly"
          ? labelled(
              n.id,
              "day",
              "Day",
              select(
                [
                  ...Array.from({ length: 31 }, (_, i) => [String(i + 1), String(i + 1)] as const),
                  [String(MONTH_DAY_LAST), "Last day"] as const,
                ],
                String(at.month_day ?? 1),
                (v) => {
                  setAt((a) => ({ ...a, month_day: Number(v) }));
                },
              ),
            )
          : null;
    const time = timeInput(
      `${n.id}-time`,
      n.id,
      `trigger:${n.trigger.id}/at.time`,
      at.time,
      (v) => {
        setAt((a) => ({ ...a, time: v }));
      },
    );
    const zone = cat.zone ?? "";
    return [
      days,
      which,
      labelled(n.id, "time", "Time", time),
      errorLine(`${n.id}-time`),
      zone === ""
        ? null
        : el("p", { className: "section-hint" }, `${zone}, this server's time zone`),
    ];
  };

  const accountField = (n: FlowEvent, watched: string): HTMLElement[] => {
    const choices = (accounts ?? []).map((a) => {
      const who = a.username ?? "";
      return [a.id, who === "" ? a.host : `${who} at ${a.host}`] as const;
    });
    const missing = watched !== "" && !choices.some(([id]) => id === watched);
    const kept = accountSite(watched) + (accounts === null ? "" : " (not connected)");
    const key = `${n.id}-account`;
    const control = select(
      [["", "Any account"], ...choices, ...(missing ? [[watched, kept] as const] : [])],
      watched,
      (id) => {
        errors.delete(key);
        setTrigger(n.id, (t) => ({ ...t, git: id === "" ? {} : { connection: id } }));
      },
    );
    const field = labelled(n.id, "account", "Account", withError(control, key));
    // Drawn anew when the accounts move: `patch` moves an added option out of its template's select, which then picks
    // another one, and that pick is what it copies.
    field.dataset["col"] = JSON.stringify(choices);
    const hint =
      accounts === null
        ? "The accounts are not read yet"
        : accounts.length === 0
          ? "No account is connected. Connect one under Integrations in Settings"
          : "";
    return [
      field,
      errorLine(key),
      ...(hint === "" ? [] : [el("p", { className: "section-hint" }, hint)]),
    ];
  };

  const perHour = (n: FlowEvent, limits: TriggerLimits): HTMLElement[] => {
    const { min_per_hour: min, max_per_hour: max } = cat.limits;
    const key = `${n.id}-per-hour`;
    const path = `trigger:${n.trigger.id}/limits.max_per_hour`;
    const number = el("input", {
      type: "number",
      className: "rf-input rule-flow-number",
      min: String(min),
      max: String(max),
      inputmode: "numeric",
      "aria-label": "At most this many an hour",
      value: raw.get(key) ?? String(limits.max_per_hour),
      oninput: (e: Event) => {
        const text = (e.currentTarget as HTMLInputElement).value;
        const v = Number(text);
        if (!Number.isInteger(v) || v < min || v > max) {
          bad(key, n.id, path, text, `Use ${String(min)} to ${String(max)} an hour`);
          return;
        }
        release(key);
        errors.delete(key);
        setTrigger(n.id, (t) => ({ ...t, limits: { ...limits, max_per_hour: v } }));
      },
    });
    const field = labelled(n.id, "per-hour", "At most", withError(number, key));
    field.append(el("span", { className: "rule-flow-label" }, "an hour"));
    return [field, errorLine(key)];
  };

  const eventItem = (n: FlowEvent): HTMLElement => {
    const t = n.trigger;
    const entry = cat.kinds.find((k) => k.kind === t.kind);
    const fields: (HTMLElement | null)[] = [];
    if (t.every !== undefined) {
      const every = t.every;
      fields.push(
        ...duration(
          n.id,
          `trigger:${t.id}/every.minutes`,
          "Every",
          every.minutes,
          everyBounds(cat),
          (minutes) => {
            setTrigger(n.id, (x) => ({ ...x, every: { ...every, minutes } }));
          },
        ),
        radios(
          n.id,
          "anchor",
          "Count from",
          [
            [
              "last",
              "The last time this trigger came up",
              "Checked or sent, the next one is a full interval later",
            ],
            [
              "idle",
              "This Bot's last turn",
              "Waits until the Bot has been quiet this long, so it never interrupts work",
            ],
          ],
          every.anchor ?? "last",
          (anchor) => {
            setTrigger(n.id, (x) => ({
              ...x,
              every: { ...every, anchor: anchor as "last" | "idle" },
            }));
          },
        ),
      );
    } else if (t.at !== undefined) {
      fields.push(...atFields(n, t.at));
    } else if (t.git !== undefined) {
      fields.push(...accountField(n, t.git.connection ?? ""));
    }
    if (t.limits !== undefined) {
      fields.push(...perHour(n, t.limits));
    }
    return el(
      "div",
      { className: "rule-flow-item" },
      el(
        "div",
        { className: "rule-flow-line" },
        iconEl(ICON_ZAP),
        labelled(n.id, "kind", "What happens", kindSelect(n)),
        moreButton(n),
      ),
      el("div", { className: "rule-flow-fields" }, ...fields),
      entry?.time === true
        ? el("p", { className: "section-hint" }, "A schedule paces itself")
        : null,
    );
  };

  // ---- state items --------------------------------------------------------------------------

  const fieldNames = (): string[] => {
    const kinds = new Set(spec.triggers.map((t) => t.kind));
    const own = cat.kinds.filter((k) => kinds.has(k.kind)).flatMap((k) => k.fields);
    return [...new Set([...own, ...cat.common_fields])];
  };

  /** The type of the field an event check reads, from the kinds of the triggers it can see. */
  const fieldType = (ev: EventLeaf): FieldType => {
    const scope = ev.trigger ?? "";
    const kinds = new Set(
      spec.triggers.filter((t) => scope === "" || t.id === scope).map((t) => t.kind),
    );
    const own = cat.kinds.filter((k) => kinds.has(k.kind));
    if (
      cat.common_numbers.includes(ev.field) ||
      own.some((k) => k.numbers?.includes(ev.field) === true)
    ) {
      return "number";
    }
    return own.some((k) => k.lists?.includes(ev.field) === true) ? "list" : "text";
  };

  const opsFor = (ev: EventLeaf): RuleOpEntry[] => {
    const type = fieldType(ev);
    return cat.ops.filter((o) => o.types.includes(type));
  };

  /** `ev` comparing with `op`, its value or values in the shape `op` reads. */
  const shaped = (ev: EventLeaf, op: FieldOp): EventLeaf => {
    const event = { ...ev, op };
    if (op === "one_of") {
      delete event.value;
      event.values = event.values ?? [];
    } else {
      delete event.values;
      if (op === "is_set") {
        delete event.value;
      } else {
        event.value = event.value ?? "";
      }
    }
    return event;
  };

  const operatorChoices = (l: RuleLeaf): (readonly [string, string])[] => {
    if (l.event !== undefined) {
      return opsFor(l.event).flatMap((o: RuleOpEntry) => [
        [o.op, dropFills(o.phrase)] as const,
        [`not:${o.op}`, dropFills(o.negative)] as const,
      ]);
    }
    const [is, not] = OPERATOR_WORDS[l.kind] ?? ["is", "is not"];
    return [
      ["is", is],
      ["not", not],
    ];
  };

  const operatorOf = (l: RuleLeaf): string => {
    const not = l.not === true;
    if (l.event !== undefined) {
      return `${not ? "not:" : ""}${l.event.op}`;
    }
    return not ? "not" : "is";
  };

  const setOperator = (id: string, v: string): void => {
    setLeaf(id, (l) => {
      const not = v.startsWith("not");
      const next: RuleLeaf = { ...l };
      if (not) {
        next.not = true;
      } else {
        delete next.not;
      }
      if (next.event !== undefined) {
        next.event = shaped(next.event, (not ? v.slice("not:".length) : v) as FieldOp);
      }
      return next;
    });
  };

  const stateFields = (n: FlowState): (HTMLElement | null)[] => {
    const l = n.leaf;
    if (l.time !== undefined) {
      const time = l.time;
      const at = (part: "from" | "to", text: string): HTMLElement[] => [
        labelled(
          n.id,
          part,
          text,
          timeInput(`${n.id}-${part}`, n.id, `cond:${n.id}/time.${part}`, time[part], (v) => {
            setLeaf(n.id, (x) => ({ ...x, time: { ...time, [part]: v } }));
          }),
        ),
        errorLine(`${n.id}-${part}`),
      ];
      return [
        ...at("from", "From"),
        ...at("to", "To"),
        weekdays(time.weekdays, (weekdays) => {
          setLeaf(n.id, (x) => ({ ...x, time: { ...time, weekdays } }));
        }),
      ];
    }
    if (l.rule !== undefined) {
      return duration(
        n.id,
        `cond:${n.id}/rule.minutes`,
        "How long",
        l.rule.minutes,
        cat.leaves
          .find((e) => e.kind === "rule_last_ran")
          ?.params.find((p) => p.name === "minutes"),
        (minutes) => {
          setLeaf(n.id, (x) => ({ ...x, rule: { minutes } }));
        },
      );
    }
    if (l.event !== undefined) {
      const ev = l.event;
      const listId = fieldId(n.id, "fields");
      const op = cat.ops.find((o) => o.op === ev.op);
      const setEvent = (patchEvent: Partial<typeof ev>): void => {
        setLeaf(n.id, (x) =>
          x.event === undefined ? x : { ...x, event: { ...x.event, ...patchEvent } },
        );
      };
      const text = (
        part: string,
        name: string,
        value: string,
        onset: (v: string) => void,
      ): HTMLElement =>
        labelled(
          n.id,
          part,
          name,
          el("input", {
            type: "text",
            className: "rf-input",
            autocomplete: "off",
            value,
            ...(part === "field" ? { list: listId } : {}),
            oninput: (e: Event) => {
              onset((e.currentTarget as HTMLInputElement).value);
            },
          }),
        );
      return [
        text("field", "Field", ev.field, (field) => {
          setLeaf(n.id, (x) => {
            if (x.event === undefined) {
              return x;
            }
            const moved = { ...x.event, field };
            const ops = opsFor(moved);
            const first = ops[0];
            return ops.some((o) => o.op === moved.op) || first === undefined
              ? { ...x, event: moved }
              : { ...x, event: shaped(moved, first.op) };
          });
        }),
        el("datalist", { id: listId }, ...fieldNames().map((f) => el("option", { value: f }))),
        ev.op === "one_of"
          ? labelled(
              n.id,
              "values",
              "Values, one per line",
              el("textarea", {
                className: "page-textarea",
                rows: 3,
                value: (ev.values ?? []).join("\n"),
                oninput: (e: Event) => {
                  const values = (e.currentTarget as HTMLTextAreaElement).value
                    .split("\n")
                    .map((v) => v.trim())
                    .filter((v) => v !== "");
                  setEvent({ values });
                },
              }),
            )
          : op?.value === true
            ? text("value", "Value", ev.value ?? "", (value) => {
                setEvent({ value });
              })
            : null,
      ];
    }
    return [];
  };

  const leafSelect = (n: FlowState): HTMLElement => {
    const offered = cat.leaves.filter((e) => e.kind !== "triggered_by");
    const families = [...new Set(offered.map((e) => e.group))];
    return el(
      "select",
      {
        className: "rf-select rule-flow-kind",
        onchange: (e: Event) => {
          const kind = (e.currentTarget as HTMLSelectElement).value as LeafKind;
          units.delete(n.id);
          releaseNode(n.id);
          setLeaf(n.id, () => defaultLeaf(kind));
        },
      },
      ...families.map((group) =>
        el(
          "optgroup",
          { label: group },
          ...offered
            .filter((e) => e.group === group)
            .map((e) =>
              el(
                "option",
                { value: e.kind, selected: e.kind === n.leaf.kind },
                LEAF_LABELS[e.kind] ?? e.kind,
              ),
            ),
        ),
      ),
    );
  };

  /** A `triggered_by` the stored rule holds where the flow has no event slot for it, kept as it is. */
  const fixedItem = (n: FlowState): HTMLElement =>
    el(
      "div",
      { className: "rule-flow-item" },
      el(
        "div",
        { className: "rule-flow-line" },
        iconEl(ICON_CIRCLE_CHECK_UI),
        el("span", { className: "rule-flow-fixed" }, label(n)),
        moreButton(n),
      ),
      el("p", { className: "section-hint" }, "This part can't be edited here"),
    );

  const stateItem = (n: FlowState): HTMLElement =>
    el(
      "div",
      { className: "rule-flow-item" },
      el(
        "div",
        { className: "rule-flow-line" },
        iconEl(ICON_CIRCLE_CHECK_UI),
        labelled(n.id, "kind", "What is true", leafSelect(n)),
        labelled(
          n.id,
          "op",
          "Operator",
          select(operatorChoices(n.leaf), operatorOf(n.leaf), (v) => {
            setOperator(n.id, v);
          }),
        ),
        moreButton(n),
      ),
      el("div", { className: "rule-flow-fields" }, ...stateFields(n)),
    );

  // ---- groups -------------------------------------------------------------------------------

  const switchJoiner = (g: FlowGroup, depth: number): void => {
    const op: CondOp = g.op === "all" ? "any" : "all";
    const next = mapNode(flow, g.id, (n) => (n.kind === "group" ? { ...n, op } : n));
    const why = flowRefusal(next, cat);
    if (why !== null) {
      refusals.set(g.id, why);
      redraw();
      return;
    }
    refusals.delete(g.id);
    commit(next);
    const who = depth === 0 ? "The flow" : "This group";
    announce(`${who} now joins with ${WORD[op]}, ${level(depth)}`);
  };

  const joiner = (g: FlowGroup, depth: number): HTMLElement => {
    const why = refusals.get(g.id) ?? "";
    const other = WORD[g.op === "all" ? "any" : "all"];
    return el(
      "span",
      { className: "rule-flow-joiner-row" },
      el(
        "button",
        {
          type: "button",
          className: "btn-small rule-flow-joiner",
          "aria-label": `${WORD[g.op]}. Switch this group to ${other}`,
          "aria-describedby": why === "" ? null : reasonId(g.id),
          onclick: () => {
            switchJoiner(g, depth);
          },
        },
        WORD[g.op],
      ),
      el(
        "span",
        { id: reasonId(g.id), className: "section-hint field-error", hidden: why === "" },
        ...(why === "" ? [] : [iconEl(ICON_CIRCLE_X_UI), el("span", null, why)]),
      ),
    );
  };

  const groupHead = (g: FlowGroup, depth: number): HTMLElement =>
    el("div", { className: "rule-flow-group-head" }, joiner(g, depth), moreButton(g));

  const withChild = (g: FlowGroup, node: FlowNode): FlowGroup =>
    mapNode(flow, g.id, (n) =>
      n.kind === "group" ? { ...n, children: [...n.children, node] } : n,
    );

  const add = (g: FlowGroup, node: FlowNode): void => {
    const next = withChild(g, node);
    const focusId = node.kind === "group" ? (node.children[0]?.id ?? node.id) : node.id;
    commit(next, () => kindOf(focusId));
  };

  const newState = (): FlowState => {
    const first = cat.leaves.find((e) => e.kind !== "triggered_by")?.kind ?? "bot_busy";
    return { kind: "state", id: flowNodeId(), leaf: defaultLeaf(first) };
  };
  const newEvent = (): FlowEvent => ({
    kind: "event",
    id: flowNodeId(),
    trigger: defaultTrigger(cat.kinds[0]?.kind ?? "every", mintTriggerID(), cat),
  });
  const newGroup = (): FlowGroup => ({
    kind: "group",
    id: flowNodeId(),
    op: "all",
    children: [newState()],
  });

  const groupEnd = (g: FlowGroup): HTMLElement => {
    const full = `A group holds at most ${String(cat.rule.max_group_children)} items`;
    const stateWhy = flowRefusal(withChild(g, newState()), cat);
    const addWhy = stateWhy === full ? full : null;
    const groupWhy = flowRefusal(withChild(g, newGroup()), cat);
    const button = (text: string, why: string | null, onclick: (e: Event) => void): HTMLElement =>
      el(
        "button",
        {
          type: "button",
          className: "btn-small",
          disabled: why !== null,
          "data-tooltip": why,
          "aria-haspopup": text === "Add" ? "menu" : null,
          onclick,
        },
        text,
      );
    return el(
      "div",
      { className: "rule-flow-end" },
      button("Add", addWhy, (e) => {
        const at = (e.currentTarget as HTMLElement).getBoundingClientRect();
        const happens = flowRefusal(withChild(g, newEvent()), cat);
        const item = (text: string, why: string | null, action: () => void): ContextMenuItem => ({
          label: text,
          action,
          ...(why === null ? {} : { disabled: true, description: why }),
        });
        showContextMenu(
          [
            item("Something happens", happens, () => {
              add(g, newEvent());
            }),
            item("Something is true", stateWhy, () => {
              add(g, newState());
            }),
          ],
          { x: at.left, y: at.bottom },
          { returnFocus: e.currentTarget as HTMLElement, label: "Add" },
        );
      }),
      button("Add group", groupWhy, () => {
        add(g, newGroup());
      }),
    );
  };

  // ---- the item menu ------------------------------------------------------------------------

  const outcomeWhy = (o: Outcome): string | null => (o.kind === "refused" ? o.reason : null);

  const countWord = (n: number): string => (n === 1 ? "1 item" : `${String(n)} items`);

  const remove = async (n: FlowNode): Promise<void> => {
    const members = n.kind === "group" ? n.children.length : 0;
    if (
      members > 0 &&
      !(await confirm({
        title: `Remove this group and its ${countWord(members)}?`,
        confirmLabel: "Remove",
        variant: "destructive",
      }))
    ) {
      return;
    }
    handleOf(n.id)?.focus();
    if (commit(without(flow, n.id)) && members > 0) {
      announce(`Group removed with its ${countWord(members)}`);
    }
  };

  const wrap = (n: FlowNode): FlowGroup => {
    const op: CondOp = n.kind === "event" ? "any" : "all";
    return mapNode(flow, n.id, (x) => ({ kind: "group", id: flowNodeId(), op, children: [x] }));
  };

  const openMenu = (n: FlowNode, button: HTMLElement): void => {
    const tree = treeOf(flow);
    const at = button.getBoundingClientRect();
    const point = { x: at.left, y: at.bottom };
    const name = label(n);
    const moveItem = (
      text: string,
      o: Outcome,
      direction: "up" | "down" | "indent" | "outdent",
    ): ContextMenuItem => {
      const why = outcomeWhy(o);
      return {
        label: text,
        action: () => {
          list.move(n.id, direction);
        },
        ...(why === null ? {} : { disabled: true, description: why }),
      };
    };
    const grouped = wrap(n);
    const groupWhy = flowRefusal(grouped, cat);
    const removeWhy = removalRefusal(flow, n.id, cat);
    showContextMenu(
      [
        moveItem("Move up", moveUp(tree, n.id, refuse), "up"),
        moveItem("Move down", moveDown(tree, n.id, refuse), "down"),
        moveItem("Indent", indent(tree, n.id, refuse, makeGroup), "indent"),
        moveItem("Outdent", outdent(tree, n.id, refuse), "outdent"),
        {
          label: "Move to…",
          action: () => {
            list.openMoveTo(n.id, point);
          },
        },
        {
          label: "Make a group",
          action: () => {
            if (commit(grouped, () => handleOf(n.id))) {
              announce(`${name} is now in a new group of its own`);
            }
          },
          ...(groupWhy === null ? {} : { disabled: true, description: groupWhy }),
        },
        {
          label: "Remove",
          action: () => {
            void remove(n);
          },
          ...(removeWhy === null ? {} : { disabled: true, description: removeWhy }),
        },
      ],
      point,
      { returnFocus: button, label: `More for ${name}` },
    );
  };

  const moreButton = (n: FlowNode): HTMLElement =>
    el(
      "button",
      {
        type: "button",
        className: "btn-small rule-flow-more",
        "aria-haspopup": "menu",
        "aria-label": `More for ${label(n)}`,
        onclick: (e: Event) => {
          const current = nodes.get(n.id);
          if (current !== undefined) {
            openMenu(current, e.currentTarget as HTMLElement);
          }
        },
      },
      iconEl(ICON_MORE),
    );

  const list = mountSortableTree(listHost, {
    tree: treeOf(flow),
    refuse,
    makeGroup,
    maxDepth,
    onChange: (tree) => {
      adopt(flowOfTree(tree));
      write();
      redraw();
    },
    renderContent: (node, depth) => {
      const n = nodes.get(node.id);
      if (n?.kind === "event") {
        return eventItem(n);
      }
      if (n?.kind === "state") {
        return n.leaf.kind === "triggered_by" ? fixedItem(n) : stateItem(n);
      }
      return n?.kind === "group" ? groupHead(n, depth) : el("span", null, node.label);
    },
    renderGroupEnd: (group) => {
      const g = nodes.get(group.id);
      return g?.kind === "group" ? groupEnd(g) : null;
    },
  });

  patch(bar, joiner(flow, 0));
  mark();

  return {
    update(next: RuleSpec, connected: GitAccounts): void {
      const changed = !sameRule(next, spec);
      const moved = connected !== accounts;
      spec = next;
      accounts = connected;
      if (changed) {
        adopt(keepIds(flowOf(next), flow));
      }
      if (changed || moved) {
        // A field drawn anew loses the focus it had.
        const id = document.activeElement?.id ?? "";
        redraw();
        if (id !== "" && document.activeElement?.id !== id) {
          q(`#${CSS.escape(id)}`)?.focus();
        }
      }
    },
    showError(path: string, error: string): HTMLElement | null {
      const m = /^triggers\[(\d+)\]\.(.+)$/.exec(path);
      const field = TRIGGER_FIELDS.get(m?.[2] ?? "");
      const t = m === null ? undefined : spec.triggers[Number(m[1])];
      const n = [...nodes.values()].find(
        (x) =>
          x.kind === "event" &&
          (x.trigger === t || (t !== undefined && t.id !== "" && x.trigger.id === t.id)),
      );
      if (n === undefined || field === undefined) {
        return null;
      }
      setError(`${n.id}-${field.error}`, error);
      return q(`#${CSS.escape(fieldId(n.id, field.control))}`);
    },
    dispose(): void {
      for (const key of [...held.keys()]) {
        release(key);
      }
      list.dispose();
      host.replaceChildren();
    },
  };
}
