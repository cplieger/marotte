// A trigger or a state item in the catalogue's own words: the client
// fills the catalogue's templates as internal/rule's phrase.go does, and
// internal/rule's TestClientPhraseFixture pins the two to one fixture. Times of day follow the
// Clock setting.
import { formatTimeOfDay } from "./locale-time.js";
import type {
  GitTrigger,
  RuleCatalog,
  RuleKindEntry,
  RuleLeaf,
  RuleTrigger,
  RuleWords,
} from "./wire/types.gen.js";

const MONTH_DAY_LAST = -1;

function fill(template: string, values: Record<string, string>): string {
  return template.replace(/\{(\w+)\}/g, (whole, name: string) =>
    Object.hasOwn(values, name) ? (values[name] ?? whole) : whole,
  );
}

/** A duration in days, hours and minutes, each zero unit left out: "1 h 30 min", "2 d". */
function formatMinutes(m: number, w: RuleWords): string {
  if (m <= 0) {
    return `0 ${w.minute}`;
  }
  const parts: string[] = [];
  let left = m;
  for (const [word, size] of [
    [w.day, 24 * 60],
    [w.hour, 60],
    [w.minute, 1],
  ] as const) {
    const n = Math.floor(left / size);
    if (n > 0) {
      parts.push(`${String(n)} ${word}`);
      left -= n * size;
    }
  }
  return parts.join(" ");
}

function mondayFirst(days: readonly number[]): number[] {
  const has = new Set(days.filter((d) => d >= 0 && d < 7));
  return [1, 2, 3, 4, 5, 6, 0].filter((d) => has.has(d));
}

/** {days}: "every day", else "on " and the days, a run of three or more as "Mon to Fri". */
function daysPhrase(days: readonly number[], w: RuleWords): string {
  const set = mondayFirst(days);
  if (set.length === 7) {
    return w.every_day;
  }
  const name = (d: number | undefined): string => w.days[d ?? 0] ?? "";
  const parts: string[] = [];
  for (let i = 0; i < set.length;) {
    let j = i;
    while (j + 1 < set.length && ((set[j] ?? 0) + 1) % 7 === set[j + 1]) {
      j++;
    }
    if (j - i >= 2) {
      parts.push(`${name(set[i])} to ${name(set[j])}`);
    } else {
      for (let k = i; k <= j; k++) {
        parts.push(name(set[k]));
      }
    }
    i = j + 1;
  }
  return `on ${parts.join(", ")}`;
}

/** {weekdays}: one day as "Mondays", Monday to Friday as "weekdays", else as {days}. */
function weekdaysPhrase(days: readonly number[], w: RuleWords): string {
  const set = mondayFirst(days);
  if (set.length === 1) {
    return w.days_plural[set[0] ?? 0] ?? "";
  }
  if (set.join() === "1,2,3,4,5") {
    return w.weekdays;
  }
  return daysPhrase(days, w);
}

/** {month_day}: "the last day", "the 1st", "the 22nd". */
function monthDayPhrase(day: number, w: RuleWords): string {
  if (day === MONTH_DAY_LAST) {
    return w.last_day;
  }
  let suffix = "th";
  if (day % 100 < 11 || day % 100 > 13) {
    suffix = ["th", "st", "nd", "rd"][day % 10] ?? "th";
  }
  return `the ${String(day)}${suffix}`;
}

/** The site of the git account `id` ("github:github.com") names. */
export function accountSite(id: string): string {
  return id.slice(id.indexOf(":") + 1);
}

/** Whether the git account `id` is at a GitLab site, which has one pipeline and no workflow files. */
export function atGitLab(id: string): boolean {
  return id.startsWith("gitlab:");
}

/** The template a git trigger is said with: the one that names what it holds. */
function gitTemplate(kind: RuleTrigger["kind"], g: GitTrigger): string {
  if (kind === "run_concluded") {
    return (g.branch ?? "") === "" ? "any" : "branch";
  }
  if (kind === "forge_reconnect") {
    return (g.connection ?? "") === "" ? "any" : "one";
  }
  return (g.owner ?? "") === "" ? "repo" : "owner";
}

