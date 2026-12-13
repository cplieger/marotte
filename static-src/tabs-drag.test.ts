// The strip's reorder drag: what may START one, every path that ENDS one, and the preview. A LAYOUT
// SHIFT under a still pointer must not read as travel (the move is dispatched explicitly: Pointer
// Events requires only boundary events for it). `visualViewport` is a fake recording listeners;
// every gesture states `buttons`. The harness's `reorder`/`reproject` stand in for the projection.
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type * as Announce from "./legacy-ui/announce.js";

import {
  DROP_CLICK_SWALLOW_MS,
  dragOwnsStrip,
  setReorderCallback,
  setReprojectCallback,
  setMoveCallback,
  setCloseCallback,
  attachDrag,
  pointerDragActivation,
  exceedsSlop,
  noteRestSample,
  TOUCH_DRAG,
  PEN_DRAG,
  MOUSE_DRAG,
  REORDER_STILL_MS,
  REORDER_REST_MS,
  REORDER_MOVE_EPS_PX,
  REORDER_SHIFT_TRANS,
  REORDER_SETTLE_MS,
  REORDER_SLOT_FADE_MS,
  yieldDragToMenu,
} from "./tabs-drag.js";
import { announce } from "./legacy-ui/announce.js";
import { bindContextPress } from "./context-hold.js";
import { pressAfterScroll, SCROLLER_RESTED_MS } from "./__test-helpers__/fling.js";
import shellCss from "./css/10-shell-app.css?raw";
import tabsCss from "./css/12-tabs.css?raw";

vi.mock("./legacy-ui/announce.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Announce>()),
  announce: vi.fn(),
}));

const MOUSE_SLOP = MOUSE_DRAG.slopPx;
const TOUCH_HOLD = TOUCH_DRAG.holdMs;
const TOUCH_SLOP = TOUCH_DRAG.slopPx;

const POINTER_ID = 7;
const ROW_H = 30;

type Listener = () => void;

interface FakeViewport {
  height: number;
  offsetTop: number;
  addEventListener(type: string, fn: Listener): void;
  removeEventListener(type: string, fn: Listener): void;
  fire(type: string): void;
}

function fakeViewport(height: number, offsetTop = 0): FakeViewport {
  const map = new Map<string, Set<Listener>>();
  return {
    height,
    offsetTop,
    addEventListener(type, fn): void {
      let set = map.get(type);
      if (set === undefined) {
        set = new Set();
        map.set(type, set);
      }
      set.add(fn);
    },
    removeEventListener(type, fn): void {
      map.get(type)?.delete(fn);
    },
    fire(type): void {
      for (const fn of [...(map.get(type) ?? [])]) {
        fn();
      }
    },
  };
}

/** Back the pointer-capture methods with a Set: `setPointerCapture` throws `NotFoundError` for a
 *  synthetic pointer, so the harness adapts, not the control. */
function stubPointerCapture(el: HTMLElement): void {
  const captured = new Set<number>();
  el.setPointerCapture = (id: number): void => {
    captured.add(id);
  };
  el.releasePointerCapture = (id: number): void => {
    captured.delete(id);
  };
  el.hasPointerCapture = (id: number): boolean => captured.has(id);
}

function ptr(
  type: string,
  opts: {
    clientX?: number;
    clientY?: number;
    buttons?: number;
    pointerType?: string;
    pointerId?: number;
    isPrimary?: boolean;
  } = {},
): PointerEvent {
  return new PointerEvent(type, {
    bubbles: true,
    cancelable: true,
    isPrimary: opts.isPrimary ?? true,
    pointerId: opts.pointerId ?? POINTER_ID,
    pointerType: opts.pointerType ?? "mouse",
    clientX: opts.clientX ?? 0,
    clientY: opts.clientY ?? 0,
    buttons: opts.buttons ?? 0,
  });
}

const START = ["a", "s", "b", "c"];

let list: HTMLElement;
let rows: Record<string, HTMLElement>;
let committed: string[];
let reorder: ReturnType<typeof vi.fn>;
let reproject: ReturnType<typeof vi.fn>;
let vv: FakeViewport;

/** Four rows: three top-level plus `a`'s sub-tab, so the fold that a drag applies
 *  to a child and the top-level-ids-only read-back are both real rather than
 *  vacuous. Real boxes, because the drop target is computed from layout. */
function buildStrip(): void {
  list = document.createElement("div");
  list.id = "tab-list";
  list.className = "side-section-list";
  list.style.cssText = "position:absolute;top:0;left:0;width:200px";
  rows = {};
  for (const [id, child] of [
    ["a", false],
    ["s", true],
    ["b", false],
    ["c", false],
  ] as const) {
    addRow(list, id, child);
  }
  stubPointerCapture(list);
  document.body.appendChild(list);
}

function addRow(into: HTMLElement, id: string, child = false): void {
  const row = document.createElement("div");
  row.dataset["tabId"] = id;
  row.className = child ? "tab tab-child" : "tab";
  row.style.cssText = `display:block;height:${String(ROW_H)}px`;
  const name = document.createElement("span");
  name.className = "tab-name";
  name.textContent = id;
  row.appendChild(name);
  into.appendChild(row);
  rows[id] = row;
  attachDrag(row);
  stubPointerCapture(row);
}

/** Put the strip in the sidebar's scroller, `#tab-sections`, as the app holds it. */
function inSections(): HTMLElement {
  const sections = document.createElement("div");
  sections.id = "tab-sections";
  list.replaceWith(sections);
  sections.append(list);
  return sections;
}

/** `renderDOM`'s re-seat: ascending, and a row already in place is not touched. */
function harnessReproject(): void {
  committed.forEach((id, i) => {
    const row = rows[id] as HTMLElement;
    if (list.children[i] !== row) {
      list.insertBefore(row, list.children[i] ?? null);
    }
  });
}

const domOrder = (): string[] =>
  [...list.querySelectorAll<HTMLElement>("[data-tab-id]")].map((r) => r.dataset["tabId"] ?? "");

const mid = (row: HTMLElement): number => {
  const r = row.getBoundingClientRect();
  return r.top + r.height / 2;
};

const ghost = (): HTMLElement | null => document.querySelector(".tab-drag-ghost");

/** The strip holds its rows and nothing else: there is no slot element. */
function expectOnlyRows(): void {
  expect([...list.children].every((c) => (c as HTMLElement).dataset["tabId"] !== undefined)).toBe(
    true,
  );
  expect(list.children).toHaveLength(4);
}

/** Nothing of a drag survives: no ghost, no row marked as the slot, no held
 *  selection, no folded child, and the strip in `order`. */
function expectStripQuiet(order: string[]): void {
  expect(ghost(), "ghost").toBeNull();
  expect(list.querySelectorAll(".dragging"), "a row still marked as the slot").toHaveLength(0);
  expect(document.body.classList.contains("tab-dragging"), "body selection lock").toBe(false);
  expect(list.querySelectorAll("[data-drag-collapsed]"), "folded children").toHaveLength(0);
  expect(dragOwnsStrip(), "the drag still owns the strip").toBe(false);
  expectOnlyRows();
  expect(domOrder()).toEqual(order);
}

/** Whether a click on `on` now is swallowed: kept from `on` and its default prevented. It spends
 *  the drop's one click. */
function clickSwallowed(on: HTMLElement = list): boolean {
  const click = new MouseEvent("click", { bubbles: true, cancelable: true });
  let reached = false;
  const seen = (): void => {
    reached = true;
  };
  on.addEventListener("click", seen);
  on.dispatchEvent(click);
  on.removeEventListener("click", seen);
  expect(reached, "a click is either swallowed whole or left alone").toBe(!click.defaultPrevented);
  return !reached;
}

/** A drag the reader really made: press on `row`, travel past the threshold with
 *  the button held, far enough by default to cross a neighbour. Asserts the drag is
 *  live, so a case built on it cannot pass by never having started one. */
function startRealDrag(row: HTMLElement, toY: number = mid(row) + ROW_H * 2): void {
  row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
  row.dispatchEvent(ptr("pointermove", { clientY: toY, buttons: 1 }));
  expect(ghost(), "a real drag is live before the path under test fires").not.toBeNull();
}

beforeEach(() => {
  vi.mocked(announce).mockClear();
  committed = [...START];
  reorder = vi.fn((order: string[]): readonly string[] | null => {
    committed = order.flatMap((id) => (id === "a" ? ["a", "s"] : [id]));
    return order;
  });
  reproject = vi.fn(harnessReproject);
  setReorderCallback(reorder as unknown as (order: string[]) => readonly string[] | null);
  setReprojectCallback(reproject as unknown as () => void);
  // Keyboard DOWN: the steady frame every case but the dismissal one starts from.
  vv = fakeViewport(700, 0);
  vi.stubGlobal("visualViewport", vv);
  buildStrip();
});

afterEach(() => {
  // End a drag a case left live, then press, which ends a drop's click swallow, so no case
  // inherits another's. Browser Mode isolates per FILE, not per test.
  window.dispatchEvent(new Event("blur"));
  document.body.dispatchEvent(ptr("pointerdown"));
  expect(clickSwallowed(document.body), "a drop's click swallow outlived the next press").toBe(
    false,
  );
  const holder = list.parentElement;
  list.remove();
  if (holder !== document.body) {
    holder?.remove();
  }
  document.getElementById("kbd-input")?.remove();
  document.body.classList.remove("tab-dragging");
  vi.unstubAllGlobals();
});

