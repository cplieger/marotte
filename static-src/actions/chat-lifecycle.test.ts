import { describe, it, expect, vi, beforeEach, onTestFinished } from "vitest";

vi.mock("../toast.js", () =>
  import("../__test-helpers__/toast-mock.js").then((m) => m.toastMock()),
);

vi.mock("../transport.js", () => ({
  send: vi.fn(),
  // Inert: present only so real-ESM linking succeeds.
  newOpID: vi.fn(() => "op-test"),
}));

vi.mock("../api-client.js", () => ({
  apiBlobOrError: vi.fn(),
  apiGetOrError: vi.fn(),
  API_TIMEOUT_MS: 30_000,
  withTimeout: (signal: AbortSignal | undefined) => signal ?? new AbortController().signal,

  apiGet: vi.fn(),
  apiPost: vi.fn(),
  // Inert: present only so real-ESM linking succeeds.
  apiGetTyped: vi.fn(),
}));
import { send as transportSend, type SendResult } from "../transport.js";
import * as toast from "../toast.js";
import { setSessions, get, setActive, setThinking, isThinking } from "../store.js";
import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import type { Session } from "../types.js";
import { IDLE_RUN } from "../run-order.js";
import { stated, type LivenessSeed } from "../__test-helpers__/model.js";
import { IN_DOUBT } from "../__test-helpers__/in-doubt.js";

const mockSend = vi.mocked(transportSend);
const mockFetch = vi.fn();

function makeSession(id: string, extra?: Partial<Session> & LivenessSeed): Session {
  return stated(
    {
      id,
      name: "test",
      model: "model-x-4",
      acp_session_id: "",
      current_mode_id: "",
      supervised_mode: false,
      usage: {
        context_pct: 0,
        context_size: 0,
        credits: 0,
        last_turn_ms: 0,
      },
      turns: new Map(),
      turn_order: [],
      turn_count: 0,
      run: IDLE_RUN,
      has_more: false,
      working_label: "Thinking",
      ...extra,
    },
    extra ?? {},
  );
}

beforeEach(() => {
  resetActionFramework();
  vi.clearAllMocks();
  mockFetch.mockReset();
  vi.stubGlobal("fetch", mockFetch);
  setSessions([makeSession("c1"), makeSession("c2")]);
  setActive("c1");
});

describe("chat.set_supervised", () => {
  it("sends set_supervised_mode command and applies optimistic update", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { setSupervised } = await import("./chat.js");
    await setSupervised.dispatch({ chatID: "c1", enabled: true });
    expect(get("c1")!.supervised_mode).toBe(true);
    expect(mockSend).toHaveBeenCalledWith(
      expect.objectContaining({ type: "set_supervised_mode", chat_id: "c1" }),
      expect.anything(),
    );
  });

  // A 4xx is a refusal; a 5xx may have run, so it keeps the optimistic state.
  it("rolls back on a refusal", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 409, error: "fail" });
    const { setSupervised } = await import("./chat.js");
    await setSupervised.dispatch({ chatID: "c1", enabled: true });
    expect(get("c1")!.supervised_mode).toBe(false);
  });
});

describe("chat.set_messaging", () => {
  it("shows the chat's switch off before the server answers and sends set_chat_messaging", async () => {
    let answer!: (r: { ok: boolean; status: number }) => void;
    mockSend.mockReturnValue(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const { setChatMessaging } = await import("./chat.js");
    const sent = setChatMessaging.dispatch({ chatID: "c1", enabled: false });
    await vi.waitFor(() => {
      expect(mockSend).toHaveBeenCalled();
    });
    expect(get("c1")!.messaging_off).toBe(true);
    answer({ ok: true, status: 200 });
    await sent;
    expect(mockSend).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "set_chat_messaging",
        chat_id: "c1",
        payload: { enabled: false },
      }),
      expect.anything(),
    );
  });

  it("puts the chat's switch back and says why when the server refuses it", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 404, error: "chat not found" });
    const { setChatMessaging } = await import("./chat.js");
    const outcome = await setChatMessaging.dispatch({ chatID: "c1", enabled: false }).outcome;
    expect(outcome.status).toBe("error");
    expect(get("c1")!.messaging_off ?? false).toBe(false);
    expect(toast.error).toHaveBeenCalledWith(
      expect.stringContaining("Could not update messages between chats"),
      undefined,
    );
  });
});

