import { ActionError } from "@cplieger/reactive/actions";
import { describe, expect, it } from "vitest";

import { failureText, serverSentence, unanswered } from "./server-sentence.js";

describe("a failure's words", () => {
  // reactive words a may-have-run failure's message itself, and may reword it at any tag.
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
