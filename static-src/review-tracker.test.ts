// The review tracker: one row per Kiro reviewer review the active chat's header names, its state read from the review,
// and on a finished iteration the Fix, Accept and Reply choices sent as one prompt carrying review_decisions.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type * as ChatActions from "./actions/chat.js";

const { sendPromptTo, dismissDispatch } = vi.hoisted(() => ({
  sendPromptTo: vi.fn(),
  dismissDispatch: vi.fn(() => ({ outcome: Promise.resolve({ status: "success" }) })),
}));
vi.mock("./chat-commands.js", () => ({ sendPromptTo }));
vi.mock("./actions/chat.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ChatActions>()),
  dismissCodeReview: { dispatch: dismissDispatch },
}));

import { dispatch } from "./bus.js";
import { chooseSection } from "./holding-accordion.js";
import { LS_UI_STATE_KEY } from "./ls-keys.js";
import { mountReviewTracker } from "./review-tracker.js";
import { IDLE_RUN } from "./run-order.js";
import { removeChat, setActive, upsertHeader } from "./store.js";
import { _resetForTest as resetUnsaved, unsavedOwners } from "./unsaved.js";
import type { ChatCodeReview, ChatHeader, RunEntryView, RunView } from "./wire/types.gen.js";
import { rowEntry, runAt } from "./__test-helpers__/run-order.js";

const REV = "rev-0123456789abcdef01234567";
const FA = "f-0123456789abcdef";
const FB = "f-fedcba9876543210";

interface FindingOver {
  readonly id: string;
  readonly title?: string;
  readonly suppressed?: boolean;
  readonly blocking?: boolean;
}

function finding(f: FindingOver): Record<string, unknown> {
  return {
    finding_id: f.id,
    file: f.id === FA ? "main.go" : "util.go",
    start_line: f.id === FA ? 4 : 40,
    end_line: f.id === FA ? 4 : 40,
    title: f.title ?? (f.id === FA ? "Leak" : "Race"),
    explanation: "e",
    severity: "high",
    category: "bug",
    state: "OPEN",
    blocking: f.blocking ?? false,
    suppressed: f.suppressed ?? false,
  };
}

function review(
  status: string,
  over: { iteration?: number; budget?: number; findings?: readonly FindingOver[] } = {},
): Record<string, unknown> {
  const iteration = over.iteration ?? 1;
  return {
    review: { review_id: REV, status, latest_iteration: iteration, iteration_budget: over.budget ?? 3 },
    iteration: { number: iteration, status, started_at: new Date(Date.now() - 180_000).toISOString() },
    findings: (over.findings ?? [{ id: FA, blocking: true }, { id: FB }]).map(finding),
  };
}

function header(chat: string, reviews: readonly ChatCodeReview[], run: RunView = IDLE_RUN): ChatHeader {
  return {
    id: chat,
    name: chat,
    run,
    usage: { context_pct: 0, context_size: 0, credits: 0, last_turn_ms: 0 },
    created_at: 0,
    updated_at: 0,
    turn_count: 1,
    code_reviews: [...reviews],
  };
}

function decisionsEntry(id: string, iteration: number, state: RunEntryView["state"] = "pending"): RunEntryView {
  return rowEntry(
    id,
    { after: "running" },
    {
      state,
      row: {
        id,
        text: "Review decisions",
        review_decisions: {
          review_id: REV,
          iteration,
          iteration_budget: 3,
          decisions: [{ finding_id: FA, choice: "accept" }],
        },
      },
    },
  );
}

