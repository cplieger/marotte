// The three asks share one answer path; "somebody else answered first" (409
// {"error":"already_answered"}) and "the ask settled first" (410 {"error":"ask_withdrawn"},
// internal/command/validate.go) are not failures and raise no toast, because decision-dock.ts
// already explains them.

import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("../toast.js", () => ({
  info: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
  errorWithAction: vi.fn(),
  showToast: vi.fn(),
}));

vi.mock("../transport.js", () => ({
  send: vi.fn(),
  // Inert: present only so real-ESM linking succeeds.
  newOpID: vi.fn(() => "op-test"),
}));

// The TOTAL store mock (real ESM linking needs every name), plus the reader this file drives.
vi.mock("../store.js", async () => ({
  ...(await import("../__test-helpers__/store-mock.js")).storeMock,
  get: () => ({ id: "c1", model: "m1" }),
  hasMessage: () => false,
  setThinking: vi.fn(),
  recordSteerQueued: vi.fn(),
  setModel: vi.fn(),
  setSupervisedMode: vi.fn(),
  removeChat: vi.fn(),
  reinsertSession: vi.fn(),
  indexOfSession: () => 0,
  // Inert: present only so real-ESM linking succeeds.
  getSessions: vi.fn(() => []),
  tabStatusFor: vi.fn(() => ""),
}));

vi.mock("../api-client.js", () => ({
  apiBlobOrError: vi.fn(),
  apiGetOrError: vi.fn(),
  API_TIMEOUT_MS: 30_000,
  withTimeout: (signal: AbortSignal | undefined) => signal ?? new AbortController().signal,
  // Inert: present only so real-ESM linking succeeds.
  apiGet: vi.fn(),
  apiGetTyped: vi.fn(),
}));

import { send as transportSend } from "../transport.js";
import { error as toastError } from "../toast.js";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import { respondPermission, respondElicitation, respondUserInput } from "./chat.js";

const mockSend = vi.mocked(transportSend);
const mockToastError = vi.mocked(toastError);

/** One dispatch per ask kind, so a rule proved for one is proved for all three. */
const asks = [
  {
    name: "permission",
    dispatch: () => respondPermission.dispatch({ chatID: "c1", requestID: 7, optionID: "allow" }),
  },
  {
    name: "elicitation",
    dispatch: () => respondElicitation.dispatch({ chatID: "c1", requestID: 7, action: "decline" }),
  },
  {
    name: "user input",
    dispatch: () => respondUserInput.dispatch({ chatID: "c1", requestID: 7, action: "dismissed" }),
  },
] as const;

beforeEach(() => {
  resetActionFramework();
  mockSend.mockReset();
  mockToastError.mockReset();
});

describe("answering an ask: the four outcomes", () => {
  for (const ask of asks) {
    it(`${ask.name}: a 409 already_answered is 'superseded' and raises NO error toast`, async () => {
      mockSend.mockResolvedValue({ ok: false, status: 409, error: "already_answered" });
      const result = await ask.dispatch();
      expect(result).toBe("superseded");
      // The dock owns this explanation, so this layer is silent.
      expect(mockToastError).not.toHaveBeenCalled();
    });

    it(`${ask.name}: a 410 ask_withdrawn is 'withdrawn' and raises NO error toast`, async () => {
      mockSend.mockResolvedValue({ ok: false, status: 410, error: "ask_withdrawn" });
      await expect(ask.dispatch()).resolves.toBe("withdrawn");
      // The settlement that won owns the card's explanation, so this layer is silent.
      expect(mockToastError).not.toHaveBeenCalled();
    });

    it(`${ask.name}: a real failure yields null and DOES raise an error toast`, async () => {
      mockSend.mockResolvedValue({ ok: false, status: 500, error: "bridge died" });
      // A failed dispatch resolves null and toasts, so "no toast" is the only difference here.
      await expect(ask.dispatch()).resolves.toBeNull();
      expect(mockToastError).toHaveBeenCalled();
    });

    it(`${ask.name}: a landed answer is 'answered'`, async () => {
      mockSend.mockResolvedValue({ ok: true, status: 200 });
      await expect(ask.dispatch()).resolves.toBe("answered");
      expect(mockToastError).not.toHaveBeenCalled();
    });
  }

  // The idempotency middleware's 409 "request already in progress" is a different condition, so a
  // status-only match must not swallow it.
  it("a 409 with a different body is still a failure", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 409, error: "request already in progress" });
    await expect(
      respondPermission.dispatch({ chatID: "c1", requestID: 8, optionID: "allow" }),
    ).resolves.toBeNull();
    expect(mockToastError).toHaveBeenCalled();
  });

  it("does not report send-state: that surface belongs to the prompt button", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    await respondPermission.dispatch({ chatID: "c1", requestID: 9, optionID: "allow" });
    const opts = mockSend.mock.calls[0]?.[1];
    expect(opts?.reportSendState).toBe(false);
  });

  it("sends an always answer's pattern as always_resource", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    await respondPermission.dispatch({
      chatID: "c1",
      requestID: 10,
      optionID: "always-accept",
      alwaysResource: "head *",
    });
    expect(mockSend.mock.calls[0]?.[0]).toMatchObject({
      type: "permission_response",
      payload: { request_id: 10, option_id: "always-accept", always_resource: "head *" },
    });
  });

  it("sends always_reach only when the answer carries one", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    await respondPermission.dispatch({
      chatID: "c1",
      requestID: 12,
      optionID: "always-accept",
      alwaysResource: "head *",
      alwaysReach: "chat",
    });
    await respondPermission.dispatch({ chatID: "c1", requestID: 13, optionID: "accept" });
    await respondPermission.dispatch({
      chatID: "c1",
      requestID: 14,
      optionID: "always-accept",
      alwaysResource: "head *",
    });

    expect(mockSend.mock.calls.map((c) => (c[0] as { payload: unknown }).payload)).toEqual([
      {
        request_id: 12,
        option_id: "always-accept",
        always_resource: "head *",
        always_reach: "chat",
      },
      { request_id: 13, option_id: "accept" },
      { request_id: 14, option_id: "always-accept", always_resource: "head *" },
    ]);
  });

  it("carries a refusal's reason as the error code", async () => {
    mockSend.mockResolvedValue({
      ok: false,
      status: 409,
      error: "no rule was saved",
      reason: "always_rule_not_saved",
    });
    const handle = respondPermission.dispatch({
      chatID: "c1",
      requestID: 11,
      optionID: "always-accept",
      alwaysResource: "head *",
    });
    const outcome = await handle.outcome;
    expect(outcome.status === "error" ? outcome.error.code : "").toBe("always_rule_not_saved");
  });
});

it("sends a note beside the choice it belongs to, and no note for an answer without one", async () => {
  mockSend.mockResolvedValue({ ok: true, data: null } as never);
  const choice = { chatID: "c1", requestID: 7, action: "answered", answer: "Fast" } as const;
  await respondUserInput.dispatch({ ...choice, note: "only the parser" });
  await respondUserInput.dispatch(choice);
  expect(mockSend.mock.calls.map((c) => (c[0] as { payload: unknown }).payload)).toEqual([
    { request_id: 7, action: "answered", answer: "Fast", note: "only the parser" },
    { request_id: 7, action: "answered", answer: "Fast" },
  ]);
});