describe("what may start a drag", () => {
  it("swallows no click initially", () => {
    expect(clickSwallowed()).toBe(false);
  });

  it("drags a mouse press that lands while the strip's scroller is scrolling", () => {
    const row = rows["b"] as HTMLElement;
    pressAfterScroll(inSections(), row, ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + ROW_H * 2, buttons: 1 }));
    expect(ghost()).not.toBeNull();
  });

  // The keyboard's blur closes the visual viewport offset, moving the row under a still mouse.
  it("starts no drag when a keyboard dismissal moves the layout under a still mouse", () => {
    const input = document.createElement("input");
    input.id = "kbd-input";
    document.body.appendChild(input);
    input.focus();
    vv.height = 400;
    vv.offsetTop = 300;

    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: 320, buttons: 1 }));

    // The dismissal: the frame closes and the reflow moves the row's own box. An
    // OWN property, never a prototype patch.
    vv.height = 700;
    vv.offsetTop = 0;
    row.getBoundingClientRect = (): DOMRect =>
      ({ top: 10, bottom: 10 + ROW_H, height: ROW_H, left: 0, width: 200 }) as DOMRect;
    vv.fire("resize");

    // The same point on the glass, reading 300px lower now the offset has gone.
    row.dispatchEvent(ptr("pointermove", { clientY: 20, buttons: 1 }));
    row.dispatchEvent(ptr("pointerup", { clientY: 20 }));

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
    expect(clickSwallowed()).toBe(false);
  });

  // The press is CANCELLED, never re-based: a re-based press lifts a row the reader
  // may no longer be pointing at. Nothing fires the viewport event here, so the move
  // handler is the only thing that can notice.
  it("needs a fresh press after the viewport moved: travel after the reflow starts no drag", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    vv.height = 400;
    vv.offsetTop = 300;
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + 1, buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + 40, buttons: 1 }));

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
  });

  // NEGATIVE CONTROL. Without it every case in this file passes with startDrag's
  // body emptied.
  it("still reorders on a drag the reader made, and folds the child while it runs", () => {
    const row = rows["b"] as HTMLElement;
    const aboveA = mid(rows["a"] as HTMLElement) - 1;
    // Two moves, as a real drag is: one crosses the threshold, the next steers.
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) - MOUSE_SLOP - 1, buttons: 1 }));

    expect(ghost(), "a ghost tracks the row while the drag runs").not.toBeNull();
    expect(rows["s"]?.hasAttribute("data-drag-collapsed"), "the child folds").toBe(true);

    row.dispatchEvent(ptr("pointermove", { clientY: aboveA, buttons: 1 }));
    row.dispatchEvent(ptr("pointerup", { clientY: aboveA }));

    expectStripQuiet(["b", "a", "s", "c"]);
    // Top-level ids only: what the tab store persists.
    expect(reorder.mock.calls).toEqual([[["b", "a", "c"]]]);
  });

  // A release the page never received: the button came up outside the window, or the
  // platform swallowed it. The arm survives that, so the HELD BUTTON is the only
  // thing left to tell a later hover from a drag — and no reflow can fake one.
  it("starts no drag from a hover move when the release was never delivered", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + 40, buttons: 0 }));

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
  });

  // A release the page DID see disarms whatever it landed on, so no later move can
  // resume that press.
  it("clears the arm on a release that landed off the row", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    document.body.dispatchEvent(ptr("pointerup", { clientY: 500 }));
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + 40, buttons: 1 }));

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
  });

  it("starts no drag from a move below the threshold", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: 100, buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientY: 100 + MOUSE_SLOP, buttons: 1 }));
    row.dispatchEvent(ptr("pointerup", { clientY: 100 + MOUSE_SLOP }));

    expectStripQuiet(START);
    expect(clickSwallowed()).toBe(false);
  });

  it("gives the window only passive pointermove listeners for a press and a drag", () => {
    // Why passive: the comment at `arm` in tabs-drag.ts.
    const add = vi.spyOn(window, "addEventListener");
    const row = rows["b"] as HTMLElement;
    startRealDrag(row);
    row.dispatchEvent(ptr("pointerup", { clientY: mid(row) }));
    const moves = add.mock.calls.filter(([type]) => type === "pointermove");
    add.mockRestore();
    expect(moves, "the press and the drag each listen for moves").toHaveLength(2);
    for (const [, , opts] of moves) {
      expect(typeof opts === "object" && opts.passive === true, "a blocking move listener").toBe(
        true,
      );
    }
  });

  it("does not arm from a press that started on the ×", () => {
    const row = rows["b"] as HTMLElement;
    const close = document.createElement("span");
    close.className = "tab-close";
    row.appendChild(close);

    close.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + 200, buttons: 1 }));

    expectStripQuiet(START);
  });
});

