// The chat toolbar's More menu: which actions the bar keeps either side of its switch width, and the menu that
// stands in for the app-wide tools. The bar is the shipped markup, so a tool added to the page is held to it.
import { describe, it, expect, afterEach, vi } from "vitest";
import { userEvent } from "vitest/browser";
import indexHtml from "../static/index.html?raw";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { initKeyboardShortcuts, registeredShortcuts, type ShortcutBinding } from "./keys.js";
import { initToolbarMore, toolbarHome } from "./toolbar-more.js";

/** The app-wide tools, in the bar's order. */
const TOOLS = ["files-btn", "git-btn", "shell-btn", "docs-btn", "settings-btn"];

let styleEl: HTMLStyleElement | null = null;
let app: HTMLElement | null = null;

afterEach(() => {
  const open = document.querySelector<HTMLElement>('#toolbar-more[aria-expanded="true"]');
  open?.click();
  for (const menu of document.querySelectorAll(".tab-context-menu")) {
    menu.remove();
  }
  app?.remove();
  app = null;
  styleEl?.remove();
  styleEl = null;
  document.documentElement.removeAttribute("data-pointer");
});

/** The shipped bar in a chat area `width` wide, on the touch tier, with More bound. The viewport stays the project's
 *  1280px desktop, so the sidebar's menu button is not in the row. */
function mountBar(width: string): HTMLElement {
  styleEl = mountAppCSS();
  const bar = new DOMParser()
    .parseFromString(indexHtml, "text/html")
    .querySelector(".chat-toolbar");
  expect(bar, "static/index.html has a .chat-toolbar").not.toBeNull();
  app = document.createElement("div");
  app.id = "app";
  const area = document.createElement("main");
  area.id = "chat-area";
  area.style.setProperty("inline-size", width);
  area.append(document.importNode(bar!, true));
  app.append(area);
  document.body.append(app);
  document.documentElement.setAttribute("data-pointer", "coarse");
  initToolbarMore();
  return area.querySelector<HTMLElement>(".chat-toolbar")!;
}

function more(): HTMLButtonElement {
  const btn = document.querySelector<HTMLButtonElement>("#toolbar-more");
  expect(btn, "the bar has More").not.toBeNull();
  return btn!;
}

function shownActions(bar: HTMLElement): string[] {
  return [...bar.querySelectorAll<HTMLElement>(":scope > button")]
    .filter((b) => b.checkVisibility())
    .map((b) => b.id);
}

function rows(): HTMLElement[] {
  return [
    ...document.querySelectorAll<HTMLElement>(
      ".tab-context-menu:not(.is-leaving) .tab-context-item",
    ),
  ];
}

function row(label: string): HTMLElement {
  const found = rows().find((r) =>
    r.querySelector(".tab-context-label")?.textContent?.startsWith(label),
  );
  expect(found, `a "${label}" row`).toBeDefined();
  return found!;
}

describe("the bar's actions either side of the switch width", () => {
  it("keeps every app-wide tool on the bar where the chat area is 620px wide", () => {
    // 620px is the widest bar, 392px, plus the median real chat name, 228px.
    expect(shownActions(mountBar("620px"))).toEqual(["find-btn", ...TOOLS]);
  });

  it("moves the app-wide tools into More below 620px, on a desktop viewport too", () => {
    // The switch reads the chat area's width alone, so a narrow window on a desktop gets the phone's bar.
    expect(shownActions(mountBar("619px"))).toEqual(["find-btn", "toolbar-more"]);
  });

  it("keeps the view's own actions on the bar beside More", () => {
    const bar = mountBar("390px");
    bar.querySelector("#bot-pause-btn")?.classList.remove("hidden");
    expect(shownActions(bar)).toEqual(["bot-pause-btn", "find-btn", "toolbar-more"]);
  });
});

