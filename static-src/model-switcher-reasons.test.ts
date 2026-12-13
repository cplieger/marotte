// A 5xx carrying chat_unreadable ran nothing: the effort and thinking writes roll back and say so in the server's
// sentence, never in the in-doubt words a codeless 5xx gets.

import { describe, it, expect, vi, beforeEach } from "vitest";
import type * as Transport from "./transport.js";

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  ...(await import("./__test-helpers__/toast-mock.js")).toastMock(),
}));

vi.mock("./transport.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Transport>()),
  send: vi.fn(),
}));

import { send as transportSend } from "./transport.js";
import * as toast from "./toast.js";
import { get, setActive, setSessions } from "./store.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { makeSession } from "./__test-helpers__/model.js";
import { IN_DOUBT } from "./__test-helpers__/in-doubt.js";
import { setEffortAction, setThinkingOffAction } from "./model-switcher.js";

const mockSend = vi.mocked(transportSend);
const UNREAD = {
  ok: false,
  status: 503,
  error: "the chat record could not be read",
  reason: "chat_unreadable",
};
const RETRY = expect.objectContaining({ onClick: expect.any(Function) });

beforeEach(() => {
  resetActionFramework();
  vi.clearAllMocks();
  setSessions([
    makeSession({ id: "c1", model: "model-a", effort: "medium", thinking_choice: "on" }),
  ]);
  setActive("c1");
});

describe("chat_unreadable", () => {
  it("rolls an effort pick back and words it as nothing sent", async () => {
    mockSend.mockResolvedValue(UNREAD);

    const outcome = await setEffortAction.dispatch({ chatID: "c1", level: "high" }).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(get("c1")?.effort).toBe("medium");
    expect(toast.error).toHaveBeenLastCalledWith(
      "Could not set reasoning effort: the chat record could not be read",
      RETRY,
    );
  });

  it("rolls thinking Off back and words it as nothing sent", async () => {
    mockSend.mockResolvedValue(UNREAD);

    const outcome = await setThinkingOffAction.dispatch({ chatID: "c1" }).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(get("c1")?.thinking_choice).toBe("on");
    const [words] = vi.mocked(toast.error).mock.lastCall ?? [];
    expect(words).toContain("the chat record could not be read");
    expect(words).not.toContain(IN_DOUBT);
  });
});
