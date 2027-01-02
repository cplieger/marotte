// What Days kept and the numbers of backups delete, in the words of the question before a save and of the one that asks
// for a yes.

import { readSettingSections } from "./actions/settings.js";
import { confirm } from "./confirm.js";
import { formatClock, formatShortDate } from "./locale-time.js";
import { dayCount } from "./retention.js";
import { lossOf, type Loss, type Values } from "./settings-calls.js";

const DAY_MS = 86_400_000;

function daysOf(chats: Values): number {
  return Number(chats["chat_retention_days"]);
}

/** The chats' section with the Days kept of `next`. */
export function agreesToDaysKept(next: Values): Promise<boolean> {
  return agrees("chats", next, `Keep chats and workflows for ${dayCount(daysOf(next))}?`);
}

/** The backups' section with another number of the ones that `kept` names. */
export function agreesToBackups(kept: "nightly" | "by_hand", next: Values): Promise<boolean> {
  const n = Number(next[kept]);
  const what = kept === "nightly" ? "nightly" : "hand-made";
  return agrees("backups", next, `Keep ${String(n)} ${what} ${n === 1 ? "backup" : "backups"}?`);
}

/** Whether `next` may be saved as `section`: nothing goes by it, or the person has seen what does and wants it. While a
 *  yes to the settings is still to come nothing goes, and that question says what will. */
async function agrees(section: string, next: Values, title: string): Promise<boolean> {
  const list = await readSettingSections.dispatch(undefined);
  if (list?.waits.includes("deletes") === true) {
    return true;
  }
  const lost = await lossOf(section, next);
  if (lost.count === 0) {
    return true;
  }
  return confirm({
    title,
    body: `${whatGoes(section, lost)} Until then you can set it back.`,
    confirmLabel: "Save",
  });
}

/** What goes, and from when. */
export function whatGoes(section: string, lost: Loss): string {
  const what =
    lost.count === null
      ? "What is older goes then; how much could not be counted."
      : `This deletes ${things(section, lost.count, lost.oldestAt)}.`;
  return `${what} Nothing is deleted before tomorrow, ${formatClock(Date.now() + DAY_MS)}.`;
}

function things(section: string, count: number, oldestAt: number | null): string {
  const [one, many, last] =
    section === "backups"
      ? ["1 backup", "backups", "made on"]
      : ["1 chat or workflow", "chats and workflows", "last used on"];
  const what = count === 1 ? one : `${String(count)} ${many}`;
  if (oldestAt === null) {
    return what;
  }
  const year = new Date(oldestAt).getFullYear() !== new Date().getFullYear();
  const from = formatShortDate(oldestAt, { year });
  return `${what}, ${count === 1 ? last : "the oldest from"} ${from}`;
}
