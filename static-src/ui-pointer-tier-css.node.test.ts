// 01-ui-seeds.css drives @cplieger/ui's control sizes from marotte's pointer tier with the
// library's own values for each tier. This reads both sheets as source, so a library bump that
// changes a value or adds a tier token fails here rather than splitting the two tiers. Node env.

import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const read = (...p: string[]): string =>
  readFileSync(join(here, ...p), "utf8").replace(/\/\*[\s\S]*?\*\//g, " ");
const ui = read("node_modules", "@cplieger", "ui", "css", "system.css");
const seeds = read("css", "01-ui-seeds.css");

interface Rule {
  /** The enclosing at-rule preludes, outermost first. */
  readonly at: readonly string[];
  readonly selector: string;
  readonly decls: ReadonlyMap<string, string>;
}

function rules(css: string, at: readonly string[] = []): Rule[] {
  const out: Rule[] = [];
  let depth = 0;
  let start = 0;
  let head = "";
  let body = 0;
  for (let i = 0; i < css.length; i++) {
    if (css[i] === "{") {
      if (depth === 0) {
        head = css.slice(start, i).trim();
        body = i + 1;
      }
      depth++;
    } else if (css[i] === "}") {
      depth--;
      if (depth === 0) {
        const inner = css.slice(body, i);
        if (head.startsWith("@")) {
          out.push(...rules(inner, [...at, head]));
        } else {
          const decls = new Map<string, string>();
          for (const m of inner.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) {
            decls.set(m[1] ?? "", (m[2] ?? "").trim());
          }
          out.push({ at, selector: head, decls });
        }
        start = i + 1;
      }
    }
  }
  return out;
}

/** The declarations of `props` in the rules `pick` selects, a later rule winning. */
function values(
  css: string,
  pick: (r: Rule) => boolean,
  props: readonly string[],
): Record<string, string> {
  const out: Record<string, string> = {};
  for (const r of rules(css).filter(pick)) {
    for (const p of props) {
      const v = r.decls.get(p);
      if (v !== undefined) {
        out[p] = v;
      }
    }
  }
  return out;
}

const uiCoarseRule = (r: Rule): boolean =>
  r.selector === ":root" && r.at.length === 1 && r.at[0] === "@media (pointer: coarse)";

describe("@cplieger/ui's control sizes on marotte's pointer tier", () => {
  const tier = [
    ...new Set(
      rules(ui)
        .filter((r) => r.selector === ":root" && r.at.some((a) => /pointer/.test(a)))
        .flatMap((r) => [...r.decls.keys()]),
    ),
  ];

  it("map every token the library moves with the pointer", () => {
    expect(tier.length, "the library has a pointer-keyed :root block").toBeGreaterThan(0);
    const mapped = values(seeds, (r) => r.selector === ":root" && r.at.length === 0, tier);
    expect(Object.keys(mapped).sort()).toEqual([...tier].sort());
  });

  it("take the library's fine values by default", () => {
    const lib = values(ui, (r) => r.selector === ":root" && r.at.length === 0, tier);
    const app = values(seeds, (r) => r.selector === ":root" && r.at.length === 0, tier);
    expect(app).toEqual(lib);
  });

  it("take the library's coarse values wherever marotte's tier is coarse", () => {
    const lib = values(ui, uiCoarseRule, tier);
    const coarse = values(seeds, (r) => r.selector === ':root[data-pointer="coarse"]', tier);
    const narrow = values(
      seeds,
      (r) =>
        r.selector === ':root:not([data-pointer="fine"])' &&
        r.at.join(" ") === "@media (width <= 48rem)",
      tier,
    );
    expect(coarse).toEqual(lib);
    expect(narrow).toEqual(lib);
  });

  it("follow the same coarse selectors as marotte's --hit-floor", () => {
    const tokens = read("css", "01-tokens.css");
    const hit = rules(tokens)
      .filter((r) => r.decls.get("--hit-floor") === "var(--hit-floor-touch)")
      .map((r) => [...r.at.filter((a) => !a.startsWith("@layer")), r.selector].join(" "));
    const ours = rules(seeds)
      .filter((r) => r.decls.get("--cp-hit-min") === "44px")
      .map((r) => [...r.at, r.selector].join(" "));
    expect(ours.sort()).toEqual(hit.sort());
  });
});
