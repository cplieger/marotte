// The words for a code index's state, shared by the Kiro Code Analysis settings row and the code index tool card.

import { baseName } from "./files-shared.js";
import type {
  CodeIndexBuild,
  CodeIndexStaleness,
  CodeIndexStatusPayload,
  CodeIndexSummary,
  ToolCodeIndexFolder,
} from "./wire/types.gen.js";

/** What the row shows for one status: the line, kiro-cli's text under it, and the button. */
interface CodeIndexLine {
  text: string;
  detail: string;
  action: "build" | "cancel";
}

export function buildRunning(b: CodeIndexBuild | undefined): boolean {
  return b?.state === "running" || b?.state === "queued";
}

/** A workspace folder's name in a code index line: its last segment, or the whole path for "/". */
export function folderName(root: string): string {
  return baseName(root) || root;
}

function count(n: number): string {
  return n.toLocaleString("en-US");
}

function held(lead: string, s: CodeIndexSummary | undefined): string {
  return s === undefined
    ? lead
    : `${lead}: ${count(s.files)} files, ${count(s.functions)} functions`;
}

/** Why a built index no longer matches what it was built from. kiro-cli's reason set is open, so an unknown one
 *  is shown as sent. */
function staleWhy(st: CodeIndexStaleness | undefined): string {
  if (st === undefined) {
    return "";
  }
  switch (st.reason) {
    case "files-changed": {
      const counted: [number | undefined, string][] = [
        [st.edited, "edited"],
        [st.added, "added"],
        [st.deleted, "deleted"],
      ];
      const parts = counted.flatMap(([n, what]) =>
        n === undefined || n === 0 ? [] : [`${count(n)} ${what}`],
      );
      return parts.length === 0
        ? "Files changed since it was built"
        : `Files changed since it was built: ${parts.join(", ")}`;
    }
    case "other-ignore-rules":
      return "This index was built under other ignore rules, or before kiro-cli recorded them, so it is not searched until it is built again";
    case "indexer-changed":
      return "kiro-cli's indexer changed since it was built";
    default:
      return st.reason;
  }
}

/** The row for `st`, or for no status reported yet. */
export function codeIndexLine(st: CodeIndexStatusPayload | undefined): CodeIndexLine {
  const b = st?.build;
  if (b !== undefined && buildRunning(b)) {
    if (b.state === "queued") {
      return { text: "Build queued", detail: b.message ?? "", action: "cancel" };
    }
    return { text: "Building", detail: b.message ?? "", action: "cancel" };
  }
  const why = [b?.reason, b?.detail].filter((s) => s !== undefined && s !== "").join(": ");
  if (b?.state === "failed") {
    return { text: "Build failed", detail: why, action: "build" };
  }
  if (b?.state === "canceled") {
    return { text: "Build cancelled", detail: why, action: "build" };
  }
  const state = st?.store.state;
  switch (state) {
    case "ready":
      return { text: held("Ready", st?.store.summary), detail: "", action: "build" };
    case "stale":
      return {
        text: held("Out of date", st?.store.summary),
        detail: staleWhy(st?.store.staleness),
        action: "build",
      };
    case "unknown":
      return {
        text: "Status unknown",
        detail:
          "kiro-cli did not report this folder's index; it is read again when the index changes",
        action: "build",
      };
    case "unreadable":
      return { text: "The index cannot be read", detail: "", action: "build" };
    case undefined:
    case "none":
      return { text: "No index yet", detail: "", action: "build" };
    default:
      return { text: `Index ${state}`, detail: "", action: "build" };
  }
}

/** One searched folder's state on a code index tool card, in the settings row's words. Outcome is kiro-cli's open
 *  set; a build-progress frame's folder carries no outcome, only its build. */
export function codeIndexFolderText(f: ToolCodeIndexFolder): string {
  const { workspace_root } = f;
  const store = f.store ?? { state: "none" };
  switch (f.outcome) {
    case undefined:
      return codeIndexLine({
        workspace_root,
        store,
        ...(f.build !== undefined && { build: f.build }),
      }).text;
    case "answered":
      return f.store === undefined ? "Ready" : codeIndexLine({ workspace_root, store }).text;
    case "building":
      return f.build === undefined
        ? "Building"
        : codeIndexLine({ workspace_root, store, build: f.build }).text;
    case "buildFailed":
      return f.build?.state === "canceled" ? "Build cancelled" : "Build failed";
    case "queryFailed":
      return "Query failed";
    case "unavailable":
      return "Index unavailable";
    default:
      return `Index ${f.outcome}`;
  }
}
