// The Bots section's rows and a closed Bot's label, on the shipped markup and stylesheet at both pointer tiers and in
// both themes: a Bot row is a tab row with the Bot glyph and a trailing meta, a closed Bot's row is a closed chat's with the Bot
// glyph, and the History page tags a Bot's name. Inks and sizes are compared against the tokens the page resolves. States are read off the CSSOM:
// synthetic hover and press drive no recalc.
import { describe, it, expect, beforeAll, afterAll, afterEach } from "vitest";

import indexHtml from "../static/index.html?raw";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { iconEl } from "./icon-el.js";
import { ICON_CLOSE, ICON_MODEL_UI } from "./icons.js";

type Tier = "fine" | "coarse";
const TIERS: readonly Tier[] = ["fine", "coarse"];
const THEMES = ["dark", "light"] as const;

let shell: HTMLElement;
let style: HTMLStyleElement;

beforeAll(() => {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  for (const s of doc.querySelectorAll("script")) {
    s.remove();
  }
  shell = document.createElement("div");
  for (const n of [...doc.body.childNodes]) {
    shell.appendChild(document.importNode(n, true));
  }
  shell.querySelector("#tab-strip-skeleton")?.remove();
  document.body.appendChild(shell);
  style = mountAppCSS();
});

afterAll(() => {
  shell.remove();
  style.remove();
});

afterEach(() => {
  for (const sel of ["#tab-list", "#bot-list", "#probes"]) {
    shell.querySelector(sel)?.replaceChildren();
  }
  for (const li of shell.querySelectorAll("#history-list > .history-item")) {
    li.remove();
  }
  for (const sel of ["#bot-section", "#history-section"]) {
    const s = shell.querySelector<HTMLElement>(sel);
    if (s !== null) {
      s.hidden = true;
    }
  }
  delete document.documentElement.dataset["pointer"];
  delete document.documentElement.dataset["theme"];
});

function byId<T extends HTMLElement = HTMLElement>(id: string): T {
  const e = shell.querySelector<T>(`#${id}`);
  expect(e, `#${id} in the shipped markup`).not.toBeNull();
  return e!;
}

function setTier(tier: Tier): void {
  document.documentElement.dataset["pointer"] = tier;
}

/** A tab row as `tabs.ts` draws a chat's: the dot, a Bot's glyph, the name, a Bot's meta when given, the ×. An Open
 *  row's dot reads idle; a Bot row's dot has no state unless given one. */
function tabRow(
  list: "tab-list" | "bot-list",
  name: string,
  meta?: { text: string; warn?: boolean },
  active = false,
  status?: string,
): HTMLElement {
  const row = document.createElement("div");
  row.className = active ? "tab active" : "tab";
  row.dataset["kind"] = "chat";
  row.setAttribute("role", "tab");
  const dot = document.createElement("span");
  dot.className = "tab-status-dot";
  const shown = list === "tab-list" ? "idle" : status;
  if (shown !== undefined) {
    dot.dataset["status"] = shown;
  }
  dot.setAttribute("aria-hidden", "true");
  row.appendChild(dot);
  if (list === "bot-list") {
    const icon = document.createElement("span");
    icon.className = "tab-icon";
    icon.setAttribute("aria-hidden", "true");
    icon.appendChild(iconEl(ICON_MODEL_UI));
    row.appendChild(icon);
  }
  const label = document.createElement("span");
  label.className = "tab-name";
  label.textContent = name;
  row.appendChild(label);
  if (meta !== undefined) {
    const m = document.createElement("span");
    m.className = meta.warn === true ? "tab-meta is-warn" : "tab-meta";
    m.textContent = meta.text;
    row.appendChild(m);
  }
  const close = document.createElement("span");
  close.className = "tab-close";
  close.setAttribute("aria-hidden", "true");
  close.appendChild(iconEl(ICON_CLOSE));
  row.appendChild(close);
  if (list === "bot-list") {
    byId("bot-section").hidden = false;
  }
  byId(list).appendChild(row);
  return row;
}

