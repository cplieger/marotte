// A change kiro-cli has not answered yet reads as still applying, never as failed: the server's
// 504 still_applying, or the browser's own timeout. The actions run for real over
// `configureApi`'s fetch seam.

import { vi, describe, it, expect, beforeEach } from "vitest";
import type * as RunStore from "../run-store.js";

const m = vi.hoisted(() => ({
  answer: (): Promise<Response> => Promise.resolve(new Response("{}", { status: 200 })),
  calls: 0,
  errors: [] as string[],
}));

vi.mock("../run-store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof RunStore>()),
  invalidateRun: vi.fn(),
}));

import {
  ActionError,
  configure,
  configureApi,
  defineAction,
  type NotifierRetry,
} from "@cplieger/reactive/actions";
import { setHookEnabled } from "./hooks.js";
import { deleteMemory, updateMemory } from "./memory.js";
import {
  addKnowledge,
  cancelKnowledgeIndexing,
  clearKnowledge,
  reindexKnowledge,
  removeKnowledge,
} from "./knowledge.js";
import { retryRun } from "./runs.js";
import { noticeWords } from "./server-sentence.js";
import { retryUnlessStill, rolledBackWhileStill } from "./still-applying.js";
import { configureSubjectNotice } from "./subject.js";

function json(status: number, body: unknown): () => Promise<Response> {
  return () =>
    Promise.resolve(
      new Response(JSON.stringify(body), {
        status,
        headers: { "content-type": "application/json" },
      }),
    );
}

// The body internal/agent/engine_mutation.go writes once clientAnswerBudget passes.
const stillApplying = json(504, {
  error:
    "kiro-cli has not answered yet and may still apply the change; the list updates when it does",
  code: "still_applying",
});
const browserTimeout = (): Promise<Response> =>
  Promise.reject(new DOMException("The operation timed out.", "TimeoutError"));
const refused = json(409, { error: "kiro-cli refused" });

beforeEach(() => {
  m.answer = () => Promise.resolve(new Response("{}", { status: 200 }));
  m.calls = 0;
  m.errors.length = 0;
  configureApi({
    fetchFn: () => {
      m.calls++;
      return m.answer();
    },
  });
  configure({
    success: vi.fn(),
    error: (n) => {
      m.errors.push(noticeWords(n));
    },
  });
  configureSubjectNotice(
    (_subject, msg, level) => {
      if (level !== "success") {
        m.errors.push(msg);
      }
    },
    () => "",
  );
});

const cases: { what: string; run: () => Promise<unknown>; still: string; failed: string }[] = [
  {
    what: "a hook toggle",
    run: () => setHookEnabled.dispatch({ id: "lint", entry: "e0", enabled: true }),
    still: "Still updating the hook; the list updates when it lands",
    failed: "Could not update hook: kiro-cli refused",
  },
  {
    what: "a memory edit",
    run: () => updateMemory.dispatch({ id: "m1", edit: { title: "t" } }),
    still: "Still saving the memory; the list updates when it lands",
    failed: "Couldn't save the memory: kiro-cli refused",
  },
  {
    what: "a memory delete",
    run: () => deleteMemory.dispatch({ id: "m1" }),
    still: "Still deleting the memory; the list updates when it lands",
    failed: "Couldn't delete the memory: kiro-cli refused",
  },
  {
    what: "a knowledge base removal",
    run: () => removeKnowledge.dispatch({ name: "docs" }),
    still: "Still removing the knowledge base; the list updates when it lands",
    failed: "Could not remove knowledge base: kiro-cli refused",
  },
  {
    what: "a re-index",
    run: () => reindexKnowledge.dispatch({ name: "docs" }),
    still: "Still starting the re-index; the list updates when it lands",
    failed: "Could not re-index knowledge base: kiro-cli refused",
  },
  {
    what: "a stop of indexing",
    run: () => cancelKnowledgeIndexing.dispatch({ name: "docs" }),
    still: "Still stopping the index; the list updates when it lands",
    failed: "Couldn't stop indexing: kiro-cli refused",
  },
  {
    what: "a clear of every knowledge base",
    run: () => clearKnowledge.dispatch(undefined),
    still: "Still clearing the knowledge bases; the list updates when it lands",
    failed: "Couldn't clear knowledge bases: kiro-cli refused",
  },
  {
    what: "a run retry",
    run: () => retryRun.dispatch("wf_1"),
    still: "Still retrying the run; it updates if kiro-cli takes the retry",
    failed: "kiro-cli refused",
  },
];

