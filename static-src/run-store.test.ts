// The run store: the fetch discipline, and the derived reads over one state.

import { describe, it, expect, beforeEach, afterEach, onTestFinished, vi } from "vitest";
import { effect, untracked } from "@cplieger/reactive";
import { nodePathKey } from "./run-node-key.js";
import type { RunNode, RunState } from "./run-store.js";
import { frameRunGone, frameRunLive, runsStamp } from "./__test-helpers__/live-runs.js";
import type { RunControlsResponse } from "./wire/types.gen.js";

const fetches: string[] = [];
// Deliberately looser than `RunState`: `status` stays a bare string so a case can spell an off-enum
// word an engine ahead of this build would send, and `root` stays `unknown` so a case can spell a
// malformed tree.
let responses: (
  | {
      workflowId: string;
      status?: string;
      root?: unknown;
      runLabel?: string;
      workflowName?: string;
      pausePending?: RunState["pausePending"];
      /** The reply's top-level `step_ends`, moved off the state when the mock answers. */
      stepEnds?: Record<string, { outcome: string; failure_reason?: string }>;
      /** The reply's top-level `step_starts`, likewise. */
      stepStarts?: Record<string, { started_at: string; ended: boolean }>;
      /** The reply's top-level `display_name`, likewise. */
      displayName?: string;
    }
  | undefined
)[] = [];
let resolvers: (() => void)[] = [];
// Top-level keys marotte splices beside `state`, for the next read only.
let replyExtra: Record<string, unknown> = {};
// The HTTP status each FAILED read answers with, in order. 502 by default — a read that never
// reached the engine, which is what every case predating the status means by an absent response,
// and the arm that keeps the retry ladder.
let failStatuses: number[] = [];
let liveRunsReply: {
  runs: { workflow_id: string; chat_id: string; executing: boolean }[];
  subject?: { kind: string; ref: string; version: string };
} | null = null;

vi.mock("./api-client.js", () => ({
  // The OrError variant, because the store reads a failed read's STATUS: the collapsing `apiGet`
  // answers null for a settled 404 and a dead network alike.
  apiGetOrError: vi.fn(async (path: string) => {
    fetches.push(path);
    // A deferred resolve, so a test can invalidate again WHILE one is in flight — which is the
    // whole case the coalescing exists for.
    await new Promise<void>((r) => resolvers.push(r));
    const state = responses.shift();
    if (state === undefined) {
      return { ok: false, status: failStatuses.shift() ?? 502, data: null, error: "" };
    }
    const extra = replyExtra;
    replyExtra = {};
    const { stepEnds, stepStarts, displayName, ...kasState } = state;
    return {
      ok: true,
      status: 200,
      data: {
        workflowId: state.workflowId,
        state: kasState,
        ...(stepEnds === undefined ? {} : { step_ends: stepEnds }),
        ...(displayName === undefined ? {} : { display_name: displayName }),
        ...(stepStarts === undefined ? {} : { step_starts: stepStarts }),
        ...extra,
      },
      error: "",
    };
  }),
  // The live-runs read goes through the typed GET; the decoder is the generated one and is not
  // under test here, so the mock answers typed values directly (null is the degrade arm), stamped
  // at the file's next `runs` version unless the case names one.
  apiGetTyped: vi.fn(async (path: string) => {
    fetches.push(path);
    return liveRunsReply === null ? null : { subject: runsStamp(), ...liveRunsReply };
  }),
}));

const store = await import("./run-store.js");

/** The cases read whole trees, which only a tree reader's demand asks for; a run no reader holds
 *  is read as its header. A case about releasing a run turns this off. */
let holdTrees = true;
store.registerRunStateDemand(() => holdTrees, "tree");

/** `forgetRun` with the cases' own demand off for the call. */
function forget(id: string): void {
  const was = holdTrees;
  holdTrees = false;
  store.forgetRun(id);
  holdTrees = was;
}

