// The composer's two rows are one band height on every pointer tier. Source half: the height is one derived value and
// no width query overrides it (a measurement cannot see the axis it was keyed on). Measurement half: the rows match
// at four (width, tier) combinations, wide-coarse being the one a width query cannot see.

import { describe, it, expect, beforeAll, afterAll, afterEach } from "vitest";
import { page } from "vitest/browser";
import indexHtml from "../static/index.html?raw";

import { buildAttachmentPill } from "./attachment-pill.js";
import { el } from "@cplieger/reactive";
import { ICON_QUEUE_UI, ICON_SEND, ICON_STEER } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { watchPillRow } from "./pill-row-fit.js";
import { BUTTON_BOX } from "./__test-helpers__/button-reference.js";
import {
  allRules,
  loadCSS,
  mountAppCSS,
  ruleContaining,
  selectorMembers,
} from "./__test-helpers__/css-rules.js";

/** The pill row's band on touch: the button box and the row's 4px inset above and below it. */
const COARSE_BAND = BUTTON_BOX.coarse + 2 * 4;

/** Sliced from the shipped page: the pill row's height is the sum of its real controls. */
function composerMarkup(): string {
  const open = indexHtml.indexOf('<form id="prompt-form"');
  expect(open, 'static/index.html has no <form id="prompt-form">').toBeGreaterThan(-1);
  const close = indexHtml.indexOf("</form>", open);
  expect(close, "the prompt form is not closed").toBeGreaterThan(open);
  return indexHtml.slice(open, close + "</form>".length);
}

/** Through the real builder: `#attachment-row` ships empty, and a hand-written chip would not carry the composer's `×`. */
function stageAttachments(): void {
  const row = document.getElementById("attachment-row");
  if (row === null) {
    throw new Error("the composer subtree did not mount");
  }
  row.classList.remove("hidden");
  for (const name of ["screenshot.png", "15-input.css"]) {
    row.appendChild(
      buildAttachmentPill(
        { path: `/workspace/${name}`, name },
        {
          onRemove: () => {
            /* the row only has to render */
          },
        },
      ),
    );
  }
}

/** Paren-balanced, because a declaration can be a `max()` over a token and `[^)]+` stops at the first inner `)`. */
function declaration(body: string, property: string): string | null {
  const at = body.indexOf(`${property}:`);
  if (at === -1) {
    return null;
  }
  let depth = 0;
  for (let i = at + property.length + 1; i < body.length; i += 1) {
    const ch = body[i];
    if (ch === "(") {
      depth += 1;
    } else if (ch === ")") {
      depth -= 1;
    } else if (ch === ";" && depth === 0) {
      return body.slice(at + property.length + 1, i).trim();
    }
  }
  return null;
}

/** A selector list's members; the run tab's composer shares the box's rules (`run-composer.ts`). */
function members(selector: string): string[] {
  return selector.split(",").map((sel) => sel.trim());
}

