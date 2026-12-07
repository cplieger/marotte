// A `/` menu row's runs (the mono command and args, the smaller proportional description) share
// one baseline, and that line sits on the row's centre: as much room above the text as below it,
// on both pointer tiers' row heights, in both themes, at a desktop and a phone width. A long
// description stays on the row's one line and ellipsises inside it; the name and hint show whole.
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import type * as ApiClient from "./api-client.js";

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTyped: vi.fn(() => Promise.resolve(null)),
}));

import {
  _resetCatalogForTest,
  _setCatalogForTest,
  _stopSlashMenuForTest,
  initSlashMenu,
} from "./slash-menu.js";
import { setActive, setSessions } from "./store.js";
import { makeSession } from "./__test-helpers__/model.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";

const CHAT = "c-1";
const VIEWPORTS = [
  { name: "desktop", w: 1440, h: 900 },
  { name: "phone", w: 390, h: 844 },
] as const;
const THEMES = ["dark", "light"] as const;
const TIERS = ["fine", "coarse"] as const;
/** A centre against a device-pixel grid: half a CSS pixel at a ratio of 1. */
const CENTRE_PX = 0.5;
const BASELINE_PX = 0.25;

const START = { w: window.innerWidth, h: window.innerHeight };
let style: HTMLStyleElement;
let menu: HTMLUListElement;
let input: HTMLTextAreaElement;

beforeAll(() => {
  style = mountAppCSS();
  menu = document.createElement("ul");
  menu.id = "slash-menu";
  menu.className = "slash-menu";
  menu.hidden = true;
  input = document.createElement("textarea");
  input.id = "prompt-input";
  document.body.append(menu, input);
  setSessions([makeSession({ id: CHAT })]);
  setActive(CHAT);
  initSlashMenu(() => undefined);
  _setCatalogForTest([
    { name: "remember", description: "(file prompt)", kind: "prompt", hint: "[args]" },
    {
      name: "remove",
      description: "Steering: install-and-removal, and a description long enough to ellipsise",
      kind: "steering",
      hint: "optional context",
    },
  ]);
});

afterEach(async () => {
  input.value = "";
  input.blur();
  document.documentElement.removeAttribute("data-theme");
  delete document.documentElement.dataset["pointer"];
  await page.viewport(START.w, START.h);
});

afterAll(() => {
  _stopSlashMenuForTest();
  _resetCatalogForTest();
  setActive("");
  setSessions([]);
  input.remove();
  menu.remove();
  style.remove();
});

/** A run's text box: the font's ascender-to-descender box of its glyphs, not its element's. */
function textBox(run: Element): DOMRect {
  const r = document.createRange();
  r.selectNodeContents(run);
  return r.getBoundingClientRect();
}

/** Where a run's baseline falls: a zero-size inline-block's bottom edge is its baseline. */
function baseline(run: Element): number {
  const mark = document.createElement("span");
  mark.style.cssText = "display:inline-block;width:0;height:0";
  run.prepend(mark);
  const y = mark.getBoundingClientRect().bottom;
  mark.remove();
  return y;
}

describe("a slash menu row", () => {
  for (const vp of VIEWPORTS) {
    for (const theme of THEMES) {
      for (const tier of TIERS) {
        it(`centres its runs' one baseline in the row, ${vp.name}, ${theme}, ${tier}`, async () => {
          await page.viewport(vp.w, vp.h);
          if (theme === "light") {
            document.documentElement.dataset["theme"] = "light";
          }
          document.documentElement.dataset["pointer"] = tier;
          input.focus();
          await userEvent.keyboard("/rem");
          const rows = [...menu.querySelectorAll(".slash-opt")];
          expect(rows.length, "the premise: /rem lists both commands").toBeGreaterThanOrEqual(2);
          const rowH = parseFloat(getComputedStyle(rows[0]!).minHeight);
          for (const row of rows) {
            const name = row.querySelector(".slash-opt-name")?.textContent ?? "";
            const runs = [...row.children];
            expect(runs.length, `the premise: ${name} shows its args and description`).toBe(3);
            const box = row.getBoundingClientRect();
            expect(box.height, `${name} stays one line at its row height`).toBeCloseTo(rowH, 1);
            expect
              .soft(row.scrollWidth, `${name}: its runs fit inside the row`)
              .toBeLessThanOrEqual(row.clientWidth);
            for (const run of runs.slice(0, 2)) {
              expect
                .soft(run.scrollWidth, `${name}: ${run.className} shows whole`)
                .toBe(run.clientWidth);
            }
            const texts = runs.map(textBox);
            const above = Math.min(...texts.map((t) => t.top)) - box.top;
            const below = box.bottom - Math.max(...texts.map((t) => t.bottom));
            expect
              .soft(
                Math.abs(above - below),
                `${name}: ${String(above)}px above, ${String(below)}px below`,
              )
              .toBeLessThanOrEqual(CENTRE_PX);
            const lines = runs.map(baseline);
            expect
              .soft(Math.max(...lines) - Math.min(...lines), `${name}: one baseline`)
              .toBeLessThanOrEqual(BASELINE_PX);
          }
          if (vp.name === "phone") {
            const desc = rows
              .find((r) => r.querySelector(".slash-opt-name")?.textContent?.endsWith("remove"))
              ?.querySelector(".slash-opt-desc");
            expect(desc, "the premise: /remove shows its long description").toBeTruthy();
            expect(desc!.scrollWidth, "/remove's description ellipsises").toBeGreaterThan(
              desc!.clientWidth,
            );
            expect(getComputedStyle(desc!).textOverflow).toBe("ellipsis");
          }
        });
      }
    }
  }
});