describe("mountReviewTracker", () => {
  let chat = "";
  let seq = 0;
  let answer: () => Response;

  beforeEach(() => {
    seq += 1;
    chat = `rc${String(seq)}`;
    document.body.innerHTML =
      `<div id="review-tracker" class="tracker-host" hidden>` +
      `<div id="review-tracker-fold" class="tracker-fold" hidden></div>` +
      `<ul id="review-tracker-list" class="review-tracker-list"></ul></div>`;
    localStorage.removeItem(LS_UI_STATE_KEY);
    resetUnsaved();
    sendPromptTo.mockReset();
    dismissDispatch.mockClear();
    answer = () => Response.json(review("COMPLETED"));
    vi.stubGlobal(
      "fetch",
      vi.fn(() => Promise.resolve(answer())),
    );
    upsertHeader(header(chat, []));
    setActive(chat);
  });

  afterEach(() => {
    removeChat(chat);
    vi.unstubAllGlobals();
    document.body.innerHTML = "";
    localStorage.removeItem(LS_UI_STATE_KEY);
  });

  const tracker = (): HTMLElement => document.getElementById("review-tracker") as HTMLElement;
  const rows = (): HTMLElement[] => [...document.querySelectorAll<HTMLElement>(".review-tracker-row")];
  const words = (): string => rows()[0]?.querySelector(".review-tracker-words")?.textContent ?? "";
  const dismissBtn = (): HTMLButtonElement =>
    rows()[0]!.querySelector<HTMLButtonElement>(".review-tracker-dismiss")!;
  const choice = (fid: string, c: string): HTMLButtonElement =>
    document.querySelector<HTMLButtonElement>(
      `[data-finding-id="${fid}"] .review-choice[data-choice="${c}"]`,
    )!;
  const send = (): HTMLButtonElement | null =>
    document.querySelector<HTMLButtonElement>(".review-tracker-send");
  const note = (): HTMLTextAreaElement | null => document.querySelector<HTMLTextAreaElement>(".review-note");

  async function mountWith(reviews: readonly ChatCodeReview[], run: RunView = IDLE_RUN): Promise<void> {
    upsertHeader(header(chat, reviews, run));
    mountReviewTracker();
    await vi.waitFor(() => {
      expect(words()).not.toContain("reading the review");
    });
  }

  async function openBody(): Promise<void> {
    chooseSection(`review:${REV}`);
    await vi.waitFor(() => {
      expect(rows()[0]?.querySelector<HTMLElement>(".review-tracker-body")?.hidden).toBe(false);
    });
  }

  it("draws a row for each review the header names and hides while it names none", async () => {
    mountReviewTracker();
    expect(tracker().hidden).toBe(true);

    upsertHeader(header(chat, [{ review_id: REV, repo: "marotte" }]));
    await vi.waitFor(() => {
      expect(words()).toBe("Kiro reviewer \u00b7 marotte \u00b7 iteration 1 of 3 \u00b7 1 blocking \u00b7 2 open");
    });
    expect(tracker().hidden).toBe(false);
    expect(rows()).toHaveLength(1);
  });

  it.each([
    ["QUEUED", () => Response.json(review("QUEUED")), "iteration 1 of 3 \u00b7 queued", false],
    ["RUNNING", () => Response.json(review("RUNNING")), "iteration 1 of 3 \u00b7 running \u00b7 3m", false],
    ["NEEDS_CONTEXT", () => Response.json(review("NEEDS_CONTEXT")), "iteration 1 of 3 \u00b7 waiting for context", false],
    ["COMPLETED, nothing open", () => Response.json(review("COMPLETED", { findings: [{ id: FA, suppressed: true }] })), "iteration 1 of 3 \u00b7 no open findings", true],
    ["PARTIAL", () => Response.json(review("PARTIAL")), "iteration 1 of 3 \u00b7 partly done \u00b7 1 blocking \u00b7 2 open", true],
    ["FAILED", () => Response.json(review("FAILED")), "iteration 1 of 3 \u00b7 failed", true],
    ["a status a later kiro-cli adds", () => Response.json(review("PAUSED")), "iteration 1 of 3 \u00b7 paused", true],
  ] as const)("words a %s review and offers Dismiss only once it ran", async (_name, read, want, dismiss) => {
    answer = read;
    await mountWith([{ review_id: REV }]);
    expect(words()).toContain(want);
    expect(dismissBtn().hidden).toBe(!dismiss);
  });

  it("says the reviewer is off on its 409 and names a review it could not read", async () => {
    answer = () => Response.json({ error: "off", code: "code_review_off" }, { status: 409 });
    await mountWith([{ review_id: REV }]);
    expect(words()).toBe("Kiro reviewer is off");
    expect(dismissBtn().hidden).toBe(false);

    answer = () => Response.json({ error: "boom" }, { status: 502 });
    dispatch({ type: "code_review_changed", chat_id: chat, payload: { chat_id: chat, review_id: REV, status: "COMPLETED" } });
    await vi.waitFor(() => {
      expect(words()).toBe(`Couldn't read review ${REV}`);
    });
  });

  it.each(["QUEUED", "RUNNING", "NEEDS_CONTEXT", "FAILED", "PAUSED"])(
    "offers no choices on a %s iteration",
    async (status) => {
      answer = () => Response.json(review(status));
      await mountWith([{ review_id: REV }]);
      await openBody();
      expect(document.querySelectorAll(".review-choice")).toHaveLength(0);
      expect(send()).toBeNull();
    },
  );

  it("sends Fix on one finding and a Reply with its note as one prompt with the record and the decisions", async () => {
    sendPromptTo.mockResolvedValue("sent");
    await mountWith([{ review_id: REV, repo: "marotte" }]);
    await openBody();

    choice(FA, "fix").click();
    choice(FB, "respond").click();
    expect(send()?.disabled).toBe(true);
    note()!.value = "  Keep it; the caller checks first. ";
    note()!.dispatchEvent(new Event("input", { bubbles: true }));
    expect(send()?.disabled).toBe(false);
    send()!.click();

    await vi.waitFor(() => {
      expect(sendPromptTo).toHaveBeenCalledTimes(1);
    });
    expect(sendPromptTo).toHaveBeenCalledWith(
      chat,
      "Review decisions, iteration 1 of 3:\nFix: Leak (main.go:4)\nReply on Race (util.go:40): Keep it; the caller checks first.",
      {
        reviewDecisions: {
          review_id: REV,
          iteration: 1,
          iteration_budget: 3,
          decisions: [
            { finding_id: FA, choice: "fix" },
            { finding_id: FB, choice: "respond", note: "Keep it; the caller checks first." },
          ],
        },
      },
    );
  });

  it("clears a choice on a second press and waits for a note on every Reply", async () => {
    await mountWith([{ review_id: REV }]);
    await openBody();

    choice(FA, "accept").click();
    expect(choice(FA, "accept").getAttribute("aria-pressed")).toBe("true");
    expect(send()?.disabled).toBe(false);
    choice(FA, "accept").click();
    expect(choice(FA, "accept").getAttribute("aria-pressed")).toBe("false");
    expect(send()?.disabled).toBe(true);

    choice(FB, "respond").click();
    note()!.value = "   ";
    note()!.dispatchEvent(new Event("input", { bubbles: true }));
    expect(send()?.disabled).toBe(true);
  });

  it("keeps choices across a repaint and a new iteration for open findings, and drops a closed one's", async () => {
    await mountWith([{ review_id: REV }]);
    await openBody();
    choice(FA, "fix").click();
    choice(FB, "accept").click();

    dispatch({ type: "code_review_changed", chat_id: chat, payload: { chat_id: chat, review_id: REV, status: "COMPLETED" } });
    await vi.waitFor(() => {
      expect(choice(FA, "fix").getAttribute("aria-pressed")).toBe("true");
    });

    answer = () => Response.json(review("COMPLETED", { iteration: 2, findings: [{ id: FA }, { id: FB, suppressed: true }] }));
    dispatch({ type: "code_review_changed", chat_id: chat, payload: { chat_id: chat, review_id: REV, status: "COMPLETED" } });
    await vi.waitFor(() => {
      expect(words()).toContain("iteration 2 of 3");
    });
    expect(choice(FA, "fix").getAttribute("aria-pressed")).toBe("true");
    expect(document.querySelector(`[data-finding-id="${FB}"]`)).toBeNull();
    expect(send()?.getAttribute("data-tooltip")).toBe("Send fix 1, accept 0, reply 0");
  });

  it("shows decisions sent with no choices and no Dismiss while the header's run holds them, on a fresh mount", async () => {
    await mountWith([{ review_id: REV }], runAt(5, [decisionsEntry("m-d", 1)]));
    await openBody();

    expect(words()).toContain("decisions sent \u00b7 waiting for the agent");
    expect(dismissBtn().hidden).toBe(true);
    expect(document.querySelectorAll(".review-choice")).toHaveLength(0);

    upsertHeader(header(chat, [{ review_id: REV }], runAt(6, [decisionsEntry("m-d", 1, "running")])));
    await vi.waitFor(() => {
      expect(words()).toContain("decisions sent");
    });
  });

  it("reads the review again once the decisions leave the run, and shows it finished at the last iteration", async () => {
    await mountWith([{ review_id: REV }], runAt(5, [decisionsEntry("m-d", 1)]));
    expect(words()).toContain("decisions sent");

    answer = () => Response.json(review("COMPLETED", { findings: [{ id: FA, suppressed: true }, { id: FB }] }));
    upsertHeader(header(chat, [{ review_id: REV }], runAt(6, [])));
    await vi.waitFor(() => {
      expect(words()).toContain("iteration 1 of 3 \u00b7 0 blocking \u00b7 1 open");
    });
    expect(dismissBtn().hidden).toBe(false);
  });

  it("is finished and dismissable once a last-iteration send leaves the run", async () => {
    answer = () => Response.json(review("COMPLETED", { iteration: 3, budget: 3 }));
    await mountWith([{ review_id: REV }], runAt(5, [decisionsEntry("m-d", 3)]));
    expect(words()).toContain("decisions sent");

    upsertHeader(header(chat, [{ review_id: REV }], runAt(6, [])));
    await vi.waitFor(() => {
      expect(words()).toContain("iteration 3 of 3 \u00b7 1 blocking \u00b7 2 open");
    });
    expect(dismissBtn().hidden).toBe(false);
  });

  it("lets an older iteration's decisions hold nothing, so a resubmitted review shows running", async () => {
    answer = () => Response.json(review("RUNNING", { iteration: 2 }));
    await mountWith([{ review_id: REV }], runAt(5, [decisionsEntry("m-d", 1, "running")]));
    expect(words()).toContain("iteration 2 of 3 \u00b7 running");
  });

  it("holds decisions sent after a queued answer until the next header frame", async () => {
    sendPromptTo.mockResolvedValue("queued");
    await mountWith([{ review_id: REV }], runAt(5, []));
    await openBody();
    choice(FA, "accept").click();
    send()!.click();
    await vi.waitFor(() => {
      expect(words()).toContain("decisions sent");
    });
    expect(document.querySelectorAll(".review-choice")).toHaveLength(0);

    upsertHeader(header(chat, [{ review_id: REV }], runAt(6, [])));
    await vi.waitFor(() => {
      expect(words()).not.toContain("decisions sent");
    });
  });

  it("keeps the choices and says the chat is busy when the send meets a starting chat", async () => {
    sendPromptTo.mockResolvedValue("starting");
    await mountWith([{ review_id: REV }]);
    await openBody();
    choice(FA, "fix").click();
    send()!.click();
    await vi.waitFor(() => {
      expect(document.querySelector(".review-tracker-message")?.textContent).toBe(
        "The chat is busy; send again in a moment",
      );
    });
    expect(choice(FA, "fix").getAttribute("aria-pressed")).toBe("true");
  });

  it("dismisses the review through the dismiss action, naming the chat and the review", async () => {
    await mountWith([{ review_id: REV }]);
    dismissBtn().click();
    expect(dismissDispatch).toHaveBeenCalledTimes(1);
    expect(dismissDispatch).toHaveBeenCalledWith({ chatID: chat, reviewID: REV });
  });

  it("holds the page while a Reply note is typed and lets it go once the decisions are sent", async () => {
    sendPromptTo.mockResolvedValue("sent");
    await mountWith([{ review_id: REV }]);
    await openBody();
    choice(FB, "respond").click();
    note()!.value = "Keep it";
    note()!.dispatchEvent(new Event("input", { bubbles: true }));
    expect(unsavedOwners()).toContain("a reply to a Kiro reviewer finding");

    send()!.click();
    await vi.waitFor(() => {
      expect(unsavedOwners()).not.toContain("a reply to a Kiro reviewer finding");
    });
  });

  it("draws a finding's text as text, never as markup", async () => {
    answer = () =>
      Response.json(review("COMPLETED", { findings: [{ id: FA, title: '<img src=x onerror="alert(1)">' }] }));
    await mountWith([{ review_id: REV }]);
    await openBody();
    expect(document.querySelector(".review-tracker-body img")).toBeNull();
    expect(document.querySelector(".code-review-finding-title")?.textContent).toBe('<img src=x onerror="alert(1)">');
  });
});
