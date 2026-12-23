// Git > Reviews: the list, its off state while the switch is off, the refetch on code_review_changed, and a row
// opening to its review.

import { vi, describe, it, expect, beforeEach, afterEach } from "vitest";
import type * as ApiClient from "./api-client.js";

interface Reply {
  ok: boolean;
  status: number;
  data: unknown;
  error: string;
  code?: string;
}

let listReply: Reply;
const paths: string[] = [];

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTypedOrError: vi.fn(async (path: string, decode: (v: unknown) => unknown) => {
    paths.push(path);
    const r: Reply =
      path === "/api/code-reviews"
        ? listReply
        : {
            ok: true,
            status: 200,
            error: "",
            data: {
              review: {
                review_id: path.split("/").pop(),
                status: "COMPLETED",
                latest_iteration: 1,
              },
              iteration: { status: "COMPLETED", number: 1 },
              findings: [],
            },
          };
    return r.ok ? { ...r, data: decode(r.data) } : { ...r, data: null };
  }),
}));

import { codeReviewHost } from "./code-review-card.js";
import { initReviewsTab, refreshReviews } from "./code-reviews.js";
import { dispatch } from "./bus.js";

const A = "rev-aaaaaaaaaaaaaaaaaaaaaaaa";
const B = "rev-bbbbbbbbbbbbbbbbbbbbbbbb";

function listOf(...ids: string[]): Reply {
  return {
    ok: true,
    status: 200,
    error: "",
    data: {
      reviews: ids.map((id) => ({
        review_id: id,
        status: "COMPLETED",
        repo: "app",
        head_ref: `feature-${id.slice(-1)}`,
        updated_at: "2026-12-01T10:00:00Z",
        counts: { blocking: 1, active: 3, suppressed: 0, resolved: 0 },
        latest_iteration: 1,
      })),
    },
  };
}

let panel: HTMLElement;
initReviewsTab();

beforeEach(() => {
  paths.length = 0;
  panel = document.createElement("div");
  panel.id = "git-reviews-mount";
  document.body.replaceChildren(panel);
});

afterEach(() => {
  panel.remove();
});

const rows = (): string[] =>
  [...panel.querySelectorAll<HTMLElement>("[data-review-id].entry")].map(
    (r) => r.dataset["reviewId"] ?? "",
  );

describe("the Code reviews list", () => {
  it("lists every review with its status and counts", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    listReply = listOf(A, B);
    kept.push(refreshReviews());
    await vi.waitFor(() => {
      expect(rows()).toEqual([A, B]);
    });
    const first = panel.querySelector(".entry")!;
    expect(first.querySelector(".entry-title")?.textContent).toBe("app \u00b7 feature-a");
    expect(first.querySelector(".docs-badge")?.textContent).toBe("Done");
    expect(first.querySelector(".entry-sub")?.textContent).toBe("1 blocking \u00b7 3 open");
    await Promise.all(kept);
  });

  it("says Kiro reviewer is off while the switch is off", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    listReply = { ok: false, status: 409, data: null, error: "off", code: "code_review_off" };
    kept.push(refreshReviews());
    await vi.waitFor(() => {
      expect(panel.textContent).toContain(
        "Kiro reviewer is off. Turn it on in Settings, Agent capabilities, to see your reviews here.",
      );
    });
    expect(rows()).toEqual([]);
    await Promise.all(kept);
  });

  it("reads the list again when a review changes", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    listReply = listOf(A);
    kept.push(refreshReviews());
    await vi.waitFor(() => {
      expect(rows()).toEqual([A]);
    });
    listReply = listOf(B, A);
    dispatch({
      type: "code_review_changed",
      chat_id: "",
      payload: { chat_id: "c", review_id: B, status: "RUNNING" },
    });
    await vi.waitFor(() => {
      expect(rows()).toEqual([B, A]);
    });
    await Promise.all(kept);
  });

  it("leaves a hidden list alone on a review change", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    listReply = listOf(A);
    kept.push(refreshReviews());
    await vi.waitFor(() => {
      expect(rows()).toEqual([A]);
    });
    panel.hidden = true;
    dispatch({
      type: "code_review_changed",
      chat_id: "",
      payload: { chat_id: "c", review_id: B, status: "RUNNING" },
    });
    expect(paths.filter((p) => p === "/api/code-reviews")).toHaveLength(1);
    await Promise.all(kept);
  });

  it("opens a row to its review", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    listReply = listOf(A);
    kept.push(refreshReviews());
    await vi.waitFor(() => {
      expect(rows()).toEqual([A]);
    });
    panel.querySelector<HTMLButtonElement>(".entry-open")?.click();
    await vi.waitFor(() => {
      expect(
        panel.querySelector(`.entry-detail .code-review[data-review-id="${A}"] .code-review-body`),
      ).not.toBeNull();
    });
    expect(paths).toContain(`/api/code-reviews/${A}`);
    await Promise.all(kept);
  });

  it("says a list Kiro cut short is partial, and only then", async () => {
    listReply = listOf(A);
    await refreshReviews();
    expect(panel.querySelector(".code-reviews-partial")).toBeNull();
    const cut = listOf(A, B);
    cut.data = { ...(cut.data as object), partial: true };
    listReply = cut;
    await refreshReviews();
    await vi.waitFor(() => {
      expect(panel.querySelector(".code-reviews-partial")?.textContent).toContain(
        "Only the first 2 reviews",
      );
    });
    expect(rows()).toEqual([A, B]);
  });

  it("reads every review card on the page again when the switch turns back on", async () => {
    listReply = { ok: false, status: 409, data: null, error: "off", code: "code_review_off" };
    await refreshReviews();
    const card = codeReviewHost(B);
    document.body.append(card);
    paths.length = 0;
    listReply = listOf(A);
    await refreshReviews();
    await vi.waitFor(() => {
      expect(paths).toContain(`/api/code-reviews/${B}`);
    });
    card.remove();
  });

  // No code_review_changed arrives: a missed event, then Refresh or the reconnect's read.
  it("reads an open review's findings again on every list read", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    listReply = listOf(A);
    kept.push(refreshReviews());
    await vi.waitFor(() => {
      expect(rows()).toEqual([A]);
    });
    // The test before left A open; the list keeps an open row open across reads.
    if (panel.querySelector(".entry-detail") === null) {
      panel.querySelector<HTMLButtonElement>(".entry-open")?.click();
    }
    await vi.waitFor(() => {
      expect(panel.querySelector(".entry-detail .code-review-body")).not.toBeNull();
    });
    paths.length = 0;
    await refreshReviews();
    await vi.waitFor(() => {
      expect(paths).toContain(`/api/code-reviews/${A}`);
    });
    await Promise.all(kept);
  });
});
