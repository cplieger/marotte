// The Settings list rows' name and meta inks (`.list-row-name`, `.list-row-meta`, 18-pages.css) over the row's own
// fill at rest and hovered, in both themes (WCAG 1.4.3, 4.5:1: both are `--fs-sm` / `--fs-xs` text). A template row
// (`.list-row-disabled`) is a catalog entry holding the enable/disable switch, not an inactive control, so its name
// holds the same floor, with any `opacity` its rule declares folded into the ink. Inks and fills are read from the
// stylesheet and measured by css-contrast.py, so a CSS change cannot pass silently.

import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  decl,
  expectFloor,
  nestedBlock,
  noContrastScript,
  own,
  uncommented,
} from "./__test-helpers__/css-pair.js";
import { ruleBody, ruleContaining } from "./__test-helpers__/css-rules.js";

const here = dirname(fileURLToPath(import.meta.url));

// `node:fs`, because a `*.css?raw` import is empty in the node project.
const pages = readFileSync(join(here, "css", "18-pages.css"), "utf8");

/** The ink a rule paints: its `color`, at its own `opacity` when it declares one. */
function painted(body: string): string {
  const ink = own(body, "color");
  const opacity = decl(uncommented(body).split("{")[0] ?? "", "opacity");
  if (opacity === undefined) {
    return ink;
  }
  const alpha = Number(opacity);
  expect(Number.isFinite(alpha), `opacity ${opacity} is a number`).toBe(true);
  return `color-mix(in srgb, ${ink} ${String(alpha * 100)}%, transparent)`;
}

/** The fills a list row paints: its own at rest, and its hover over it. */
function rowFills(): { what: string; bg: string }[] {
  const row = ruleBody(pages, ".list-row");
  const rest = own(row, "background");
  const hover = decl(nestedBlock(row, "&:hover"), "background") ?? "";
  return [
    { what: "at rest", bg: rest },
    { what: "hovered", bg: `over(${hover}, ${rest})` },
  ];
}

describe.skipIf(noContrastScript)("a list row's name and meta inks", () => {
  it("paints the row from the surface tokens", () => {
    expect(rowFills().map((f) => f.bg)).toEqual([
      "var(--c-bg-secondary)",
      "over(var(--c-bg-tertiary), var(--c-bg-secondary))",
    ]);
  });

  it("holds the name and the meta to 4.5:1 at rest and hovered", () => {
    for (const sel of [".list-row-name", ".list-row-meta"]) {
      const ink = painted(ruleBody(pages, sel));
      for (const f of rowFills()) {
        expectFloor(`${sel} ${f.what}`, ink, f.bg);
      }
    }
  });

  it("holds a template row's name to 4.5:1 at rest and hovered", () => {
    const rule = ruleContaining(pages, ".list-row-disabled .list-row-name");
    expect(rule.selector.split(",").map((s) => s.trim())).toEqual([
      ".list-row-disabled .list-row-name",
    ]);
    const ink = painted(rule.body);
    for (const f of rowFills()) {
      expectFloor(`a template row's name ${f.what}`, ink, f.bg);
    }
  });

  it("holds the installing meta's ink to 4.5:1 at rest and hovered", () => {
    const ink = painted(ruleContaining(pages, ".tool-installing").body);
    for (const f of rowFills()) {
      expectFloor(`.tool-installing ${f.what}`, ink, f.bg);
    }
  });
});
