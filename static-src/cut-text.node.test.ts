import { describe, expect, it } from "vitest";
import { cutText } from "./cut-text.js";

describe("cutText", () => {
  it.each([
    ["a family joined from three", "\u{1F468}\u200D\u{1F469}\u200D\u{1F467}"],
    ["a flag", "\u{1F1EB}\u{1F1F7}"],
    ["a skin tone", "\u{1F44D}\u{1F3FD}"],
    ["a combining mark", "e\u0301"],
  ])("counts %s as one sign and never cuts inside it", (_, sign) => {
    expect(cutText(`ab${sign}cd`, 3)).toBe(`ab${sign}…`);
    expect(cutText(`ab${sign}cd`, 2)).toBe("ab…");
    expect(cutText(`ab${sign}`, 3)).toBe(`ab${sign}`);
  });

  it("drops the space before the ellipsis", () => {
    expect(cutText("one two", 4)).toBe("one…");
  });
});
