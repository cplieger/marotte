// The mode picker and the role pill draw iconForMode's glyph.
import { describe, it, expect } from "vitest";
import { iconForMode } from "./roles.js";
import { ICON_TAB_AGENT } from "./icons.js";

describe("iconForMode", () => {
  it("keeps the hexagon for a custom agent", () => {
    expect(iconForMode("my-workspace-agent")).toBe(ICON_TAB_AGENT);
  });
});
