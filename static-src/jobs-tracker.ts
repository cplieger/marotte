// The jobs tracker: the active chat's running background jobs, one compact row each above the message box under the
// run bar's fold, hidden while the chat runs none. A row opens the job's output under it, a section of the holding
// area's accordion that follows kiro-cli's log while open; Stop ends the job.

import { effect, el, untracked } from "@cplieger/reactive";
import { saidOr } from "./actions/server-sentence.js";

import { apiAction } from "./actions/index.js";
import { apiGetTypedOrError, CancellableSlot, apiGetTyped } from "./api-client.js";
import { BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import { chevronEl } from "./chevron.js";
import { selectableButton, slideBox } from "./disclosure-row.js";
import { byId, setAttr, setText } from "./dom.js";
import {
  chooseSection,
  forgetSection,
  jobSectionShown,
  openSection,
  sectionChoices,
  type HoldSection,
} from "./holding-accordion.js";
import { iconEl } from "./icon-el.js";
import { ICON_CANCEL, ICON_PAUSE, ICON_RESUME } from "./icons.js";
import { applyJobUpdate, beginJobsRead, runningJobs } from "./job-state.js";
import { reconcile } from "./reconcile.js";
import { spinnerEl } from "./spinner.js";
import { watchActiveId } from "./store.js";
import { formatElapsed } from "./strings.js";
import { trackerFold } from "./tracker-fold.js";
import {
  decodeBackgroundJobOutput,
  decodeBackgroundJobStop,
  decodeBackgroundJobsView,
} from "./wire/decoders.gen.js";
import type {
  BackgroundJobOutput,
  BackgroundJobPayload,
  BackgroundJobStop,
} from "./wire/types.gen.js";
import { isSegment, seg } from "./path-segment.js";

/** The lines an open output reads, the most kiro-cli serves. */
const OUTPUT_LINES = 1000;

/** How often the elapsed times repaint; the text changes, nothing moves. */
const ELAPSED_TICK_MS = 5_000;

/** The pause between an open output's reads, each sent once the last one answered. */
const FOLLOW_MS = 1_000;

const UNREAD = "kiro-cli did not read the job's output.";

const UNCONFIRMED =
  "The end is not confirmed, part of it may still be running. Press Stop to try again.";

const stopJob = apiAction<{ chatID: string; jobID: string }, BackgroundJobStop>({
  name: "jobs.stop",
  effect: "write",
  request: ({ chatID, jobID }) => ({ method: "POST", path: jobPath(chatID, jobID, "cancel") }),
  decode: decodeBackgroundJobStop,
  error: false,
});

/** A row's transient state: Stop sent and not yet answered by the job's end, or a message to show. */
interface RowState {
  stopping: boolean;
  message: string;
}

function outputSection(jobID: string): HoldSection {
  return `job:${jobID}`;
}

function jobWords(job: BackgroundJobPayload): string {
  return job.description === "" ? `Job ${job.id}` : job.description;
}

function jobElapsed(job: BackgroundJobPayload, now: number): string {
  const started = Date.parse(job.started_at ?? "");
  return Number.isFinite(started) ? formatElapsed(Math.max(0, now - started)) : "";
}

function jobPath(chatID: string, jobID: string, verb: string): string {
  return `/api/chats/${seg(chatID)}/jobs/${seg(jobID)}/${verb}`;
}

/** Mounts the tracker on `#jobs-tracker`, its header and its list; call once at boot. */
export function mountJobsTracker(): void {
  const tracker = byId<HTMLElement>("jobs-tracker");
  const list = byId<HTMLUListElement>("jobs-tracker-list");
  const states = new Map<string, RowState>();
  const output = createOutput();

  const stateOf = (jobID: string): RowState => {
    let st = states.get(jobID);
    if (st === undefined) {
      st = { stopping: false, message: "" };
      states.set(jobID, st);
    }
    return st;
  };

  let shownChat = "";
  let shownJobs: readonly BackgroundJobPayload[] = [];
  /** The job whose output the last paint showed, "" for none. */
  let openJob = "";
  jobSectionShown((key) =>
    (runningJobs.value.get(watchActiveId()) ?? []).some((j) => outputSection(j.id) === key),
  );
  const fold = trackerFold({
    list,
    header: byId<HTMLElement>("jobs-tracker-fold"),
    glyph: el("span", {
      className: "tab-status-dot",
      "data-status": "background",
      "aria-hidden": "true",
    }),
    count: () => (runningJobs.value.get(watchActiveId()) ?? []).length,
    section: "jobs",
    holds: (open) => shownJobs.some((j) => outputSection(j.id) === open),
    repaint: () => {
      paint();
    },
  });
  let choices = sectionChoices();
  const paint = (): void => {
    const now = Date.now();
    const count = shownJobs.length;
    const open = untracked(openSection);
    tracker.hidden = count === 0;
    const before = list.childElementCount;
    reconcile(list, shownJobs, {
      key: (job) => job.id,
      mount: (job) => {
        const li = buildRow(job);
        paintRow(li, job, stateOf(job.id), now, open);
        return li;
      },
      update: (li, job) => {
        paintRow(li, job, stateOf(job.id), now, open);
      },
    });
    fold.paint(
      count,
      `${String(count)} background jobs running`,
      list.childElementCount !== before,
    );
    const chose = untracked(sectionChoices) !== choices;
    choices = untracked(sectionChoices);
    const job = shownJobs.find((j) => outputSection(j.id) === open);
    const li =
      job === undefined
        ? null
        : list.querySelector<HTMLElement>(`:scope > [data-job-id="${CSS.escape(job.id)}"]`);
    if (job === undefined || li === null) {
      openJob = "";
      output.hide(chose);
    } else {
      openJob = job.id;
      output.show(shownChat, job, li, chose);
    }
  };

  const buildRow = (job: BackgroundJobPayload): HTMLElement => {
    const toggle = selectableButton("div", "jobs-tracker-open", () => {
      const key = outputSection(job.id);
      chooseSection(untracked(openSection) === key ? "jobs" : key);
    });
    toggle.append(
      el("span", { className: "jobs-tracker-chev", "aria-hidden": "true" }, chevronEl()),
      spinnerEl("spinner-work jobs-tracker-spinner"),
      el("span", { className: "jobs-tracker-desc" }),
      el("span", { className: "jobs-tracker-elapsed" }),
    );
    const message = el("span", { className: "jobs-tracker-message", role: "status" });
    const stop = el(
      "button",
      { type: "button", className: "icon-btn run-bar-all jobs-tracker-stop" },
      iconEl(ICON_CANCEL),
    ) as HTMLButtonElement;
    stop.addEventListener("click", () => {
      const st = stateOf(job.id);
      st.stopping = true;
      st.message = "";
      paint();
      void stopJob.dispatch({ chatID: shownChat, jobID: job.id }).outcome.then((o) => {
        if (o.status === "error") {
          st.message = saidOr(o.error, "Could not stop the job");
        } else if (o.status === "success" && o.value.unconfirmed) {
          st.message = UNCONFIRMED;
        } else {
          return;
        }
        st.stopping = false;
        paint();
      });
    });
    return el(
      "li",
      { className: "jobs-tracker-row", "data-job-id": job.id },
      toggle,
      stop,
      message,
    );
  };

  effect(() => {
    const chat = watchActiveId();
    const jobs = runningJobs.value.get(chat) ?? [];
    // The open output's job ended under the reader: the list it lay in stays the open section, and with no jobs left
    // the defaults decide, since the reader closed nothing.
    if (chat === shownChat && openJob !== "" && !jobs.some((j) => j.id === openJob)) {
      openJob = "";
      untracked(() => {
        if (jobs.length > 0) {
          chooseSection("jobs");
        } else {
          forgetSection();
        }
      });
    }
    shownChat = chat;
    shownJobs = jobs;
    void openSection();
    for (const id of states.keys()) {
      if (!shownJobs.some((j) => j.id === id)) {
        states.delete(id);
      }
    }
    untracked(paint);
  });
  window.setInterval(() => {
    if (shownJobs.length > 0) {
      paint();
    }
  }, ELAPSED_TICK_MS);

  onSSE("job_update", (chatID, job) => {
    if (chatID !== "") {
      applyJobUpdate(chatID, job);
    }
  });
  const read = (signal?: AbortSignal): void => {
    const finish = beginJobsRead();
    void apiGetTyped("/api/jobs", decodeBackgroundJobsView, signal).then((v) => {
      finish(v?.jobs ?? null);
    });
  };
  onBus(BUS_RECONCILE, ({ signal }) => {
    read(signal);
  });
  read();
}

function paintRow(
  li: HTMLElement,
  job: BackgroundJobPayload,
  st: RowState,
  now: number,
  open: string,
): void {
  const toggle = li.querySelector<HTMLElement>(".jobs-tracker-open");
  const desc = li.querySelector<HTMLElement>(".jobs-tracker-desc");
  const elapsed = li.querySelector<HTMLElement>(".jobs-tracker-elapsed");
  const message = li.querySelector<HTMLElement>(".jobs-tracker-message");
  const stop = li.querySelector<HTMLButtonElement>(".jobs-tracker-stop");
  if (toggle === null || desc === null || elapsed === null || message === null || stop === null) {
    return;
  }
  const what = jobWords(job);
  desc.textContent = what;
  elapsed.textContent = st.stopping ? "Stopping" : jobElapsed(job, now);
  message.textContent = st.message;
  message.hidden = st.message === "";
  const expanded = open === outputSection(job.id);
  setAttr(toggle, "aria-expanded", String(expanded));
  setAttr(toggle, "aria-controls", expanded ? OUTPUT_ID : null);
  setAttr(toggle, "aria-label", `Output of ${what}`);
  setAttr(toggle, "data-tooltip", what);
  stop.disabled = st.stopping;
  setAttr(stop, "aria-label", `Stop ${what}`);
  setAttr(stop, "data-tooltip", `Stop ${what}`);
}

const OUTPUT_ID = "jobs-tracker-output";

interface OutputView {
  /** Shows `job`'s output under its row `li`, following its log; `slide` glides it open. */
  show(chatID: string, job: BackgroundJobPayload, li: HTMLElement, slide: boolean): void;
  /** Closes the output and stops reading; `slide` glides it shut. */
  hide(slide: boolean): void;
}

/**
 * The open job's output: its log's last lines as machine text, read again `FOLLOW_MS` after each answer while open
 * and not paused. It keeps the newest line in view until the reader scrolls up, and again once they scroll back to
 * the end. The well is no live region: a screen reader reads it when asked, never line by line.
 */
function createOutput(): OutputView {
  const well = el("pre", {
    className: "jobs-tracker-well",
    role: "region",
    tabIndex: 0,
    hidden: true,
  });
  const note = el("p", { className: "jobs-tracker-note", role: "status", hidden: true });
  const pause = el("button", {
    type: "button",
    className: "icon-btn run-bar-all jobs-tracker-pause",
  }) as HTMLButtonElement;
  const panel = el(
    "div",
    { className: "jobs-tracker-output", id: OUTPUT_ID, hidden: true },
    well,
    note,
    pause,
  );

  let chatID = "";
  let jobID = "";
  /** What an output with no lines says. */
  let empty = "";
  let active = false;
  let paused = false;
  let following = true;
  let shown = "";
  let timer = 0;
  /** A read skipped while the page was hidden, sent once it shows. */
  let deferred = false;
  const reads = new CancellableSlot();

  const say = (text: string): void => {
    setText(note, text);
    note.hidden = text === "";
  };
  const paintPause = (): void => {
    const label = paused ? "Resume the output" : "Pause the output";
    pause.replaceChildren(iconEl(paused ? ICON_RESUME : ICON_PAUSE));
    pause.setAttribute("aria-label", label);
    pause.dataset["tooltip"] = label;
  };
  const paintLines = (out: BackgroundJobOutput): void => {
    const text = out.lines.join("\n");
    well.hidden = out.lines.length === 0;
    if (text !== shown) {
      shown = text;
      well.textContent = text;
    }
    const notes: string[] = [];
    if (out.gap === true) {
      notes.push("Some lines could not be read whole and were left out.");
    } else if (out.lines.length === 0) {
      notes.push(empty);
    }
    if (out.cut === true) {
      notes.push("Only the end of the log shows.");
      if (out.log_file !== undefined && out.log_file !== "") {
        notes.push(`Full log: ${out.log_file}`);
      }
    }
    say(notes.join(" "));
    if (following) {
      well.scrollTop = well.scrollHeight;
    }
  };
  const stopReading = (): void => {
    window.clearTimeout(timer);
    timer = 0;
    deferred = false;
    reads.abort();
  };
  const read = (): void => {
    timer = 0;
    if (paused || !active) {
      return;
    }
    if (document.hidden) {
      deferred = true;
      return;
    }
    if (!isSegment(chatID) || !isSegment(jobID)) {
      say(UNREAD);
      return;
    }
    const abort = reads.start();
    const path = `${jobPath(chatID, jobID, "output")}?lines=${String(OUTPUT_LINES)}`;
    void apiGetTypedOrError(path, decodeBackgroundJobOutput, abort).then((r) => {
      if (abort.aborted) {
        return;
      }
      if (!r.ok || r.data === null) {
        say(r.error === "" ? UNREAD : r.error);
        // A 4xx is kiro-cli's or marotte's refusal for this job, which the next read would repeat.
        if (r.status >= 400 && r.status < 500) {
          return;
        }
      } else {
        paintLines(r.data);
      }
      timer = window.setTimeout(read, FOLLOW_MS);
    });
  };

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden && deferred) {
      deferred = false;
      read();
    }
  });
  well.addEventListener("scroll", () => {
    following = well.scrollTop + well.clientHeight >= well.scrollHeight - 2;
  });
  pause.addEventListener("click", () => {
    paused = !paused;
    paintPause();
    if (paused) {
      stopReading();
    } else {
      following = true;
      read();
    }
  });
  const apply = (open: boolean): void => {
    panel.hidden = !open;
  };

  return {
    show(chat, job, li, slide) {
      if (panel.parentElement !== li) {
        li.append(panel);
      }
      well.setAttribute("aria-label", `Output of ${jobWords(job)}`);
      if (active && chat === chatID && job.id === jobID) {
        return;
      }
      stopReading();
      active = true;
      chatID = chat;
      jobID = job.id;
      // kiro-cli's kind for a tool server's call, whose output goes to no log.
      empty = job.kind === "tool" ? "This job writes no log" : "No output yet";
      paused = false;
      following = true;
      shown = "";
      well.textContent = "";
      well.hidden = true;
      say("");
      paintPause();
      slideBox(panel, true, apply, slide ? { fade: true } : { motion: false });
      read();
    },
    hide(slide) {
      if (!active) {
        return;
      }
      stopReading();
      active = false;
      chatID = "";
      jobID = "";
      slideBox(panel, false, apply, slide ? { fade: true, closedHeight: 0 } : { motion: false });
    },
  };
}
