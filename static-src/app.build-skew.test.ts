// The whole app, booted against the canned set, sent a `connected` frame from a server of another
// build on its own stream: app.ts's frame route compares the build before any handler reads.
import { afterAll, describe, expect, it, vi } from "vitest";

import { bootCanned } from "./__test-helpers__/canned-app.js";
import type { CannedConnect } from "./__test-helpers__/canned.js";
import connectText from "./perf/canned/frames/connect.json?raw";

const OTHER_BUILD = "ffffffffffffffff";
const UPDATED = "marotte was updated. Reload to keep working.";

const recorded = (JSON.parse(connectText) as CannedConnect).frames
  .map((f) => f.envelope as { type: string; payload: object })
  .find((e) => e.type === "connected");

afterAll(() => {
  vi.useRealTimers();
});

describe("a connected frame from a server of another build", () => {
  it("shows the update banner and reads nothing after it", async () => {
    const app = await bootCanned("chat-long");
    // Imported once the app has booted, so these are the instances app.ts imported.
    const [pageReload, bus] = await Promise.all([import("./page-reload.js"), import("./bus.js")]);
    let reloads = 0;
    pageReload._setReloadForTest(() => {
      reloads++;
    });
    expect(recorded, "the canned set records a connected frame").toBeDefined();
    expect(document.querySelector("#banner-stack .banner-msg")).toBeNull();

    // A whole re-read of the projection, as a reconnect at a new epoch asks.
    const reconcile = (): void => {
      bus.emitBus(bus.BUS_RECONCILE, { cause: "test", signal: new AbortController().signal });
    };
    let reads = app.counted.length;
    reconcile();
    await app.advance(1_000);
    expect(
      app.counted.slice(reads).map((c) => c.route),
      "a reconcile reads the chat list",
    ).toContain("GET /api/chats");

    reads = app.counted.length;
    app.hub.send({ ...recorded, payload: { ...recorded?.payload, build: OTHER_BUILD } }, undefined);
    await app.step(100);
    reconcile();
    await app.advance(5_000);
    const after = app.counted.slice(reads).map((c) => c.route);
    expect(
      after.filter((r) => r.startsWith("GET ") || r === "POST /api/sync"),
      "reads after the frame",
    ).toEqual([]);
    expect(document.querySelector("#banner-stack .banner-msg")?.textContent).toBe(UPDATED);
    expect(reloads, "a visible page waits for its Reload").toBe(0);
  }, 120_000);
});
