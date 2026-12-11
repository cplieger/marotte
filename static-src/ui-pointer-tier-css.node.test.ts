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

/** The tokens ui's root rules keyed on the attribute set, with each tier's values. marotte writes
 *  no data-targets, so a rule that excludes only data-targets="larger" holds on its tier. */
function uiTier(value: "fine" | "coarse"): Map<string, string> {
  const out = new Map<string, string>();
  const keyed = rules(ui).filter(
    (r) =>
      r.at.length === 0 &&
      (r.selector === `:root:where([data-pointer="${value}"])` ||
        r.selector === `:root:where([data-pointer="${value}"]:not([data-targets="larger"]))`),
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
  // excluding itself from the fine media arm; its fine tier has its own rule.
  const fine = uiTier("fine");
  const coarseDefault = new Map(
    rules(ui)
      .filter((r) => r.at.length === 0 && r.selector === ":root" && r.decls.has("--cp-pointer"))
      .flatMap((r) => [...r.decls]),
  );

  it("follow the two values pointer-tier.ts writes", () => {
    expect(fine.get("--cp-pointer")).toBe("fine");
    expect(coarseDefault.get("--cp-pointer")).toBe("coarse");
    expect(ui).toContain(':root:where(:not([data-pointer="coarse"]))');
  });

  it("are set by no marotte sheet, so no tier is pinned to one value", () => {
    const tokens = [...fine.keys()];
    expect(tokens, "the library's data-pointer keyed :root rules").toContain("--cp-hit-min");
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
    expect(px(fine.get("--cp-hit-min"))).toBe(px(floor[0]));
    expect(px(floor[0])).toBe(24);
  });
});
