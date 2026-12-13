import { describe, it, expect, beforeAll, afterAll, afterEach } from "vitest";

import { mountShellCSS } from "./__test-helpers__/shell-socket.js";

// An animation that runs for as long as its host shows animates only properties the compositor
// runs, so it costs the page's main thread no style, paint or commit per frame (about 4% of a
// core per ring that animates a custom property).

/** Properties a browser animates off the main thread. */
const COMPOSITED = new Set(["transform", "rotate", "scale", "translate", "opacity"]);

/** Keyframe declarations that time a keyframe rather than animate a property. */
const KEYFRAME_TIMING = new Set(["animation-timing-function", "animation-composition"]);

/** Words an `animation` shorthand reads as another longhand's value, never as a name. */
const NOT_A_NAME = new Set([
  "none",
  "infinite",
  "linear",
  "ease",
  "ease-in",
  "ease-out",
  "ease-in-out",
  "step-start",
  "step-end",
  "normal",
  "reverse",
  "alternate",
  "alternate-reverse",
  "forwards",
  "backwards",
  "both",
  "running",
  "paused",
  "auto",
  "initial",
  "inherit",
  "unset",
  "revert",
  "revert-layer",
]);

/** More readings than this of one value means the walk cannot see what the value resolves to. */
const MAX_READINGS = 4096;

interface Played {
  /** The rule's selector, or the declaration as the source writes it. */
  where: string;
  name: string;
  infinite: boolean;
}

interface Walk {
  played: Played[];
  /** Each `@keyframes` name's animated properties, over every definition of the name. */
  keyframes: Map<string, Set<string>>;
  /** Rules whose animation the walk cannot read, each with why. */
  unread: string[];
}

function rulesOf(list: CSSRuleList): CSSRule[] {
  const out: CSSRule[] = [];
  for (const r of list) {
    out.push(r);
    if (!(r instanceof CSSKeyframesRule) && "cssRules" in r) {
      out.push(...rulesOf((r as CSSGroupingRule).cssRules));
    }
  }
  return out;
}

/** `text` split at its top-level occurrences of `sep` (a comma, or any whitespace). */
function splitTop(text: string, sep: "," | " "): string[] {
  const out: string[] = [];
  let depth = 0;
  let cur = "";
  for (const ch of text) {
    if (ch === "(") {
      depth++;
    }
    if (ch === ")") {
      depth--;
    }
    const cut = depth === 0 && (sep === "," ? ch === "," : /\s/.test(ch));
    if (cut) {
      if (cur.trim() !== "") {
        out.push(cur.trim());
      }
      cur = "";
    } else {
      cur += ch;
    }
  }
  if (cur.trim() !== "") {
    out.push(cur.trim());
  }
  return out;
}

/** Every text `value` can compute to, each `var()` replaced by each value its property is
 *  declared with anywhere in the walked sheets, or by its fallback: the walk cannot know which
 *  declaration matches a host, so any reading that makes an animation infinite counts. */
function readings(value: string, custom: Map<string, Set<string>>, depth = 0): string[] | null {
  const at = value.indexOf("var(");
  if (at < 0) {
    return [value];
  }
  if (depth > 16) {
    return null;
  }
  let end = at + 4;
  for (let open = 1; open > 0 && end < value.length; end++) {
    if (value[end] === "(") {
      open++;
    }
    if (value[end] === ")") {
      open--;
    }
  }
  const [prop = "", ...fallback] = splitTop(value.slice(at + 4, end - 1), ",");
  const candidates = new Set(custom.get(prop.trim()));
  if (fallback.length > 0) {
    candidates.add(fallback.join(","));
  }
  // A property no sheet declares may be set inline by script, so the rest of the value still counts.
  if (candidates.size === 0) {
    candidates.add("");
  }
  const out = new Set<string>();
  for (const c of candidates) {
    const rest = readings(value.slice(0, at) + c + value.slice(end), custom, depth + 1);
    if (rest === null) {
      return null;
    }
    for (const r of rest) {
      out.add(r);
    }
    if (out.size > MAX_READINGS) {
      return null;
    }
  }
  return [...out];
}

/** Whether one iteration count runs without end. CSS keywords are ASCII case-insensitive. */
function isInfinite(count: string): boolean {
  const c = count.replace(/\s/g, "").toLowerCase();
  return c === "infinite" || c === "calc(infinity)";
}

