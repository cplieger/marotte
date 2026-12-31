// Settings > General > Settings as a file: one file out, one in, and what changed last.

import { effect, el } from "@cplieger/reactive";
import { importSettings } from "./actions/settings.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { openFileDialog } from "./file-dialog.js";
import { formatDateClock } from "./locale-time.js";
import { flushWrites } from "./pending-writes.js";
import { settingsAsShown, shownSettingsSignal } from "./persist.js";
import { isRecord, readChanges, readSection, type Values } from "./settings-calls.js";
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

/** What `file` would change here, or null when that cannot be said. The server checks the file itself. */
async function preview(file: Values): Promise<{ rows: Row[]; unknown: number } | null> {
  const sections = file["sections"];
  if (file["app"] !== "marotte" || !isRecord(sections)) {
    return null;
  }
  const shown = settingsAsShown();
  const all = [
    differences(
      { theme: shown?.theme, last_merge_method: shown?.last_merge_method },
      rememberedIn(file),
    ),
  ];
  for (const [name, next] of Object.entries(sections)) {
    const now = await readSection(name);
    if (now === null || !isRecord(next)) {
      return null;
    }
    all.push(differences(now, next));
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
  const change = isRecord(file) ? await preview(file) : null;
  if (change === null) {
    toast.error(`${picked.name} is no file of marotte's settings that this version can read.`);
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

async function showChanges(status: HTMLElement, list: HTMLElement): Promise<void> {
  const changes = await readChanges();
  status.hidden = changes !== null && changes.length > 0;
  status.textContent =
    changes === null ? "What changed could not be read." : "Nobody has changed a setting yet.";
  list.replaceChildren(
    ...(changes ?? []).map((c) =>
      el(
        "li",
        {},
        `${formatDateClock(c.at)}: ${[...new Set(c.fields.map(settingLabel))].join(", ")}, ${BY[c.by] ?? c.by}`,
      ),
    ),
  );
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
  if (box === null || status === null || list === null) {
    return;
  }
  const refresh = (): void => {
    if (box.open) {
      void showChanges(status, list);
    }
  };
  box.addEventListener("toggle", refresh);
  effect(() => {
    if (shownSettingsSignal.value !== null) {
      refresh();
    }
  });
}
