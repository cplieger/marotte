import { afterEach, describe, expect, it, vi } from "vitest";
import { REPLAY_WINDOW_MS } from "./index.js";
import { pressAgainReplays } from "./press-again.js";

const IN_DOUBT_FAILURE = { message: "lost", mayHaveRun: true } as const;

afterEach(() => {
  vi.useRealTimers();
});

describe("pressAgainReplays", () => {
  it("keeps a press's key for the same args after a failure that may have run", () => {
    const p = pressAgainReplays<{ name: string }>();
    const first = p.idempotencyKey({ name: "a" });
    p.onError(IN_DOUBT_FAILURE, { name: "a" });
    expect(p.idempotencyKey({ name: "a" })).toBe(first);
    expect(p.idempotencyKey({ name: "b" })).not.toBe(first);
  });

  it("mints a new key after a success or a refusal", () => {
    const p = pressAgainReplays<{ name: string }>();
    const first = p.idempotencyKey({ name: "a" });
    p.onSuccess(undefined, { name: "a" });
    const second = p.idempotencyKey({ name: "a" });
    expect(second).not.toBe(first);
    p.onError({ message: "refused", status: 400 }, { name: "a" });
    expect(p.idempotencyKey({ name: "a" })).not.toBe(second);
  });

  it("mints a new key once the replay window has passed", () => {
    vi.useFakeTimers();
    const p = pressAgainReplays<{ name: string }>();
    const first = p.idempotencyKey({ name: "a" });
    p.onError(IN_DOUBT_FAILURE, { name: "a" });
    vi.advanceTimersByTime(REPLAY_WINDOW_MS);
    expect(p.idempotencyKey({ name: "a" })).not.toBe(first);
  });
});
