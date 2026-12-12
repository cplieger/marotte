// A Bot gesture whose answer was lost is resent under the key its first attempt carried, so the server replays
// that answer instead of running the gesture a second time over a write another device made in between.
import { describe, it, expect, vi, beforeEach } from "vitest";
import type * as Toast from "../toast.js";
import type * as Transport from "../transport.js";

vi.mock("../toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("../__test-helpers__/toast-mock.js")).toastMock(),
}));

vi.mock("../transport.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Transport>()),
  send: vi.fn(),
}));

import { send as transportSend } from "../transport.js";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import { IDEMPOTENCY_COMMAND_FIELD } from "./index.js";
import { clearBotMemory, pauseBot } from "./bots.js";

const mockSend = vi.mocked(transportSend);

const LOST = { ok: false, status: 0, error: "Failed to fetch", code: "network" } as const;
const OK = { ok: true, status: 200, body: { ok: true } } as const;

/** The key each send carried, in order. */
const keys = (): unknown[] =>
  mockSend.mock.calls.map(
    (c) => (c[0] as unknown as Record<string, unknown>)[IDEMPOTENCY_COMMAND_FIELD],
  );

beforeEach(() => {
  resetActionFramework();
  mockSend.mockReset();
});

describe("a Bot gesture whose answer was lost", () => {
  it("resends Resume under the key its first attempt carried", async () => {
    mockSend.mockResolvedValueOnce(LOST).mockResolvedValueOnce(OK);
    const o = await pauseBot.dispatch({ chatID: "c-bot", paused: false }).outcome;
    expect(o).toMatchObject({ status: "success", value: true });
    const [first, second] = keys();
    expect(typeof first).toBe("string");
    expect(second).toBe(first);
  });

  it("resends Clear memory under the key its first attempt carried", async () => {
    mockSend.mockResolvedValueOnce(LOST).mockResolvedValueOnce(OK);
    const o = await clearBotMemory.dispatch("c-bot").outcome;
    expect(o).toMatchObject({ status: "success", value: true });
    const [first, second] = keys();
    expect(typeof first).toBe("string");
    expect(second).toBe(first);
  });

  it("gives each new press its own key", async () => {
    mockSend.mockResolvedValue(OK);
    await pauseBot.dispatch({ chatID: "c-bot", paused: true }).outcome;
    await pauseBot.dispatch({ chatID: "c-bot", paused: false }).outcome;
    const [first, second] = keys();
    expect(typeof first).toBe("string");
    expect(typeof second).toBe("string");
    expect(second).not.toBe(first);
  });
});
