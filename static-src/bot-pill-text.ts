// The Bot pill's words (triggers/design.md §14.2): the state in precedence, else the next rule's
// time, read by `nextTime`'s rule, which the sidebar row shares.
import { nextTime } from "./bot-row-meta.js";
import { formatDateClock, formatWeekdayClock } from "./locale-time.js";
import type { BotSummary } from "./wire/types.gen.js";

const MINUTE_MS = 60_000;
const DAY_MINUTES = 24 * 60;
const WEEK_MS = 7 * DAY_MINUTES * MINUTE_MS;
const NAME_CHARS = 16;

interface BotPillText {
  /** The desktop text. */
  readonly text: string;
  /** The text below 48rem, where the rule's name is dropped. */
  readonly phoneText: string;
  readonly name: string;
  readonly tooltip: string;
  /** Drawn amber. */
  readonly warn: boolean;
}

const plural = (n: number, one: string): string => `${String(n)} ${one}${n === 1 ? "" : "s"}`;

/** Whole minutes rounded up, "in 2 h 5 min" and its spoken "in 2 hours 5 minutes" under a day;
 *  the weekday and time past a day, the date and time past a week. */
function countdown(at: number, now: number): { short: string; long: string } {
  const minutes = Math.ceil((at - now) / MINUTE_MS);
  if (minutes >= DAY_MINUTES) {
    const t = at - now < WEEK_MS ? formatWeekdayClock(at) : formatDateClock(at);
    return { short: t, long: t };
  }
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  const short = [h > 0 ? `${String(h)} h` : "", m > 0 ? `${String(m)} min` : ""].filter(
    (s) => s !== "",
  );
  const long = [h > 0 ? plural(h, "hour") : "", m > 0 ? plural(m, "minute") : ""].filter(
    (s) => s !== "",
  );
  return { short: `in ${short.join(" ")}`, long: `in ${long.join(" ")}` };
}

function cut(name: string): string {
  const chars = Array.from(name);
  return chars.length <= NAME_CHARS ? name : `${chars.slice(0, NAME_CHARS).join("").trimEnd()}…`;
}

function said(text: string, tooltip: string, phoneText = text, warn = false): BotPillText {
  return { text, phoneText, name: `Bot setup. ${tooltip}`, tooltip, warn };
}

/** The pill's words for a created, open Bot; null for a draft or a closed Bot, which draw none.
 *  `working` is whether the Bot's turn is live. */
export function botPillText(bot: BotSummary, working: boolean, now: number): BotPillText | null {
  if (bot.state === "draft" || bot.state === "closed") {
    return null;
  }
  if (bot.state === "paused") {
    return said("Paused", "Bot paused");
  }
  if (bot.attention === "rule_failed") {
    return said(
      "Rule failed",
      "A rule could not deliver its prompt. Open to see which.",
      "Rule failed",
      true,
    );
  }
  const next = nextTime(bot, working, now);
  if (next?.kind === "after-turn") {
    return said(
      "After this turn",
      `Next: ${next.rule === "" ? "" : `${next.rule}, `}counted from the end of this turn`,
    );
  }
  if (next?.kind === "at" && next.at <= now) {
    return said("Due", "A rule is due now");
  }
  if (next?.kind === "at") {
    const c = countdown(next.at, now);
    const rule = next.rule === "" ? "" : `${next.rule}, `;
    const text = next.rule === "" ? c.short : `${cut(next.rule)} ${c.short}`;
    return said(text, `Next: ${rule}${c.long}`, c.short);
  }
  if (bot.rules === 0) {
    return said("No rules", "No rule is on");
  }
  return said(plural(bot.rules, "rule"), `${plural(bot.rules, "rule")} on, none on a schedule`);
}