describe("the touch hold", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("starts a drag once the hold completes", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    expect(ghost(), "nothing before the hold elapses").toBeNull();
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost(), "the hold starts the drag").not.toBeNull();
  });

  it("does not start one when the press is released first", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(100);
    row.dispatchEvent(ptr("pointerup", { clientY: mid(row), pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).toBeNull();
  });

  // A hold whose baseline moved cannot be verified, so it asks for a fresh press
  // rather than starting a drag from a coordinate the reflow supplied.
  it("drops the hold when the viewport moved under it", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vv.height = 400;
    vv.offsetTop = 300;
    vv.fire("resize");
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).toBeNull();
    expect(reorder).not.toHaveBeenCalled();
  });

  // The viewport event is a trigger, and the geometry decides: `visualViewport`
  // fires `scroll` on an ordinary page scroll with nothing moved.
  it("keeps the hold through a viewport event that moved nothing", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vv.fire("scroll");
    window.dispatchEvent(new Event("resize"));
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).not.toBeNull();
  });

  // The live drag is judged against the frame at the PRESS: the hold's timer can run
  // after the geometry moved and before its viewport event is delivered.
  it("ends the drag when a viewport move from before the lift is reported after it", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vv.height = 400;
    vv.offsetTop = 300;
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost(), "the hold lifted before the event").not.toBeNull();

    vv.fire("resize");

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
  });

  it.each([
    {
      desc: "the window losing focus",
      fire: (): void => {
        window.dispatchEvent(new Event("blur"));
      },
    },
    {
      desc: "the page being hidden",
      fire: (): void => {
        vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
        document.dispatchEvent(new Event("visibilitychange"));
      },
    },
    {
      desc: "Escape",
      fire: (): void => {
        const key = new KeyboardEvent("keydown", { key: "Escape", cancelable: true });
        window.dispatchEvent(key);
        // No terminal sits under the sidebar, so the key is left to the page.
        expect(key.defaultPrevented).toBe(false);
      },
    },
  ])("drops the hold on $desc", ({ fire }) => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    fire();
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).toBeNull();
    expect(dragOwnsStrip()).toBe(false);
  });

  // Bubble phase on purpose: no terminal sits under this strip, so an Escape a page
  // handler consumed is not the gesture's (web-terminal-ui's strip takes it in capture).
  it("leaves an Escape the page consumed to the page, held or lifted", () => {
    const row = rows["b"] as HTMLElement;
    list.addEventListener("keydown", (e) => {
      e.stopPropagation();
    });
    const escape = (): KeyboardEvent =>
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));

    row.dispatchEvent(escape());
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost(), "the hold survived the consumed Escape").not.toBeNull();

    row.dispatchEvent(escape());
    expect(ghost(), "the drag survived the consumed Escape").not.toBeNull();

    const unconsumed = escape();
    window.dispatchEvent(unconsumed);
    expect(ghost(), "an Escape that reaches the window still ends it").toBeNull();
    expect(unconsumed.defaultPrevented).toBe(false);
  });

  it.each(["touch", "pen"] as const)(
    "lifts no row for a %s press that lands while the strip's scroller is scrolling",
    (pointerType) => {
      const row = rows["b"] as HTMLElement;
      pressAfterScroll(
        inSections(),
        row,
        ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType }),
      );
      vi.advanceTimersByTime(TOUCH_HOLD);
      expectStripQuiet(START);
    },
  );

  it("lifts a row for a touch that lands after the strip's scroller came to rest", () => {
    const row = rows["b"] as HTMLElement;
    pressAfterScroll(
      inSections(),
      row,
      ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }),
      SCROLLER_RESTED_MS,
    );
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).not.toBeNull();
  });

  it("keeps the hold when the strip's scroller scrolls under a still finger", () => {
    const sections = inSections();
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    sections.dispatchEvent(new Event("scroll"));
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).not.toBeNull();
  });

  it("lifts at the hold and not a millisecond before", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD - 1);
    expect(ghost()).toBeNull();
    vi.advanceTimersByTime(1);
    expect(ghost()).not.toBeNull();
  });

  // Travel during the hold is a scroll and stays the scroller's. A hold that ignored
  // travel would fire mid-swipe whenever the browser had not yet claimed the pan.
  it("gives a press that travels past the slop back to the scroller", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    row.dispatchEvent(
      ptr("pointermove", { clientY: mid(row) + TOUCH_SLOP + 1, buttons: 1, pointerType: "touch" }),
    );
    // Far past any hold, so the case cannot pass by the hold not having elapsed.
    vi.advanceTimersByTime(1000);
    expect(ghost()).toBeNull();
  });

  it("keeps the hold through a wobble at the slop", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    row.dispatchEvent(
      ptr("pointermove", { clientY: mid(row) + TOUCH_SLOP, buttons: 1, pointerType: "touch" }),
    );
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).not.toBeNull();
  });

  it("drops the hold when a second finger lands", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    (rows["c"] as HTMLElement).dispatchEvent(
      ptr("pointerdown", {
        pointerId: POINTER_ID + 1,
        isPrimary: false,
        pointerType: "touch",
        buttons: 1,
      }),
    );
    vi.advanceTimersByTime(1000);
    expect(ghost()).toBeNull();
  });

  // A slow tap lifts the row; letting go without travel is still the tap, which the row's own click
  // activates (`tabs-tap.touch.test.ts` taps for real). The lift put the pointer capture on the list,
  // so the release reaches the list, or the row when the capture never took; either way the drag
  // ends quietly and suppresses no click.
  it.each(["list", "row"] as const)(
    "ends a lifted hold released on the %s without travel and leaves its click alone",
    (on) => {
      const row = rows["b"] as HTMLElement;
      row.dispatchEvent(
        ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }),
      );
      vi.advanceTimersByTime(TOUCH_HOLD);
      expect(ghost()).not.toBeNull();
      (on === "list" ? list : row).dispatchEvent(
        ptr("pointerup", { clientY: mid(row) + TOUCH_SLOP, pointerType: "touch" }),
      );

      expect(ghost()).toBeNull();
      expectStripQuiet(START);
      expect(reorder).not.toHaveBeenCalled();
      expect(clickSwallowed()).toBe(false);
    },
  );

  it("commits a lifted hold that travelled", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    const aboveA = mid(rows["a"] as HTMLElement) - 1;
    row.dispatchEvent(ptr("pointermove", { clientY: aboveA, buttons: 1, pointerType: "touch" }));
    row.dispatchEvent(ptr("pointerup", { clientY: aboveA, pointerType: "touch" }));

    expect(reorder.mock.calls).toEqual([[["b", "a", "c"]]]);
    expect(clickSwallowed()).toBe(true);
  });

  // `touch-action` is decided at touchstart and pointer capture does not stop a
  // pan, so a lifted row's movement is kept from the scroller by cancelling it.
  it("cancels the native pan only once the row is lifted", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    const before = new Event("touchmove", { bubbles: true, cancelable: true });
    row.dispatchEvent(before);
    expect(before.defaultPrevented, "a pending press leaves the pan to the browser").toBe(false);

    vi.advanceTimersByTime(TOUCH_HOLD);
    const after = new Event("touchmove", { bubbles: true, cancelable: true });
    row.dispatchEvent(after);
    expect(after.defaultPrevented, "a lifted row owns the gesture").toBe(true);
  });

  it("yields an unmoved lift to the row's own long-press menu", () => {
    const row = rows["b"] as HTMLElement;
    const rowMenu = vi.fn();
    row.addEventListener("contextmenu", rowMenu);
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost(), "the hold lifted the row").not.toBeNull();
    const menu = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
    row.dispatchEvent(menu);

    expect(rowMenu).toHaveBeenCalledTimes(1);
    expect(menu.defaultPrevented).toBe(false);
    expectStripQuiet(START);
    expect(clickSwallowed()).toBe(false);
  });

  it("keeps a platform long-press menu from opening under a travelling row", () => {
    const row = rows["b"] as HTMLElement;
    const rowMenu = vi.fn();
    row.addEventListener("contextmenu", rowMenu);
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    row.dispatchEvent(
      ptr("pointermove", { clientY: mid(row) + TOUCH_SLOP + 1, buttons: 1, pointerType: "touch" }),
    );
    const menu = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
    row.dispatchEvent(menu);

    expect(menu.defaultPrevented).toBe(true);
    expect(rowMenu).not.toHaveBeenCalled();
    expect(ghost(), "the drag carries on").not.toBeNull();
  });

  // iOS WebKit fires no `contextmenu` for a long press, so the row's own hold timer asks instead.
  it("ends an unmoved lift for a menu the row's hold opens", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost(), "the hold lifted the row").not.toBeNull();

    expect(yieldDragToMenu()).toBe(true);
    expectStripQuiet(START);
    expect(clickSwallowed()).toBe(false);
  });

  it("refuses a held menu under a travelling row", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    row.dispatchEvent(
      ptr("pointermove", { clientY: mid(row) + TOUCH_SLOP + 1, buttons: 1, pointerType: "touch" }),
    );

    expect(yieldDragToMenu()).toBe(false);
    expect(ghost(), "the drag carries on").not.toBeNull();
  });

  it("lets a held menu open while no drag holds the strip", () => {
    expect(yieldDragToMenu()).toBe(true);
    expectStripQuiet(START);
  });

  // The lift folds `t` away, so a scroller at its end clamps and fires `scroll` under a still finger.
  it("opens a held row's menu on a scrolled strip whose lift folds a sub-tab", async () => {
    const style = document.createElement("style");
    style.textContent = tabsCss;
    const scroller = document.createElement("div");
    scroller.style.cssText = `position:absolute;top:0;left:0;width:200px;height:${String(ROW_H * 2)}px;overflow-y:auto`;
    const strip = document.createElement("div");
    stubPointerCapture(strip);
    for (const [id, child] of [
      ["p", false],
      ["q", false],
      ["t", true],
      ["u", false],
      ["v", false],
    ] as const) {
      const row = document.createElement("div");
      row.dataset["tabId"] = id;
      row.className = child ? "tab tab-child" : "tab";
      row.style.height = `${String(ROW_H)}px`;
      strip.append(row);
      attachDrag(row);
    }
    scroller.append(strip);
    document.head.append(style);
    document.body.append(scroller);
    try {
      scroller.scrollTop = scroller.scrollHeight;
      await new Promise((resolve) => {
        scroller.addEventListener("scroll", resolve, { once: true });
      });
      vi.useRealTimers();
      await new Promise((resolve) => {
        setTimeout(resolve, 150);
      });
      vi.useFakeTimers();
      const held = strip.querySelector<HTMLElement>('[data-tab-id="u"]') as HTMLElement;
      const open = vi.fn();
      bindContextPress(held, open, yieldDragToMenu);
      const clamped = new Promise((resolve) => {
        scroller.addEventListener("scroll", resolve, { once: true });
      });
      const at = { clientY: mid(held), buttons: 1, pointerType: "touch" };
      held.dispatchEvent(ptr("pointerdown", at));
      vi.advanceTimersByTime(TOUCH_HOLD);
      expect(
        strip.querySelector("[data-drag-collapsed]"),
        "the lift folded the sub-tab",
      ).not.toBeNull();
      await clamped;
      vi.advanceTimersByTime(500 - TOUCH_HOLD);
      expect(open).toHaveBeenCalledTimes(1);
      held.dispatchEvent(ptr("pointerup", { ...at, buttons: 0 }));
      expect(clickSwallowed(held), "the menu's lift click").toBe(true);
    } finally {
      scroller.remove();
      style.remove();
    }
  });

  // The lift folds `s` above `b`, so the pen's long press lands its `contextmenu` on `c`.
  it("opens a pen-held row's menu from a contextmenu that lands on the row the lift's fold moved under the pen", () => {
    const style = document.createElement("style");
    style.textContent = tabsCss;
    document.head.append(style);
    try {
      // The strip's inline `display` would outrank the fold's `display: none`.
      (rows["s"] as HTMLElement).style.removeProperty("display");
      const b = rows["b"] as HTMLElement;
      const c = rows["c"] as HTMLElement;
      const openB = vi.fn();
      const openC = vi.fn();
      bindContextPress(b, openB, yieldDragToMenu);
      bindContextPress(c, openC, yieldDragToMenu);
      const at = { clientX: 20, clientY: mid(b), pointerType: "pen" };
      b.dispatchEvent(ptr("pointerdown", { ...at, buttons: 1 }));
      vi.advanceTimersByTime(TOUCH_HOLD);
      const box = c.getBoundingClientRect();
      expect(
        box.top <= at.clientY && at.clientY < box.bottom,
        "the fold moved c under the pen",
      ).toBe(true);
      c.dispatchEvent(
        new PointerEvent("contextmenu", {
          ...at,
          pointerId: POINTER_ID,
          bubbles: true,
          cancelable: true,
        }),
      );
      expect(openC).not.toHaveBeenCalled();
      expect(openB).toHaveBeenCalledTimes(1);
      expect(openB).toHaveBeenCalledWith(at.clientX, at.clientY);
      b.dispatchEvent(ptr("pointerup", at));
      expect(clickSwallowed(b), "the menu's lift click").toBe(true);
    } finally {
      style.remove();
    }
  });
});

