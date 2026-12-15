// The Kiro Code Analysis sub-row in Settings: the work dir's index status line, kiro-cli's message under it, one line
// per other workspace folder kiro-cli reports, and one button that reads Cancel while the work dir's build runs and
// Build otherwise. Shown only while the switch is on.

import { effect, el } from "@cplieger/reactive";
import { saidOr } from "./actions/server-sentence.js";

import { apiAction } from "./actions/index.js";
import { apiGetTyped } from "./api-client.js";
import { BUS_FRAME_GAP, BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import { buildRunning, codeIndexLine, folderName } from "./code-index-line.js";
import { byId } from "./dom.js";
import { shownSettingsSignal } from "./persist.js";
import { decodeCodeIndexView } from "./wire/decoders.gen.js";
import type { CodeIndexStatusPayload } from "./wire/types.gen.js";

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
const startBuild = apiAction<undefined, void>({
  name: "codeIndex.build",
  effect: "write",
  request: () => ({ method: "POST", path: "/api/code-index/build" }),
  error: false,
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for an action with no result
const cancelBuild = apiAction<{ buildID: string }, void>({
  name: "codeIndex.cancel",
  effect: "write",
  request: ({ buildID }) => ({
    method: "POST",
    path: "/api/code-index/cancel",
    body: { build_id: buildID },
  }),
  error: false,
});

/** Mounts the row on the markup's ids; call once at boot. */
export function mountCodeIndexStatus(): void {
  const row = byId<HTMLElement>("code-index-status");
  const text = byId<HTMLElement>("code-index-status-text");
  const detail = byId<HTMLElement>("code-index-status-detail");
  const folders = byId<HTMLElement>("code-index-status-folders");
  const button = byId<HTMLButtonElement>("code-index-action");
  const statuses = new Map<string, CodeIndexStatusPayload>();
  let root = "";
  /** A refused Build or Cancel's message, shown until the next status. */
  let refusal = "";
  /** The newest read's number: an older read answering later is stale. */
  let reads = 0;
  let readOnce = false;

  const shown = (): CodeIndexStatusPayload | undefined => statuses.get(root);
  // Another folder has no detail line of its own, so its row carries the why.
  const folderLine = (st: CodeIndexStatusPayload): string => {
    const l = codeIndexLine(st);
    const head = `${folderName(st.workspace_root)}: ${l.text}`;
    return l.detail === "" ? head : `${head}. ${l.detail}`;
  };
  const render = (): void => {
    // Until the first read names the work dir, no status can be placed as another folder's.
    const others = [...statuses.values()]
      .filter((st) => root !== "" && st.workspace_root !== root)
      .sort((a, b) => (a.workspace_root < b.workspace_root ? -1 : 1));
    const line = codeIndexLine(shown());
    text.textContent = others.length > 0 ? `${folderName(root)}: ${line.text}` : line.text;
    folders.replaceChildren(
      ...others.map((st) => el("li", { title: st.workspace_root }, folderLine(st))),
    );
    folders.hidden = others.length === 0;
    const d = refusal !== "" ? refusal : line.detail;
    detail.textContent = d;
    detail.hidden = d === "";
    button.textContent = line.action === "cancel" ? "Cancel" : "Build";
  };
  const read = (signal?: AbortSignal): void => {
    const n = ++reads;
    void apiGetTyped("/api/code-index", decodeCodeIndexView, signal).then((v) => {
      if (v === null || n !== reads) {
        return;
      }
      // A first read keeps a status that arrived before it; a re-read drops a folder the server no longer reports.
      if (readOnce) {
        statuses.clear();
      }
      readOnce = true;
      root = v.root;
      for (const st of v.statuses) {
        statuses.set(st.workspace_root, st);
      }
      render();
    });
  };

  button.addEventListener("click", () => {
    const b = shown()?.build;
    const out =
      b !== undefined && buildRunning(b)
        ? cancelBuild.dispatch({ buildID: b.build_id })
        : startBuild.dispatch(undefined);
    button.disabled = true;
    void out.outcome.then((o) => {
      button.disabled = false;
      refusal = o.status === "error" ? saidOr(o.error, "Could not change the code index") : "";
      render();
    });
  });
  onSSE("code_index_status", (_chat, st) => {
    statuses.set(st.workspace_root, st);
    refusal = "";
    render();
  });
  // The status has no digest subject, so a gap the digest finds clean (a same-epoch hello past the replay window) is
  // re-read here too.
  onBus(BUS_FRAME_GAP, () => {
    read();
  });
  onBus(BUS_RECONCILE, ({ signal }) => {
    read(signal);
  });
  effect(() => {
    row.hidden = shownSettingsSignal.value?.code_analysis_enabled !== true;
  });
  render();
  read();
}
