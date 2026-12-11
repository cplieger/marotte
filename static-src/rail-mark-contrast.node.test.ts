import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { noContrastScript, ratios } from "./__test-helpers__/css-pair.js";
import { ruleContaining } from "./__test-helpers__/css-rules.js";

const here = dirname(fileURLToPath(import.meta.url));

/** Read with `node:fs`, not the shared helper's `?raw` glob: in vitest's NODE project a
 *  `*.css?raw` import resolves to the EMPTY STRING, which would make every sweep here pass over
 *  nothing. Same reason `send-btn-contrast.node.test.ts` reads its own. */
const turns = readFileSync(join(here, "css", "29-turns.css"), "utf8");

function decl(body: string, prop: string): string {
  const m = new RegExp(`(?:^|[;{\\s])${prop}:\\s*([^;]+);`).exec(
    body.replace(/\/\*[\s\S]*?\*\//g, " "),
  );
  expect(m, `${prop} is declared`).not.toBeNull();
  return (m?.[1] ?? "").trim();
}

/** The surface the map hangs over: the page, in the gutter beside the cards. */
const PAGE = "var(--c-bg-primary)";

/** Each mark's ink, read off the rule that paints it, so a retune is measured as shipped. */
const MARKS: [string, () => string][] = [
  ["resting bar", () => decl(ruleContaining(turns, ".turn-pill").body, "--pill-ink")],
  ["in-view bar", () => decl(ruleContaining(turns, ".turn-pill[data-in-view]").body, "--pill-ink")],
  ["current bar", () => decl(ruleContaining(turns, ".turn-pill[data-current]").body, "--pill-ink")],
  [
    "running outline",
    () =>
      decl(
        ruleContaining(
          turns,
          '.turn-pill[data-severity="running"]:not([data-current]) > .turn-pill-link::before',
        ).body,
        "box-shadow",
      ).replace(/^inset 0 0 0 1px /u, ""),
  ],
  [
    "broken bar",
    () => decl(ruleContaining(turns, '.turn-pill[data-severity="broken"]').body, "--pill-ink"),
  ],
  [
    "stopped bar",
    () => decl(ruleContaining(turns, '.turn-pill[data-severity="stopped"]').body, "--pill-ink"),
  ],
  [
    "search-hit square",
    () =>
      decl(
        ruleContaining(turns, ".turn-pill[data-hit] > .turn-pill-link > .turn-pill-hit").body,
        "background",
      ),
  ],
];

describe.skipIf(noContrastScript)("the turn map's marks, measured against the page", () => {
  // WCAG 1.4.11: each mark is a graphical object a reader has to pick out of the column.
  for (const [name, ink] of MARKS) {
    it(`holds the ${name} to 3:1 in both themes`, () => {
      const fg = ink();
      expect(fg).toMatch(/^var\(--c-[a-z-]+\)$/u);
      for (const m of ratios(fg, PAGE)) {
        expect(m.ratio, `${m.theme}: ${fg} vs page`).toBeGreaterThanOrEqual(3.0);
      }
    });
  }
});