// The activation contract every gesture in this file is measured against, and the
// reorder timings the preview runs on.
describe("activation per pointer type", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("holds touch and pen for 150ms within 8px, and starts a mouse on 5px of travel", () => {
    expect(TOUCH_DRAG).toEqual({ holdMs: 150, slopPx: 8 });
    expect(PEN_DRAG).toEqual({ holdMs: 150, slopPx: 8 });
    expect(MOUSE_DRAG).toEqual({ holdMs: 0, slopPx: 5 });
    expect(pointerDragActivation("touch")).toBe(TOUCH_DRAG);
    expect(pointerDragActivation("pen")).toBe(PEN_DRAG);
    expect(pointerDragActivation("mouse")).toBe(MOUSE_DRAG);
    // An unknown pointer takes the rules that cannot hijack a scroll.
    expect(pointerDragActivation("")).toBe(TOUCH_DRAG);
  });

  it("carries the reorder timings and the slide", () => {
    expect({
      REORDER_STILL_MS,
      REORDER_REST_MS,
      REORDER_MOVE_EPS_PX,
      REORDER_SHIFT_TRANS,
      REORDER_SETTLE_MS,
      REORDER_SLOT_FADE_MS,
    }).toEqual({
      REORDER_STILL_MS: 50,
      REORDER_REST_MS: 450,
      REORDER_MOVE_EPS_PX: 3,
      REORDER_SHIFT_TRANS: "translate 0.2s cubic-bezier(0.2, 0, 0, 1)",
      REORDER_SETTLE_MS: 300,
      REORDER_SLOT_FADE_MS: 300,
    });
  });

  it("measures travel as a strict Euclidean distance against the rule", () => {
    expect(exceedsSlop(5, 0, MOUSE_DRAG)).toBe(false);
    expect(exceedsSlop(4, 4, MOUSE_DRAG)).toBe(true);
    expect(exceedsSlop(8, 0, TOUCH_DRAG)).toBe(false);
    expect(exceedsSlop(0, -8, TOUCH_DRAG)).toBe(false);
    expect(exceedsSlop(6, 6, TOUCH_DRAG)).toBe(true);
  });

  it("starts a mouse drag on diagonal travel past the distance", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientX: 10, clientY: mid(row), buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientX: 14, clientY: mid(row) + 4, buttons: 1 }));
    expect(ghost()).not.toBeNull();
  });

  it("never lifts a still mouse on time alone", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    vi.advanceTimersByTime(1000);
    expect(ghost()).toBeNull();
  });

  it("gives a pen the touch hold rather than the mouse distance", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "pen" }));
    row.dispatchEvent(
      ptr("pointermove", { clientY: mid(row) + MOUSE_SLOP + 1, buttons: 1, pointerType: "pen" }),
    );
    expect(ghost(), "travel a mouse would drag on").toBeNull();
    vi.advanceTimersByTime(PEN_DRAG.holdMs);
    expect(ghost(), "the hold lifts it").not.toBeNull();
  });

  it("gives an unknown pointer type the touch hold", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost()).not.toBeNull();
  });
});

describe("noteRestSample", () => {
  it("never calls the first sample still", () => {
    const rest = { at: null, movedAt: 0 };
    expect(noteRestSample(rest, 100, 1000)).toBe(false);
    expect(rest).toEqual({ at: 100, movedAt: 1000 });
  });

  it("calls a pointer still only once it has stayed within the tremor for 50ms", () => {
    const rest = { at: null, movedAt: 0 };
    noteRestSample(rest, 100, 1000);
    expect(noteRestSample(rest, 101, 1049)).toBe(false);
    expect(noteRestSample(rest, 101, 1050)).toBe(true);
  });

  it("restarts the clock on a move past the tremor", () => {
    const rest = { at: null, movedAt: 0 };
    noteRestSample(rest, 100, 1000);
    expect(noteRestSample(rest, 104, 1060)).toBe(false);
    expect(noteRestSample(rest, 104, 1100)).toBe(false);
    expect(noteRestSample(rest, 104, 1110)).toBe(true);
  });

  it("counts exactly the tremor as still", () => {
    const rest = { at: null, movedAt: 0 };
    noteRestSample(rest, 100, 1000);
    expect(noteRestSample(rest, 100 + REORDER_MOVE_EPS_PX, 1050)).toBe(true);
  });
});

describe("the strip a drag leaves behind", () => {
  it("starts a drag when a fast press leaves the row in one move", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    // A mouse has no implicit capture, so the next move lands wherever it now is.
    document.body.dispatchEvent(ptr("pointermove", { clientY: mid(row) + 80, buttons: 1 }));
    expect(ghost()).not.toBeNull();
  });

  it("reports no order for a drop that crossed nothing", () => {
    const row = rows["b"] as HTMLElement;
    startRealDrag(row, mid(row) + MOUSE_SLOP + 1);
    document.body.dispatchEvent(ptr("pointerup", { clientY: mid(row) + MOUSE_SLOP + 1 }));

    expect(reorder).not.toHaveBeenCalled();
    expect(clickSwallowed(), "it was still a drag's release").toBe(true);
  });

  it("keeps keyboard focus on the row it dropped", () => {
    const row = rows["b"] as HTMLElement;
    row.tabIndex = 0;
    row.focus();
    const aboveA = mid(rows["a"] as HTMLElement) - 1;
    startRealDrag(row, aboveA);
    document.body.dispatchEvent(ptr("pointerup", { clientY: aboveA }));

    expect(domOrder()).toEqual(["b", "a", "s", "c"]);
    expect(document.activeElement).toBe(row);
  });

  it("locks text selection across the page for the life of the drag", () => {
    startRealDrag(rows["b"] as HTMLElement);
    expect(document.body.classList.contains("tab-dragging")).toBe(true);
    // Safari through 27 parses only the prefixed form.
    const rule = /\.tab-dragging\s*\{([^}]*)\}/u.exec(shellCss)?.[1] ?? "";
    expect(rule).toMatch(/-webkit-user-select:\s*none/u);
    expect(rule).toMatch(/(^|[^-])user-select:\s*none/u);
  });

  it("holds the strip from the lift until the drag ends", () => {
    expect(dragOwnsStrip()).toBe(false);
    startRealDrag(rows["b"] as HTMLElement);
    expect(dragOwnsStrip()).toBe(true);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    expect(dragOwnsStrip()).toBe(false);
  });

  it("is over before the projection hears about the drop", () => {
    let ownedAtCallback: boolean | null = null;
    reorder.mockImplementation((order: string[]) => {
      ownedAtCallback = dragOwnsStrip();
      committed = order.flatMap((id) => (id === "a" ? ["a", "s"] : [id]));
    });
    const row = rows["b"] as HTMLElement;
    const aboveA = mid(rows["a"] as HTMLElement) - 1;
    startRealDrag(row, aboveA);
    row.dispatchEvent(ptr("pointerup", { clientY: aboveA }));
    expect(ownedAtCallback).toBe(false);
  });
});

// The real stylesheet, because the slot's size, the rows' slide and the hit-testing
// are geometry it produces.
describe("the dragged row as the slot, against the real stylesheet", () => {
  let style: HTMLStyleElement;

  beforeEach(() => {
    vi.useFakeTimers();
    style = document.createElement("style");
    style.textContent = `:root { --btn-h: ${String(ROW_H)}px; --dur-micro: 100ms; --dur-enter: 250ms; --ease-standard: linear; --ease-enter: linear; } *, *::before, *::after { box-sizing: border-box; } ${shellCss}`;
    document.head.appendChild(style);
  });

  afterEach(() => {
    style.remove();
    vi.useRealTimers();
  });

  it.each(["mouse", "touch"])(
    "keeps the %s-dragged row at full height as the slot, with no slot element",
    (pointerType) => {
      const row = rows["b"] as HTMLElement;
      const height = row.offsetHeight;
      row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType }));
      vi.advanceTimersByTime(TOUCH_HOLD);
      row.dispatchEvent(ptr("pointermove", { clientY: 1, buttons: 1, pointerType }));
      expect(ghost()).not.toBeNull();

      expect(row.classList.contains("dragging")).toBe(true);
      expect(row.offsetHeight).toBe(height);
      expect(getComputedStyle(row).borderTopStyle).toBe("dashed");
      expect(getComputedStyle(row.querySelector(".tab-name") as HTMLElement).opacity).toBe("0");
      expectOnlyRows();

      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(domOrder()[0], "the row itself moved to the slot").toBe("b");
      expectOnlyRows();
    },
  );

  it("moves the dragged row, not a separate element, when the slot opens", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, mid(rows["a"] as HTMLElement) - 1);
    expect(domOrder(), "sweeping moves nothing").toEqual(START);
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(domOrder()).toEqual(["c", "a", "s", "b"]);
    expect(row.classList.contains("tab-slotted"), "the slot announces itself").toBe(true);
    vi.advanceTimersByTime(REORDER_SLOT_FADE_MS);
    expect(row.classList.contains("tab-slotted")).toBe(false);
  });

  // A slide's inline transition overrides the row's own, so every displaced row is
  // handed back to the stylesheet once the slide has had time to finish; and the
  // slide must actually run, which needs its inverted start committed first.
  it("slides every displaced row and hands each back after REORDER_SETTLE_MS", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, mid(rows["a"] as HTMLElement) - 1);
    vi.advanceTimersByTime(REORDER_STILL_MS);
    for (const id of ["a", "b"]) {
      const r = rows[id] as HTMLElement;
      expect(r.style.translate, `${id} starts its slide`).not.toBe("");
      expect(r.style.transition, id).toBe(REORDER_SHIFT_TRANS);
    }
    vi.advanceTimersByTime(REORDER_SETTLE_MS);
    for (const c of list.children) {
      const r = c as HTMLElement;
      expect(r.style.transition, r.dataset["tabId"]).toBe("");
      expect(r.style.translate, r.dataset["tabId"]).toBe("");
    }
  });

  // A row mid-slide is DRAWN at its old slot; hit-testing that drawn rect lets the
  // preview's own motion move the target, and the slot flips back and forth.
  it("aims against layout offsets while a slide is drawing rows elsewhere", () => {
    const row = rows["c"] as HTMLElement;
    const b = rows["b"] as HTMLElement;
    const bMid = mid(b);
    startRealDrag(row, mid(row) - MOUSE_SLOP - 1);
    row.dispatchEvent(ptr("pointermove", { clientY: bMid - 5, buttons: 1 }));
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(row.nextElementSibling, "the slot opened above b").toBe(b);

    // Inside the slot just opened, and below where b is still being drawn from.
    row.dispatchEvent(ptr("pointermove", { clientY: bMid + 5, buttons: 1 }));
    vi.advanceTimersByTime(REORDER_STILL_MS * 2);
    expect(row.nextElementSibling, "the slot stays put").toBe(b);
  });

  it("skips the slide under reduced motion", () => {
    vi.stubGlobal(
      "matchMedia",
      (q: string): MediaQueryList =>
        ({ matches: q.includes("prefers-reduced-motion"), media: q }) as MediaQueryList,
    );
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, mid(rows["a"] as HTMLElement) - 1);
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(domOrder()).toEqual(["c", "a", "s", "b"]);
    for (const c of list.children) {
      expect((c as HTMLElement).style.translate, (c as HTMLElement).dataset["tabId"]).toBe("");
    }
  });
});