describe.each(cases)("$what", ({ run, still, failed }) => {
  it("says it is still applying when the server answers still_applying", async () => {
    m.answer = stillApplying;
    await run();
    expect(m.errors).toEqual([still]);
  });

  it("says it is still applying when the browser gives up waiting", async () => {
    m.answer = browserTimeout;
    await run();
    expect(m.errors).toEqual([still]);
  });

  it("still says it failed for a refusal", async () => {
    m.answer = refused;
    await run();
    expect(m.errors).toEqual([failed]);
  });
});

describe("a knowledge add", () => {
  // A 5xx clears the Idempotency-Key slot (internal/server/idempotency.go), so a retry would add twice.
  it("is not retried while the server says it is still applying", async () => {
    m.answer = stillApplying;
    const out = await addKnowledge.dispatch({ path: "docs" }).outcome;
    expect(out.status).toBe("error");
    expect(m.calls).toBe(1);
  });

  it("is not retried after a refusal", async () => {
    m.answer = json(422, { error: "path does not exist: docs" });
    await addKnowledge.dispatch({ path: "docs" }).outcome;
    expect(m.calls).toBe(1);
  });

  // A 5xx may have run, and knowledge.add declares no replay: a resend could add twice.
  it("is not retried after a 5xx", async () => {
    m.answer = json(503, { error: "busy" });
    await addKnowledge.dispatch({ path: "docs" }).outcome;
    expect(m.calls).toBe(1);
  });
});

describe("a change kept after an answer that may have run", () => {
  // The notification's Retry resends a copy of the args and keeps the first dispatch's change.
  it("is rolled back when the Retry's resend answers still_applying", async () => {
    const until = Date.now() + 60_000;
    const answers = [
      new ActionError("lost", { status: 503, mayHaveRun: true, replayUntil: until }),
      new ActionError("still", {
        status: 504,
        code: "still_applying",
        mayHaveRun: true,
        replayUntil: until,
      }),
    ];
    let retry: NotifierRetry | undefined;
    configure({
      success: vi.fn(),
      error: (n) => {
        retry = n.retry;
      },
    });
    let shown = "confirmed";
    const change = defineAction<{ chatID: string; to: string }, undefined, string>({
      name: "test.still_after_retry",
      idempotencyKey: true,
      retryable: retryUnlessStill,
      ...rolledBackWhileStill(
        ({ to }) => {
          const prev = shown;
          shown = to;
          return prev;
        },
        (_args, prev) => {
          if (prev !== undefined) {
            shown = prev;
          }
        },
      ),
      run: () => Promise.reject(answers.shift() ?? new Error("no answer left")),
    });

    await change.dispatch({ chatID: "c", to: "picked" }).outcome;
    expect(shown).toBe("picked");
    expect(retry).toBeDefined();
    retry?.onClick();

    await vi.waitFor(() => {
      expect(answers).toHaveLength(0);
      expect(shown).toBe("confirmed");
    });
  });

  it("leaves a later confirmed change when an older Retry answers still_applying", async () => {
    const until = Date.now() + 60_000;
    const answers: (ActionError | undefined)[] = [
      new ActionError("lost", { status: 503, mayHaveRun: true, replayUntil: until }),
      undefined,
      new ActionError("still", {
        status: 504,
        code: "still_applying",
        mayHaveRun: true,
        replayUntil: until,
      }),
    ];
    let retry: NotifierRetry | undefined;
    let failures = 0;
    configure({
      success: vi.fn(),
      error: (n) => {
        failures += 1;
        retry ??= n.retry;
      },
    });
    let shown = "confirmed";
    const change = defineAction<{ chatID: string; to: string }, undefined, string>({
      name: "test.still_after_later_change",
      idempotencyKey: true,
      retryable: retryUnlessStill,
      ...rolledBackWhileStill(
        ({ to }) => {
          const prev = shown;
          shown = to;
          return prev;
        },
        (_args, prev) => {
          if (prev !== undefined) {
            shown = prev;
          }
        },
      ),
      run: () => {
        const answer = answers.shift();
        return answer === undefined ? Promise.resolve(undefined) : Promise.reject(answer);
      },
    });

    await change.dispatch({ chatID: "c", to: "first" }).outcome;
    expect((await change.dispatch({ chatID: "c", to: "second" }).outcome).status).toBe("success");
    expect(shown).toBe("second");
    retry?.onClick();

    await vi.waitFor(() => {
      expect(failures).toBe(2);
    });
    expect(answers).toHaveLength(0);
    expect(shown).toBe("second");
  });
});
