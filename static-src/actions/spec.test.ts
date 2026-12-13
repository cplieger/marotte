import { describe, it, expect, vi, beforeEach } from "vitest";
import type * as Toast from "../toast.js";
import type * as Transport from "../transport.js";

vi.mock("../toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("../__test-helpers__/toast-mock.js")).toastMock(),
}));

vi.mock("../transport.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Transport>()),
  send: vi.fn(),
}));

import { send as transportSend } from "../transport.js";
import * as toast from "../toast.js";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import { IDEMPOTENCY_COMMAND_FIELD } from "./index.js";
import { approveSpecPhase } from "./spec.js";
import { IN_DOUBT } from "../__test-helpers__/in-doubt.js";

const mockSend = vi.mocked(transportSend);
const args = { dir: "specs/alpha", phase: "design", hash: "h1" };

beforeEach(() => {
  resetActionFramework();
  vi.clearAllMocks();
});

describe("spec.approve_phase", () => {
  it("sends the phase and hash with no chat, under the dispatch's idempotency key", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });

    const outcome = await approveSpecPhase.dispatch(args).outcome;

    expect(outcome.status).toBe("success");
    const [cmd] = mockSend.mock.calls.map((c) => c[0] as Record<string, unknown>);
    expect(cmd).toMatchObject({ type: "approve_spec_phase", payload: args });
    expect(cmd).not.toHaveProperty("chat_id");
    expect(typeof cmd?.[IDEMPOTENCY_COMMAND_FIELD]).toBe("string");
  });

  it("ends a moved document as doc_changed, which ran nothing", async () => {
    mockSend.mockResolvedValue({
      ok: false,
      status: 409,
      error: "the document changed",
      reason: "doc_changed",
    });

    const outcome = await approveSpecPhase.dispatch(args).outcome;

    expect(outcome.status === "error" && outcome.error.code).toBe("doc_changed");
    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(mockSend).toHaveBeenCalledTimes(1);
  });

  it("ends a 503 as may have run, sent once and with no notice of its own", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 503, error: "unavailable" });

    const outcome = await approveSpecPhase.dispatch(args).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBe(true);
    expect(mockSend).toHaveBeenCalledTimes(1);
    expect(toast.error).not.toHaveBeenCalled();
  });
});

describe("an approval the server says it did not record", () => {
  it.each([
    "approvals_unavailable",
    "spec_unreadable",
    "approvals_unread",
    "approval_not_recorded",
  ])("words a 5xx with %s as nothing sent", async (reason) => {
    const { approvalStatus } = await import("./spec.js");
    mockSend.mockResolvedValue({
      ok: false,
      status: 503,
      error: "no approval was recorded",
      reason,
    });

    const outcome = await approveSpecPhase.dispatch(args).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(approvalStatus("design", outcome)).toBe(
      "The approval could not be recorded: no approval was recorded",
    );
  });

  // A rename failure answers a codeless 500: the record may be on disk.
  it("keeps the in-doubt words for a codeless 500", async () => {
    const { approvalStatus } = await import("./spec.js");
    mockSend.mockResolvedValue({
      ok: false,
      status: 500,
      error: "the approval could not be saved",
    });

    const outcome = await approveSpecPhase.dispatch(args).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBe(true);
    expect(approvalStatus("design", outcome)).toBe(
      `The approval could not be recorded: ${IN_DOUBT}`,
    );
  });
});

describe("the spec page's approval status", () => {
  it("says what the reader must do, in marotte's words", async () => {
    const { approvalStatus } = await import("./spec.js");
    const err = (e: { message: string; code?: string; status?: number; mayHaveRun?: true }) =>
      ({ status: "error", error: e }) as const;

    expect(approvalStatus("design", { status: "success", value: undefined })).toBe("");
    expect(approvalStatus("design", err({ message: "x", code: "doc_changed", status: 409 }))).toBe(
      "design changed since you read it. Reload before approving",
    );
    expect(approvalStatus("design", err({ message: "not recorded", status: 409 }))).toBe(
      "The approval could not be recorded: not recorded",
    );
    expect(
      approvalStatus("design", err({ message: "unavailable", status: 503, mayHaveRun: true })),
    ).toBe(`The approval could not be recorded: ${IN_DOUBT}`);
    expect(approvalStatus("design", { status: "cancelled" })).toBe(
      "The approval was cancelled before it ran",
    );
    expect(approvalStatus("design", { status: "cancelled", mayHaveRun: true })).toBe(
      `The approval was cancelled: ${IN_DOUBT}`,
    );
  });
});
