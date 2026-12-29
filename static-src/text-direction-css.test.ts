// Hebrew and Arabic text reads in its own direction: each rendered block and the message box take theirs from their
// own words, while code and tables keep the page's.
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import indexHtml from "../static/index.html?raw";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { renderMarkdownInto } from "./markdown.js";

let style: HTMLStyleElement;
let host: HTMLElement;

beforeAll(() => {
  style = mountAppCSS();
  host = document.createElement("div");
  host.className = "message assistant";
  document.body.append(host);
});
afterAll(() => {
  style.remove();
  host.remove();
});

/** Whether the words of `el` sit nearer the right edge of its box than the left one. */
function readsFromTheRight(el: Element): boolean {
  const words = document.createRange();
  words.selectNodeContents(el);
  const box = el.getBoundingClientRect();
  const text = words.getBoundingClientRect();
  return box.right - text.right < text.left - box.left;
}

describe("text in its own direction", () => {
  it("lays each Hebrew block out from the right and an English one from the left", () => {
    renderMarkdownInto(host, "# שלום\n\nשלום\n\n> שלום\n\n- שלום\n\nHello");
    for (const tag of ["h2", "p", "blockquote p", "li"]) {
      const el = host.querySelector(tag);
      expect(el !== null && readsFromTheRight(el), tag).toBe(true);
    }
    const english = [...host.querySelectorAll("p")].at(-1);
    expect(english?.textContent).toBe("Hello");
    expect(english !== undefined && readsFromTheRight(english)).toBe(false);
  });

  it("lays out each line of a sent prompt by its own words", () => {
    host.replaceChildren();
    for (const words of ["שלום", "Hello"]) {
      const prompt = document.createElement("div");
      prompt.className = "turn-req-text";
      prompt.textContent = words;
      host.append(prompt);
    }
    const [hebrew, english] = host.querySelectorAll(".turn-req-text");
    expect(hebrew !== undefined && readsFromTheRight(hebrew)).toBe(true);
    expect(english !== undefined && readsFromTheRight(english)).toBe(false);
  });

  it("leaves code and tables as they are", () => {
    renderMarkdownInto(host, "```\nשלום\n```\n\n| a |\n| - |\n| שלום |");
    for (const tag of ["pre", "code", "td"]) {
      const el = host.querySelector(tag);
      expect(el === null ? null : getComputedStyle(el).unicodeBidi, tag).not.toBe("plaintext");
      expect(el, tag).not.toBeNull();
    }
  });

  it("lets the message box follow what is typed", () => {
    const page = new DOMParser().parseFromString(indexHtml, "text/html");
    expect(page.getElementById("prompt-input")?.getAttribute("dir")).toBe("auto");
  });
});
