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
  if (lost?.count === 0) {
    return true;
  }
  return confirm({
    title: `Keep chats and workflows for ${dayCount(daysOf(next))}?`,
    body: `${whatGoes(daysOf(next), lost)} Until then you can set it back.`,
    confirmLabel: "Save",
  });
}

/** What goes by the Days kept of `chats` once it is in force, "" for nothing. */
export async function whatDaysKeptDelete(chats: Values): Promise<string> {
  const lost = await lossOf(chats);
  return lost?.count === 0 ? "" : whatGoes(daysOf(chats), lost);
}

function whatGoes(days: number, lost: Loss | null): string {
  return `This deletes ${things(days, lost)}. Nothing is deleted before tomorrow, ${formatClock(Date.now() + DAY_MS)}.`;
}

function things(days: number, lost: Loss | null): string {
  if (lost === null) {
    return `every closed chat and finished workflow that is older than ${dayCount(days)}; how many those are could not be counted`;
  }
  const what =
    lost.count === 1 ? "1 chat or workflow" : `${String(lost.count)} chats and workflows`;
  if (lost.oldestAt === null) {
    return what;
  }
  const year = new Date(lost.oldestAt).getFullYear() !== new Date().getFullYear();
  const from = formatShortDate(lost.oldestAt, { year });
  return `${what}, ${lost.count === 1 ? "last used on" : "the oldest from"} ${from}`;
}
