// A write the server did not take reports a failure, so a reload waiting on it can release the
// page; a cancelled write is the page's own doing and reports none.

import { describe, it, expect, afterEach } from "vitest";
import { onWriteFailed, sentWrite, writesUnanswered } from "./pending-writes.js";

let failures = 0;
let release = onWriteFailed(() => {
  failures++;
});

afterEach(() => {
  failures = 0;
});

async function settled(request: Promise<unknown>): Promise<void> {
  try {
    await sentWrite(request);
  } catch {
    // The rejection is the case under test; sentWrite passes it on.
  }
}

describe("sentWrite's failure report", () => {
  it("reports an answer the server refused", async () => {
    await settled(Promise.resolve(new Response("{}", { status: 400 })));
    expect(failures).toBe(1);
    expect(writesUnanswered()).toBe(0);
  });

  it("reports a refused fetch envelope and a request that failed", async () => {
    await settled(Promise.resolve({ ok: false, status: 0, code: "network" }));
    await settled(Promise.reject(new TypeError("Failed to fetch")));
    await settled(Promise.reject(new DOMException("timed out", "TimeoutError")));
    expect(failures).toBe(3);
  });

  it("reports no answer the server took, and no cancelled or aborted write", async () => {
    await settled(Promise.resolve(new Response("{}", { status: 200 })));
    await settled(Promise.resolve({ ok: false, status: 0, code: "cancelled" }));
    await settled(Promise.reject(new DOMException("aborted", "AbortError")));
    await settled(Promise.resolve(undefined));
    expect(failures).toBe(0);
  });

  it("stops reporting to a listener once it is released", async () => {
    release();
    await settled(Promise.resolve(new Response("{}", { status: 500 })));
    expect(failures).toBe(0);
    release = onWriteFailed(() => {
      failures++;
    });
  });
});
