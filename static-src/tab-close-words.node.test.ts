// What each tab kind's × says closing it does, under each chat retention.
import { describe, it, expect } from "vitest";

import { closeWords } from "./tab-close-words.js";

const chat = { kind: "chat", bot: false, owns: true } as const;
const bot = { kind: "chat", bot: true, owns: true } as const;

describe("closeWords", () => {
  it.each([
    { retained: true, running: false, text: "Close (kept in History)", deletes: false },
    { retained: false, running: false, text: "Close and delete", deletes: true },
    {
      retained: true,
      running: true,
      text: "Close (kept in History)\nClosing stops the running turn.",
      deletes: false,
    },
    {
      retained: false,
      running: true,
      text: "Close and delete\nClosing stops the running turn.",
      deletes: true,
    },
  ])(
    "says a chat's outcome (retained: $retained, running: $running)",
    ({ retained, running, text, deletes }) => {
      expect(closeWords(chat, retained, running)).toEqual({ text, deletes });
    },
  );

  it("keeps a Bot under any retention, since a closed Bot survives its close", () => {
    expect(closeWords(bot, false, false)).toEqual({
      text: "Close (kept in History)",
      deletes: false,
    });
  });

  it("closes a view, which stops nothing, and any other tab, whatever retention says", () => {
    expect(closeWords({ kind: "run", bot: false, owns: false }, false, true)).toEqual({
      text: "Close view",
      deletes: false,
    });
    expect(closeWords({ kind: "editor", bot: false, owns: true }, false, false)).toEqual({
      text: "Close tab",
      deletes: false,
    });
  });
});
