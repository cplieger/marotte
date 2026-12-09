// The marotte mark stands in an empty chat's transcript; a Bot's empty transcript is the setup's place,
// so the mark stays off there. Real store, the mark as index.html authors it.
import { describe, it, expect, beforeAll, afterAll, beforeEach } from "vitest";

import { initEmptyChatLogo } from "./empty-chat-logo.js";
import { setPainted, setSessions, defaultUsage } from "./store.js";
import type { Session } from "./types.js";
import type { BotState } from "./wire/types.gen.js";

let logo: HTMLElement;

function session(id: string, bot?: BotState): Session {
  return {
    id,
    name: id,
    model: "",
    acp_session_id: "",
    current_mode_id: "",
    supervised_mode: false,
    usage: defaultUsage(),
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
    ...(bot === undefined
      ? {}
      : { bot: { state: bot, idle_minutes: 0, rules: 0, rules_version: 0, spec_version: 0 } }),
  };
}

beforeAll(() => {
  logo = document.createElement("div");
  logo.id = "empty-chat-logo";
  document.body.appendChild(logo);
  initEmptyChatLogo();
});

afterAll(() => {
  logo.remove();
});

beforeEach(() => {
  setSessions([session("chat"), session("draft", "draft"), session("bot", "active")]);
});

describe("the empty-chat mark", () => {
  it("shows in a regular chat with nothing in it", () => {
    setPainted("chat");
    expect(logo.classList.contains("hidden")).toBe(false);
  });

  it.each(["draft", "bot"])("stays hidden in an empty Bot's chat (%s)", (id) => {
    setPainted(id);
    expect(logo.classList.contains("hidden")).toBe(true);
  });
});
