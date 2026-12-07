// The review card: what a loaded review draws, a finding's file:line door, the refetch on code_review_changed, and
// the code_review tool card's two faces (the pending change set, then the review).

import { vi, describe, it, expect, beforeEach } from "vitest";
import type * as ApiClient from "./api-client.js";
import type * as Navigate from "./navigate.js";

interface Reply {
  ok: boolean;
  status: number;
  data: unknown;
  error: string;
  code?: string;
}

let reply: Reply;
const paths: string[] = [];

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTypedOrError: vi.fn(async (path: string, decode: (v: unknown) => unknown) => {
    paths.push(path);
    return reply.ok ? { ...reply, data: decode(reply.data) } : { ...reply, data: null };
  }),
}));
vi.mock("./navigate.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Navigate>()),
  openAtLine: vi.fn(),
}));

import { codeReviewHost, syncToolReview } from "./code-review-card.js";
import { dispatch } from "./bus.js";
import { openAtLine } from "./navigate.js";

const ID = "rev-0123456789abcdef01234567";

function review(status: string, findings: unknown[]): Reply {
  return {
    ok: true,
    status: 200,
    error: "",
    data: {
      review: { review_id: ID, status, repo: "app", latest_iteration: 1 },
      iteration: {
        status,
        number: 1,
        counts: { blocking: 1, active: 2, suppressed: 1, resolved: 0 },
      },
      findings,
    },
  };
}

const FINDING = {
  finding_id: "f1",
  file: "src/main.go",
  start_line: 12,
  end_line: 14,
  title: "Unchecked error",
  explanation: "The write's error is dropped.",
  suggestion: "Return it.",
  severity: "high",
  blocking: true,
  suppressed: false,
  state: "OPEN",
};
const CLOSED = { ...FINDING, finding_id: "f2", title: "Gone", suppressed: true };

async function mounted(): Promise<HTMLElement> {
  const host = codeReviewHost(ID);
  document.body.replaceChildren(host);
  await vi.waitFor(() => {
    expect(host.querySelector(".code-review-body")).not.toBeNull();
  });
  return host;
}

beforeEach(() => {
  paths.length = 0;
  vi.mocked(openAtLine).mockClear();
  reply = review("COMPLETED", [FINDING, CLOSED]);
});

describe("the review card", () => {
  it("draws the status, the counts and each open finding as a file:line comment", async () => {
    const host = await mounted();
    expect(paths).toEqual([`/api/code-reviews/${ID}`]);
    expect(host.querySelector(".code-review-status")?.textContent).toBe(
      "Done \u00b7 1 blocking \u00b7 2 open \u00b7 1 suppressed",
    );
    const items = host.querySelectorAll(".code-review-finding");
    expect(items, "the suppressed finding is left out").toHaveLength(1);
    const item = items[0]!;
    expect(item.querySelector(".code-review-loc")?.textContent).toBe("src/main.go:12-14");
    expect(item.querySelector(".code-review-finding-title")?.textContent).toBe("Unchecked error");
    expect(item.textContent).toContain("The write's error is dropped.");
    expect(item.textContent).toContain("Suggestion: Return it.");
    expect(item.textContent).toContain("Blocking");
  });

  it("opens the finding's file at its first line", async () => {
    const host = await mounted();
    host.querySelector<HTMLButtonElement>(".code-review-loc")?.click();
    expect(openAtLine).toHaveBeenCalledWith("src/main.go", 12);
  });

  it("reads the review again when code_review_changed names it, and only then", async () => {
    reply = review("RUNNING", []);
    const host = await mounted();
    expect(host.querySelector(".code-review-status")?.textContent).toContain("Running");
    reply = review("COMPLETED", [FINDING]);
    dispatch({
      type: "code_review_changed",
      chat_id: "",
      payload: { chat_id: "c", review_id: "rev-other", status: "COMPLETED" },
    });
    expect(paths).toHaveLength(1);
    dispatch({
      type: "code_review_changed",
      chat_id: "",
      payload: { chat_id: "c", review_id: ID, status: "COMPLETED" },
    });
    await vi.waitFor(() => {
      expect(host.querySelector(".code-review-status")?.textContent).toContain("Done");
    });
    expect(host.querySelectorAll(".code-review-finding")).toHaveLength(1);
  });

  it("says the review cannot be read while code review is off", async () => {
    reply = {
      ok: false,
      status: 409,
      data: null,
      error: "Code review is off.",
      code: "code_review_off",
    };
    const host = codeReviewHost(ID);
    await vi.waitFor(() => {
      expect(host.textContent).toContain("Kiro code review is off");
    });
  });
});

describe("the code_review tool card", () => {
  function card(): HTMLElement {
    const node = document.createElement("div");
    node.className = "tool-call";
    node.innerHTML = `<div class="tool-summary"></div><div class="tool-details"></div>`;
    document.body.replaceChildren(node);
    return node;
  }

  it("shows the change set awaiting approval, then the review once it has an id", async () => {
    const node = card();
    syncToolReview(node, {
      command: "submit",
      codeReview: { command: "submit", summaryMarkdown: "**3 files**" },
    });
    const pending = node.querySelector(":scope > .tool-summary + .code-review");
    expect(pending?.textContent).toContain("Not sent yet");
    expect(pending?.querySelector("strong")?.textContent).toBe("3 files");
    syncToolReview(node, { command: "submit", codeReview: { command: "submit", reviewId: ID } });
    await vi.waitFor(() => {
      expect(node.querySelector(".code-review-finding")).not.toBeNull();
    });
    expect(node.querySelectorAll(":scope > .code-review")).toHaveLength(1);
  });

  it("keeps its review on an update that carries no review", async () => {
    const node = card();
    syncToolReview(node, { codeReview: { reviewId: ID } });
    const shown = node.querySelector(".code-review");
    syncToolReview(node, undefined);
    syncToolReview(node, { codeReview: { reviewId: ID } });
    expect(node.querySelector(".code-review")).toBe(shown);
    expect(paths).toHaveLength(1);
  });
});
