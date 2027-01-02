// Settings > General > What changed: the last changes of the settings.

import { effect, el } from "@cplieger/reactive";
import { maybeEl } from "./dom.js";
import { formatDateClock } from "./locale-time.js";
import { shownSettingsSignal } from "./persist.js";
import { readChanges, type Change } from "./settings-calls.js";
import { settingLabel } from "./settings-words.js";

const BY: Readonly<Record<string, string>> = {
  page: "on marotte's page",
  program: "by a program",
};

function lineOf(c: Change): Element {
  const what = [...new Set(c.fields.map(settingLabel))].join(", ");
  return el("li", {}, `${formatDateClock(c.at)}: ${what}, ${BY[c.by] ?? c.by}`);
}

/** The list under What changed: fifty lines, and as many again with each press of Show more. */
function changesList(status: HTMLElement, list: HTMLElement, more: HTMLElement): () => void {
  let next = "";
  let reads = 0;
  const show = async (cursor: string): Promise<void> => {
    const mine = ++reads;
    const page = await readChanges(cursor);
    if (mine !== reads) {
      return; // a newer read shows them all anew
    }
    if (cursor === "") {
      list.replaceChildren();
    }
    list.append(...(page?.items ?? []).map(lineOf));
    next = page?.next ?? "";
    more.hidden = next === "";
    status.hidden = page !== null && list.childElementCount > 0;
    status.textContent =
      page === null ? "What changed could not be read." : "Nobody has changed a setting yet.";
  };
  more.addEventListener("click", () => void show(next));
  return () => void show("");
}

export function initSettingsChanges(): void {
  const box = maybeEl<HTMLDetailsElement>("settings-changes");
  const status = maybeEl("settings-changes-status");
  const list = maybeEl("settings-changes-list");
  const more = maybeEl("settings-changes-more");
  if (box === null || status === null || list === null || more === null) {
    return;
  }
  const show = changesList(status, list, more);
  const refresh = (): void => {
    if (box.open) {
      show();
    }
  };
  box.addEventListener("toggle", refresh);
  effect(() => {
    if (shownSettingsSignal.value !== null) {
      refresh();
    }
  });
}
