import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

const html = readFileSync("../static/index.html", "utf8");

/** A button's words as a reader sees them, empty when the page has no such button. */
function wordsOf(id: string): string {
  const inner = new RegExp(`<button[^>]*\\bid="${id}"[^>]*>(.*?)</button>`, "s").exec(html)?.[1];
  return (inner ?? "").replaceAll(/<[^>]+>/g, " ").trim();
}

describe("the sign-in window", () => {
  // A Kiro account made with Google or GitHub is another account than a Builder ID opened with them.
  it("names AWS Builder ID alone on the button that opens it", () => {
    expect(wordsOf("modal-login-free")).toContain("AWS Builder ID");
    expect(wordsOf("modal-login-free")).not.toMatch(/google|github/i);
  });

  it("names IAM Identity Center on the button that asks for a start URL", () => {
    expect(wordsOf("modal-login-sso")).toContain("Identity Center");
  });
});
