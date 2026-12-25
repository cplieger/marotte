// A layout change above the reader during their gesture is held without writing the scroll offset: on iOS WebKit a
// page write while the UI process scrolls races it (https://bugs.webkit.org/show_bug.cgi?id=262287), on every input
// and in every engine. Runs in every engine of the `browser-engines` project too.
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type * as Dom from "./dom.js";
import type * as Skeleton from "./skeleton.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import {
  frames,
  platformScroll,
  scene,
  touchEvent,
  wheel,
} from "./__test-helpers__/scroll-scene.js";

vi.mock("./dom.js", async (importOriginal) => {
  const { domProxy: proxy } = await import("./__test-helpers__/scroll-scene.js");
  return { ...(await importOriginal<typeof Dom>()), $: proxy() };
});
vi.mock("./skeleton.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Skeleton>()),
  loadMoreSkeleton: () => {
    const d = document.createElement("div");
    d.style.cssText = "height:0;flex-shrink:0;";
    return d;
  },
}));

const scroll = await import("./scroll.js");
const { messagesEl, land, recordWrites, closeGesture, reset, screenTop } = scene(scroll);

let css: HTMLStyleElement;
beforeAll(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  css = mountAppCSS();
});
afterAll(() => {
  css.remove();
  vi.useRealTimers();
});
afterEach(async () => {
  const wrap = scroll.getScrollEl();
  wrap.dispatchEvent(touchEvent("touchend", wrap));
  scroll.setLoadMore(null, false);
  document.getElementById("load-more-skeleton")?.remove();
  await frames(2);
  vi.advanceTimersByTime(300);
  await frames(16);
  scroll.detach();
  scroll.attach({ el: messagesEl, scrollTop: 0, readingState: "following" });
  scroll.applyPendingRestore();
});

/** An attached transcript view, laid out by the shipped sheets, holding a 1000px block over a 3000px one. */
async function chat(): Promise<{
  wrap: HTMLElement;
  view: HTMLElement;
  above: HTMLElement;
  held: HTMLElement;
}> {
  const wrap = await reset();
  const view = document.createElement("div");
  view.className = "transcript-view is-active";
  messagesEl.append(view);
  const make = (px: number): HTMLElement => {
    const d = document.createElement("div");
    d.style.cssText = `height:${String(px)}px;flex-shrink:0;`;
    return d;
  };
  const above = make(1000);
  const held = make(3000);
  scroll.attach({ el: view, scrollTop: 0, readingState: "following" });
  scroll.applyPendingRestore();
  view.append(above, held);
  await land();
  return { wrap, view, above, held };
}

/** Reading at `top` by the reader's own wheel tick, the tick's gesture over. */
async function readAt(wrap: HTMLElement, top: number): Promise<void> {
  wheel(wrap, top < wrap.scrollTop ? -3 : 3);
  platformScroll(wrap, top);
  await land(400);
  expect(scroll.readingState(), "the premise: Reading").toBe("reading");
}

/** Where `first` sits below the top of the scroller's content, past the view's own padding: 0 with no room above. */
function roomAbove(wrap: HTMLElement, view: HTMLElement, first: HTMLElement): number {
  const pad = parseFloat(getComputedStyle(view).paddingBlockStart);
  return screenTop(wrap, first) + wrap.scrollTop - pad;
}

const gestures = [
  [
    "a finger's drag",
    (wrap: HTMLElement): void => {
      wrap.dispatchEvent(touchEvent("touchstart", wrap, 100));
      for (let i = 1; i <= 4; i++) {
        wrap.dispatchEvent(touchEvent("touchmove", wrap, 100 + 10 * i));
        platformScroll(wrap, 2000 - 10 * i);
      }
    },
  ],
  [
    "a wheel tick",
    (wrap: HTMLElement): void => {
      // WebKit scrolls for a synthetic wheel and ends the gesture at that scroll's end: the platform's motion
      // here is the drag's, so the tick only opens the gesture.
      wrap.addEventListener("wheel", (e) => e.preventDefault(), { once: true });
      wheel(wrap, -3, { cancelable: true });
    },
  ],
] as const;

describe("a layout change above the reader during their gesture", () => {
  it.each(gestures)(
    "writes no offset during %s, holds the text, and writes once at its end",
    async (_, open) => {
      const { wrap, view, above, held } = await chat();
      await readAt(wrap, 2000);
      const writes = recordWrites(wrap);
      open(wrap);
      await frames(2);
      expect(scroll.readerGestureOpen(), "the premise: the gesture is open").toBe(true);
      const at = screenTop(wrap, held);
      const height = wrap.scrollHeight;
      const offs: number[] = [];
      const heights: number[] = [];
      const sample = (): void => {
        offs.push(screenTop(wrap, held) - at);
        heights.push(wrap.scrollHeight - height);
      };

      scroll.heldMutation(() => {
        above.style.height = "1437px";
      });
      sample();
      above.style.height = "1874px";
      await frames(2);
      sample();
      above.style.height = "1674px";
      await frames(2);
      sample();
      const during = writes.length;
      wrap.dispatchEvent(touchEvent("touchend", wrap));
      await closeGesture();
      await land();

      expect({
        during,
        after: writes.length - during <= 1,
        moved: offs.filter((o) => Math.abs(o) > 1),
        heightMoved: heights.filter((h) => Math.abs(h) > 1),
        settled: Math.abs(screenTop(wrap, held) - at) <= 1,
        firstAtTop: Math.abs(roomAbove(wrap, view, above)) <= 1,
      }).toEqual({
        during: 0,
        after: true,
        moved: [],
        heightMoved: [],
        settled: true,
        firstAtTop: true,
      });
    },
  );
});