describe("the More menu", () => {
  it("holds every app-wide tool, each with its icon, its label and its shortcut", async () => {
    mountBar("390px");
    await userEvent.click(more());
    const shown = rows().map((r) => ({
      label: r.querySelector(".tab-context-label")?.textContent,
      icon: r.querySelector(".tab-context-icon svg") !== null,
      key: r.querySelector(".tab-context-key")?.textContent ?? null,
    }));
    // The shortcuts are keys.ts's bindings; Kiro docs has none.
    expect(shown).toEqual([
      { label: "File browser", icon: true, key: "Ctrl+Shift+F" },
      { label: "Toggle git", icon: true, key: "Ctrl+Shift+G" },
      { label: "Toggle shell", icon: true, key: "Ctrl+/" },
      { label: "Kiro docs", icon: true, key: null },
      { label: "Settings", icon: true, key: "Ctrl+," },
    ]);
    expect(document.querySelector('[role="menu"]')?.getAttribute("aria-label")).toBe("More tools");
  });

  it("opens under More, aligned to its end edge", async () => {
    mountBar("390px");
    await userEvent.click(more());
    const menu = document.querySelector<HTMLElement>(".tab-context-menu")!.getBoundingClientRect();
    const btn = more().getBoundingClientRect();
    expect(menu.top, "below the button").toBeGreaterThanOrEqual(btn.bottom);
    expect(menu.right, "on the button's end edge").toBeCloseTo(btn.right, 0);
  });

  it("takes focus from the keyboard to its first row, and Escape gives it back to More", async () => {
    mountBar("390px");
    more().focus();
    await userEvent.keyboard("{Enter}");
    expect(more().getAttribute("aria-expanded")).toBe("true");
    expect(document.activeElement, "focus on the first row").toBe(row("File browser"));

    await userEvent.keyboard("{Escape}");
    expect(rows(), "closed").toEqual([]);
    expect(more().getAttribute("aria-expanded")).toBe("false");
    expect(document.activeElement, "focus back on More").toBe(more());
  });

  it("presses the tool a row names, closes, and gives focus back to More", async () => {
    mountBar("390px");
    let presses = 0;
    document.getElementById("shell-btn")?.addEventListener("click", () => {
      presses++;
    });
    await userEvent.click(more());
    await userEvent.click(row("Toggle shell"));
    expect(presses).toBe(1);
    expect(rows(), "closed").toEqual([]);
    expect(document.activeElement).toBe(more());
  });

  it("closes when More is pressed again", async () => {
    mountBar("390px");
    await userEvent.click(more());
    expect(rows()).toHaveLength(TOOLS.length);
    await userEvent.click(more());
    expect(rows(), "closed").toEqual([]);
    expect(more().getAttribute("aria-expanded")).toBe("false");
  });

  it("checks the row of a tool whose view is open", async () => {
    mountBar("390px");
    document.getElementById("settings-btn")?.setAttribute("aria-pressed", "true");
    await userEvent.click(more());
    expect(row("Settings").getAttribute("role")).toBe("menuitemcheckbox");
    expect(row("Settings").getAttribute("aria-checked")).toBe("true");
    expect(row("File browser").getAttribute("aria-checked")).toBe("false");
  });

  it("carries the Git button's dirty dot on More and on the Git row", async () => {
    mountBar("390px");
    const dot = (): string => getComputedStyle(more(), "::before").content;
    expect(dot(), "no dot on a clean repo").toBe("none");
    document.getElementById("git-badge")?.classList.remove("hidden");
    expect(dot(), "a dot on a dirty repo").not.toBe("none");
    await userEvent.click(more());
    expect(row("Toggle git").querySelector(".tab-context-icon > .git-badge")).not.toBeNull();
    expect(document.querySelectorAll('[id="git-badge"]'), "the copy drops the id").toHaveLength(1);
  });
});

describe("the More menu over a chat area resized without the window", () => {
  // A sidebar resize changes the chat area alone, which no window or viewport resize reports.
  function resizeArea(bar: HTMLElement, width: string): void {
    bar.parentElement?.style.setProperty("inline-size", width);
  }

  it("moves with More as the chat area narrows", async () => {
    const bar = mountBar("390px");
    await userEvent.click(more());
    const menu = document.querySelector<HTMLElement>(".tab-context-menu")!;
    resizeArea(bar, "340px");
    await vi.waitUntil(
      () => Math.abs(menu.getBoundingClientRect().right - more().getBoundingClientRect().right) < 1,
      { timeout: 1000 },
    );
    expect(rows(), "still open").toHaveLength(TOOLS.length);
  });

  it("closes once the chat area is wide enough to hide More", async () => {
    const bar = mountBar("390px");
    await userEvent.click(more());
    resizeArea(bar, "700px");
    await vi.waitUntil(() => rows().length === 0, { timeout: 1000 });
    expect(more().checkVisibility(), "More is hidden").toBe(false);
    expect(more().getAttribute("aria-expanded")).toBe("false");
  });
});

describe("the control standing for a toolbar button", () => {
  it("is More while the button is in More's menu", () => {
    mountBar("390px");
    expect(toolbarHome(document.getElementById("shell-btn")!)).toBe(more());
  });

  it("is the button while the bar shows it", () => {
    mountBar("900px");
    const shell = document.getElementById("shell-btn")!;
    expect(toolbarHome(shell)).toBe(shell);
  });
});

describe("the bar's shortcut hints", () => {
  /** A binding in `aria-keyshortcuts` form, which names Ctrl as `Control` and a letter in capitals. */
  function ariaChord(b: ShortcutBinding): string {
    const key = b.key.length === 1 ? b.key.toUpperCase() : b.key;
    return `Control+${b.shift ? "Shift+" : ""}${key}`;
  }

  // Last in the file: keys.ts's document keydown listener stays bound once installed.
  it("are keys.ts's bindings, and each Panels binding is on exactly one button", () => {
    const noop = (): void => undefined;
    initKeyboardShortcuts({
      newChat: noop,
      toggleShell: noop,
      toggleFiles: noop,
      toggleGit: noop,
      toggleSettings: noop,
      sendMessage: noop,
      showShortcuts: noop,
    });
    const bound = registeredShortcuts();
    const hints = [...mountBar("620px").querySelectorAll(":scope > [aria-keyshortcuts]")].map((b) =>
      b.getAttribute("aria-keyshortcuts"),
    );
    expect(hints.length, "the bar names shortcuts").toBeGreaterThan(0);
    expect(bound.map(ariaChord)).toEqual(expect.arrayContaining(hints));
    for (const b of bound.filter((x) => x.group === "Panels")) {
      expect(
        hints.filter((h) => h === ariaChord(b)),
        ariaChord(b),
      ).toHaveLength(1);
    }
  });
});
