// The on-demand step-transcript reader: which URL it asks for, when it declines to ask, how it
// GRADES a failure, and what it commits to the run store.

import { describe, it, expect, vi, beforeEach } from "vitest";
import type { Entry, OpenEntry } from "./types.js";
import type { RunStepTranscript } from "./wire/types.gen.js";

const apiGetTypedOrError = vi.fn<(url: string, decode: unknown) => Promise<unknown>>();

vi.mock("./api-client.js", () => ({
  apiGetTypedOrError: (url: string, decode: unknown) => apiGetTypedOrError(url, decode),
  // Present-but-inert so real-ESM linking succeeds whatever else this graph reaches (`run-store.js`
  // imports two of these). No case here calls them.
  apiGet: vi.fn(),
  apiGetOrError: vi.fn(),
  apiGetTyped: vi.fn(),
  apiPost: vi.fn(),
}));

const {
  clearStepTranscripts,
  requestStepTranscript,
  rereadStepTranscript,
  rereadUnavailableSteps,
  requestStepCapture,
  stepCapture,
  stepRead,
  stepTranscriptVersion,
} = await import("./run-step-transcript.js");
const { appendRunEntry, runStepHoles, runTurnSource } = await import("./run-store.js");

/** The envelope `apiGetTypedOrError` answers with, structurally — `ApiResult` is private to
 *  `api-client.ts` and the consumer destructures rather than naming it. */
interface Envelope {
  readonly ok: boolean;
  readonly status: number;
  readonly data: RunStepTranscript | null;
  readonly error: string;
}

/** A 2xx envelope carrying a decoded reply in the shape the endpoint answers with. */
function ok(over: Partial<RunStepTranscript> = {}): Envelope {
  const body: RunStepTranscript = {
    workflow_id: "wf_1",
    node_path: "wf_1/a",
    state: "ready",
    source: "log",
    entries: [],
    open_entries: [],
    subject: [],
    ...over,
  };
  return { ok: true, status: 200, data: body, error: "" };
}

/** A FAILURE envelope at `status`. `data` is null by construction on this side: `toApiResult`
 *  collapses it, because a caller handed a status has no business reading a body the transport
 *  rejected. */
function fail(status: number): Envelope {
  return { ok: false, status, data: null, error: "refused" };
}

/** The `turn_open` that opens a step's turn: `seq` 0 by definition. */
function turnOpen(turn: string, nodePath: string): Entry {
  return {
    id: `${turn}-open`,
    turn,
    kind: "turn_open",
    seq: 0,
    ts: 0,
    payload: { source: "workflow_step", node_path: nodePath, n: 1 },
  };
}

function text(turn: string, seq: number, body: string): Entry {
  return { id: `${turn}-${String(seq)}`, turn, kind: "text", seq, ts: 0, payload: { text: body } };
}

/** A lane's open tail, which never reaches the log and has no `seq`. */
function tail(turn: string, body: string): OpenEntry {
  return { turn, id: `${turn}-tail`, kind: "text", text: body, n: 1 };
}

function entryIDs(workflowID: string, turnID: string): string[] {
  return (runTurnSource(workflowID).turns.get(turnID)?.entries ?? []).map((e) => e.id);
}

