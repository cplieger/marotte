// The jobs tracker: the active chat's running jobs as compact rows under the run tracker's fold, Stop and its
// refusal, and each job's output opened under its row.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { dispatch } from "./bus.js";
import { applyJobUpdate, runningJobs } from "./job-state.js";
import { mountJobsTracker } from "./jobs-tracker.js";
import { LS_UI_STATE_KEY } from "./ls-keys.js";
import { setActive } from "./store.js";
import type { BackgroundJobPayload } from "./wire/types.gen.js";

function job(id: string, over: Partial<BackgroundJobPayload> = {}): BackgroundJobPayload {
  return {
    id,
    kind: "shell",
    description: `sleep ${id}`,
    status: "running",
    started_at: new Date().toISOString(),
    ...over,
  };
}

describe("mountJobsTracker", () => {
  const requests: { method: string; path: string; search: string }[] = [];
  let answer: (path: string) => Response;
  let style: HTMLStyleElement | null = null;

  beforeEach(() => {
    document.body.innerHTML =
      `<div id="jobs-tracker" class="tracker-host" hidden>` +
      `<div id="jobs-tracker-fold" class="tracker-fold" hidden></div>` +
      `<ul id="jobs-tracker-list" class="jobs-tracker-list"></ul></div>`;
    requests.length = 0;
    answer = () => new Response(null, { status: 202 });
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(input instanceof Request ? input.url : String(input), location.href);
        requests.push({ method: init?.method ?? "GET", path: url.pathname, search: url.search });
        if (url.pathname === "/api/jobs") {
          return Promise.resolve(Response.json({ jobs: [] }));
        }
        return Promise.resolve(answer(url.pathname));
      }),
    );
    localStorage.removeItem(LS_UI_STATE_KEY);
    runningJobs.value = new Map();
    setActive("c1");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    document.body.innerHTML = "";
    style?.remove();
    style = null;
    localStorage.removeItem(LS_UI_STATE_KEY);
    runningJobs.value = new Map();
  });

  const tracker = (): HTMLElement => document.getElementById("jobs-tracker") as HTMLElement;
  const fold = (): HTMLElement => document.getElementById("jobs-tracker-fold") as HTMLElement;
  const list = (): HTMLElement => document.getElementById("jobs-tracker-list") as HTMLElement;
  const toggle = (): HTMLElement | null => fold().querySelector<HTMLElement>(".tracker-toggle");
  const rows = (): HTMLElement[] => [
    ...document.querySelectorAll<HTMLElement>(".jobs-tracker-row"),
  ];

  it("is hidden while the active chat runs no job, and lists another chat's jobs nowhere", () => {
    mountJobsTracker();
    expect(tracker().hidden).toBe(true);

    applyJobUpdate("c2", job("9"));
    expect(tracker().hidden).toBe(true);

    dispatch({ type: "job_update", chat_id: "c1", payload: job("7") });
    expect(tracker().hidden).toBe(false);
    expect(rows().map((r) => r.querySelector(".jobs-tracker-desc")?.textContent)).toEqual([
      "sleep 7",
    ]);

    dispatch({ type: "job_update", chat_id: "c1", payload: job("7", { status: "completed" }) });
    expect(tracker().hidden).toBe(true);
  });

  it("lists one job with no header, and two open under a header that counts them", () => {
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    expect(fold().hidden).toBe(true);
    expect(list().hasAttribute("data-folded")).toBe(false);

    applyJobUpdate("c1", job("8"));
    expect(fold().hidden).toBe(false);
    expect(toggle()?.textContent).toBe("2 background jobs running");
    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    expect(list().hasAttribute("data-folded")).toBe(false);
    expect(rows()).toHaveLength(2);
  });

  it("folds three jobs when this screen never chose, and opens them from the header", () => {
    style = mountAppCSS();
    mountJobsTracker();
    for (const id of ["7", "8", "9"]) {
      applyJobUpdate("c1", job(id));
    }
    expect(toggle()?.textContent).toBe("3 background jobs running");
    expect(toggle()?.getAttribute("aria-expanded")).toBe("false");
    expect(list().hasAttribute("data-folded")).toBe(true);
    expect(list().getBoundingClientRect().height).toBe(0);

    toggle()?.click();

    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    expect(list().hasAttribute("data-folded")).toBe(false);
    expect(rows().every((r) => r.checkVisibility())).toBe(true);
    expect(JSON.parse(localStorage.getItem(LS_UI_STATE_KEY) ?? "{}")).toEqual({
      hold_open: "jobs",
    });
  });

  it("folds the jobs while the reader left the runs open, and opens them again from the header", () => {
    localStorage.setItem(LS_UI_STATE_KEY, JSON.stringify({ hold_open: "runs" }));
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    applyJobUpdate("c1", job("8"));
    expect(toggle()?.getAttribute("aria-expanded")).toBe("false");
    expect(list().hasAttribute("data-folded")).toBe(true);

    toggle()?.click();

    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    expect(list().hasAttribute("data-folded")).toBe(false);
  });

  it("reads Stopping with Stop disabled once Stop is sent, and shows a refusal in the row", async () => {
    answer = () => Response.json({ error: "the session has no job '7'" }, { status: 409 });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    const stop = rows()[0]?.querySelector<HTMLButtonElement>(".jobs-tracker-stop");

    stop?.click();

    expect(rows()[0]?.querySelector(".jobs-tracker-elapsed")?.textContent).toBe("Stopping");
    expect(stop?.disabled).toBe(true);
    await vi.waitFor(() => {
      expect(requests).toContainEqual({
        method: "POST",
        path: "/api/chats/c1/jobs/7/cancel",
        search: "",
      });
    });
    await vi.waitFor(() => {
      expect(rows()[0]?.querySelector(".jobs-tracker-message")?.textContent).toBe(
        "the session has no job '7'",
      );
    });
    expect(stop?.disabled).toBe(false);
  });

  it("says when a stop is not confirmed, and offers it again", async () => {
    answer = () => Response.json({ unconfirmed: true }, { status: 202 });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    const stop = rows()[0]?.querySelector<HTMLButtonElement>(".jobs-tracker-stop");

    stop?.click();

    await vi.waitFor(() => {
      expect(rows()[0]?.querySelector(".jobs-tracker-message")?.textContent).toBe(
        "The end is not confirmed, part of it may still be running. Press Stop to try again.",
      );
    });
    expect(stop?.disabled).toBe(false);
  });

  it("stays at Stopping while a confirmed stop waits for the job's end", async () => {
    answer = () => Response.json({ unconfirmed: false }, { status: 202 });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    const stop = rows()[0]?.querySelector<HTMLButtonElement>(".jobs-tracker-stop");

    stop?.click();
    await vi.waitFor(() => {
      expect(requests.some((r) => r.path === "/api/chats/c1/jobs/7/cancel")).toBe(true);
    });
    await new Promise((r) => setTimeout(r, 50));

    expect(stop?.disabled).toBe(true);
    expect(rows()[0]?.querySelector<HTMLElement>(".jobs-tracker-message")?.hidden).toBe(true);
  });

  const opener = (id: string): HTMLElement | null | undefined =>
    rows()
      .find((r) => r.dataset["jobId"] === id)
      ?.querySelector<HTMLElement>(".jobs-tracker-open");
  const well = (): HTMLElement | null => document.querySelector<HTMLElement>(".jobs-tracker-well");
  const note = (): HTMLElement | null => document.querySelector<HTMLElement>(".jobs-tracker-note");
  const pause = (): HTMLButtonElement | null =>
    document.querySelector<HTMLButtonElement>(".jobs-tracker-pause");
  it("leads a running job's row with the running ring, and drops it with the row once the job ends", () => {
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    const ring = rows()[0]?.querySelector(".jobs-tracker-open > .spinner");
    expect(ring?.getAttribute("aria-hidden")).toBe("true");
    expect(ring?.nextElementSibling?.className).toBe("jobs-tracker-desc");

    applyJobUpdate("c1", job("7", { status: "completed" }));

    expect(document.querySelector("#jobs-tracker .spinner")).toBeNull();
  });

  it("names Stop and the row by the job, with tooltips that say the same", () => {
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    const stop = rows()[0]?.querySelector<HTMLButtonElement>(".jobs-tracker-stop");
    expect(stop?.textContent).toBe("");
    expect(stop?.getAttribute("aria-label")).toBe("Stop sleep 7");
    expect(stop?.dataset["tooltip"]).toBe("Stop sleep 7");
    expect(opener("7")?.getAttribute("role")).toBe("button");
    expect(opener("7")?.getAttribute("aria-label")).toBe("Output of sleep 7");
    expect(opener("7")?.getAttribute("aria-expanded")).toBe("false");
  });

  it("opens a job's output under its row from the keyboard, and shuts it again", async () => {
    answer = () => Response.json({ status: "running", lines: ["one", "two"] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    const row = opener("7");

    row?.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));

    expect(row?.getAttribute("aria-expanded")).toBe("true");
    expect(rows()[0]?.querySelector(".jobs-tracker-output")?.id).toBe(
      row?.getAttribute("aria-controls"),
    );
    await vi.waitFor(() => {
      expect(well()?.textContent).toBe("one\ntwo");
    });
    expect(requests).toContainEqual({
      method: "GET",
      path: "/api/chats/c1/jobs/7/output",
      search: "?lines=1000",
    });
    expect(well()?.hasAttribute("aria-live")).toBe(false);
    expect(pause()?.getAttribute("aria-label")).toBe("Pause the output");
    expect(pause()?.dataset["tooltip"]).toBe("Pause the output");

    row?.dispatchEvent(new KeyboardEvent("keydown", { key: " ", bubbles: true }));

    expect(row?.getAttribute("aria-expanded")).toBe("false");
    expect(JSON.parse(localStorage.getItem(LS_UI_STATE_KEY) ?? "{}")).toEqual({
      hold_open: "jobs",
    });
  });

  it("says No output yet while the job has written nothing", async () => {
    answer = () => Response.json({ status: "running", lines: [] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));

    opener("7")?.click();

    await vi.waitFor(() => {
      expect(note()?.textContent).toBe("No output yet");
    });
    expect(note()?.hidden).toBe(false);
    expect(well()?.hidden).toBe(true);
  });

  it("says that a tool server's job writes no log", async () => {
    answer = () => Response.json({ status: "running", lines: [] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7", { kind: "tool" }));

    opener("7")?.click();

    await vi.waitFor(() => {
      expect(note()?.textContent).toBe("This job writes no log");
    });
  });

  it("follows the log while open, holds still while paused, and follows again on resume", async () => {
    let written = ["one"];
    answer = () => Response.json({ status: "running", lines: written });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    opener("7")?.click();
    await vi.waitFor(() => {
      expect(well()?.textContent).toBe("one");
    });

    written = ["one", "two"];
    await vi.waitFor(
      () => {
        expect(well()?.textContent).toBe("one\ntwo");
      },
      { timeout: 3000 },
    );

    pause()?.click();
    expect(pause()?.getAttribute("aria-label")).toBe("Resume the output");
    expect(pause()?.dataset["tooltip"]).toBe("Resume the output");
    written = ["one", "two", "three"];
    await new Promise((r) => setTimeout(r, 1500));
    expect(well()?.textContent).toBe("one\ntwo");

    pause()?.click();
    await vi.waitFor(() => {
      expect(well()?.textContent).toBe("one\ntwo\nthree");
    });
  });

  it("stops following once the reader scrolls up, and follows again back at the end", async () => {
    style = mountAppCSS();
    let written = Array.from({ length: 80 }, (_, i) => `line ${String(i)}`);
    answer = () => Response.json({ status: "running", lines: written });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    opener("7")?.click();
    await vi.waitFor(() => {
      expect(well()?.textContent).toContain("line 79");
    });
    const w = well()!;
    const atEnd = (): boolean => w.scrollTop + w.clientHeight >= w.scrollHeight - 2;
    expect(w.scrollHeight).toBeGreaterThan(w.clientHeight);
    expect(atEnd()).toBe(true);

    w.scrollTop = 0;
    w.dispatchEvent(new Event("scroll"));
    written = [...written, "line 80"];
    await vi.waitFor(
      () => {
        expect(w.textContent).toContain("line 80");
      },
      { timeout: 3000 },
    );
    expect(w.scrollTop).toBe(0);

    w.scrollTop = w.scrollHeight;
    w.dispatchEvent(new Event("scroll"));
    written = [...written, "line 81"];
    await vi.waitFor(
      () => {
        expect(w.textContent).toContain("line 81");
      },
      { timeout: 3000 },
    );
    expect(atEnd()).toBe(true);
  });

  it("keeps the open job's lines when another job's read lands after them", async () => {
    let releaseA: () => void = () => undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = new URL(input instanceof Request ? input.url : String(input), location.href);
        if (url.pathname === "/api/chats/c1/jobs/7/output") {
          // Answers whatever the read's signal says, as a response already on its way would.
          return new Promise<Response>((resolve) => {
            releaseA = () => {
              resolve(Response.json({ status: "running", lines: ["a"] }));
            };
          });
        }
        if (url.pathname === "/api/chats/c1/jobs/8/output") {
          return Promise.resolve(Response.json({ status: "running", lines: ["b"] }));
        }
        return Promise.resolve(Response.json({ jobs: [] }));
      }),
    );
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    applyJobUpdate("c1", job("8"));

    opener("7")?.click();
    opener("8")?.click();
    await vi.waitFor(() => {
      expect(well()?.textContent).toBe("b");
    });
    releaseA();
    await new Promise((r) => setTimeout(r, 20));

    expect(well()?.textContent).toBe("b");
    expect(opener("7")?.getAttribute("aria-expanded")).toBe("false");
    expect(well()?.closest("li")?.dataset["jobId"]).toBe("8");
  });

  it.each(["", ".", ".."])("reads no output for a job id of %j and says it failed", (id) => {
    mountJobsTracker();
    applyJobUpdate("c1", job(id));

    opener(id)?.click();

    expect(note()?.textContent).toBe("kiro-cli did not read the job's output.");
    expect(requests.filter((r) => r.path.endsWith("/output"))).toEqual([]);
  });

  it("shows a failed read under the row", async () => {
    answer = () =>
      Response.json({ error: "kiro-cli did not read the job's output." }, { status: 502 });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));

    opener("7")?.click();

    await vi.waitFor(() => {
      expect(note()?.textContent).toBe("kiro-cli did not read the job's output.");
    });
  });

  it("opens the output the reader left open on this device", async () => {
    localStorage.setItem(LS_UI_STATE_KEY, JSON.stringify({ hold_open: "job:7" }));
    answer = () => Response.json({ status: "running", lines: ["kept"] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    applyJobUpdate("c1", job("8"));

    expect(opener("7")?.getAttribute("aria-expanded")).toBe("true");
    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    await vi.waitFor(() => {
      expect(well()?.textContent).toBe("kept");
    });
  });

  it("keeps the jobs listed when the reader shuts a job's output", () => {
    answer = () => Response.json({ status: "running", lines: ["one"] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    applyJobUpdate("c1", job("8"));

    opener("7")?.click();
    expect(opener("7")?.getAttribute("aria-expanded")).toBe("true");
    opener("7")?.click();

    expect(opener("7")?.getAttribute("aria-expanded")).toBe("false");
    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    expect(list().hasAttribute("data-folded")).toBe(false);
  });

  it("keeps the other jobs listed when the open output's job ends", () => {
    answer = () => Response.json({ status: "running", lines: ["one"] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    applyJobUpdate("c1", job("8"));
    applyJobUpdate("c1", job("9"));
    opener("7")?.click();

    applyJobUpdate("c1", job("7", { status: "completed" }));

    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    expect(list().hasAttribute("data-folded")).toBe(false);
    expect(rows()).toHaveLength(2);
    expect(JSON.parse(localStorage.getItem(LS_UI_STATE_KEY) ?? "{}")).toEqual({
      hold_open: "jobs",
    });
  });

  it("leaves another chat's jobs to their default while this chat's output is open", () => {
    answer = () => Response.json({ status: "running", lines: ["one"] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    applyJobUpdate("c2", job("20"));
    applyJobUpdate("c2", job("21"));
    opener("7")?.click();

    setActive("c2");

    expect(toggle()?.getAttribute("aria-expanded")).toBe("true");
    expect(list().hasAttribute("data-folded")).toBe(false);
    expect(JSON.parse(localStorage.getItem(LS_UI_STATE_KEY) ?? "{}")).toEqual({
      hold_open: "job:7",
    });

    setActive("c1");

    expect(opener("7")?.getAttribute("aria-expanded")).toBe("true");
  });

  it("writes the same note once while the reads answer the same", async () => {
    answer = () => Response.json({ status: "running", lines: [] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    opener("7")?.click();
    await vi.waitFor(() => {
      expect(note()?.textContent).toBe("No output yet");
    });
    const text = note()?.firstChild;
    const reads = requests.filter((r) => r.path.endsWith("/output")).length;

    await vi.waitFor(
      () => {
        expect(requests.filter((r) => r.path.endsWith("/output")).length).toBeGreaterThan(reads);
      },
      { timeout: 3000 },
    );
    await new Promise((r) => setTimeout(r, 50));

    expect(note()?.firstChild).toBe(text);
  });

  it("says a gap and the log's cut end together, and where the full log is", async () => {
    answer = () =>
      Response.json({
        status: "running",
        lines: ["tail"],
        gap: true,
        cut: true,
        log_file: "/tmp/kiro/7.log",
      });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));

    opener("7")?.click();

    await vi.waitFor(() => {
      expect(note()?.textContent).toBe(
        "Some lines could not be read whole and were left out. Only the end of the log shows. " +
          "Full log: /tmp/kiro/7.log",
      );
    });
  });

  it("says a gap, not No output yet, when every line was left out", async () => {
    answer = () => Response.json({ status: "running", lines: [], gap: true });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));

    opener("7")?.click();

    await vi.waitFor(() => {
      expect(note()?.textContent).toBe("Some lines could not be read whole and were left out.");
    });
  });

  it("reads no output while the page is hidden, and reads again once it shows", async () => {
    let written = ["one"];
    answer = () => Response.json({ status: "running", lines: written });
    let hidden = false;
    vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));
    opener("7")?.click();
    await vi.waitFor(() => {
      expect(well()?.textContent).toBe("one");
    });

    hidden = true;
    await new Promise((r) => setTimeout(r, 1200));
    written = ["one", "two"];
    await new Promise((r) => setTimeout(r, 1500));
    expect(well()?.textContent).toBe("one");

    hidden = false;
    document.dispatchEvent(new Event("visibilitychange"));
    await vi.waitFor(() => {
      expect(well()?.textContent).toBe("one\ntwo");
    });
    vi.restoreAllMocks();
  });

  it("stops reading after a refusal the next read would repeat", async () => {
    let refused = true;
    answer = () =>
      refused
        ? Response.json(
            { error: "Background jobs are not enabled for this session." },
            { status: 409 },
          )
        : Response.json({ status: "running", lines: ["late"] });
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));

    opener("7")?.click();

    await vi.waitFor(() => {
      expect(note()?.textContent).toBe("Background jobs are not enabled for this session.");
    });
    refused = false;
    await new Promise((r) => setTimeout(r, 1500));
    expect(well()?.hidden).toBe(true);
    expect(note()?.textContent).toBe("Background jobs are not enabled for this session.");
  });

  it("keeps a job_update that lands while the list read is in flight", async () => {
    let release: () => void = () => undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            release = () => {
              resolve(Response.json({ jobs: [{ ...job("5"), chat_id: "c2" }] }));
            };
          }),
      ),
    );
    mountJobsTracker();
    applyJobUpdate("c1", job("7"));

    release();

    await vi.waitFor(() => {
      expect(runningJobs.value.get("c2")?.map((j) => j.id)).toEqual(["5"]);
    });
    expect(runningJobs.value.get("c1")?.map((j) => j.id)).toEqual(["7"]);
  });

  /** Holds GET /api/jobs until the returned function answers it with `jobs`. */
  const holdJobsRead = (): ((jobs: BackgroundJobPayload[]) => void) => {
    let answerRead: (jobs: BackgroundJobPayload[]) => void = () => undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            answerRead = (jobs) => {
              resolve(Response.json({ jobs }));
            };
          }),
      ),
    );
    return (jobs) => {
      answerRead(jobs);
    };
  };

  it("keeps the list's other jobs of a chat a job_update moved while the read was in flight", async () => {
    const answerRead = holdJobsRead();
    mountJobsTracker();
    applyJobUpdate("c1", job("7", { description: "newer" }));

    answerRead([
      { ...job("7"), chat_id: "c1" },
      { ...job("8"), chat_id: "c1" },
    ]);

    await vi.waitFor(() => {
      expect(runningJobs.value.get("c1")?.map((j) => j.id)).toEqual(["7", "8"]);
    });
    expect(runningJobs.value.get("c1")?.[0]?.description).toBe("newer");
  });

  it("drops a held job the list no longer runs when no job_update moved it during the read", async () => {
    applyJobUpdate("c1", job("7"));
    const answerRead = holdJobsRead();
    mountJobsTracker();

    answerRead([{ ...job("8"), chat_id: "c1" }]);

    await vi.waitFor(() => {
      expect(runningJobs.value.get("c1")?.map((j) => j.id)).toEqual(["8"]);
    });
  });

  it("removes a job whose end arrived while the read was in flight", async () => {
    const answerRead = holdJobsRead();
    mountJobsTracker();
    applyJobUpdate("c1", job("7", { status: "completed" }));

    answerRead([
      { ...job("7"), chat_id: "c1" },
      { ...job("8"), chat_id: "c1" },
    ]);

    await vi.waitFor(() => {
      expect(runningJobs.value.get("c1")?.map((j) => j.id)).toEqual(["8"]);
    });
  });
});
