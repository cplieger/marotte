// Settings > General > Backup of the chats: the hour of the nightly backup and how many backups stay.

import { effect, el } from "@cplieger/reactive";
import { maybeEl } from "./dom.js";
import { settingsAsShown, shownSettingsSignal } from "./persist.js";
import { saveOne } from "./settings-save-one.js";
import { agreesToBackups } from "./settings-fewer-days.js";
import { hourText } from "./settings-words.js";
import type { EffectiveSettings } from "./wire/types.gen.js";

function paintHour(select: HTMLSelectElement, s: EffectiveSettings): void {
  select.replaceChildren(
    ...Array.from({ length: 24 }, (_, h) => el("option", { value: String(h) }, hourText(h))),
  );
  select.value = String(s.backup_hour);
}

function wireNumber(id: string, key: "nightly" | "by_hand", of: (s: EffectiveSettings) => number) {
  const input = maybeEl<HTMLInputElement>(id);
  if (input === null) {
    return;
  }
  const paint = (): void => {
    const s = settingsAsShown();
    if (s !== null) {
      input.value = String(of(s));
    }
  };
  effect(() => {
    if (shownSettingsSignal.value !== null && document.activeElement !== input) {
      paint();
    }
  });
  input.addEventListener("change", () => {
    if (input.value === "" || !input.checkValidity()) {
      input.reportValidity();
      paint();
      return;
    }
    void saveOne(
      "backups",
      key,
      Number(input.value),
      (next) => agreesToBackups(key, next),
      `backups_${key}`,
    ).then(paint);
  });
}

export function initBackupSettings(): void {
  const hour = maybeEl<HTMLSelectElement>("backup-hour");
  if (hour === null) {
    return;
  }
  effect(() => {
    const s = shownSettingsSignal.value;
    if (s !== null && document.activeElement !== hour) {
      paintHour(hour, s);
    }
  });
  hour.addEventListener("change", () => {
    void saveOne("backups", "hour", Number(hour.value), undefined, "backup_hour").then(() => {
      const s = settingsAsShown();
      if (s !== null) {
        paintHour(hour, s);
      }
    });
  });
  wireNumber("backups-nightly", "nightly", (s) => s.backups_nightly);
  wireNumber("backups-by-hand", "by_hand", (s) => s.backups_by_hand);
}