describe("chat.set_security_profile", () => {
  it("shows the picked profile on the chat before the server answers", async () => {
    let answer!: (r: { ok: boolean; status: number }) => void;
    mockSend.mockReturnValue(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const { setChatProfile } = await import("./chat.js");
    const sent = setChatProfile.dispatch({ chatID: "c1", profile: "read-only" });
    await vi.waitFor(() => {
      expect(mockSend).toHaveBeenCalled();
    });
    expect(get("c1")!.security_profile).toBe("read-only");
    answer({ ok: true, status: 200 });
    await sent;
    expect(mockSend).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "set_security_profile",
        chat_id: "c1",
        payload: { profile: "read-only" },
      }),
      expect.anything(),
    );
  });

  it("puts the chat's profile back and says why when the server refuses it", async () => {
    setSessions([makeSession("c1", { security_profile: "trusted" })]);
    mockSend.mockResolvedValue({ ok: false, status: 400, error: "unknown security profile" });
    const { setChatProfile } = await import("./chat.js");
    const outcome = await setChatProfile.dispatch({ chatID: "c1", profile: "read-only" }).outcome;
    expect(outcome.status).toBe("error");
    expect(get("c1")!.security_profile).toBe("trusted");
    expect(toast.error).toHaveBeenCalledWith(
      expect.stringContaining("Could not change the security profile"),
      undefined,
    );
  });

  it("goes back to the accepted pick that waits when later ones are refused, in that chat alone", async () => {
    setSessions([
      makeSession("c1", { security_profile: "read-only", running_profile: "trusted" }),
      makeSession("c2", { security_profile: "trusted" }),
    ]);
    const answers: ((r: SendResult) => void)[] = [];
    mockSend.mockImplementation(
      () =>
        new Promise((resolve) => {
          answers.push(resolve);
        }),
    );
    const refused: SendResult = { ok: false, status: 400, error: "unknown security profile" };
    const picked = (id: string): string | undefined => get(id)?.security_profile;
    const { setChatProfile } = await import("./chat.js");

    const first = setChatProfile.dispatch({ chatID: "c1", profile: "guarded" });
    const second = setChatProfile.dispatch({ chatID: "c1", profile: "delegated" });
    const other = setChatProfile.dispatch({ chatID: "c2", profile: "guarded" });
    await vi.waitFor(() => {
      expect(answers).toHaveLength(2);
    });
    expect([picked("c1"), picked("c2")]).toEqual(["guarded", "guarded"]);

    answers[0]?.(refused);
    await first.outcome;
    await vi.waitFor(() => {
      expect(answers).toHaveLength(3);
    });
    expect([picked("c1"), picked("c2")]).toEqual(["delegated", "guarded"]);

    answers[2]?.(refused);
    await second.outcome;
    expect(get("c1")).toMatchObject({ security_profile: "read-only", running_profile: "trusted" });
    expect(picked("c2")).toBe("guarded");
    answers[1]?.({ ok: true, status: 200 });
    await other.outcome;
    expect(picked("c2")).toBe("guarded");
  });
});

describe("chat.rename", () => {
  it("sends rename_chat with the name as its whole payload", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { renameChat } = await import("./chat.js");
    await renameChat.dispatch({ chatID: "c1", name: "Release notes" });
    const [cmd] = mockSend.mock.calls.at(-1) ?? [];
    expect(cmd).toEqual(
      expect.objectContaining({
        type: "rename_chat",
        chat_id: "c1",
        payload: { name: "Release notes" },
      }),
    );
  });

  it("leaves the chat's name to the server's frame", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 400, error: "too long" });
    const before = get("c1")?.name;
    const { renameChat } = await import("./chat.js");
    await renameChat.dispatch({ chatID: "c1", name: "Other" });
    expect(get("c1")?.name).toBe(before);
  });
});

