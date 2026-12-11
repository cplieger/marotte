// The confirm button's label against its fill, measured by scripts/css-contrast.py at rest and on hover.

import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { noContrastScript, ratios } from "./__test-helpers__/css-pair.js";
import { ruleBody } from "./__test-helpers__/css-rules.js";

const here = dirname(fileURLToPath(import.meta.url));

/** The destructive fill's resting and hover backgrounds, read from the rule that paints them. */
function destructiveFills(): string[] {
  const body = ruleBody(
    readFileSync(join(here, "css", "04-uip-skin.css"), "utf8"),
    ".uip-ask-ok.is-destructive",
  );
  const hover = /&:hover\s*\{([^}]*)\}/.exec(body)?.[1] ?? "";
  const resting = body.replace(/&:hover\s*\{[^}]*\}/, "");
  return [resting, hover].map((block) => {
    const fill = /background:\s*([^;]+);/.exec(block)?.[1];
    expect(
      fill,
      "the destructive confirm declares a background at rest and on hover",
    ).toBeDefined();
    return fill!.trim();
  });
}

describe.skipIf(noContrastScript)("the confirm button's label contrast", () => {
  it("holds --c-on-accent to 4.5:1 on every confirm fill, at rest and on hover, in both themes", () => {
    const fills = ["--c-accent", "--c-accent-hover", ...destructiveFills()];
    const misses: string[] = [];
    for (const fill of fills) {
      const measured = ratios("--c-on-accent", fill);
      for (const m of measured) {
        if (!(m.ratio >= 4.5)) {
          misses.push(`${m.theme} ${fill}: ${String(m.ratio)}:1`);
        }
      }
    }
    expect(misses, "WCAG 1.4.3 asks 4.5:1 of the small label on its fill").toEqual([]);
  });
});
