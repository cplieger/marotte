// The thinking trace renders the model's markdown through markdown.ts, live and settled alike, while
// its word count still reads the source text.
import { describe, expect, it } from "vitest";

import { liveRenderCount, releaseMarkdownIn } from "../markdown.js";
import { buildReasoning, type ReasoningView } from "./reasoning.js";

/** How Amazon Ergo sends a reasoning section: a bold title, then an empty HTML comment. */
const ERGO = "**Planning the review.**\n\n<!-- -->Planning a robust adversarial review…";

/** ERGO split across chunk boundaries, including inside both `**` pairs and the HTML comment opener. */
const ERGO_PIECES = [
  "*",
  "*Plan",
  "ning the review.*",
  "*\n",
  "\n<!",
  "-- -->Planning a ",
  "robust adversarial review…",
];

function body(v: ReasoningView): HTMLElement {
  const b = v.root.querySelector<HTMLElement>(".reasoning-body");
  if (b === null) {
    throw new Error("no reasoning body");
  }
  return b;
}

/** Each rendered block's tag and text: what the reader sees, minus the stream's chunk spans. */
function shape(host: HTMLElement): string[] {
  return [...host.children].map((c) => `${c.tagName}:${c.textContent}`);
}

function bold(host: HTMLElement): string[] {
  return [...host.querySelectorAll("strong")].map((s) => s.textContent);
}

function countOf(v: ReasoningView): string | null | undefined {
  return v.root.querySelector(".reasoning-count")?.textContent;
}

describe("a reasoning trace's markdown", () => {
  it("renders a settled Ergo trace's title bold", () => {
    const b = body(buildReasoning(ERGO, false, true));
    expect(bold(b)).toEqual(["Planning the review."]);
    expect(b.textContent).not.toContain("**");
  });

  it("keeps an HTML comment and raw HTML inert text", () => {
    const b = body(
      buildReasoning(
        "<!-- -->a <script>alert(1)</script><img src=x onerror=alert(1)>",
        false,
        true,
      ),
    );
    expect(b.querySelector("script, img")).toBeNull();
    expect(document.createTreeWalker(b, NodeFilter.SHOW_COMMENT).nextNode()).toBeNull();
    expect(b.textContent).toContain("<script>alert(1)</script>");
  });

  it("renders a trace streamed mid-marker as the whole text renders", () => {
    const live = buildReasoning("", true, true);
    for (const piece of ERGO_PIECES) {
      live.append(piece);
    }
    live.settle();
    expect(shape(body(live))).toEqual(shape(body(buildReasoning(ERGO, false, true))));
    expect(bold(body(live))).toEqual(["Planning the review."]);
  });

  it("renders a trace grown through setText as the whole text renders", () => {
    const live = buildReasoning("", true, true);
    let full = "";
    for (const piece of ERGO_PIECES) {
      full += piece;
      live.setText(full);
      // A repeat of what the trace holds adds nothing.
      live.setText(full);
    }
    live.settle();
    expect(shape(body(live))).toEqual(shape(body(buildReasoning(ERGO, false, true))));
  });

  it("shows the bold title while the trace is still live", () => {
    const live = buildReasoning("", true, true);
    live.append("**Planning the review.**");
    live.append("\n\nPlanning");
    expect(bold(body(live))).toEqual(["Planning the review."]);
    expect(live.root.classList.contains("streaming")).toBe(true);
  });

  it("re-renders a settled trace that grows, once", () => {
    const v = buildReasoning("**a", false, true);
    v.setText("**a b**");
    expect(bold(body(v))).toEqual(["a b"]);
    expect(body(v).textContent).toBe("a b");
  });

  it("counts words from the source text, the same streamed or whole", () => {
    expect(countOf(buildReasoning(ERGO, false, false))).toBe("9 words");
    const live = buildReasoning("", true, true);
    for (const piece of ERGO_PIECES) {
      live.append(piece);
    }
    expect(countOf(live)).toBe("9 words");
  });

  it("keeps the trace's words out of the summary", () => {
    const v = buildReasoning(ERGO, false, false);
    expect(v.root.querySelector("summary")?.textContent).not.toMatch(/Planning/u);
  });

  it("lets go of the render it replaces when a settled trace grows", () => {
    const before = liveRenderCount();
    const fence = "```\nx\n```\n";
    const v = buildReasoning(fence, false, true);
    expect(liveRenderCount()).toBe(before + 1);
    v.setText(`${fence}more`);
    expect(liveRenderCount()).toBe(before + 1);
    releaseMarkdownIn(v.root);
    expect(liveRenderCount()).toBe(before);
  });
});