describe("chat.switch_model", () => {
  it("applies optimistic model change and sends via transport", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { switchModel } = await import("./chat.js");
    const outcome = await switchModel.dispatch({ chatID: "c1", model: "model-a" }).outcome;
    expect(outcome).toEqual({ status: "success", value: undefined, attempts: 1 });
    expect(get("c1")!.model).toBe("model-a");
  });

  it("rolls back model on a refusal", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 409, error: "the session refused" });
    const { switchModel } = await import("./chat.js");
    await switchModel.dispatch({ chatID: "c1", model: "model-a" });
    expect(get("c1")!.model).toBe("model-x-4");
    expect(toast.error).toHaveBeenCalledWith(
      "Could not switch model: the session refused",
      undefined,
    );
  });

  // A 5xx may come after the switch landed, so the picker keeps the new model until the chat's
  // frame says otherwise, and the replays under the key end in the in-doubt words with a Retry.
  it("keeps the picked model and says it may have switched when the answer is a 502", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 502, error: "Bad gateway" });
    const { switchModel } = await import("./chat.js");
    const { IDEMPOTENCY_COMMAND_FIELD } = await import("./index.js");

    const outcome = await switchModel.dispatch({ chatID: "c1", model: "model-a" }).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBe(true);
    expect(get("c1")!.model).toBe("model-a");
    expect(toast.error).toHaveBeenCalledWith(
      `Could not switch model: ${IN_DOUBT}`,
      expect.objectContaining({ onClick: expect.any(Function) }),
    );
    const keys = new Set(
      mockSend.mock.calls.map((c) => (c[0] as Record<string, unknown>)[IDEMPOTENCY_COMMAND_FIELD]),
    );
    expect(mockSend.mock.calls.length, "the 502 is replayed").toBeGreaterThan(1);
    expect(keys.size, "every replay carries the first key").toBe(1);
  });

  it("sends the Off stop as the switch's effort and writes no tier for it", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { switchModel } = await import("./chat.js");
    const before = get("c1")!.effort;

    await switchModel.dispatch({ chatID: "c1", model: "model-a", effort: "thinking:off" });

    const [cmd] = mockSend.mock.calls.at(-1) ?? [];
    expect((cmd as { payload?: unknown }).payload).toEqual({
      model: "model-a",
      effort: "thinking:off",
    });
    expect(get("c1")!.model).toBe("model-a");
    expect(get("c1")!.effort).toBe(before);
  });

  // A stop kept on the running model mid-turn lands at once server-side, so it shows at once; the
  // model stays, as no move is made.
  it("shows a stop the switch keeps on the running model, mid-turn too", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    setSessions([makeSession("c1", { effort: "medium", thinking_choice: "on", turn_open: true })]);
    const { switchModel } = await import("./chat.js");

    await switchModel.dispatch({ chatID: "c1", model: "model-x-4", effort: "thinking:off" });
    expect(get("c1")!.thinking_choice).toBe("off");

    await switchModel.dispatch({ chatID: "c1", model: "model-x-4", effort: "high" });
    expect(get("c1")!.effort).toBe("high");
    expect(get("c1")!.thinking_choice, "a tier turns thinking on").toBe("on");
    expect(get("c1")!.model).toBe("model-x-4");
  });

  // A chat that never chose reads the target's catalog default, as the server does.
  it("turns thinking on with a tier picked onto a model that defaults it off", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { setCatalogModels } = await import("../model-list.js");
    setCatalogModels([
      {
        model_id: "model-a",
        model_name: "Model A",
        thinking_toggleable: true,
        thinking_default_off: true,
      },
    ]);
    onTestFinished(() => setCatalogModels([]));
    const { switchModel } = await import("./chat.js");

    await switchModel.dispatch({ chatID: "c1", model: "model-a", effort: "high" });

    expect(get("c1")!.thinking_choice).toBe("on");
    expect(get("c1")!.effort).toBe("high");
  });

  // The cancelling switch is the close's one request: when it fails, nothing of the gesture stays,
  // its stop included, and no other command was sent for it.
  it("rolls the stop back with the switch that carried it", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 409, error: "the session refused" });
    setSessions([makeSession("c1", { effort: "medium", thinking_choice: "on" })]);
    const { switchModel } = await import("./chat.js");

    await switchModel.dispatch({ chatID: "c1", model: "model-x-4", effort: "thinking:off" });

    const types = mockSend.mock.calls.map((c) => (c[0] as { type?: string }).type);
    expect(types.length).toBeGreaterThan(0);
    expect(new Set(types), "each attempt is the switch itself").toEqual(new Set(["switch_model"]));
    expect(get("c1")!.thinking_choice).toBe("on");
    expect(get("c1")!.effort).toBe("medium");
  });

  // The first answer is lost after the switch landed: the retry carries the first attempt's key,
  // so the server replays that answer rather than re-running the switch, and nothing rolls back.
  it("retries a switch whose answer was lost under one idempotency key", async () => {
    mockSend
      .mockResolvedValueOnce({ ok: false, status: 0, error: "Failed to fetch", code: "network" })
      .mockResolvedValueOnce({ ok: true, status: 200 });
    const { switchModel } = await import("./chat.js");
    const { IDEMPOTENCY_COMMAND_FIELD } = await import("./index.js");

    const outcome = await switchModel.dispatch({ chatID: "c1", model: "model-a", effort: "high" })
      .outcome;

    expect(outcome).toEqual({ status: "success", value: undefined, attempts: 2 });
    const [first, second] = mockSend.mock.calls.map((c) => c[0] as Record<string, unknown>);
    expect(typeof first?.[IDEMPOTENCY_COMMAND_FIELD]).toBe("string");
    expect(second?.[IDEMPOTENCY_COMMAND_FIELD]).toBe(first?.[IDEMPOTENCY_COMMAND_FIELD]);
    expect(second?.["payload"]).toEqual({ model: "model-a", effort: "high" });
    expect(get("c1")!.model).toBe("model-a");
    expect(get("c1")!.effort).toBe("high");
  });

  // The browser can read offline while marotte, on the LAN, still answers.
  it("resends a lost switch while the browser reads offline", async () => {
    const offline = vi.spyOn(Navigator.prototype, "onLine", "get").mockReturnValue(false);
    onTestFinished(() => {
      offline.mockRestore();
    });
    mockSend
      .mockResolvedValueOnce({ ok: false, status: 0, error: "Failed to fetch", code: "network" })
      .mockResolvedValueOnce({ ok: true, status: 200 });
    const { switchModel } = await import("./chat.js");

    const { outcome } = switchModel.dispatch({ chatID: "c1", model: "model-a" });

    await vi.waitFor(() => {
      expect(mockSend).toHaveBeenCalledTimes(2);
    });
    expect((await outcome).status).toBe("success");
  });
});

