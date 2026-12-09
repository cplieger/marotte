// A rule's status lines (triggers/design.md §14.1): folded, the first two that apply in the
// design's order; open, each on its own line.
import { dayStart, nextTime } from "./bot-row-meta.js";
import { formatClock, formatDateClock, formatWeekdayClock } from "./locale-time.js";
import type { BotSummary, Rule, RuleMark } from "./wire/types.gen.js";

export interface StatusLine {
  readonly text: string;
  readonly warn: boolean;
}

export interface StatusContext {
  /** The Bot is a draft, not started yet. */
  readonly draft: boolean;
  /** The rule's next due time, "after-turn" for an idle trigger while the Bot works, or none. */
  readonly next: number | "after-turn" | null;
  /** The Bot's turn is live. */
  readonly working: boolean;
  readonly now: number;
}

/** "14:02" today, "Mon 14:02" within a week either side, a date beyond. */
export function ruleTime(at: number, now: number): string {
  if (at >= dayStart(now, 0) && at < dayStart(now, 1)) {
    return formatClock(at);
  }
  return at >= dayStart(now, -6) && at < dayStart(now, 7)
    ? formatWeekdayClock(at)
    : formatDateClock(at);
}

const line = (text: string, warn = false): StatusLine => ({ text, warn });

function firedLine(m: RuleMark, now: number): StatusLine {
  return line(`Fired ${ruleTime(m.at, now)}: ${m.summary}`);
}

/** A skip reason reads "Skipped: …" or "Skipped after waiting: …"; the time goes after "Skipped". */
function skippedLine(m: RuleMark, now: number): StatusLine {
  const reason = m.reason ?? "";
  const t = ruleTime(m.at, now);
  return line(
    reason.startsWith("Skipped")
      ? `Skipped ${t}${reason.slice("Skipped".length)}`
      : `Skipped ${t}: ${reason}`,
  );
}

export function ruleStatus(
  rule: Pick<Rule, "spec" | "status">,
  ctx: StatusContext,
): {
  folded: StatusLine[];
  open: StatusLine[];
} {
  const { status, spec } = rule;
  const off = spec.enabled ? null : line("Off");
  const failure =
    status.last_failure === undefined ? null : line(status.last_failure.reason ?? "", true);
  const waitingCount = (status.queue ?? []).filter((q) => q.stage === "fired").length;
  const waiting =
    waitingCount === 0
      ? null
      : line(`${String(waitingCount)} waiting${ctx.working ? ": the Bot is working" : ""}`);
  let next: StatusLine | null = null;
  if (spec.enabled && ctx.next === "after-turn") {
    next = line("Next after this Bot's turn");
  } else if (spec.enabled && typeof ctx.next === "number") {
    next = line(`Next ${ruleTime(ctx.next, ctx.now)}`);
  }
  const fired = status.last_fire === undefined ? null : firedLine(status.last_fire, ctx.now);
  const skipped = status.last_skip === undefined ? null : skippedLine(status.last_skip, ctx.now);
  const newer =
    status.last_skip !== undefined &&
    (status.last_fire === undefined || status.last_skip.at > status.last_fire.at)
      ? skipped
      : fired;
  const none =
    off === null && failure === null && waiting === null && next === null && newer === null
      ? line(ctx.draft ? "Starts with the Bot" : "Never fired")
      : null;
  const dropped = status.dropped ?? 0;
  const droppedLine =
    dropped === 0
      ? null
      : line(dropped === 1 ? "1 event dropped" : `${String(dropped)} events dropped`);
  const present = (ls: (StatusLine | null)[]): StatusLine[] =>
    ls.filter((l): l is StatusLine => l !== null);
  return {
    folded: present([off, failure, waiting, next, newer, none]).slice(0, 2),
    open: present([off, fired, skipped, failure, next, waiting, none, droppedLine]),
  };
}

/** `StatusContext.next` for the rule named `name`: the header names only the one rule that comes up next. */
export function ruleNext(
  name: string,
  bot: BotSummary,
  working: boolean,
  now: number,
): StatusContext["next"] {
  const t = nextTime(bot, working, now);
  if (t?.rule !== name) {
    return null;
  }
  return t.kind === "at" ? t.at : "after-turn";
}
