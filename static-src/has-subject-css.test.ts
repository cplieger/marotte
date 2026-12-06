// A `:has()` on an ancestor compound is one Chrome cannot scope: every DOM write in the page re-tests it, and
// re-styles every element its subject compound names. With a bare type for that subject (`> svg`, `> a`), one text
// write in a long transcript re-styled elements across the page and the scroll hold's next read paid it as a
// forced style recalc (perf harness, chat-long x10: the `> svg` rule alone 4.5 ms of a 48 ms read). State the
// condition as an attribute or a class the script sets, or key the subject on its own class.
// @cplieger/ui's own sheets (its pill, code-block and timeline rules) still carry this shape; they sit outside
// manifestSheets until the library keys them without an ancestor :has().
import { describe, it, expect } from "vitest";

import { manifestSheets, selectorMembers } from "./__test-helpers__/css-rules.js";

/** Every style rule's selector members, nesting resolved against the parent rule's members. */
function selectors(css: string): string[] {
  const text = css.replace(/\/\*[\s\S]*?\*\//g, " ");
  const out: string[] = [];
  const scan = (src: string, parents: readonly string[]): void => {
    let depth = 0;
    let preludeStart = 0;
    let bodyStart = 0;
    let prelude = "";
    for (let i = 0; i < src.length; i++) {
      const ch = src[i];
      if (ch === "{") {
        if (depth === 0) {
          prelude = src.slice(preludeStart, i).trim();
          bodyStart = i + 1;
        }
        depth++;
      } else if (ch === "}") {
        depth--;
        if (depth === 0) {
          const body = src.slice(bodyStart, i);
          if (prelude.startsWith("@")) {
            scan(body, parents);
          } else {
            const own = selectorMembers(prelude).flatMap((m) =>
              parents.length === 0
                ? [m]
                : parents.map((p) => (m.includes("&") ? m.replaceAll("&", p) : `${p} ${m}`)),
            );
            out.push(...own);
            scan(body, own);
          }
          preludeStart = i + 1;
        }
      } else if (ch === ";" && depth === 0) {
        preludeStart = i + 1;
      }
    }
  };
  scan(text, []);
  return out;
}

/** A member's compounds, split at its top-level combinators. */
function compounds(member: string): string[] {
  const out: string[] = [];
  let depth = 0;
  let cur = "";
  for (const ch of member) {
    if (ch === "(" || ch === "[") {
      depth++;
    } else if (ch === ")" || ch === "]") {
      depth--;
    }
    if (depth === 0 && /[\s>+~]/.test(ch)) {
      if (cur !== "") {
        out.push(cur);
      }
      cur = "";
    } else {
      cur += ch;
    }
  }
  if (cur !== "") {
    out.push(cur);
  }
  return out;
}

/** The compound without its `:not()` and `:has()` arguments, which filter the elements it matches but name none. */
function naming(compound: string): string {
  let out = "";
  for (let i = 0; i < compound.length; i++) {
    const m = /^:(?:not|has)\(/.exec(compound.slice(i));
    if (m === null) {
      out += compound[i] ?? "";
      continue;
    }
    let depth = 0;
    let j = i + m[0].length - 1;
    for (; j < compound.length; j++) {
      if (compound[j] === "(") {
        depth++;
      } else if (compound[j] === ")" && --depth === 0) {
        break;
      }
    }
    i = j;
  }
  return out;
}

function broadHasSubjects(css: string): string[] {
  return selectors(css).filter((member) => {
    const parts = compounds(member);
    const subject = parts.at(-1) ?? "";
    const ancestorHas = parts.slice(0, -1).some((c) => c.includes(":has("));
    return ancestorHas && !/[.#[]/.test(naming(subject));
  });
}

describe("non-subject :has() rules", () => {
  it("finds the shape it rules out, nested and in a list", () => {
    const probe = `.a:has(> .b) > svg { x: 1 } .c { &:has(.d) > a::before { x: 1 } } .e:has(.f) > .g, .h:has(+ li), .i:has(.j) > :is(.k, .l), .m:has(.n) > :not(.o) { x: 1 }`;
    expect(broadHasSubjects(probe)).toEqual([
      ".a:has(> .b) > svg",
      ".c:has(.d) > a::before",
      ".m:has(.n) > :not(.o)",
    ]);
  });

  it("marotte's sheets key no ancestor :has() on a bare-type subject", () => {
    const sheets = manifestSheets();
    // A floor, so a manifest read that came back empty cannot pass vacuously.
    expect(sheets.length).toBeGreaterThan(30);
    const found = sheets.flatMap((s) => broadHasSubjects(s.css).map((m) => `${s.name}: ${m}`));
    expect(found).toEqual([]);
  });
});
