// Kiro reviewer reads (GET /api/code-reviews and /api/code-reviews/{id}). KAS owns the reviews: nothing is cached,
// and a view refetches on code_review_changed.

import { apiGetTypedOrError } from "../api-client.js";
import { seg } from "../path-segment.js";
import { asObject, decodeArray, optNum, optStr, reqStr } from "../wire/validators.gen.js";

/** KAS's iteration counts; absent on a review that has not reported any. */
export interface CodeReviewCounts {
  readonly blocking: number;
  readonly active: number;
  readonly suppressed: number;
  readonly resolved: number;
}

export interface CodeReviewSummary {
  readonly id: string;
  readonly status: string;
  readonly repo: string;
  readonly headRef: string;
  readonly updatedMs: number | undefined;
  readonly counts: CodeReviewCounts | null;
}

export interface CodeReviewFinding {
  readonly id: string;
  readonly file: string;
  readonly startLine: number;
  readonly endLine: number;
  readonly title: string;
  readonly explanation: string;
  readonly suggestion: string;
  readonly severity: string;
  readonly blocking: boolean;
  /** Suppressed or resolved: KAS keeps it, the counts carry it, the list leaves it out. */
  readonly closed: boolean;
}

export interface CodeReview {
  /** The shown iteration's status, counts and times; `repo` is absent, since KAS's review read carries none. */
  readonly summary: CodeReviewSummary;
  readonly iteration: number;
  /** How many iterations KAS gives the review; 0 when the read carried none. */
  readonly iterationBudget: number;
  readonly startedMs: number | undefined;
  readonly completedMs: number | undefined;
  /** A partly done iteration's reviewers, planned and finished; 0 when KAS reported none. */
  readonly reviewersPlanned: number;
  readonly reviewersSucceeded: number;
  /** A failed iteration's message, "" for none. */
  readonly errorMessage: string;
  readonly findings: readonly CodeReviewFinding[];
}

/** A read's outcome: `off` is the server's 409 code_review_off, the switch's off state. */
type CodeReviewRead<T> =
  | { readonly kind: "ready"; readonly data: T }
  | { readonly kind: "off" }
  | { readonly kind: "failed"; readonly message: string };

const CODE_REVIEW_API = "/api/code-reviews";
const OFF_CODE = "code_review_off";

/** KAS stamps times as an ISO string or epoch milliseconds. */
function timeMs(v: unknown): number | undefined {
  const ms = typeof v === "number" ? v : typeof v === "string" ? Date.parse(v) : NaN;
  return Number.isFinite(ms) && ms > 0 ? ms : undefined;
}

function decodeCounts(v: unknown): CodeReviewCounts | null {
  if (v === undefined || v === null) {
    return null;
  }
  const o = asObject(v);
  return {
    blocking: optNum(o, "blocking") ?? 0,
    active: optNum(o, "active") ?? 0,
    suppressed: optNum(o, "suppressed") ?? 0,
    resolved: optNum(o, "resolved") ?? 0,
  };
}

function decodeSummary(v: unknown): CodeReviewSummary {
  const o = asObject(v);
  return {
    id: reqStr(o, "review_id"),
    status: optStr(o, "status") ?? "",
    repo: optStr(o, "repo") ?? "",
    headRef: optStr(o, "head_ref") ?? "",
    updatedMs: timeMs(o["updated_at"]) ?? timeMs(o["created_at"]),
    counts: decodeCounts(o["counts"]),
  };
}

function decodeFinding(v: unknown): CodeReviewFinding {
  const o = asObject(v);
  return {
    id: optStr(o, "finding_id") ?? "",
    file: optStr(o, "file") ?? "",
    startLine: optNum(o, "start_line") ?? 0,
    endLine: optNum(o, "end_line") ?? 0,
    title: optStr(o, "title") ?? "",
    explanation: optStr(o, "explanation") ?? "",
    suggestion: optStr(o, "suggestion") ?? "",
    severity: optStr(o, "severity") ?? "",
    blocking: o["blocking"] === true,
    closed: o["suppressed"] === true || o["state"] === "RESOLVED",
  };
}

/** The list, and whether Kiro had more than marotte read (`partial`). */
interface CodeReviewList {
  rows: CodeReviewSummary[];
  partial: boolean;
}

function decodeList(v: unknown): CodeReviewList {
  const o = asObject(v);
  return { rows: decodeArray(o["reviews"], decodeSummary), partial: o["partial"] === true };
}

function decodeOne(v: unknown): CodeReview {
  const o = asObject(v);
  const iteration = asObject(o["iteration"]);
  const summary = decodeSummary(o["review"]);
  const error = iteration["error"];
  return {
    // The iteration's counts are the shown iteration's; the review row's are the latest's.
    summary: {
      ...summary,
      status: optStr(iteration, "status") ?? summary.status,
      counts: decodeCounts(iteration["counts"]) ?? summary.counts,
    },
    iteration: optNum(iteration, "number") ?? 0,
    iterationBudget: optNum(asObject(o["review"]), "iteration_budget") ?? 0,
    startedMs: timeMs(iteration["started_at"]),
    completedMs: timeMs(iteration["completed_at"]),
    reviewersPlanned: optNum(iteration, "reviewers_planned") ?? 0,
    reviewersSucceeded: optNum(iteration, "reviewers_succeeded") ?? 0,
    errorMessage:
      typeof error === "object" && error !== null ? (optStr(asObject(error), "message") ?? "") : "",
    findings: decodeArray(o["findings"], decodeFinding),
  };
}

async function read<T>(path: string, decode: (v: unknown) => T): Promise<CodeReviewRead<T>> {
  const res = await apiGetTypedOrError(path, decode);
  if (res.ok && res.data !== null) {
    return { kind: "ready", data: res.data };
  }
  if (res.status === 409 && res.code === OFF_CODE) {
    return { kind: "off" };
  }
  return { kind: "failed", message: res.error };
}

/** Every review on the connection, newest first as KAS lists them. */
export function listCodeReviews(): Promise<CodeReviewRead<CodeReviewList>> {
  return read(CODE_REVIEW_API, decodeList);
}

/** One review's latest iteration and its findings. */
export function getCodeReview(id: string): Promise<CodeReviewRead<CodeReview>> {
  return read(`${CODE_REVIEW_API}/${seg(id)}`, decodeOne);
}
