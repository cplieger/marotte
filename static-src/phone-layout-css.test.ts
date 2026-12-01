// The phone layout's query is written once in `screen-shape.ts` and copied into each stylesheet block that draws the
// layout, since CSS cannot import it: every copy must be the constant, or the drawer, its header button and what
// follows the drawer would switch at different sizes.

import { describe, it, expect } from "vitest";
import { manifestSheets, selectorMembers } from "./__test-helpers__/css-rules.js";
import { PHONE_LAYOUT_QUERY, PHONE_SHAPED_QUERY } from "./screen-shape.js";

const DRAWER_RULES: readonly string[] = [
  '50-mobile.css [id="chat-area"]',
  "50-mobile.css body",
  '50-mobile.css body:has([id="sidebar"].open)',
  '50-mobile.css [id="sidebar"]',
  '50-mobile.css [id="sidebar"].open',
  "50-mobile.css .sidebar-close-only",
  "50-mobile.css .mobile-only",
  "50-mobile.css .chat-toolbar .mobile-only",
  "10-shell-app.css .sidebar-footer",
  '04-uip-skin.css :where(body:has([id="sidebar"].open)) .uip-toast-stack',
  '04-uip-skin.css :where(body:has([id="sidebar"].open)) .uip-toast',
  '04-uip-skin.css :where(body:has([id="sidebar"].open)) .uip-toast.is-leaving',
  "29-turns.css .turn-dot",
];

interface MediaBlock {
  prelude: string;
  selectors: string[];
}

/** Every `@media` block in `css`, its prelude and the selectors of the rules it holds. */
function mediaBlocks(css: string): MediaBlock[] {
  const text = css.replace(/\/\*[\s\S]*?\*\//g, " ");
  const blocks: MediaBlock[] = [];
  let at = text.indexOf("@media");
  while (at !== -1) {
    const open = text.indexOf("{", at);
    let depth = 0;
    let end = open;
    for (let i = open; i < text.length; i++) {
      if (text[i] === "{") {
        depth++;
      } else if (text[i] === "}") {
        depth--;
        if (depth === 0) {
          end = i;
          break;
        }
      }
    }
    // A rule's selector is the text before each `{` back to the previous `;`, `{` or `}`.
    const selectors = [...text.slice(open + 1, end).matchAll(/([^{};]+)\{/g)].flatMap((m) =>
      selectorMembers((m[1] ?? "").trim()),
    );
    blocks.push({ prelude: text.slice(at + "@media".length, open).trim(), selectors });
    at = text.indexOf("@media", end);
  }
  return blocks;
}

const sheets = manifestSheets().map((s) => ({ name: s.name, blocks: mediaBlocks(s.css) }));

describe("the phone layout's query", () => {
  it("gates the drawer rules and nothing else, in every sheet", () => {
    const gated = sheets.flatMap((s) =>
      s.blocks
        .filter((b) => b.prelude === PHONE_LAYOUT_QUERY)
        .flatMap((b) => b.selectors.map((sel) => `${s.name} ${sel}`)),
    );
    expect(gated.toSorted()).toEqual(DRAWER_RULES.toSorted());
  });

  // The map's hide gate, the column's strip reserve and the control's dock split the screen between them, so a
  // copy of either edge that drifts leaves a size band with two reserves or none.
  it("is built from the same two edges as every other query on the screen's height", () => {
    const [narrow = "", short = ""] = PHONE_SHAPED_QUERY.split(", ");
    const wide = narrow.replace("<=", ">");
    const tall = short.replace("<=", ">");
    const drawn = `${wide} and ${tall}`;
    const shapes = new Set([
      PHONE_SHAPED_QUERY,
      PHONE_LAYOUT_QUERY,
      drawn,
      `${drawn} and (not (any-pointer: coarse))`,
      short,
      tall,
      `${tall} and (any-hover: hover) and (not (any-pointer: coarse))`,
      `(${narrow} or ${short}) and (not (any-pointer: fine))`,
    ]);
    const preludes = manifestSheets().flatMap((s) =>
      [...s.css.replace(/\/\*[\s\S]*?\*\//g, " ").matchAll(/@media([^{]+)\{/g)]
        .map((m) => (m[1] ?? "").trim())
        .filter((p) => p.includes("height"))
        .map((p) => `${s.name} ${p}`),
    );
    expect(preludes.length).toBeGreaterThan(0);
    expect(preludes.filter((p) => !shapes.has(p.slice(p.indexOf(" ") + 1)))).toEqual([]);
  });

  for (const rule of DRAWER_RULES) {
    it(`is the one @media block holding ${rule}`, () => {
      const [name, ...rest] = rule.split(" ");
      const selector = rest.join(" ");
      const holding = sheets
        .filter((s) => s.name === name)
        .flatMap((s) => s.blocks.filter((b) => b.selectors.includes(selector)));
      expect(holding.map((b) => b.prelude)).toEqual([PHONE_LAYOUT_QUERY]);
    });
  }
});
