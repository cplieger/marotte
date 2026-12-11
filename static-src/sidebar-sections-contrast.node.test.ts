// A sidebar section header's inks over the sidebar and over the header's own hover, in both
// themes (WCAG 1.4.3, 4.5:1: the name and the count are `--fs-sm` text). Every ink and fill is
// read from the stylesheet and measured by css-contrast.py, so a CSS change cannot pass silently.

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
} from "./__test-helpers__/css-pair.js";
import { ruleBody } from "./__test-helpers__/css-rules.js";

const here = dirname(fileURLToPath(import.meta.url));

// `node:fs`, because a `*.css?raw` import is empty in the node project.
// The leading newline lets `ruleBody` find the file's first rule by its selector line.
const shell = `\n${readFileSync(join(here, "css", "10-shell-app.css"), "utf8")}`;
const tabs = readFileSync(join(here, "css", "12-tabs.css"), "utf8");

/** The header's rule, its hover block and the two backdrops its inks sit on. */
function header(): { rule: string; hover: string; hoverFill: string; sidebar: string } {
  const rule = ruleBody(tabs, ".side-section-toggle");
  const hover = nestedBlock(rule, "&:hover");
  return {
    rule,
    hover,
    hoverFill: decl(hover, "background") ?? decl(hover, "background-color") ?? "",
    sidebar: own(ruleBody(shell, '[id="sidebar"]'), "background"),
  };
}

describe.skipIf(noContrastScript)("a section header's inks", () => {
  it("paints the hover with --c-hover", () => {
    expect(header().hoverFill).toBe("var(--c-hover)");
  });

  it("holds the name's secondary ink to 4.5:1 at rest and hovered", () => {
    const h = header();
    const rest = own(h.rule, "color");
    expect(rest).toBe("var(--c-text-secondary)");
    expectFloor("the name at rest", rest, h.sidebar);
    expectFloor(
      "the name hovered",
      decl(h.hover, "color") ?? rest,
      `over(${h.hoverFill}, ${h.sidebar})`,
    );
  });

  it("holds the count's tertiary ink to 4.5:1 at rest and hovered", () => {
    const h = header();
    const ink = own(ruleBody(tabs, ".side-section-count"), "color");
    expect(ink).toBe("var(--c-text-tertiary)");
    expectFloor("the count at rest", ink, h.sidebar);
    expectFloor("the count hovered", ink, `over(${h.hoverFill}, ${h.sidebar})`);
  });
});
