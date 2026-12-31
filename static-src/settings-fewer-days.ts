// What Days kept deletes, in the words of the question before a save and of the one that asks for a yes.

import { readSettingSections } from "./actions/settings.js";
import { confirm } from "./confirm.js";
import { formatClock, formatShortDate } from "./locale-time.js";
import { dayCount } from "./retention.js";
import { lossOf, type Loss, type Values } from "./settings-calls.js";

const DAY_MS = 86_400_000;

function daysOf(chats: Values): number {
  return Number(chats["chat_retention_days"]);
}

/** Whether `next` may be saved as the chats' section: nothing goes by its Days kept, or the person has seen what does
 *  and wants it. While a yes to the settings is still to come nothing goes, and that question says what will. */
export async function agreesToDaysKept(next: Values): Promise<boolean> {
  const list = await readSettingSections.dispatch(undefined);
  if (list?.waits.includes("deletes") === true) {
    return true;
  }
  const lost = await lossOf(next);
  if (lost.count === 0) {
    return true;
  }
  return confirm({
    title: `Keep chats and workflows for ${dayCount(daysOf(next))}?`,
    body: `${whatGoes(lost)} Until then you can set it back.`,
    confirmLabel: "Save",
  });
}

/** What goes, and from when. */
export function whatGoes(lost: Loss): string {
  const what =
    lost.count === null
      ? "What is older goes then; how much could not be counted."
      : `This deletes ${things(lost.count, lost.oldestAt)}.`;
  return `${what} Nothing is deleted before tomorrow, ${formatClock(Date.now() + DAY_MS)}.`;
}

function things(count: number, oldestAt: number | null): string {
  const what = count === 1 ? "1 chat or workflow" : `${String(count)} chats and workflows`;
  if (oldestAt === null) {
    return what;
  }
  const year = new Date(oldestAt).getFullYear() !== new Date().getFullYear();
  const from = formatShortDate(oldestAt, { year });
  return `${what}, ${count === 1 ? "last used on" : "the oldest from"} ${from}`;
}
