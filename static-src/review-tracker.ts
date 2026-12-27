// The review tracker: the active chat's Kiro reviewer reviews (ChatHeader.code_reviews), one row each above the
// message box under the jobs tracker. A row reads its review from kiro-cli and shows the latest iteration's progress;
// a tap opens its findings, where a finished iteration takes Fix, Accept or Reply per finding and one Send decisions.

import { effect, el, untracked } from "@cplieger/reactive";

import { dismissCodeReview } from "./actions/chat.js";
import { getCodeReview, type CodeReview, type CodeReviewFinding } from "./actions/code-review.js";
import { saidOr } from "./actions/server-sentence.js";
import { BUS_ENGINE_READY, onBus, onSSE } from "./bus.js";
import { sendPromptTo, type SendPromptResult } from "./chat-commands.js";
import { chevronEl } from "./chevron.js";
import { findingNode, reviewCountsWords, reviewStatusWords } from "./code-review-card.js";
import { selectableButton, slideBox } from "./disclosure-row.js";
import { byId, setAttr } from "./dom.js";
import {
  chooseSection,
  forgetSection,
  itemSectionShown,
  openSection,
  sectionChoices,
} from "./holding-accordion.js";
import { iconEl } from "./icon-el.js";
import { ICON_CIRCLE_CHECK_UI, ICON_CIRCLE_X_UI, ICON_CLOSE_UI, ICON_TOOL_SEARCH } from "./icons.js";
import { formatFullStamp } from "./locale-time.js";
import { reconcile } from "./reconcile.js";
import { spinnerEl } from "./spinner.js";
import { watchActiveId, watchSession } from "./store.js";
import { formatElapsed } from "./strings.js";
import { trackerFold } from "./tracker-fold.js";
import { holdUnsaved, recheckUnsaved } from "./unsaved.js";
import type { ChatCodeReview, ReviewChoice, ReviewDecision, RunView } from "./wire/types.gen.js";

/** How often a running review's elapsed time repaints. */
const ELAPSED_TICK_MS = 5_000;

/** KAS's cap on a reply's note, in UTF-16 units as `maxlength` counts them. */
const NOTE_MAX = 1000;

const CHOICES: readonly { readonly choice: ReviewChoice; readonly words: string }[] = [
  { choice: "fix", words: "Fix" },
  { choice: "accept", words: "Accept" },
  { choice: "respond", words: "Reply" },
];

type Read =
  | { readonly kind: "loading" }
  | { readonly kind: "ready"; readonly review: CodeReview }
  | { readonly kind: "off" }
  | { readonly kind: "failed" };

interface Choice {
  choice: ReviewChoice;
  note: string;
}

/** One review's screen state: its last read, the reader's choices by finding id, and a send in flight or answered. */
interface ReviewState {
  read: Read;
  gen: number;
  choices: Map<string, Choice>;
  /** The decisions-sent state an answer set before a header frame shows its entry: the run version it was answered
   *  at, and the iteration it answered. */
  bridge: { version: number; iteration: number } | null;
  /** Whether the last paint showed the decisions-sent state, so its end reads the review again. */
  wasSent: boolean;
  sending: boolean;
  dismissing: boolean;
  message: string;
}

type Look = "spin" | "review" | "done" | "failed" | "muted";

interface RowLook {
  readonly look: Look;
  readonly words: string;
  readonly dismiss: boolean;
}

function section(id: string): `review:${string}` {
  return `review:${id}`;
}

function openFindings(r: CodeReview): readonly CodeReviewFinding[] {
  return r.findings.filter((f) => !f.closed);
}

/** Whether the header's run holds an entry answering `iteration` of review `id`: queued, starting or running. */
function decisionsInRun(run: RunView | undefined, id: string, iteration: number): boolean {
  return (run?.entries ?? []).some((e) => {
    const d = e.row?.review_decisions;
    return d !== undefined && d.review_id === id && d.iteration === iteration;
  });
}

function countsWords(r: CodeReview): string {
  const open = openFindings(r);
  return reviewCountsWords(
    r.summary.counts ?? {
      blocking: open.filter((f) => f.blocking).length,
      active: open.length,
      suppressed: 0,
      resolved: 0,
    },
  );
}

