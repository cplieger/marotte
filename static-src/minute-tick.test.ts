import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { holdMinuteTick } from "./minute-tick.js";

const at = (h: number, m: number, s = 0, ms = 0): number =>
  new Date(2026, 10, 16, h, m, s, ms).getTime();

const releases: (() => void)[] = [];

function hold(onTick: () => void): () => void {
  const release = holdMinuteTick(onTick);
  releases.push(release);
  return release;
}

function setVisibility(state: DocumentVisibilityState): void {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeEach(() => {
  vi.useFakeTimers({
    toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"],
  });
  vi.setSystemTime(at(14, 0, 45, 500));
});

afterEach(() => {
  for (const release of releases.splice(0)) {
    release();
  }
  Reflect.deleteProperty(document, "visibilityState");
  vi.useRealTimers();
});

describe("the minute tick", () => {
  it("ticks at each wall-clock minute and never between", async () => {
    const ticks: number[] = [];
    hold(() => ticks.push(Date.now()));
    await vi.advanceTimersByTimeAsync(14_499);
    expect(ticks).toEqual([]);
    await vi.advanceTimersByTimeAsync(1);
    expect(ticks).toEqual([at(14, 1)]);
    await vi.advanceTimersByTimeAsync(59_999);
    expect(ticks).toEqual([at(14, 1)]);
    await vi.advanceTimersByTimeAsync(1);
    expect(ticks).toEqual([at(14, 1), at(14, 2)]);
  });

  it("runs one timer for every holder", async () => {
    expect(vi.getTimerCount()).toBe(0);
    const a = vi.fn();
    const b = vi.fn();
    hold(a);
    expect(vi.getTimerCount()).toBe(1);
    hold(b);
    expect(vi.getTimerCount()).toBe(1);
    await vi.advanceTimersByTimeAsync(14_500);
    expect(a).toHaveBeenCalledTimes(1);
    expect(b).toHaveBeenCalledTimes(1);
    expect(vi.getTimerCount()).toBe(1);
  });

  it("stops with the last holder, and a released holder hears no tick", async () => {
    const a = vi.fn();
    const b = vi.fn();
    const releaseA = hold(a);
    const releaseB = hold(b);
    releaseA();
    expect(vi.getTimerCount()).toBe(1);
    await vi.advanceTimersByTimeAsync(14_500);
    expect(a).not.toHaveBeenCalled();
    expect(b).toHaveBeenCalledTimes(1);
    releaseB();
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(180_000);
    expect(b).toHaveBeenCalledTimes(1);
  });

  it("counts a second release of one holder once", async () => {
    const b = vi.fn();
    const releaseA = hold(vi.fn());
    hold(b);
    releaseA();
    releaseA();
    expect(vi.getTimerCount()).toBe(1);
    await vi.advanceTimersByTimeAsync(14_500);
    expect(b).toHaveBeenCalledTimes(1);
  });

  it("starts again, aligned, for a holder after the last one left", async () => {
    hold(vi.fn())();
    vi.setSystemTime(at(14, 10, 20));
    const ticks: number[] = [];
    hold(() => ticks.push(Date.now()));
    await vi.advanceTimersByTimeAsync(39_999);
    expect(ticks).toEqual([]);
    await vi.advanceTimersByTimeAsync(1);
    expect(ticks).toEqual([at(14, 11)]);
  });

  it("ticks once more when the page becomes visible, and keeps the minute", async () => {
    const a = vi.fn();
    const b = vi.fn();
    hold(a);
    hold(b);
    setVisibility("hidden");
    expect(a).not.toHaveBeenCalled();
    setVisibility("visible");
    expect(a).toHaveBeenCalledTimes(1);
    expect(b).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(14_500);
    expect(a).toHaveBeenCalledTimes(2);
    expect(vi.getTimerCount()).toBe(1);
  });

  it("hears no visibility change once the last holder left", () => {
    const a = vi.fn();
    hold(a)();
    setVisibility("visible");
    expect(a).not.toHaveBeenCalled();
  });
});