/** A closed row as `history-section.ts` draws it: a chat's ring or a Bot's glyph, then the name and the time. */
function closedRow(name: string, bot: boolean): HTMLElement {
  byId("history-section").hidden = false;
  const row = document.createElement("button");
  row.type = "button";
  row.className = "history-row";
  let lead: Element;
  if (bot) {
    lead = iconEl(ICON_MODEL_UI);
  } else {
    lead = document.createElement("span");
    lead.className = "tab-status-dot";
    (lead as HTMLElement).dataset["status"] = "closed";
  }
  lead.setAttribute("aria-hidden", "true");
  const label = document.createElement("bdi");
  label.className = "history-row-name";
  label.textContent = name;
  row.append(lead, label);
  const time = document.createElement("time");
  time.className = "history-row-time";
  time.textContent = "14:02";
  row.appendChild(time);
  const li = document.createElement("li");
  li.className = "history-item";
  li.appendChild(row);
  byId("history-list").prepend(li);
  return row;
}

/** A probe inside the sidebar, so a theme and a tier reach it as they reach the rows. */
function probe(css: string): HTMLElement {
  let host = shell.querySelector<HTMLElement>("#probes");
  if (host === null) {
    host = document.createElement("div");
    host.id = "probes";
    byId("sidebar").appendChild(host);
  }
  const p = document.createElement("span");
  p.style.cssText = `display: block; ${css}`;
  host.appendChild(p);
  return p;
}

const ink = (token: string): string => getComputedStyle(probe(`color: var(${token})`)).color;
const fill = (token: string): string =>
  getComputedStyle(probe(`background-color: var(${token})`)).backgroundColor;
const blockPx = (token: string): number =>
  probe(`block-size: var(${token})`).getBoundingClientRect().height;
const fontPx = (token: string): string =>
  getComputedStyle(probe(`font-size: var(${token})`)).fontSize;

const rect = (e: Element): DOMRect => e.getBoundingClientRect();
const part = (row: Element, sel: string): HTMLElement => {
  const e = row.querySelector<HTMLElement>(sel);
  expect(e, sel).not.toBeNull();
  return e!;
};

/** The lines a text node wraps onto. */
function lineCount(e: Element): number {
  const r = document.createRange();
  r.selectNodeContents(e);
  return new Set([...r.getClientRects()].map((x) => Math.round(x.top))).size;
}

/** Every rule in the document that writes `prop`, with a nested rule's `&` resolved against its parent. */
function writersOf(prop: string): { selector: string; value: string }[] {
  const out: { selector: string; value: string }[] = [];
  const walk = (list: CSSRuleList, parent: string): void => {
    for (const rule of list) {
      const nested = (rule as CSSRule & { cssRules?: CSSRuleList }).cssRules;
      if (!(rule instanceof CSSStyleRule)) {
        if (nested !== undefined) {
          walk(nested, parent);
        }
        continue;
      }
      const selector =
        parent === "" ? rule.selectorText : rule.selectorText.replaceAll("&", `:is(${parent})`);
      const value = rule.style.getPropertyValue(prop);
      if (value !== "") {
        out.push({ selector, value });
      }
      if (nested !== undefined) {
        walk(nested, selector);
      }
    }
  };
  for (const sheet of document.styleSheets) {
    try {
      walk(sheet.cssRules, "");
    } catch {
      continue;
    }
  }
  return out;
}

/** The rules writing `prop` for `state` that reach `el`, matched with the state's pseudo-class stripped. */
function stateWriters(
  el: Element,
  prop: string,
  state: string,
): { selector: string; value: string }[] {
  return writersOf(prop).filter((w) => {
    if (!w.selector.includes(state)) {
      return false;
    }
    try {
      return el.matches(w.selector.replaceAll(state, ""));
    } catch {
      return false;
    }
  });
}

