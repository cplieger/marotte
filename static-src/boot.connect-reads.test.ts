// The whole app, booted against the canned set with its chat list and tab set reads failing while
// the stream is down: the first connection reads each collection once (the tab set from the boot's
// own settle, since the hello lands while that read is out), and a reconnect whose digest names no
// change reads neither.
import { afterAll, describe, expect, it, vi } from "vitest";

import { bootCanned, type CannedOverride } from "./__test-helpers__/canned-app.js";

const CHATS = "GET /api/chats";
const TABS = "GET /api/tabs";

/** The canned set's chat list holds this many chats. */
const CANNED_CHATS = 30;

/** A 503 for the route's first request, the canned answer for every later one. */
function failFirst(): CannedOverride {
  let asked = 0;
  return () => (asked++ === 0 ? { status: 503, body: null } : null);
}

/** The starter chat a boot with no chats mints, refused like the list it could not read. */
const refuseCreate: CannedOverride = (req) =>
  (JSON.parse(req.body ?? "{}") as { type?: string }).type === "create_chat"
    ? { status: 503, body: null }
    : null;

const count = (routes: readonly string[], route: string): number =>
  routes.filter((r) => r === route).length;

afterAll(() => {
  vi.useRealTimers();
});

describe("a boot whose chat list and tab set reads failed while the stream was down", () => {
  it("reads each once on the first connection, and neither on a reconnect", async () => {
    const app = await bootCanned(
      "history",
      new Map([
        [CHATS, failFirst()],
        [TABS, failFirst()],
        ["POST /api/command", refuseCreate],
      ]),
    );
    const boot = app.counted.map((c) => c.route);
    const { getSessions } = await import("./store.js");
    expect(count(boot, CHATS), "the failed boot chat read and the first connected's").toBe(2);
    expect(count(boot, TABS), "the failed boot tab read and the boot settle's").toBe(2);
    expect(getSessions(), "the chats the first connected read").toHaveLength(CANNED_CHATS);

    const from = app.counted.length;
    app.net.connections[0]?.close();
    for (let spent = 0; spent < 30_000 && app.net.connections.length < 2; spent += 100) {
      await app.step(100);
    }
    await app.settle(false);
    const reconnect = app.counted.slice(from).map((c) => c.route);
    expect(app.net.connections, "the stream reconnected").toHaveLength(2);
    expect(reconnect, "the reconnect's digest ran").toContain("POST /api/sync");
    expect(
      { chats: count(reconnect, CHATS), tabs: count(reconnect, TABS) },
      "collection reads on the reconnect",
    ).toEqual({ chats: 0, tabs: 0 });
  }, 180_000);
});
