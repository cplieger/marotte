// The simple setup's starting points (design.md §9.3): each is a template that writes one
// `RuleSpec`, and `simpleShapeOf` reads a stored rule back as a starting point only when the
// template would write that rule exactly, so the simple setup never drops what the Advanced page set.
import { ICON_RUN_WHEN_UI } from "./icons.js";
import { formatTimeOfDay } from "./locale-time.js";
import type { RuleCatalog, RuleSpec, RuleTrigger, TriggerKind } from "./wire/types.gen.js";

/** A starting point and its one choice, as the simple setup holds them. */
export interface SimplePick {
  readonly start: string;
  readonly choice: string;
}

interface Rhythm {
  readonly value: string;
  readonly label: () => string;
  /** The rhythm after "Checks in ", without the final stop. */
  readonly sentence: () => string;
  readonly trigger: () => RuleTrigger;
}

export interface StartingPoint {
  readonly id: string;
  readonly name: string;
  readonly help: string;
  /** The option's glyph, an icons.ts drawing. */
  readonly glyph: string;
  readonly choiceLabel: string;
  readonly defaultChoice: string;
  /** The trigger kinds its template writes; the point is drawn only when the catalogue lists each. */
  readonly kinds: readonly TriggerKind[];
  choices(): { value: string; label: string }[];
  /** Its summary sentence for one choice, "" for a choice it does not offer. */
  summary(choice: string): string;
  /** The rule's spec for one choice, over `stored` when given; null for a choice it does not offer. */
  write(stored: RuleSpec | null, choice: string): RuleSpec | null;
  /** The choice `spec` is, or null when the template would not write it. */
  read(spec: RuleSpec): string | null;
}

const CHECK_IN_NAME = "Check in on the goal";
const CHECK_IN_PROMPT =
  "Re-read your goal and your memory file, check the workflows you launched, then take the next step toward the goal. If nothing is due, answer in one line and stop.";

const every = (minutes: number): RuleTrigger => ({
  every: { anchor: "idle", minutes },
  id: "",
  kind: "every",
});

const hours = (n: number): Rhythm => {
  const words = n === 1 ? "Every hour" : `Every ${String(n)} hours`;
  return {
    value: `every-${String(n * 60)}`,
    label: () => words,
    sentence: () => `${words.toLowerCase()}, after its last reply`,
    trigger: () => every(n * 60),
  };
};

const RHYTHMS: readonly Rhythm[] = [
  hours(1),
  hours(2),
  hours(6),
  {
    value: "daily-0900",
    label: () => `Every morning at ${formatTimeOfDay("09:00")}`,
    sentence: () => `every morning at ${formatTimeOfDay("09:00")}`,
    trigger: () => ({ at: { days: "daily", time: "09:00" }, id: "", kind: "at" }),
  },
  {
    value: "monday-0900",
    label: () => `Every Monday at ${formatTimeOfDay("09:00")}`,
    sentence: () => `every Monday at ${formatTimeOfDay("09:00")}`,
    trigger: () => ({ at: { days: "weekdays", time: "09:00", weekdays: [1] }, id: "", kind: "at" }),
  },
];

/** `v` with every object's keys sorted, so two values compare by content alone. */
function canonical(v: unknown): string {
  return JSON.stringify(v, (_k, x: unknown) =>
    x !== null && typeof x === "object" && !Array.isArray(x)
      ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => a.localeCompare(b)))
      : x,
  );
}

export const CHECK_IN: StartingPoint = {
  id: "check_in",
  name: "Check in regularly",
  help: "Picks up where it left off, on a rhythm",
  glyph: ICON_RUN_WHEN_UI,
  choiceLabel: "Check in",
  defaultChoice: "every-120",
  kinds: ["every", "at"],
  choices: () => RHYTHMS.map((r) => ({ value: r.value, label: r.label() })),
  summary(choice) {
    const r = RHYTHMS.find((x) => x.value === choice);
    return r === undefined ? "" : `Checks in ${r.sentence()}.`;
  },
  write(stored, choice) {
    const r = RHYTHMS.find((x) => x.value === choice);
    if (r === undefined) {
      return null;
    }
    const trigger = { ...r.trigger(), id: stored?.triggers[0]?.id ?? "" };
    if (stored === null) {
      return { name: CHECK_IN_NAME, prompt: CHECK_IN_PROMPT, triggers: [trigger], enabled: true };
    }
    const spec: RuleSpec = { ...stored, prompt: CHECK_IN_PROMPT, triggers: [trigger] };
    delete spec.condition;
    return spec;
  },
  read(spec) {
    const [t, ...more] = spec.triggers;
    if (
      t === undefined ||
      more.length > 0 ||
      spec.condition !== undefined ||
      spec.prompt !== CHECK_IN_PROMPT
    ) {
      return null;
    }
    const got = canonical({ ...t, id: "" });
    return RHYTHMS.find((r) => canonical(r.trigger()) === got)?.value ?? null;
  },
};

const STARTING_POINTS: readonly StartingPoint[] = [CHECK_IN];

/** The starting points the catalogue can store, in the design's order. */
export function startingPointsFor(catalog: RuleCatalog): StartingPoint[] {
  const listed = new Set(catalog.kinds.map((k) => k.kind));
  return STARTING_POINTS.filter((p) => p.kinds.every((k) => listed.has(k)));
}

export function startingPoint(id: string): StartingPoint | undefined {
  return STARTING_POINTS.find((p) => p.id === id);
}

/** The starter rule a new Bot is created with: Check in regularly at its default rhythm. */
export function starterSpec(): RuleSpec {
  return applyStart(null, { start: CHECK_IN.id, choice: CHECK_IN.defaultChoice });
}

/** The rule `pick` writes, over `stored` (keeping its trigger id, name and enabled) or new; it
 *  throws for a pick no starting point offers, which only a programming error produces. */
export function applyStart(stored: RuleSpec | null, pick: SimplePick): RuleSpec {
  const spec = startingPoint(pick.start)?.write(stored, pick.choice) ?? null;
  if (spec === null) {
    throw new Error(`no starting point ${pick.start} / ${pick.choice}`);
  }
  return spec;
}

/** The starting point and choice `spec` is, ignoring its name and enabled, or null when the
 *  simple setup cannot edit it without dropping something. */
export function simpleShapeOf(spec: RuleSpec): SimplePick | null {
  for (const p of STARTING_POINTS) {
    const choice = p.read(spec);
    if (choice !== null) {
      return { start: p.id, choice };
    }
  }
  return null;
}
