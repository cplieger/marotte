import { formatClock, formatDateClock, formatWeekdayClock } from "./locale-time.js";
import type { BotSummary } from "./wire/types.gen.js";

const MINUTE_MS = 60_000;

/** The time a Bot's surfaces read next: a due time and its rule, the idle rule that is counted
 *  from the end of the live turn, or nothing. */
type NextTime =
  | { readonly kind: "at"; readonly at: number; readonly rule: string }
  | { readonly kind: "after-turn"; readonly rule: string }
  | null;

/** Which trigger comes up next. A live turn postpones an idle trigger to its end plus the
 *  interval, so `next_at` can name an idle time already past that the engine will not evaluate:
 *  while `working`, only a timed trigger due before the idle one could come up is read. */
export function nextTime(bot: BotSummary, working: boolean, now: number): NextTime {
  if (!working) {
    return bot.next_at === undefined
      ? null
      : { kind: "at", at: bot.next_at, rule: bot.next_rule ?? "" };
  }
  const timed = bot.next_timed_at;
  if (
    timed !== undefined &&
    (bot.idle_minutes === 0 || timed <= now + bot.idle_minutes * MINUTE_MS)
  ) {
    return { kind: "at", at: timed, rule: bot.next_timed_rule ?? "" };
  }
  return bot.idle_minutes > 0 ? { kind: "after-turn", rule: bot.idle_rule ?? "" } : null;
}

/** A due time in short form: "Due" once come, whole minutes rounded up inside the hour, then the
 *  clock that day, the weekday and clock within the coming week, and the date and clock past it. */
function shortWhen(at: number, now: number): string {
  if (at <= now) {
    return "Due";
  }
  if (at - now < 60 * MINUTE_MS) {
    return `in ${Math.ceil((at - now) / MINUTE_MS)} min`;
  }
  if (at < dayStart(now, 1)) {
    return formatClock(at);
  }
  return at < dayStart(now, 7) ? formatWeekdayClock(at) : formatDateClock(at);
}

/** Local midnight `days` days after the day `ms` falls in, built through `Date` so a DST change
 *  keeps it at midnight. */
export function dayStart(ms: number, days: number): number {
  const d = new Date(ms);
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + days).getTime();
}

/** The Bot row's trailing meta: Draft, Paused, an amber (`warn`) Rule failed, then the next due
 *  time; `text` is empty when there is no time to show. `working` is whether the Bot's turn is
 *  live (`store.ts` `turnLive`). */
export function botRowMeta(
  bot: BotSummary,
  working: boolean,
  now: number,
): { text: string; warn: boolean } {
  if (bot.state === "draft") {
    return { text: "Draft", warn: false };
  }
  if (bot.state === "paused") {
    return { text: "Paused", warn: false };
  }
  if (bot.attention === "rule_failed") {
    return { text: "Rule failed", warn: true };
  }
  const next = nextTime(bot, working, now);
  return { text: next?.kind === "at" ? shortWhen(next.at, now) : "", warn: false };
}

function rulesOn(count: number): string {
  if (count === 0) {
    return "No rule is on";
  }
  return count === 1 ? "1 rule on" : `${count} rules on`;
}

function nextLine(next: NextTime, now: number): string {
  if (next === null) {
    return "";
  }
  let when: string;
  if (next.kind === "after-turn") {
    when = "counted from the end of this turn";
  } else {
    const short = shortWhen(next.at, now);
    when = short === "Due" ? "due now" : short;
  }
  return `Next: ${next.rule === "" ? when : `${next.rule}, ${when}`}`;
}

/** The Bot row's tooltip: its name, its goal's first line, then a draft's or a paused Bot's state
 *  alone, or a running Bot's failure, next rule and when, and how many rules are on; joined by
 *  " · ". */
export function botRowTooltip(
  name: string,
  bot: BotSummary,
  working: boolean,
  now: number,
): string {
  let parts: string[];
  if (bot.state === "draft") {
    parts = ["Draft, not started yet"];
  } else if (bot.state === "paused") {
    parts = ["Paused"];
  } else {
    parts = [
      bot.attention === "rule_failed" ? "A rule could not deliver its prompt" : "",
      nextLine(nextTime(bot, working, now), now),
      rulesOn(bot.rules),
    ];
  }
  return [name, bot.goal ?? "", ...parts].filter((p) => p !== "").join(" · ");
}
