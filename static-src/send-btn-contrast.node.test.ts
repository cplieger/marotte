// THE SEND BUTTON'S CONTRAST FLOORS, measured rather than asserted about.

import { describe, it, expect } from "vitest";
import { execFileSync } from "node:child_process";
import { contrastScript, noContrastScript, ratios } from "./__test-helpers__/css-pair.js";
import { ruleBody } from "./__test-helpers__/css-rules.js";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));

/** The stylesheet, read with `node:fs` rather than through the shared helper's `?raw` glob. */
function loadCSS(name: string): string {
  return readFileSync(join(here, "css", name), "utf8");
}

/** The faces and the depth ladder are READ OUT OF THE STYLESHEET, not restated here. A floor
 *  asserted against numbers the test carries itself would keep passing after someone changed the
 *  CSS to a depth that violates it, which is the one failure a floor exists to prevent. */
function sendBtn(): { hues: string[]; depths: number[] } {
  const body = ruleBody(loadCSS("15-input.css"), ".send-btn").replace(/\/\*[\s\S]*?\*\//g, " ");
  const hues = [...body.matchAll(/--send-hue:\s*var\((--c-[\w-]+)\)/g)].map((m) => m[1]!);
  const depths = [...body.matchAll(/--send-depth:\s*([\d.]+)%/g)].map((m) => Number(m[1]!));
  expect(
    hues.length,
    ".send-btn must declare a hue for its resting face and one per state",
  ).toBeGreaterThanOrEqual(3);
  expect(depths.length, ".send-btn must declare a resting depth plus hover and press").toBe(3);
  return { hues: [...new Set(hues)], depths };
}

/** The bar the button sits in: .prompt-box's own background. */
const BAR = "--c-bg-secondary";

const fill = (hue: string, depth: number): string =>
  `color-mix(in oklch, var(${hue}) ${String(depth)}%, var(--c-bg-primary))`;

describe.skipIf(noContrastScript)("the send button's contrast", () => {
  it("holds the icon to 4.5:1 on its fill, at every depth and in both themes", () => {
    const { hues, depths } = sendBtn();
    const misses: string[] = [];
    for (const hue of hues) {
      for (const depth of depths) {
        for (const m of ratios("--c-text-primary", fill(hue, depth))) {
          if (m.ratio < 4.5) {
            misses.push(
              `${m.theme} ${hue} @${String(depth)}%: ink ${m.fg} on fill ${m.bg} is ${String(m.ratio)}:1`,
            );
          }
        }
      }
    }
    expect(
      misses,
      "the glyph is --c-text-primary on every face, so WCAG 1.4.3's 4.5:1 has to hold on the resting " +
        "fill AND on both deeper steps — the press is where it binds (dark failed, the lightest hue " +
        "washed least far toward the page).",
    ).toEqual([]);
  });

  it("holds the edge to 3:1 against the bar in every state and both themes", () => {
    const { hues } = sendBtn();
    const misses: string[] = [];
    for (const hue of hues) {
      for (const m of ratios(hue, BAR)) {
        if (m.ratio < 3.0) {
          misses.push(`${m.theme} ${hue}: edge ${m.fg} vs bar ${m.bg} is ${String(m.ratio)}:1`);
        }
      }
    }
    expect(
      misses,
      "the edge is the ONLY thing separating this button from the bar it sits in — the requested fill " +
        "measures 1.46:1 dark / 1.50:1 light against it — so if the edge drops under WCAG 1.4.11's 3:1 " +
        "the control has no boundary at all.",
    ).toEqual([]);
  });

  it("draws its edge from the same hue as its fill", () => {
    // The floor above measures the HUE against the bar, so it only means anything while the border
    // is that hue. If the border were a swatch of its own, the measurement and the paint would be
    // two different things.
    const body = ruleBody(loadCSS("15-input.css"), ".send-btn").replace(/\/\*[\s\S]*?\*\//g, " ");
    expect(body, "the border must be the state hue at full strength").toMatch(
      /border:\s*1px\s+solid\s+var\(--send-hue\)/,
    );
    expect(body, "the fill must be that same hue washed over the page").toMatch(
      /background:\s*color-mix\(in oklch, var\(--send-hue\) var\(--send-depth\), var\(--c-bg-primary\)\)/,
    );
  });

  it("holds the listening face's ink to 4.5:1 on its solid, resting, hovered and pressed", () => {
    // The listening face is its own solid, so the depth ladder above does not reach it.
    const body = ruleBody(loadCSS("15-input.css"), ".send-btn").replace(/\/\*[\s\S]*?\*\//g, " ");
    const mixes = [...body.matchAll(/--listen-mix:\s*([\d.]+)%/g)].map((m) => Number(m[1]!));
    expect(mixes.length, "a resting, a hover and a press mix").toBe(3);
    expect(body).toMatch(/color:\s*var\(--c-on-accent\)/);
    const misses: string[] = [];
    for (const mix of mixes) {
      const solid = `color-mix(in oklch, var(--c-accent), var(--c-text-primary) ${String(mix)}%)`;
      for (const m of ratios("--c-on-accent", solid)) {
        if (m.ratio < 4.5) {
          misses.push(`${m.theme} @${String(mix)}%: ${String(m.ratio)}:1`);
        }
      }
    }
    expect(misses, "WCAG 1.4.3 on the listening glyph and word").toEqual([]);
  });

  it("keeps the fill's own separation on the record, so a regression is visible", () => {
    // NOT a floor: this is the measured cost of building the colours that were asked for, recorded
    // so that anyone who widens the ramp sees the number move instead of discovering it by eye.
    const resting = ratios(fill("--c-accent", sendBtn().depths[0]!), BAR);
    const byTheme = new Map(resting.map((m) => [m.theme, m.ratio]));
    expect(byTheme.get("dark")).toBeCloseTo(1.462, 2);
    expect(byTheme.get("light")).toBeCloseTo(1.501, 2);
  });

  it("reports a miss through its exit status, so the floor cannot pass vacuously", () => {
    // The floors above read a ratio and compare it here. This one checks the tool itself still
    // fails a pair it should fail — otherwise a broken `pair` (a bad expression silently resolving
    // to the backdrop, say) would make every assertion above trivially true.
    expect(() =>
      execFileSync(
        "python3",
        [contrastScript, "pair", "--c-text-tertiary", "--c-bg-elevated", "4.5"],
        {
          encoding: "utf8",
        },
      ),
    ).toThrow();
  });
});
