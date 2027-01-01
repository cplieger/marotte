// Settings > General > Settings as a file: one file out, one in, and what changed last.

import { effect, el } from "@cplieger/reactive";
import { serverSentence } from "./actions/server-sentence.js";
import { checkSettingsFile, importSettings, readSettingSection } from "./actions/settings.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { openFileDialog } from "./file-dialog.js";
import { formatDateClock } from "./locale-time.js";
import { flushWrites } from "./pending-writes.js";
import { settingsAsShown, shownSettingsSignal } from "./persist.js";
import {
  isRecord,
  readChanges,
  type Change,
  type CheckedFile,
  type Values,
} from "./settings-calls.js";
import { whatGoes } from "./settings-fewer-days.js";
import { settingLabel, settingText } from "./settings-words.js";
import * as toast from "./toast.js";

interface Row {
  readonly label: string;
  readonly value: string;
}

/** One line for each of `fields` with its value in `next` and in `now`. */
function rowsOf(fields: readonly string[], next: Values, now: Values): Row[] {
  const keys = [...new Set(fields.map((path) => path.replace(/[.[].*$/, "")))];
  return keys.map((key) => ({
    label: settingLabel(key),
    value: `${settingText(key, next[key])}, now ${settingText(key, now[key])}`,
  }));
}

/** What the file remembers beside the settings, where the check says that it is new. */
function rememberedRows(file: unknown, c: CheckedFile): Row[] {
  const tables = isRecord(file) ? file["tables"] : null;
  const rows = isRecord(tables) ? tables["remembered"] : null;
  const shown = settingsAsShown();
  if (!Array.isArray(rows) || shown === null || !c.tables.includes("remembered")) {
    return [];
  }
  const now: Values = { theme: shown.theme, last_merge_method: shown.last_merge_method };
  const next: Values = Object.fromEntries(
    rows.filter(isRecord).map((r) => [String(r["name"]), r["value"]] as const),
  );
  return rowsOf(
    Object.keys(next).filter((k) => Object.hasOwn(now, k) && next[k] !== now[k]),
    next,
    now,
  );
}

/** What the server says `file` changes, with the values of now, or null when those cannot be read. */
async function rowsIn(file: unknown, c: CheckedFile): Promise<Row[] | null> {
  const all = rememberedRows(file, c);
  for (const { section, fields, after } of c.changed) {
    const now = await readSettingSection.dispatch({ section });
    if (now === null) {
      return null;
    }
    const loses = fields.flatMap((f) => {
      const lost = c.losses.get(`${section}.${f}`);
      return lost === undefined ? [] : [{ label: settingLabel(f), text: whatGoes(section, lost) }];
    });
    all.push(
      ...rowsOf(fields, after, now.value).map((row) => {
        const lost = loses.find((l) => l.label === row.label);
        return lost === undefined ? row : { ...row, value: `${row.value}. ${lost.text}` };
      }),
    );
  }
  return all;
}

const FOREIGN = "is no file of marotte's settings that this version can read";
const UNREAD = "was not read: marotte cannot read its settings right now. Try again";

/** Say what `picked` changes and bring it in for exactly that: when a setting changed meanwhile, say it anew. */
async function bringIn(picked: File): Promise<void> {
  let file: unknown;
  try {
    file = JSON.parse(await picked.text());
  } catch {
    toast.error(`${picked.name} ${FOREIGN}.`);
    return;
  }
  let note = "";
  for (;;) {
    flushWrites();
    const checked = await checkSettingsFile.dispatch({ file }).outcome;
    if (checked.status !== "success") {
      if (checked.status === "error") {
        const why = checked.error.status === 422 || checked.error.status === 400 ? FOREIGN : UNREAD;
        toast.error(`${picked.name} ${why}.`);
      }
      return;
    }
    const c = checked.value;
    if (c.refused.length > 0) {
      const what = [...new Set(c.refused.map((p) => settingLabel(p.replace(/^[^.]*\./, ""))))];
      toast.error(`${picked.name} has a value that marotte does not take: ${what.join(", ")}.`);
      return;
    }
    const rows = await rowsIn(file, c);
    if (rows === null) {
      toast.error("marotte cannot read its settings right now. Try again.");
      return;
    }
    if (rows.length === 0) {
      toast.info(`${picked.name} has the settings you have now, so nothing changes.`);
      return;
    }
    const yes = await confirm({
      title: rows.length === 1 ? "Change 1 setting?" : `Change ${String(rows.length)} settings?`,
      body: `${note}This is what ${picked.name} changes. ${c.unknown > 0 ? "It also has settings that this version does not know, which stay out. " : ""}Where a setting deletes, trusts, shares or starts something, marotte asks you once more before it goes by it.`,
      details: rows,
      confirmLabel: "Import",
    });
    if (!yes) {
      return;
    }
    const sent = await importSettings.dispatch({ file, tag: c.tag }).outcome;
    if (sent.status !== "error") {
      return;
    }
    if (sent.error.code !== "stale_version") {
      toast.error(serverSentence(sent.error, "Could not import the settings"));
      return;
    }
    note = "A setting has just changed, so look at them again. ";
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
