// The text boxes of what the server starts with and shows: they were environment variables once.

import { effect } from "@cplieger/reactive";
import { maybeEl } from "./dom.js";
import { shownEngineStatus } from "./engine-status.js";
import { joinGlobList, splitGlobList } from "./glob-list.js";
import type { EffectiveSettings } from "./persist.js";
import { saveControl } from "./save-control.js";

interface Box {
  readonly inputID: string;
  readonly text: (s: EffectiveSettings) => string;
  readonly patch: (raw: string) => Partial<EffectiveSettings>;
}

const boxes: readonly Box[] = [
  {
    inputID: "notify-contact",
    text: (s) => s.vapid_subject,
    patch: (raw) => ({ vapid_subject: raw.trim() }),
  },
  {
    inputID: "browse-roots",
    text: (s) => joinGlobList(s.browse_roots),
    patch: (raw) => ({ browse_roots: splitGlobList(raw) }),
  },
  {
    inputID: "bridge-env",
    text: (s) => joinGlobList(s.bridge_env),
    patch: (raw) => ({ bridge_env: splitGlobList(raw) }),
  },
  { inputID: "acp-args", text: (s) => s.acp_args, patch: (raw) => ({ acp_args: raw.trim() }) },
  {
    inputID: "tool-catalog-url",
    text: (s) => s.tool_catalog_url,
    patch: (raw) => ({ tool_catalog_url: raw.trim() }),
  },
];

/** Paints every box but the one the reader is in. */
export function paintServerOptions(s: EffectiveSettings): void {
  maybeEl("tool-catalog-url-pending")?.classList.toggle("hidden", !s.tool_catalog_url_pending);
  for (const box of boxes) {
    const input = maybeEl<HTMLInputElement>(box.inputID);
    if (input !== null && input !== document.activeElement) {
      input.value = box.text(s);
    }
  }
}

export function initServerOptions(): void {
  for (const box of boxes) {
    const input = maybeEl<HTMLInputElement>(box.inputID);
    input?.addEventListener("change", () => {
      saveControl(input, box.patch(input.value), (shown) => {
        input.value = box.text(shown);
      });
    });
  }
  effect(() => {
    const left = shownEngineStatus.value?.flags_left_out === true;
    maybeEl("acp-args-left-out")?.classList.toggle("hidden", !left);
  });
}
