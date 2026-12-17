import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { clearRunStepSteers, messageRunStep, removeRunStepSteer } from "./runs.js";
import { headerValue, resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import stepRoutesRaw from "../../internal/agent/testdata/step_routes.json?raw";
import { nodePathKey } from "../run-node-key.js";

/** One row of the address oracle `internal/agent/run_http_steps_test.go` drives the server's routes
 *  with. */
interface StepRouteCase {
  id: string;
  workflow_id: string;
  node_path: string[];
  path_query: string;
}

/** The case's verb address, as the server's routes take it. */
const stepURL = (c: StepRouteCase, verb: string): string =>
  `/api/runs/${c.workflow_id}/steps/${verb}?${c.path_query}`;

const stepRoutes = JSON.parse(stepRoutesRaw) as StepRouteCase[];

const mockFetch = vi.fn();
/** newMessageID's shape: the library refuses an idempotency key under 22 characters. */
const MESSAGE_ID = "m-mi0b5x3k-1a2b3c4d5e6f7g8h";

beforeEach(() => {
  resetActionFramework();
  vi.stubGlobal("fetch", mockFetch);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

/** The URL and the decoded body of the one request a dispatch made. */
function sent(): { url: string; body: unknown } {
  const [input, init] = mockFetch.mock.calls[0] as [RequestInfo | URL, RequestInit | undefined];
  const url = input instanceof Request ? input.url : String(input);
  const raw = init?.body;
  return {
    url: ((u) => u.pathname + u.search)(new URL(url, location.origin)),
    body: typeof raw === "string" ? (JSON.parse(raw) as unknown) : undefined,
  };
}

describe("runs.message_step", () => {
  it("sends the message id as its Idempotency-Key", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ verb: "steer" }), { status: 200 }));
    await messageRunStep.dispatch({
      workflowID: "wf_1",
      nodePath: nodePathKey(["root", "review"]),
      text: "check the logs",
      message_id: MESSAGE_ID,
    }).outcome;
    // Sent as a structured-field string (RFC 9651 section 3.3.3).
    expect(headerValue(mockFetch.mock.calls[0]?.[1] as RequestInit, "idempotency-key")).toBe(
      `"${MESSAGE_ID}"`,
    );
  });
});

describe("the words that answer one question", () => {
  it("carry the question's ask id on the message when the caller names one", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ verb: "answer" }), { status: 200 }));
    await messageRunStep.dispatch({
      workflowID: "wf_1",
      nodePath: nodePathKey(["root", "review"]),
      text: "yes",
      message_id: MESSAGE_ID,
      ask_id: "ask-7",
    }).outcome;
    expect(sent().body).toEqual({ text: "yes", message_id: MESSAGE_ID, ask_id: "ask-7" });
  });
});

describe.each(stepRoutes)("the step actions for $id", (c) => {
  const at = { workflowID: c.workflow_id, nodePath: nodePathKey(c.node_path) };

  it("message the step at its own address", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ verb: "steer" }), { status: 200 }));
    await messageRunStep.dispatch({ ...at, text: "hi", message_id: MESSAGE_ID }).outcome;
    expect(sent()).toEqual({
      url: stepURL(c, "message"),
      body: { text: "hi", message_id: MESSAGE_ID },
    });
  });

  it("delete one of the step's rows at its own address", async () => {
    mockFetch.mockResolvedValue(
      new Response(JSON.stringify({ deleted: "steer-m-1" }), { status: 200 }),
    );
    await removeRunStepSteer.dispatch({ ...at, steer_id: "steer-m-1" }).outcome;
    expect(sent()).toEqual({ url: stepURL(c, "steer-remove"), body: { steer_id: "steer-m-1" } });
  });

  it("clear the step's rows at its own address", async () => {
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }));
    await clearRunStepSteers.dispatch(at).outcome;
    expect(sent()).toEqual({ url: stepURL(c, "steer-clear"), body: undefined });
  });
});
