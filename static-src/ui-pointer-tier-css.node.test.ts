// @cplieger/ui sizes its controls from the `data-pointer` pointer-tier.ts writes on <html>. This
// reads the sheets as source, so a library bump that renames the attribute's values, or a marotte
// rule that pins one of the library's tier tokens on every tier, fails here. Node env.

import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const read = (...p: string[]): string =>
  readFileSync(join(here, ...p), "utf8").replace(/\/\*[\s\S]*?\*\//g, " ");
const ui = read("node_modules", "@cplieger", "ui", "css", "system.css");

interface Rule {
  /** The enclosing at-rule preludes, outermost first. */
  readonly at: readonly string[];
  readonly selector: string;
  readonly decls: ReadonlyMap<string, string>;
  /** The block's text with its nested blocks removed. */
  readonly own: string;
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
          let own = inner;
          for (let prev = ""; prev !== own;) {
            prev = own;
            own = own.replace(/[^{};]*\{[^{}]*\}/g, "");
          }
          out.push({ at, selector: head, decls, own });
        }
        start = i + 1;
      }
    }
  }
  return out;
}

// rem is read at the 16px default root.
const px = (v: string | undefined): number =>
  v?.endsWith("rem") === true ? parseFloat(v) * 16 : parseFloat(v ?? "NaN");

/** marotte's own sheets, in css/MANIFEST order: the entries that stay inside css/ or legacy-ui/. */
function marotteSheets(): { name: string; css: string }[] {
  return read("css", "MANIFEST")
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "" && !l.startsWith("#") && !l.startsWith("../node_modules/"))
    .map((name) => ({ name, css: read("css", name) }));
}

// The six root properties ui's docs/design.md says the tier sets and an app never sets.
const TIER_TOKENS = [
  "--cp-pointer",
  "--cp-targets",
  "--cp-control-h",
  "--cp-control-h-sm",
  "--cp-hit-min",
  "--cp-row-h",
];

/** ui's two unnested stated-fine :root rules, merged. The data-targets exclusion holds on
 *  marotte's fine tier because marotte writes no data-targets, which the fine-floor test checks. */
function uiFineTier(): Map<string, string> {
  const out = new Map<string, string>();
  const keyed = rules(ui).filter(
    (r) =>
      r.at.length === 0 &&
      (r.selector === ':root:where([data-pointer="fine"])' ||
        r.selector === ':root:where([data-pointer="fine"]:not([data-targets="larger"]))'),
  );
  for (const r of keyed) {
    for (const [k, v] of r.decls) {
      out.set(k, v);
    }
  }
  return out;
}

describe("@cplieger/ui's control sizes on marotte's pointer tier", () => {
  // ui's coarse tier is its plain :root default, which a stated "coarse" keeps by
  // excluding itself from every fine media-arm rule; its stated fine tier has its own rules.
  const fine = uiFineTier();
  const coarseDefault = new Map(
    rules(ui)
      .filter((r) => r.at.length === 0 && r.selector === ":root" && r.decls.has("--cp-pointer"))
      .flatMap((r) => [...r.decls]),
  );

  it("follow the two values pointer-tier.ts writes", () => {
    expect(fine.get("--cp-pointer")).toBe("fine");
    expect(coarseDefault.get("--cp-pointer")).toBe("coarse");
    const arm = rules(ui).filter(
      (r) => r.at[0] === "@media not (pointer: coarse)" && TIER_TOKENS.some((t) => r.decls.has(t)),
    );
    const sizes = arm.filter((r) => r.decls.has("--cp-hit-min"));
    expect(sizes, "the fine media arm's size rule").toHaveLength(1);
    expect(px(sizes[0]?.decls.get("--cp-hit-min"))).toBe(24);
    const keepsCoarse = /:not\([^)]*\[data-pointer="coarse"\]/;
    expect(arm.map((r) => r.selector).filter((s) => !keepsCoarse.test(s))).toEqual([]);
  });

  it("are set by no marotte sheet, so no tier is pinned to one value", () => {
    expect([...fine.keys()]).toEqual(expect.arrayContaining(TIER_TOKENS));
    expect([...coarseDefault.keys()]).toEqual(expect.arrayContaining(TIER_TOKENS));
    const tokens = [...new Set([...fine.keys(), ...coarseDefault.keys()])];
    const pinned = marotteSheets().flatMap((s) =>
      rules(s.css).flatMap((r) =>
        tokens.filter((t) => r.decls.has(t)).map((t) => `${s.name} ${r.selector}: ${t}`),
      ),
    );
    expect(pinned).toEqual([]);
  });

  it("give a finger the target marotte's own controls grow to", () => {
    const tokens = read("css", "01-tokens.css");
    const touch = rules(tokens)
      .map((r) => r.decls.get("--hit-floor-touch"))
      .filter((v) => v !== undefined);
    expect(touch).toHaveLength(1);
    const rootFont = [{ name: "ui", css: ui }, ...marotteSheets()].flatMap((s) =>
      rules(s.css)
        .filter(
          (r) =>
            r.selector
              .split(",")
              .some((m) => /^(?::root|html)(?![\w-])[^\s>+~]*$/.test(m.trim())) &&
            /(?:^|;)\s*font(?:-size)?\s*:/.test(r.own),
        )
        .map((r) => `${s.name} ${r.selector}`),
    );
    expect(rootFont).toEqual([]);
    expect(px(coarseDefault.get("--cp-hit-min"))).toBe(px(touch[0]));
    expect(px(touch[0])).toBe(44);
  });

  it("give a mouse the target marotte's own controls take on the fine tier", () => {
    const floor = rules(read("css", "01-tokens.css"))
      .map((r) => r.decls.get("--hit-floor"))
      .filter((v) => v !== undefined && !v.startsWith("var("));
    expect(floor).toHaveLength(1);
    const writers = [...marotteSheets(), { name: "pointer-tier.ts", css: read("pointer-tier.ts") }]
      .filter((s) => /data-targets|dataset\.targets/.test(s.css))
      .map((s) => s.name);
    expect(writers, "a data-targets writer lifts ui's fine tier off marotte's floor").toEqual([]);
    expect(px(fine.get("--cp-hit-min"))).toBe(px(floor[0]));
    expect(px(floor[0])).toBe(24);
  });
});