async function settle(): Promise<void> {
  for (const r of resolvers.splice(0)) {
    r();
  }
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

function step(nodeId: string, over: Partial<RunNode> = {}): RunNode {
  return { nodeId, type: "step", status: "pending", ...over };
}

beforeEach(() => {
  fetches.length = 0;
  responses = [];
  resolvers = [];
  failStatuses = [];
  liveRunsReply = null;
  holdTrees = true;
  for (const id of ["r1", "r2", "r3", "r4"]) {
    forget(id);
  }
});

describe("the fetch is coalesced, because a busy run invalidates dozens of times", () => {
  it("issues ONE request for a burst, then exactly one more for what arrived during it", async () => {
    responses = [
      { workflowId: "r1", status: "running" },
      { workflowId: "r1", status: "completed" },
    ];
    store.invalidateRun("r1");
    // Twelve more frames while the first request is still open.
    for (let i = 0; i < 12; i++) {
      store.invalidateRun("r1");
    }
    expect(fetches).toHaveLength(1);

    await settle();
    // The trailing fetch: the burst happened, so the answer in hand is stale.
    expect(fetches).toHaveLength(2);
    await settle();
    // And it stops there — nothing invalidated during the second one.
    expect(fetches).toHaveLength(2);
    expect(store.runState("r1")?.status).toBe("completed");
  });

  it("does not conflate two runs", async () => {
    responses = [
      { workflowId: "r1", status: "running" },
      { workflowId: "r2", status: "failed" },
    ];
    store.invalidateRun("r1");
    store.invalidateRun("r2");
    expect(fetches).toEqual(["/api/runs/r1", "/api/runs/r2"]);
    await settle();
    expect(store.runState("r1")?.status).toBe("running");
    expect(store.runState("r2")?.status).toBe("failed");
  });

  it("classifies unknown run and node statuses once at the fetch boundary", async () => {
    responses = [
      {
        workflowId: "r4",
        status: "quiesced",
        root: { nodeId: "future", type: "step", status: "blocked" },
      },
    ];
    store.invalidateRun("r4");
    await settle();
    expect(store.peekRunState("r4")?.status).toBe("unknown");
    expect(store.peekRunState("r4")?.root?.status).toBe("unknown");
  });

  it("ignores an empty id rather than fetching /api/runs/", () => {
    store.invalidateRun("");
    expect(fetches).toEqual([]);
  });

  it("keeps the last good value when a fetch comes back empty", async () => {
    responses = [{ workflowId: "r3", status: "running" }, undefined];
    store.invalidateRun("r3");
    await settle();
    expect(store.runState("r3")?.status).toBe("running");

    // A deleted run answers with no state. Blanking the cell would make a card that was showing a
    // real run flip to its loading row.
    store.invalidateRun("r3");
    await settle();
    expect(store.runState("r3")?.status).toBe("running");
  });
});

describe("the reply's step ends travel beside the state", () => {
  it("holds each read's step ends and drops them with the next read that has none", async () => {
    responses = [
      {
        workflowId: "r1",
        status: "completed",
        stepEnds: { "r1:build": { outcome: "failed", failure_reason: "stopped" } },
      },
      { workflowId: "r1", status: "completed" },
    ];
    store.invalidateRun("r1");
    await settle();
    expect([...store.runStepEnds("r1")]).toEqual([
      ["r1:build", { outcome: "failed", failure_reason: "stopped" }],
    ]);

    store.invalidateRun("r1");
    await settle();
    expect(store.runStepEnds("r1").size).toBe(0);
  });
});

describe("the reply's read position travels beside the state", () => {
  it.each([
    ["a non-negative integer", 4, 4],
    ["a negative number", -1, 0],
    ["a fraction", 1.5, 0],
    ["a string", "4", 0],
    ["nothing", undefined, 0],
  ])("reads %s as %s", async (_label, raw, want) => {
    responses = [{ workflowId: "rp", status: "failed" }];
    replyExtra = raw === undefined ? {} : { read_position: raw };
    store.invalidateRun("rp");
    await settle();
    expect(store.peekRunState("rp")?.readPosition).toBe(want);
    forget("rp");
  });

  // Only a read names a run's position: a retry's frames arrive before the run settles again.
  it("is left alone by a run_progress frame", async () => {
    responses = [
      {
        workflowId: "rp",
        status: "failed",
        root: { nodeId: "rp", type: "sequence", status: "failed", children: [step("build")] },
      },
    ];
    replyExtra = { read_position: 3 };
    store.invalidateRun("rp");
    await settle();
    expect(
      store.applyRunProgress({ workflow_id: "rp", node_path: ["rp", "build"], status: "running" }),
    ).toBe(true);
    expect(store.peekRunState("rp")?.readPosition).toBe(3);
    forget("rp");
  });
});

describe("a step's credits", () => {
  afterEach(() => {
    forget("cr");
  });

  it.each([
    [
      "the credit unit, named or not, summed",
      [{ usage: 0.5 }, { usage: 0.25, unit: "credit" }, { usage: 7, unit: "token" }],
      0.75,
    ],
    ["a string", "x", undefined],
    ["a usage that is not a number", [{ usage: "1" }], undefined],
    ["an empty array", [], undefined],
    ["a zero total", [{ usage: 0, unit: "credit" }], undefined],
  ])("decodes %s from an inspect read", async (_label, credits, want) => {
    responses = [
      {
        workflowId: "cr",
        status: "completed",
        root: {
          nodeId: "cr",
          type: "sequence",
          status: "completed",
          children: [{ nodeId: "build", type: "step", status: "completed", credits }],
        },
      },
    ];
    store.invalidateRun("cr");
    await settle();
    expect(store.peekRunState("cr")?.root?.children?.[0]?.credits).toBe(want);
  });

  it("lands a node_complete frame's credits without a refetch", async () => {
    responses = [
      {
        workflowId: "cr",
        status: "running",
        root: {
          nodeId: "cr",
          type: "sequence",
          status: "running",
          children: [step("build", { status: "completed", endedAt: "2026-11-06T10:00:00Z" })],
        },
      },
    ];
    store.invalidateRun("cr");
    await settle();
    fetches.length = 0;
    expect(
      store.applyRunProgress({
        workflow_id: "cr",
        node_path: ["cr", "build"],
        status: "completed",
        ended_at: "2026-11-06T10:00:00Z",
        credits: 2,
      }),
    ).toBe(true);
    // Every other field equals the cached node, so only the credits moved it.
    expect(store.peekRunState("cr")?.root?.children?.[0]?.credits).toBe(2);
    expect(fetches).toEqual([]);
  });
});

describe("the reply's auto_resume_stopped_at travels beside the state", () => {
  it.each([
    ["a timestamp", "2026-11-04T09:00:00Z", "2026-11-04T09:00:00Z"],
    ["an empty string", "", undefined],
    ["a number", 4, undefined],
    ["nothing", undefined, undefined],
  ])("reads %s as %s", async (_label, raw, want) => {
    responses = [{ workflowId: "ars", status: "paused" }];
    replyExtra = raw === undefined ? {} : { auto_resume_stopped_at: raw };
    store.invalidateRun("ars");
    await settle();
    expect(store.peekRunState("ars")?.autoResumeStoppedAt).toBe(want);
    forget("ars");
  });
});

describe("the reply's silent_since travels beside the state", () => {
  it.each([
    ["a timestamp", "2026-11-12T00:00:00Z", "2026-11-12T00:00:00Z"],
    ["an empty string", "", undefined],
    ["a number", 4, undefined],
    ["nothing", undefined, undefined],
  ])("reads %s as %s", async (_label, raw, want) => {
    responses = [{ workflowId: "sil", status: "running" }];
    replyExtra = raw === undefined ? {} : { silent_since: raw };
    store.invalidateRun("sil");
    await settle();
    expect(store.peekRunState("sil")?.silentSince).toBe(want);
    forget("sil");
  });
});

// KAS restamps a node's `startedAt` each time it re-enters it, so after a pause and a resume its own
// stamp would restart every clock on the run at zero. The run log's attempt start does not move.
describe("a node's start is its attempt's, from the run log", () => {
  const BUILD = nodePathKey(["r1", "build"]);
  const OPENED = "2026-03-04T05:00:00Z";
  const RESUMED = "2026-03-04T05:30:00Z";

  function runWith(build: RunNode, logStart?: { started_at: string; ended: boolean }) {
    return {
      workflowId: "r1",
      status: "running",
      root: {
        nodeId: "r1",
        type: "sequence",
        status: "running",
        startedAt: RESUMED,
        children: [build],
      },
      ...(logStart === undefined ? {} : { stepStarts: { [BUILD]: logStart } }),
    };
  }

  async function read(build: RunNode, logStart?: { started_at: string; ended: boolean }) {
    responses = [runWith(build, logStart)];
    store.invalidateRun("r1");
    await settle();
    return store.peekRunState("r1")?.root;
  }

  it("keeps a resumed step's start at its attempt's open", async () => {
    const root = await read(step("build", { status: "running", startedAt: RESUMED }), {
      started_at: OPENED,
      ended: false,
    });
    expect(root?.children?.[0]?.startedAt).toBe(OPENED);
  });

  it("keeps KAS's stamp on a leaf the log holds no attempt for", async () => {
    const root = await read(step("build", { status: "running", startedAt: RESUMED }));
    expect(root?.children?.[0]?.startedAt).toBe(RESUMED);
  });

  it("keeps a step that finished after a resume at its attempt's open", async () => {
    const root = await read(
      step("build", { status: "completed", startedAt: RESUMED, endedAt: "2026-03-04T06:00:00Z" }),
      { started_at: OPENED, ended: true },
    );
    expect(root?.children?.[0]?.startedAt).toBe(OPENED);
  });

  it("takes KAS's start for a step in flight past an ended attempt, which is a retry", async () => {
    const root = await read(step("build", { status: "running", startedAt: RESUMED }), {
      started_at: OPENED,
      ended: true,
    });
    expect(root?.children?.[0]?.startedAt).toBe(RESUMED);
  });

  it("gives a step KAS has not started no start", async () => {
    const root = await read(step("build"), { started_at: OPENED, ended: true });
    expect(root?.children?.[0]?.startedAt).toBeUndefined();
  });

  it("joins a resume's node_start frame like a read", async () => {
    await read(step("build", { status: "paused", startedAt: OPENED }), {
      started_at: OPENED,
      ended: false,
    });
    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["r1", "build"],
      status: "running",
      started_at: RESUMED,
    });
    const build = store.peekRunState("r1")?.root?.children?.[0];
    expect(build?.status).toBe("running");
    expect(build?.startedAt).toBe(OPENED);
  });

  it("takes a retry's node_start frame start past an ended attempt", async () => {
    await read(step("build", { status: "failed", startedAt: OPENED, endedAt: OPENED }), {
      started_at: OPENED,
      ended: true,
    });
    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["r1", "build"],
      status: "running",
      started_at: RESUMED,
    });
    expect(store.peekRunState("r1")?.root?.children?.[0]?.startedAt).toBe(RESUMED);
  });

  it("takes a retry's start after a landed node_complete, with no read between them", async () => {
    await read(step("build", { status: "running", startedAt: OPENED }), {
      started_at: OPENED,
      ended: false,
    });
    expect(
      store.applyRunProgress({
        workflow_id: "r1",
        node_path: ["r1", "build"],
        status: "failed",
        ended_at: "2026-03-04T05:10:00Z",
      }),
    ).toBe(true);
    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["r1", "build"],
      status: "running",
      started_at: RESUMED,
    });
    expect(store.peekRunState("r1")?.root?.children?.[0]?.startedAt).toBe(RESUMED);
    expect(fetches).toHaveLength(1);
  });

  it("ends an attempt on a node_complete whose status word this client does not know", async () => {
    await read(step("build", { status: "running", startedAt: OPENED }), {
      started_at: OPENED,
      ended: false,
    });
    expect(
      store.applyRunProgress({
        workflow_id: "r1",
        node_path: ["r1", "build"],
        status: "future-terminal",
        ended_at: "2026-03-04T05:10:00Z",
      }),
    ).toBe(true);
    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["r1", "build"],
      status: "running",
      started_at: RESUMED,
    });
    expect(store.peekRunState("r1")?.root?.children?.[0]?.startedAt).toBe(RESUMED);
  });

  it("keeps a step opened by a frame at that frame's start when a later frame resumes it", async () => {
    await read(step("build"));
    const LATER = "2026-03-04T06:00:00Z";
    for (const at of [OPENED, LATER]) {
      store.applyRunProgress({
        workflow_id: "r1",
        node_path: ["r1", "build"],
        status: "running",
        started_at: at,
      });
    }
    expect(store.peekRunState("r1")?.root?.children?.[0]?.startedAt).toBe(OPENED);
  });

  it("starts a repeat's pass, which the log holds no attempt for, at its earliest child's", async () => {
    const CODE = nodePathKey(["r1", "loop", "iter-0", "code"]);
    responses = [
      {
        workflowId: "r1",
        status: "running",
        root: {
          nodeId: "r1",
          type: "sequence",
          status: "running",
          startedAt: RESUMED,
          children: [
            {
              nodeId: "loop",
              type: "repeat",
              status: "running",
              startedAt: RESUMED,
              children: [
                {
                  nodeId: "iter-0",
                  type: "iteration",
                  status: "running",
                  iteration: 0,
                  startedAt: RESUMED,
                  children: [step("code", { status: "running", startedAt: RESUMED })],
                },
              ],
            },
          ],
        },
        stepStarts: {
          [nodePathKey(["r1", "loop"])]: { started_at: "2026-03-04T04:59:59.5Z", ended: false },
          [CODE]: { started_at: "2026-03-04T05:00:00.000000001Z", ended: false },
        },
      },
    ];
    store.invalidateRun("r1");
    await settle();
    const root = store.peekRunState("r1")?.root;
    const loop = root?.children?.[0];
    const pass = loop?.children?.[0];
    expect(pass?.children?.[0]?.startedAt).toBe("2026-03-04T05:00:00.000000001Z");
    expect(pass?.startedAt).toBe("2026-03-04T05:00:00.000000001Z");
    // A logged container keeps the log's own start, not its child's.
    expect(loop?.startedAt).toBe("2026-03-04T04:59:59.5Z");
    expect(root?.startedAt).toBe("2026-03-04T04:59:59.5Z");
  });
});

