// Reads a rule's declarations from stylesheet source and measures an ink and fill pair with
// css-contrast.py. Node-safe: no `?raw` import, so the node project's contrast tests share it.

import { expect } from "vitest";
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

export const contrastScript = join(
  dirname(fileURLToPath(import.meta.url)),
  "..",
  "..",
  "scripts",
  "css-contrast.py",
);

/** Skip a suite on this: the script lives outside static-src, and Stryker's sandbox copies
 *  static-src alone. */
export const noContrastScript = !existsSync(contrastScript);

export const uncommented = (css: string): string => css.replace(/\/\*[\s\S]*?\*\//g, " ");

export function decl(body: string, prop: string): string | undefined {
  const m = new RegExp(`(?:^|[;{\\s])${prop}:\\s*([^;]+);`).exec(uncommented(body));
  return m?.[1]?.trim();
}

/** `prop` among the rule's own declarations, before its first nested block; it must be declared. */
export function own(body: string, prop: string): string {
  const head = uncommented(body).split("{")[0] ?? "";
  const v = decl(head, prop);
  expect(v, `${prop} is declared`).toBeDefined();
  return v ?? "";
}

/** The body of the first block nested in `body` under `selector`, which must exist. */
export function nestedBlock(body: string, selector: string): string {
  const clean = uncommented(body);
  const at = clean.indexOf(selector);
  expect(at, `the rule declares ${selector}`).toBeGreaterThan(-1);
  const open = clean.indexOf("{", at);
  return clean.slice(open + 1, clean.indexOf("}", open));
}

/** `css-contrast.py pair`'s measurement of `fg` on `bg`, one row per theme, dark then light;
 *  `fg` and `bg` are the colours it resolved. */
export function ratios(
  fg: string,
  bg: string,
): { theme: string; fg: string; bg: string; ratio: number }[] {
  const out = execFileSync("python3", [contrastScript, "pair", fg, bg], { encoding: "utf8" });
  const rows = out
    .trim()
    .split("\n")
    .map((line) => {
      const cols = line.split("\t");
      return { theme: cols[0] ?? "", fg: cols[1] ?? "", bg: cols[2] ?? "", ratio: Number(cols[3]) };
    });
  expect(
    rows.map((r) => r.theme),
    `both themes for ${fg} on ${bg}`,
  ).toEqual(["dark", "light"]);
  return rows;
}

/** Holds text `ink` on `bg` to WCAG 1.4.3's 4.5:1 in both themes. `over()` composites a
 *  translucent ink onto the fill, as the browser paints it; an opaque ink passes through. */
export function expectFloor(what: string, ink: string, bg: string): void {
  for (const m of ratios(`over(${ink}, ${bg})`, bg)) {
    expect(m.ratio, `${m.theme}: ${what} (${ink} on ${bg})`).toBeGreaterThanOrEqual(4.5);
  }
}