/** Settles the row's fill transition, so a computed read is the state's resting value. */
function settled(row: HTMLElement): CSSStyleDeclaration {
  for (const a of row.getAnimations()) {
    a.finish();
  }
  return getComputedStyle(row);
}

describe("a Bot row is a tab row with a meta", () => {
  it.each(TIERS)("%s: a Bot row with its meta is the tab row's height", (tier) => {
    setTier(tier);
    const open = tabRow("tab-list", "Fix the build");
    const bot = tabRow("bot-list", "Inbox triage", { text: "in 4 min" });
    const h = blockPx("--tab-row-h");
    expect(rect(bot).height, "the Bot row").toBeCloseTo(h, 1);
    expect(rect(open).height, "premise: an Open row").toBeCloseTo(h, 1);
    if (tier === "coarse") {
      expect(rect(bot).height, "the touch floor").toBeGreaterThanOrEqual(44);
    }
  });

  it.each(TIERS)(
    "%s: its name starts where an Open row's does and its × sits where theirs does",
    (tier) => {
      setTier(tier);
      const open = tabRow("tab-list", "Fix the build");
      const bot = tabRow("bot-list", "Inbox triage", { text: "in 4 min" });
      expect(rect(part(bot, ".tab-name")).left).toBeCloseTo(rect(part(open, ".tab-name")).left, 1);
      expect(rect(part(bot, ".tab-close")).right).toBeCloseTo(
        rect(part(open, ".tab-close")).right,
        1,
      );
    },
  );

  it.each(TIERS)(
    "%s: its glyph fills the leading slot, centred where an Open row's dot is, until its dot has a state",
    (tier) => {
      setTier(tier);
      const open = tabRow("tab-list", "Fix the build");
      const bot = tabRow("bot-list", "Inbox triage", { text: "in 4 min" });
      const working = tabRow("bot-list", "Release watcher", { text: "" }, false, "working");
      const icon = blockPx("--icon-ui");
      const glyph = rect(part(bot, ".tab-icon > svg"));
      const centre = (r: DOMRect): number => r.left + r.width / 2;
      expect([glyph.width, glyph.height], "the glyph's box").toEqual([icon, icon]);
      expect(centre(glyph), "on the dot's centre").toBeCloseTo(
        centre(rect(part(open, ".tab-status-dot"))),
        1,
      );
      expect(part(bot, ".tab-status-dot").getClientRects().length, "no dot").toBe(0);
      expect(part(working, ".tab-icon").getClientRects().length, "no glyph with a state").toBe(0);
      expect(centre(rect(part(working, ".tab-status-dot"))), "the dot in its place").toBeCloseTo(
        centre(rect(part(open, ".tab-status-dot"))),
        1,
      );
      expect(rect(part(working, ".tab-name")).left, "the name kept").toBeCloseTo(
        rect(part(bot, ".tab-name")).left,
        1,
      );
    },
  );

  it.each(THEMES)("%s: the glyph takes the row's ink, at rest and selected", (theme) => {
    document.documentElement.dataset["theme"] = theme;
    for (const active of [false, true]) {
      const bot = tabRow("bot-list", "Inbox triage", { text: "in 4 min" }, active);
      expect(getComputedStyle(part(bot, ".tab-icon")).color, `selected: ${String(active)}`).toBe(
        getComputedStyle(part(bot, ".tab-name")).color,
      );
    }
  });

  it("gives a long name's room to the meta, which stays whole on one line between the name and the ×", () => {
    const bot = tabRow(
      "bot-list",
      "Keep every Go and npm dependency current across the whole fleet",
      {
        text: "Rule failed",
        warn: true,
      },
    );
    const name = part(bot, ".tab-name");
    const meta = part(bot, ".tab-meta");
    expect(name.scrollWidth, "the name is cut").toBeGreaterThan(name.clientWidth);
    expect(meta.scrollWidth, "the meta is not cut").toBeLessThanOrEqual(meta.clientWidth);
    expect(lineCount(meta), "one line").toBe(1);
    expect(rect(meta).left, "after the name").toBeGreaterThanOrEqual(rect(name).right - 0.5);
    expect(rect(meta).right, "before the ×").toBeLessThanOrEqual(
      rect(part(bot, ".tab-close")).left + 0.5,
    );
  });

  it("sets the meta in the small size with tabular figures, so a ticking time does not shift", () => {
    const meta = part(tabRow("bot-list", "Inbox triage", { text: "in 14 min" }), ".tab-meta");
    const cs = getComputedStyle(meta);
    expect(cs.fontSize).toBe(fontPx("--fs-xs"));
    expect(cs.fontVariantNumeric).toBe("tabular-nums");
  });

  it("hides an empty meta's box", () => {
    const meta = part(tabRow("bot-list", "Inbox triage", { text: "" }), ".tab-meta");
    meta.hidden = true;
    expect(getComputedStyle(meta).display).toBe("none");
  });
});

