// A rule's summary line (triggers/design.md §13.5), "Prompt: “<prompt>” · when <flow>", and the
// simple setup's sentence for a starting point (design.md §9.3).
import { flowOf, type FlowNode } from "./rule-flow-map.js";
import { leafPhrase, triggerPhrase } from "./rule-phrase.js";
import { startingPoint, type SimplePick } from "./rule-simple.js";
import type { RuleCatalog, RuleSpec } from "./wire/types.gen.js";

const PROMPT_CHARS = 60;

/** The prompt on one line, cut on a word past 60 characters with "…". */
function promptLine(prompt: string): string {
  const chars = Array.from(prompt.replace(/\s+/g, " ").trim());
  if (chars.length <= PROMPT_CHARS) {
    return chars.join("");
  }
  const space = chars.lastIndexOf(" ", PROMPT_CHARS);
  return `${chars.slice(0, space > 0 ? space : PROMPT_CHARS).join("")}…`;
}

function nodeText(n: FlowNode, catalog: RuleCatalog, nested: boolean): string {
  switch (n.kind) {
    case "event":
      return triggerPhrase(n.trigger, catalog);
    case "state":
      return leafPhrase(n.leaf, catalog);
    case "group": {
      const text = n.children
        .map((c) => nodeText(c, catalog, true))
        .join(n.op === "all" ? " and " : " or ");
      return nested && n.children.length > 1 ? `(${text})` : text;
    }
  }
}

/** A branch's members joined by "and", a member group in parentheses unless it stands alone. */
function branchText(members: readonly FlowNode[], catalog: RuleCatalog): string {
  return members.map((m) => nodeText(m, catalog, members.length > 1)).join(" and ");
}

function flowText(spec: RuleSpec, catalog: RuleCatalog): string {
  const flow = flowOf(spec);
  if (flow.op === "all") {
    return branchText(flow.children, catalog);
  }
  if (flow.children.every((c) => c.kind === "event")) {
    return nodeText(flow, catalog, false);
  }
  return flow.children
    .map((c) => branchText(c.kind === "group" && c.op === "all" ? c.children : [c], catalog))
    .join("; or when ");
}

export function ruleSummaryParts(
  spec: RuleSpec,
  catalog: RuleCatalog,
): { prompt: string; flow: string } {
  return { prompt: promptLine(spec.prompt), flow: flowText(spec, catalog) };
}

/** The summary as one string; the DOM wraps the prompt in `<bdi>` from `ruleSummaryParts`. */
export function ruleSummary(spec: RuleSpec, catalog: RuleCatalog): string {
  const { prompt, flow } = ruleSummaryParts(spec, catalog);
  return `Prompt: “${prompt}” · when ${flow}`;
}

/** The simple setup's sentence for a starting point and its choice. */
export function simpleSummary(pick: SimplePick): string {
  return startingPoint(pick.start)?.summary(pick.choice) ?? "";
}