describe("nodesOfType", () => {
  it("finds a type at any depth, every pass included, in plan order", () => {
    const root: RunNode = {
      nodeId: "wf",
      type: "sequence",
      status: "running",
      children: [
        step("a"),
        {
          nodeId: "loop",
          type: "repeat",
          status: "running",
          children: [
            { nodeId: "loop#0", type: "sequence", status: "completed", children: [step("b")] },
            { nodeId: "loop#1", type: "sequence", status: "running", children: [step("b")] },
          ],
        },
        { nodeId: "w", type: "watch", status: "pending" },
      ],
    };
    expect(store.nodesOfType(root, "step").map((n) => n.nodeId)).toEqual(["a", "b", "b"]);
    expect(store.nodesOfType(root, "watch").map((n) => n.nodeId)).toEqual(["w"]);
    expect(store.nodesOfType(undefined, "step")).toEqual([]);
  });
});

describe("runIsLive counts a pause as live", () => {
  it("is true while running or paused, false once terminal", () => {
    // Built one at a time rather than spread from a list, because `exactOptionalPropertyTypes`
    // refuses `status: undefined` as a property value: an absent status and a status whose value is
    // undefined are different things to this compiler, and the absent one is what a run mid-launch
    // has.
    expect(store.runIsLive({ workflowId: "r1", status: "running" })).toBe(true);
    expect(store.runIsLive({ workflowId: "r1", status: "paused" })).toBe(true);
    expect(store.runIsLive({ workflowId: "r1", status: "completed" })).toBe(false);
    expect(store.runIsLive({ workflowId: "r1", status: "failed" })).toBe(false);
    expect(store.runIsLive({ workflowId: "r1", status: "aborted" })).toBe(false);
    expect(store.runIsLive({ workflowId: "r1", status: "unknown" })).toBe(true);
    expect(store.runIsLive({ workflowId: "r1" })).toBe(false);
    expect(store.runIsLive(undefined)).toBe(false);
  });
});

// noteRunChat: which chat's agent launched a run.
describe("noteRunChat refuses the two spellings of 'no launching chat'", () => {
  it("records a real chat id", () => {
    store.noteRunChat("wf-parented", "chat-7");
    expect(store.runChatID("wf-parented")).toBe("chat-7");
  });

  it("refuses the synthetic run key, which is a surface rather than a chat", () => {
    // A parentless run's LIFECYCLE frames carry an empty envelope chat id, but its ASKS are keyed
    // to `run:<workflowId>` because the dock queues per chat.
    store.noteRunChat("wf-parentless", "run:wf-parentless");
    expect(store.runChatID("wf-parentless")).toBe("");
  });

  it("refuses an empty chat id, the other spelling of parentless", () => {
    store.noteRunChat("wf-empty", "");
    expect(store.runChatID("wf-empty")).toBe("");
  });
});

// The live-runs inventory: the eviction sweep's exemption source. Event-fed, rebuilt from GET
// /api/runs/live, and degrading toward KEEPING — a stale exemption costs memory, a wrongly-evicted
// live chat costs correctness.

describe("runLabelOf", () => {
  it("names a run by the server's display name, not the state's label or recipe", async () => {
    responses = [
      {
        workflowId: "r1",
        runLabel: "nightly sweep",
        workflowName: "sweep.yaml",
        displayName: "the server's name",
      },
    ];
    store.invalidateRun("r1");
    await settle();
    expect(store.runLabelOf("r1")).toBe("the server's name");
  });

  it("never names a run by its recipe when the server names it with nothing", async () => {
    responses = [{ workflowId: "r2", workflowName: "workflow-from-prompt", displayName: "" }];
    store.invalidateRun("r2");
    await settle();
    expect(store.runLabelOf("r2")).toBe("");
  });

  // The state at the instant the server's own tab offer arrives: the tab exists and nothing has
  // been fetched for the run yet. "" rather than a placeholder, because which placeholder to show
  // is the tab layer's decision, not the store's.
  it("answers empty for a run nothing has been fetched for", () => {
    expect(store.runLabelOf("r3")).toBe("");
  });

  it("answers empty for a run whose state carries neither name", async () => {
    responses = [{ workflowId: "r4", status: "running" }];
    store.invalidateRun("r4");
    await settle();
    expect(store.runLabelOf("r4")).toBe("");
  });

  // run_started carries the label and its notice can land before the inspect read.
  it("names a run by its lifecycle frame while the state read is still held", async () => {
    store.noteRunLabel("r1", "nightly sweep");
    responses = [{ workflowId: "r1", displayName: "nightly sweep · resumed" }];
    store.invalidateRun("r1");
    expect(fetches).toHaveLength(1);
    expect(store.runLabelOf("r1")).toBe("nightly sweep");

    await settle();
    expect(store.runLabelOf("r1")).toBe("nightly sweep · resumed");
  });

  it("drops the frame's label with the rest of the run", () => {
    store.noteRunLabel("r2", "sweep.yaml");
    forget("r2");
    expect(store.runLabelOf("r2")).toBe("");
  });
});

/** Whether any live row this chat launched still reports EXECUTING. The store's own predicate
 *  for that question went with the eviction exemption it served; the FLAG survives, because the
 *  chat row's workflow mark reads it as its floor. */
function executingForChat(chatID: string): boolean {
  return store.liveRunsForChat(chatID).some((r) => r.executing);
}

