import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import indexHtml from "../static/index.html?raw";
import type * as LocaleTime from "./locale-time.js";
import * as page from "./page-line.js";
import type * as SSEAdapter from "./sse-adapter.js";

const reconnectStream = vi.hoisted(() => vi.fn());
vi.mock("./sse-adapter.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SSEAdapter>()),
  reconnectStream,
}));
vi.mock("./locale-time.js", async (importOriginal) => ({
  ...(await importOriginal<typeof LocaleTime>()),
  formatClock: (ms: number) => `clock ${String(ms)}`,
  formatDateClock: (ms: number) => `date ${String(ms)}`,
}));

const HOUR = 3_600_000;
const START = 1_000_000;

let hidden = false;

const line = (): HTMLElement => document.getElementById("page-line") as HTMLElement;
const told = (): string | null =>
  line().hidden ? null : (document.getElementById("page-line-text")?.textContent ?? "");
const look = (away: boolean): void => {
  hidden = away;
  document.dispatchEvent(new Event("visibilitychange"));
};

/** The line as index.html has it. */
const pageLine = (): HTMLElement =>
  new DOMParser()
    .parseFromString(indexHtml, "text/html")
    .getElementById("page-line") as HTMLElement;

beforeAll(() => {
  document.body.append(pageLine());
  page.initPageLine();
});

beforeEach(() => {
  vi.useFakeTimers({ now: START, toFake: ["Date", "setTimeout", "clearTimeout"] });
  hidden = false;
  vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
  document.body.replaceChildren(pageLine());
  look(false); // the wait of a page that has no connection yet
});

afterEach(() => {
  reconnectStream.mockClear();
  page._resetForTest();
  document.body.replaceChildren();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("the line for the whole page", () => {
  it("comes after ten seconds with the time of the loss, and goes with the connection", () => {
    page.noteStream("connected");
    vi.advanceTimersByTime(HOUR);
    page.noteStream("disconnected");
    page.noteStream("connecting");
    vi.advanceTimersByTime(9_000);
    page.noteStream("disconnected");
    expect(told()).toBeNull();
    vi.advanceTimersByTime(1_000);
    expect(told()).toBe(`Offline since clock ${String(START + HOUR)}. What you see is from then.`);

    page.noteStream("connected");
    expect(told()).toBeNull();
    vi.advanceTimersByTime(HOUR);
    expect(told()).toBeNull();
  });

  it("says that nothing answers when there never was a connection", () => {
    page.noteStream("connecting");
    vi.advanceTimersByTime(10_000);
    expect(told()).toBe("Offline. marotte does not answer.");
  });

  it("waits anew when somebody comes back to the page, and still names the loss", () => {
    page.noteStream("connected");
    page.noteStream("disconnected");
    look(true);
    vi.advanceTimersByTime(30 * HOUR);
    expect(told()).toBeNull();
    look(false);
    vi.advanceTimersByTime(9_999);
    expect(told()).toBeNull();
    vi.advanceTimersByTime(1);
    expect(told()).toBe(`Offline since date ${String(START)}. What you see is from then.`);
  });

  it("asks for a connection on Try again", () => {
    vi.advanceTimersByTime(10_000);
    document.getElementById("page-line-btn")?.click();
    expect(reconnectStream).toHaveBeenCalledTimes(1);
  });

  it("asks what stands with its buttons, but tells a loss first", () => {
    const [open, yes] = [vi.fn(), vi.fn()];
    const button = (id: string): HTMLElement => document.getElementById(id) as HTMLElement;
    page.noteStream("connected");
    page.setStanding("Is it right?", [
      { label: "Look", onClick: open },
      { label: "Yes", onClick: yes },
    ]);
    expect(told()).toBe("Is it right?");
    button("page-line-btn").click();
    button("page-line-second").click();
    expect([open.mock.calls.length, yes.mock.calls.length]).toEqual([1, 1]);

    page.noteStream("disconnected");
    vi.advanceTimersByTime(10_000);
    page.setStanding("Is it right now?", [{ label: "Yes", onClick: yes }]);
    expect(told()).toMatch(/^Offline since/);
    expect(button("page-line-second").hidden).toBe(true);

    page.noteStream("connected");
    expect(told()).toBe("Is it right now?");
    page.setStanding(null);
    expect(told()).toBeNull();
  });

  it("gives way for good to the word that the page has to load anew", () => {
    const reload = vi.fn();
    page.noteStream("connected");
    page.noteStream("disconnected");
    vi.advanceTimersByTime(5_000);
    page.sayReload("Load it.", reload);
    vi.advanceTimersByTime(HOUR);
    page.noteStream("connected");
    page.noteStream("disconnected");
    look(true);
    look(false);
    vi.advanceTimersByTime(HOUR);
    expect(told()).toBe("Load it.");
    document.getElementById("page-line-btn")?.click();
    expect(reload).toHaveBeenCalledTimes(1);
    expect(reconnectStream).not.toHaveBeenCalled();
  });
});
