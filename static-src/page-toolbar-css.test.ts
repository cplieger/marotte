// The page chrome the Settings, Docs, Git and History pages share: ONE toolbar row (full width,
// actions at the inline end, filled buttons), Docs' New button beside its switcher instead of a
// row, a page switcher a rung taller than a control with a mouse, one width for a short select and
// a small number field, and a row action that hovers in a single paint. Measured against the
// shipped markup and stylesheet at both pointer tiers.
import { describe, it, expect, beforeAll, afterAll, afterEach } from "vitest";

import indexHtml from "../static/index.html?raw";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { BUTTON_BOX } from "./__test-helpers__/button-reference.js";

type Tier = "fine" | "coarse";
const TIERS: readonly Tier[] = ["fine", "coarse"];
// A control paints at the mouse's size under a finger too; its 44px is its target.
const BTN_H: Record<Tier, number> = BUTTON_BOX;
const BAR_H: Record<Tier, number> = { fine: 40, coarse: 40 };

let style: HTMLStyleElement;
let shell: HTMLElement;

beforeAll(() => {
  style = mountAppCSS();
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  shell = document.createElement("div");
  shell.style.width = "900px";
  for (const id of ["docs-view", "git-view", "settings-view"]) {
    const view = doc.getElementById(id);
    expect(view, id).not.toBeNull();
    const copy = document.importNode(view!, true) as HTMLElement;
    for (const n of [copy, ...copy.querySelectorAll("[data-git-panel], [data-settings-panel]")]) {
      n.classList.remove("hidden");
    }
    shell.appendChild(copy);
  }
  document.body.appendChild(shell);
});

afterAll(() => {
  style.remove();
  shell.remove();
});

afterEach(() => {
  delete document.documentElement.dataset["pointer"];
});

function el<T extends HTMLElement>(sel: string): T {
  const e = shell.querySelector<T>(sel);
  expect(e, sel).not.toBeNull();
  return e!;
}

function rect(e: Element): DOMRect {
  return e.getBoundingClientRect();
}

/** The docs header holds no button on a tab that cannot create anything; one stands in for the creatable ones. */
function withDocsButton(): HTMLButtonElement {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "action-pill docs-new-btn";
  btn.innerHTML = '<svg class="ic-ui" viewBox="0 0 24 24"></svg>';
  el("#docs-header").append(btn);
  return btn;
}

const TOOLBARS: readonly { name: string; toolbar: string; bar: string | null }[] = [
  { name: "git changes", toolbar: '[data-git-panel="changes"] .page-toolbar', bar: "#git-tab-bar" },
  {
    name: "git pull requests",
    toolbar: '[data-git-panel="prs"] .page-toolbar',
    bar: "#git-tab-bar",
  },
  {
    name: "git sources",
    toolbar: '[data-git-panel="sources"] .page-toolbar',
    bar: "#git-tab-bar",
  },
  { name: "settings tools", toolbar: '[data-settings-panel="tools"] .page-toolbar', bar: null },
];

describe("the page toolbar markup", () => {
  it("is the only toolbar vocabulary: no page keeps its own row class", () => {
    expect(
      shell.querySelector(".git-tab-toolbar, .docs-head-row, .section-actions-row"),
    ).toBeNull();
  });

  it.each(TOOLBARS)("$name holds filled pills, never bare icon buttons", ({ toolbar }) => {
    const row = el(toolbar);
    const buttons = [...row.querySelectorAll("button")];
    expect(buttons.length).toBeGreaterThan(0);
    for (const b of buttons) {
      expect(b.classList.contains("action-pill"), b.id || b.className).toBe(true);
      expect(b.classList.contains("icon-btn"), b.id || b.className).toBe(false);
    }
  });

  it("Docs has no toolbar row: its header is followed by the first panel", () => {
    const header = el("#docs-header");
    expect(el("#docs-view").querySelector(".page-toolbar")).toBeNull();
    expect(header.nextElementSibling?.hasAttribute("data-docs-panel")).toBe(true);
  });
});