describe("chat.compact", () => {
  it("sends compact under the dispatch's idempotency key", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { compactChat } = await import("./chat.js");
    const { IDEMPOTENCY_COMMAND_FIELD } = await import("./index.js");

    const outcome = await compactChat.dispatch({ chatID: "c1" }).outcome;

    expect(outcome.status).toBe("success");
    const [cmd] = mockSend.mock.calls.map((c) => c[0] as Record<string, unknown>);
    expect(cmd).toMatchObject({ type: "compact", chat_id: "c1" });
    expect(typeof cmd?.[IDEMPOTENCY_COMMAND_FIELD]).toBe("string");
  });

  it("compact sends its instructions as the payload", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { compactChat } = await import("./chat.js");

    await compactChat.dispatch({ chatID: "c1", instructions: "keep the API notes" }).outcome;
    await compactChat.dispatch({ chatID: "c2" }).outcome;

    const [withText, bare] = mockSend.mock.calls.map((c) => c[0] as Record<string, unknown>);
    expect(withText).toMatchObject({
      type: "compact",
      chat_id: "c1",
      payload: { instructions: "keep the API notes" },
    });
    expect(bare).not.toHaveProperty("payload");
  });

  it("reports a refusal in the server's sentence", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 409, error: "a turn is running" });
    const { compactChat } = await import("./chat.js");

    const outcome = await compactChat.dispatch({ chatID: "c1" }).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(toast.error).toHaveBeenCalledWith("Compact failed: a turn is running", undefined);
  });

  it("shows a close during the press in the server's sentence, as a refusal", async () => {
    mockSend.mockResolvedValue({
      ok: false,
      status: 409,
      error: "the chat's close ended this call",
      code: "chat_closed",
    });
    const { compactChat } = await import("./chat.js");

    const outcome = await compactChat.dispatch({ chatID: "c1" }).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(toast.error).toHaveBeenCalledWith(
      "Compact failed: the chat's close ended this call",
      undefined,
    );
  });

  // A second compact summarizes the summary, so a proxy's 502, which may follow a started
  // compaction, is neither replayed nor offered again.
  it("says a 502 may have started the compaction, with no Retry", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 502, error: "upstream" });
    const { compactChat } = await import("./chat.js");

    const outcome = await compactChat.dispatch({ chatID: "c1" }).outcome;

    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBe(true);
    expect(mockSend).toHaveBeenCalledTimes(1);
    expect(toast.error).toHaveBeenCalledWith(`Compact failed: ${IN_DOUBT}`, undefined);
  });
});

