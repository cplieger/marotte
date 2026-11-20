// A background save the server refused is unsaved input: it holds the page until a later save of
// its key starts, and a resend sends it again.

import { describe, it, expect, afterEach, vi } from "vitest";
import { ActionError, defineAction, pendingCount } from "./actions/index.js";
import { holdRefusedSaves, type RefusedSaves } from "./refused-saves.js";
import { unsavedOwners, _resetForTest as resetUnsaved } from "./unsaved.js";

interface Save {
  readonly chatID: string;
  readonly text: string;
}

const verdicts = new Map<string, "refuse">();
const sent: Save[] = [];

const saveDraft = defineAction<Save, undefined>({
  name: "refused-saves-test.save_draft",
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
  saves = holdRefusedSaves(saveDraft, "an unsaved message draft", ({ chatID }) => chatID);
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

  it("is sent again by resend, ahead of a newer save of its key queued after it", async () => {
    const held = watch();
    verdicts.set("one", "refuse");
    await settled({ chatID: "c1", text: "one" });
    verdicts.clear();

    held.resend();
    await settled({ chatID: "c1", text: "one two" });
    expect(sent.map((s) => s.text)).toEqual(["one", "one", "one two"]);
    expect(unsavedOwners()).toEqual([]);
  });

  it("is held again when the server refuses it again", async () => {
    const held = watch();
    verdicts.set("one", "refuse");
    await settled({ chatID: "c1", text: "one" });

    held.resend();
    await vi.waitFor(() => {
      expect(sent).toHaveLength(2);
      expect(pendingCount()).toBe(0);
    });
    expect(unsavedOwners()).toEqual(["an unsaved message draft"]);
  });

  it("is let go by forget and by release", async () => {
    const held = watch();
    verdicts.set("one", "refuse");
    await settled({ chatID: "c1", text: "one" });
    held.forget("c1");
    expect(unsavedOwners()).toEqual([]);
    held.resend();
    expect(sent).toHaveLength(1);

    await settled({ chatID: "c1", text: "one" });
    held.release();
    expect(unsavedOwners()).toEqual([]);
  });
});
