// Settings > General > Settings as a file: one file out, one in, and what changed last.

import { effect, el } from "@cplieger/reactive";
import { importSettings, readSettingSection } from "./actions/settings.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { openFileDialog } from "./file-dialog.js";
import { formatDateClock } from "./locale-time.js";
import { flushWrites } from "./pending-writes.js";
import { settingsAsShown, shownSettingsSignal } from "./persist.js";
import { isRecord, readChanges, type Change, type Values } from "./settings-calls.js";
import { settingLabel, settingText } from "./settings-words.js";
import * as toast from "./toast.js";

interface Row {
  readonly label: string;
  readonly value: string;
}

/** One line for each of `next` that is another one in `now`. A name `now` does not have is counted in `unknown`. */
function differences(now: Values, next: Values): { rows: Row[]; unknown: number } {
  const rows: Row[] = [];
  let unknown = 0;
  for (const [key, value] of Object.entries(next)) {
    if (!Object.hasOwn(now, key)) {
      unknown++;
    } else if (JSON.stringify(now[key]) !== JSON.stringify(value)) {
      rows.push({
        label: settingLabel(key),
        value: `${settingText(key, value)}, now ${settingText(key, now[key])}`,
      });
    }
  }
  return { rows, unknown };
}

/** What the file remembers beside the settings, as names and values. */
function rememberedIn(file: Values): Values {
  const tables = file["tables"];
  const rows = isRecord(tables) ? tables["remembered"] : null;
  return Object.fromEntries(
    (Array.isArray(rows) ? rows : [])
      .filter(isRecord)
      .map((r) => [String(r["name"]), r["value"]] as const),
  );
}

const FOREIGN = "is no file of marotte's settings that this version can read";
const UNREAD = "was not read: marotte cannot read its settings right now. Try again";

/** What `file` would change here, or why that cannot be said. The server checks the file itself. */
async function preview(file: unknown): Promise<{ rows: Row[]; unknown: number } | string> {
  const sections = isRecord(file) ? file["sections"] : null;
  if (!isRecord(file) || file["app"] !== "marotte" || !isRecord(sections)) {
    return FOREIGN;
  }
  const shown = settingsAsShown();
  const all = [
    differences(
      { theme: shown?.theme, last_merge_method: shown?.last_merge_method },
      rememberedIn(file),
    ),
  ];
  for (const [name, next] of Object.entries(sections)) {
    const now = await readSettingSection.dispatch({ section: name }).outcome;
    if (now.status !== "success") {
      return now.status === "error" && now.error.status === 404 ? FOREIGN : UNREAD;
    }
    if (!isRecord(next)) {
      return FOREIGN;
    }
    all.push(differences(now.value.value, next));
  }
  return { rows: all.flatMap((d) => d.rows), unknown: all.reduce((n, d) => n + d.unknown, 0) };
}

async function bringIn(picked: File): Promise<void> {
  flushWrites();
  let file: unknown = null;
  try {
    file = JSON.parse(await picked.text());
  } catch {
    // told below
  }
  const change = await preview(file);
  if (typeof change === "string") {
    toast.error(`${picked.name} ${change}.`);
    return;
  }
  if (change.rows.length === 0) {
    toast.info(`${picked.name} has the settings you have now, so nothing changes.`);
    return;
  }
  const n = change.rows.length;
  const yes = await confirm({
    title: n === 1 ? "Change 1 setting?" : `Change ${String(n)} settings?`,
    body: `This is what ${picked.name} changes. ${change.unknown > 0 ? "It also has settings that this version does not know, which stay out. " : ""}Where a setting deletes, trusts, shares or starts something, marotte asks you once more before it goes by it.`,
    details: change.rows,
    confirmLabel: "Import",
  });
  if (yes) {
    await importSettings.dispatch({ file });
  }
}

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

export function initSettingsFile(): void {
  const pick = maybeEl("settings-import");
  pick?.addEventListener("click", () => {
    openFileDialog(
      pick,
      (files) => {
        const file = files[0];
        if (file !== undefined) {
          void bringIn(file);
        }
      },
      { multiple: false, accept: ".json" },
    );
  });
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
