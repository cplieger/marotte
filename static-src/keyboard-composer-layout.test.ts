// A soft keyboard up while a composer holds the typing: the bar keeps the composer (and the `/` menu it
// completes into) and the transcript, and everything between them steps aside until the keyboard goes down or
// the typing moves out of the composer.

import { describe, it, expect, afterEach } from "vitest";
import { page as browser } from "vitest/browser";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { mountView, paintRuns, settle, unmountView } from "./__test-helpers__/holding-area.js";
import { makeSession } from "./__test-helpers__/model.js";
import {
  _resetForTest as resetDocks,
  mountDecisionDock,
  mountRunDecisionDock,
  pushDecision,
} from "./decision-dock.js";
import { paintViewportHeight } from "./dock-ask.js";
import { buildExecPage, type ExecPageView } from "./exec-view/page.js";
import { mountHoldingArea } from "./holding-area.js";
import { mountSteerStack } from "./pending-steers.js";
import { setActive, setSessions } from "./store.js";
import type { PendingSteer } from "./types.js";

let style: HTMLStyleElement | null = null;
let view: ExecPageView | null = null;
let stray: HTMLInputElement | null = null;

afterEach(async () => {
  resetDocks();
  setSessions([]);
  view?.dispose();
  view = null;
  stray?.remove();
  stray = null;
  unmountView();
  style?.remove();
  style = null;
  for (const attr of ["data-pointer", "data-short-band", "data-tight-band", "data-keyboard"]) {
    document.documentElement.removeAttribute(attr);
  }
  document.documentElement.style.removeProperty("--dock-viewport-h");
  await browser.viewport(1280, 720);
});

/** `count` steers waiting in `stack`, through the stack's own rows. */
function queueSteers(stack: HTMLUListElement, count: number): void {
  const steers = Array.from({ length: count }, (_, i): PendingSteer => ({
    id: `steer-${String(i)}`,
    text: "check the logs",
    origin: "user",
  }));
  mountSteerStack(stack, {
    read: () => ({ id: "c1", steers }),
    edit: () => Promise.resolve(),
    editByClear: () => Promise.resolve(),
    remove: () => Promise.resolve(),
    discard: () => Promise.resolve(),
    waitingFor: "the agent",
  });
}

async function phone(w: number, h: number): Promise<void> {
  await browser.viewport(w, h);
  document.documentElement.setAttribute("data-pointer", "coarse");
  style = mountAppCSS();
  setSessions([makeSession({ id: "c1" })]);
  setActive("c1");
}

interface ChatBar {
  bar: HTMLElement;
  area: HTMLElement;
  input: HTMLTextAreaElement;
  menu: HTMLElement;
}

/** The chat's bar with the real dock wired: three runs, the strip `open` or folded, and two queued steers. */
async function mountChat(w: number, h: number, open: boolean): Promise<ChatBar> {
  await phone(w, h);
  const root = mountView(h, '<div id="chat-view"', '<div id="settings-view"');
  paintRuns(root, 3, open);
  queueSteers(root.querySelector<HTMLUListElement>("#steer-stack")!, 2);
  const area = root.querySelector<HTMLElement>("#holding-area")!;
  mountHoldingArea(area);
  mountDecisionDock(root.querySelector<HTMLElement>("#decision-dock")!);
  await settle();
  return {
    bar: root.querySelector<HTMLElement>("#prompt-form")!,
    area,
    input: root.querySelector<HTMLTextAreaElement>("#prompt-input")!,
    menu: root.querySelector<HTMLElement>("#slash-menu")!,
  };
}

/** The `/` menu open with `rows` commands, as `slash-menu.ts` draws it. */
function openMenu(menu: HTMLElement, rows: number): void {
  for (let i = 0; i < rows; i++) {
    const li = document.createElement("li");
    li.className = "slash-opt";
    li.setAttribute("role", "option");
    li.textContent = `/command-${String(i)}`;
    menu.append(li);
  }
  menu.hidden = false;
}

/** The keyboard raised to a visual viewport `vv` px tall, or lowered to the layout viewport. */
async function keyboard(vv: number | null): Promise<void> {
  paintViewportHeight(vv ?? window.innerHeight, 1);
  await settle();
}