/** The collapsed row's glyph, words and whether it offers Dismiss. */
function rowLook(
  st: ReviewState,
  id: string,
  repo: string,
  sent: boolean,
  now: number,
): RowLook {
  const name = repo === "" ? "Kiro reviewer" : `Kiro reviewer \u00b7 ${repo}`;
  const read = st.read;
  switch (read.kind) {
    case "loading":
      return { look: "spin", words: `${name} \u00b7 reading the review`, dismiss: false };
    case "off":
      return { look: "muted", words: "Kiro reviewer is off", dismiss: true };
    case "failed":
      return { look: "failed", words: `Couldn't read review ${id}`, dismiss: true };
    case "ready":
      break;
    default: {
      const exhaustive: never = read;
      return exhaustive;
    }
  }
  const r = read.review;
  const head = `${name} \u00b7 iteration ${String(r.iteration)} of ${String(r.iterationBudget)}`;
  if (sent) {
    return { look: "spin", words: `${head} \u00b7 decisions sent \u00b7 waiting for the agent`, dismiss: false };
  }
  const open = openFindings(r).length;
  switch (r.summary.status) {
    case "QUEUED":
      return { look: "spin", words: `${head} \u00b7 queued`, dismiss: false };
    case "RUNNING": {
      const from = r.startedMs ?? r.summary.updatedMs;
      const elapsed = from === undefined ? "" : ` \u00b7 ${formatElapsed(Math.max(0, now - from))}`;
      return { look: "spin", words: `${head} \u00b7 running${elapsed}`, dismiss: false };
    }
    case "NEEDS_CONTEXT":
      return { look: "spin", words: `${head} \u00b7 waiting for context`, dismiss: false };
    case "COMPLETED":
    case "PARTIAL": {
      if (open === 0) {
        return { look: "done", words: `${head} \u00b7 no open findings`, dismiss: true };
      }
      const partly = r.summary.status === "PARTIAL" ? " \u00b7 partly done" : "";
      return { look: "review", words: `${head}${partly} \u00b7 ${countsWords(r)}`, dismiss: true };
    }
    case "FAILED":
      return { look: "failed", words: `${head} \u00b7 failed`, dismiss: true };
    default:
      return {
        look: "failed",
        words: `${head} \u00b7 ${reviewStatusWords(r.summary.status)}`,
        dismiss: true,
      };
  }
}

function glyphOf(look: Look): HTMLElement {
  switch (look) {
    case "spin":
      return spinnerEl("spinner-work review-tracker-spinner");
    case "done":
      return el("span", { className: "review-tracker-glyph", "aria-hidden": "true" }, iconEl(ICON_CIRCLE_CHECK_UI));
    case "failed":
      return el("span", { className: "review-tracker-glyph review-tracker-failed", "aria-hidden": "true" }, iconEl(ICON_CIRCLE_X_UI));
    case "review":
    case "muted":
      return el(
        "span",
        {
          className: look === "muted" ? "review-tracker-glyph review-tracker-muted" : "review-tracker-glyph",
          "aria-hidden": "true",
        },
        iconEl(ICON_TOOL_SEARCH),
      );
    default: {
      const exhaustive: never = look;
      return exhaustive;
    }
  }
}

/** Whether the latest iteration takes decisions: finished, read whole, with a budget, and none in flight. */
function offersControls(st: ReviewState, sent: boolean): boolean {
  if (st.read.kind !== "ready" || sent) {
    return false;
  }
  const r = st.read.review;
  return (r.summary.status === "COMPLETED" || r.summary.status === "PARTIAL") && r.iterationBudget >= 1;
}

function chosenCounts(choices: ReadonlyMap<string, Choice>): string {
  const n = (c: ReviewChoice): number => [...choices.values()].filter((v) => v.choice === c).length;
  return `fix ${String(n("fix"))}, accept ${String(n("accept"))}, reply ${String(n("respond"))}`;
}

function sendable(choices: ReadonlyMap<string, Choice>): boolean {
  return (
    choices.size > 0 &&
    [...choices.values()].every((c) => c.choice !== "respond" || c.note.trim() !== "")
  );
}

function where(f: CodeReviewFinding): string {
  return `${f.title} (${f.file}:${String(f.startLine)})`;
}

/** The send's text: the reader's own record of what was decided, which the transcript keeps; KAS replaces it with its
 *  instruction for the model and keeps it as the turn's display text. */
