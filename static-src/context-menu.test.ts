// A disabled item stays in the menu and its roving focus (WAI-ARIA menu pattern), and a click on it keeps the menu open.
import { describe, it, expect, vi, afterEach } from "vitest";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { showContextMenu } from "./context-menu.js";

let dismiss: (() => void) | null = null;

afterEach(() => {
  dismiss?.();
  dismiss = null;
});

function items(): HTMLButtonElement[] {
  return [...document.querySelectorAll<HTMLButtonElement>(".tab-context-item")];
}

describe("a disabled context-menu item", () => {
  it("stays in the menu as a focusable item marked unavailable", () => {
    dismiss = showContextMenu(
      [
        { label: "Move up", disabled: true, action: vi.fn() },
        { label: "Move down", action: vi.fn() },
      ],
      { x: 10, y: 10 },
    );
    const [up, down] = items();
    expect(up?.getAttribute("aria-disabled")).toBe("true");
    expect(up?.disabled, "focusable, so not the disabled attribute").toBe(false);
    expect(down?.hasAttribute("aria-disabled")).toBe(false);
  });

  it("does nothing on a click and leaves the menu open", () => {
    const action = vi.fn();
    dismiss = showContextMenu([{ label: "Move up", disabled: true, action }], { x: 10, y: 10 });
    items()[0]?.click();
    expect(action).not.toHaveBeenCalled();
    expect(items()).toHaveLength(1);
  });

  it("runs an enabled item and closes the menu", () => {
    const action = vi.fn();
    dismiss = showContextMenu([{ label: "Move down", action }], { x: 10, y: 10 });
    items()[0]?.click();
    expect(action).toHaveBeenCalledTimes(1);
    expect(items()).toHaveLength(0);
  });
});

describe("the element a context menu belongs to", () => {
  let owners: HTMLElement[] = [];
  afterEach(() => {
    for (const o of owners) {
      o.remove();
    }
    owners = [];
  });
  function owner(): HTMLButtonElement {
    const b = document.createElement("button");
    document.body.append(b);
    owners.push(b);
    return b;
  }

  it("carries data-menu-open while its menu shows and loses it on Escape", () => {
    const row = owner();
    dismiss = showContextMenu(
      [{ label: "Reopen", action: vi.fn() }],
      { x: 10, y: 10 },
      { returnFocus: row },
    );
    expect(row.hasAttribute("data-menu-open")).toBe(true);
    document.activeElement?.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }),
    );
    expect(row.hasAttribute("data-menu-open")).toBe(false);
  });

  it("moves to the next menu's element when that menu replaces it", () => {
    const first = owner();
    const second = owner();
    showContextMenu(
      [{ label: "Rename", action: vi.fn() }],
      { x: 10, y: 10 },
      { returnFocus: first },
    );
    dismiss = showContextMenu(
      [{ label: "Reopen", action: vi.fn() }],
      { x: 40, y: 40 },
      { returnFocus: second },
    );
    expect(first.hasAttribute("data-menu-open")).toBe(false);
    expect(second.hasAttribute("data-menu-open")).toBe(true);
  });
});

describe("a second context menu", () => {
  it("closes the open one, so one menu shows", () => {
    const first = vi.fn();
    showContextMenu([{ label: "Rename", action: first }], { x: 10, y: 10 });
    dismiss = showContextMenu([{ label: "Reopen", action: vi.fn() }], { x: 40, y: 40 });
    const open = [...document.querySelectorAll(".tab-context-menu")].filter(
      (m) => !m.classList.contains("is-leaving"),
    );
    expect(open).toHaveLength(1);
    expect(items().map((b) => b.textContent)).toEqual(["Reopen"]);
  });
});

describe("a menu taller than the room beside its point", () => {
  it("stays on screen and scrolls", () => {
    const css = mountAppCSS();
    const many = Array.from({ length: 60 }, (_, i) => ({
      label: `Slot ${String(i)}`,
      action: vi.fn(),
    }));
    dismiss = showContextMenu(many, { x: 10, y: Math.round(window.innerHeight / 2) });
    const menu = document.querySelector<HTMLElement>(".tab-context-menu");
    const box = menu?.getBoundingClientRect();
    expect(box?.top).toBeGreaterThanOrEqual(0);
    expect(box?.bottom).toBeLessThanOrEqual(window.innerHeight);
    expect(menu?.scrollHeight).toBeGreaterThan(menu?.clientHeight ?? Infinity);
    css.remove();
  });

  it("opened at the viewport's last pixel keeps the edge margin at both ends", () => {
    const css = mountAppCSS();
    const many = Array.from({ length: 60 }, (_, i) => ({
      label: `Slot ${String(i)}`,
      action: vi.fn(),
    }));
    dismiss = showContextMenu(many, { x: 10, y: window.innerHeight });
    const box = document.querySelector(".tab-context-menu")?.getBoundingClientRect();
    expect(box?.top).toBeGreaterThanOrEqual(8);
    expect(box?.bottom).toBeLessThanOrEqual(window.innerHeight - 8);
    css.remove();
  });

  it("near the top fills the roomier side below its point", () => {
    const css = mountAppCSS();
    const many = Array.from({ length: 60 }, (_, i) => ({
      label: `Slot ${String(i)}`,
      action: vi.fn(),
    }));
    dismiss = showContextMenu(many, { x: 10, y: 40 });
    const box = document.querySelector(".tab-context-menu")?.getBoundingClientRect();
    expect(box?.height).toBeGreaterThan(window.innerHeight / 2);
    expect(box?.bottom).toBeLessThanOrEqual(window.innerHeight);
    css.remove();
  });
});

