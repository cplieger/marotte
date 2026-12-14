// Reading and driving the Bot setup screens as a person does: by what is visible and by the names controls carry.
// The caller mocks `../transport.js` and installs `bot-server.ts`'s answers.
import { expect, vi } from "vitest";
import { openBotSetup } from "../bot-setup.js";
import { setPainted, setSessions } from "../store.js";
import { STARTER, checkIn, rule, server, session, setupOf } from "./bot-server.js";
import type { BotSetup, Rule } from "../wire/types.gen.js";

export const page = (): HTMLElement => document.getElementById("bot-advanced") as HTMLElement;
export const simple = (): HTMLElement => document.getElementById("bot-setup") as HTMLElement;

export function visible(el: Element | null | undefined): el is HTMLElement {
  for (let at: Element | null = el ?? null; at !== null; at = at.parentElement) {
    if (at instanceof HTMLElement && (at.hidden || at.classList.contains("hidden"))) {
      return false;
    }
  }
  return el !== null && el !== undefined;
}

export const pageShown = (): boolean => visible(page());
export const simpleShown = (): boolean => visible(simple());

/** An element's accessible name: its aria-labelledby targets, its aria-label, else its text. */
export function nameOf(el: Element): string {
  const by = el.getAttribute("aria-labelledby");
  if (by !== null) {
    return by
      .split(/\s+/)
      .map((id) => document.getElementById(id)?.textContent.trim() ?? "")
      .join(" ");
  }
  return el.getAttribute("aria-label") ?? el.textContent.trim();
}

export function buttons(root: Element, name: string): HTMLButtonElement[] {
  return [...root.querySelectorAll<HTMLButtonElement>("button")].filter(
    (b) => visible(b) && nameOf(b) === name,
  );
}

export function button(name: string, root: Element = page()): HTMLButtonElement {
  const [b] = buttons(root, name);
  if (b === undefined) {
    throw new Error(`no visible button "${name}"`);
  }
  return b;
}

/** The visible form control `root` labels `name`, by its <label> or its aria-label. */
export function field<T extends HTMLElement = HTMLInputElement>(
  name: string,
  root: Element = page(),
): T {
  const found = [...root.querySelectorAll<HTMLElement>("input, textarea, select")].find((c) => {
    const labelled = (c as HTMLInputElement).labels?.[0]?.textContent.trim();
    return visible(c) && (labelled === name || c.getAttribute("aria-label") === name);
  });
  if (found === undefined) {
    throw new Error(`no visible field "${name}"`);
  }
  return found as T;
}

/** The texts of the elements `el` names in `attr`. */
export function described(el: Element, attr = "aria-describedby"): string[] {
  return (el.getAttribute(attr) ?? "")
    .split(/\s+/)
    .filter((id) => id !== "")
    .map((id) => document.getElementById(id)?.textContent.trim() ?? "");
}

export function type(control: HTMLInputElement | HTMLTextAreaElement, text: string): void {
  control.value = text;
  control.dispatchEvent(new Event("input", { bubbles: true }));
  control.dispatchEvent(new Event("change", { bubbles: true }));
}

export function pick(select: HTMLSelectElement, value: string): void {
  select.value = value;
  select.dispatchEvent(new Event("change", { bubbles: true }));
}

export function blur(control: HTMLElement): void {
  control.dispatchEvent(new FocusEvent("blur"));
  control.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
}

export const unsaved = (): string =>
  page().querySelector(".bot-adv-unsaved")?.textContent.trim() ?? "";

/** The polite live region `mountLiveRegions` mounted, never a status line an authored view carries. */
export const announced = (): string =>
  document.querySelector('.uip-visually-hidden[role="status"]')?.textContent ?? "";

/** The labels of the open menu's items, each with its disabled state and description. */
/** A menu item's accessible name: its `aria-labelledby` text, else its own text. */
function itemName(b: HTMLElement): string {
  return b.hasAttribute("aria-labelledby")
    ? described(b, "aria-labelledby").join(" ")
    : b.textContent.trim();
}

export function menuItems(): { label: string; disabled: boolean; description: string }[] {
  const menu = document.querySelector<HTMLElement>('[role="menu"]');
  if (menu === null) {
    throw new Error("no menu is open");
  }
  return [...menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].map((b) => ({
    label: itemName(b),
    disabled: b.getAttribute("aria-disabled") === "true" || b.disabled,
    description: described(b).join(" "),
  }));
}

export function chooseMenuItem(label: string): void {
  const item = [
    ...document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitem"]'),
  ].find((b) => itemName(b) === label);
  if (item === undefined) {
    throw new Error(`no menu item "${label}"`);
  }
  item.click();
}

export async function showDraft(rules: Rule[] = [STARTER]): Promise<void> {
  server.setup = setupOf("draft", rules);
  setSessions([session("c-draft", "draft"), session("c-other")]);
  setPainted("c-draft");
  await vi.waitFor(() => {
    expect(simple().querySelector("a.bot-setup-advanced")).not.toBeNull();
    expect(simple().hasAttribute("aria-busy")).toBe(false);
  });
}

async function showBot(rules: Rule[], over: Partial<BotSetup> = {}): Promise<void> {
  server.setup = setupOf("active", rules, over);
  setSessions([session("c-bot", "active"), session("c-other")]);
  setPainted("c-bot");
  openBotSetup("c-bot");
  await vi.waitFor(() => {
    expect(simple().querySelector("a.bot-setup-advanced")).not.toBeNull();
    expect(simple().hasAttribute("aria-busy")).toBe(false);
  });
}

export async function followAdvanced(): Promise<void> {
  (simple().querySelector("a.bot-setup-advanced") as HTMLAnchorElement).click();
  await vi.waitFor(() => {
    expect(pageShown()).toBe(true);
    expect(page().getAttribute("aria-busy")).toBe("false");
  });
}

export async function openBotPage(
  rules: Rule[] = [rule("R1", checkIn())],
  over: Partial<BotSetup> = {},
): Promise<void> {
  await showBot(rules, over);
  await followAdvanced();
}

/** Make the next file dialog choose `file`, as the browser hands a pick over; answers the inputs it opened. */
export function pickWith(file: File): HTMLInputElement[] {
  const opened: HTMLInputElement[] = [];
  const real = HTMLInputElement.prototype.click;
  vi.spyOn(HTMLInputElement.prototype, "click").mockImplementation(function (
    this: HTMLInputElement,
  ) {
    if (this.type !== "file") {
      real.call(this);
      return;
    }
    opened.push(this);
    const dt = new DataTransfer();
    dt.items.add(file);
    this.files = dt.files;
    this.dispatchEvent(new Event("change"));
  });
  return opened;
}