export function decisionsRecord(r: CodeReview, choices: ReadonlyMap<string, Choice>): string {
  const lines = [
    `Review decisions, iteration ${String(r.iteration)} of ${String(r.iterationBudget)}:`,
  ];
  for (const { choice } of CHOICES) {
    for (const f of r.findings) {
      const c = choices.get(f.id);
      if (c?.choice !== choice) {
        continue;
      }
      lines.push(
        choice === "fix"
          ? `Fix: ${where(f)}`
          : choice === "accept"
            ? `Accept: ${where(f)}`
            : `Reply on ${where(f)}: ${c.note.trim()}`,
      );
    }
  }
  return lines.join("\n");
}

function decisionsOf(r: CodeReview, choices: ReadonlyMap<string, Choice>): ReviewDecision[] {
  return r.findings.flatMap((f) => {
    const c = choices.get(f.id);
    if (c === undefined) {
      return [];
    }
    return [
      c.choice === "respond"
        ? { finding_id: f.id, choice: c.choice, note: c.note.trim() }
        : { finding_id: f.id, choice: c.choice },
    ];
  });
}

/** What a refused send says; every outcome but sent and queued keeps the choices. */
function refusalWords(res: Exclude<SendPromptResult, "sent" | "steered" | "queued">): string {
  if (typeof res === "object") {
    return res.words;
  }
  switch (res) {
    case "starting":
    case "full":
      return "The chat is busy; send again in a moment";
    case "gone":
      return "This chat is gone";
    case "closed":
      return "This chat is closed";
    case "failed":
    case "prompt_only":
    case "resent":
      return "The decisions could not be sent";
    default: {
      const exhaustive: never = res;
      return exhaustive;
    }
  }
}