function unquote(name: string): string {
  return name.replace(/^["']|["']$/g, "");
}

/** The animation one shorthand layer names (null for none), and whether it runs without end. */
function readLayer(layer: string): { name: string | null; infinite: boolean } {
  const tokens = splitTop(layer, " ");
  const name = tokens.find(
    (t) => !NOT_A_NAME.has(t.toLowerCase()) && !t.includes("(") && !/^[-+]?[\d.]/.test(t),
  );
  return { name: name === undefined ? null : unquote(name), infinite: tokens.some(isInfinite) };
}

/** Each `animation` shorthand declared in a sheet's source. A rule that sets a longhand beside a
 *  `var()` shorthand keeps neither in the CSSOM (each longhand reads as ""), so the source is the
 *  one place its value survives. */
function shorthandsIn(source: string): string[] {
  const text = source.replace(/\/\*[\s\S]*?\*\//g, "");
  return [...text.matchAll(/(?<![-\w])animation\s*:([^;{}]*)/g)].map((m) => (m[1] ?? "").trim());
}

/** Walk every rule of `sheets` (grouping and nested rules included) and their source for the
 *  animations they play, and the CSSOM for the properties each `@keyframes` animates. */
function walk(sheets: readonly HTMLStyleElement[]): Walk {
  const rules = sheets.flatMap((s) => rulesOf(s.sheet!.cssRules));
  // Declarations after a nested rule form a CSSNestedDeclarations rule, which is no CSSStyleRule.
  const styles = rules.flatMap((r) => {
    const style = (r as { style?: unknown }).style;
    if (!(style instanceof CSSStyleDeclaration)) {
      return [];
    }
    const owner = r instanceof CSSStyleRule ? r : r.parentRule;
    return [
      { style, selectorText: owner instanceof CSSStyleRule ? owner.selectorText : r.cssText },
    ];
  });

  const custom = new Map<string, Set<string>>();
  for (const r of styles) {
    for (let i = 0; i < r.style.length; i++) {
      const p = r.style.item(i);
      if (p.startsWith("--")) {
        const values = custom.get(p) ?? new Set<string>();
        values.add(r.style.getPropertyValue(p).trim());
        custom.set(p, values);
      }
    }
  }

  const keyframes = new Map<string, Set<string>>();
  for (const r of rules) {
    if (r instanceof CSSKeyframesRule) {
      const props = keyframes.get(r.name) ?? new Set<string>();
      for (const f of r.cssRules) {
        const style = (f as CSSKeyframeRule).style;
        for (let i = 0; i < style.length; i++) {
          if (!KEYFRAME_TIMING.has(style.item(i))) {
            props.add(style.item(i));
          }
        }
      }
      keyframes.set(r.name, props);
    }
  }

  const played: Played[] = [];
  const unread: string[] = [];
  const play = (where: string, shorthand: string): void => {
    const all = readings(shorthand, custom);
    if (all === null) {
      unread.push(`${where}: animation: ${shorthand} has too many readings`);
      return;
    }
    for (const reading of all) {
      for (const layer of splitTop(reading, ",")) {
        const { name, infinite } = readLayer(layer);
        if (name !== null) {
          played.push({ where, name, infinite });
        }
      }
    }
  };
  for (const sheet of sheets) {
    for (const shorthand of shorthandsIn(sheet.textContent)) {
      play(`animation: ${shorthand}`, shorthand);
    }
  }
  for (const r of styles) {
    const s = r.style;
    const shorthand = s.getPropertyValue("animation").trim();
    const nameLonghand = s.getPropertyValue("animation-name").trim();
    const countLonghand = s.getPropertyValue("animation-iteration-count").trim();
    if (shorthand !== "") {
      // Read again from the CSSOM: a longhand after it (an infinite count) is folded in here.
      play(r.selectorText, shorthand);
    } else if (nameLonghand !== "") {
      const nameReadings = readings(nameLonghand, custom);
      const countReadings = readings(countLonghand, custom);
      if (nameReadings === null) {
        unread.push(`${r.selectorText}: animation-name: ${nameLonghand} has too many readings`);
        continue;
      }
      if (nameReadings.includes("")) {
        unread.push(`${r.selectorText}: animation-name: ${nameLonghand} has no name it can read`);
        continue;
      }
      if (countReadings === null) {
        unread.push(
          `${r.selectorText}: animation-iteration-count: ${countLonghand} has too many readings`,
        );
        continue;
      }
      for (const nameReading of nameReadings) {
        for (const countReading of countReadings) {
          const counts = splitTop(countReading, ",");
          splitTop(nameReading, ",").forEach((name, i) => {
            if (name.toLowerCase() !== "none") {
              // With no count here, another rule matching the host may set an infinite one.
              const infinite = counts.length === 0 || isInfinite(counts[i % counts.length] ?? "");
              played.push({ where: r.selectorText, name: unquote(name), infinite });
            }
          });
        }
      }
    } else if (countLonghand !== "") {
      const counts = readings(countLonghand, custom);
      if (counts === null) {
        unread.push(
          `${r.selectorText}: animation-iteration-count: ${countLonghand} has too many readings`,
        );
        continue;
      }
      // The name comes from another rule matching the same host, which a rule walk cannot pair.
      if (counts.some((c) => splitTop(c, ",").some(isInfinite))) {
        unread.push(
          `${r.selectorText}: an infinite animation-iteration-count with no name beside it`,
        );
      }
    }
  }
  return { played, keyframes, unread };
}

/** What a walk finds against the rule: each unread rule, and each infinite animation whose
 *  keyframes animate a property the compositor does not, with where it is played. */
function violations(w: Walk): string[] {
  const out = [...w.unread];
  const painters = new Map<string, Set<string>>();
  for (const p of w.played) {
    const props = p.infinite ? w.keyframes.get(p.name) : undefined;
    if (props !== undefined && [...props].some((k) => !COMPOSITED.has(k))) {
      painters.set(p.name, (painters.get(p.name) ?? new Set<string>()).add(p.where));
    }
  }
  for (const [name, wheres] of painters) {
    const painted = [...w.keyframes.get(name)!].filter((k) => !COMPOSITED.has(k));
    out.push(
      `${name} runs without end, animating ${painted.join(", ")}, in ${[...wheres].join(" | ")}`,
    );
  }
  return out;
}

let sheets: HTMLStyleElement[];
let host: HTMLDivElement;

beforeAll(() => {
  sheets = mountShellCSS();
  host = document.createElement("div");
  document.body.appendChild(host);
});

afterEach(() => {
  host.replaceChildren();
});

afterAll(() => {
  for (const s of sheets) {
    s.remove();
  }
  host.remove();
});

function frame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => {
      resolve();
    });
  });
}