describe("a shrink below the reader near the end during their gesture", () => {
  it("lowers the floor with no offset write until the gesture ends", async () => {
    const { wrap, held } = await chat();
    const end = wrap.scrollHeight - wrap.clientHeight;
    await readAt(wrap, end - 300);
    const writes = recordWrites(wrap);
    wrap.dispatchEvent(touchEvent("touchstart", wrap, 100));
    wrap.dispatchEvent(touchEvent("touchmove", wrap, 90));
    platformScroll(wrap, end - 290);
    await frames(2);
    expect(scroll.readerGestureOpen(), "the premise: the gesture is open").toBe(true);

    held.style.height = "2400px";
    await frames(3);
    const during = writes.length;
    const clamped = wrap.scrollTop >= wrap.scrollHeight - wrap.clientHeight - 1;
    wrap.dispatchEvent(touchEvent("touchend", wrap));
    await closeGesture();
    await land();

    expect({ during, clamped }).toEqual({ during: 0, clamped: true });
  });
});

describe("a finger that catches a fling", () => {
  it("holds off every offset write until it lifts, though it never moves", async () => {
    const { wrap, view } = await chat();
    await readAt(wrap, 2000);
    wrap.dispatchEvent(touchEvent("touchstart", wrap, 100));
    wrap.dispatchEvent(touchEvent("touchmove", wrap, 120));
    platformScroll(wrap, 1900);
    wrap.dispatchEvent(touchEvent("touchend", wrap));
    // The momentum still runs: a second touch stops it and rests on the glass.
    wrap.dispatchEvent(touchEvent("touchstart", wrap, 100));
    const writes = recordWrites(wrap);
    const late = document.createElement("div");
    late.style.cssText = "height:300px;flex-shrink:0;";
    view.prepend(late);
    await frames(2);
    vi.advanceTimersByTime(600);
    await frames(20);
    expect(writes.length, "while the finger rests").toBe(0);

    wrap.dispatchEvent(touchEvent("touchend", wrap));
    vi.advanceTimersByTime(600);
    await frames(20);
    expect(writes.length, "once it lifted").toBeGreaterThan(0);
  });
});

describe("a jump straight to the top of loaded history", () => {
  it("asks for the older page although no observer reported the edge", async () => {
    const { wrap } = await chat();
    const more = vi.fn();
    scroll.setLoadMore(more, true);
    await readAt(wrap, 2500);
    more.mockClear();
    scroll.noteHistoryEdge(false);
    wheel(wrap, -3);
    platformScroll(wrap, 0);
    scroll.noteHistoryEdge(false);
    await land(400);
    expect(more).toHaveBeenCalled();
  });
});

describe("a wait for rest during the reader's gesture", () => {
  const drops = [
    ["a jump to an offset", (): void => void scroll.jumpToOffset(0, "instant")],
    [
      "a jump to the end",
      (): void => {
        scroll.scrollToBottom();
      },
    ],
    [
      "a detach",
      (): void => {
        scroll.detach();
      },
    ],
  ] as const;

  it.each(drops)("resolves when %s drops the gesture", async (_, drop) => {
    const { wrap } = await chat();
    await readAt(wrap, 2000);
    wrap.dispatchEvent(touchEvent("touchstart", wrap, 100));
    wrap.dispatchEvent(touchEvent("touchmove", wrap, 110));
    platformScroll(wrap, 1990);
    await frames(2);
    expect(scroll.readerGestureOpen(), "the premise: the gesture is open").toBe(true);
    const rest = { done: false };
    void scroll.whenAtRest().then(() => {
      rest.done = true;
    });

    drop();
    await frames(2);

    expect(rest.done).toBe(true);
  });
});