// A moving pointer rearranges nothing, a stopped one opens the slot, and a release
// decides by position at once.
describe("sweep, rest, drop", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  const aboveA = (): number => mid(rows["a"] as HTMLElement) - 1;

  it("rearranges nothing while the pointer sweeps", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, mid(row) - MOUSE_SLOP - 1);
    for (const y of [70, 50, 30, 10]) {
      row.dispatchEvent(ptr("pointermove", { clientY: y, buttons: 1 }));
      vi.advanceTimersByTime(REORDER_STILL_MS - 10);
    }
    expect(domOrder()).toEqual(START);
    expect(vi.mocked(announce)).not.toHaveBeenCalled();
  });

  // A still pointer sends no pointermove; the tick re-reports it.
  it("opens the slot at rest via the still tick, and says so", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, mid(row) - MOUSE_SLOP - 1);
    row.dispatchEvent(ptr("pointermove", { clientY: aboveA(), buttons: 1 }));
    vi.advanceTimersByTime(REORDER_STILL_MS - 1);
    expect(row.nextElementSibling).not.toBe(rows["a"]);
    vi.advanceTimersByTime(1);
    expect(row.nextElementSibling).toBe(rows["a"]);
    expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Drop position 1");
  });

  it("does not let a resting hand's tremor push the slot out", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, mid(row) - MOUSE_SLOP - 1);
    row.dispatchEvent(ptr("pointermove", { clientY: aboveA(), buttons: 1 }));
    vi.advanceTimersByTime(REORDER_STILL_MS / 2);
    row.dispatchEvent(ptr("pointermove", { clientX: 2, clientY: aboveA() - 2, buttons: 1 }));
    vi.advanceTimersByTime(REORDER_STILL_MS / 2);
    expect(row.nextElementSibling).toBe(rows["a"]);
  });

  it("falls back to the rest net when the tick is starved", () => {
    const tick = vi
      .spyOn(globalThis, "setInterval")
      .mockImplementation(() => 0 as unknown as ReturnType<typeof setInterval>);
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, aboveA());
    vi.advanceTimersByTime(REORDER_REST_MS - 1);
    expect(domOrder(), "nothing before the net").toEqual(START);
    vi.advanceTimersByTime(1);
    expect(row.nextElementSibling).toBe(rows["a"]);
    tick.mockRestore();
  });

  it("commits where the release lands without waiting for rest", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, aboveA());
    row.dispatchEvent(ptr("pointerup", { clientY: aboveA() }));
    expect(reorder.mock.calls).toEqual([[["c", "a", "b"]]]);
    expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved c to position 1");
  });

  // The projection can undo a drop: what it applied is what the
  // reader hears, and the rows slide back rather than jump.
  it("announces a drop the projection refused as cancelled and slides the row home", () => {
    reorder.mockImplementation((): readonly string[] | null => null);
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, aboveA());
    vi.advanceTimersByTime(REORDER_STILL_MS);
    vi.advanceTimersByTime(REORDER_SETTLE_MS);
    expect(domOrder(), "the preview moved the row").toEqual(["c", "a", "s", "b"]);
    row.dispatchEvent(ptr("pointerup", { clientY: aboveA() }));

    expect(reorder).toHaveBeenCalledTimes(1);
    expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Move cancelled");
    expectStripQuiet(START);
    expect(row.style.translate, "the row slides back from the slot").not.toBe("");
  });

  it("announces the position the projection applied, not the previewed one", () => {
    reorder.mockImplementation((): readonly string[] | null => {
      committed = ["a", "s", "c", "b"];
      return ["a", "c", "b"];
    });
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, aboveA());
    vi.advanceTimersByTime(REORDER_STILL_MS);
    vi.advanceTimersByTime(REORDER_SETTLE_MS);
    row.dispatchEvent(ptr("pointerup", { clientY: aboveA() }));

    expect(reorder.mock.calls).toEqual([[["c", "a", "b"]]]);
    expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved c to position 2");
    expect(domOrder()).toEqual(["a", "s", "c", "b"]);
    expect(row.style.translate, "the row slides into its applied place").not.toBe("");
  });

  // The release flushes: a rest net armed before it must not commit a slot after.
  it("flushes on release and leaves no rest net behind", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, aboveA());
    row.dispatchEvent(ptr("pointermove", { clientY: mid(rows["b"] as HTMLElement), buttons: 1 }));
    row.dispatchEvent(ptr("pointerup", { clientY: aboveA() }));
    vi.advanceTimersByTime(REORDER_REST_MS * 2);
    expect(reorder.mock.calls).toEqual([[["c", "a", "b"]]]);
    expect(domOrder()).toEqual(["c", "a", "s", "b"]);
    expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved c to position 1");
  });

  // An HTML5 drop outside its target is refused and the strip reverts; a release
  // over the transcript is the same gesture here.
  it("reverts a release outside the strip", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, aboveA());
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(domOrder(), "the preview moved the row").toEqual(["c", "a", "s", "b"]);
    document.body.dispatchEvent(ptr("pointerup", { clientX: 400, clientY: aboveA() }));

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
    expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Move cancelled");
    expect(clickSwallowed(), "it was still a drag's release").toBe(true);
  });

  it("re-projects the committed order on a cancel and slides the row home", () => {
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, aboveA());
    vi.advanceTimersByTime(REORDER_STILL_MS);
    vi.advanceTimersByTime(REORDER_SETTLE_MS);
    reproject.mockClear();
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));

    expect(reproject).toHaveBeenCalledTimes(1);
    expectStripQuiet(START);
    expect(row.style.translate, "the row slides back from the slot").not.toBe("");
    expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Move cancelled");
  });

  it("says nothing on a cancel that previewed no move", () => {
    startRealDrag(rows["b"] as HTMLElement, mid(rows["b"] as HTMLElement) + MOUSE_SLOP + 1);
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    expect(vi.mocked(announce)).not.toHaveBeenCalled();
  });

  // The preview moves the parent alone, so a parent taken down the strip and back
  // ends with its folded child in front of it: an unchanged drop still re-projects.
  it("re-seats a dragged parent's sub-tab behind it on an unchanged drop", () => {
    const row = rows["a"] as HTMLElement;
    startRealDrag(row, mid(row) + MOUSE_SLOP + 1);
    row.dispatchEvent(ptr("pointermove", { clientY: 100, buttons: 1 }));
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(domOrder()).toEqual(["s", "b", "a", "c"]);
    row.dispatchEvent(ptr("pointermove", { clientY: 5, buttons: 1 }));
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(domOrder(), "the parent is back, its child is not").toEqual(["s", "a", "b", "c"]);
    row.dispatchEvent(ptr("pointerup", { clientY: 5 }));

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
  });

  // Edge auto-scroll is not a thing this strip does; the reader scrolls the list, and
  // the next rest aims against where the rows are now.
  it("re-aims the slot at the next rest after a wheel scroll of the list", () => {
    list.style.height = `${String(ROW_H * 2)}px`;
    list.style.overflowY = "auto";
    const row = rows["a"] as HTMLElement;
    startRealDrag(row, mid(row) + MOUSE_SLOP + 1);
    vi.advanceTimersByTime(REORDER_STILL_MS * 2);
    expect(domOrder(), "still over its own slot").toEqual(START);

    list.scrollTop = ROW_H * 2;
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(row.nextElementSibling, "the slot followed the scrolled rows").toBe(rows["c"]);
  });

  // `#tab-list` is unpositioned in the app, so a row's offsets are measured from an
  // ancestor and the list's own offset has to come off.
  it("hit-tests an unpositioned list through its offset parent", () => {
    const frame = document.createElement("div");
    frame.style.cssText = "position:absolute;top:0;left:0;width:200px;padding-top:40px";
    list.style.position = "static";
    document.body.appendChild(frame);
    frame.appendChild(list);
    const row = rows["c"] as HTMLElement;
    startRealDrag(row, mid(row) - MOUSE_SLOP - 1);
    // Below a's midpoint and above b's in the list's own frame: 40px off would
    // read it as above a.
    row.dispatchEvent(
      ptr("pointermove", { clientY: mid(rows["s"] as HTMLElement) + 5, buttons: 1 }),
    );
    vi.advanceTimersByTime(REORDER_STILL_MS);
    expect(row.nextElementSibling).toBe(rows["b"]);
  });
});

