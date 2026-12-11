// A Bot row's meta and a closed Bot's tag, over every fill a tab or a closed row paints, in both themes (WCAG 1.4.3,
// 4.5:1: both are `--fs-xs` text). Every ink and fill is read from the stylesheet and measured by css-contrast.py, so
// a CSS change cannot pass silently.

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
// The leading newline lets `ruleBody` find the file's first rule by its selector line.
const read = (name: string): string => `\n${readFileSync(join(here, "css", name), "utf8")}`;
const shell = read("10-shell-app.css");
const tabs = read("12-tabs.css");
const pages = read("11-page-lists.css");
const selection = read("70-selection.css");

const sidebar = (): string => own(ruleBody(shell, '[id="sidebar"]'), "background");

/** The fills an unselected tab row paints: at rest it is the sidebar, hovered and with its menu open the wash. */
function tabFills(): { what: string; bg: string }[] {
  const tab = ruleBody(shell, ".tab");
  const hover = decl(nestedBlock(tab, "&:not(.active):hover"), "background") ?? "";
  const menu = decl(nestedBlock(tab, "&:not(.active)[data-menu-open]"), "background") ?? "";
  return [
    { what: "at rest", bg: sidebar() },
    { what: "hovered", bg: `over(${hover}, ${sidebar()})` },
    { what: "with its menu open", bg: `over(${menu}, ${sidebar()})` },
  ];
}

/** The fills a selected tab row paints, resting and hovered. */
function selectedFills(): { what: string; bg: string }[] {
  return [
    {
      what: "selected",
      bg: decl(ruleContaining(selection, ".tab.active:not(.dragging)").body, "background") ?? "",
    },
    {
      what: "selected and hovered",
      bg: decl(ruleContaining(selection, ".tab.active:hover").body, "background") ?? "",
    },
  ];
}

describe.skipIf(noContrastScript)("a Bot row's meta inks", () => {
  it("paints the tab row's fills from the tab tokens", () => {
    expect(tabFills().map((f) => f.bg)).toEqual([
      "var(--c-bg-secondary)",
      "over(var(--c-hover-select), var(--c-bg-secondary))",
      "over(var(--c-hover-select), var(--c-bg-secondary))",
    ]);
    expect(selectedFills().map((f) => f.bg)).toEqual([
      "var(--c-selected-bg)",
      "var(--c-selected-bg-hover)",
    ]);
  });

  it("holds the time's tertiary ink to 4.5:1 on every unselected fill", () => {
    const ink = own(ruleContaining(tabs, ".tab-meta").body, "color");
    expect(ink).toBe("var(--c-text-tertiary)");
    for (const f of tabFills()) {
      expectFloor(`the meta ${f.what}`, ink, f.bg);
    }
  });

  it("holds the amber Rule failed to 4.5:1 on every unselected fill", () => {
    const ink = own(ruleContaining(tabs, ".tab-meta.is-warn").body, "color");
    expect(ink).toBe("var(--c-warning)");
    for (const f of tabFills()) {
      expectFloor(`Rule failed ${f.what}`, ink, f.bg);
    }
  });

  it("gives the selected row on-selected inks that hold 4.5:1 resting and hovered", () => {
    const time = own(ruleContaining(selection, ".tab.active .tab-meta").body, "color");
    const warn = own(ruleContaining(selection, ".tab.active .tab-meta.is-warn").body, "color");
    expect([time, warn]).toEqual(["var(--c-selected-muted-fg)", "var(--c-selected-warning-fg)"]);
    for (const f of selectedFills()) {
      expectFloor(`the meta ${f.what}`, time, f.bg);
      expectFloor(`Rule failed ${f.what}`, warn, f.bg);
    }
  });
});

describe.skipIf(noContrastScript)("the Bot tag's ink", () => {
  it("holds its secondary ink to 4.5:1 on a History page row, at rest and hovered", () => {
    const ink = own(ruleContaining(pages, ".bot-tag").body, "color");
    expect(ink).toBe("var(--c-text-secondary)");
    const entry = own(ruleBody(pages, ".entry"), "background");
    const entryHover =
      decl(ruleContaining(pages, ".entry:has(> button.entry-open):hover").body, "background") ?? "";
    for (const [what, bg] of [
      ["on a History page row", entry],
      ["on a hovered History page row", `over(${entryHover}, ${entry})`],
    ] as const) {
      expectFloor(`the tag ${what}`, ink, bg);
    }
  });
});

describe("the Bot row's and tag's rules", () => {
  it("read only the shared tokens and the registered row properties", () => {
    const tokens = readFileSync(join(here, "css", "01-tokens.css"), "utf8");
    const registered = readFileSync(join(here, "css", "00-header.css"), "utf8");
    for (const [css, sel] of [
      [tabs, ".tab-meta"],
      [tabs, ".tab-meta.is-warn"],
      [pages, ".bot-tag"],
      [selection, ".tab.active .tab-meta"],
      [selection, ".tab.active .tab-meta.is-warn"],
    ] as const) {
      const body = uncommented(ruleContaining(css, sel).body);
      expect(/(?:^|[;{\s])--[\w-]+\s*:/.test(body), `${sel} declares a custom property`).toBe(
        false,
      );
      for (const [, name] of body.matchAll(/var\((--[\w-]+)/g)) {
        expect(
          tokens.includes(`${name ?? ""}:`) || registered.includes(`@property ${name ?? ""} {`),
          `${sel} reads ${name ?? ""} from the tokens or an @property`,
        ).toBe(true);
      }
    }
  });
});