describe.each(TIERS)("the page toolbar at the %s tier", (tier) => {
  it.each(TOOLBARS)("$name: buttons end at the row's inline end, one height, filled", (t) => {
    document.documentElement.dataset["pointer"] = tier;
    const row = el(t.toolbar);
    const buttons = [...row.querySelectorAll<HTMLElement>("button")].filter(
      (b) => rect(b).width > 0,
    );
    expect(buttons.length).toBeGreaterThan(0);
    const last = buttons.at(-1)!;
    expect(rect(last).right).toBeCloseTo(rect(row).right, 0);
    for (const b of buttons) {
      expect(rect(b).height, b.id || b.className).toBe(BTN_H[tier]);
      expect(getComputedStyle(b).backgroundColor, b.id || b.className).not.toBe("rgba(0, 0, 0, 0)");
    }
    expect(getComputedStyle(row).display).toBe("flex");
  });

  it.each(TOOLBARS.filter((t) => t.bar !== null))(
    "$name: the toolbar and the switcher are the same width",
    (t) => {
      document.documentElement.dataset["pointer"] = tier;
      expect(rect(el(t.toolbar)).width).toBeCloseTo(rect(el(t.bar!)).width, 0);
    },
  );

  it("the page switcher is a rung over a control", () => {
    document.documentElement.dataset["pointer"] = tier;
    for (const bar of ["#docs-tab-bar", "#git-tab-bar", "#settings-tab-bar"]) {
      expect(rect(el(bar)).height, bar).toBe(BAR_H[tier]);
    }
  });
});

describe.each(TIERS)("Docs' New button at the %s tier", (tier) => {
  const gap = (): number => parseFloat(getComputedStyle(el("#docs-view .page-shell")).rowGap);

  it("sits at the switcher's inline end, filled, at a control's height", () => {
    document.documentElement.dataset["pointer"] = tier;
    const added = withDocsButton();
    const header = el("#docs-header");
    const bar = rect(el("#docs-tab-bar"));
    const btn = rect(added);
    expect(btn.right).toBeCloseTo(rect(header).right, 0);
    expect(btn.left).toBeGreaterThan(bar.right);
    expect(btn.height).toBe(BTN_H[tier]);
    expect(btn.top + btn.height / 2).toBeCloseTo(bar.top + bar.height / 2, 0);
    expect(getComputedStyle(added).backgroundColor).not.toBe("rgba(0, 0, 0, 0)");
    added.remove();
  });

  it("reserves nothing: without it the switcher spans the header, and the panel is one gap below either way", () => {
    document.documentElement.dataset["pointer"] = tier;
    const header = el("#docs-header");
    const panel = el('[data-docs-panel="steering"]');
    expect(rect(el("#docs-tab-bar")).width).toBeCloseTo(rect(header).width, 0);
    const emptyTop = rect(panel).top;
    expect(emptyTop - rect(header).bottom).toBeCloseTo(gap(), 0);
    const added = withDocsButton();
    expect(rect(panel).top).toBe(emptyTop);
    added.remove();
  });

  it("the switcher's --docs-tabs is its segment count", () => {
    document.documentElement.dataset["pointer"] = tier;
    const bar = el("#docs-tab-bar");
    expect(Number(getComputedStyle(bar).getPropertyValue("--docs-tabs").trim())).toBe(
      bar.querySelectorAll("[data-docs-tab]").length,
    );
  });
});

describe("Docs' New button at phone width", () => {
  afterEach(() => {
    shell.style.width = "900px";
  });

  it("wraps under the switcher under a finger, and the panel starts one gap below the header holding it", () => {
    document.documentElement.dataset["pointer"] = "coarse";
    shell.style.width = "390px";
    const added = withDocsButton();
    const header = rect(el("#docs-header"));
    const bar = rect(el("#docs-tab-bar"));
    const btn = rect(added);
    const gap = parseFloat(getComputedStyle(el("#docs-view .page-shell")).rowGap);
    expect(btn.top).toBeGreaterThanOrEqual(bar.bottom);
    expect(btn.right).toBeCloseTo(header.right, 0);
    expect(btn.bottom).toBeLessThanOrEqual(header.bottom);
    expect(rect(el('[data-docs-panel="steering"]')).top - header.bottom).toBeCloseTo(gap, 0);
    added.remove();
  });
});

describe("a bar that is not a page's switcher keeps the control height", () => {
  it("the MCP modal's mode switcher is --btn-h, not --bar-h", () => {
    document.documentElement.dataset["pointer"] = "fine";
    const bar = document.createElement("nav");
    bar.className = "seg-bar";
    bar.innerHTML = '<button class="seg">One</button><button class="seg">Two</button>';
    shell.appendChild(bar);
    expect(rect(bar).height).toBe(BTN_H.fine);
    bar.remove();
  });
});

describe("settings fields", () => {
  it.each(TIERS)("a short select is as wide as the small number field (%s)", (tier) => {
    document.documentElement.dataset["pointer"] = tier;
    const host = document.createElement("div");
    host.innerHTML = `
      <select class="rf-select"><option>Default</option><option>On</option></select>
      <input type="number" class="rf-input rf-number" value="1">`;
    shell.appendChild(host);
    const select = host.querySelector<HTMLElement>("select")!;
    const number = host.querySelector<HTMLElement>("input")!;
    expect(rect(select).width).toBe(rect(number).width);
    expect(rect(select).height).toBe(rect(number).height);
    host.remove();
  });
});