describe("a Bot row's fills are the tab row's", () => {
  it.each(THEMES)("%s: at rest, with its menu open and selected", (theme) => {
    document.documentElement.dataset["theme"] = theme;
    const open = tabRow("tab-list", "Fix the build");
    const bot = tabRow("bot-list", "Inbox triage", { text: "in 4 min" });
    expect(settled(bot).backgroundColor, "at rest").toBe(settled(open).backgroundColor);
    for (const r of [open, bot]) {
      r.dataset["menuOpen"] = "";
    }
    expect(settled(bot).backgroundColor, "menu open").toBe(fill("--c-hover-select"));
    expect(settled(open).backgroundColor, "premise: an Open row's menu").toBe(
      fill("--c-hover-select"),
    );
    for (const r of [open, bot]) {
      delete r.dataset["menuOpen"];
      r.classList.add("active");
    }
    expect(settled(bot).backgroundColor, "selected").toBe(fill("--c-selected-bg"));
    expect(settled(open).backgroundColor, "premise: a selected Open row").toBe(
      fill("--c-selected-bg"),
    );
  });

  it.each([
    { active: false, hover: "var(--c-hover-select)", press: "var(--c-press-select)" },
    { active: true, hover: "var(--c-selected-bg-hover)", press: "var(--c-selected-bg-press)" },
  ])(
    "hovers and presses through the Open row's own rules (selected: $active)",
    ({ active, hover, press }) => {
      const open = tabRow("tab-list", "Fix the build", undefined, active);
      const bot = tabRow("bot-list", "Inbox triage", { text: "in 4 min" }, active);
      for (const [state, value] of [
        [":hover", hover],
        [":active", press],
      ] as const) {
        const ofBot = stateWriters(bot, "background", state);
        expect(ofBot, `${state}: the Bot row's writers are the Open row's`).toEqual(
          stateWriters(open, "background", state),
        );
        expect(
          ofBot.map((w) => w.value),
          `${state}: the tab token`,
        ).toContain(value);
      }
    },
  );
});

describe("a Bot row's meta inks", () => {
  it.each(THEMES)("%s: tertiary at rest, amber while a rule failed", (theme) => {
    document.documentElement.dataset["theme"] = theme;
    const time = part(tabRow("bot-list", "Inbox triage", { text: "in 4 min" }), ".tab-meta");
    const failed = part(
      tabRow("bot-list", "Flaky test hunter", { text: "Rule failed", warn: true }),
      ".tab-meta",
    );
    expect(getComputedStyle(time).color).toBe(ink("--c-text-tertiary"));
    expect(getComputedStyle(failed).color).toBe(ink("--c-warning"));
  });

  // The resting inks fall under 4.5:1 on the selected fill (sidebar-bots-contrast.node.test.ts measures both).
  it.each(THEMES)("%s: the on-selected inks on the selected row", (theme) => {
    document.documentElement.dataset["theme"] = theme;
    const time = part(tabRow("bot-list", "Inbox triage", { text: "in 4 min" }, true), ".tab-meta");
    const failed = part(
      tabRow("bot-list", "Flaky test hunter", { text: "Rule failed", warn: true }, true),
      ".tab-meta",
    );
    expect(getComputedStyle(time).color).toBe(ink("--c-selected-muted-fg"));
    expect(getComputedStyle(failed).color).toBe(ink("--c-selected-warning-fg"));
  });
});

