// A background save the server refused is unsaved input: it holds the page until a later save of
// its key starts, and the reload's error names what it carried.

import { describe, it, expect, afterEach } from "vitest";
import { ActionError, defineAction } from "./actions/index.js";
import { holdRefusedSaves, refusedSaveNoun, type RefusedSaves } from "./refused-saves.js";
import { unsavedOwners, _resetForTest as resetUnsaved } from "./unsaved.js";

interface Save {
  readonly chatID: string;
  readonly text: string;
}

const verdicts = new Map<string, "refuse">();
const sent: Save[] = [];

const saveDraft = defineAction<Save, undefined>({
  name: "refused-saves-test.save_draft",
  effect: "write",
  scope: ({ chatID }) => `refused-saves-test:${chatID}`,
  error: false,
  run: (args) => {
    sent.push(args);
    return verdicts.get(args.text) === "refuse"
      ? Promise.reject(new ActionError("refused", { status: 400 }))
      : Promise.resolve(undefined);
  },
});

let saves: RefusedSaves | null = null;

function watch(): RefusedSaves {
  saves = holdRefusedSaves(saveDraft, "message draft", ({ chatID }) => chatID);
  return saves;
}

afterEach(() => {
  saves?.release();
  saves = null;
  verdicts.clear();
  sent.length = 0;
  resetUnsaved();
});

async function settled(args: Save): Promise<void> {
  await saveDraft.dispatch(args).outcome;
}

describe("a refused background save", () => {
  it("holds the page from its refusal until a later save of its key starts", async () => {
    watch();
    verdicts.set("one", "refuse");
    await settled({ chatID: "c1", text: "one" });
    expect(unsavedOwners()).toEqual(["an unsaved message draft"]);

    await settled({ chatID: "c1", text: "two" });
    expect(unsavedOwners()).toEqual([]);
  });

  it("stays held when the server takes a save of another key", async () => {
    watch();
    verdicts.set("one", "refuse");
    await settled({ chatID: "c1", text: "one" });
    await settled({ chatID: "c2", text: "other" });
    expect(unsavedOwners()).toEqual(["an unsaved message draft"]);
  });

  it("names what it carried while it is watched", () => {
    const held = watch();
    expect(refusedSaveNoun("refused-saves-test.save_draft")).toBe("message draft");
    held.release();
    expect(refusedSaveNoun("refused-saves-test.save_draft")).toBeUndefined();
  });

  it("is let go by forget and by release", async () => {
    const held = watch();
    verdicts.set("one", "refuse");
    await settled({ chatID: "c1", text: "one" });
    held.forget("c1");
    expect(unsavedOwners()).toEqual([]);

    await settled({ chatID: "c1", text: "one" });
    held.release();
    expect(unsavedOwners()).toEqual([]);
  });
});
