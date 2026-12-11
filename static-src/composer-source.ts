// The line above the message box naming the MCP App whose suggestion the draft is, until the reader edits, sends or
// clears it.

import { effect } from "@cplieger/reactive";
import { composerSource } from "./composer-state.js";

/** Keeps `line` on the chat on screen's draft source; answers its stop. */
export function mountComposerSource(line: HTMLElement): () => void {
  return effect(() => {
    const source = composerSource.value;
    line.textContent = source === "" ? "" : `from ${source} app`;
    line.hidden = source === "";
  });
}