describe("a menu on a viewport that changes", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  function openWithOwner(): HTMLButtonElement {
    const owner = document.createElement("button");
    document.body.append(owner);
    dismiss = showContextMenu(
      [{ label: "Move down", action: vi.fn() }],
      { x: 10, y: 10 },
      {
        returnFocus: owner,
      },
    );
    expect(document.activeElement).toBe(items()[0]);
    return owner;
  }

  function resizeTo(change: { width?: number; height?: number; scale?: number }): void {
    const vp = window.visualViewport;
    if (vp === null) {
      throw new Error("no visualViewport");
    }
    for (const [key, value] of Object.entries(change)) {
      vi.spyOn(vp, key as "width" | "height" | "scale", "get").mockReturnValue(value);
    }
    vp.dispatchEvent(new Event("resize"));
  }

  it.each([
    ["rotated", { width: 300 }],
    ["zoomed", { scale: 2 }],
    ["made shorter", { height: 200 }],
  ])("closes when the viewport is %s, and gives focus back", (_how, change) => {
    const owner = openWithOwner();
    resizeTo(change);
    expect(items()).toHaveLength(0);
    expect(document.activeElement).toBe(owner);
    owner.remove();
  });

  it("stays open when the viewport only grows taller, as when an on-screen keyboard hides", () => {
    const owner = openWithOwner();
    resizeTo({ height: (window.visualViewport?.height ?? 0) + 300 });
    expect(items()).toHaveLength(1);
    expect(document.activeElement).toBe(items()[0]);
    owner.remove();
  });

  it("keeps a long label inside a bounded width, wrapped", () => {
    const css = mountAppCSS();
    dismiss = showContextMenu(
      [{ label: `After “${"x".repeat(300)}” in “${"long words ".repeat(30)}”`, action: vi.fn() }],
      { x: 10, y: 10 },
    );
    const menu = document.querySelector<HTMLElement>(".tab-context-menu");
    const box = menu?.getBoundingClientRect();
    expect(box?.width).toBeLessThanOrEqual(384);
    expect(menu?.scrollWidth).toBeLessThanOrEqual(menu?.clientWidth ?? 0);
    css.remove();
  });
});

describe("a context menu's focus and name", () => {
  it("closes when a key moves focus to something outside it", () => {
    const outside = document.createElement("button");
    document.body.append(outside);
    dismiss = showContextMenu([{ label: "Move down", action: vi.fn() }], { x: 10, y: 10 });
    expect(items()).toHaveLength(1);
    items()[0]?.dispatchEvent(new KeyboardEvent("keydown", { key: "Tab", bubbles: true }));
    outside.focus();
    expect(items()).toHaveLength(0);
    expect(document.activeElement).toBe(outside);
    outside.remove();
  });

  it("is named by its label", () => {
    dismiss = showContextMenu(
      [{ label: "Move down", action: vi.fn() }],
      { x: 10, y: 10 },
      {
        label: "Move st:a to",
      },
    );
    expect(document.querySelector('[role="menu"]')?.getAttribute("aria-label")).toBe(
      "Move st:a to",
    );
  });
});

describe("a context menu item's icon, shortcut and state", () => {
  it("shows a shortcut in the shortcut sheet's keycaps and announces it", () => {
    dismiss = showContextMenu(
      [{ label: "File browser", shortcut: "Control+Shift+F", action: vi.fn() }],
      { x: 10, y: 10 },
    );
    expect(items()[0]?.querySelector(".tab-context-key")?.textContent).toBe("Ctrl+Shift+F");
    expect(items()[0]?.getAttribute("aria-keyshortcuts")).toBe("Control+Shift+F");
  });

  it("draws an icon before the label, hidden from assistive tech", () => {
    const icon = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    dismiss = showContextMenu([{ label: "Settings", icon, action: vi.fn() }], { x: 10, y: 10 });
    const glyph = items()[0]?.firstElementChild;
    expect(glyph?.firstElementChild).toBe(icon);
    expect(glyph?.getAttribute("aria-hidden")).toBe("true");
  });

  it("makes a toggle a menuitemcheckbox carrying its state, and leaves a plain item a menuitem", () => {
    dismiss = showContextMenu(
      [
        { label: "Toggle shell", checked: true, action: vi.fn() },
        { label: "Toggle git", checked: false, action: vi.fn() },
        { label: "Kiro docs", action: vi.fn() },
      ],
      { x: 10, y: 10 },
    );
    expect(items().map((b) => [b.getAttribute("role"), b.getAttribute("aria-checked")])).toEqual([
      ["menuitemcheckbox", "true"],
      ["menuitemcheckbox", "false"],
      ["menuitem", null],
    ]);
  });
});

describe("a context menu under an element", () => {
  it("opens below the element and marks it a menu's expanded trigger until it closes", () => {
    const css = mountAppCSS();
    const trigger = document.createElement("button");
    trigger.textContent = "More";
    document.body.append(trigger);
    try {
      const close = showContextMenu([{ label: "Settings", action: vi.fn() }], trigger);
      expect(trigger.getAttribute("aria-expanded")).toBe("true");
      expect(trigger.getAttribute("aria-haspopup"), "the menu's role").toBe("menu");
      const menu = document.querySelector<HTMLElement>(".tab-context-menu");
      expect(menu?.getBoundingClientRect().top).toBeGreaterThanOrEqual(
        trigger.getBoundingClientRect().bottom,
      );
      close();
      expect(trigger.getAttribute("aria-expanded")).toBe("false");
    } finally {
      trigger.remove();
      css.remove();
    }
  });
});
