// What the reader is told when a pause or resume sent to many runs fails for some of them: the failed runs by name,
// and marotte's in-doubt words when a failed run may have taken the verb anyway.

import { vi, describe, it, expect, beforeEach } from "vitest";
import { IN_DOUBT_SENTENCE } from "../__test-helpers__/in-doubt.js";
import type * as RunStore from "../run-store.js";
import type * as Toast from "../toast.js";

const m = vi.hoisted(() => ({
  answers: new Map<string, { status: number; body: unknown }>(),
}));

vi.mock("../toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("../__test-helpers__/toast-mock.js")).toastMock(),
}));

vi.mock("../run-store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof RunStore>()),
  invalidateRun: vi.fn(),
}));

import { configure, configureApi } from "@cplieger/reactive/actions";
import { pauseRuns, resumeRuns } from "./runs.js";
import { noticeWords } from "./server-sentence.js";
import { error as toastError } from "../toast.js";

const RUNS = [
  { id: "wf_1", name: "build" },
  { id: "wf_2", name: "lint" },
];

beforeEach(() => {
  m.answers.clear();
  // Re-armed per test: configureApi REPLACES the library's fetch and exports no reset.
  configureApi({
    fetchFn: (input) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      const id = /\/api\/runs\/([^/]+)\//.exec(url)?.[1] ?? "";
      const a = m.answers.get(id) ?? { status: 200, body: { ok: true } };
      return Promise.resolve(
        new Response(JSON.stringify(a.body), {
          status: a.status,
          headers: { "content-type": "application/json" },
        }),
      );
    },
  });
  configure({
    success: vi.fn(),
    error: (n) => {
      toastError(noticeWords(n));
    },
  });
});

describe("a verb sent to many runs", () => {
  it("names a failed run that may have taken the verb, and says it may have gone through", async () => {
    m.answers.set("wf_1", { status: 502, body: {} });
    const o = await pauseRuns.dispatch(RUNS).outcome;

    expect(o).toMatchObject({ status: "error", error: { code: "partial", mayHaveRun: true } });
    expect(vi.mocked(toastError)).toHaveBeenCalledWith(
      `Could not pause 1 run: build. ${IN_DOUBT_SENTENCE}`,
    );
  });

  it("names refused runs alone when none of them may have run", async () => {
    m.answers.set("wf_1", { status: 409, body: { error: "not running" } });
    m.answers.set("wf_2", { status: 409, body: { error: "not running" } });
    const o = await resumeRuns.dispatch(RUNS).outcome;

    expect(o).toMatchObject({ status: "error", error: { code: "partial" } });
    expect(o.status === "error" && o.error.mayHaveRun).not.toBe(true);
    expect(vi.mocked(toastError)).toHaveBeenCalledWith("Could not resume 2 runs: build, lint");
  });

  it("says nothing when every run took the verb", async () => {
    const o = await pauseRuns.dispatch(RUNS).outcome;

    expect(o.status).toBe("success");
    expect(vi.mocked(toastError)).not.toHaveBeenCalled();
  });
});
