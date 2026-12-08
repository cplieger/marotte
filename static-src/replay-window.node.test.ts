import { readFileSync } from "node:fs";
import { describe, it, expect } from "vitest";
import { REPLAY_WINDOW_MS } from "./actions/index.js";

// The Go half (internal/server/idempotency_test.go) asserts this fixture equals idempotencyTTL.
const FIXTURE_PATH = "../internal/server/testdata/client_replay_window.json";

describe("client replay window fixture", () => {
  it("matches REPLAY_WINDOW_MS", () => {
    const fixture = JSON.parse(readFileSync(FIXTURE_PATH, "utf8")) as Record<string, unknown>;
    expect(fixture["replay_window_ms"]).toBe(REPLAY_WINDOW_MS);
  });
});