// The release of a drag that moved is not a click on whatever the drop left under the pointer.
// The mouse drag is pointer-driven here, so its release fires a click as a touch's does.
describe("the click a drop's release fires", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  function touchDrag(row: HTMLElement, toY: number): void {
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    row.dispatchEvent(ptr("pointermove", { clientY: toY, buttons: 1, pointerType: "touch" }));
  }

  it("swallows the one click a moved mouse drag's release fires", () => {
    startRealDrag(rows["b"] as HTMLElement);
    document.body.dispatchEvent(ptr("pointerup", { clientY: 110 }));

    expect(clickSwallowed(), "the release's own click").toBe(true);
    expect(clickSwallowed(), "the next click is the reader's").toBe(false);
  });

  it("swallows the one click a moved touch drag's release fires", () => {
    const row = rows["b"] as HTMLElement;
    touchDrag(row, mid(row) + ROW_H * 2);
    row.dispatchEvent(ptr("pointerup", { clientY: mid(row) + ROW_H * 2, pointerType: "touch" }));

    expect(clickSwallowed(), "the release's own click").toBe(true);
    expect(clickSwallowed(), "the next click is the reader's").toBe(false);
  });

  // A platform that takes the gesture over can still emit the trailing click.
  it("swallows the one click after a moved drag ends in pointercancel", () => {
    const row = rows["b"] as HTMLElement;
    touchDrag(row, mid(row) + ROW_H * 2);
    window.dispatchEvent(ptr("pointercancel", { pointerType: "touch" }));

    expectStripQuiet(START);
    expect(clickSwallowed(), "the cancel's trailing click").toBe(true);
    expect(clickSwallowed(), "the next click is the reader's").toBe(false);
  });

  it("swallows nothing after an unmoved press ends in pointercancel", () => {
    const row = rows["b"] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }));
    vi.advanceTimersByTime(TOUCH_HOLD);
    expect(ghost(), "the hold lifted the row").not.toBeNull();
    window.dispatchEvent(ptr("pointercancel", { pointerType: "touch" }));

    expectStripQuiet(START);
    expect(clickSwallowed()).toBe(false);
  });

  // A release's own click comes before any new press, so a press means it never came.
  it.each([
    { on: "another row", press: (): HTMLElement => rows["c"] as HTMLElement },
    {
      on: "a row's ×",
      press: (): HTMLElement => {
        const close = document.createElement("span");
        close.className = "tab-close";
        (rows["c"] as HTMLElement).appendChild(close);
        return close;
      },
    },
    { on: "the page outside the strip", press: (): HTMLElement => document.body },
  ])("ends the window at a press on $on after a release that fired no click", ({ press }) => {
    startRealDrag(rows["b"] as HTMLElement);
    document.body.dispatchEvent(ptr("pointerup", { clientY: 110 }));
    const target = press();
    target.dispatchEvent(ptr("pointerdown", { clientY: 5, buttons: 1 }));
    target.dispatchEvent(ptr("pointerup", { clientY: 5 }));

    expect(clickSwallowed(target), "the press's own click").toBe(false);
  });

  it.each([
    { after: DROP_CLICK_SWALLOW_MS - 1, swallowed: true },
    { after: DROP_CLICK_SWALLOW_MS, swallowed: false },
  ])(
    "ends the window $after ms after the release: swallowed $swallowed",
    ({ after, swallowed }) => {
      startRealDrag(rows["b"] as HTMLElement);
      document.body.dispatchEvent(ptr("pointerup", { clientY: 110 }));
      vi.advanceTimersByTime(after);

      expect(clickSwallowed()).toBe(swallowed);
    },
  );
});

// Every one of these has to leave the strip in a settled state, because the report
// is that the stuck drag got WORSE with each further click. A cancel additionally
// dispatches no order: `reorderTabs` is a server mutation.
describe("ending a live drag", () => {
  it("commits a release over the strip that the dragged row never received", () => {
    startRealDrag(rows["b"] as HTMLElement);
    document.body.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: 110 }));

    expect(reorder).toHaveBeenCalledTimes(1);
    expect(clickSwallowed(), "the release that ended the gesture is swallowed").toBe(true);
    expect(ghost()).toBeNull();
  });

  it.each([
    {
      desc: "a pointercancel on the window",
      fire: (): void => {
        window.dispatchEvent(ptr("pointercancel", { clientY: 500 }));
      },
      handled: true,
    },
    {
      // Reaching this listener with a live drag means capture was lost with no
      // release, so there is nothing to swallow.
      desc: "a lostpointercapture on the strip",
      fire: (): void => {
        list.dispatchEvent(new PointerEvent("lostpointercapture", { bubbles: true }));
      },
      handled: false,
    },
    {
      desc: "Escape",
      fire: (): void => {
        window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
      },
      handled: false,
    },
    {
      desc: "the window losing focus",
      fire: (): void => {
        window.dispatchEvent(new Event("blur"));
      },
      handled: false,
    },
    {
      desc: "the page being hidden",
      fire: (): void => {
        vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
        document.dispatchEvent(new Event("visibilitychange"));
      },
      handled: false,
    },
  ])("cancels on $desc, committing nothing", ({ fire, handled }) => {
    startRealDrag(rows["b"] as HTMLElement);
    fire();

    expectStripQuiet(START);
    expect(reorder, "a cancel sends no order").not.toHaveBeenCalled();
    // A cancel with no release of its own must not swallow the NEXT gesture's,
    // which is the "breaks further" half of the report.
    expect(clickSwallowed()).toBe(handled);
  });

  // The row's implicit touch capture ends when the strip takes the capture over;
  // that loss bubbles to the strip and is not the drag's.
  it("survives a lostpointercapture that bubbles up from a row", () => {
    startRealDrag(rows["b"] as HTMLElement);
    rows["b"]?.dispatchEvent(new PointerEvent("lostpointercapture", { bubbles: true }));
    expect(ghost(), "the drag is still live").not.toBeNull();
  });

  it("cancels on a fresh pointerdown, leaving the new row free to activate", () => {
    startRealDrag(rows["b"] as HTMLElement);
    (rows["c"] as HTMLElement).dispatchEvent(
      ptr("pointerdown", { clientY: mid(rows["c"] as HTMLElement), buttons: 1 }),
    );

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
    expect(clickSwallowed(), "the new row's own release is not suppressed").toBe(false);
  });

  it("cancels into the pre-drag state when the viewport resizes mid-gesture", () => {
    startRealDrag(rows["b"] as HTMLElement);
    vv.height = 400;
    vv.offsetTop = 300;
    vv.fire("resize");

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
    expect(clickSwallowed()).toBe(false);
  });

  // The subscription is a TRIGGER, not a decision: `visualViewport` fires `scroll`
  // on an ordinary page scroll with the geometry unchanged.
  it("survives a viewport event that moved nothing", () => {
    startRealDrag(rows["b"] as HTMLElement);
    vv.fire("scroll");
    window.dispatchEvent(new Event("resize"));

    expect(ghost(), "the drag is still live").not.toBeNull();
    expect(reorder).not.toHaveBeenCalled();
  });

  // `setPointerCapture` can throw for an inactive pointer, so it is asked LAST; the stub ends the drag
  // inside that call, possible only if recovery is already wired.
  it("wires every recovery path before it asks for pointer capture", () => {
    const row = rows["b"] as HTMLElement;
    let endableAtCaptureTime = false;
    list.setPointerCapture = (): void => {
      window.dispatchEvent(new Event("blur"));
      endableAtCaptureTime = ghost() === null;
    };
    row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
    row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + 40, buttons: 1 }));

    expect(endableAtCaptureTime).toBe(true);
    expectStripQuiet(START);
  });

  it("is idempotent across paths that fire in one turn", () => {
    startRealDrag(rows["b"] as HTMLElement);
    window.dispatchEvent(new Event("blur"));
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    document.dispatchEvent(new Event("visibilitychange"));
    window.dispatchEvent(ptr("pointercancel", { clientY: 500 }));

    expectStripQuiet(START);
    expect(reorder).not.toHaveBeenCalled();
    expect(clickSwallowed(), "a spent drag is not re-ended by a later release").toBe(false);
  });
});

/** The sectioned column, as `index.html` holds it: `#tab-sections` scrolls and holds
 *  `#open-section` (the harness strip), `#pinned-section` (p and q), `#bot-section` (x) and
 *  `#history-section`, each under a 30px header, then empty tail down to 500px. */
