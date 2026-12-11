// The rule between the sidebar's sections, on the shipped markup and stylesheet in both themes: every
// section under a shown header draws the hairline Runs draws, with the inset Runs keeps under it.
import { describe, it, expect, beforeAll, afterAll, afterEach } from "vitest";

import indexHtml from "../static/index.html?raw";
import { loadCSS, mountAppCSS, ruleBody } from "./__test-helpers__/css-rules.js";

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
  delete document.documentElement.dataset["theme"];
  shell.querySelector("#tab-list")?.replaceChildren();
});

function el(id: string): HTMLElement {
  const e = shell.querySelector<HTMLElement>(`[id="${id}"]`);
  if (e === null) {
    throw new Error(`no #${id}`);
  }
  return e;
}

function header(section: HTMLElement): HTMLElement {
  const h = section.querySelector<HTMLElement>(":scope > .side-section-h");
  if (h === null) {
    throw new Error(`no header in #${section.id}`);
  }
  return h;
}

/** Show the sections as `tabs.ts` paints them: Open's header with a row in its list, or neither. */
function show(open: boolean, sections: readonly string[]): void {
  const tab = document.createElement("div");
  tab.className = "tab";
  tab.textContent = "a chat";
  el("tab-list").replaceChildren(...(open ? [tab] : []));
  header(el("open-section")).hidden = !open;
  for (const id of ["pinned-section", "bot-section", "history-section", "runs-section"]) {
    el(id).hidden = !sections.includes(id) && id !== "runs-section";
  }
}

/** The top rule's width, style and colour, and the space between it and the header under it. */
function rule(section: HTMLElement): {
  width: number;
  style: string;
  color: string;
  inset: number;
} {
  const cs = getComputedStyle(section);
  const width = parseFloat(cs.borderTopWidth);
  return {
    width,
    style: cs.borderTopStyle,
    color: cs.borderTopColor,
    inset:
      header(section).getBoundingClientRect().top - section.getBoundingClientRect().top - width,
  };
}

describe("the rule over a sidebar section", () => {
  it.each(THEMES)(
    "draws Runs' hairline, colour and inset over Pinned, Bots and History in the %s theme",
    (theme) => {
      if (theme === "light") {
        document.documentElement.dataset["theme"] = "light";
      }
      show(true, ["pinned-section", "bot-section", "history-section"]);
      const runs = rule(el("runs-section"));
      expect(runs.width, "Runs keeps its 1px hairline").toBeCloseTo(1, 1);
      expect(runs.style).toBe("solid");
      for (const id of ["pinned-section", "bot-section", "history-section"]) {
        expect(rule(el(id)), `#${id}`).toEqual(runs);
      }
    },
  );

  it("draws none over the first section", () => {
    show(true, ["pinned-section", "bot-section", "history-section"]);
    expect(parseFloat(getComputedStyle(el("open-section")).borderTopWidth)).toBe(0);
  });

  it("draws none over Pinned while an empty Open hides its header, and one over Bots under Pinned", () => {
    show(false, ["pinned-section", "bot-section"]);
    expect(parseFloat(getComputedStyle(el("pinned-section")).borderTopWidth)).toBe(0);
    expect(rule(el("bot-section"))).toEqual(rule(el("runs-section")));
  });

  it("draws one over a section under a hidden section, below a shown header", () => {
    show(true, ["history-section"]);
    expect(rule(el("history-section"))).toEqual(rule(el("runs-section")));
  });
});

describe("read as source", () => {
  it("spells the rule from the hairline and border tokens Runs reads", () => {
    const tabs = loadCSS("12-tabs.css");
    const body = ruleBody(
      tabs,
      ".side-section:not([hidden]):has(> h2:not([hidden])) ~ .side-section",
    );
    expect(body).toMatch(/border-block-start:\s*var\(--hairline\) solid var\(--c-border\);/u);
    expect(ruleBody(tabs, ".runs-section")).toMatch(
      /border-block-start:\s*var\(--hairline\) solid var\(--c-border\);/u,
    );
  });
});
