// The words for a code index's state, shared by the Kiro Code Analysis settings row and the code index tool card.

import { baseName } from "./files-shared.js";
import type {
  CodeIndexBuild,
  CodeIndexStatusPayload,
  ToolCodeIndexFolder,
} from "./wire/types.gen.js";

/** kiro-cli's four build phases, in order: the step a running build shows. */
const PHASES: readonly (readonly [phase: string, label: string])[] = [
  ["scan", "Scanning"],
  ["parse", "Parsing"],
  ["graph", "Graphing"],
  ["save", "Saving"],
];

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

/** The row for `st`, or for no status reported yet. */
export function codeIndexLine(st: CodeIndexStatusPayload | undefined): CodeIndexLine {
  const b = st?.build;
  if (b !== undefined && buildRunning(b)) {
    if (b.state === "queued") {
      return { text: "Build queued", detail: b.message ?? "", action: "cancel" };
    }
    const step = PHASES.findIndex(([phase]) => phase === b.phase);
    const label = PHASES[step]?.[1];
    const text =
      label === undefined
        ? "Building"
        : `Building: ${label} (${String(step + 1)} of ${String(PHASES.length)})`;
    return { text, detail: b.message ?? "", action: "cancel" };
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
    case "ready": {
      const s = st?.store.summary;
      const text =
        s === undefined
          ? "Ready"
          : `Ready: ${count(s.files)} files, ${count(s.functions)} functions`;
      return { text, detail: "", action: "build" };
    }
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
      // A progress frame carries no store, so a finished build would otherwise read as no index.
      if (f.build?.state === "succeeded" && f.store === undefined) {
        return "Ready";
      }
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
