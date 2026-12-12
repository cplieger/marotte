import { describe, expect, it } from "vitest";

import { forAction } from "./transport-result.js";

describe("a command's answer as an action reads it", () => {
  it("keeps the answer's body, so the action can decode a refusal's fields", () => {
    const body = { error: "the plan changed", reason: "doc_changed", impact: { lines: 3 } };
    expect(
      forAction({ ok: false, status: 409, error: "the plan changed", reason: "doc_changed", body }),
    ).toEqual({ ok: false, status: 409, error: "the plan changed", code: "doc_changed", body });
  });

  it("keeps a success's body", () => {
    expect(forAction({ ok: true, status: 200, body: { chat_id: "c_1" } })).toEqual({
      ok: true,
      status: 200,
      body: { chat_id: "c_1" },
    });
  });

  it("carries no body key for an answer with none", () => {
    expect(Object.hasOwn(forAction({ ok: false, status: 0, code: "timeout" }), "body")).toBe(false);
  });
});