describe("the live-runs inventory", () => {
  it("answers by chat for runs the live_run frames fed in", () => {
    frameRunLive("wf-live-1", "chat-a", true);
    expect(executingForChat("chat-a")).toBe(true);
    expect(executingForChat("chat-b")).toBe(false);

    frameRunGone("wf-live-1");
    expect(executingForChat("chat-a")).toBe(false);
  });

  // The narrowing Stage 2 exists for, and it is the whole reason the row carries two facts.
  it("clears executing for a chat whose run parked, and keeps the run in the inventory", () => {
    frameRunLive("wf-parked", "chat-parked", true);
    expect(executingForChat("chat-parked")).toBe(true);

    frameRunLive("wf-parked", "chat-parked", false);

    expect(
      executingForChat("chat-parked"),
      "a parked run writes nothing into its chat, so nothing may claim it is moving",
    ).toBe(false);
    expect(
      store.hasLiveRunForChat("chat-parked"),
      "the row must survive: the dot painter and the ask sweep both still need it",
    ).toBe(true);
    frameRunGone("wf-parked");
    expect(store.hasLiveRunForChat("chat-parked")).toBe(false);
  });

  it("reports no executing chat for a parentless run, and never answers for the empty chat", () => {
    frameRunLive("wf-parentless", "", true);
    expect(executingForChat("")).toBe(false);
    expect(store.hasLiveRunForChat("")).toBe(false);
    frameRunGone("wf-parentless");
  });

  // The ROW reader C2's floor is built on.
  it("answers a row per matching run, carrying the id the map holds it under", () => {
    frameRunLive("wf-a", "chat-x", true);
    frameRunLive("wf-b", "chat-x", false);
    frameRunLive("wf-c", "chat-y", true);

    const rows = store.liveRunsForChat("chat-x");

    // Sorted, because the answer's ORDER is the map's insertion order and no consumer depends on it
    // — asserting it would pin a fact nothing reads.
    expect([...rows].sort((a, b) => a.id.localeCompare(b.id))).toEqual([
      { id: "wf-a", chat: "chat-x", executing: true, started: 1 },
      { id: "wf-b", chat: "chat-x", executing: false, started: 1 },
    ]);
    expect(store.liveRunsForChat("chat-y"), "the other chat's own row").toEqual([
      { id: "wf-c", chat: "chat-y", executing: true, started: 1 },
    ]);
    expect(store.liveRunsForChat("chat-none"), "a chat with no run").toEqual([]);
    expect(store.liveRunsForChat(""), "the empty chat is never a subject").toEqual([]);
  });

  it("answers the same ids through the ids-only wrapper", () => {
    // Three callers ask only how many or which (`run-bar.ts` twice, `chat-settled.ts`'s `.length`),
    // and the wrapper exists so they do not each map the rows themselves. It reads THROUGH the row
    // reader, so the two cannot disagree about which runs belong to a chat.
    frameRunLive("wf-a", "chat-x", true);
    frameRunLive("wf-b", "chat-x", false);
    frameRunLive("wf-c", "chat-y", true);

    expect([...store.liveRunIDsForChat("chat-x")].sort()).toEqual(["wf-a", "wf-b"]);
    expect(store.liveRunIDsForChat("chat-y")).toEqual(["wf-c"]);
    expect(store.liveRunIDsForChat("chat-none")).toEqual([]);
  });

  it("survives the render cache dropping the run's card (forgetRun)", () => {
    // The disposed-run-card case: forgetRun is the CACHE's bound (last card unmounted), and a run
    // does not stop being live because nothing renders it — the row must survive for a chat nobody
    // is looking at.
    frameRunLive("wf-carded", "chat-carded", true);
    forget("wf-carded");
    expect(executingForChat("chat-carded")).toBe(true);
    frameRunGone("wf-carded");
  });

  it("a read newer than every frame replaces the frame-fed view", async () => {
    // Frame-fed state is stale in both directions after a gap: wf-stale settled while this client
    // was away, wf-missed started then.
    frameRunLive("wf-stale", "chat-stale", true);
    liveRunsReply = {
      runs: [
        { workflow_id: "wf-missed", chat_id: "chat-missed", executing: true },
        { workflow_id: "wf-parentless", chat_id: "", executing: true },
      ],
    };

    await store.refetchLiveRuns();

    expect(fetches).toContain("/api/runs/live");
    expect(executingForChat("chat-missed")).toBe(true);
    expect(executingForChat("chat-stale")).toBe(false);
    frameRunGone("wf-missed");
    frameRunGone("wf-parentless");
  });

  // The endpoint's own answer for a parked run, which is the case a boot lands in: a run paused
  // across a reload emits no frames at all, so the rebuild is the only thing that can say whether
  // its chat is still being written to.
  it("adopts the endpoint's executing verdict, clearing it for a parked run", async () => {
    liveRunsReply = {
      runs: [{ workflow_id: "wf-boot-parked", chat_id: "chat-boot", executing: false }],
    };

    await store.refetchLiveRuns();

    expect(executingForChat("chat-boot")).toBe(false);
    expect(
      store.hasLiveRunForChat("chat-boot"),
      "the run is still live, so the ask sweep must still see it",
    ).toBe(true);
    expect(
      store.runChatID("wf-boot-parked"),
      "a parked run's tab still nests under the chat that launched it",
    ).toBe("chat-boot");
    frameRunGone("wf-boot-parked");
  });

  // This endpoint is the only place the (run, launching chat) pairing arrives outside an SSE frame,
  // so without the seed `runChatID` answered "" for every live run after a reload — and on a run
  // whose step takes twenty minutes there is no frame to correct it, so the transcript card's link
  // and a `/run/{id}` deep link both opened the tab at the end of the strip rather than beside the
  // conversation.
  it("seeds which chat launched each live run, not just that it is live", async () => {
    liveRunsReply = {
      runs: [
        { workflow_id: "wf-reloaded", chat_id: "chat-reloaded", executing: true },
        { workflow_id: "wf-scheduled", chat_id: "", executing: true },
      ],
    };

    await store.refetchLiveRuns();

    expect(store.runChatID("wf-reloaded")).toBe("chat-reloaded");
    // A parentless run has no launching chat, so there is nothing to seed and nothing for a tab to
    // nest under.
    expect(store.runChatID("wf-scheduled")).toBe("");
    frameRunGone("wf-reloaded");
    frameRunGone("wf-scheduled");
  });

  // The other half a seeded pairing does not cover: a tab row's NAME comes from the run's own
  // state, which nothing else fetches for a run this client saw no frames for — a PAUSED run emits
  // none at all, so its row kept the factory's placeholder until a reader opened the run view.
  it("resolves each live run's cell, and reports each to the painter", async () => {
    // The run tabs whose rows the label paints hold the two runs.
    const unhold = store.registerRunStateDemand((id) => id === "r1" || id === "r2", "tree");
    onTestFinished(unhold);
    const reported: string[] = [];
    store.registerLiveRunObserver((id) => reported.push(id));
    liveRunsReply = {
      runs: [
        { workflow_id: "r1", chat_id: "chat-a", executing: true },
        { workflow_id: "r2", chat_id: "", executing: true },
      ],
    };
    responses = [
      { workflowId: "r1", displayName: "nightly sweep" },
      { workflowId: "r2", displayName: "sweep.yaml" },
    ];

    await store.refetchLiveRuns();
    expect(fetches).toEqual(["/api/runs/live", "/api/runs/r1", "/api/runs/r2"]);
    expect(reported).toEqual(["r1", "r2"]);

    await settle();
    expect(store.runLabelOf("r1")).toBe("nightly sweep");
    expect(store.runLabelOf("r2")).toBe("sweep.yaml");
    frameRunGone("r1");
    frameRunGone("r2");
  });

  // `forgetRun` drops the pairing while the row stays live, and no frame comes for a run whose row
  // does not move, so an unchanged row has to seed it again.
  it("seeds the pairing again for a row a read lists unchanged", async () => {
    frameRunLive("wf-paired", "chat-paired", true);
    forget("wf-paired");
    expect(store.runChatID("wf-paired"), "the cache's bound took the pairing").toBe("");
    liveRunsReply = {
      runs: [{ workflow_id: "wf-paired", chat_id: "chat-paired", executing: true }],
    };

    await store.refetchLiveRuns();

    expect(store.runChatID("wf-paired")).toBe("chat-paired");
    frameRunGone("wf-paired");
  });

  it("KEEPS the frame-fed state when the read fails, and retries later", async () => {
    frameRunLive("wf-kept", "chat-kept", true);
    liveRunsReply = null; // endpoint unreachable / non-2xx / undecodable

    await store.refetchLiveRuns();
    expect(
      executingForChat("chat-kept"),
      "a failed read must never clear to empty — degrade toward keeping",
    ).toBe(true);

    // The next read (gap or verdict) applies the server's answer.
    liveRunsReply = { runs: [] };
    await store.refetchLiveRuns();
    expect(executingForChat("chat-kept")).toBe(false);
  });
});