/**
 * Every `:hover` rule writing `props` for `node`, with `:hover` counted as matching. A CSSOM walk, because a synthetic
 * hover drives no recalc.
 */
function hoverWriters(node: Element, props: string[]): { selector: string; value: string }[] {
  const out: { selector: string; value: string }[] = [];
  const walk = (list: CSSRuleList): void => {
    for (const r of list) {
      const group = r as CSSRule & { cssRules?: CSSRuleList };
      if (!(r instanceof CSSStyleRule)) {
        if (group.cssRules !== undefined) {
          walk(group.cssRules);
        }
        continue;
      }
      const value = props.map((p) => r.style.getPropertyValue(p)).find((v) => v !== "") ?? "";
      if (value === "" || !r.selectorText.includes(":hover")) {
        continue;
      }
      try {
        if (node.matches(r.selectorText.replaceAll(":hover", ""))) {
          out.push({ selector: r.selectorText, value });
        }
      } catch {
        /* a selector this engine cannot parse writes nothing here */
      }
    }
  };
  for (const sheet of document.styleSheets) {
    walk(sheet.cssRules);
  }
  return out;
}

describe("a row's hovered action paints once", () => {
  function rowWith(...actions: string[]): HTMLElement {
    const row = document.createElement("div");
    row.className = "entry";
    row.innerHTML = `<span class="entry-actions">${actions.join("")}</span>`;
    shell.appendChild(row);
    return row;
  }

  it.each(["icon-btn", "btn-small", "action-pill"])(
    "a %s takes one raised colour and no wash image",
    (cls) => {
      const row = rowWith(`<button class="${cls}">x</button>`);
      const btn = row.querySelector("button")!;
      // The image lands in the first frame while the fill fades in: two states in succession.
      expect(hoverWriters(btn, ["background-image"])).toEqual([]);
      expect(hoverWriters(btn, ["background"]).map((w) => w.value)).toContain(
        "var(--c-hover-raised)",
      );
      row.remove();
    },
  );

  it("a member with no fill of its own still takes the wash image", () => {
    const row = rowWith('<label class="toggle toggle-inline"><input type="checkbox"></label>');
    const toggle = row.querySelector("label")!;
    expect(hoverWriters(toggle, ["background-image"]).map((w) => w.value)).toEqual([
      "var(--layer-hover)",
    ]);
    row.remove();
  });

  it("the raised colour is the wash flattened over the rung it hovers to", () => {
    const probe = document.createElement("div");
    shell.appendChild(probe);
    const resolved = (css: string): string => {
      probe.style.background = css;
      return getComputedStyle(probe).backgroundColor;
    };
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 1;
    const ctx = canvas.getContext("2d", { willReadFrequently: true })!;
    const pixel = (...layers: string[]): number[] => {
      ctx.clearRect(0, 0, 1, 1);
      for (const c of layers) {
        ctx.fillStyle = c;
        ctx.fillRect(0, 0, 1, 1);
      }
      return [...ctx.getImageData(0, 0, 1, 1).data];
    };
    const rung = resolved("var(--c-bg-tertiary)");
    const wash = resolved("var(--c-hover)");
    const flattened = pixel(rung, wash);
    const raised = pixel(resolved("var(--c-hover-raised)"));
    probe.remove();
    expect(flattened).not.toEqual(pixel(rung));
    raised.forEach((channel, i) =>
      expect(Math.abs(channel - flattened[i]!)).toBeLessThanOrEqual(2),
    );
  });
});

describe("the Permissions add rows", () => {
  const permissions = (() => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    return [...doc.querySelectorAll<HTMLElement>("form.add-form")];
  })();

  it.each(TIERS)("a select fits its field's column and leaves the column gap (%s)", (tier) => {
    document.documentElement.dataset["pointer"] = tier;
    const host = document.createElement("div");
    host.style.width = "1000px";
    for (const form of permissions) {
      host.appendChild(document.importNode(form, true));
    }
    shell.appendChild(host);
    expect(host.querySelectorAll(".rf-select").length).toBeGreaterThan(0);
    for (const select of host.querySelectorAll<HTMLElement>(".rf-select")) {
      const field = select.closest(".rf-field")!;
      expect(rect(select).right, select.id).toBeLessThanOrEqual(rect(field).right + 0.5);
    }
    host.remove();
  });
});