describe("chat.remove_steer", () => {
  it("sends steer_remove with the row and the queue flag only when set", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { removeSteer } = await import("./chat.js");

    await removeSteer.dispatch({ chatID: "c1", steerID: "s1" }).outcome;
    await removeSteer.dispatch({ chatID: "c1", steerID: "s2", queue: true }).outcome;

    expect(mockSend.mock.calls.map((c) => c[0])).toEqual([
      { type: "steer_remove", chat_id: "c1", payload: { steer_id: "s1" } },
      { type: "steer_remove", chat_id: "c1", payload: { steer_id: "s2", queue: true } },
    ]);
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("gives a refusal its status and reason, and a 502 the doubt", async () => {
    mockSend
      .mockResolvedValueOnce({
        ok: false,
        status: 409,
        error: "the agent did not answer the clear, so nothing was changed",
        reason: "no_reply",
      })
      .mockResolvedValueOnce({ ok: false, status: 502, error: "Bad gateway" });
    const { removeSteer } = await import("./chat.js");

    const refused = await removeSteer.dispatch({ chatID: "c1", steerID: "s1" }).outcome;
    const lost = await removeSteer.dispatch({ chatID: "c1", steerID: "s1" }).outcome;

    expect(refused.status === "error" && refused.error).toMatchObject({
      status: 409,
      code: "no_reply",
      message: "the agent did not answer the clear, so nothing was changed",
    });
    expect(refused.status === "error" && refused.error.mayHaveRun).toBeFalsy();
    expect(lost.status === "error" && lost.error).toMatchObject({ status: 502, mayHaveRun: true });
    expect(toast.error, "the dock's caller words both").not.toHaveBeenCalled();
  });
});

describe("chat.cancel_turn", () => {
  it("sends cancel command via transport", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { cancelTurn } = await import("./chat.js");
    await cancelTurn.dispatch({ chatID: "c1" });
    expect(mockSend).toHaveBeenCalledWith(
      expect.objectContaining({ type: "cancel", chat_id: "c1" }),
      expect.anything(),
    );
    const [cmd] = mockSend.mock.calls[0] ?? [];
    expect((cmd as { payload?: unknown }).payload).toBeUndefined();
  });

  // The send-now arrow's row rides the cancel, so the turn-end resend can order it first.
  it("names the lead row in the payload when one is given", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { cancelTurn } = await import("./chat.js");
    await cancelTurn.dispatch({ chatID: "c1", lead: "steer-m2" });
    const [cmd] = mockSend.mock.calls[0] ?? [];
    expect((cmd as { payload?: unknown }).payload).toEqual({ lead: "steer-m2" });
  });

  it("names the entry it was drawn against as its target", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, stopped: true } });
    const { cancelTurn } = await import("./chat.js");
    await cancelTurn.dispatch({ chatID: "c1", target: "t-1", lead: "steer-m2" });
    const [cmd] = mockSend.mock.calls[0] ?? [];
    expect((cmd as { payload?: unknown }).payload).toEqual({ target: "t-1", lead: "steer-m2" });
  });

  // Nothing was stopped: the chat's state is the server's, so the action changes none of it.
  it("answers true when the server stopped nothing, and leaves the chat as it was", async () => {
    setSessions([makeSession("c1", { thinking: true })]);
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, stopped: false } });
    const { cancelTurn } = await import("./chat.js");

    const outcome = await cancelTurn.dispatch({ chatID: "c1", lead: "steer-m2" }).outcome;

    expect(outcome).toMatchObject({ status: "success", value: true });
    expect(isThinking("c1")).toBe(true);
  });

  // A page that had not drawn the turn's close pressed Cancel; the close lands while the request is in flight and a
  // compaction runs, so the server stops nothing. The composer must not latch on Steer with no turn open.
  it("a cancel whose turn closed during the request leaves the composer off Steer", async () => {
    setSessions([makeSession("c1", { thinking: true })]);
    mockSend.mockImplementation(() => {
      setThinking("c1", false);
      return Promise.resolve({ ok: true, status: 200, body: { ok: true, stopped: false } });
    });
    const { cancelTurn } = await import("./chat.js");

    await cancelTurn.dispatch({ chatID: "c1" }).outcome;

    expect(isThinking("c1")).toBe(false);
  });

  it("answers false when the stop was sent, and holds the answer's run order", async () => {
    setSessions([makeSession("c1")]);
    const run = { ...IDLE_RUN, version: 3 };
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, stopped: true, run } });
    const { cancelTurn } = await import("./chat.js");

    const outcome = await cancelTurn.dispatch({ chatID: "c1", target: "t-1" }).outcome;

    expect(outcome).toMatchObject({ status: "success", value: false });
    expect(get("c1")!.run?.version).toBe(3);
  });
});

describe("chat.send_queued_now", () => {
  it("answers true when the server stopped nothing", async () => {
    const { sendQueuedNow } = await import("./chat.js");
    for (const [body, nothingStopped] of [
      [{ ok: true, stopped: false }, true],
      [{ ok: true, stopped: true }, false],
    ] as const) {
      mockSend.mockResolvedValueOnce({ ok: true, status: 200, body });
      const outcome = await sendQueuedNow.dispatch({
        chatID: "c1",
        messageID: `m-${String(nothingStopped)}`,
        stop: "t-1",
      }).outcome;
      expect(outcome).toMatchObject({ status: "success", value: nothingStopped });
    }
  });

  it("carries the stop it was drawn against, empty when the press stops nothing", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, stopped: true } });
    const { sendQueuedNow } = await import("./chat.js");
    await sendQueuedNow.dispatch({ chatID: "c1", messageID: "m-q1", stop: "t-1" }).outcome;
    await sendQueuedNow.dispatch({ chatID: "c1", messageID: "m-q2", stop: "" }).outcome;
    const payloads = mockSend.mock.calls.map(([cmd]) => (cmd as { payload?: unknown }).payload);
    expect(payloads).toEqual([
      { message_id: "m-q1", stop: "t-1" },
      { message_id: "m-q2", stop: "" },
    ]);
  });
});

describe("chat.resume_queue", () => {
  it("sends the chat's resume_queue with no payload", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true } });
    const { resumeQueue } = await import("./chat.js");
    await resumeQueue.dispatch({ chatID: "c1" }).outcome;
    expect(mockSend.mock.calls.map(([cmd]) => cmd)).toEqual([
      { type: "resume_queue", chat_id: "c1", idempotency_key: expect.any(String) },
    ]);
  });
});