/** The band a raised keyboard leaves: `vv` px ending at the bottom of the field holding the typing (iOS pans the
 *  visual viewport to show the focused field and no further). */
function band(field: HTMLElement, vv: number): { top: number; bottom: number } {
  const bottom = field.getBoundingClientRect().bottom;
  return { top: bottom - vv, bottom };
}

function inBand(el: Element, b: { top: number; bottom: number }, what: string): void {
  const r = el.getBoundingClientRect();
  expect(r.top, `${what} top`).toBeGreaterThanOrEqual(b.top - 0.5);
  expect(r.bottom, `${what} bottom`).toBeLessThanOrEqual(b.bottom + 0.5);
}

/** The composer whole in the band: its box starts inside it and its text box ends it (the row of pills
 *  under the text stays under the keyboard, as the bar's own band model has it, 26-dock.css). */
function composerInBand(
  box: Element,
  input: HTMLElement,
  b: { top: number; bottom: number },
): void {
  expect(box.getBoundingClientRect().top, "the composer's top").toBeGreaterThanOrEqual(b.top - 0.5);
  inBand(input, b, "the message box");
}

function shown(el: Element): boolean {
  return el.checkVisibility();
}

function foldToggle(): HTMLElement {
  return document.querySelector<HTMLElement>("#run-bar-fold .tracker-toggle")!;
}

describe("the chat's bar while the composer holds the typing under a soft keyboard", () => {
  for (const open of [false, true]) {
    const strip = open ? "open" : "folded";
    it(`steps the holding area aside, then brings it back with the run strip still ${strip}`, async () => {
      const chat = await mountChat(390, 844, open);
      expect(shown(chat.area), "the holding area before the keyboard").toBe(true);
      chat.input.focus();
      await keyboard(480);

      expect(shown(chat.area), "the holding area aside").toBe(false);
      expect(shown(chat.input), "the message box").toBe(true);
      composerInBand(document.querySelector("#prompt-box")!, chat.input, band(chat.input, 480));

      await keyboard(null);
      expect(shown(chat.area), "the holding area back").toBe(true);
      expect(document.querySelector("#run-bar")!.hasAttribute("data-folded"), "the fold").toBe(
        !open,
      );
      expect(foldToggle().getAttribute("aria-expanded"), "the toggle's state").toBe(String(open));
      expect(shown(document.querySelector("#steer-stack > li")!), "a queued row back").toBe(true);
    });
  }

  for (const [w, h, vv] of [
    [390, 844, 480],
    [844, 390, 200],
  ] as const) {
    it(`keeps the slash menu and the composer inside the band at ${String(w)}x${String(h)}, the keyboard leaving ${String(vv)}px`, async () => {
      const chat = await mountChat(w, h, true);
      chat.input.focus();
      openMenu(chat.menu, 12);
      await keyboard(vv);

      expect(shown(chat.area), "the holding area aside").toBe(false);
      expect(shown(chat.menu), "the slash menu").toBe(true);
      const b = band(chat.input, vv);
      inBand(chat.menu, b, "the slash menu");
      composerInBand(document.querySelector("#prompt-box")!, chat.input, b);
    });
  }

  // The `#` menu opens anywhere in a draft, so the draft above the band's end can be several lines.
  it("keeps the slash menu inside the band over a three-line draft at 844x390, the keyboard leaving 200px", async () => {
    const chat = await mountChat(844, 390, true);
    chat.input.focus();
    chat.input.value = "check the build\nthen the linker\nand #";
    chat.input.dispatchEvent(new Event("input"));
    openMenu(chat.menu, 12);
    await keyboard(200);

    const line = parseFloat(getComputedStyle(chat.input).lineHeight);
    expect(chat.input.getBoundingClientRect().height, "the draft's three lines").toBeGreaterThan(
      3 * line,
    );
    expect(shown(chat.menu), "the slash menu").toBe(true);
    const b = band(chat.input, 200);
    inBand(chat.menu, b, "the slash menu");
    composerInBand(document.querySelector("#prompt-box")!, chat.input, b);
  });

  it("brings the holding area back when the typing moves to a text field outside the bar", async () => {
    const chat = await mountChat(390, 844, false);
    chat.input.focus();
    await keyboard(480);
    expect(shown(chat.area), "aside while the composer holds the typing").toBe(false);

    stray = document.createElement("input");
    stray.type = "search";
    document.body.append(stray);
    stray.focus();
    await settle();
    expect(shown(chat.area), "back with the typing elsewhere, the keyboard still up").toBe(true);
  });

  it("keeps the holding area aside when a button in the bar takes focus", async () => {
    const chat = await mountChat(390, 844, false);
    chat.input.focus();
    await keyboard(480);
    document.querySelector<HTMLButtonElement>("#send-btn")!.focus();
    await settle();
    expect(shown(chat.area), "a pressed button reflows nothing").toBe(false);
  });

  it("leaves the holding area where the keyboard rises for nothing in the bar", async () => {
    const chat = await mountChat(390, 844, false);
    stray = document.createElement("input");
    document.body.append(stray);
    stray.focus();
    await keyboard(480);
    expect(shown(chat.area)).toBe(true);
  });

  it("keeps today's question-card rule: the strip aside, the queued rows shown", async () => {
    const chat = await mountChat(390, 844, false);
    chat.input.focus();
    pushDecision({
      kind: "user_input",
      chatID: "c1",
      requestID: 1,
      payload: { request_id: 1, question: "Which branch?", options: [] },
      submit: () => Promise.resolve("answered"),
    });
    await settle();
    chat.input.focus();
    await keyboard(480);

    expect(chat.bar.dataset["typing"], "the composer holds the typing").toBe("composer");
    expect(shown(chat.area), "the holding area beside the card").toBe(true);
    expect(shown(document.querySelector("#steer-stack > li")!), "a queued row").toBe(true);
    expect(shown(chat.area.querySelector(".tracker-host")!), "the run strip aside").toBe(false);
  });
});

