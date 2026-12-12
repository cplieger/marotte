// What the reader is told when a retry lands: the outcome is decoded, reported as a success, and
// followed by a refetch.

import { vi, describe, it, expect, beforeEach } from "vitest";
import { IN_DOUBT } from "../__test-helpers__/in-doubt.js";

const m = vi.hoisted(() => ({
  result: { current: undefined as unknown, err: undefined as unknown },
  invalidated: [] as string[],
}));

// The action is NOT mocked: its decode / notify / onSuccess wiring is the subject, run over a
// canned response through `configureApi`'s fetch seam.

vi.mock("../toast.js", () => ({
  success: vi.fn(),
  error: vi.fn(),
  info: vi.fn(),
}));

vi.mock("../run-store.js", () => ({
  invalidateRun: vi.fn((id: string) => {
    m.invalidated.push(id);
  }),
}));

import { configure, configureApi } from "@cplieger/reactive/actions";
import { pauseRun, retryRun } from "./runs.js";
import { noticeWords } from "./server-sentence.js";
import { configureSubjectNotice } from "./subject.js";
import { error as toastError, success as toastSuccess } from "../toast.js";

function stubFetch(): void {
  configureApi({
    fetchFn: () => {
      const err = m.result.err as { status: number; body: unknown } | undefined;
      if (err !== undefined) {
        return Promise.resolve(
          new Response(JSON.stringify(err.body), {
            status: err.status,
            headers: { "content-type": "application/json" },
          }),
        );
      }
      return Promise.resolve(
        new Response(JSON.stringify(m.result.current), {
          status: 200,
          headers: { "content-type": "application/json" },
        }),
      );
    },
  });
}

beforeEach(() => {
  m.result.current = undefined;
  m.result.err = undefined;
  m.invalidated.length = 0;
  // Re-armed per test: configureApi REPLACES the library's fetch and exports no reset.
  stubFetch();
  // The app's boot notifier, so a refusal's sentence is observable (the headless default drops it).
  configure({
    success: (msg) => {
      toastSuccess(msg);
    },
    error: (n) => {
      toastError(noticeWords(n));
    },
  });
  configureSubjectNotice(
    (_subject, msg, level) => {
      if (level === "success") {
        toastSuccess(msg);
      } else {
        toastError(msg);
      }
    },
    () => "",
  );
});

describe("retrying a run", () => {
  it("states how many steps a real retry reset", async () => {
    m.result.current = { status: "running", retried_node_ids: ["phase-c", "phase-d"] };
    const res = await retryRun.dispatch("wf_1");

    expect(res).not.toBeNull();
    expect(vi.mocked(toastSuccess)).toHaveBeenCalledWith("Retrying 2 steps");
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
  });

  // The store re-reads the verbs behind the refetch.
  it("refetches the run", async () => {
    m.result.current = { status: "running", retried_node_ids: ["phase-c"] };
    await retryRun.dispatch("wf_1");
    expect(m.invalidated).toEqual(["wf_1"]);
  });

  // The refusal reads as the SERVER's sentence alone (`serverSentence`'s rule).
  it("shows a refusal as the server's sentence alone", async () => {
    const sentence = "Workflow wf_1 is not registered. Load or create it first.";
    m.result.err = { status: 409, body: { error: sentence } };
    const res = await retryRun.dispatch("wf_1");

    expect(res).toBeNull();
    expect(m.invalidated).toEqual([]);
    // Exactly the sentence: a static `error` string PREFIXES the server's message.
    expect(vi.mocked(toastError)).toHaveBeenCalledWith(sentence);
  });

  // No server sentence on a transport failure: the fallback names the verb, not the placeholder.
  it("falls back to naming the verb when there is no server sentence", async () => {
    m.result.err = { status: 500, body: {} };
    await retryRun.dispatch("wf_1");

    // A 5xx may have run, so the words say so.
    expect(vi.mocked(toastError)).toHaveBeenCalledWith(`Could not retry the run: ${IN_DOUBT}`);
  });

  // A non-outcome 2xx fails at the boundary rather than reporting "Retrying NaN steps".
  it("rejects a 2xx body that is not an outcome, and still says something", async () => {
    m.result.current = { ok: true };
    const res = await retryRun.dispatch("wf_1");

    expect(res).toBeNull();
    expect(vi.mocked(toastSuccess)).not.toHaveBeenCalled();
    expect(m.invalidated).toEqual([]);
    // A decode failure carries no server sentence, so the fallback must name the verb; after a 2xx it may have run.
    expect(vi.mocked(toastError)).toHaveBeenCalledWith(`Could not retry the run: ${IN_DOUBT}`);
  });
});

// internal/agent writeUnsentControlErr: a verb that never reached its run ran nothing.
describe("a verb that never reached its run", () => {
  const sentence =
    "the run's session is still loading, so nothing was sent to the run. Try again in a moment";

  it.each([
    ["retry", () => retryRun.dispatch("wf_1")],
    ["pause", () => pauseRun.dispatch("wf_1")],
  ])("shows the server's sentence for a %s with no may-have-run words", async (_verb, send) => {
    m.result.err = { status: 503, body: { error: sentence, code: "run_not_reached" } };
    const o = await send().outcome;

    expect(o).toMatchObject({ status: "error", error: { message: sentence } });
    expect(o.status === "error" && o.error.mayHaveRun).not.toBe(true);
  });
});
