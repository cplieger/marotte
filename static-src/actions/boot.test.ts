import { ActionError, type NotifierRetry } from "@cplieger/reactive/actions";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { IN_DOUBT } from "../__test-helpers__/in-doubt.js";
import type * as NoticeSubject from "../notice-subject.js";

const m = vi.hoisted(() => ({
  notices: [] as {
    subject: string;
    text: string;
    level: string;
    retry: NotifierRetry | undefined;
    name: string | undefined;
  }[],
}));

vi.mock("../notice-subject.js", async (importOriginal) => ({
  ...(await importOriginal<typeof NoticeSubject>()),
  actionNotice: (
    subject: string,
    text: string,
    level: string,
    retry?: NotifierRetry,
    name?: string,
  ) => {
    m.notices.push({ subject, text, level, retry, name });
  },
  subjectName: (subject: string) => (subject === "chat_1" ? "Notes" : ""),
}));

import { initActions } from "./boot.js";
import { defineAction } from "./index.js";
import { errorAbout } from "./subject.js";

let attempts = 0;
let failure = new ActionError("That name is taken.", { status: 409 });

const save = defineAction<{ chatID: string }, undefined>({
  name: "test.save_notes",
  effect: "write",
  run: () => {
    attempts++;
    if (attempts === 1) {
      return Promise.reject(failure);
    }
    return Promise.resolve(undefined);
  },
  retryable: () => true,
  error: errorAbout(({ chatID }) => chatID, "Could not save the notes"),
});

const unworded = defineAction<undefined, undefined>({
  name: "test.save_draft",
  effect: "write",
  run: () => Promise.reject(failure),
});

beforeEach(() => {
  attempts = 0;
  failure = new ActionError("That name is taken.", { status: 409 });
  m.notices.length = 0;
  initActions();
});

describe("the app's failure notice", () => {
  it("shows the definition's words about its chat, with the Retry", async () => {
    const outcome = await save.dispatch({ chatID: "chat_1" }).outcome;
    expect(outcome.status).toBe("error");
    expect(m.notices).toHaveLength(1);
    const [notice] = m.notices;
    expect(notice).toMatchObject({
      subject: "chat_1",
      text: "Could not save the notes: That name is taken.",
      level: "error",
      name: "Notes",
    });
    expect(notice?.retry).toBeDefined();
    notice?.retry?.onClick();
    await vi.waitFor(() => {
      expect(attempts).toBe(2);
    });
    expect(m.notices).toHaveLength(1);
  });

  it("words a definition with no words of its own from its name", async () => {
    await unworded.dispatch(undefined);
    expect(m.notices.map((n) => n.text)).toEqual(["Save draft failed: That name is taken."]);
  });

  it("words a failure that may have run from its flag", async () => {
    failure = new ActionError("upstream", { status: 502, mayHaveRun: true });
    await unworded.dispatch(undefined);
    expect(m.notices.map((n) => n.text)).toEqual([`Save draft failed: ${IN_DOUBT}`]);
  });
});