describe("chat.load_sessions", () => {
  /** The reply as the server sends it. The per-list verdicts are REQUIRED by the generated decoder
   *  (no omitempty in Go), so an absent verdict cannot read as success. */
  const empty = { sessions: [], runs: [], sessions_state: "ready", runs_state: "ready" };

  it("GETs /api/sessions and dedupes concurrent calls", async () => {
    vi.useFakeTimers();
    mockFetch.mockImplementation(
      () =>
        new Promise((r) =>
          setTimeout(() => {
            r(new Response(JSON.stringify(empty), { status: 200 }));
          }, 50),
        ),
    );
    const { loadSessions } = await import("./chat.js");
    const p1 = loadSessions.dispatch(undefined);
    const p2 = loadSessions.dispatch(undefined);
    await vi.advanceTimersByTimeAsync(50);
    const [r1, r2] = await Promise.all([p1, p2]);
    expect(r1).toEqual(empty);
    expect(r1).toEqual(r2);
    expect(mockFetch).toHaveBeenCalledTimes(1);
    vi.useRealTimers();
  });

  it("reports a reply missing a read verdict as a failure, not as an empty list", async () => {
    // Without the decoder "the read failed" and "nothing to resume" are the same empty 200.
    mockFetch.mockResolvedValue(new Response(JSON.stringify({ sessions: [], runs: [] })));
    const { loadSessions } = await import("./chat.js");

    expect(await loadSessions.dispatch(undefined)).toBe(null);
  });
});

// The minting command's wire contract: no chat id in the envelope, the op id in the payload, and
// the reply's chat is what the caller opens.
describe("chat.create", () => {
  const header = {
    id: "c-minted",
    name: "New conversation",
    model: "model-a-5",
    usage: {
      context_pct: 0,
      context_size: 0,
      credits: 0,
      last_turn_ms: 0,
    },
    created_at: 0,
    updated_at: 0,
    turn_count: 0,
    run: IDLE_RUN,
  };

  it("sends create_chat with the op id and NO chat id", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, chat: header } });
    const { createChat } = await import("./chat.js");
    await createChat.dispatch({ opID: "op-1" });

    const sent = mockSend.mock.calls.at(-1)?.[0] as { chat_id?: string; payload: unknown };
    expect(sent).toMatchObject({ type: "create_chat", payload: { op_id: "op-1" } });
    expect(sent.chat_id).toBeUndefined();
  });

  // The framework's per-dispatch key dedupes a retry inside the server's 5-minute cache; the op id
  // covers the fall-through past that TTL, so both must travel.
  it("carries the framework's idempotency key alongside the op id", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, chat: header } });
    const { createChat } = await import("./chat.js");
    const { IDEMPOTENCY_COMMAND_FIELD } = await import("./index.js");
    await createChat.dispatch({ opID: "op-1" });

    const sent = mockSend.mock.calls.at(-1)?.[0] as Record<string, unknown>;
    expect(typeof sent[IDEMPOTENCY_COMMAND_FIELD]).toBe("string");
  });

  it("returns the chat the server minted, with the tab it opened and the version", async () => {
    mockSend.mockResolvedValue({
      ok: true,
      status: 200,
      body: {
        ok: true,
        chat: header,
        subject: {
          id: "tb_1",
          kind: "chat",
          ref: "c-minted",
          parent: "",
          pinned: false,
          owns: true,
        },
        version: 7,
      },
    });
    const { createChat } = await import("./chat.js");
    const got = await createChat.dispatch({ opID: "op-1" });

    expect(got?.chat.id).toBe("c-minted");
    expect(got?.chat.model).toBe("model-a-5");
    // The subject and committed version reach the caller, which the adoption path paints from.
    expect(got?.subject?.id).toBe("tb_1");
    expect(got?.version).toBe(7);
  });

  it("carries no subject when the reply omits it", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, chat: header } });
    const { createChat } = await import("./chat.js");
    const got = await createChat.dispatch({ opID: "op-1" });
    expect(got?.chat.id).toBe("c-minted");
    expect(got?.subject).toBeUndefined();
  });

  // A 200 with no readable chat is a FAILURE: there is nothing to open.
  it("fails when the reply names no chat", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true } });
    const { createChat } = await import("./chat.js");
    expect(await createChat.dispatch({ opID: "op-1" })).toBeNull();
  });

  it("fails when the command itself fails", async () => {
    mockSend.mockResolvedValue({ ok: false, status: 500, error: "boom" });
    const { createChat } = await import("./chat.js");
    expect(await createChat.dispatch({ opID: "op-1" })).toBeNull();
  });

  // The server defaults an absent name and opens the chat on kiro-cli's saved default model; sending "" would
  // read as a choice.
  it("omits an unset name and any model rather than sending empty strings", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body: { ok: true, chat: header } });
    const { createChat } = await import("./chat.js");
    await createChat.dispatch({ opID: "op-1", name: "" });

    const sent = mockSend.mock.calls.at(-1)?.[0] as { payload: Record<string, unknown> };
    expect(sent.payload).toEqual({ op_id: "op-1" });
  });

  // At 48 tabs New chat and New Bot say the same thing, and it names the remedy.
  it("names the remedy when the workspace is at its tab limit", async () => {
    mockSend.mockResolvedValue({
      ok: false,
      status: 409,
      error: "too many tabs",
      reason: "tabs_full",
    } as never);
    const { createChat } = await import("./chat.js");
    expect(await createChat.dispatch({ opID: "op-1" })).toBeNull();
    expect(vi.mocked(toast.error).mock.calls[0]?.[0]).toBe(
      "Close a tab first, because this workspace has too many open.",
    );
  });

  it.each([
    ["a server error", { ok: false, status: 500, error: "boom" }],
    ["another 409", { ok: false, status: 409, error: "request already in progress" }],
  ])("keeps Could not create a chat, with the server's reason, for %s", async (_case, reply) => {
    mockSend.mockResolvedValue(reply as never);
    const { createChat } = await import("./chat.js");
    expect(await createChat.dispatch({ opID: "op-1" })).toBeNull();
    expect(vi.mocked(toast.error).mock.calls[0]?.[0]).toBe(
      `Could not create a chat: ${reply.error}`,
    );
  });

  it("reads a fork's fresh outcome as a tangent that holds no conversation", async () => {
    const { forkChat } = await import("./chat.js");
    const fork = async (outcome: string): Promise<boolean | undefined> => {
      mockSend.mockResolvedValueOnce({
        ok: true,
        status: 200,
        body: { ok: true, chat: header, outcome },
      });
      return (await forkChat.dispatch({ opID: `op-${outcome}`, parentChatID: "c-parent" }))?.fresh;
    };
    expect(await fork("fresh")).toBe(true);
    expect(await fork("forked")).toBe(false);
  });
});