describe("a box the reader's held change adds above them", () => {
  it("is laid out at its real size before the hold measures, so the text never moves", async () => {
    const { wrap, held } = await chat();
    // The id the shipped near rule (`[id="messages-wrap"] [data-near]`) matches.
    wrap.id = "messages-wrap";
    try {
      const filler = document.createElement("div");
      filler.style.cssText = "height:1500px;flex-shrink:0;";
      const line = document.createElement("p");
      line.textContent = "the text the reader is on";
      line.style.cssText = "margin:0;height:1400px;flex-shrink:0;";
      held.style.display = "flex";
      held.style.flexDirection = "column";
      held.append(filler, line);
      await land();
      await readAt(wrap, 1000 + 1500 + 50);
      wrap.dispatchEvent(touchEvent("touchstart", wrap, 100));
      wrap.dispatchEvent(touchEvent("touchmove", wrap, 110));
      platformScroll(wrap, 2540);
      await frames(2);
      expect(scroll.readerGestureOpen(), "the premise: the gesture is open").toBe(true);
      const at = screenTop(wrap, line);

      // A row the window mounts just above the reader, at its intrinsic estimate until it is laid out.
      const row = document.createElement("div");
      row.className = "msg-row";
      row.style.containIntrinsicSize = "auto 10px";
      const inner = document.createElement("div");
      inner.style.height = "31px";
      row.append(inner);
      const seen: number[] = [];
      const probe = document.createElement("div");
      document.body.append(probe);
      const ro = new ResizeObserver(() => {
        seen.push(screenTop(wrap, line) - at);
      });
      scroll.heldMutation(() => {
        filler.after(row);
      });
      ro.observe(probe);
      await frames(3);
      ro.disconnect();
      probe.remove();

      expect({
        real: row.getBoundingClientRect().height,
        moved: seen.filter((o) => Math.abs(o) > 1),
      }).toEqual({ real: 31, moved: [] });
    } finally {
      wrap.id = "messagesWrap";
    }
  });
});

describe("the room above loaded history", () => {
  it("rests at least a scrollport tall while older history exists, and closes once it is all loaded", async () => {
    const { wrap, view, above } = await chat();
    await readAt(wrap, 2000);

    scroll.setLoadMore(() => undefined, true);
    await land();
    const open = roomAbove(wrap, view, above) >= wrap.clientHeight - 1;
    scroll.setLoadMore(null, false);
    await land();

    expect({ open, closed: Math.abs(roomAbove(wrap, view, above)) <= 1 }).toEqual({
      open: true,
      closed: true,
    });
  });

  it("shows the older-page placeholder in the room, and none once the whole history is loaded", async () => {
    const { wrap } = await chat();
    await readAt(wrap, 2000);
    scroll.setLoadMore(() => undefined, true);
    await land();
    await readAt(wrap, 0);

    const port = wrap.getBoundingClientRect();
    const paint = wrap.querySelector(".transcript-room")?.getBoundingClientRect();
    const cards = [...wrap.querySelectorAll(".transcript-room > .turn-skel")].map((c) =>
      c.getBoundingClientRect(),
    );
    const shown = {
      paintFromTop: paint !== undefined && paint.top - port.top <= 16,
      cardsToPaintTop: paint !== undefined && Math.min(...cards.map((r) => r.top)) <= paint.top,
      barsInPort: [...wrap.querySelectorAll(".transcript-room .skeleton")].some((b) => {
        const r = b.getBoundingClientRect();
        return r.height > 0 && r.bottom > port.top && r.top < port.bottom;
      }),
      animations: wrap.querySelector(".transcript-room")?.getAnimations({ subtree: true }).length,
    };
    scroll.setLoadMore(null, false);
    await land();

    expect({ ...shown, cardsAfter: wrap.querySelectorAll(".transcript-room > *").length }).toEqual({
      paintFromTop: true,
      cardsToPaintTop: true,
      barsInPort: true,
      animations: 0,
      cardsAfter: 0,
    });
  });

  it("covers a room a shrink above grows during the gesture with placeholder cards", async () => {
    const { wrap, above } = await chat();
    await readAt(wrap, 2000);
    scroll.setLoadMore(() => undefined, true);
    await land();
    await readAt(wrap, 2400);
    wrap.dispatchEvent(touchEvent("touchstart", wrap, 100));
    wrap.dispatchEvent(touchEvent("touchmove", wrap, 110));
    platformScroll(wrap, 2390);
    await frames(2);
    expect(scroll.readerGestureOpen(), "the premise: the gesture is open").toBe(true);
    const before = wrap.querySelector(".transcript-room")?.getBoundingClientRect().height ?? 0;

    above.style.height = "200px";
    await frames(2);
    const paint = wrap.querySelector(".transcript-room")?.getBoundingClientRect();
    const tops = [...wrap.querySelectorAll(".transcript-room > .turn-skel")].map(
      (c) => c.getBoundingClientRect().top,
    );

    expect({
      grown: paint !== undefined && paint.height - before >= 799,
      covered: paint !== undefined && Math.min(...tops) <= paint.top + 1,
    }).toEqual({ grown: true, covered: true });
  });

  it("restores a view parked with room above onto the same text", async () => {
    const { wrap, view, held } = await chat();
    await readAt(wrap, 2000);
    scroll.setLoadMore(() => undefined, true);
    await land();
    const at = screenTop(wrap, held);

    const parked = scroll.detach(scroll.snapshot());
    scroll.attach({ el: view, ...parked });
    scroll.applyPendingRestore();
    await land();

    expect(Math.abs(screenTop(wrap, held) - at) <= 1).toBe(true);
  });
});