// `run_progress` is APPLIED, not answered with a fetch. That is what removes up to five concurrent
// `GET /api/runs/{id}` round trips per burst of node events, each one a JSON-RPC call to KAS
// returning the whole state tree.

/** Seed a run's cached state without a fetch, by resolving one. */
async function seedRun(id: string, state: RunState): Promise<void> {
  responses = [state];
  store.invalidateRun(id);
  await settle();
  fetches.length = 0;
}

describe("applyRunProgress writes the addressed node and issues no request", () => {
  it("applies a node_start to the leaf its path names", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "seq", type: "sequence", status: "running", children: [step("coder")] },
    });

    const landed = store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["seq", "coder"],
      status: "running",
      started_at: "2026-03-04T05:06:07Z",
    });

    expect(landed).toBe(true);
    expect(fetches).toHaveLength(0);
    const leaf = store.peekRunState("r1")?.root?.children?.[0];
    expect(leaf?.status).toBe("running");
    expect(leaf?.startedAt).toBe("2026-03-04T05:06:07Z");
  });

  it("finds an iteration container by its FRAME spelling, not the tree's", async () => {
    // KAS spells a repeat's per-iteration container `<repeatId>#<n>` in the state tree and
    // `iter-<n>` in a node path, so the client translates. Without that a step inside a loop is
    // unaddressable and every frame for it refetches.
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: {
        nodeId: "loop",
        type: "repeat",
        status: "running",
        children: [
          {
            nodeId: "loop#0",
            type: "sequence",
            status: "completed",
            iteration: 0,
            children: [step("body", { status: "completed" })],
          },
          {
            nodeId: "loop#1",
            type: "sequence",
            status: "running",
            iteration: 1,
            children: [step("body")],
          },
        ],
      },
    });

    expect(
      store.applyRunProgress({
        workflow_id: "r1",
        node_path: ["loop", "iter-1", "body"],
        status: "running",
      }),
    ).toBe(true);
    const iters = store.peekRunState("r1")?.root?.children ?? [];
    expect(iters[1]?.children?.[0]?.status).toBe("running");
    // The first pass of the loop must be untouched — the whole point of the path.
    expect(iters[0]?.children?.[0]?.status).toBe("completed");
  });

  it("addresses a slash-bearing node id by its own segments", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: {
        nodeId: "r",
        type: "sequence",
        status: "running",
        children: [
          { nodeId: "a/b", type: "sequence", status: "running", children: [step("c")] },
          {
            nodeId: "a",
            type: "sequence",
            status: "running",
            children: [{ nodeId: "b", type: "sequence", status: "running", children: [step("c")] }],
          },
        ],
      },
    });

    const landed = store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["r", "a/b", "c"],
      status: "completed",
    });

    expect(landed).toBe(true);
    const [slashed, nested] = store.peekRunState("r1")?.root?.children ?? [];
    expect(slashed?.children?.[0]?.status).toBe("completed");
    expect(nested?.children?.[0]?.children?.[0]?.status).toBe("pending");
  });

  it("addresses a node whose path is too long for an unhashed key", async () => {
    // Past keyenc's 8 KiB component limit a path's key is a hash, so the frame names segments.
    const long = "x".repeat(9 * 1024);
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "r", type: "sequence", status: "running", children: [step(long)] },
    });

    const landed = store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["r", long],
      status: "completed",
    });

    expect(landed).toBe(true);
    expect(store.peekRunState("r1")?.root?.children?.[0]?.status).toBe("completed");
  });

  it("is idempotent, because KAS duplicates progress frames across a resume", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "coder", type: "step", status: "pending" },
    });
    const frame = { workflow_id: "r1", node_path: ["coder"], status: "completed", ended_at: "T1" };
    store.applyRunProgress(frame);
    const once = store.peekRunState("r1")?.root;
    store.applyRunProgress(frame);
    expect(store.peekRunState("r1")?.root).toEqual(once);
  });

  it("keeps the fields the frame does NOT carry", async () => {
    // A `watch_poll` carries a path and no status, and a `node_complete` carries no `started_at`. A
    // frame states what changed, so an absent field must not blank what node_start already left.
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "w", type: "watch", status: "running", startedAt: "T0" },
    });

    store.applyRunProgress({ workflow_id: "r1", node_path: ["w"] });
    expect(store.peekRunState("r1")?.root?.status).toBe("running");
    expect(store.peekRunState("r1")?.root?.startedAt).toBe("T0");

    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["w"],
      status: "completed",
      ended_at: "T9",
    });
    expect(store.peekRunState("r1")?.root?.startedAt).toBe("T0");
    expect(store.peekRunState("r1")?.root?.endedAt).toBe("T9");
  });

  it("drops a status word it does not know rather than writing it into the union", async () => {
    // The frame forwards KAS's own word as a plain string. Every renderer switches on the node's
    // status, so a new upstream word landing in the field would reach those switches with no case;
    // the next refetch carries the truth.
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "coder", type: "step", status: "running" },
    });
    store.applyRunProgress({ workflow_id: "r1", node_path: ["coder"], status: "quantum" });
    expect(store.peekRunState("r1")?.root?.status).toBe("running");
  });

  it("copies the spine rather than mutating it, so a reader's held value is stable", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: {
        nodeId: "seq",
        type: "sequence",
        status: "running",
        children: [step("a"), step("b")],
      },
    });
    const before = store.peekRunState("r1");
    const untouchedSibling = before?.root?.children?.[1];

    store.applyRunProgress({ workflow_id: "r1", node_path: ["seq", "a"], status: "running" });

    const after = store.peekRunState("r1");
    expect(after).not.toBe(before);
    expect(before?.root?.children?.[0]?.status).toBe("pending");
    // Siblings are shared by reference: only the matched spine is rebuilt.
    expect(after?.root?.children?.[1]).toBe(untouchedSibling);
  });

  // A frame that moves nothing must cost nothing. The store's value is what every reader watches
  // and it dedups by IDENTITY, so handing back a new object for an unchanged tree wakes every
  // subscriber to repaint the same pixels.
  it("does not reassign the state for a frame that moves nothing", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: {
        nodeId: "seq",
        type: "sequence",
        status: "running",
        children: [{ nodeId: "w", type: "watch", status: "running", startedAt: "T0" }],
      },
    });
    const before = store.peekRunState("r1");

    // The watch_poll shape: the node's path and the status it already holds.
    const landed = store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["seq", "w"],
      status: "running",
    });

    // LANDED, so the caller must not refetch — "nothing changed" is not "I could not apply this",
    // and conflating them would put the HTTP round trip back on every poll.
    expect(landed).toBe(true);
    expect(store.peekRunState("r1")).toBe(before);
  });

  // The same claim one level up: an unchanged leaf must not rebuild the spine above it either, or
  // the root identity changes and the saving is lost.
  it("leaves the spine alone when the addressed leaf did not move", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: {
        nodeId: "seq",
        type: "sequence",
        status: "running",
        children: [{ nodeId: "w", type: "watch", status: "running" }, step("b")],
      },
    });
    const root = store.peekRunState("r1")?.root;

    store.applyRunProgress({ workflow_id: "r1", node_path: ["seq", "w"], status: "running" });

    expect(store.peekRunState("r1")?.root).toBe(root);
  });

  // And the guard must not swallow a real change. A frame carrying a field the node does not hold
  // is a change, however small.
  it("still reassigns when the frame moves one field", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "w", type: "watch", status: "running" },
    });
    const before = store.peekRunState("r1");

    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["w"],
      status: "running",
      started_at: "T1",
    });

    expect(store.peekRunState("r1")).not.toBe(before);
    expect(store.peekRunState("r1")?.root?.startedAt).toBe("T1");
  });

  // KAS sends `node_start` twice per step, each stamped on arrival.
  it("keeps the start a running node holds when that start is announced again", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "coder", type: "step", status: "running", startedAt: "2026-10-08T10:00:00Z" },
    });
    const gen = store.peekRunState("r1")?.root?.startGen;

    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["coder"],
      status: "running",
      started_at: "2026-10-08T10:00:01Z",
    });

    const root = store.peekRunState("r1")?.root;
    expect([root?.startedAt, root?.startGen]).toEqual(["2026-10-08T10:00:00Z", gen]);
  });

  it("starts a finished node afresh, without the end its last execution left", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: {
        nodeId: "coder",
        type: "step",
        status: "failed",
        startedAt: "2026-10-08T10:00:00Z",
        endedAt: "2026-10-08T10:00:05Z",
        failureReason: "boom",
        sessionId: "sess-a",
      },
    });
    const gen = store.peekRunState("r1")?.root?.startGen ?? 0;

    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["coder"],
      status: "running",
      started_at: "2026-10-08T10:01:00Z",
    });

    const root = store.peekRunState("r1")?.root;
    expect(root?.startedAt).toBe("2026-10-08T10:01:00Z");
    expect(root?.startGen).toBeGreaterThan(gen);
    expect([root?.endedAt, root?.failureReason, root?.sessionId]).toEqual([
      undefined,
      undefined,
      undefined,
    ]);
  });

  it("writes the session the second node_start names onto the execution the first opened", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "coder", type: "step", status: "running", startedAt: "2026-10-08T10:00:00Z" },
    });
    const gen = store.peekRunState("r1")?.root?.startGen;

    store.applyRunProgress({
      workflow_id: "r1",
      node_path: ["coder"],
      status: "running",
      started_at: "2026-10-08T10:00:01Z",
      session_id: "sess-a",
    });

    const root = store.peekRunState("r1")?.root;
    expect([root?.sessionId, root?.startGen]).toEqual(["sess-a", gen]);
  });
});

