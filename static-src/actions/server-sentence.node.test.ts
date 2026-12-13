import { ActionError } from "@cplieger/reactive/actions";
import { describe, expect, it } from "vitest";

import {
  failedTo,
  failureText,
  noticeWords,
  serverSentence,
  unanswered,
} from "./server-sentence.js";

describe("a failure's words", () => {
  // A may-have-run failure's message is reactive's developer text, which may change at any tag.
  const lost = new ActionError("internal error: words reactive may change", {
    status: 500,
    mayHaveRun: true,
  });
  const refused = new ActionError("That name is taken.", { status: 409 });

  it("words a write that may have run from its flag, never from its message", () => {
    expect(serverSentence(lost, "Could not save")).toBe(
      "Could not save: it may have gone through, so check before you try again",
    );
    expect(serverSentence(lost, "Save failed.")).toBe(
      "Save failed. It may have gone through, so check before you try again.",
    );
  });

  it("keeps the server's sentence on a refusal that ran nothing", () => {
    expect(serverSentence(refused, "Could not save")).toBe("That name is taken.");
  });

  it("leads with the action's words, then the refusal or the in-doubt words", () => {
    expect(failureText(lost, "Could not save")).toBe(
      "Could not save: it may have gone through, so check before you try again",
    );
    expect(failureText(refused, "Could not save")).toBe("Could not save: That name is taken.");
  });
});

describe("a dispatch that settled with no answer", () => {
  it("ends in the in-doubt words only when it was cancelled after it may have run", () => {
    expect(unanswered({ status: "cancelled", mayHaveRun: true }, "It was cancelled.")).toBe(
      "It was cancelled. It may have gone through, so check before you try again.",
    );
    expect(unanswered({ status: "cancelled" }, "It was cancelled.")).toBe("It was cancelled.");
  });
});

describe("a failure notice's words", () => {
  it("shows the definition's own words as given", () => {
    expect(
      noticeWords({
        action: "chat.rename",
        error: { message: "That name is taken.", status: 409 },
        words: "Couldn't rename the chat: That name is taken.",
      }),
    ).toBe("Couldn't rename the chat: That name is taken.");
  });

  it("leads a definition with no words of its own with its name's last part", () => {
    expect(noticeWords({ action: "runs.pause_all", error: { message: "boom", status: 500 } })).toBe(
      "Pause all failed: boom",
    );
    expect(noticeWords({ action: "close-tab", error: { message: "gone", status: 404 } })).toBe(
      "Close tab failed: gone",
    );
  });

  it("words a definition with no words from the flag when it may have run", () => {
    expect(
      noticeWords({
        action: "runs.pause_all",
        error: { message: "internal error", status: 500, mayHaveRun: true },
      }),
    ).toBe("Pause all failed: it may have gone through, so check before you try again");
  });

  // A keyed resend after the server forgot the key may have run the write a second time.
  const windowEnded = new ActionError("replay window ended", {
    code: "replay_window_ended",
    mayHaveRun: true,
    final: true,
  });

  it("words a resend past its replay window as a write that may have run", () => {
    expect(failedTo("Could not switch mode")(undefined, windowEnded)).toBe(
      "Could not switch mode: it may have gone through, so check before you try again",
    );
    expect(noticeWords({ action: "chat.set_mode", error: windowEnded })).toBe(
      "Set mode failed: it may have gone through, so check before you try again",
    );
  });
});
