// The hook outcome rules: a quiet hook completed with no output, and every quiet hook is dropped at the entry when
// Show hook status is off.

import { describe, it, expect } from "vitest";
import { hookCallSeat, hookQuiet, hookRenders, isToolTriggerHook } from "./hook-fold.js";
import type { ToolCall } from "./types.js";

function hook(over: Partial<ToolCall> = {}): ToolCall {
  return Object.assign(
    { id: "hook-op", title: "Hook fired: g", kind: "hook", status: "completed", ts: 1 } as ToolCall,
    over,
  );
}

describe("hookQuiet", () => {
  it.each<[string, Partial<ToolCall>, boolean]>([
    ["completed, no output", {}, true],
    ["completed, whitespace output", { output: " \n" }, true],
    ["completed, printed output", { output: "2 warnings" }, false],
    ["failed", { status: "failed" }, false],
    ["aborted", { status: "aborted" }, false],
    ["still running", { status: "in_progress" }, false],
  ])("%s → %s", (_name, over, want) => {
    expect(hookQuiet(hook(over))).toBe(want);
  });
});

describe("isToolTriggerHook", () => {
  it.each<[string | undefined, boolean]>([
    ["PreToolUse", true],
    ["PermissionRequest", true],
    ["PostToolUse", true],
    ["UserPromptSubmit", false],
    ["Stop", false],
    ["SessionStart", false],
    ["PostFileSave", false],
    [undefined, false],
  ])("%s → %s", (trigger, want) => {
    expect(isToolTriggerHook(hook(trigger === undefined ? {} : { hook_trigger: trigger }))).toBe(
      want,
    );
  });
});

describe("hookRenders", () => {
  it.each<[string, Partial<ToolCall>, boolean, boolean]>([
    ["quiet prompt hook, switch on", { hook_trigger: "UserPromptSubmit" }, true, true],
    ["quiet prompt hook, switch off", { hook_trigger: "UserPromptSubmit" }, false, false],
    ["quiet unresolved hook, switch off", {}, false, false],
    ["loud prompt hook, switch off", { hook_trigger: "Stop", output: "keep going" }, false, true],
    ["failed hook, switch off", { status: "failed" }, false, true],
    ["printing hook, switch off", { output: "2 warnings" }, false, true],
    ["quiet tool hook, switch off", { hook_trigger: "PreToolUse" }, false, false],
  ])("%s → %s", (_name, over, shown, want) => {
    expect(hookRenders(hook(over), shown)).toBe(want);
  });
});

describe("hookCallSeat", () => {
  // kiro-cli runs a PermissionRequest hook inside the call's permission check, after the call's card exists.
  it.each<[string | undefined, string]>([
    ["PreToolUse", "before"],
    ["PermissionRequest", "after"],
    ["PostToolUse", "after"],
    ["Stop", ""],
    ["permissionrequest", ""],
    ["constructor", ""],
    [undefined, ""],
  ])("%s → %j", (trigger, want) => {
    expect(hookCallSeat(trigger)).toBe(want);
  });
});