describe("applyRunProgress refuses what it cannot express, so the caller refetches", () => {
  it("refuses a frame with no node path (loop_iteration, steps_queued, paused)", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "coder", type: "step", status: "running" },
    });
    expect(store.applyRunProgress({ workflow_id: "r1" })).toBe(false);
    expect(store.applyRunProgress({ workflow_id: "r1", node_path: [] })).toBe(false);
  });

  it("refuses a run it holds no state for", () => {
    expect(store.applyRunProgress({ workflow_id: "r4", node_path: ["coder"] })).toBe(false);
  });

  it("refuses a path this tree does not hold, which is a freshly-created container", async () => {
    await seedRun("r1", {
      workflowId: "r1",
      status: "running",
      root: { nodeId: "seq", type: "sequence", status: "running", children: [step("a")] },
    });
    expect(store.applyRunProgress({ workflow_id: "r1", node_path: ["seq", "b"] })).toBe(false);
    expect(store.applyRunProgress({ workflow_id: "r1", node_path: ["other", "a"] })).toBe(false);
  });
});

// The verbs ride the run read, so they can never disagree with the state the dock shows beside them:
// a separate request on its own clock left a paused run on its pending-pause row (Stop alone) until a reload.
describe("the run read carries the run's verbs", () => {
  const live: RunControlsResponse = { verbs: ["pause", "cancel"], refused: {} };
  const pending: RunControlsResponse = {
    verbs: ["cancel"],
    refused: { pause: "A pause is already requested." },
  };
  const paused: RunControlsResponse = { verbs: ["resume", "cancel"], refused: {} };

  /** One run read answering `state` with `controls` beside it. */
  async function readWith(id: string, state: RunState, controls: unknown): Promise<void> {
    responses = [state];
    replyExtra = { controls };
    store.invalidateRun(id);
    await settle();
    await settle();
  }

  it("offers Resume from the read that found the run paused, with no second request", async () => {
    await readWith("r1", { workflowId: "r1", status: "paused" }, paused);
    expect(store.runControls("r1")?.verbs).toEqual(["resume", "cancel"]);
    expect(fetches).toEqual(["/api/runs/r1"]);
  });

  it("moves the verbs on every read: pending pause, then the pause settling", async () => {
    await readWith("r1", { workflowId: "r1", status: "running" }, live);
    await readWith(
      "r1",
      { workflowId: "r1", status: "running", pausePending: { initiator: "user" } },
      pending,
    );
    expect(store.runControls("r1")?.verbs).toEqual(["cancel"]);
    await readWith("r1", { workflowId: "r1", status: "paused" }, paused);
    expect(store.runControls("r1")?.verbs).toEqual(["resume", "cancel"]);
  });

  it("writes the verbs before the state, so a reader woken by the state sees its verbs", async () => {
    await readWith("r1", { workflowId: "r1", status: "running" }, live);
    const seen: (readonly string[] | undefined)[] = [];
    const stop = effect(() => {
      store.runState("r1");
      seen.push(untracked(() => store.runControls("r1")?.verbs));
    });
    await readWith("r1", { workflowId: "r1", status: "paused" }, paused);
    stop();
    expect(seen).toEqual([
      ["pause", "cancel"],
      ["resume", "cancel"],
    ]);
  });

  it("draws no verb for a read without controls or with an answer this build cannot read", async () => {
    await readWith("r1", { workflowId: "r1", status: "running" }, live);
    await readWith("r1", { workflowId: "r1", status: "running" }, undefined);
    expect(store.runControls("r1")).toBeUndefined();
    await readWith("r1", { workflowId: "r1", status: "running" }, live);
    await readWith("r1", { workflowId: "r1", status: "running" }, { verbs: "pause" });
    expect(store.runControls("r1")).toBeUndefined();
  });

  // A failed read writes neither half, so the verbs stay paired with the state still on screen,
  // and the read's retry ladder brings both back together.
  it("keeps the verbs with the state across a failed read and takes both from its retry", async () => {
    vi.useFakeTimers();
    try {
      await readWith("r1", { workflowId: "r1", status: "running" }, pending);
      store.invalidateRun("r1"); // nothing queued, so the read fails
      await settle();
      await settle();
      expect(store.runControls("r1")?.verbs).toEqual(["cancel"]);
      expect(store.peekRunState("r1")?.status).toBe("running");

      responses = [{ workflowId: "r1", status: "paused" }];
      replyExtra = { controls: paused };
      await vi.advanceTimersByTimeAsync(1000);
      await settle();
      await settle();
      expect(store.runControls("r1")?.verbs).toEqual(["resume", "cancel"]);
      expect(store.peekRunState("r1")?.status).toBe("paused");
    } finally {
      vi.useRealTimers();
    }
  });

  it("forgets the verbs with the run", async () => {
    await readWith("r1", { workflowId: "r1", status: "paused" }, paused);
    forget("r1");
    expect(store.runControls("r1")).toBeUndefined();
  });
});

// The retry ladder behind a read that produced nothing.