// No chat.resolve_pending_change test: a turn's writes are approved through
// chat.respond_permission, the reply KAS uses for every permission.
describe("chat.exports", () => {
  it("exposes no pending-change resolver", async () => {
    const mod = await import("./chat.js");
    for (const name of [
      "resolvePendingChange",
      "resolveAllPending",
      "trustPending",
      "clearPendingTrust",
    ]) {
      expect(mod).not.toHaveProperty(name);
    }
  });
});

describe("chat.respond_permission", () => {
  it("sends permission_response with request_id and option_id", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { respondPermission } = await import("./chat.js");
    await respondPermission.dispatch({ chatID: "c1", requestID: 42, optionID: "allow_once" });
    expect(mockSend).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "permission_response",
        chat_id: "c1",
        payload: expect.objectContaining({ request_id: 42, option_id: "allow_once" }),
      }),
      expect.anything(),
    );
  });

  it("sends a deny note as rejection_reason", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { respondPermission } = await import("./chat.js");
    await respondPermission.dispatch({
      chatID: "c1",
      requestID: 43,
      optionID: "reject_once",
      rejectionReason: "wrong directory",
    });
    expect(mockSend.mock.calls[0]?.[0]).toMatchObject({
      payload: { request_id: 43, option_id: "reject_once", rejection_reason: "wrong directory" },
    });
  });

  it("omits rejection_reason when no note was written", async () => {
    mockSend.mockResolvedValue({ ok: true, status: 200 });
    const { respondPermission } = await import("./chat.js");
    await respondPermission.dispatch({ chatID: "c1", requestID: 44, optionID: "reject_once" });
    // The inner payload is matched exactly, so a stray rejection_reason key fails.
    expect(mockSend.mock.calls[0]?.[0]).toEqual(
      expect.objectContaining({ payload: { request_id: 44, option_id: "reject_once" } }),
    );
  });
});

