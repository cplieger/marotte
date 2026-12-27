// Task list pill: the agent's running plan as a checklist in the prompt bar.

import type { PlanEntry, Session } from "./types.js";
import { getActive, watchActiveId, messagesVersionOf } from "./store.js";
import { payloadOf } from "./turns.js";
import { effect, el } from "@cplieger/reactive";
import { reconcile } from "./reconcile.js";
import { paintStatus } from "./fundamentals/work-status.js";
import { makeExpandable } from "./pill-expand.js";
import { maybeEl, setText } from "./dom.js";
import { keyedPlanEntries } from "./messages-plan.js";

export function initTaskListPill(): void {
  const pill = maybeEl("task-list-pill");
  const popover = maybeEl("task-list-popover");
  if (pill !== null && popover !== null) {
    makeExpandable(pill, popover);
  }
  effect(() => {
    // Two inputs: `getActive()` is a `peek`, so the active id must be tracked or the pill shows the
    // previous chat's plan; versions are per chat.
    const id = watchActiveId();
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    messagesVersionOf(id).value;
    refreshTaskList();
  });
}

/** The plan in force: the newest `plan` entry of the newest turn holding one.
 *  A later plan frame is its own entry, so the last one appended wins. */
function latestPlan(s: Session): PlanEntry[] {
  for (let i = s.turn_order.length - 1; i >= 0; i--) {
    const turnID = s.turn_order[i];
    const t = turnID === undefined ? undefined : s.turns.get(turnID);
    if (t === undefined) {
      continue;
    }
    for (let j = t.entries.length - 1; j >= 0; j--) {
      const e = t.entries[j];
      const entries = e === undefined ? undefined : payloadOf(e, "plan")?.entries;
      if (entries !== undefined && entries.length > 0) {
        return entries;
      }
    }
  }
  return [];
}

function refreshTaskList(): void {
  const pill = maybeEl("task-list-pill");
  const badge = maybeEl("task-list-badge");
  const items = maybeEl("task-list-items");
  if (pill === null || badge === null || items === null) {
    return;
  }

  const session = getActive();
  // `toggle` with a force writes nothing when the class already matches; `add` rewrites the attribute, a mutation the
  // composer row's fit answers with a layout read on every transcript change.
  const plan = session === undefined ? [] : latestPlan(session);
  pill.classList.toggle("hidden", plan.length === 0);
  if (plan.length === 0) {
    return;
  }

  // Badge: count of pending + in_progress items. The name carries it too, since a full row hides the badge
  // (pill-row-fit.ts).
  const active = plan.filter((e) => e.status !== "completed").length;
  const name = active > 0 ? `Task list, ${String(active)} open` : "Task list";
  if (pill.getAttribute("aria-label") !== name) {
    pill.setAttribute("aria-label", name);
    pill.dataset["tooltip"] = name;
  }
  if (active > 0) {
    setText(badge, String(active));
  }
  badge.classList.toggle("hidden", active === 0);

  // Popover items, keyed as the plan card keys them; status flips into the row's class via the
  // spec's update.
  reconcile(items, keyedPlanEntries(plan), {
    key: (k) => k.key,
    mount: (k) => buildTaskRow(k.entry),
    update: (row, { entry: e }) => {
      row.className = `task-item task-${e.status}`;
      const icon = row.querySelector<HTMLElement>(".task-icon");
      if (icon !== null) {
        paintStatus(icon, e.status);
      }
    },
  });
}

function buildTaskRow(entry: PlanEntry): HTMLElement {
  const icon = el("span", { className: "task-icon" });
  paintStatus(icon, entry.status);
  return el(
    "div",
    { className: `task-item task-${entry.status}` },
    icon,
    el("span", { className: "task-text" }, entry.content),
  );
}