/** A walk of the page's stylesheet as `cmd/bundle` ships it. */
function walkPage(): Walk {
  return walk(sheets);
}

describe("the page's stylesheet", () => {
  it("runs every infinite animation on the compositor", () => {
    expect(violations(walkPage())).toEqual([]);
  });

  it("is walked in every part the bundle ships", () => {
    const seen = (name: string, infinite: boolean): boolean =>
      walkPage().played.some((p) => p.name === name && p.infinite === infinite);
    expect(seen("cp-spin", false), "@cplieger/ui's sheet, through var(--cp-spin)").toBe(true);
    expect(seen("wt-blink-anim", true), "@cplieger/web-terminal-ui's sheet").toBe(true);
    expect(seen("vk-dot-beat", true), "marotte's sheet, through a var() shorthand").toBe(true);
  });
});

describe("the walk", () => {
  function walkCSS(css: string): string[] {
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      return violations(walk([style]));
    } finally {
      style.remove();
    }
  }

  const painted = "@keyframes t-paint { to { background-color: red; } }";

  it.each([
    ["a shorthand", ".a { animation: t-paint 1s infinite; }"],
    ["a var() shorthand", ".a { --d: 1s; animation: t-paint var(--d) linear infinite; }"],
    [
      "a property holding the whole value",
      ".a { --whole: t-paint 1s infinite; animation: var(--whole); }",
    ],
    ["a var() fallback", ".a { animation: var(--unset, t-paint 1s infinite); }"],
    ["longhands", ".a { animation-name: t-paint; animation-iteration-count: infinite; }"],
    ["a second layer", ".a { animation: t-fade 1s, t-paint 2s infinite; }"],
    ["a media rule", "@media (min-width: 1px) { .a { animation: t-paint 1s infinite; } }"],
    ["a nested rule", ".a { .b { animation: t-paint 1s infinite; } }"],
    [
      "a var() shorthand with a longhand after it",
      ".a { animation: t-paint var(--d) infinite; animation-delay: 1ms; }",
    ],
    [
      "an infinite count after a shorthand",
      ".a { animation: t-paint 1s; animation-iteration-count: infinite; }",
    ],
    [
      "declarations after a nested rule",
      ".a { .b { color: red; } animation: t-paint 1s infinite; }",
    ],
    [
      "a name-only longhand over another rule's infinite shorthand",
      ".a { animation: t-fade 1s infinite; } .a { animation-name: t-paint; }",
    ],
    [
      "a count longhand through var()",
      ".a { --n: infinite; animation-name: t-paint; animation-iteration-count: var(--n); }",
    ],
    [
      "a name longhand through var()",
      ".a { --nm: t-paint; animation-name: var(--nm); animation-iteration-count: infinite; }",
    ],
    [
      "an upper-case count in a var() shorthand with a longhand after it",
      ".a { animation: t-paint var(--d) INFINITE; animation-delay: 1ms; }",
    ],
    ["a calc(infinity) count", ".a { animation: t-paint 1s calc(infinity); }"],
    [
      "a calc(infinity) count longhand",
      ".a { animation-name: t-paint; animation-iteration-count: calc(infinity); }",
    ],
  ])("reports an infinite painted animation played by %s", (_how, rule) => {
    expect(walkCSS(`${painted} ${rule}`)).toEqual([
      expect.stringContaining("t-paint runs without end"),
    ]);
  });

  it("reports a custom property a keyframe animates", () => {
    const css =
      "@keyframes t-prop { to { --angle: 1turn; } } .a { animation: t-prop 1s infinite; }";
    expect(walkCSS(css)).toEqual([expect.stringContaining("--angle")]);
  });

  it("passes a finite painted animation and an infinite composited one", () => {
    const css = `${painted} @keyframes t-turn { to { transform: rotate(1turn); opacity: 0; animation-timing-function: linear; } }
      .a { animation: t-paint 1s 3; } .b { animation: t-turn 1s infinite; }`;
    expect(walkCSS(css)).toEqual([]);
  });

  it("reports an infinite count it cannot pair with a name", () => {
    expect(walkCSS(".a { animation-iteration-count: infinite; }")).toEqual([
      expect.stringContaining("no name beside it"),
    ]);
  });

  it("reports a name longhand through a property no sheet declares", () => {
    expect(walkCSS(".a { animation-name: var(--unset); }")).toEqual([
      expect.stringContaining("has no name it can read"),
    ]);
  });
});

