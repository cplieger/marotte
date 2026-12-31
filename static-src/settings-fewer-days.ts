// The question before Days kept becomes fewer: what goes a day later, while it can still be set back.

import { confirm } from "./confirm.js";
import { formatShortDate } from "./locale-time.js";
import { dayCount } from "./retention.js";
import { lossOf, readSection } from "./settings-calls.js";

/** Whether `days` may be saved: nothing goes by it, or the person has seen what does and wants it. */
export async function agreesToFewerDays(days: number): Promise<boolean> {
  const now = await readSection("chats");
  const lost = now === null ? null : await lossOf({ ...now, chat_retention_days: days });
  if (lost?.count === 0) {
    return true;
  }
  return confirm({
    title: `Keep chats and workflows for ${dayCount(days)}?`,
    body: `A day from now this deletes ${whatGoes(days, lost)}. Until then you can set it back.`,
    confirmLabel: "Save",
  });
}

function whatGoes(days: number, lost: Awaited<ReturnType<typeof lossOf>>): string {
  if (lost === null) {
    return `every closed chat and finished workflow that is older than ${dayCount(days)}. How many those are could not be counted`;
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
