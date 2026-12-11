// In the measured Chromium build, a transcript text update triggered broad SVG invalidation through the old spinner
// rule, an ancestor `:has()` whose subject compound was a bare type (`> svg`).
// State the condition as an attribute or a class the script sets, or key the subject on its own class.
// @cplieger/ui's sheet is read too: it ships in the same bundle, so its rules invalidate marotte's transcript.
import { describe, it, expect } from "vitest";

import { selectorMembers, shippedSheets } from "./__test-helpers__/css-rules.js";

/** Every style rule's selector members, parsed by the browser, nesting resolved against the parent rule's members. */
function selectors(css: string): string[] {
  const sheet = new CSSStyleSheet();
  sheet.replaceSync(css);
  const out: string[] = [];
  const walk = (list: CSSRuleList, parents: readonly string[]): void => {
    for (const rule of list) {
      // A `CSSStyleRule` carries nested `cssRules` but is not a `CSSGroupingRule` (Chromium 152).
      if (rule instanceof CSSGroupingRule && !(rule instanceof CSSStyleRule)) {
        walk(rule.cssRules, parents);
        continue;
      }
      if (!(rule instanceof CSSStyleRule)) {
        continue;
      }
      const own = selectorMembers(rule.selectorText).flatMap((m) =>
        parents.length === 0
          ? [m]
          : parents.map((p) => (m.includes("&") ? m.replaceAll("&", p) : `${p} ${m}`)),
      );
      out.push(...own);
      walk(rule.cssRules, own);
    }
  };
  walk(sheet.cssRules, []);
  return out;
}

/** The selector with each attribute selector reduced to `[a]`, so a value's text reads as no selector syntax. */
function maskAttributes(selector: string): string {
  let out = "";
  for (let i = 0; i < selector.length; i++) {
    if (selector[i] !== "[") {
      out += selector[i] ?? "";
      continue;
    }
    let quote = "";
    for (i++; i < selector.length; i++) {
      const ch = selector[i];
      if (ch === "\\") {
        i++;
      } else if (quote !== "") {
        quote = ch === quote ? "" : quote;
      } else if (ch === '"' || ch === "'") {
        quote = ch;
      } else if (ch === "]") {
        break;
      }
    }
    out += "[a]";
  }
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

/**
 * The compound split into what it names itself and the arguments of its `:is()` and `:where()`. `:not()` and `:has()`
 * arguments are dropped: they filter the elements the compound matches but name none.
 */
function naming(compound: string): { own: string; groups: string[] } {
  let own = "";
  const groups: string[] = [];
  for (let i = 0; i < compound.length; i++) {
    const m = /^:(not|has|is|where)\(/.exec(compound.slice(i));
    if (m === null) {
      own += compound[i] ?? "";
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
    if (m[1] === "is" || m[1] === "where") {
      groups.push(compound.slice(i + m[0].length, j));
    }
    i = j;
  }
  return { own, groups };
}

/**
 * Whether the member keys an ancestor `:has()`, its own or `hasAbove` from an enclosing selector, on a subject that
 * names no class, id or attribute. Each `:is()` and `:where()` in the subject must hold one alternative that does.
 */
function broad(member: string, hasAbove: boolean): boolean {
  const parts = compounds(member);
  const has = hasAbove || parts.slice(0, -1).some((c) => c.includes(":has("));
  const { own, groups } = naming(parts.at(-1) ?? "");
  if (/[.#[]/.test(own)) {
    return false;
  }
  return groups.length === 0
    ? has
    : groups.every((g) => selectorMembers(g).some((alt) => broad(alt, has)));
}

function broadHasSubjects(css: string): string[] {
  return selectors(css).filter((member) => broad(maskAttributes(member), false));
}

const UI = "../node_modules/@cplieger/ui/css/system.css";

// Each member's cost: the scroll hold's read p50 after a text write with every rule, minus the same with the member
// dropped, two runs of eight interleaved pairs (chat-long x10, Chromium desktop, @cplieger/ui 1.3.0-dev.90).
// Dropping nothing reads +0.25 and +0.75 ms, the noise; dropping these six and `.effort-row:has(> .effort-track)`
// together -0.55 and -0.25 ms. A new or changed member is measured the same way before it joins.
const MEASURED_CHEAP = [
  `${UI}: .cp-choice:has(> :disabled) small`, // -0.1, +0.2 ms
  `${UI}: .cp-choice:has(> :disabled) > .cp-choice-field > label`, // +0.25, +0.75 ms
  `${UI}: .cp-table tbody tr:has(:focus-visible) > :is(td, th)`, // -0.65, +0.35 ms
  `${UI}: .cp-table tr:has(> td[data-col="select"] input:checked) > :is(td, th)`, // -0.5, -0.1 ms
  `${UI}: .cp-table tbody tr[data-cp-row-action]:has(:where([data-cp-stretch]):hover) > :is(td, th)`, // -0.3, -0.1 ms
  `${UI}: .cp-list-detail tr:has([aria-current="true"]) > :is(td, th)`, // -0.8, +0.3 ms
];

describe("non-subject :has() rules", () => {
  it("finds the shape it rules out, nested and in a list", () => {
    const probe = `.a:has(> .b) > svg { x: 1 } .c { &:has(.d) > a::before { x: 1 } } .e:has(.f) > .g, .h:has(+ li), .i:has(.j) > :is(.k, .l), .m:has(.n) > :not(.o) { x: 1 }`;
    expect(broadHasSubjects(probe)).toEqual([
      ".a:has(> .b) > svg",
      ".c:has(.d) > a::before",
      ".m:has(.n) > :not(.o)",
    ]);
  });

  it("checks each :is() and :where() alternative's subject", () => {
    const probe = `.a:has(.f) > :is(svg, .icon), :where(.b:has(.f) > svg), .c:has(.f) > :is(.icon, .badge), :where(.d:has(.f) > svg).e { x: 1 }`;
    expect(broadHasSubjects(probe)).toEqual([
      ".a:has(.f) > :is(svg, .icon)",
      ":where(.b:has(.f) > svg)",
    ]);
  });

  it("reads past quoted text and attribute values", () => {
    const probe = `.p::before { content: "{" } [aria-busy="true"]:has(> .spinner-on-busy) > svg { x: 1 } [data-example=":has(x)"] > svg { x: 1 }`;
    expect(broadHasSubjects(probe)).toEqual(['[aria-busy="true"]:has(> .spinner-on-busy) > svg']);
  });

  it("the shipped sheets key no ancestor :has() on a bare-type subject but the measured-cheap ones", () => {
    const sheets = shippedSheets();
    // A floor, so a manifest read that came back empty cannot pass vacuously.
    expect(sheets.length).toBeGreaterThan(30);
    const found = sheets.flatMap((s) => broadHasSubjects(s.css).map((m) => `${s.name}: ${m}`));
    expect(found).toEqual(MEASURED_CHEAP);
  });
});