describe("chat.merge_tangent", () => {
  it("resends a merge whose reply was lost under the same op id, keyed by it alone", async () => {
    mockSend
      .mockResolvedValueOnce({ ok: false, status: 0, error: "Failed to fetch", code: "network" })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        body: { ok: true, state: "running", parent_chat_id: "c-parent" },
      });
    const { mergeTangent } = await import("./chat.js");
    const { IDEMPOTENCY_COMMAND_FIELD } = await import("./index.js");

    const outcome = await mergeTangent.dispatch({ chatID: "c-tangent", opID: "op-a" }).outcome;

    expect(outcome).toEqual({ status: "success", value: { state: "running" }, attempts: 2 });
    const [first, second] = mockSend.mock.calls.map((c) => c[0] as Record<string, unknown>);
    expect(second?.["payload"]).toEqual({ op_id: "op-a" });
    expect(first?.[IDEMPOTENCY_COMMAND_FIELD]).toBeUndefined();
    expect(second?.[IDEMPOTENCY_COMMAND_FIELD]).toBeUndefined();
  });

  it("resends a merge whose first attempt was still being admitted", async () => {
    mockSend
      .mockResolvedValueOnce({
        ok: false,
        status: 409,
        error: "this merge is still starting",
        reason: "in_progress",
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        body: { ok: true, state: "succeeded", parent_chat_id: "c-parent" },
      });
    const { mergeTangent } = await import("./chat.js");

    const outcome = await mergeTangent.dispatch({ chatID: "c-tangent", opID: "op-b" }).outcome;

    expect(outcome.status === "success" && outcome.value).toEqual({
      state: "succeeded",
      parentChatID: "c-parent",
    });
    expect(mockSend).toHaveBeenCalledTimes(2);
  });

  it("does not resend a merge the server refused", async () => {
    mockSend.mockResolvedValueOnce({
      ok: false,
      status: 409,
      error: "this tangent is still working",
      reason: "busy",
    });
    const { mergeTangent, mergeRefused } = await import("./chat.js");

    const outcome = await mergeTangent.dispatch({ chatID: "c-tangent", opID: "op-c" }).outcome;

    expect(mockSend).toHaveBeenCalledTimes(1);
    expect(outcome.status === "error" && mergeRefused(outcome.error)).toBe(true);
  });

  it.each([
    ["no readable state", { ok: true }],
    ["a success naming no parent", { ok: true, state: "succeeded" }],
    ["a success naming an empty parent", { ok: true, state: "succeeded", parent_chat_id: "" }],
    ["a failure giving no reason", { ok: true, state: "failed" }],
    ["a failure with a non-text reason", { ok: true, state: "failed", message: 7 }],
  ])("treats a reply with %s as unconfirmed, not as a refusal or an outcome", async (_, body) => {
    mockSend.mockResolvedValue({ ok: true, status: 200, body });
    const { mergeTangent, mergeRefused } = await import("./chat.js");

    const outcome = await mergeTangent.dispatch({ chatID: "c-tangent", opID: "op-d" }).outcome;

    expect(outcome.status).toBe("error");
    expect(outcome.status === "error" && mergeRefused(outcome.error)).toBe(false);
  });
});

// A 5xx carrying a reason the server answers when the command ran nothing is a refusal: the optimistic step rolls
// back and the notice gives the server's sentence, never the in-doubt words a codeless 5xx gets.
describe("a 5xx that says nothing ran", () => {
  const UNREAD = {
    ok: false,
    status: 503,
    error: "the chat record could not be read",
    reason: "chat_unreadable",
  };

  it("rolls back supervised mode on chat_unreadable", async () => {
    mockSend.mockResolvedValue(UNREAD);
    const { setSupervised } = await import("./chat.js");
    const outcome = await setSupervised.dispatch({ chatID: "c1", enabled: true }).outcome;
    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(get("c1")!.supervised_mode).toBe(false);
    expect(toast.error).toHaveBeenLastCalledWith(
      "Could not update supervised mode: the chat record could not be read",
      expect.objectContaining({ onClick: expect.any(Function) }),
    );
  });

  it("rolls back a model switch on chat_unreadable", async () => {
    mockSend.mockResolvedValue(UNREAD);
    const { switchModel } = await import("./chat.js");
    const outcome = await switchModel.dispatch({ chatID: "c1", model: "model-a" }).outcome;
    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(get("c1")!.model).toBe("model-x-4");
    expect(toast.error).toHaveBeenLastCalledWith(
      "Could not switch model: the chat record could not be read",
      expect.objectContaining({ onClick: expect.any(Function) }),
    );
  });

  it("words a rename on chat_unreadable as nothing sent", async () => {
    mockSend.mockResolvedValue(UNREAD);
    const before = get("c1")?.name;
    const { renameChat } = await import("./chat.js");
    const outcome = await renameChat.dispatch({ chatID: "c1", name: "Other" }).outcome;
    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(get("c1")?.name).toBe(before);
    expect(toast.error).toHaveBeenLastCalledWith(
      "Couldn't rename the chat: the chat record could not be read",
      expect.objectContaining({ onClick: expect.any(Function) }),
    );
  });

  it("words a compaction that never started as nothing sent", async () => {
    mockSend.mockResolvedValue({
      ok: false,
      status: 502,
      error: "the compaction did not start",
      reason: "compact_not_started",
    });
    const { compactChat } = await import("./chat.js");
    const outcome = await compactChat.dispatch({ chatID: "c1" }).outcome;
    expect(outcome.status === "error" && outcome.error.mayHaveRun).toBeFalsy();
    expect(toast.error).toHaveBeenLastCalledWith(
      "Compact failed: the compaction did not start",
      undefined,
    );
  });
});
