// The line above the message box that says whose words the draft holds when they are not the reader's own, until the
// reader edits, sends or clears it.

import { effect } from "@cplieger/reactive";
import { composerSource, SHARED } from "./composer-state.js";

/** Keeps `line` on the chat on screen's draft source; answers its stop. */
export function mountComposerSource(line: HTMLElement): () => void {
  return effect(() => {
    const source = composerSource.value;
    line.hidden = source === "";
    if (source === SHARED) {
      line.textContent = "This text came from a link or another app. Read it before you send it.";
    } else {
      line.textContent = source === "" ? "" : `from ${source} app`;
    }
  });
}
