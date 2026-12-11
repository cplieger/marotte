// The Settings list rows' name and meta inks (`.list-row-name`, `.list-row-meta`, 18-pages.css) over the row's own
// fill at rest and hovered, in both themes (WCAG 1.4.3, 4.5:1: both are `--fs-sm` / `--fs-xs` text). A template row
// (`.list-row-disabled`) is a catalog entry with an Enable button, not an inactive control, so it holds the same
// floor, with any `opacity` its rule declares folded into the ink. Inks and fills are read from the stylesheet and
// measured by css-contrast.py, so a CSS change cannot pass silently.

import { describe, it, expect } from "vitest";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { ruleBody, ruleContaining } from "./__test-helpers__/css-rules.js";

const here = dirname(fileURLToPath(import.meta.url));
const script = join(here, "..", "scripts", "css-contrast.py");

// `node:fs`, because a `*.css?raw` import is empty in the node project.
const pages = readFileSync(join(here, "css", "18-pages.css"), "utf8");

const uncommented = (css: string): string => css.replace(/\/\*[\s\S]*?\*\//g, " ");

function decl(body: string, prop: string): string | undefined {
  const m = new RegExp(`(?:^|[;{\\s])${prop}:\\s*([^;]+);`).exec(uncommented(body));
  return m?.[1]?.trim();
}

function own(body: string, prop: string): string {
  // The rule's own declarations, before its first nested block.
  const head = uncommented(body).split("{")[0] ?? "";
  const v = decl(head, prop);
  expect(v, `${prop} is declared`).toBeDefined();
  return v ?? "";
}

function nestedBlock(body: string, selector: string): string {
  const clean = uncommented(body);
  const at = clean.indexOf(selector);
  expect(at, `the row declares ${selector}`).toBeGreaterThan(-1);
  const open = clean.indexOf("{", at);
  return clean.slice(open + 1, clean.indexOf("}", open));
}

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

function ratios(fg: string, bg: string): { theme: string; ratio: number }[] {
  const out = execFileSync("python3", [script, "pair", fg, bg], { encoding: "utf8" });
  const rows = out
    .trim()
    .split("\n")
    .map((line) => {
      const cols = line.split("\t");
      return { theme: cols[0] ?? "", ratio: Number(cols[3]) };
    });
  expect(
    rows.map((r) => r.theme),
    `both themes for ${fg} on ${bg}`,
  ).toEqual(["dark", "light"]);
  return rows;
}

function expectFloor(what: string, ink: string, bg: string): void {
  // `over()` composites a translucent ink onto the row's fill, as the browser paints it.
  for (const m of ratios(`over(${ink}, ${bg})`, bg)) {
    expect(m.ratio, `${m.theme}: ${what} (${ink} on ${bg})`).toBeGreaterThanOrEqual(4.5);
  }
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

// The script lives outside static-src, and Stryker's sandbox copies static-src alone.
describe.skipIf(!existsSync(script))("a list row's name and meta inks", () => {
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

  it("holds a template row's name and meta to 4.5:1 at rest and hovered", () => {
    const rule = ruleContaining(pages, ".list-row-disabled .list-row-name");
    expect(rule.selector.split(",").map((s) => s.trim())).toEqual([
      ".list-row-disabled .list-row-name",
      ".list-row-disabled .list-row-meta",
    ]);
    const ink = painted(rule.body);
    for (const f of rowFills()) {
      expectFloor(`a template row's name and meta ${f.what}`, ink, f.bg);
    }
  });

  it("holds the installing meta's ink to 4.5:1 at rest and hovered", () => {
    const ink = painted(ruleContaining(pages, ".tool-installing").body);
    for (const f of rowFills()) {
      expectFloor(`.tool-installing ${f.what}`, ink, f.bg);
    }
  });
});