describe("the retry ladder behind a run read that produced nothing", () => {
  afterEach(async () => {
    // Drain anything still in flight before handing the clock back: `forgetRun` does not clear the
    // in-flight guard, so a straggling read would decide the next case rather than this one.
    await settle();
    vi.useRealTimers();
  });

  it("climbs three rungs at a doubling delay, then stops and says so", async () => {
    vi.useFakeTimers();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    responses = [undefined, undefined, undefined, undefined];

    store.invalidateRun("r1");
    await settle();
    expect(fetches).toHaveLength(1);

    // Each rung is bracketed, because a flat delay produces the same COUNTS: what separates the two
    // is that nothing is due one millisecond before the doubled delay.
    await vi.advanceTimersByTimeAsync(999);
    expect(fetches).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(fetches).toHaveLength(2);
    await settle();

    await vi.advanceTimersByTimeAsync(1999);
    expect(fetches).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(fetches).toHaveLength(3);
    await settle();

    await vi.advanceTimersByTimeAsync(3999);
    expect(fetches).toHaveLength(3);
    await vi.advanceTimersByTimeAsync(1);
    expect(fetches).toHaveLength(4);
    await settle();

    // Bounded: a run the server will never describe stops being asked about rather than being
    // polled for the life of the document.
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetches).toHaveLength(4);
    expect(warn).toHaveBeenCalledTimes(1);
  });

  it("arms NOTHING and says nothing for a run the server has settled", async () => {
    // The whole point of reading the status: before it, a run the server had permanently forgotten
    // cost three retries and a warn per transport gap — four reads for an answer that cannot
    // change.
    vi.useFakeTimers();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    responses = [undefined];
    failStatuses = [404];

    store.invalidateRun("r1");
    await settle();
    expect(fetches).toHaveLength(1);

    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetches).toHaveLength(1);
    expect(warn).not.toHaveBeenCalled();
  });

  it("still climbs for a 503, and the line it gives up on names that status", async () => {
    // The skip is narrow to ONE status rather than to any failure carrying one: a 503 is the server
    // starting up or shutting down, which says nothing about whether this run exists, so it keeps
    // the bounded ladder.
    vi.useFakeTimers();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    responses = [undefined, undefined, undefined, undefined];
    failStatuses = [503, 503, 503, 503];

    store.invalidateRun("r1");
    await settle();
    await vi.advanceTimersByTimeAsync(1000);
    await settle();
    await vi.advanceTimersByTimeAsync(2000);
    await settle();
    await vi.advanceTimersByTimeAsync(4000);
    await settle();
    expect(fetches).toHaveLength(4);

    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn.mock.calls[0]?.[0]).toContain("503");
  });

  it("drops a rung a transient left ARMED once the server settles", async () => {
    // The coalescing pair, the first half failing transiently and the trailing one settling: read
    // 1's rung is armed while read 2 runs, so the skip has to CANCEL it rather than merely decline
    // to arm — otherwise the rung fires and fetches an answer this read already has.
    vi.useFakeTimers();
    responses = [undefined, undefined];
    failStatuses = [502, 404];

    store.invalidateRun("r1");
    store.invalidateRun("r1");
    await settle();
    await settle();
    expect(fetches).toHaveLength(2);

    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetches).toHaveLength(2);
  });

  it("is answered by a read that lands anywhere, not only by its own rung", async () => {
    // The next SSE frame normally beats the ladder to it, and a read that ANSWERED leaves nothing
    // to retry.
    vi.useFakeTimers();
    responses = [undefined, { workflowId: "r1", status: "running" }];

    store.invalidateRun("r1");
    await settle();
    store.invalidateRun("r1");
    await settle();
    expect(fetches).toHaveLength(2);

    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetches).toHaveLength(2);
  });

  it("lets a trailing read REPLACE the armed rung rather than leaving one beside it", async () => {
    // The coalescing pair, both halves failing: the first read arms a rung and the trailing one
    // then fails too. The newest failure owns the rung, and it inherits the count — two armed
    // timers would fetch twice per rung and widen the ladder.
    vi.useFakeTimers();
    responses = [undefined, undefined, undefined];

    store.invalidateRun("r1");
    store.invalidateRun("r1");
    await settle();
    await settle();
    expect(fetches).toHaveLength(2);

    // The first read's own rung was due here, and went with it.
    await vi.advanceTimersByTimeAsync(1000);
    expect(fetches).toHaveLength(2);
    // The replacement's, at the second rung's delay because the count carried over.
    await vi.advanceTimersByTimeAsync(1000);
    expect(fetches).toHaveLength(3);
  });

  it("marks a run the server answers 404 for as gone, until a read answers or the run is forgotten", async () => {
    responses = [undefined, { workflowId: "r1", status: "completed" }, undefined];
    failStatuses = [404, 404];
    const seen: boolean[] = [];
    const stop = effect(() => {
      seen.push(store.runGone("r1"));
    });

    store.invalidateRun("r1");
    await settle();
    expect(store.runGone("r1")).toBe(true);
    // Subscribed: a card's effect re-runs when the run turns out to be gone.
    expect(seen).toEqual([false, true]);

    store.invalidateRun("r1");
    await settle();
    expect(store.runGone("r1")).toBe(false);

    store.invalidateRun("r1");
    await settle();
    expect(store.runGone("r1")).toBe(true);
    stop();
    forget("r1");
    expect(store.runGone("r1")).toBe(false);
  });

  it("asks nothing for an empty run id", async () => {
    store.invalidateRun("");
    await settle();
    expect(fetches).toEqual([]);
  });

  it.each([".", ".."])("settles a run id of %j as gone, unsent and unretried", async (id) => {
    vi.useFakeTimers();
    store.invalidateRun(id);
    await settle();
    expect(store.runGone(id)).toBe(true);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetches).toEqual([]);
  });

  it("does not call a run gone for a failure that is not a 404", async () => {
    vi.useFakeTimers();
    responses = [undefined];
    failStatuses = [502];

    store.invalidateRun("r1");
    await settle();
    expect(store.runGone("r1")).toBe(false);
  });

  it("is dropped with the run, so a rung cannot fetch for a card nothing renders", async () => {
    vi.useFakeTimers();
    responses = [undefined];

    store.invalidateRun("r2");
    await settle();
    expect(fetches).toHaveLength(1);

    forget("r2");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetches).toHaveLength(1);
  });
});

describe("forgetRun asks the registered demands before it drops anything", () => {
  beforeEach(() => {
    holdTrees = false;
  });
  const unregisters: (() => void)[] = [];

  function demand(fn: (workflowID: string) => boolean): void {
    unregisters.push(store.registerRunStateDemand(fn, "tree"));
  }

  afterEach(() => {
    for (const un of unregisters.splice(0)) {
      un();
    }
    forget("r1");
    forget("r2");
  });

  it("keeps the cell a demand claims, and asks it about the RUN", async () => {
    await seedRun("r1", { workflowId: "r1", status: "running" });
    const claim = vi.fn(() => true);
    demand(claim);

    forget("r1");

    expect(store.peekRunState("r1")?.status).toBe("running");
    expect(claim).toHaveBeenCalledWith("r1");
  });

  it("still drops a run no demand claims, so the bound is per RUN", async () => {
    await seedRun("r1", { workflowId: "r1", status: "running" });
    await seedRun("r2", { workflowId: "r2", status: "running" });
    demand((id) => id === "r1");

    forget("r1");
    forget("r2");

    expect(store.peekRunState("r1")?.status, "claimed").toBe("running");
    expect(store.peekRunState("r2"), "unclaimed, so the cache is still bounded").toBeUndefined();
  });

  it("drops the run once its demand unregisters", async () => {
    await seedRun("r1", { workflowId: "r1", status: "running" });
    const un = store.registerRunStateDemand(() => true, "tree");

    forget("r1");
    expect(store.peekRunState("r1")?.status).toBe("running");

    un();
    forget("r1");

    expect(store.peekRunState("r1")).toBeUndefined();
  });
});

describe("a step's live pause and retry reasons", () => {
  it("keeps a retry wait running with KAS's sentence, until the step starts again", async () => {
    await seedRun("r-retry", {
      workflowId: "r-retry",
      status: "running",
      root: {
        nodeId: "seq",
        type: "sequence",
        status: "running",
        children: [step("coder", { status: "running", startedAt: "T0" })],
      },
    });

    store.applyRunProgress({
      workflow_id: "r-retry",
      node_path: ["seq", "coder"],
      status: "running",
      retry_reason: "Waiting 30s to retry after a network error.",
    });
    let leaf = store.peekRunState("r-retry")?.root?.children?.[0];
    expect(leaf?.status).toBe("running");
    expect(leaf?.retryReason).toBe("Waiting 30s to retry after a network error.");

    store.applyRunProgress({
      workflow_id: "r-retry",
      node_path: ["seq", "coder"],
      status: "running",
      started_at: "T1",
    });
    leaf = store.peekRunState("r-retry")?.root?.children?.[0];
    expect(leaf?.retryReason).toBeUndefined();
  });

  it("records a pause's reason and drops it when the step runs again", async () => {
    await seedRun("r-pause", {
      workflowId: "r-pause",
      status: "running",
      root: { nodeId: "coder", type: "step", status: "running", startedAt: "T0" },
    });

    store.applyRunProgress({
      workflow_id: "r-pause",
      node_path: ["coder"],
      status: "paused",
      pause_reason: "Step 'coder' was paused via update_status.",
    });
    expect(store.peekRunState("r-pause")?.root?.pauseReason).toBe(
      "Step 'coder' was paused via update_status.",
    );

    store.applyRunProgress({ workflow_id: "r-pause", node_path: ["coder"], status: "running" });
    expect(store.peekRunState("r-pause")?.root?.pauseReason).toBeUndefined();
  });
});