describe("the height's declarations, read from source", () => {
  const css = loadCSS("15-input.css");

  it("declares no control height of its own, so the box cannot drift from the toolbar's buttons", () => {
    const writers = allRules(css)
      .filter((r) => /--composer-ctl-h:/.test(r.body))
      .map((r) => r.selector);
    expect(writers).toEqual([]);
    expect(css).not.toMatch(/var\(--composer-ctl-h/);
  });

  it("derives the textarea's resting band from that height and the row's own inset", () => {
    const input = ruleContaining(css, '[id="prompt-input"]', "top");
    // The row's padding is `--pill-inset`; each `--btn-h` control is its own target, so it pays no reach.
    expect(input.body).toMatch(
      /--composer-rest-h:\s*calc\(var\(--btn-h\)\s*\+\s*2\s*\*\s*var\(--pill-inset\)\)/,
    );
  });

  it("gives the two controls the toolbar's height instead of a literal", () => {
    for (const selector of [".pill", ".send-btn"]) {
      const rule = ruleContaining(css, selector, "top");
      // Cut at the first nested block: both rules carry a nested `& svg` glyph sizing.
      const brace = rule.body.indexOf("{");
      const own = brace === -1 ? rule.body : rule.body.slice(0, brace);
      // Either spelling (`height` on `.pill`, `block-size` on `.send-btn`). Only the block axis is shared.
      expect(own, `${selector} reads the shared height`).toMatch(
        /(?:block-size|height):\s*var\(--btn-h\)/,
      );
      // A literal here is what let the row disagree with the textarea above it.
      expect(own, `${selector} declares no literal height`).not.toMatch(/(^|[^-])height:\s*\d/);
    }
  });

  it("takes Send's square from the toolbar's token, so it cannot drift from the height", () => {
    // Where its word is hidden Send is the toolbar's square; with the word, the box grows from that minimum.
    const rule = ruleContaining(css, ".send-btn", "top");
    const brace = rule.body.indexOf("{");
    const own = brace === -1 ? rule.body : rule.body.slice(0, brace);
    expect(own).toMatch(/block-size:\s*var\(--btn-h\)/);
    expect(own).toMatch(/min-inline-size:\s*var\(--btn-h\)/);
    expect(own, "no literal inline size").not.toMatch(/(^|[^-])inline-size:\s*\d/);
    expect(own, "Send pads like the pill beside it").toMatch(
      /padding-inline:\s*var\(--pill-pad-inline\)/,
    );
    const pill = ruleContaining(css, ".pill", "top");
    expect(pill.body, ".pill spends the same tokens").toMatch(
      /padding:\s*0\s+var\(--pill-pad-inline\)/,
    );
    expect(pill.body).toMatch(/min-inline-size:\s*var\(--btn-h\)/);
    // No rule may re-pad either with a literal: a phone override on `.pill` alone made Send 32 wide beside a 46px sibling.
    const rePadders = allRules(css)
      .filter((r) =>
        r.selector
          .split(",")
          .map((sel) => sel.trim())
          .some((sel) => sel === ".pill" || sel === ".send-btn"),
      )
      .filter((r) => /padding(-inline)?:[^;]*var\(--sp-/.test(r.body))
      .map((r) => r.selector);
    expect(rePadders, "no rule re-pads either control off a spacing token").toEqual([]);
  });

  it("lets no rule override the resting band, least of all a width query", () => {
    // The tier is the pointer, not the width (01-tokens.css): a width-keyed override missed wide coarse viewports.
    const writers = allRules(css)
      .filter((r) => /--composer-rest-h:/.test(r.body))
      .map((r) => r.selector);
    expect(writers.map(members)).toEqual([
      ['[id="prompt-input"]', '[id="run-composer-input"]', '[id="subagent-composer-input"]'],
    ]);
  });
});

describe("the composer, measured at real viewport sizes", () => {
  // Sits last and restores the entry size, read off the frame (`page.viewport` has no getter).
  let entry: { readonly width: number; readonly height: number } | null = null;
  let styleEl: HTMLStyleElement | null = null;

  beforeAll(() => {
    entry = { width: window.innerWidth, height: window.innerHeight };
    styleEl = mountAppCSS();
  });

  /** The row's fit, as app.ts installs it. */
  let unwatch: (() => void) | undefined;

  /** The fit answers a row change from its MutationObserver, a microtask after the change. */
  async function fitted(): Promise<void> {
    await Promise.resolve();
  }

  afterEach(() => {
    unwatch?.();
    unwatch = undefined;
    document.body.innerHTML = "";
    document.documentElement.removeAttribute("data-pointer");
  });

  afterAll(async () => {
    styleEl?.remove();
    if (entry !== null) {
      await page.viewport(entry.width, entry.height);
    }
  });

  /**
   * `band` is the pill row minus its `border-block-start`, the boundary between the rows. The resize is asserted, or a
   * stuck viewport makes every case vacuous.
   */
  async function bandsAt(
    width: number,
    height: number,
    pointer: "coarse" | "fine" | null,
  ): Promise<{ textarea: number; band: number; row: number; control: number }> {
    await page.viewport(width, height);
    expect([window.innerWidth, window.innerHeight], "viewport actually resized").toEqual([
      width,
      height,
    ]);
    if (pointer === null) {
      document.documentElement.removeAttribute("data-pointer");
    } else {
      document.documentElement.setAttribute("data-pointer", pointer);
    }
    document.body.innerHTML = composerMarkup();
    const input = document.getElementById("prompt-input");
    const pills = document.querySelector<HTMLElement>(".prompt-pills");
    const pill = document.getElementById("chat-options-btn");
    if (input === null || pills === null || pill === null) {
      throw new Error("the composer subtree did not mount");
    }
    unwatch?.();
    unwatch = watchPillRow(pills);
    const row = pills.getBoundingClientRect().height;
    const divider = Number.parseFloat(getComputedStyle(pills).borderTopWidth);
    return {
      textarea: input.getBoundingClientRect().height,
      band: row - divider,
      row,
      control: pill.getBoundingClientRect().height,
    };
  }

  it("spaces every pair of neighbouring controls by one gap, whatever the tier", async () => {
    // Touch spaces the whole row or none of it: an icon-only pill with its own lead sat apart from the pill before it.
    // On a phone Send's distance is the gap plus the spacer's own width: the spacer takes no gap of its own.
    for (const [w, h, tier] of [
      [1024, 768, "coarse"],
      [820, 1180, "coarse"],
      [390, 844, "coarse"],
      [1440, 900, "fine"],
      [390, 844, "fine"],
    ] as const) {
      await bandsAt(w, h, tier);
      document.getElementById("task-list-pill")?.classList.remove("hidden");
      document.getElementById("profile-pill")?.classList.remove("hidden");
      const model = document.getElementById("ctx-model-pill");
      if (model !== null) {
        model.textContent = "model-alpha-4.5-thinking";
      }
      const census = [
        ...document.querySelectorAll<HTMLElement>(".prompt-pills > .pill-slot > .pill"),
      ];
      expect(census.map((p) => p.id)).toEqual([
        "context-indicator",
        "switch-model-btn",
        "profile-pill",
        "role-pill",
        "bot-pill",
        "chat-options-btn",
        "task-list-pill",
      ]);
      // A Bot's chat draws the Bot pill in the mode pill's place, so each row is measured as each chat shows it.
      for (const bot of [false, true]) {
        document.getElementById("role-pill")?.classList.toggle("hidden", bot);
        const botPill = document.getElementById("bot-pill")!;
        botPill.classList.toggle("hidden", !bot);
        botPill.textContent = bot ? "Every 2 hours" : "";
        await new Promise(requestAnimationFrame);
        rowGaps(w, bot);
      }
    }
  });

  function rowGaps(w: number, bot: boolean): void {
    const at = `${String(w)} ${bot ? "a Bot" : "a chat"}`;
    const pills = [
      ...document.querySelectorAll<HTMLElement>(".prompt-pills > .pill-slot > .pill:not(.hidden)"),
    ];
    expect(
      pills.map((p) => p.id),
      at,
    ).toEqual([
      "context-indicator",
      "switch-model-btn",
      "profile-pill",
      bot ? "bot-pill" : "role-pill",
      "chat-options-btn",
      "task-list-pill",
    ]);
    const gaps = pills
      .slice(1)
      .map((p, i) => p.getBoundingClientRect().left - pills[i]!.getBoundingClientRect().right);
    const first = gaps[0]!;
    expect(first, `${at}: the row has a gap`).toBeGreaterThan(0);
    for (const [i, g] of gaps.entries()) {
      expect(g, `${at}: the gap before ${pills[i + 1]!.id}`).toBeCloseTo(first, 1);
    }
    if (w === 390) {
      const send = document.getElementById("send-btn");
      if (send === null) {
        throw new Error("the composer subtree did not mount");
      }
      const spacer = document.querySelector(".pill-spacer")!.getBoundingClientRect().width;
      const last = pills.at(-1)!.getBoundingClientRect().right;
      expect(send.getBoundingClientRect().left - last, `${at}: the gap before Send`).toBeCloseTo(
        first + spacer,
        1,
      );
    }
  }

  it("matches the two rows on a touch DESKTOP, which is the case a width query cannot reach", async () => {
    // Wide coarse: a width query cannot see the tier, so the textarea could sit over a taller pill row.
    const { textarea, band, control } = await bandsAt(1440, 900, "coarse");
    expect(control, "the toolbar's box, its own 44px target").toBe(BUTTON_BOX.coarse);
    expect(textarea).toBe(COARSE_BAND);
    expect(band).toBe(COARSE_BAND);
  });

  it("matches them on a mouse desktop, at the toolbar's button size", async () => {
    const { textarea, band, control } = await bandsAt(1440, 900, "fine");
    expect(control).toBe(36);
    expect(textarea).toBe(44);
    expect(band).toBe(44);
  });

  it("matches them on a phone", async () => {
    const { textarea, band } = await bandsAt(390, 844, "coarse");
    expect(textarea).toBe(COARSE_BAND);
    expect(band).toBe(COARSE_BAND);
  });

  it("holds every control's TARGET at the hit floor, and lets none reach the textarea", async () => {
    // A hit test, not a style read: the 44px target and the no-overhang rule are properties of what `elementFromPoint`
    // answers, and a source assertion that looked right is how the earlier defect survived. The row is at its fullest:
    // mid-turn, with both halves of the send pill beside Cancel.
    await bandsAt(390, 844, "coarse");
    withSplitPill();
    const row = document.querySelector<HTMLElement>(".prompt-pills");
    const input = document.getElementById("prompt-input");
    if (row === null || input === null) {
      throw new Error("the composer subtree did not mount");
    }
    const root = getComputedStyle(document.documentElement);
    // Authored in `rem`, so resolved against the root size rather than restated.
    const floor =
      Number.parseFloat(root.getPropertyValue("--hit-floor")) * Number.parseFloat(root.fontSize);
    expect(floor, "the coarse floor, in px").toBe(44);

    // A control the row's ladder gives way (the context pill beside both halves) holds no target to measure.
    const controls = [...row.querySelectorAll<HTMLElement>(".pill:not(.hidden), .send-btn")].filter(
      (el) => el.getClientRects().length > 0,
    );
    expect(controls.length, "the row renders its controls").toBeGreaterThan(3);

    const owns = (el: Element, x: number, y: number): boolean => {
      const hit = document.elementFromPoint(x, y);
      return hit === el || (hit !== null && el.contains(hit));
    };
    const inputBottom = input.getBoundingClientRect().bottom;
    const short: string[] = [];
    const theft: string[] = [];
    for (const el of controls) {
      const r = el.getBoundingClientRect();
      const cx = r.left + r.width / 2;
      const cy = r.top + r.height / 2;
      let up = 0;
      let down = 0;
      for (let t = 0.25; t < 60; t += 0.25) {
        if (!owns(el, cx, cy - t)) {
          break;
        }
        up = t;
      }
      for (let t = 0.25; t < 60; t += 0.25) {
        if (!owns(el, cx, cy + t)) {
          break;
        }
        down = t;
      }
      const name = el.id === "" ? el.className : el.id;
      // The scan resolves the boundary to a quarter pixel.
      if (up + down + 0.25 < floor - 0.5) {
        short.push(`${name} target ${String(up + down)}px tall`);
      }
      // The row's own padding pays for the expander's upward reach.
      if (cy - up < inputBottom) {
        theft.push(`${name} reaches ${String(inputBottom - (cy - up))}px into the textarea`);
      }
    }
    expect(short, "every control clears the coarse floor by hit test").toEqual([]);
    expect(theft, "no target overhangs into #prompt-input's box").toEqual([]);
  });

  /** `static/index.html` ships Send empty (`prompt-input.ts` fills it at boot), so the production glyph is driven here. */
  function withSendGlyph(): HTMLElement {
    const send = document.getElementById("send-btn");
    if (send === null) {
      throw new Error("the composer subtree did not mount");
    }
    send.replaceChildren(iconEl(ICON_SEND));
    return send;
  }

  function withMidTurnSend(): { midTurn: HTMLElement; cancel: HTMLElement } {
    const cancel = withSendGlyph();
    const midTurn = document.getElementById("midturn-send-btn");
    if (midTurn === null) {
      throw new Error("the composer subtree did not mount");
    }
    midTurn.replaceChildren(iconEl(ICON_SEND));
    midTurn.hidden = false;
    midTurn.parentElement?.removeAttribute("hidden");
    return { midTurn, cancel };
  }

  it("fits the mid-turn Send beside Cancel at phone widths, with Cancel keeping its corner", async () => {
    // The row does not wrap, so a control that does not fit would overflow the box. The worst case carries the task-list
    // pill and a model name long enough to need its ellipsis.
    for (const [w, h, tier] of [
      [320, 568, "coarse"],
      [360, 740, "coarse"],
      [390, 844, "coarse"],
      [1440, 900, "fine"],
    ] as const) {
      await bandsAt(w, h, tier);
      document.getElementById("task-list-pill")?.classList.remove("hidden");
      document.getElementById("profile-pill")?.classList.remove("hidden");
      const model = document.getElementById("ctx-model-pill");
      if (model !== null) {
        model.textContent = "model-alpha-4.5-thinking";
      }
      const row = document.querySelector<HTMLElement>(".prompt-pills");
      if (row === null) {
        throw new Error("the composer subtree did not mount");
      }
      const at = `${String(w)}x${String(h)} ${tier}`;
      const before = row.getBoundingClientRect().height;
      const { midTurn, cancel } = withMidTurnSend();
      await fitted();
      const m = midTurn.getBoundingClientRect();
      const c = cancel.getBoundingClientRect();
      const r = row.getBoundingClientRect();
      expect(row.scrollWidth, `${at}: nothing overflows the row`).toBeLessThanOrEqual(
        row.clientWidth,
      );
      expect(r.height, `${at}: the row keeps its height`).toBe(before);
      expect(m.right, `${at}: the second Send sits left of Cancel`).toBeLessThanOrEqual(c.left);
      expect(c.right, `${at}: Cancel keeps the row's end`).toBeCloseTo(
        r.right - Number.parseFloat(getComputedStyle(row).paddingRight),
        0,
      );
      expect(m.height, `${at}: one control height`).toBe(c.height);
      expect(m.width, `${at}: the same box as Cancel`).toBeCloseTo(c.width, 1);
    }
  });

  it("spaces the mid-turn Send from Cancel as far apart as the pills read, with targets that still meet", async () => {
    // A pill's border is a hairline in the row's own tone, so the eye measures the left group fill to fill; Send and
    // Cancel draw theirs in their hue, so the eye measures border to border. Equal row gaps read as touching there.
    const px = (v: string): number => Number.parseFloat(v);
    for (const [w, h, tier] of [
      [390, 844, "coarse"],
      [1440, 900, "coarse"],
      [390, 844, "fine"],
      [1440, 900, "fine"],
    ] as const) {
      await bandsAt(w, h, tier);
      const at = `${String(w)}x${String(h)} ${tier}`;
      const { midTurn, cancel } = withMidTurnSend();
      await fitted();
      const role = document.getElementById("role-pill");
      const options = document.getElementById("chat-options-btn");
      if (role === null || options === null) {
        throw new Error("the composer subtree did not mount");
      }
      const left =
        options.getBoundingClientRect().left -
        role.getBoundingClientRect().right +
        px(getComputedStyle(role).borderRightWidth) +
        px(getComputedStyle(options).borderLeftWidth);
      const m = midTurn.getBoundingClientRect();
      const c = cancel.getBoundingClientRect();
      expect(left, `${at}: the pills read apart`).toBeGreaterThan(0);
      expect(c.left - m.right, `${at}: Send's edge to Cancel's, as the pills read`).toBeCloseTo(
        left,
        1,
      );
      // The expander's inset counts from the padding edge, inside the border.
      const mReach =
        m.right -
        px(getComputedStyle(midTurn).borderRightWidth) -
        px(getComputedStyle(midTurn, "::after").right);
      const cReach =
        c.left +
        px(getComputedStyle(cancel).borderLeftWidth) +
        px(getComputedStyle(cancel, "::after").left);
      expect(cReach - mReach, `${at}: the two targets meet without overlapping`).toBeCloseTo(0, 1);
    }
  });

  /** The split pill as prompt-input.ts paints it beside a steerable turn: the default half with its word and glyph,
   *  then the other action's glyph alone. */
  function withSplitPill(): {
    group: HTMLElement;
    main: HTMLElement;
    alt: HTMLElement;
    cancel: HTMLElement;
  } {
    const cancel = withSendGlyph();
    const group = document.getElementById("midturn-send");
    const main = document.getElementById("midturn-send-btn");
    const alt = document.getElementById("midturn-alt-btn");
    if (group === null || main === null || alt === null) {
      throw new Error("the composer subtree has no split pill");
    }
    main.replaceChildren(el("span", { className: "send-btn-label" }, "Steer"), iconEl(ICON_STEER));
    alt.replaceChildren(iconEl(ICON_QUEUE_UI));
    group.hidden = false;
    group.classList.add("send-split-both");
    main.hidden = false;
    alt.hidden = false;
    return { group, main, alt, cancel };
  }

  it("fits the split pill beside Cancel at every width, both halves one touch box under a coarse pointer", async () => {
    // From 390 up the worst case carries the task list; below, a phone's row holds it only by squeezing a neighbour.
    // The context pill never gives way.
    for (const [w, h, tier, tasks] of [
      [320, 568, "coarse", false],
      [360, 740, "coarse", false],
      [390, 844, "coarse", false],
      [430, 932, "coarse", true],
      [390, 844, "coarse", true],
      [820, 1180, "coarse", true],
      [1180, 820, "fine", true],
      [1440, 900, "fine", true],
    ] as const) {
      await bandsAt(w, h, tier);
      document.getElementById("task-list-pill")?.classList.toggle("hidden", !tasks);
      const model = document.getElementById("ctx-model-pill");
      if (model !== null) {
        model.textContent = "model-alpha-4.5-thinking";
      }
      const context = document.getElementById("context-label");
      const row = document.querySelector<HTMLElement>(".prompt-pills");
      if (row === null || context === null) {
        throw new Error("the composer subtree did not mount");
      }
      // Two digits, the widest a context share reaches before compaction.
      context.textContent = "79%";
      const at = `${String(w)}x${String(h)} ${tier}${tasks ? " tasks" : ""}`;
      const before = row.getBoundingClientRect().height;
      const { main, alt, cancel } = withSplitPill();
      await fitted();
      const gauge = document.getElementById("context-indicator");
      expect(gauge?.getClientRects().length, `${at}: the context pill stays`).toBeGreaterThan(0);
      const shown = [...row.querySelectorAll<HTMLElement>("button")].filter(
        (b) => b.getClientRects().length > 0,
      );
      for (let i = 1; i < shown.length; i += 1) {
        const prev = shown[i - 1]?.getBoundingClientRect();
        const next = shown[i]?.getBoundingClientRect();
        expect(
          (next?.left ?? 0) - (prev?.right ?? 0),
          `${at}: ${shown[i]?.id ?? ""} overlaps nothing`,
        ).toBeGreaterThanOrEqual(-0.5);
      }
      const m = main.getBoundingClientRect();
      const a = alt.getBoundingClientRect();
      const c = cancel.getBoundingClientRect();
      expect(row.scrollWidth, `${at}: nothing overflows the row`).toBeLessThanOrEqual(
        row.clientWidth,
      );
      expect(row.getBoundingClientRect().height, `${at}: the row keeps its height`).toBe(before);
      expect(a.left - m.right, `${at}: the halves touch, one shape`).toBeCloseTo(0, 1);
      expect(a.right, `${at}: the pill sits left of Cancel`).toBeLessThanOrEqual(c.left);
      expect([m.height, a.height], `${at}: one control height`).toEqual([c.height, c.height]);
      expect(a.width, `${at}: the icon half is Cancel's square`).toBeCloseTo(c.height, 1);
      const label = main.querySelector(".send-btn-label");
      if (label === null) {
        throw new Error("the main half has no word");
      }
      if (tier === "coarse") {
        // The touch tier is the rule that makes Return a new line (composer-touch.ts), so the word goes with it.
        expect(getComputedStyle(label).display, `${at}: the default half is its glyph alone`).toBe(
          "none",
        );
        expect(m.width, `${at}: the default half is a touch box`).toBeGreaterThanOrEqual(
          BUTTON_BOX.coarse,
        );
        expect(a.width, `${at}: the icon half is a touch box`).toBeGreaterThanOrEqual(
          BUTTON_BOX.coarse,
        );
      } else {
        expect(getComputedStyle(label).display, `${at}: the default half shows its word`).not.toBe(
          "none",
        );
        expect(m.width, `${at}: the word widens the default half`).toBeGreaterThan(a.width);
      }
    }
  });

  it("draws the split pill as one outline: rounded outer corners, square seam, a thin line between", async () => {
    const px = (v: string): number => Number.parseFloat(v);
    for (const tier of ["fine", "coarse"] as const) {
      await bandsAt(1440, 900, tier);
      const { main, alt, cancel } = withSplitPill();
      await fitted();
      const ms = getComputedStyle(main);
      const as = getComputedStyle(alt);
      const radius = getComputedStyle(cancel).borderTopRightRadius;
      expect(
        [ms.borderTopLeftRadius, ms.borderBottomLeftRadius],
        `${tier}: the pill's start corners`,
      ).toEqual([radius, radius]);
      expect(
        [as.borderTopRightRadius, as.borderBottomRightRadius],
        `${tier}: the pill's end corners`,
      ).toEqual([radius, radius]);
      expect(
        [px(ms.borderTopRightRadius), px(as.borderTopLeftRadius)],
        `${tier}: a square seam`,
      ).toEqual([0, 0]);
      const seam = px(ms.borderRightWidth) + px(as.borderLeftWidth);
      expect(seam, `${tier}: one thin line at the seam, not two borders`).toBeGreaterThan(0);
      expect(seam, `${tier}: one thin line at the seam, not two borders`).toBeLessThanOrEqual(1);
    }
  });

  it("sizes Send's glyph box with the same token as the control beside it", async () => {
    // Send swaps faces, so no per-path ink correction can live on it: every face takes `--icon-ui`.
    await bandsAt(390, 844, "coarse");
    withSendGlyph();
    const glyph = (id: string): DOMRect => {
      const svg = document.querySelector(`#${id} svg`);
      if (!(svg instanceof SVGGraphicsElement)) {
        throw new Error(`${id} has no glyph`);
      }
      return svg.getBoundingClientRect();
    };
    const send = glyph("send-btn");
    const sibling = glyph("chat-options-btn");
    expect(send.width).toBeCloseTo(sibling.width, 1);
    expect(send.height).toBeCloseTo(sibling.height, 1);
  });

  it("matches them on a wide viewport with no pointer tier resolved yet", async () => {
    // The no-JS fallback is width-gated, so a wide window keeps mouse sizing until `pointer-tier.ts` classifies it.
    const { textarea, band } = await bandsAt(1440, 900, null);
    expect(textarea).toBe(44);
    expect(band).toBe(44);
  });

  it("centres the composer on its own divider, which is what the match buys", async () => {
    // With equal bands, box top to text centre equals controls' centre to box bottom; counting the divider into the
    // textarea's band puts this half a pixel out.
    const boxOf = (): DOMRect => {
      const box = document.getElementById("prompt-box");
      if (box === null) {
        throw new Error("no prompt box");
      }
      return box.getBoundingClientRect();
    };
    for (const tier of ["fine", "coarse"] as const) {
      await bandsAt(1440, 900, tier);
      const box = boxOf();
      const input = document.getElementById("prompt-input");
      const pill = document.getElementById("chat-options-btn");
      if (input === null || pill === null) {
        throw new Error("the composer subtree did not mount");
      }
      const cs = getComputedStyle(input);
      const textCentre =
        input.getBoundingClientRect().y +
        Number.parseFloat(cs.paddingTop) +
        Number.parseFloat(cs.lineHeight) / 2;
      const pillRect = pill.getBoundingClientRect();
      expect(textCentre - box.y, `${tier}: text centre from the top edge`).toBeCloseTo(
        box.y + box.height - (pillRect.y + pillRect.height / 2),
        1,
      );
    }
  });
});

// The staged-attachment chip is the box's third row. Its height came from its `<button>` children, so the hit floor
// put the 44px target into the painted box (50.78px around a 15px label); the same two halves apply.

describe("the attachment chip's declarations, read from source", () => {
  const css = loadCSS("15-input.css");

  it("gives the chip the toolbar's button height, in the composer and in a sent turn's header alike", () => {
    const rule = ruleContaining(css, ".attachment-pill", "top");
    const brace = rule.body.indexOf("{");
    const own = brace === -1 ? rule.body : rule.body.slice(0, brace);
    expect(declaration(own, "block-size")).toBe("var(--btn-h)");
    expect(declaration(own, "padding-block")).toBe("0");
    expect(own, "no literal height beside the derived one").not.toMatch(/(^|[^-])height:\s*\d/);
  });

  it("insets the chip row by the pill row's inset, from one padding writer", () => {
    // The chips paint the button box, so the row shares the pill row's inline edge and pays no reach.
    const rule = ruleContaining(css, ".attachment-row", "top");
    expect(declaration(rule.body, "padding")).toBe("var(--pill-inset)");
    const writers = allRules(css)
      .filter((r) => /\.attachment-row/.test(r.selector) && /padding:/.test(r.body))
      .map((r) => r.selector);
    expect(writers, "one padding writer, on no width axis").toEqual([".attachment-row"]);
  });

  it("opts the chip's open button out of the floor and grows their targets instead", () => {
    // The × declares a 24px square, the paint floor itself, so only the open button needs the opt-out.
    const close = ruleContaining(css, ".attachment-close", "top");
    expect(declaration(close.body, "inline-size"), "the × is a declared square").toBe(
      "var(--close-box)",
    );
    expect(declaration(close.body, "block-size")).toBe("var(--close-box)");
    expect(declaration(close.body, "position"), "the ×'s expander's containing block").toBe(
      "relative",
    );
    for (const selector of [".attachment-open"]) {
      const rule = ruleContaining(css, selector, "top");
      const brace = rule.body.indexOf("{");
      const own = brace === -1 ? rule.body : rule.body.slice(0, brace);
      expect(declaration(own, "min-height"), `${selector} drops the floor's min-height`).toBe("0");
      expect(declaration(own, "min-width"), `${selector} drops the floor's min-width`).toBe("0");
      expect(declaration(own, "position"), `${selector} is the expander's containing block`).toBe(
        "relative",
      );
    }
    const expander = ruleContaining(css, ".attachment-open::after", "top");
    expect(expander.selector).toContain(".attachment-close::after");
    expect(declaration(expander.body, "inset-block")).toBe("var(--hit-inset)");
    // Block only: an inline expander on the `×` would put a destructive target over the filename's last characters.
    expect(
      declaration(expander.body, "inset-inline"),
      "no inline reach into the sibling control",
    ).toBe("0");
  });
});

describe("the attachment chip, measured at real viewport sizes", () => {
  let entry: { readonly width: number; readonly height: number } | null = null;
  let styleEl: HTMLStyleElement | null = null;

  beforeAll(() => {
    entry = { width: window.innerWidth, height: window.innerHeight };
    styleEl = mountAppCSS();
  });

  afterEach(() => {
    document.body.innerHTML = "";
    document.documentElement.removeAttribute("data-pointer");
  });

  afterAll(async () => {
    styleEl?.remove();
    if (entry !== null) {
      await page.viewport(entry.width, entry.height);
    }
  });

  async function chipsAt(
    width: number,
    height: number,
    pointer: "coarse" | "fine",
  ): Promise<{ chip: number; control: number; floor: number }> {
    await page.viewport(width, height);
    expect([window.innerWidth, window.innerHeight], "viewport actually resized").toEqual([
      width,
      height,
    ]);
    document.documentElement.setAttribute("data-pointer", pointer);
    document.body.innerHTML = composerMarkup();
    stageAttachments();
    const chip = document.querySelector<HTMLElement>("#attachment-row .attachment-pill");
    const control = document.getElementById("chat-options-btn");
    if (chip === null || control === null) {
      throw new Error("the composer subtree did not mount");
    }
    const root = getComputedStyle(document.documentElement);
    return {
      chip: chip.getBoundingClientRect().height,
      control: control.getBoundingClientRect().height,
      floor:
        Number.parseFloat(root.getPropertyValue("--hit-floor")) * Number.parseFloat(root.fontSize),
    };
  }

  it("matches the chip to the pill row's controls on a phone, which is the reported defect", async () => {
    const { chip, control, floor } = await chipsAt(390, 844, "coarse");
    expect(floor, "the coarse floor, in px").toBe(44);
    expect(chip, "the chip paints the toolbar's box").toBe(BUTTON_BOX.coarse);
    expect(chip).toBe(control);
  });

  it("matches it on a touch DESKTOP, the tier a width query cannot see", async () => {
    const { chip, control } = await chipsAt(1440, 900, "coarse");
    expect(chip).toBe(BUTTON_BOX.coarse);
    expect(chip).toBe(control);
  });

  it("matches it on a mouse, at the toolbar's button height", async () => {
    const { chip, control } = await chipsAt(1440, 900, "fine");
    expect(chip).toBe(36);
    expect(chip).toBe(control);
  });

  it("holds every chip button's TARGET at the floor, and lets none reach a neighbour", async () => {
    const { floor } = await chipsAt(390, 844, "coarse");
    const input = document.getElementById("prompt-input");
    const control = document.getElementById("chat-options-btn");
    if (input === null || control === null) {
      throw new Error("the composer subtree did not mount");
    }
    const owns = (el: Element, x: number, y: number): boolean => {
      const hit = document.elementFromPoint(x, y);
      return hit === el || (hit !== null && el.contains(hit));
    };
    const reach = (el: Element, dir: -1 | 1): number => {
      const r = el.getBoundingClientRect();
      const cx = r.left + r.width / 2;
      const cy = r.top + r.height / 2;
      let last = 0;
      for (let t = 0.25; t < 80; t += 0.25) {
        if (!owns(el, cx, cy + dir * t)) {
          break;
        }
        last = t;
      }
      return last;
    };

    const buttons = [
      ...document.querySelectorAll<HTMLElement>(
        "#attachment-row .attachment-open, #attachment-row .attachment-close",
      ),
    ];
    expect(buttons.length, "two chips, each with a label and a remove").toBe(4);

    const inputBottom = input.getBoundingClientRect().bottom;
    // The pill row's controls grow upward too, so the boundary is that target's top, not the control's box.
    const controlRect = control.getBoundingClientRect();
    const controlTargetTop = controlRect.top + controlRect.height / 2 - reach(control, -1);
    const short: string[] = [];
    const theft: string[] = [];
    for (const el of buttons) {
      const r = el.getBoundingClientRect();
      const cy = r.top + r.height / 2;
      const up = reach(el, -1);
      const down = reach(el, 1);
      const name = el.className;
      if (up + down + 0.25 < floor - 0.5) {
        short.push(`${name} target ${String(up + down)}px tall`);
      }
      if (cy - up < inputBottom - 1) {
        theft.push(`${name} reaches ${String(inputBottom - (cy - up))}px into the textarea`);
      }
      if (cy + down > controlTargetTop + 1) {
        theft.push(`${name} reaches into the pill row's own target`);
      }
    }
    expect(short, "every chip button clears the coarse floor by hit test").toEqual([]);
    expect(theft, "no chip target overhangs a neighbour").toEqual([]);
  });

  it("paints nothing that could reveal the remove button's asymmetric target", async () => {
    // The `×` target is floor-tall and 24px wide, acceptable only while nothing paints the difference. The background half
    // walks the CSSOM, since computed style answers for one state and a test page cannot force pseudo-states.
    await chipsAt(390, 844, "coarse");
    const close = document.querySelector<HTMLElement>("#attachment-row .attachment-close");
    const label = document.querySelector<HTMLElement>("#attachment-row .attachment-open");
    if (close === null || label === null) {
      throw new Error("the chip did not mount");
    }

    /**
     * Every `background*` writer whose selector matches once pseudo-classes are stripped, in document order. Descends into
     * nested rules: a `CSSStyleRule` carries `cssRules` but is not a `CSSGroupingRule` (Chromium 152).
     */
    const fillWriters = (el: Element, pseudo: string): { selector: string; value: string }[] => {
      const out: { selector: string; value: string }[] = [];
      const resolve = (selector: string, parents: readonly string[]): string[] =>
        parents.length === 0
          ? [selector]
          : parents.map((p) => selector.replaceAll("&", `:is(${p})`));

      const walk = (list: CSSRuleList, parents: readonly string[]): void => {
        for (const rule of list) {
          if (rule instanceof CSSGroupingRule && !(rule instanceof CSSStyleRule)) {
            walk(rule.cssRules, parents);
            continue;
          }
          if (!(rule instanceof CSSStyleRule)) {
            continue;
          }
          const selectors = selectorMembers(rule.selectorText).flatMap((part) =>
            resolve(part, parents),
          );
          const value =
            rule.style.getPropertyValue("background") ||
            rule.style.getPropertyValue("background-color");
          if (value !== "") {
            for (const raw of selectors) {
              // Keep only selectors aimed at the pseudo-element under test, then strip the state so a `:hover` rule counts.
              const wantsPseudo = raw.includes("::after") || raw.includes("::before");
              if (pseudo === "" ? wantsPseudo : !raw.includes(pseudo)) {
                continue;
              }
              const bare = raw
                .replaceAll("::after", "")
                .replaceAll("::before", "")
                .replace(/:(?:hover|active|focus|focus-visible|focus-within)\b/g, "")
                .trim();
              if (bare === "") {
                continue;
              }
              let matches: boolean;
              try {
                matches = el.matches(bare);
              } catch {
                // A selector this browser cannot parse cannot be one it applies.
                matches = false;
              }
              if (matches) {
                out.push({ selector: raw, value });
                break;
              }
            }
          }
          walk(rule.cssRules, selectors);
        }
      };
      for (const sheet of document.styleSheets) {
        try {
          walk(sheet.cssRules, []);
        } catch {
          continue;
        }
      }
      return out;
    };

    // 1. The painted box: every fill carries a state and paints the button's own square box, so the asymmetric target
    // stays invisible. `.icon-btn`'s `&:hover` fill is not gated by `any-hover`, and still paints only that square.
    const onElement = fillWriters(close, "");
    expect(onElement.length, "the sweep reaches the nested state rules").toBeGreaterThan(1);
    const resting = onElement.filter(
      (w) => !/:(?:hover|active|focus)/.test(w.selector) && !/^none$/.test(w.value.trim()),
    );
    expect(
      resting.map((w) => `${w.selector} { background: ${w.value} }`),
      "no stateless rule fills the remove button",
    ).toEqual([]);
    const r = close.getBoundingClientRect();
    expect(r.width, "the painted box is square, so no state fill can be asymmetric").toBe(r.height);
    expect(getComputedStyle(close).backgroundColor, "transparent at rest").toBe("rgba(0, 0, 0, 0)");

    // 2. The target: the expander is unpainted in every state and declares no border; the label's expander likewise.
    for (const el of [close, label]) {
      expect(fillWriters(el, "::after"), "nothing fills the expander, in any state").toEqual([]);
      const after = getComputedStyle(el, "::after");
      expect(after.backgroundColor).toBe("rgba(0, 0, 0, 0)");
      expect(after.borderTopWidth).toBe("0px");
      expect(after.borderLeftWidth).toBe("0px");
    }
  });

  it("never lets the remove button's target cover the filename", async () => {
    // `×` is destructive, so its target may not reach the label's; they touch across the chip's 4px gap.
    await chipsAt(390, 844, "coarse");
    const label = document.querySelector<HTMLElement>("#attachment-row .attachment-open");
    const close = document.querySelector<HTMLElement>("#attachment-row .attachment-close");
    if (label === null || close === null) {
      throw new Error("the chip did not mount");
    }
    const lr = label.getBoundingClientRect();
    const cr = close.getBoundingClientRect();
    for (const x of [lr.right - 1, lr.right - 4, lr.left + lr.width * 0.75]) {
      const hit = document.elementFromPoint(x, lr.top + lr.height / 2);
      expect(
        hit !== null && close.contains(hit),
        `the remove button owns the label at x=${String(Math.round(x - lr.left))}`,
      ).toBe(false);
    }
    // The remove button's target still clears WCAG 2.5.8's 24px on the axis it may not grow.
    expect(cr.width).toBe(24);
  });
});