describe("a strip split into sections", () => {
  let sections: HTMLElement;
  let openHead: HTMLElement;
  let pinnedSection: HTMLElement;
  let pinnedList: HTMLElement;
  let pinnedHead: HTMLElement;
  let botList: HTMLElement;
  let botHead: HTMLElement;
  let historySection: HTMLElement;
  let historyHead: HTMLElement;
  let transcript: HTMLElement;
  let committedPinned: string[];
  let committedBots: string[];
  let move: ReturnType<typeof vi.fn>;
  let closeDrop: ReturnType<typeof vi.fn>;

  function sectionOf(
    id: string,
    into: HTMLElement,
    name: string,
    drop?: { readonly kind: string; readonly label: string },
  ): HTMLElement {
    const section = document.createElement("section");
    section.id = id;
    section.className = "side-section";
    if (drop !== undefined) {
      section.dataset["drop"] = drop.kind;
      section.dataset["dropLabel"] = drop.label;
    }
    const head = document.createElement("h2");
    head.className = "side-section-h";
    head.style.cssText = `margin:0;height:${String(ROW_H)}px`;
    const label = document.createElement("span");
    label.className = "side-section-name";
    label.textContent = name;
    head.append(label);
    section.append(head, into);
    return section;
  }

  /** `renderDOM`'s per-list re-seat, from each list's committed order. */
  function reseat(into: HTMLElement, order: readonly string[]): void {
    order.forEach((id, i) => {
      const row = rows[id] as HTMLElement;
      if (into.children[i] !== row) {
        into.insertBefore(row, into.children[i] ?? null);
      }
    });
  }

  const orderOf = (into: HTMLElement): string[] =>
    [...into.children].map((r) => (r as HTMLElement).dataset["tabId"] ?? "");
  const pinnedOrder = (): string[] => orderOf(pinnedList);
  const tailY = 450;
  const targets = (): string[] =>
    [...sections.querySelectorAll<HTMLElement>(".side-section-h[data-drop-target]")].map(
      (h) => h.dataset["dropTarget"] ?? "",
    );

  function build(withPinned: boolean): void {
    sections = document.createElement("div");
    sections.id = "tab-sections";
    sections.style.cssText =
      "position:absolute;top:0;left:0;width:200px;height:500px;overflow-y:auto";
    list.style.cssText = "display:block";
    pinnedList = document.createElement("div");
    pinnedList.id = "pinned-list";
    pinnedList.className = "side-section-list";
    pinnedList.style.cssText = "display:block";
    stubPointerCapture(pinnedList);
    if (withPinned) {
      addRow(pinnedList, "p");
      addRow(pinnedList, "q");
    }
    botList = document.createElement("div");
    botList.id = "bot-list";
    botList.className = "side-section-list";
    botList.style.cssText = "display:block";
    stubPointerCapture(botList);
    addRow(botList, "x");
    const openSection = sectionOf("open-section", list, "Open", {
      kind: "tabs",
      label: "Unpin tab",
    });
    openHead = openSection.firstElementChild as HTMLElement;
    pinnedSection = sectionOf("pinned-section", pinnedList, "Pinned", {
      kind: "tabs",
      label: "Pin tab",
    });
    pinnedSection.hidden = !withPinned;
    pinnedHead = pinnedSection.firstElementChild as HTMLElement;
    const botSection = sectionOf("bot-section", botList, "Bots");
    botHead = botSection.firstElementChild as HTMLElement;
    historySection = sectionOf("history-section", document.createElement("ul"), "History", {
      kind: "close",
      label: "Close tab",
    });
    historyHead = historySection.firstElementChild as HTMLElement;
    sections.append(openSection, pinnedSection, botSection, historySection);
    document.body.appendChild(sections);
    transcript = document.createElement("div");
    transcript.style.cssText =
      "position:absolute;top:0;left:300px;width:200px;height:100px;overflow-y:auto";
    document.body.appendChild(transcript);
    committedPinned = pinnedOrder();
    committedBots = ["x"];
    reorder.mockImplementation((order: string[]): readonly string[] | null => {
      if (order.includes("x")) {
        committedBots = order;
      } else if (order.includes("p")) {
        committedPinned = order;
      } else {
        committed = order.flatMap((id) => (id === "a" ? ["a", "s"] : [id]));
      }
      return order;
    });
    move = vi.fn((id: string, into: HTMLElement, order: string[]): readonly string[] | null => {
      committed = committed.filter((r) => r !== id);
      committedPinned = committedPinned.filter((r) => r !== id);
      if (into === pinnedList) {
        committedPinned = order;
      } else {
        committed = order.flatMap((r) => (r === "a" ? ["a", "s"] : [r]));
      }
      return order;
    });
    closeDrop = vi.fn();
    setMoveCallback(
      move as unknown as (
        id: string,
        into: HTMLElement,
        order: string[],
      ) => readonly string[] | null,
    );
    setCloseCallback(closeDrop as unknown as (id: string) => void);
    reproject.mockImplementation(() => {
      reseat(list, committed);
      reseat(pinnedList, committedPinned);
      reseat(botList, committedBots);
    });
  }

  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    // Ends a drag a failed case left live while its sections are still in the page.
    window.dispatchEvent(new Event("blur"));
    vi.useRealTimers();
    sections.remove();
    transcript.remove();
  });

  describe("the release hit test", () => {
    const aboveA = (): number => mid(rows["a"] as HTMLElement) - 1;

    function previewToTop(): void {
      const row = rows["c"] as HTMLElement;
      startRealDrag(row, aboveA());
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(domOrder(), "the preview moved the row").toEqual(["c", "a", "s", "b"]);
    }

    it.each([
      { over: "a Bot row", y: (): number => mid(rows["x"] as HTMLElement) },
      { over: "the Bots header", y: (): number => mid(botHead) },
      { over: "the column's foot, outside #tab-sections", y: (): number => 520 },
    ])("cancels an Open row released over $over", ({ y }) => {
      build(true);
      previewToTop();
      document.body.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: y() }));

      expectStripQuiet(START);
      expect(reorder).not.toHaveBeenCalled();
      expect(move).not.toHaveBeenCalled();
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Move cancelled");
    });

    it("shows no drop target while a row rests over the Bots section", () => {
      build(true);
      const row = rows["b"] as HTMLElement;
      startRealDrag(row, mid(rows["x"] as HTMLElement));
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(targets()).toEqual([]);
      expect(orderOf(botList), "no slot opened among the Bots").toEqual(["x"]);
      expect(domOrder(), "no slot opened in its own list either").toEqual(START);
      row.dispatchEvent(ptr("pointermove", { clientY: mid(botHead), buttons: 1 }));
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(targets()).toEqual([]);
      expect(domOrder()).toEqual(START);
      expect(vi.mocked(announce).mock.calls.flat().join("|")).not.toContain("Drop position");
    });

    it("opens no slot among the Bots while a Bot row rests over another section", () => {
      build(true);
      addRow(botList, "y");
      committedBots = ["x", "y"];
      const row = rows["y"] as HTMLElement;
      startRealDrag(row, mid(rows["b"] as HTMLElement));
      vi.advanceTimersByTime(REORDER_STILL_MS);

      expect(orderOf(botList)).toEqual(["x", "y"]);
      expect(targets()).toEqual([]);
      expect(vi.mocked(announce).mock.calls.flat().join("|")).not.toContain("Drop position");
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: mid(rows["b"] as HTMLElement) }));
      expect(reorder).not.toHaveBeenCalled();
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Move cancelled");
    });

    it("takes no close on a release where a hidden History would sit", () => {
      build(true);
      const y = mid(historyHead);
      historySection.hidden = true;
      const row = rows["b"] as HTMLElement;
      startRealDrag(row, y);
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(targets()).toEqual([]);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: y }));

      expect(closeDrop).not.toHaveBeenCalled();
      expect(reorder.mock.calls).toEqual([[["a", "c", "b"]]]);
    });

    it.each([
      { over: "an Open row", y: (): number => mid(rows["b"] as HTMLElement) },
      { over: "the Pinned header", y: (): number => mid(pinnedHead) },
      { over: "the History header", y: (): number => mid(historyHead) },
    ])("cancels a Bot row released over $over: it never leaves its section", ({ y }) => {
      build(true);
      const row = rows["x"] as HTMLElement;
      startRealDrag(row, y());
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(targets(), "no section reads as its destination").toEqual([]);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: y() }));

      expect(orderOf(botList)).toEqual(["x"]);
      expect(move).not.toHaveBeenCalled();
      expect(closeDrop).not.toHaveBeenCalled();
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Move cancelled");
    });

    it("commits the top Open row last on a release in the empty tail below the rows", () => {
      build(false);
      const row = rows["a"] as HTMLElement;
      startRealDrag(row, tailY);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: tailY }));

      expect(reorder.mock.calls).toEqual([[["b", "c", "a"]]]);
      expect(move).not.toHaveBeenCalled();
      expect(domOrder()).toEqual(["b", "c", "a", "s"]);
      expect(vi.mocked(announce)).not.toHaveBeenCalledWith("Move cancelled");
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved a to position 3");
    });

    it("lands a pinned row released in the tail last among the pinned rows", () => {
      build(true);
      const row = rows["p"] as HTMLElement;
      startRealDrag(row, tailY);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: tailY }));

      expect(reorder.mock.calls).toEqual([[["q", "p"]]]);
      expect(move).not.toHaveBeenCalled();
      expect(row.parentElement, "it stays pinned").toBe(pinnedList);
      expect(pinnedOrder()).toEqual(["q", "p"]);
      expect(domOrder(), "Open is untouched").toEqual(START);
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved p to position 2");
    });

    it("lands a release on its own header first in its section, as a reorder", () => {
      build(true);
      const row = rows["q"] as HTMLElement;
      startRealDrag(row, mid(pinnedHead));
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(targets(), "its own section is no destination").toEqual([]);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: mid(pinnedHead) }));

      expect(reorder.mock.calls).toEqual([[["q", "p"]]]);
      expect(move).not.toHaveBeenCalled();
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved q to position 1");
    });
  });

  describe("a drop between sections", () => {
    it("pins an Open row released over a pinned row at that position", () => {
      build(true);
      const row = rows["c"] as HTMLElement;
      const y = mid(rows["p"] as HTMLElement) - 1;
      startRealDrag(row, y);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: y }));

      expect(move.mock.calls).toEqual([["c", pinnedList, ["c", "p", "q"]]]);
      expect(reorder).not.toHaveBeenCalled();
      expect(row.parentElement).toBe(pinnedList);
      expect(pinnedOrder()).toEqual(["c", "p", "q"]);
      expect(domOrder()).toEqual(["a", "s", "b"]);
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved c to Pinned, position 1");
    });

    it("unpins a pinned row released over an Open row at that position", () => {
      build(true);
      const row = rows["q"] as HTMLElement;
      const y = mid(rows["b"] as HTMLElement) - 1;
      startRealDrag(row, y);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: y }));

      expect(move.mock.calls).toEqual([["q", list, ["a", "q", "b", "c"]]]);
      expect(reorder).not.toHaveBeenCalled();
      expect(row.parentElement).toBe(list);
      expect(pinnedOrder()).toEqual(["p"]);
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved q to Open, position 2");
    });

    it("opens the slot in the other section at rest, its header reading as the destination", () => {
      build(true);
      const row = rows["c"] as HTMLElement;
      startRealDrag(row, mid(rows["p"] as HTMLElement) - 1);
      vi.advanceTimersByTime(REORDER_STILL_MS);

      expect(row.parentElement, "the dragged row is the slot").toBe(pinnedList);
      expect(pinnedOrder()).toEqual(["c", "p", "q"]);
      expect(targets()).toEqual(["Pin tab"]);
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Drop position 1 in Pinned");

      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
      expectStripQuiet(START);
      expect(pinnedOrder()).toEqual(["p", "q"]);
      expect(targets(), "the marker ends with the drag").toEqual([]);
      expect(move).not.toHaveBeenCalled();
    });

    it.each([{ folded: false }, { folded: true }])(
      "pins an Open row released on the Pinned header at the end of Pinned (folded: $folded)",
      ({ folded }) => {
        build(true);
        pinnedList.toggleAttribute("data-folded", folded);
        const row = rows["c"] as HTMLElement;
        startRealDrag(row, mid(pinnedHead));
        vi.advanceTimersByTime(REORDER_STILL_MS);
        expect(targets()).toEqual(["Pin tab"]);
        expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Pin tab");
        row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: mid(pinnedHead) }));

        expect(move.mock.calls).toEqual([["c", pinnedList, ["p", "q", "c"]]]);
        expect(pinnedList.hasAttribute("data-folded"), "the drop leaves the fold as it was").toBe(
          folded,
        );
        expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved c to Pinned, position 3");
      },
    );

    it.each([
      { over: "the Pinned header", head: (): HTMLElement => pinnedHead, label: "Pin tab" },
      { over: "the History header", head: (): HTMLElement => historyHead, label: "Close tab" },
    ])("announces Escape over $over as cancelled, the row never having left", ({ head, label }) => {
      build(true);
      const row = rows["c"] as HTMLElement;
      startRealDrag(row, mid(head()));
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith(label);

      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Move cancelled");
      expect(move).not.toHaveBeenCalled();
      expect(closeDrop).not.toHaveBeenCalled();
      expectStripQuiet(START);
    });

    it("lands at the end of a folded Pinned when released over its rows", () => {
      build(true);
      pinnedList.dataset["folded"] = "";
      const row = rows["c"] as HTMLElement;
      const y = mid(rows["p"] as HTMLElement) - 1;
      startRealDrag(row, y);
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(pinnedOrder(), "a folded list opens no slot").toEqual(["p", "q"]);
      expect(targets()).toEqual(["Pin tab"]);
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: y }));

      expect(move.mock.calls).toEqual([["c", pinnedList, ["p", "q", "c"]]]);
    });

    it.each([{ folded: false }, { folded: true }])(
      "unpins a pinned row released on the Open header at the end of Open (folded: $folded)",
      ({ folded }) => {
        build(true);
        list.toggleAttribute("data-folded", folded);
        const row = rows["q"] as HTMLElement;
        startRealDrag(row, mid(openHead));
        vi.advanceTimersByTime(REORDER_STILL_MS);
        expect(targets()).toEqual(["Unpin tab"]);
        row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: mid(openHead) }));

        expect(move.mock.calls).toEqual([["q", list, ["a", "b", "c", "q"]]]);
        expect(list.hasAttribute("data-folded")).toBe(folded);
        expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Moved q to Open, position 4");
      },
    );

    it("shows an empty Pinned section as a target while a drag is live, and hides it after", () => {
      build(false);
      const row = rows["c"] as HTMLElement;
      startRealDrag(row);
      expect(pinnedSection.hidden, "shown for the drag").toBe(false);
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
      expect(pinnedSection.hidden, "hidden again once it ends").toBe(true);

      startRealDrag(row);
      row.dispatchEvent(ptr("pointermove", { clientY: mid(pinnedHead), buttons: 1 }));
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: mid(pinnedHead) }));
      expect(move.mock.calls).toEqual([["c", pinnedList, ["c"]]]);
    });

    it("lands a first pin in place, not sliding in from the hidden Pinned's origin", () => {
      build(false);
      const paintStrip = reproject.getMockImplementation() as () => void;
      reproject.mockImplementation(() => {
        paintStrip();
        pinnedSection.hidden = committedPinned.length === 0;
      });
      const row = rows["c"] as HTMLElement;
      startRealDrag(row);
      row.dispatchEvent(ptr("pointermove", { clientY: mid(pinnedHead), buttons: 1 }));
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: mid(pinnedHead) }));

      expect(row.parentElement).toBe(pinnedList);
      expect(row.style.translate, "no slide toward the row's place").toBe("");
    });

    it.each([
      { over: "the History header", y: (): number => mid(historyHead) },
      { over: "the History section below it", y: (): number => mid(historyHead) + ROW_H },
    ])("closes a row released on $over through the close path", ({ y }) => {
      build(true);
      historySection.style.minHeight = `${String(ROW_H * 3)}px`;
      const row = rows["c"] as HTMLElement;
      startRealDrag(row, y());
      vi.advanceTimersByTime(REORDER_STILL_MS);
      expect(targets()).toEqual(["Close tab"]);
      expect(vi.mocked(announce)).toHaveBeenLastCalledWith("Close tab");
      row.dispatchEvent(ptr("pointerup", { clientX: 10, clientY: y() }));

      expect(closeDrop.mock.calls).toEqual([["c"]]);
      expect(move).not.toHaveBeenCalled();
      expect(reorder).not.toHaveBeenCalled();
      expectStripQuiet(START);
      expect(targets()).toEqual([]);
    });
  });

  describe("the press guards", () => {
    it("lifts nothing for a touch landing while #tab-sections scrolls, though the row's list never does", () => {
      build(true);
      const row = rows["b"] as HTMLElement;
      pressAfterScroll(
        sections,
        row,
        ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }),
      );
      vi.advanceTimersByTime(TOUCH_HOLD);
      expect(ghost()).toBeNull();
    });

    it("lifts a touch landing while another scroller scrolls, so a streaming reply blocks no drag", () => {
      build(true);
      const row = rows["b"] as HTMLElement;
      pressAfterScroll(
        transcript,
        row,
        ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }),
      );
      vi.advanceTimersByTime(TOUCH_HOLD);
      expect(ghost(), "the hold lifted").not.toBeNull();
    });

    it("still lifts a mouse drag past the slop while another scroller scrolls", () => {
      build(true);
      const row = rows["b"] as HTMLElement;
      row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
      for (let i = 0; i < 3; i++) {
        transcript.dispatchEvent(new Event("scroll"));
      }
      row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + MOUSE_SLOP + 1, buttons: 1 }));
      expect(ghost()).not.toBeNull();
    });

    it("starts nothing from a long press on a folded section's row and leaves no press pending", () => {
      build(true);
      pinnedList.dataset["folded"] = "";
      const row = rows["p"] as HTMLElement;
      const added = vi.spyOn(window, "addEventListener");
      row.dispatchEvent(
        ptr("pointerdown", { clientY: mid(row), buttons: 1, pointerType: "touch" }),
      );
      expect(added, "an armed press listens on the window").not.toHaveBeenCalled();
      vi.advanceTimersByTime(TOUCH_HOLD);
      expect(ghost()).toBeNull();
      row.dispatchEvent(ptr("pointerdown", { clientY: mid(row), buttons: 1 }));
      row.dispatchEvent(ptr("pointermove", { clientY: mid(row) + MOUSE_SLOP + 1, buttons: 1 }));
      expect(ghost(), "a mouse drag is off too").toBeNull();
      added.mockRestore();
    });
  });
});
