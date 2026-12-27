// The whole app, booted against the canned set, reconnecting to a server that now runs another
// build: the hello names that build, so the reconnect's revalidation reads nothing from it.
import { afterAll, describe, expect, it, vi } from "vitest";

import { bootCanned } from "./__test-helpers__/canned-app.js";

const OTHER_BUILD = "ffffffffffffffff";
const UPDATED = "marotte was updated. Reload to keep working.";

afterAll(() => {
  vi.useRealTimers();
});

describe("a reconnect to a server of another build", () => {
  it("sends no read after the hello and shows the update banner", async () => {
    const app = await bootCanned("chat-long");
    // Imported once the app has booted, so this is the instance app.ts imported.
    const pageReload = await import("./page-reload.js");
    let reloads = 0;
    pageReload._setReloadForTest(() => {
      reloads++;
    });
    expect(document.querySelector("#banner-stack .banner-msg")).toBeNull();

    const streams = app.net.connections.length;
    app.hub.serveBuild(OTHER_BUILD);
    app.net.connections.at(-1)?.close();
    const requests = app.net.requests.length;
    await app.advance(5_000);

    expect(app.net.connections.length, "the page reconnected").toBeGreaterThan(streams);
    const reads = app.net.requests
      .slice(requests)
      .filter((r) => r.method === "GET" || r.url.endsWith("/api/sync"))
      .filter((r) => !r.url.includes("/api/events"))
      .map((r) => `${r.method} ${r.url}`);
    expect(reads, "reads sent to the other build").toEqual([]);
    expect(document.querySelector("#banner-stack .banner-msg")?.textContent).toBe(UPDATED);
    expect(reloads, "a visible page waits for its Reload").toBe(0);
  }, 120_000);
});
