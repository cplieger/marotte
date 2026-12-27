// The live-runs inventory is the `runs` subject's held mirror, and the connect frame carries it: a
// hold before the first connect reads nothing, the frame lands in the held mirror where the run
// store's readers that draw nothing see it, and the last release drops it. The cases share the
// file's module state in order: the first connect is a page's one boot event.
import { signal } from "@cplieger/reactive";
import { describe, expect, it, vi } from "vitest";

import type * as ApiClient from "./api-client.js";
import type * as Confirm from "./confirm.js";
import type { ConnectedPayload } from "./wire/types.gen.js";

const reads: string[] = [];
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTyped: vi.fn((path: string) => {
    reads.push(path);
    return Promise.resolve(null);
  }),
}));

vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: vi.fn(() => Promise.resolve(true)),
}));

const { adoptConnectRuns, hasLiveRunForChat, liveRunIDsForChat, peekLiveRun } =
  await import("./run-store.js");
const { chatOutstanding } = await import("./chat-settled.js");
const { confirmBusyClose } = await import("./close-busy.js");
const { holdSubject } = await import("./subjects/hold.js");
const { noteCarrierArrived } = await import("./subjects/define.js");
const { isMirrorSubject } = await import("./subjects/mirror.js");

/** The handshake as handlers/system.ts takes it. */
function connect(version: string, chatID: string, workflowID: string): void {
  noteCarrierArrived("connected");
  const p: Pick<ConnectedPayload, "live_runs_stated" | "live_runs" | "live_runs_version"> = {
    live_runs_stated: true,
    live_runs: [{ workflow_id: workflowID, chat_id: chatID, executing: true, started_at: 1 }],
    live_runs_version: version,
  };
  adoptConnectRuns(p as ConnectedPayload);
}

async function flush(): Promise<void> {
  for (let i = 0; i < 10; i++) {
    await Promise.resolve();
  }
}

describe("the runs subject, carried by the connect frame", () => {
  const release = { page: (): void => undefined };

  it("has no mirror until a hold holds it", () => {
    expect(isMirrorSubject("runs", "")).toBe(false);
    expect(hasLiveRunForChat("c1")).toBe(false);
  });

  it("a hold before the first connect creates the mirror and reads nothing", async () => {
    release.page = holdSubject("runs", "", signal(true));
    await flush();
    expect(isMirrorSubject("runs", ""), "the first hold creates the mirror").toBe(true);
    expect(reads, "the connect frame reads it").toEqual([]);
  });

  it("the connect lands in the held mirror, where the readers that draw nothing see it", () => {
    connect("4", "c1", "wf-1");
    expect(hasLiveRunForChat("c1"), "the ask sweep's gate").toBe(true);
    expect(peekLiveRun("wf-1")?.chat, "the run dots' and forgetRun's untracked read").toBe("c1");
    expect(liveRunIDsForChat("c1")).toEqual(["wf-1"]);
    expect(chatOutstanding("c1").runs, "chat-settled's count").toBe(1);
    const { impact } = confirmBusyClose("c1", "c1", [{ ref: "c1", name: "c1" }]);
    expect(impact.chats[0]?.runs, "the busy close's runs").toEqual(["wf-1"]);
    expect(reads).toEqual([]);
  });

  it("the last release drops the mirror and its rows", () => {
    release.page();
    expect(isMirrorSubject("runs", "")).toBe(false);
    expect(hasLiveRunForChat("c1"), "no hold, no inventory").toBe(false);
  });

  it("a first hold after the connect has arrived reads the inventory once", async () => {
    const again = holdSubject("runs", "", signal(true));
    await flush();
    expect(reads).toEqual(["/api/runs/live"]);
    again();
  });
});
