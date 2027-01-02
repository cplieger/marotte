// One setting saved by the call of its section, under the tag of the values it was read with: whoever has to agree first
// agrees to exactly what is saved, also when another page or a program has changed the section meanwhile.

import { readSettingSection, saveSettingSection } from "./actions/settings.js";
import { serverSentence } from "./actions/server-sentence.js";
import { flushWrites } from "./pending-writes.js";
import { refreshSettings } from "./persist.js";
import { showError, showSaved, showSaving } from "./save-indicator.js";
import type { Values } from "./settings-calls.js";
import * as toast from "./toast.js";

/** Save `value` as `key` of `section`. `agrees` is asked with the whole section as it would be, and asked again when
 *  the section changed before the save. `mark` names its save mark on the page. True once it is saved. */
export async function saveOne(
  section: string,
  key: string,
  value: unknown,
  agrees: (next: Values) => Promise<boolean> = () => Promise.resolve(true),
  mark = key,
): Promise<boolean> {
  for (;;) {
    flushWrites();
    const now = await readSettingSection.dispatch({ section });
    if (now === null) {
      showError([mark]);
      toast.error("marotte cannot read its settings right now. Try again.");
      return false;
    }
    const next = { ...now.value, [key]: value };
    if (!(await agrees(next))) {
      return false;
    }
    showSaving([mark]);
    const sent = await saveSettingSection.dispatch({ section, value: next, tag: now.tag }).outcome;
    if (sent.status === "success") {
      await refreshSettings();
      showSaved([mark]);
      return true;
    }
    if (sent.status === "error" && sent.error.code === "stale_version") {
      continue;
    }
    showError([mark]);
    if (sent.status === "error") {
      toast.error(serverSentence(sent.error, "Could not save the setting"));
    }
    return false;
  }
}
