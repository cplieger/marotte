// Settings > General > Time zone: what the nightly backup and the Bots' rules go by.

import { effect, el } from "@cplieger/reactive";
import { maybeEl } from "./dom.js";
import { settingsAsShown, shownSettingsSignal } from "./persist.js";
import { saveOne } from "./settings-save-one.js";
import type { EffectiveSettings } from "./wire/types.gen.js";

function paint(select: HTMLSelectElement, s: EffectiveSettings): void {
  const server = `The server's clock (${s.server_time_zone})`;
  if (select.options.length === 0) {
    select.append(
      ...["", ...Intl.supportedValuesOf("timeZone")].map((zone) =>
        el("option", { value: zone }, zone === "" ? server : zone.replaceAll("_", " ")),
      ),
    );
  }
  // One that a script chose and this browser does not know.
  if (![...select.options].some((o) => o.value === s.time_zone)) {
    select.append(el("option", { value: s.time_zone }, s.time_zone));
  }
  if (document.activeElement !== select || select.value === "") {
    select.value = s.time_zone;
  }
}

export function initTimeZone(): void {
  const select = maybeEl<HTMLSelectElement>("time-zone");
  if (select === null) {
    return;
  }
  effect(() => {
    const s = shownSettingsSignal.value;
    if (s !== null) {
      paint(select, s);
    }
  });
  select.addEventListener("change", () => {
    void saveOne("general", "time_zone", select.value).then(() => {
      const shown = settingsAsShown();
      if (shown !== null) {
        select.value = shown.time_zone;
      }
    });
  });
}

/** The time zone that times of rules are in, in words. */
export function zoneInWords(fallback: string): string {
  const s = settingsAsShown();
  if (s !== null && s.time_zone !== "") {
    return `${s.time_zone}, the time zone in Settings`;
  }
  const server = s?.server_time_zone ?? fallback;
  return server === "" ? "" : `${server}, this server's time zone`;
}