describe("the run read's plan revision", () => {
  it("rides the state with any outcome word KAS sends, and a malformed one is left out", async () => {
    replyExtra = { plan_update: { outcome: "rejected", pending: 2, reason: "unknown agent" } };
    await seedRun("r-plan", { workflowId: "r-plan", status: "running" });
    expect(store.peekRunState("r-plan")?.planUpdate).toEqual({
      outcome: "rejected",
      pending: 2,
      reason: "unknown agent",
    });

    replyExtra = { plan_update: { outcome: "superseded", pending: 1 } };
    await seedRun("r-plan", { workflowId: "r-plan", status: "running" });
    expect(store.peekRunState("r-plan")?.planUpdate).toEqual({ outcome: "superseded", pending: 1 });

    replyExtra = { plan_update: { outcome: 7 } };
    await seedRun("r-plan", { workflowId: "r-plan", status: "running" });
    expect(store.peekRunState("r-plan")?.planUpdate).toBeUndefined();
  });
});

describe("a run's log orders its turns by the run's own ordinal", () => {
  const opened = (turn: string, n: number) => ({
    id: `${turn}-0`,
    turn,
    lane: "",
    kind: "turn_open" as const,
    payload: { source: "workflow_step", node_path: "r-order:coder", n },
    seq: 0,
    ts: 0,
  });

  it("seats a turn a step read adopts late before the newer one the stream opened", () => {
    store.openRunTurn("r-order", opened("t-second", 2));
    store.openRunTurn("r-order", opened("t-first", 1));
    store.openRunTurn("r-order", opened("t-third", 3));
    expect(store.runTurnSource("r-order").turn_order).toEqual(["t-first", "t-second", "t-third"]);
  });
});

describe("rereadUnansweredRuns re-reads each held run whose newest read missed", () => {
  beforeEach(() => {
    holdTrees = false;
  });
  const unregisters: (() => void)[] = [];

  function hold(...ids: string[]): () => void {
    const un = store.registerRunStateDemand((id) => ids.includes(id), "tree");
    unregisters.push(un);
    return un;
  }

  afterEach(async () => {
    await settle();
    for (const un of unregisters.splice(0)) {
      un();
    }
    for (const id of ["wf_1", "wf_2", "wf_3"]) {
      forget(id);
    }
  });

  it("re-reads a run whose read failed, and not one that answered or is gone", async () => {
    hold("wf_1", "wf_2", "wf_3");
    failStatuses = [502];
    store.invalidateRun("wf_1");
    await settle();
    responses = [{ workflowId: "wf_2", status: "running" }];
    store.invalidateRun("wf_2");
    await settle();
    failStatuses = [404];
    store.invalidateRun("wf_3");
    await settle();
    fetches.length = 0;

    responses = [{ workflowId: "wf_1", status: "running" }];
    store.rereadUnansweredRuns();
    await settle();
    expect(fetches).toEqual(["/api/runs/wf_1"]);
    expect(store.runState("wf_1")?.status).toBe("running");

    fetches.length = 0;
    store.rereadUnansweredRuns();
    await settle();
    expect(fetches, "a run that answered since").toEqual([]);
  });

  it("re-reads no run nobody holds any more", async () => {
    const un = hold("wf_1");
    failStatuses = [502];
    store.invalidateRun("wf_1");
    await settle();
    un();
    fetches.length = 0;

    store.rereadUnansweredRuns();
    await settle();
    expect(fetches).toEqual([]);
  });
});

describe("rereadHeldRuns re-reads every run a reader holds", () => {
  beforeEach(() => {
    holdTrees = false;
  });
  const unregisters: (() => void)[] = [];

  function hold(...ids: string[]): void {
    unregisters.push(store.registerRunStateDemand((id) => ids.includes(id), "tree"));
  }

  afterEach(async () => {
    await settle();
    for (const un of unregisters.splice(0)) {
      un();
    }
    for (const id of ["wf_1", "wf_2", "wf_3"]) {
      forget(id);
      frameRunGone(id);
    }
  });

  it("reads each held run once, and no run nobody holds", async () => {
    await seedRun("wf_1", { workflowId: "wf_1", status: "running" });
    await seedRun("wf_2", { workflowId: "wf_2", status: "running" });
    hold("wf_1");

    responses = [{ workflowId: "wf_1", status: "completed" }];
    store.rereadHeldRuns();
    await settle();

    expect(fetches).toEqual(["/api/runs/wf_1"]);
    expect(store.runState("wf_1")?.status).toBe("completed");
  });

  it("sends no read when no run is held", async () => {
    await seedRun("wf_1", { workflowId: "wf_1", status: "running" });
    store.rereadHeldRuns();
    await settle();
    expect(fetches).toEqual([]);

    forget("wf_1");
    hold("wf_2");
    store.rereadHeldRuns();
    await settle();
    expect(fetches).toEqual([]);
  });

  it("reads again on every call", async () => {
    await seedRun("wf_1", { workflowId: "wf_1", status: "running" });
    hold("wf_1");

    responses = [{ workflowId: "wf_1", status: "running" }];
    store.rereadHeldRuns();
    await settle();
    responses = [{ workflowId: "wf_1", status: "running" }];
    store.rereadHeldRuns();
    await settle();

    expect(fetches).toEqual(["/api/runs/wf_1", "/api/runs/wf_1"]);
  });

  it("a call while a read is out adds one trailing read", async () => {
    await seedRun("wf_1", { workflowId: "wf_1", status: "running" });
    hold("wf_1");
    responses = [
      { workflowId: "wf_1", status: "running" },
      { workflowId: "wf_1", status: "completed" },
    ];

    store.invalidateRun("wf_1");
    store.rereadHeldRuns();
    store.rereadHeldRuns();
    await settle();
    await settle();

    expect(fetches).toEqual(["/api/runs/wf_1", "/api/runs/wf_1"]);
    expect(store.runState("wf_1")?.status).toBe("completed");
  });

  it("readRunUnlessOut asks nothing while a read is out", async () => {
    hold("wf_1");
    responses = [{ workflowId: "wf_1", status: "running" }];
    store.invalidateRun("wf_1");
    store.readRunUnlessOut("wf_1");
    await settle();
    await settle();
    expect(fetches).toEqual(["/api/runs/wf_1"]);

    fetches.length = 0;
    responses = [{ workflowId: "wf_1", status: "running" }];
    store.readRunUnlessOut("wf_1");
    await settle();
    expect(fetches).toEqual(["/api/runs/wf_1"]);
  });

  it("the live-run read reads only a held run with no state", async () => {
    await seedRun("wf_1", { workflowId: "wf_1", status: "running" });
    hold("wf_1", "wf_2");
    liveRunsReply = {
      runs: [
        { workflow_id: "wf_1", chat_id: "", executing: true },
        { workflow_id: "wf_2", chat_id: "", executing: true },
        { workflow_id: "wf_3", chat_id: "", executing: true },
      ],
    };
    responses = [{ workflowId: "wf_2", status: "running" }];

    await store.refetchLiveRuns();

    expect(fetches.filter((p) => p !== "/api/runs/live")).toEqual(["/api/runs/wf_2"]);
  });

  it("an inventory read that lists a held run unchanged reads it when it has no state", async () => {
    liveRunsReply = { runs: [{ workflow_id: "wf_1", chat_id: "", executing: true }] };
    await store.refetchLiveRuns();
    expect(fetches, "nobody holds the run yet").toEqual(["/api/runs/live"]);

    hold("wf_1");
    fetches.length = 0;
    liveRunsReply = {
      runs: [
        { workflow_id: "wf_1", chat_id: "", executing: true },
        { workflow_id: "wf_2", chat_id: "", executing: true },
      ],
    };
    responses = [{ workflowId: "wf_1", status: "running" }];

    await store.refetchLiveRuns();

    expect(fetches.filter((p) => p !== "/api/runs/live")).toEqual(["/api/runs/wf_1"]);
  });
});