async function ask(workflowID: string, nodePath: string, answer: unknown): Promise<void> {
  apiGetTypedOrError.mockResolvedValueOnce(answer);
  requestStepTranscript(workflowID, nodePath);
  // Three turns: the fetch's own await, the `finally`, and the caller's read.
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

/** Ask, with the fetch queued to THROW rather than answer. */
async function reject(workflowID: string, nodePath: string): Promise<void> {
  apiGetTypedOrError.mockRejectedValueOnce(new Error("boom"));
  requestStepTranscript(workflowID, nodePath);
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

beforeEach(() => {
  clearStepTranscripts();
  apiGetTypedOrError.mockReset();
  stepTranscriptVersion.value = 0;
});

describe("run-step-transcript: the URL", () => {
  it("names the run once and sends the node path key in the path query", async () => {
    await ask("wf_1", "wf_1:loop:iter-0:build", ok());
    expect(apiGetTypedOrError.mock.calls[0]?.[0]).toBe(
      "/api/runs/wf_1/steps?path=wf_1%3Aloop%3Aiter-0%3Abuild",
    );
  });

  // A raw `#` would truncate the path at the fragment.
  it("encodes a key's own metacharacters", async () => {
    await ask("wf_1", "wf_1:a b#0:build", ok());
    expect(apiGetTypedOrError.mock.calls[0]?.[0]).toBe(
      "/api/runs/wf_1/steps?path=wf_1%3Aa+b%230%3Abuild",
    );
  });

  it("asks for two different URLs for two steps a slash join spells alike", async () => {
    await ask("wf_1", "wf_1:a/b:c", ok());
    await ask("wf_1", "wf_1:a:b/c", ok());
    expect(apiGetTypedOrError.mock.calls.map((c) => c[0])).toEqual([
      "/api/runs/wf_1/steps?path=wf_1%3Aa%2Fb%3Ac",
      "/api/runs/wf_1/steps?path=wf_1%3Aa%3Ab%2Fc",
    ]);
  });
});

describe("run-step-transcript: a run id seg refuses", () => {
  it.each([".", ".."])(
    "settles the transcript read of run %j as unaddressable, unsent",
    async (id) => {
      requestStepTranscript(id, "wf_1/a");
      await Promise.resolve();
      await Promise.resolve();
      expect(stepRead(id, "wf_1/a")?.state).toBe("unaddressable");
      rereadUnavailableSteps();
      requestStepTranscript(id, "wf_1/a");
      expect(apiGetTypedOrError).not.toHaveBeenCalled();
    },
  );

  it.each([
    ["", "wf_1/a"],
    [".", "wf_1/a"],
    ["..", "wf_1/a"],
    ["wf_1", ""],
  ])("asks for no capture of run %j step %j and throws nothing", (id, path) => {
    expect(() => {
      requestStepCapture(id, path);
      requestStepCapture(id, path);
    }).not.toThrow();
    expect(stepCapture(id, path)).toBeUndefined();
    expect(apiGetTypedOrError).not.toHaveBeenCalled();
  });

  it("asks for an included step's capture with its key in the path query", () => {
    apiGetTypedOrError.mockResolvedValueOnce({ ok: true, status: 200, data: null });
    requestStepCapture("wf_1", "wf_1:inc/b\\:c");
    expect(apiGetTypedOrError.mock.calls[0]?.[0]).toBe(
      "/api/runs/wf_1/steps/capture?path=wf_1%3Ainc%2Fb%5C%3Ac",
    );
  });

  // The node path rides in the query, so a dot, a slash or a backslash in it is one more key.
  it.each([".", "..", "a/b", "a\\b"])("asks for step %j in the query", (path) => {
    apiGetTypedOrError.mockResolvedValueOnce(ok());
    requestStepTranscript("wf_1", path);
    expect(apiGetTypedOrError.mock.calls[0]?.[0]).toBe(
      `/api/runs/wf_1/steps?${new URLSearchParams({ path }).toString()}`,
    );
  });
});

describe("run-step-transcript: when it asks", () => {
  it("records `loading` before the answer arrives", () => {
    apiGetTypedOrError.mockResolvedValueOnce(ok());
    requestStepTranscript("wf_1", "wf_1/a");
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("loading");
  });

  it("never refetches a settled answer", async () => {
    for (const state of ["ready", "gone"] as const) {
      clearStepTranscripts();
      apiGetTypedOrError.mockReset();
      await ask("wf_1", "wf_1/a", ok({ state }));
      expect(apiGetTypedOrError).toHaveBeenCalledTimes(1);
      requestStepTranscript("wf_1", "wf_1/a");
      requestStepTranscript("wf_1", "wf_1/a");
      expect(apiGetTypedOrError).toHaveBeenCalledTimes(1);
    }
  });

  // `unavailable` is the one verdict that means "could not be completed", which is transient by
  // definition — so it is the one a later ask retries. What bounds that retry is the CALLER arming
  // a read once per shown (node, state), not a backoff here.
  it("retries an unavailable answer", async () => {
    await ask("wf_1", "wf_1/a", ok({ state: "unavailable" }));
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(1);
    await ask("wf_1", "wf_1/a", ok({ state: "ready" }));
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(2);
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("ready");
  });

  // A repaint during a fetch must not start a second one, or a page that repaints on every store
  // invalidation would issue a request per frame.
  it("issues one request while one is outstanding", () => {
    apiGetTypedOrError.mockResolvedValue(ok());
    requestStepTranscript("wf_1", "wf_1/a");
    requestStepTranscript("wf_1", "wf_1/a");
    requestStepTranscript("wf_1", "wf_1/a");
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(1);
  });

  it("asks nothing for an empty run or an empty path", () => {
    requestStepTranscript("", "wf_1/a");
    requestStepTranscript("wf_1", "");
    expect(apiGetTypedOrError).not.toHaveBeenCalled();
  });

  it("keys reads per step, so one step's verdict is not another's", async () => {
    await ask("wf_1", "wf_1/a", ok({ state: "ready" }));
    await ask("wf_1", "wf_1/b", ok({ state: "gone" }));
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("ready");
    expect(stepRead("wf_1", "wf_1/b")?.state).toBe("gone");
  });

  // A 5xx is the server failing to answer, which is transient by definition, so it keeps the
  // retryable verdict AND a later ask retries it.
  it("records a 5xx as unavailable and retries it", async () => {
    await ask("wf_1", "wf_1/a", fail(500));
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("unavailable");
    await ask("wf_1", "wf_1/a", ok());
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(2);
  });

  // A 2xx the DECODER rejected arrives on the failure side carrying its real 2xx status, so it must
  // not be graded as the caller's mistake.
  it("records an undecodable 2xx as unavailable", async () => {
    await ask("wf_1", "wf_1/a", fail(200));
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("unavailable");
  });

  // A 4xx is the SERVER refusing the address: 404 is `errStepUnknown` (this run has no step at that
  // path) and 400 is the canonical-path refusal. Asking again fails identically, so the verdict is
  // settled and the reader is offered no retry — which is the whole point of the state.
  it.each([404, 400])("records a %i as the settled unaddressable verdict", async (status) => {
    await ask("wf_1", "wf_1/a", fail(status));
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("unaddressable");
    requestStepTranscript("wf_1", "wf_1/a");
    requestStepTranscript("wf_1", "wf_1/a");
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(1);
  });

  // A throw never reached the server, so it grades as status 0 — transient, like the 5xx above and
  // unlike a 4xx.
  it("records a thrown fetch as unavailable and retries it", async () => {
    await reject("wf_1", "wf_1/a");
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("unavailable");
    requestStepTranscript("wf_1", "wf_1/a");
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(2);
  });

  // A status-0 envelope is the same fact reported through the RESULT rather than a throw (a dead
  // network, an aborted request), so it takes the same verdict.
  it("records a status-0 transport failure as unavailable", async () => {
    await ask("wf_1", "wf_1/a", fail(0));
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("unavailable");
    requestStepTranscript("wf_1", "wf_1/a");
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(2);
  });

  // Left at `loading` with no request behind it, that step could never be asked about again for the
  // life of the tab.
  it("does not wedge a step when the fetch rejects", async () => {
    await reject("wf_1", "wf_1/a");
    await ask("wf_1", "wf_1/a", ok());
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(2);
    expect(stepRead("wf_1", "wf_1/a")?.state).toBe("ready");
  });
});

describe("run-step-transcript: the version signal", () => {
  it("bumps once per resolved fetch, not per request", async () => {
    await ask("wf_1", "wf_1/a", ok());
    expect(stepTranscriptVersion.peek()).toBe(1);
    // A declined request resolves nothing, so it bumps nothing.
    requestStepTranscript("wf_1", "wf_1/a");
    await Promise.resolve();
    expect(stepTranscriptVersion.peek()).toBe(1);
    await ask("wf_1", "wf_1/b", ok());
    expect(stepTranscriptVersion.peek()).toBe(2);
  });

  it("bumps on a failed read too, so the note can say so", async () => {
    await ask("wf_1", "wf_1/a", fail(500));
    expect(stepTranscriptVersion.peek()).toBe(1);
  });
});

// The answer's CONTENT goes into the run store through the same operations the live frames use, so
// the pane has one place to read from and a re-read cannot disagree with a stream. Each case uses
// its own run id, because a run's log is durable state that no verdict clear touches.
describe("run-step-transcript: adopting the answer into the run store", () => {
  it("commits the answer's entries under their own turn, in file order", async () => {
    const entries = [turnOpen("t1", "wf/a"), text("t1", 1, "one"), text("t1", 2, "two")];
    await ask("wf_adopt", "wf/a", ok({ entries }));
    expect(entryIDs("wf_adopt", "t1")).toEqual(["t1-open", "t1-1", "t1-2"]);
    expect(runStepHoles("wf_adopt", "wf/a")).toEqual([]);
  });

  // Seated BEFORE the sealed entries, an open tail lands on a turn the answer has not created yet,
  // which the store records as a hole rather than a tail.
  it("seats an open tail on the turn the same answer created", async () => {
    await ask(
      "wf_tail",
      "wf/a",
      ok({ entries: [turnOpen("t1", "wf/a")], open_entries: [tail("t1", "still writing")] }),
    );
    expect(runTurnSource("wf_tail").turns.get("t1")?.openEntries.get("")?.text).toBe(
      "still writing",
    );
    expect(runStepHoles("wf_tail", "wf/a")).toEqual([]);
  });

  // The repair is a HOLE FILL rather than a rewrite: the prefix the store already holds is
  // recognised as a redelivery and skipped, and the append resumes at the gap. Without that, a
  // second read would mark a hole at `seq` 0 and the step would never settle.
  it("recognises the prefix it already holds and resumes at the gap", async () => {
    const first = [turnOpen("t1", "wf/a"), text("t1", 1, "one")];
    await ask("wf_again", "wf/a", ok({ entries: first }));
    apiGetTypedOrError.mockResolvedValueOnce(ok({ entries: [...first, text("t1", 2, "two")] }));
    rereadStepTranscript("wf_again", "wf/a");
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
    expect(entryIDs("wf_again", "t1")).toEqual(["t1-open", "t1-1", "t1-2"]);
    expect(runStepHoles("wf_again", "wf/a")).toEqual([]);
  });

  it("clears the hole its answer repairs", async () => {
    // An entry for a turn the store never opened is exactly the gap this GET exists to close.
    appendRunEntry("wf_hole", text("t1", 3, "orphan"));
    await ask("wf_hole", "wf/a", ok({ entries: [turnOpen("t1", "wf/a"), text("t1", 1, "one")] }));
    // The turn is held now, so a hole left on it would be named here.
    expect(runTurnSource("wf_hole").turn_order).toEqual(["t1"]);
    expect(runStepHoles("wf_hole", "wf/a")).toEqual([]);
  });

  // A `ready` answer carrying nothing is its own fact — the step ran and wrote nothing — and the
  // pane's note is keyed on the verdict, so the verdict is what this module records.
  it("records `ready` for an answer that carries no entries", async () => {
    await ask("wf_empty", "wf/a", ok({ state: "ready", entries: [] }));
    expect(stepRead("wf_empty", "wf/a")?.state).toBe("ready");
    expect(runTurnSource("wf_empty").turn_order).toEqual([]);
  });
});

describe("run-step-transcript: the re-read door", () => {
  // A hole and a lost `turn_close` are both repaired by the same whole-turn answer, and a settled
  // verdict would otherwise swallow the ask forever.
  it("re-asks a step whose settled verdict this client has found wanting", async () => {
    await ask("wf_1", "wf_1/a", ok({ state: "ready" }));
    requestStepTranscript("wf_1", "wf_1/a");
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(1);
    apiGetTypedOrError.mockResolvedValueOnce(ok());
    rereadStepTranscript("wf_1", "wf_1/a");
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(2);
  });

  it("declines a re-read while a request is outstanding", () => {
    apiGetTypedOrError.mockResolvedValue(ok());
    requestStepTranscript("wf_1", "wf_1/a");
    rereadStepTranscript("wf_1", "wf_1/a");
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(1);
  });
});

describe("run-step-transcript: the bound", () => {
  it("clearStepTranscripts empties the verdict cache", async () => {
    await ask("wf_1", "wf_1/a", ok());
    expect(stepRead("wf_1", "wf_1/a")).toBeDefined();
    clearStepTranscripts();
    expect(stepRead("wf_1", "wf_1/a")).toBeUndefined();
  });

  // The verdicts are this module's; the entries are the RUN's record, held under the run's own
  // eviction rules, and a page retarget says nothing about them.
  it("keeps the run's turns when the verdicts are cleared", async () => {
    await ask("wf_keep", "wf/a", ok({ entries: [turnOpen("t1", "wf/a")] }));
    clearStepTranscripts();
    expect(entryIDs("wf_keep", "t1")).toEqual(["t1-open"]);
  });

  // The in-flight set goes with it, or a read outstanding across a retarget would block the new
  // page from ever asking for that step.
  it("clears the in-flight set too", async () => {
    apiGetTypedOrError.mockResolvedValueOnce(ok());
    requestStepTranscript("wf_1", "wf_1/a");
    clearStepTranscripts();
    await ask("wf_1", "wf_1/a", ok());
    expect(apiGetTypedOrError).toHaveBeenCalledTimes(2);
  });
});

describe("run-step-transcript: the engine's return", () => {
  it("asks again for a step whose read missed transiently, and not a settled one", async () => {
    await ask("wf_1", "wf_1/missed", fail(503));
    await reject("wf_1", "wf_1/threw");
    await ask("wf_1", "wf_1/ready", ok());
    await ask("wf_1", "wf_1/refused", fail(404));
    apiGetTypedOrError.mockReset();
    apiGetTypedOrError.mockResolvedValue(ok());

    rereadUnavailableSteps();

    expect(apiGetTypedOrError.mock.calls.map((c) => c[0]).sort()).toEqual([
      "/api/runs/wf_1/steps?path=wf_1%2Fmissed",
      "/api/runs/wf_1/steps?path=wf_1%2Fthrew",
    ]);
  });

  it("asks nothing for a page's reads once its mount cleared them", async () => {
    await ask("wf_1", "wf_1/missed", fail(503));
    clearStepTranscripts();
    apiGetTypedOrError.mockReset();

    rereadUnavailableSteps();

    expect(apiGetTypedOrError).not.toHaveBeenCalled();
  });
});