/** Mounts the tracker on `#review-tracker`, its header and its list; call once at boot. */
export function mountReviewTracker(): void {
  const tracker = byId<HTMLElement>("review-tracker");
  const list = byId<HTMLUListElement>("review-tracker-list");
  const states = new Map<string, ReviewState>();

  let shownChat = "";
  let shownReviews: readonly ChatCodeReview[] = [];
  let shownRun: RunView | undefined;
  /** The review whose findings the last paint showed, "" for none. */
  let openReview = "";

  const stateOf = (id: string): ReviewState => {
    let st = states.get(id);
    if (st === undefined) {
      st = {
        read: { kind: "loading" },
        gen: 0,
        choices: new Map(),
        bridge: null,
        wasSent: false,
        sending: false,
        dismissing: false,
        message: "",
      };
      states.set(id, st);
    }
    return st;
  };

  const latestIteration = (st: ReviewState): number =>
    st.read.kind === "ready" ? st.read.review.iteration : 0;

  const isSent = (id: string, st: ReviewState): boolean => {
    const iteration = latestIteration(st);
    if (iteration === 0) {
      return false;
    }
    if (st.bridge !== null && st.bridge.iteration === iteration) {
      return true;
    }
    return decisionsInRun(shownRun, id, iteration);
  };

  holdUnsaved("a reply to a Kiro reviewer finding", () =>
    [...states.values()].some((st) => [...st.choices.values()].some((c) => c.note.trim() !== "")),
  );

  itemSectionShown("review:", (key) =>
    (watchSession(watchActiveId())?.code_reviews ?? []).some((r) => section(r.review_id) === key),
  );
  const fold = trackerFold({
    list,
    header: byId<HTMLElement>("review-tracker-fold"),
    glyph: el("span", { className: "review-tracker-glyph", "aria-hidden": "true" }, iconEl(ICON_TOOL_SEARCH)),
    count: () => (watchSession(watchActiveId())?.code_reviews ?? []).length,
    section: "reviews",
    holds: (open) => shownReviews.some((r) => section(r.review_id) === open),
    repaint: () => {
      paint();
    },
  });

  const read = (id: string): void => {
    const st = stateOf(id);
    st.gen += 1;
    const gen = st.gen;
    void getCodeReview(id).then((res) => {
      if (st.gen !== gen || states.get(id) !== st) {
        return;
      }
      st.read =
        res.kind === "ready"
          ? { kind: "ready", review: res.data }
          : res.kind === "off"
            ? { kind: "off" }
            : { kind: "failed" };
      if (res.kind === "ready") {
        const open = new Set(openFindings(res.data).map((f) => f.id));
        for (const fid of st.choices.keys()) {
          if (!open.has(fid)) {
            st.choices.delete(fid);
          }
        }
        recheckUnsaved();
      }
      st.message = "";
      paint();
    });
  };

  const send = (id: string): void => {
    const st = stateOf(id);
    if (st.read.kind !== "ready" || !sendable(st.choices) || st.sending) {
      return;
    }
    const review = st.read.review;
    const chat = shownChat;
    const chosen = new Map(st.choices);
    st.sending = true;
    st.message = "";
    paint();
    void sendPromptTo(chat, decisionsRecord(review, chosen), {
      reviewDecisions: {
        review_id: id,
        iteration: review.iteration,
        iteration_budget: review.iterationBudget,
        decisions: decisionsOf(review, chosen),
      },
    }).then((res) => {
      st.sending = false;
      if (res === "sent" || res === "steered" || res === "queued") {
        for (const fid of chosen.keys()) {
          st.choices.delete(fid);
        }
        st.bridge = { version: untracked(() => watchSession(chat)?.run?.version) ?? 0, iteration: review.iteration };
        recheckUnsaved();
      } else {
        st.message = refusalWords(res);
      }
      paint();
    });
  };

  const dismiss = (id: string): void => {
    const st = stateOf(id);
    st.dismissing = true;
    st.message = "";
    paint();
    void dismissCodeReview.dispatch({ chatID: shownChat, reviewID: id }).outcome.then((o) => {
      st.dismissing = false;
      if (o.status === "error") {
        st.message = saidOr(o.error, "Could not dismiss the review");
      }
      paint();
    });
  };

  const buildRow = (id: string): HTMLElement => {
    const toggle = selectableButton("div", "review-tracker-open", () => {
      const key = section(id);
      chooseSection(untracked(openSection) === key ? "reviews" : key);
    });
    toggle.append(
      el("span", { className: "review-tracker-chev", "aria-hidden": "true" }, chevronEl()),
      el("span", { className: "review-tracker-mark" }),
      el("span", { className: "review-tracker-words" }),
    );
    const close = el(
      "button",
      { type: "button", className: "icon-btn run-bar-all review-tracker-dismiss" },
      iconEl(ICON_CLOSE_UI),
    ) as HTMLButtonElement;
    setAttr(close, "aria-label", "Dismiss this review");
    setAttr(close, "data-tooltip", "Dismiss this review");
    close.addEventListener("click", () => {
      dismiss(id);
    });
    const body = el("div", { className: "review-tracker-body", hidden: true });
    const note = el("span", { className: "review-tracker-note", role: "status", hidden: true });
    return el(
      "li",
      { className: "review-tracker-row", "data-review-id": id },
      toggle,
      close,
      note,
      body,
    );
  };

  /** The open review's findings and controls, rebuilt when its read, choices or sent state change. */
  const buildBody = (id: string, repo: string, st: ReviewState, sent: boolean): HTMLElement[] => {
    if (st.read.kind === "off") {
      return [el("p", { className: "code-review-status" }, "Kiro reviewer is off, so this review cannot be read.")];
    }
    if (st.read.kind !== "ready") {
      return [
        el(
          "p",
          { className: "code-review-status" },
          st.read.kind === "loading" ? "Reading the review\u2026" : `Couldn't read review ${id}.`,
        ),
      ];
    }
    const r = st.read.review;
    const status = [
      `Iteration ${String(r.iteration)} of ${String(r.iterationBudget)}`,
      reviewStatusWords(r.summary.status),
    ];
    if (r.summary.counts !== null) {
      status.push(reviewCountsWords(r.summary.counts));
    }
    const facts: string[] = [];
    if (r.startedMs !== undefined) {
      facts.push(`Started ${formatFullStamp(r.startedMs)}`);
    }
    if (r.completedMs !== undefined) {
      facts.push(`finished ${formatFullStamp(r.completedMs)}`);
    }
    if (r.summary.status === "PARTIAL" && r.reviewersPlanned > 0) {
      facts.push(`${String(r.reviewersSucceeded)} of ${String(r.reviewersPlanned)} reviewers finished`);
    }
    const controls = offersControls(st, sent);
    const findings = openFindings(r).map((f) => {
      const node = findingNode(repo, f);
      if (controls) {
        node.append(choiceGroup(id, st, f));
      }
      return node;
    });
    const out: HTMLElement[] = [
      el("p", { className: "code-review-status" }, status.join(" \u00b7 ")),
    ];
    if (facts.length > 0) {
      out.push(el("p", { className: "code-review-text" }, facts.join(", ")));
    }
    if (r.summary.status === "FAILED" && r.errorMessage !== "") {
      out.push(el("p", { className: "code-review-text" }, r.errorMessage));
    }
    if (findings.length > 0) {
      out.push(el("ul", { className: "code-review-findings" }, ...findings));
    }
    if (controls && findings.length > 0) {
      const btn = el(
        "button",
        { type: "button", className: "btn review-tracker-send" },
        "Send decisions",
      ) as HTMLButtonElement;
      btn.addEventListener("click", () => {
        send(id);
      });
      out.push(
        el(
          "div",
          { className: "review-tracker-footer" },
          btn,
          el("span", { className: "review-tracker-message", role: "status" }),
        ),
      );
    }
    return out;
  };

  const paintFooter = (li: HTMLElement, st: ReviewState): void => {
    const btn = li.querySelector<HTMLButtonElement>(".review-tracker-send");
    if (btn !== null) {
      btn.disabled = st.sending || !sendable(st.choices);
      setAttr(btn, "data-tooltip", `Send ${chosenCounts(st.choices)}`);
    }
    const message = li.querySelector<HTMLElement>(".review-tracker-message");
    if (message !== null) {
      message.textContent = st.message;
    }
  };

  const choiceGroup = (id: string, st: ReviewState, f: CodeReviewFinding): HTMLElement => {
    const current = st.choices.get(f.id);
    const buttons = CHOICES.map(({ choice, words }) => {
      const b = el(
        "button",
        { type: "button", className: "review-choice", "data-choice": choice },
        words,
      ) as HTMLButtonElement;
      setAttr(b, "aria-pressed", String(current?.choice === choice));
      b.addEventListener("click", () => {
        if (st.choices.get(f.id)?.choice === choice) {
          st.choices.delete(f.id);
        } else {
          st.choices.set(f.id, { choice, note: st.choices.get(f.id)?.note ?? "" });
        }
        recheckUnsaved();
        rebuildBody(id);
      });
      return b;
    });
    const group = el(
      "div",
      { className: "review-choices", role: "group", "aria-label": `Decision on ${f.title}` },
      ...buttons,
    );
    if (current?.choice !== "respond") {
      return group;
    }
    const note = el("textarea", {
      className: "review-note",
      maxLength: NOTE_MAX,
      placeholder: "What should the agent do with this finding?",
      "aria-label": `Reply on ${f.title}`,
    }) as HTMLTextAreaElement;
    note.value = current.note;
    note.addEventListener("input", () => {
      const c = st.choices.get(f.id);
      if (c !== undefined) {
        c.note = note.value;
      }
      const li = list.querySelector<HTMLElement>(`:scope > [data-review-id="${CSS.escape(id)}"]`);
      if (li !== null) {
        paintFooter(li, st);
      }
    });
    return el("div", { className: "review-choice-wrap" }, group, note);
  };

  /** The body's last build key per review, so a tick or an unrelated repaint keeps a focused note. */
  const built = new Map<string, string>();
  const rebuildBody = (id: string): void => {
    built.delete(id);
    paint();
  };

  const paintRow = (li: HTMLElement, r: ChatCodeReview, open: string, now: number): void => {
    const st = stateOf(r.review_id);
    const sent = isSent(r.review_id, st);
    if (st.wasSent && !sent) {
      st.wasSent = false;
      read(r.review_id);
    }
    st.wasSent = sent;
    const look = rowLook(st, r.review_id, r.repo ?? "", sent, now);
    const toggle = li.querySelector<HTMLElement>(".review-tracker-open");
    const mark = li.querySelector<HTMLElement>(".review-tracker-mark");
    const words = li.querySelector<HTMLElement>(".review-tracker-words");
    const close = li.querySelector<HTMLButtonElement>(".review-tracker-dismiss");
    const body = li.querySelector<HTMLElement>(".review-tracker-body");
    if (toggle === null || mark === null || words === null || close === null || body === null) {
      return;
    }
    if (mark.dataset["look"] !== look.look) {
      mark.dataset["look"] = look.look;
      mark.replaceChildren(glyphOf(look.look));
    }
    words.textContent = look.words;
    const expanded = open === section(r.review_id);
    setAttr(toggle, "aria-expanded", String(expanded));
    setAttr(toggle, "aria-label", look.words);
    setAttr(toggle, "data-tooltip", look.words);
    close.hidden = !look.dismiss;
    close.disabled = st.dismissing;
    if (expanded) {
      const key = JSON.stringify([
        st.read.kind === "ready" ? st.read.review : st.read.kind,
        [...st.choices.entries()].map(([fid, c]) => [fid, c.choice]),
        sent,
        r.repo ?? "",
      ]);
      if (built.get(r.review_id) !== key) {
        built.set(r.review_id, key);
        body.replaceChildren(...buildBody(r.review_id, r.repo ?? "", st, sent));
      }
      paintFooter(li, st);
    } else {
      built.delete(r.review_id);
    }
    const note = li.querySelector<HTMLElement>(".review-tracker-note");
    if (note !== null) {
      const inFooter = expanded && body.querySelector(".review-tracker-message") !== null;
      note.textContent = inFooter ? "" : st.message;
      note.hidden = inFooter || st.message === "";
    }
  };

  let choices = sectionChoices();
  const paint = (): void => {
    const now = Date.now();
    const open = untracked(openSection);
    tracker.hidden = shownReviews.length === 0;
    const before = list.childElementCount;
    reconcile(list, shownReviews, {
      key: (r) => r.review_id,
      mount: (r) => {
        const li = buildRow(r.review_id);
        paintRow(li, r, open, now);
        return li;
      },
      update: (li, r) => {
        paintRow(li, r, open, now);
      },
    });
    fold.paint(
      shownReviews.length,
      `${String(shownReviews.length)} Kiro reviewer reviews`,
      list.childElementCount !== before,
    );
    const chose = untracked(sectionChoices) !== choices;
    choices = untracked(sectionChoices);
    let shown = "";
    for (const li of list.querySelectorAll<HTMLElement>(":scope > .review-tracker-row")) {
      const body = li.querySelector<HTMLElement>(".review-tracker-body");
      const id = li.dataset["reviewId"] ?? "";
      const want = open === section(id);
      if (body !== null && body.hidden === want) {
        slideBox(
          body,
          want,
          (o) => {
            body.hidden = !o;
          },
          chose ? (want ? { fade: true } : { fade: true, closedHeight: 0 }) : { motion: false },
        );
      }
      if (want) {
        shown = id;
      }
    }
    openReview = shown;
  };

  effect(() => {
    const chat = watchActiveId();
    const session = watchSession(chat);
    const reviews = session?.code_reviews ?? [];
    // The open review was dismissed or capped out under the reader: the list stays the open section while it shows.
    if (chat === shownChat && openReview !== "" && !reviews.some((r) => r.review_id === openReview)) {
      openReview = "";
      untracked(() => {
        if (reviews.length > 0) {
          chooseSection("reviews");
        } else {
          forgetSection();
        }
      });
    }
    const switched = chat !== shownChat;
    shownChat = chat;
    shownReviews = reviews;
    shownRun = session?.run;
    void openSection();
    for (const id of [...states.keys()]) {
      if (!reviews.some((r) => r.review_id === id)) {
        states.delete(id);
        built.delete(id);
      }
    }
    for (const st of states.values()) {
      if (st.bridge !== null && (shownRun?.version ?? 0) > st.bridge.version) {
        st.bridge = null;
      }
    }
    untracked(() => {
      for (const r of reviews) {
        if (switched || !states.has(r.review_id)) {
          if (switched) {
            states.delete(r.review_id);
            built.delete(r.review_id);
          }
          read(r.review_id);
        }
      }
      recheckUnsaved();
      paint();
    });
  });

  window.setInterval(() => {
    if ([...states.values()].some((st) => st.read.kind === "ready" && st.read.review.summary.status === "RUNNING")) {
      paint();
    }
  }, ELAPSED_TICK_MS);

  onSSE("code_review_changed", (_chat, p) => {
    if (shownReviews.some((r) => r.review_id === p.review_id)) {
      read(p.review_id);
    }
  });
  onBus(BUS_ENGINE_READY, () => {
    for (const r of shownReviews) {
      const st = states.get(r.review_id);
      if (st?.read.kind === "failed" || st?.read.kind === "off") {
        read(r.review_id);
      }
    }
  });
}
