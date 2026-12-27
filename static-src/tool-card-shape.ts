// What a tool card shows at rest, decided once for the card that draws it (`tool-card.ts`) and the spacer that prices
// it before it mounts (`block-heights.ts`), so the two cannot disagree. Pure: no DOM.

import { lineDiff, stats, windowHunks, type DiffStats } from "./diff.js";
import { hookRefusalLine } from "./hook-fold.js";
import { interactionFact } from "./interaction.js";
import { truncate } from "./strings.js";
import type { BuildToolCardOpts } from "./tool-card-opts.js";
import {
  cardDepth1,
  isSubagentInvocation,
  renderInfoFor,
  type ToolRenderInfo,
} from "./tool-schema.js";
import type { ToolDiff } from "./wire/types.gen.js";

/** The resting preview's row cap and the context it keeps around each hunk. */
export const DIFF_PREVIEW_ROWS = 24;
export const DIFF_PREVIEW_CONTEXT = 2;

/** A diff's source pair and the file it names. */
export interface DiffSource {
  readonly path: string;
  readonly src: { readonly oldText: string; readonly newText: string };
}

/** The diff a card draws at rest, or null: the call's own first ToolDiff, else the pair a file write's input carries. */
export function restingDiffSource(
  diffs: readonly ToolDiff[] | undefined,
  info: Pick<ToolRenderInfo, "writesFile" | "diffSources" | "filePath">,
): DiffSource | null {
  const d = diffs?.[0];
  if (d !== undefined) {
    return { path: d.path, src: { oldText: d.old_text ?? "", newText: d.new_text } };
  }
  if (info.writesFile && info.diffSources !== null) {
    return { path: info.filePath, src: info.diffSources };
  }
  return null;
}

/** The rows a resting preview of `src` shows, the whole hunks it leaves out and its counts; null when the pair
 *  changes nothing, which draws no preview. */
export function previewWindow(
  src: DiffSource["src"],
): (ReturnType<typeof windowHunks> & { readonly stats: DiffStats }) | null {
  const diff = lineDiff(src.oldText, src.newText);
  const s = stats(diff);
  if (s.adds === 0 && s.dels === 0) {
    return null;
  }
  return {
    ...windowHunks(diff, { maxRows: DIFF_PREVIEW_ROWS, context: DIFF_PREVIEW_CONTEXT }),
    stats: s,
  };
}

/** A one-line subtitle from tool input: the shown `text` and the input value it was cut from. */
export function extractSubtitle(input: Record<string, unknown> | undefined): {
  text: string;
  source: string;
} {
  if (input !== undefined) {
    for (const key of ["query", "pattern", "command", "url", "path", "explanation"]) {
      const val = input[key];
      if (typeof val === "string" && val !== "") {
        return { text: truncate(val, 120), source: val };
      }
    }
  }
  return { text: "", source: "" };
}

/** Whether a subtitle's source would repeat the title above it: the title is that value on one
 *  line, whole or cut with a trailing `…` (a description-less shell card's command title). */
function repeatsTitle(source: string, title: string): boolean {
  const line = source.replace(/\s+/g, " ").trim();
  if (line === title) {
    return true;
  }
  return title.length > 1 && title.endsWith("\u2026") && line.startsWith(title.slice(0, -1));
}

/** The source and destination a move card's row names, or null when the input lacks one. */
export function moveEnds(
  input: Record<string, unknown> | undefined,
): { from: string; to: string } | null {
  const from = typeof input?.["sourcePath"] === "string" ? input["sourcePath"] : "";
  const to = typeof input?.["destinationPath"] === "string" ? input["destinationPath"] : "";
  return from === "" || to === "" ? null : { from, to };
}

/** Whether a card is a call that would have started a run or a delegate. */
export function isLaunch(toolName: string, title: string): boolean {
  return toolName === "run_workflow" || isSubagentInvocation({ title });
}

/** What a built card's claim row and preview hold at rest, beyond its header. */
export interface CardRest {
  /** The subtitle line's text, or "". */
  readonly subtitle: string;
  /** Whether a move's from-to row shows. */
  readonly moveRow: boolean;
  /** The claim row's fact lines: the refusing hook, the answered interaction, the safety check's note. A clamped one
   *  shows two lines at most; a refused launch's notice shows its whole text. */
  readonly facts: readonly { readonly text: string; readonly clamped: boolean }[];
  /** The code index folder lines. */
  readonly codeIndexLines: number;
  /** The resting diff preview's rows and omitted hunks, or null. */
  readonly diff: { readonly rows: number; readonly hunksOmitted: number } | null;
}

/** What `opts`' card shows at rest. */
export function cardRest(opts: BuildToolCardOpts): CardRest {
  const info = renderInfoFor(opts.kind, opts.input, {
    disclosed: opts.disclosed,
    denial: opts.denial,
    sourcePath: opts.sourcePath,
    toolName: opts.toolName,
    mcp: opts.mcp,
    loaded: opts.loaded,
  });
  const depth1 = cardDepth1(info);
  let subtitle = "";
  if (depth1 === "search" || depth1 === "fetch" || depth1 === "generic" || depth1 === "output") {
    const s = extractSubtitle(opts.input);
    subtitle = s.text !== "" && !repeatsTitle(s.source, opts.title) ? s.text : "";
  }
  const facts: { text: string; clamped: boolean }[] = [];
  if (opts.hookRefusal !== undefined) {
    const line = hookRefusalLine(opts.hookRefusal);
    facts.push(
      isLaunch(opts.toolName ?? "", opts.title)
        ? { text: `${line}\n${(opts.output ?? "").trim()}`, clamped: false }
        : { text: line, clamped: true },
    );
  }
  if (opts.interaction !== undefined) {
    facts.push({ text: interactionFact(opts.interaction), clamped: true });
  }
  if ((opts.classifierNote ?? "") !== "") {
    facts.push({ text: opts.classifierNote ?? "", clamped: true });
  }
  const resting = depth1 === "diff" ? restingDiffSource(opts.diffs, info) : null;
  const win = resting === null ? null : previewWindow(resting.src);
  return {
    subtitle,
    moveRow: depth1 === "move" && moveEnds(opts.input) !== null,
    facts,
    codeIndexLines: opts.codeIndex?.folders?.length ?? 0,
    diff: win === null ? null : { rows: win.lines.length, hunksOmitted: win.hunksOmitted },
  };
}