/** Each ring a surface keeps spinning while its work runs, mounted as its module writes it. */
const RINGS: readonly (readonly [string, string])[] = [
  [
    "the exec tree's running step",
    `<div class="ev-page"><div class="ev-row" data-state="running" data-kind="step"><div class="ev-row-main"><span class="ev-state"><span class="spinner spinner-work" aria-hidden="true"></span></span></div></div></div>`,
  ],
  [
    "the run dock's running row",
    `<div class="ev-dock"><div class="ev-dock-row" data-state="running"><span class="ev-state"><span class="spinner spinner-work" aria-hidden="true"></span></span></div></div>`,
  ],
  [
    "the run card's running step",
    `<div class="run-card"><div class="run-body"><div class="run-steps"><div class="run-step" data-status="running"><div class="run-step-head"><span class="run-step-glyph"><span class="spinner spinner-work" aria-hidden="true"></span></span></div></div></div></div></div>`,
  ],
  ["a running tool card", `<span class="spinner tool-spinner"></span>`],
  ["a running subagent", `<span class="tool-icon subagent-icon spinner spinner-work"></span>`],
  [
    "a compacting steer",
    `<span class="steer-state-icon"><span class="spinner tool-spinner steer-spinner"></span></span>`,
  ],
  ["the page spinner", `<div class="spinner"></div>`],
  ["the small spinner", `<div class="spinner spinner-sm"></div>`],
  [
    "a busy button",
    `<button type="button" disabled aria-busy="true"><span class="spinner spinner-on-busy"></span>Save</button>`,
  ],
];

describe("a job pill's busy ring", () => {
  it("draws its arc in the pill's accent ink over the shared track", () => {
    host.innerHTML = `<button type="button" class="action-pill is-busy"><span class="spinner" aria-hidden="true"></span><span>Cancel</span></button><span class="spinner" aria-hidden="true"></span>`;
    const [ring, reference] = [...host.querySelectorAll(".spinner")];
    const ink = getComputedStyle(host.querySelector("button")!).color;
    const arc = getComputedStyle(ring!, "::before").backgroundImage;
    const ref = getComputedStyle(reference!, "::before").backgroundImage;
    const head = `conic-gradient(from -45deg, ${ink} 0deg, ${ink} 90deg, `;
    expect(arc.slice(0, head.length), "the arc").toBe(head);
    expect(arc.slice(head.length), "the track").toBe(ref.slice(ref.indexOf("90deg, ") + 7));
  });
});

describe("a spinning ring", () => {
  it.each(RINGS)("in %s animates only compositor properties", async (_name, markup) => {
    host.innerHTML = markup;
    // The run card is `content-visibility: auto`: its rings start once a frame has found it on screen.
    await frame();
    await frame();
    const spins = host
      .getAnimations({ subtree: true })
      .filter(
        (a): a is CSSAnimation =>
          a instanceof CSSAnimation &&
          a.animationName.startsWith("vk-spin") &&
          a.effect?.getTiming().iterations === Infinity,
      );
    expect(spins.length, "the ring spins").toBeGreaterThan(0);
    const keyframes = walkPage().keyframes;
    for (const spin of spins) {
      const props = keyframes.get(spin.animationName);
      expect(props, `@keyframes ${spin.animationName} is defined`).toBeDefined();
      const animated = [...props!].filter((k) => !COMPOSITED.has(k));
      expect(animated, `${spin.animationName} animates only compositor properties`).toEqual([]);
    }
  });
});