/** A git trigger's phrase, "…" standing for what is not filled in yet. */
function gitPhrase(entry: RuleKindEntry, g: GitTrigger, w: RuleWords): string {
  const id = g.connection ?? "";
  const or = (value: string | undefined, none = "…"): string =>
    value === undefined || value === "" ? none : value;
  const order = entry.params.find((p) => p.name === "results")?.choices ?? [];
  const chosen = order.filter((r) => g.results?.some((x) => x === r) === true);
  return fill(entry.phrases[gitTemplate(entry.kind, g)] ?? "", {
    site: accountSite(id),
    repo: or(g.repo),
    owner: or(g.owner),
    branch: or(g.branch),
    label: or(g.label),
    workflow: or(g.workflow, atGitLab(id) ? w.pipeline : w.workflow),
    results: or(chosen.map((r) => w.results[r] ?? r).join(" or ")),
  });
}

/** A trigger as the summary says it ("every 3 h", "Mondays at 14:00"); its kind for a kind the
 *  catalogue does not list. */
export function triggerPhrase(t: RuleTrigger, catalog: RuleCatalog): string {
  const entry = catalog.kinds.find((k) => k.kind === t.kind);
  const w = catalog.words;
  if (entry !== undefined && t.every !== undefined) {
    const template = entry.phrases[t.every.anchor ?? "last"] ?? "";
    return fill(template, { minutes: formatMinutes(t.every.minutes, w) });
  }
  if (entry !== undefined && t.at !== undefined) {
    return fill(entry.phrases[t.at.days] ?? "", {
      time: formatTimeOfDay(t.at.time),
      weekdays: weekdaysPhrase(t.at.weekdays ?? [], w),
      month_day: monthDayPhrase(t.at.month_day ?? 0, w),
    });
  }
  if (entry !== undefined && t.git !== undefined) {
    return gitPhrase(entry, t.git, w);
  }
  return t.kind;
}

/** The trigger `id` names in `triggers` as the summary says it, or the id itself for one the rule no longer holds. */
function sourcePhrase(id: string, triggers: readonly RuleTrigger[], catalog: RuleCatalog): string {
  const t = triggers.find((x) => x.id === id);
  return t === undefined ? id : triggerPhrase(t, catalog);
}

/** A state item as written, its negative included ("this Bot is not working"), a check scoped to one trigger naming
 *  it from `triggers`. A `triggered_by` is "it comes from <trigger>" or "unless it comes from <trigger>". */
export function leafPhrase(
  l: RuleLeaf,
  catalog: RuleCatalog,
  triggers: readonly RuleTrigger[] = [],
): string {
  if (l.kind === "triggered_by") {
    const from = (l.by?.triggers ?? []).map((id) => sourcePhrase(id, triggers, catalog));
    return `${l.not === true ? "unless it" : "it"} comes from ${from.join(" or ")}`;
  }
  const entry = catalog.leaves.find((e) => e.kind === l.kind);
  if (entry === undefined) {
    return l.kind;
  }
  const w = catalog.words;
  const template = entry.phrases[l.not === true ? "not" : "is"] ?? "";
  if (l.time !== undefined) {
    return fill(template, {
      from: formatTimeOfDay(l.time.from),
      to: formatTimeOfDay(l.time.to),
      days: daysPhrase(l.time.weekdays, w),
    });
  }
  if (l.rule !== undefined) {
    return fill(template, { minutes: formatMinutes(l.rule.minutes, w) });
  }
  if (l.event !== undefined) {
    const op = catalog.ops.find((o) => o.op === l.event?.op);
    const opText = fill(op === undefined ? l.event.op : l.not === true ? op.negative : op.phrase, {
      value: l.event.value ?? "",
      values: (l.event.values ?? []).join(", "),
    });
    const phrase = fill(template, { field: l.event.field, op: opText });
    const scope = l.event.trigger ?? "";
    return scope === ""
      ? phrase
      : `${phrase}, when it comes from ${sourcePhrase(scope, triggers, catalog)}`;
  }
  return template;
}
