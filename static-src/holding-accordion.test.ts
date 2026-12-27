// The holding area as one accordion: opening a section (the runs, a job's output, the waiting messages) shuts the
// one open before it, every shut section keeps its header line, and the choice is this device's.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effect, untracked } from "@cplieger/reactive";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { chooseSection, openSection, sectionOpen } from "./holding-accordion.js";
import { applyJobUpdate, runningJobs } from "./job-state.js";
import { mountJobsTracker } from "./jobs-tracker.js";
import { mountReviewTracker } from "./review-tracker.js";
import { LS_UI_STATE_KEY } from "./ls-keys.js";
import { setActive } from "./store.js";
import { trackerFold } from "./tracker-fold.js";
import type { BackgroundJobPayload } from "./wire/types.gen.js";

function job(id: string): BackgroundJobPayload {
  return {
    id,
    kind: "shell",
    description: `sleep ${id}`,
    status: "running",
    started_at: new Date().toISOString(),
  };
}

async function settle(): Promise<void> {
  await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
  for (const a of document.getAnimations()) {
    if (Number.isFinite(a.effect?.getComputedTiming().endTime)) {
      a.finish();
    }
  }
}

describe("the holding area's accordion", () => {
  let style: HTMLStyleElement | null = null;
  const stops: (() => void)[] = [];

  beforeEach(() => {
    localStorage.removeItem(LS_UI_STATE_KEY);
    document.body.innerHTML =
      `<div id="holding-area" class="holding-area">` +
      `<div class="tracker-host"><div id="runs-fold" class="tracker-fold" hidden></div>` +
      `<ul id="runs" class="run-bar"><li>run one</li><li>run two</li></ul></div>` +
      `<div id="jobs-tracker" class="tracker-host" hidden>` +
      `<div id="jobs-tracker-fold" class="tracker-fold" hidden></div>` +
      `<ul id="jobs-tracker-list" class="jobs-tracker-list"></ul></div>` +
      `<div id="review-tracker" class="tracker-host" hidden>` +
      `<div id="review-tracker-fold" class="tracker-fold" hidden></div>` +
      `<ul id="review-tracker-list" class="review-tracker-list"></ul></div></div>`;
    style = mountAppCSS();
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = new URL(input instanceof Request ? input.url : String(input), location.href);
        return Promise.resolve(
          url.pathname === "/api/jobs"
            ? Response.json({ jobs: [] })
            : Response.json({ status: "running", lines: ["out"] }),
        );
      }),
    );
    runningJobs.value = new Map();
    setActive("c1");
  });

  afterEach(() => {
    for (const stop of stops.splice(0)) {
      stop();
    }
    vi.unstubAllGlobals();
    runningJobs.value = new Map();
    document.body.innerHTML = "";
    style?.remove();
    style = null;
    localStorage.removeItem(LS_UI_STATE_KEY);
  });

  /** Two runs under a fold row, as the run bar paints them, and the jobs tracker with one job. */
  function mountArea(): { runsToggle: HTMLElement; runs: HTMLElement; jobRow: HTMLElement } {
    const runs = document.getElementById("runs")!;
    const header = document.getElementById("runs-fold")!;
    const fold = trackerFold({
      list: runs,
      header,
      glyph: document.createElement("span"),
      count: () => 2,
      section: "runs",
      repaint: () => {
        fold.paint(2, "2 workflows running", false);
      },
    });
    fold.paint(2, "2 workflows running", false);
    mountJobsTracker();
    mountReviewTracker();
    applyJobUpdate("c1", job("7"));
    // The run bar repaints on every choice, as its render effect does.
    stops.push(
      effect(() => {
        openSection();
        untracked(() => {
          fold.paint(2, "2 workflows running", false);
        });
      }),
    );
    return {
      runsToggle: fold.toggle()!,
      runs,
      jobRow: document.querySelector<HTMLElement>(".jobs-tracker-open")!,
    };
  }

  it("shuts the runs when a job's output opens, and the output when the runs open", async () => {
    const { runsToggle, runs, jobRow } = mountArea();
    expect(runsToggle.getAttribute("aria-expanded")).toBe("true");

    jobRow.click();
    await settle();

    expect(jobRow.getAttribute("aria-expanded")).toBe("true");
    expect(runsToggle.getAttribute("aria-expanded")).toBe("false");
    expect(runs.hasAttribute("data-folded")).toBe(true);
    expect(runsToggle.checkVisibility()).toBe(true);
    expect(runsToggle.textContent).toContain("2 workflows running");

    runsToggle.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settle();

    expect(runsToggle.getAttribute("aria-expanded")).toBe("true");
    expect(runs.hasAttribute("data-folded")).toBe(false);
    expect(jobRow.getAttribute("aria-expanded")).toBe("false");
    expect(document.querySelector<HTMLElement>(".jobs-tracker-output")?.hidden).toBe(true);
    expect(jobRow.checkVisibility()).toBe(true);
    expect(jobRow.textContent).toContain("sleep 7");
    expect(JSON.parse(localStorage.getItem(LS_UI_STATE_KEY) ?? "{}")).toEqual({
      hold_open: "runs",
    });
  });

  it("shuts the runs and the output when the waiting messages open", async () => {
    const { runsToggle, jobRow } = mountArea();
    jobRow.click();
    await settle();

    chooseSection("steer");
    await settle();

    expect(sectionOpen("steer")).toBe(true);
    expect(jobRow.getAttribute("aria-expanded")).toBe("false");
    expect(runsToggle.getAttribute("aria-expanded")).toBe("false");
    expect([runsToggle, jobRow].every((h) => h.checkVisibility())).toBe(true);
  });

  it("leaves another chat's runs to their default while a job's output is open, and opens it again back", async () => {
    const { runsToggle, runs, jobRow } = mountArea();
    jobRow.click();
    await settle();

    setActive("c2");
    await settle();

    expect(runsToggle.getAttribute("aria-expanded")).toBe("true");
    expect(runs.hasAttribute("data-folded")).toBe(false);

    setActive("c1");
    await settle();

    expect(document.querySelector(".jobs-tracker-open")?.getAttribute("aria-expanded")).toBe(
      "true",
    );
    expect(runsToggle.getAttribute("aria-expanded")).toBe("false");
  });

  it("opens the runs again when the chat's last job ends with its output open", async () => {
    const { runsToggle, runs, jobRow } = mountArea();
    jobRow.click();
    await settle();
    expect(runsToggle.getAttribute("aria-expanded")).toBe("false");

    applyJobUpdate("c1", { ...job("7"), status: "completed" });
    await settle();

    expect(runsToggle.getAttribute("aria-expanded")).toBe("true");
    expect(runs.hasAttribute("data-folded")).toBe(false);
    expect(JSON.parse(localStorage.getItem(LS_UI_STATE_KEY) ?? "{}")).toEqual({});
  });

  // A review dismissed or another chat's leaves its stored section in place for its return, and the defaults decide.
  it("lets the defaults decide while a stored review's findings are not on screen", async () => {
    const { runsToggle } = mountArea();
    chooseSection("review:rev-0123456789abcdef01234567");
    await settle();

    expect(openSection()).toBe("runs");
    expect(runsToggle.getAttribute("aria-expanded")).toBe("true");
    expect(JSON.parse(localStorage.getItem(LS_UI_STATE_KEY) ?? "{}")).toEqual({
      hold_open: "review:rev-0123456789abcdef01234567",
    });
  });

  it("opens nothing once the reader shut the open section", async () => {
    mountArea();
    chooseSection("");
    await settle();
    expect(openSection()).toBe("");
    expect(document.getElementById("runs")?.hasAttribute("data-folded")).toBe(true);
  });
});