describe("a closed Bot's row in History", () => {
  it.each(TIERS)("%s: is a closed chat's row with the glyph in the ring's slot", (tier) => {
    setTier(tier);
    const chat = closedRow("Triage CI flake", false);
    const bot = closedRow("Docs keeper", true);
    expect(rect(bot.parentElement!).height, "the item's height").toBeCloseTo(
      rect(chat.parentElement!).height,
      1,
    );
    expect(rect(part(bot, ".history-row-name")).left, "the name's start").toBeCloseTo(
      rect(part(chat, ".history-row-name")).left,
      1,
    );
    const glyph = bot.firstElementChild!;
    const icon = blockPx("--icon-ui");
    expect([rect(glyph).width, rect(glyph).height], "the glyph's box").toEqual([icon, icon]);
  });

  it.each(THEMES)("%s: the glyph takes the row's ink", (theme) => {
    document.documentElement.dataset["theme"] = theme;
    const bot = closedRow("Docs keeper", true);
    expect(getComputedStyle(bot.firstElementChild!).color, "the glyph").toBe(
      getComputedStyle(bot).color,
    );
  });

  it("keeps the time whole when the name is cut", () => {
    const bot = closedRow("Keep every Go and npm dependency current across the whole fleet", true);
    const name = part(bot, ".history-row-name");
    expect(name.scrollWidth, "the name is cut").toBeGreaterThan(name.clientWidth);
    const time = part(bot, ".history-row-time");
    expect(time.scrollWidth, "the time is not cut").toBeLessThanOrEqual(time.clientWidth);
    expect(lineCount(time), "the time on one line").toBe(1);
  });
});

describe("a closed Bot's tag on the History page", () => {
  /** The name group `history.ts` draws for a Bot's row: the title, then the tag. */
  function pageTag(): HTMLElement {
    const name = document.createElement("span");
    name.className = "entry-name";
    const title = document.createElement("span");
    title.className = "entry-title";
    title.textContent = "Docs keeper";
    const tag = document.createElement("span");
    tag.className = "bot-tag";
    tag.setAttribute("aria-hidden", "true");
    tag.textContent = "Bot";
    name.append(title, tag);
    probe("").appendChild(name);
    return tag;
  }

  it.each(THEMES)("%s: takes its own quiet ink in a hairline box", (theme) => {
    document.documentElement.dataset["theme"] = theme;
    const tag = getComputedStyle(pageTag());
    expect(tag.color, "the tag's ink").toBe(ink("--c-text-secondary"));
    expect(tag.fontSize).toBe(fontPx("--fs-xs"));
    expect([tag.borderTopStyle, tag.borderTopWidth, tag.borderTopColor]).toEqual([
      "solid",
      "1px",
      getComputedStyle(probe("border: 1px solid var(--c-border)")).borderTopColor,
    ]);
  });
});

// Chrome before 158 loses style invalidations on a tab switch under a size container in the sidebar.
describe("the Bots section adds no container", () => {
  it("leaves container-type normal on the section and everything in it", () => {
    tabRow("bot-list", "Inbox triage", { text: "in 4 min" });
    tabRow("bot-list", "Flaky test hunter", { text: "Rule failed", warn: true }, true);
    const section = byId("bot-section");
    const typed = [section, ...section.querySelectorAll("*")]
      .filter((e) => getComputedStyle(e).containerType !== "normal")
      .map(
        (e) =>
          `${e.tagName.toLowerCase()}${e.id === "" ? "" : `#${e.id}`}.${e.className.toString()}`,
      );
    expect(typed).toEqual([]);
  });
});