describe("the run tab's bar while the run composer holds the typing under a soft keyboard", () => {
  async function mountRun(): Promise<{ input: HTMLTextAreaElement; runView: HTMLElement }> {
    await phone(390, 844);
    const root = mountView(844, '<div id="run-view"', "<!-- One Kiro spec");
    const runView = root.querySelector<HTMLElement>("#run-view")!;
    runView.classList.remove("hidden");
    view = buildExecPage({
      emptyNote: () => "",
      dock: runView.querySelector<HTMLElement>("#run-exec-dock")!,
      controls: () => document.createElement("span"),
      follow: "newest",
    });
    runView.querySelector("#run-body")!.append(view.root);
    view.render({
      label: "nightly",
      state: "running",
      nodes: ["a", "b"].map((id, i) => ({
        path: `root/${id}`,
        label: id,
        kind: "step",
        state: i === 0 ? "ok" : "running",
        children: [],
      })),
      live: true,
    });
    queueSteers(runView.querySelector<HTMLUListElement>("#run-steer-stack")!, 2);
    mountHoldingArea(runView.querySelector<HTMLElement>("#run-holding-area")!);
    mountRunDecisionDock(runView.querySelector<HTMLElement>("#run-dock")!, () => "r1");
    await settle();
    return { input: runView.querySelector<HTMLTextAreaElement>("#run-composer-input")!, runView };
  }

  it("steps the run strip and the steer rows aside, then brings both back", async () => {
    const { input, runView } = await mountRun();
    const strip = runView.querySelector("#run-exec-dock")!;
    const area = runView.querySelector("#run-holding-area")!;
    expect(shown(strip), "the run strip before the keyboard").toBe(true);
    expect(shown(area), "the steer rows before the keyboard").toBe(true);

    input.focus();
    await keyboard(480);
    expect(shown(strip), "the run strip aside").toBe(false);
    expect(shown(area), "the steer rows aside").toBe(false);
    expect(shown(input), "the run composer").toBe(true);
    composerInBand(runView.querySelector("#run-composer")!, input, band(input, 480));

    await keyboard(null);
    expect(shown(strip), "the run strip back").toBe(true);
    expect(shown(area), "the steer rows back").toBe(true);
  });
});
