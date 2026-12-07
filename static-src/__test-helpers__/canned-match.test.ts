import { describe, expect, it } from "vitest";

import { cannedURLKey, routeFallbackAllowed } from "./canned-match.js";

const ORIGIN = "http://canned.test";
const FOUR =
  "/api/kiro-settings?keys=hooks.showStatus%2Ctelemetry.enabled%2Cchat.disableInheritingDefaultResources%2Cchat.defaultModel";

describe("the canned set's request matching", () => {
  it("matches a key set in any order", () => {
    const reordered =
      "/api/kiro-settings?keys=chat.defaultModel%2Chooks.showStatus%2Ctelemetry.enabled%2Cchat.disableInheritingDefaultResources";
    expect(cannedURLKey(reordered, ORIGIN)).toBe(cannedURLKey(FOUR, ORIGIN));
  });

  it("never lets a three-key request take the four-key answer", () => {
    const three =
      "/api/kiro-settings?keys=hooks.showStatus%2Ctelemetry.enabled%2Cchat.defaultModel";
    expect(cannedURLKey(three, ORIGIN)).not.toBe(cannedURLKey(FOUR, ORIGIN));
    expect(routeFallbackAllowed(three, ORIGIN)).toBe(false);
  });

  it("leaves another route's URL and fallback alone", () => {
    expect(cannedURLKey("/api/chats?limit=50", ORIGIN)).toBe("/api/chats?limit=50");
    expect(routeFallbackAllowed("/api/chats?limit=50", ORIGIN)).toBe(true);
  });
});
