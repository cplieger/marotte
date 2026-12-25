// The one owner of a transcript scroller's position. No import-time state: a second follower imports this module,
// never scroll.ts, which binds the chat's controller at load.

import { el } from "@cplieger/reactive";
import {
  ENTRY_STAMP,
  layoutDrift,
  readingAnchor,
  readingLineOffset,
  resolveAnchor,
  screenDrift,
  viewOffset,
  type AnchorScope,
  type ReadingAnchor,
} from "./reading-anchor.js";
import { edgeSlack, GestureTracker, type Aim } from "./scroll-gesture.js";
import { loadMoreSkeleton, olderTurnsSkeleton } from "./skeleton.js";
import { maybeEl } from "./dom.js";
import { liftResumeOverScrollbars } from "./resume-lift.js";

/** Air under the live block's bottom when Following pins it above the scrollport's bottom edge. */
const LIVE_ANCHOR_AIR_PX = 50;
/** How long the owner's own smooth jump may fly with no `scrollend`: one animation and its settle. */
const FLIGHT_MAX_MS = 1500;
/** The transcript's `content-visibility: auto` boxes (`transcript-layout-css.test.ts` `BULK`). */
export const SKIPPABLE = ".msg-row, .tool-call, .subagent-block, .plan-message, .run-card";
/** How far past the scrollport, in scrollport heights, a skippable box is laid out ahead (`[data-near]`). Chromium's
 *  own lead (https://chromium.googlesource.com/chromium/src/+/main/third_party/blink/renderer/core/display_lock/display_lock_document_state.cc);
 *  WebKit's has no margin and lands a frame late
 *  (https://github.com/WebKit/WebKit/blob/main/Source/WebCore/dom/ContentVisibilityDocumentState.cpp). Applied in
 *  pixels: the spec resolves a rootMargin percentage against the root's WIDTH
 *  (https://w3c.github.io/IntersectionObserver/#intersectionobserver-root-intersection-rectangle). */
const NEAR_LEAD = 1.5;
/** A move past which the owner marks the near band itself, in scrollport heights: Gecko's own lead is half the
 *  viewport (`layout.css.content-visibility-relevant-content-margin`), so a move under one scrollport keeps every box
 *  it can reach marked first, and half leaves room for a viewport taller than the scrollport. */
const NEAR_JUMP = 0.5;
/** The near-band passes one task may force: the first marks move the band by their growth and the next marks what
 *  moved in; more means estimates far off everywhere, which the near observer finishes over the next frames. */
const BAND_PASSES = 3;
/** The most frames `whenLayoutQuiet` waits, so a turn that keeps growing (a live reply) holds no
 *  cover past about 100 ms. */
const QUIET_FRAMES_MAX = 6;
/** Consecutive frames a settle or a press window must see nothing to do before it lets go. */
const RESTORE_HOLD_FRAMES = 2;
/** The frames a settle or a press window may spend before it gives up. */
const RESTORE_MAX_FRAMES = 60;
/** View children either side of the reading line an anchor carries as fallbacks: it is re-taken at every owner move
 *  and reader scroll event, so it only has to outlive one layout change. */
const LIVE_REACH = 2;
/** The headroom's height at rest while older history exists, in scrollports: placeholder a reader can fling into at
 *  the top of loaded history. Turns the window mounts above the reader during the gesture spend it too, and a Chromium
 *  run of rapid flicks spent 6,896 px of a 738 px room, so that reader met a false top until the gesture ended. Older
 *  history itself seats only at rest (`whenAtRest`): a WebKit probe measured slices of 1.3 to 26.6 scrollports. */
const HEADROOM_RESERVE = 1.25;
const SKELETON_ID = "load-more-skeleton";

function forEachSkippable(root: Element, fn: (box: Element) => void): void {
  if (root.matches(SKIPPABLE)) {
    fn(root);
  }
  for (const box of root.querySelectorAll(SKIPPABLE)) {
    fn(box);
  }
}

/** The reader's position. */
export type ReadingState = "following" | "reading";

/** A relative write's decision (the rebase's, the settle's). `none` keeps the anchor and its remainder; `clamped`
 *  means the clamp left no room, so the caller re-takes; `write` moves to `top`, re-taking after it when `clamped`. */
type HoldTarget =
  { kind: "none" } | { kind: "clamped" } | { kind: "write"; top: number; clamped: boolean };

/** Where a relative write of `drift` px from `before` should land on a scroller whose end is `max`. Engines land a write on a
 *  whole CSS pixel at every DPR, so the target is `Math.round`; the gate is the drift itself, so a fractional rest
 *  position with nothing moved never writes. */
export function holdTarget(before: number, drift: number, max: number): HoldTarget {
  const u = Math.round(before + drift);
  const t = Math.max(0, Math.min(u, max));
  if (Math.abs(drift) < 0.5 || u === before) {
    return { kind: "none" };
  }
  if (t === before && t !== u) {
    return { kind: "clamped" };
  }
  return { kind: "write", top: t, clamped: t !== u };
}

/** A parked view's scroll-owned state: where the scroller stood, which reading state the reader was in and, while
 *  Reading, the text they were reading. */
export interface ViewScrollState {
  scrollTop: number;
  readingState: ReadingState;
  anchor?: ReadingAnchor;
}

/** What `attach` needs: the incoming view element (the observers' new root) plus the state to restore into it. */
export interface ViewAttachHandle extends ViewScrollState {
  el: HTMLElement;
}

/** The reader's gesture as the state rules read it: where it started and the end it was let reach. */
interface GestureRead {
  base: number;
  downMax: number | null;
  last: { t: number; pin: number; max: number } | null;
}

export class ScrollController {
  readonly scrollEl: HTMLElement;

  /** The observers' root: the attached transcript view, or the multiplexer itself before any view attaches. */
  private viewEl: HTMLElement;
  /** Whether `viewEl` came from `attach`: only an attached view holds the clamp floor. */
  private attached = false;
  /** What `attach` recorded and `applyPendingRestore` has not landed yet (null = none). */
  private pendingRestore: ViewAttachHandle | null = null;

  private state: ReadingState = "following";
  private readonly gesture: GestureTracker;
  private read: GestureRead | null = null;

  /** The text on the reading line, held still while Reading and through a Following gesture; null holds nothing. */
  private anchor: ReadingAnchor | null = null;

  /** Where the owner's last write landed, consumed by the scroll event it produced or cleared two frames later. */
  private ownWrite: number | null = null;
  private ownWriteGen = 0;
  /** The previous scroll event's clamped position (-1 = none yet). */
  private lastT = -1;
  /** Where the owner last placed or counted the reader (-1 = none): its last write or skipped write, or the last
   *  scroll event it attributed. Dropped events leave it, so sub-slack steps add up to a reader move. */
  private rest = -1;

  private flight: {
    timer: ReturnType<typeof setTimeout>;
    seen: number;
    done: ((landed: boolean) => void)[];
    /** Where the flight's target stands now, re-read at a landing. */
    target: (() => number | null) | null;
  } | null = null;
  private settle: { held: number; frames: number; frame: number } | null = null;
  /** Open from a press until its layout settles; `from` is the state `pressHold` left, null when none. */
  private press: {
    still: number;
    frames: number;
    frame: number;
    from: ReadingState | null;
  } | null = null;
  private pressResized = false;

  private hasMoreMessages = false;
  private loadingMore = false;
  private onLoadMore: (() => void) | null = null;
  private pendingLoad: (() => void) | null = null;
  /** A view's own door to its older content (`setPageIn`), which outranks `onLoadMore`. */
  private pageIn: (() => boolean) | null = null;

  /** Mutations postponed while Reading, applied in arrival order on the return to Following. */
  private deferred: (() => void)[] = [];
  private stateListeners: ((s: ReadingState) => void)[] = [];
  private mutateListeners: (() => void)[] = [];
  private readerGestureListeners: (() => void)[] = [];
  private contentResizeListeners: (() => void)[] = [];
  private attachListeners: (() => void)[] = [];
  private liveEdgeListeners: (() => void)[] = [];
  /** Dispatched for the owner's own writes too: a jump moves the reader a long way and the residency window follows. */
  private viewportListeners: (() => void)[] = [];
  private viewportFrame = 0;
  private anchorProvider: (() => HTMLElement | null) | null = null;
  private followFrame = 0;

  /** The floor's held block size (null = none) and the frame that lowers it after a shrink (0 = none). */
  private floorPx: number | null = null;
  private lowerFrame = 0;
  /** Set when a shrink may have left space under the floor, so `max()` reads the content's own end. */
  private floorStale = false;
  /** Whether the owner's content delivery, or a microtask it queued, is running. */
  private delivering = false;
  /** Whether a `heldMutation` callback is running. */
  private mutating = false;
  /** A `fillViewport` asked for inside a hold, run once the hold has answered its change. */
  private fillOwed = false;
  /** A `resume` asked for inside a hold, which lands once the hold's change is complete. */
  private resumeOwed = false;
  private childSize = new WeakMap<Element, number>();
  /** The scroller's content-box block size as its resize observer last delivered it; 0 before the first. */
  private portSize = 0;

  private scrollbarWidth = "";
  private gutterFrame = 0;

  private contentObserver: MutationObserver | null = null;
  private childObserver: MutationObserver | null = null;
  private resizeObserver: ResizeObserver | null = null;
  private gutterObserver: ResizeObserver | null = null;
  private nearObserver: IntersectionObserver | null = null;
  private nearTargets = new Set<Element>();
  private nearMargin = -1;
  /** The scroll position the near band was last known to match (NaN = none). */
  private nearTop = Number.NaN;
  private nearQueued = false;
  /** Boxes observed whose first near notification has not come: until it does, a box in the band is
   *  laid out at its intrinsic size. */
  private nearUnseen = new Set<Element>();
  private nearSettledWaiters: (() => void)[] = [];
  /** Turn resize deliveries so far, which `whenLayoutQuiet` compares across frames. */
  private childResizes = 0;
  /** A mutation added skippable boxes since the follow frame last marked the band. */
  private nearAdded = false;
  private observedChildren = new Set<Element>();

  private topSentinel: HTMLElement | null = null;
  /** The room above the attached view's content, signed, that a hold changes instead of the offset. */
  private headroom = 0;
  private restWaiters: (() => void)[] = [];
  /** What the reader sees in the room: the view's margin paints nothing, so this box, out of flow at the history
   *  edge, stands over it with the older-page placeholder. */
  private roomPaint: HTMLElement | null = null;
  /** One placeholder card's share of the room's cover, measured at rest by `fillRoom`. */
  private roomCardPx = 0;
  private topObserver: IntersectionObserver | null = null;
  private topNear = false;
  /** Whether the reader moved since the view attached: until they do, the history edge asks for nothing, so opening a
   *  chat costs one page. `fillViewport` and the explicit pagers do not wait for it. */
  private edgeArmed = false;

  private readonly resumeBtn: () => HTMLElement;
  private readonly publishesGutter: boolean;
  private readonly scope: AnchorScope;

  constructor(
    messagesEl: HTMLElement,
    scrollEl: HTMLElement,
    resumeBtn: () => HTMLElement,
    publishesGutter: boolean,
  ) {
    this.scrollEl = scrollEl;
    this.viewEl = messagesEl;
    this.resumeBtn = resumeBtn;
    this.publishesGutter = publishesGutter;
    this.scope = {
      scroll: scrollEl,
      view: () => this.viewEl,
      furniture: (c) => c === this.topSentinel || c.id === SKELETON_ID,
    };
    this.gesture = new GestureTracker(scrollEl, () => this.viewEl, {
      opened: (aim) => {
        this.gestureOpened(aim);
      },
      aimed: (aim) => {
        if (aim > 0 && this.read !== null) {
          this.read.downMax = this.max();
        }
      },
      ended: () => {
        this.gestureEnded();
      },
      atEndDown: () => {
        this.setState("following");
        this.correct();
      },
      rejoinable: () =>
        this.state === "reading" && this.inRejoinWindow(this.clampedTop(), this.max()),
      pressed: () => {
        this.openPress(null);
      },
      endKey: () => {
        if (this.state === "reading") {
          this.resume();
        }
      },
      endTop: () => this.max(),
    });
  }

  init(): void {
    // The owner holds the reader's text; engine anchoring (https://drafts.csswg.org/css-scroll-anchoring/) would be a
    // second writer it cannot see, and every hold assumes it is off.
    this.scrollEl.style.overflowAnchor = "none";
    this.scrollEl.setAttribute("data-scroll-owner", "");
    this.publishScrollbarWidth();
    liftResumeOverScrollbars(this.scrollEl, this.resumeBtn());
    this.gesture.listen();
    this.scrollEl.addEventListener(
      "scroll",
      () => {
        this.onScroll();
      },
      { passive: true },
    );
    this.scrollEl.addEventListener(
      "scrollend",
      () => {
        // The flight's own end, never an owner write's, which fires one in its own frame.
        const f = this.flight;
        if (f !== null && f.seen > 0 && !this.gesture.ownWriteRecent()) {
          this.endFlight(true);
        }
      },
      { passive: true },
    );
    this.resumeBtn().addEventListener("click", () => {
      this.resume();
    });

    this.contentObserver = new MutationObserver((records) => {
      this.settleNear(records);
      this.contentMutated();
    });
    this.topSentinel = el("div", { className: "transcript-top", "aria-hidden": "true" });
    this.roomPaint = el("div", { className: "transcript-room" });
    this.topSentinel.append(this.roomPaint);
    this.resizeObserver = new ResizeObserver((entries) => {
      this.onChildResize(entries);
    });
    this.gutterObserver = new ResizeObserver((entries) => {
      this.portSize = entries[entries.length - 1]?.contentRect.height ?? this.portSize;
      this.scheduleScrollbarWidth();
      this.fitNearObserver();
      // The reading line is a fraction of the scrollport, so a resize moves the line and not the text.
      if (this.state === "reading") {
        if (this.press === null) {
          this.retake();
        }
      } else {
        this.correct();
      }
      this.floorAfter(true);
      // A taller scrollport can show past what the view mounted for the old one.
      for (const cb of this.contentResizeListeners) {
        cb();
      }
    });
    this.gutterObserver.observe(this.scrollEl);
    this.fitNearObserver();
    this.childObserver = new MutationObserver(() => {
      if (this.reobserveChildren() > 0) {
        this.floorStale = true;
        this.correct();
        this.floorAfter(!this.delivering);
      }
    });
    this.observeView(this.viewEl);
  }

  // ---- attribution ----

  /** Ordering invariant: per HTML "update the rendering"
   *  (https://html.spec.whatwg.org/multipage/webappapis.html#update-the-rendering), scroll events are dispatched
   *  before animation-frame callbacks and resize observations, so a reader's move is attributed and its anchor
   *  re-taken before any correction of the same frame reads the position. */
  private onScroll(): void {
    const max = this.max();
    const t = this.clampedTop();
    const prev = this.lastT;
    this.lastT = t;
    this.dispatchViewportChange();
    this.queueNearJump();
    const slack = edgeSlack();
    if (this.ownWrite !== null && Math.abs(t - this.ownWrite) <= slack) {
      this.ownWrite = null;
      return;
    }
    if (this.flight !== null) {
      this.flight.seen++;
      this.rest = t;
      return;
    }
    if (this.settle !== null) {
      this.settleStep();
      if (this.state === "reading") {
        this.rest = this.clampedTop();
      }
      return;
    }
    // A clamp: with native anchoring off and the floor held, only a growing scrollport moves the scroller up onto
    // its end with no owner write, so this effect alone names it.
    if (prev >= 0 && t < prev && t >= max - slack) {
      // Never a reader move, but inside a gesture it shows the platform still moving it.
      if (this.gesture.isOpen()) {
        this.gesture.noteScroll();
      }
      // A Following reader keeps the follow position as its rest, so a first 1px step up taken here still counts.
      if (this.state === "reading") {
        this.rest = t;
      }
      return;
    }
    if (!this.gesture.isOpen()) {
      const near = (p: number): boolean => p < 0 || Math.abs(t - p) < slack;
      if (prev < 0 || (near(prev) && near(this.rest))) {
        return;
      }
      this.gesture.openAimless();
      if (this.read !== null) {
        this.read.base = this.state === "following" && this.rest >= 0 ? this.rest : prev;
      }
    }
    this.gesture.noteScroll();
    // Already attributed: `attributePending` read this move before its event.
    if (t === prev) {
      return;
    }
    this.onReaderScroll(t, max);
  }

  /** Attribute a move the scroller made since the last scroll event, before an owner write lands on top of it: the
   *  write's own record would otherwise also cover the move's event, and the move would never count. A task between a
   *  reader's scroll and its event (a build batch, a removal's microtask) makes the gap. */
  private attributePending(): void {
    if (this.lastT >= 0 && Math.abs(this.clampedTop() - this.lastT) >= edgeSlack()) {
      this.onScroll();
    }
  }

  /** A reader scroll event: hold first, so a size change of this frame is not re-taken as the reader's position. */
  private onReaderScroll(t: number, max: number): void {
    this.endPress();
    if (this.state === "reading" || this.gesture.isOpen()) {
      this.holdAnchor();
    }
    const now = this.clampedTop();
    const read = this.read ?? { base: t, downMax: null, last: null };
    this.read = read;
    const slack = edgeSlack();
    const pin = this.followPosition();
    if (this.state === "following") {
      const up = now < read.base - slack;
      const belowPin = pin < max - slack && now > pin + slack;
      if (up || belowPin) {
        this.setState("reading");
        read.base = now;
      }
    }
    read.last = { t: now, pin, max };
    this.rest = now;
    this.retake();
    this.publishReaderGesture();
  }

  private gestureOpened(aim: Aim): void {
    this.endFlight(false);
    this.endSettle();
    // The reader is moving, so the text is held from the first move: a tap's click can leave its press open as a drag
    // starts, and a growth before the drag's first scroll event would otherwise move the text under the finger.
    this.closePress();
    // The last reported position, not the current one: a threaded scroller applies the tick before the input event
    // is dispatched, and its scroll event is still to come.
    const base = this.lastT >= 0 ? this.lastT : this.clampedTop();
    this.read = { base, downMax: aim > 0 ? this.max() : null, last: null };
    if (this.state === "following") {
      this.retake();
    }
  }

  /** At a gesture's end the reader rejoins when its last scroll event landed in the follow window; the rebase and any
   *  follow correction the gesture held off run now. */
  private gestureEnded(): void {
    const read = this.read;
    this.read = null;
    this.releaseRest();
    // Read now: a jump straight to the top can put the edge below the scrollport between two observer reports.
    this.topNear ||= this.historyEdgeNear();
    // Ahead of the rebase, so a seat's hold and the rebase are one offset write.
    this.pokeTop();
    this.rebase();
    if (this.state === "reading" && read?.last != null) {
      const { t, pin, max } = read.last;
      const reach = read.downMax === null ? max : Math.min(read.downMax, max);
      const slack = edgeSlack();
      if (Math.min(pin, reach) - slack <= t && t <= pin + slack) {
        this.setState("following");
      }
    }
    if (this.state === "following") {
      this.anchor = null;
      this.correct();
    }
  }

  /** Whether a reader at `t` sits where a return to Following belongs: on the pin, or on an end the platform let them
   *  reach (`reach`) when the pin is the end. */
  private inRejoinWindow(t: number, reach: number): boolean {
    const pin = this.followPosition();
    const slack = edgeSlack();
    return Math.min(pin, reach) - slack <= t && t <= pin + slack;
  }

  // ---- corrections ----

  /** What the current state needs, a follow write or a hold. Every correction site calls this, so its gates are the
   *  only ones: no follow write while a gesture or flight is open, and no hold while a flight or press window is open.
   *  Resize-loop invariant: a correction inside a resize delivery moves no farther than the size change it answers, so
   *  it reveals only boxes the near lead has laid out (`ro-loop-gate.ts` fails a loop); a hold keeps the screen still,
   *  so it reveals none. */
  private correct(): void {
    this.attributePending();
    if (this.flight !== null) {
      return;
    }
    if (this.state === "following") {
      if (this.gesture.isOpen()) {
        // The follow write waits for the gesture's end; until then the text the reader sees is held, pin air included.
        this.holdAnchor();
        return;
      }
      this.writeTop(this.followPosition());
      return;
    }
    if (this.press === null) {
      this.holdAnchor();
    }
  }

  /** Hold the anchor's text against layout drift by changing the headroom, never the offset: a page write during a
   *  platform scroll races it (https://bugs.webkit.org/show_bug.cgi?id=262287). A hold moves the offset only at rest:
   *  in its rebase, and in the floor's clamp its callers pair it with (`floorAfter`). In Reading, every owner move
   *  either books into `takenTop` or is followed by `retake()`; the settle write is the exception, because it undoes a
   *  platform scroll. A new owner move that does neither is read as drift. */
  private holdAnchor(): void {
    const a = this.anchor;
    if (a === null) {
      this.retake();
      return;
    }
    const drift = layoutDrift(this.scope, a);
    if (drift === null) {
      this.retake();
      return;
    }
    if (Math.abs(drift) >= 0.01) {
      // The view moves up by `drift` with its text, which `viewOffset` reads as a scroll of that much.
      this.setHeadroom(this.headroom - drift);
      a.takenTop += drift;
      // A shrink above leaves its space under the floor; the room took it above, so the floor gives it up in the
      // same write, or the scroll height grows by the shrink and falls back when the floor lowers.
      if (drift < 0 && this.floorPx !== null) {
        this.floorPx = Math.max(0, this.floorPx + drift);
        this.viewEl.style.minBlockSize = `${String(this.floorPx)}px`;
      }
      // The room moves the end, so a position the stale floor's end clamped reads anew: no reader moved it.
      if (this.lastT >= 0) {
        this.lastT = this.clampedTop();
      }
    }
    this.rebase();
  }

  /** The view's own block-start margin, outside its box, so a hold changes neither the view's size (the floor's)
   *  nor anything a rebuild of its children can drop. */
  private setHeadroom(px: number): void {
    this.headroom = px;
    this.viewEl.style.marginBlockStart = px === 0 ? "" : `${String(px)}px`;
    if (this.roomPaint !== null) {
      this.roomPaint.style.setProperty("--room", px > 0 ? `${String(px)}px` : "0px");
      this.coverRoom(this.roomPaint);
    }
  }

  /** Prepend cards until the room is covered, from the measured card size: no layout read, so it can run during a
   *  gesture. An empty room stays empty: `fillRoom` seeds it, and only while older history exists. */
  private coverRoom(paint: HTMLElement): void {
    if (this.roomCardPx <= 0 || paint.firstElementChild === null) {
      return;
    }
    while (paint.childElementCount * this.roomCardPx < this.headroom) {
      paint.prepend(...olderTurnsSkeleton());
    }
  }

  /** Only an attached view keeps room at rest: before an attach the view is the multiplexer holding every view. */
  private headroomTarget(): number {
    return this.attached && this.hasMoreMessages
      ? HEADROOM_RESERVE * this.scrollEl.clientHeight
      : 0;
  }

  /** At rest, bring the headroom to its target with an equal offset write in the same task, so nothing on screen
   *  moves: the one offset write a hold makes. A clamp at the scroller's top takes part of it and closes the room
   *  the reader sees above the content. */
  private rebase(): void {
    if (
      this.gesture.isOpen() ||
      this.flight !== null ||
      this.press !== null ||
      this.pendingRestore !== null
    ) {
      return;
    }
    const from = this.headroom;
    const target = this.headroomTarget();
    const k = Math.round(target - from);
    if (target === 0) {
      this.roomPaint?.replaceChildren();
    }
    if (k === 0) {
      return;
    }
    // Growth first and shrink last, so the scroll height never drops under the offset and clamps it mid-pair.
    if (k > 0) {
      this.setHeadroom(from + k);
    }
    const r = this.writeBy(k);
    if (r.retake) {
      this.setHeadroom(from + k);
      if (this.state === "reading") {
        this.retake();
      }
    } else {
      // The engine lands on its pixel grid; the room takes the remainder, so the text stays exact.
      this.setHeadroom(from + r.moved);
    }
    if (k > 0) {
      this.fillRoom();
    }
  }

  /** Seed the room with placeholder cards and measure one, at rest: a measure during a gesture would force the layout
   *  the gesture is scrolling through. */
  private fillRoom(): void {
    const paint = this.roomPaint;
    if (paint === null) {
      return;
    }
    if (paint.firstElementChild === null) {
      paint.append(...olderTurnsSkeleton());
    }
    const first = paint.firstElementChild;
    const last = paint.lastElementChild;
    if (first === null || last === null) {
      return;
    }
    const cover = last.getBoundingClientRect().bottom - first.getBoundingClientRect().top;
    this.roomCardPx = cover / paint.childElementCount;
    this.coverRoom(paint);
  }

  /** The one way an anchor is taken: the text on the reading line while Reading or during a Following gesture. */
  private retake(): void {
    this.anchor =
      this.state === "reading" || this.gesture.isOpen()
        ? readingAnchor(this.scope, LIVE_REACH)
        : null;
  }

  /** The absolute write: skipped within `edgeSlack()` of where the scroller stands, so a half-pixel residue at the
   *  end is never rewritten. `"instant"` overrides any stylesheet `scroll-behavior`. */
  private writeTop(target: number): boolean {
    const t = Math.max(0, Math.min(Math.round(target), this.max()));
    if (Math.abs(t - this.scrollEl.scrollTop) <= edgeSlack()) {
      this.rest = t;
      return false;
    }
    this.scrollEl.scrollTo({ top: t, behavior: "instant" });
    this.noteOwnWrite();
    return true;
  }

  /** The relative write for the rebase and the settle: returns the observed move in `viewOffset` terms, and whether
   *  the clamp changed the target so the caller must re-take. A delta, never `scrollTo`: iOS WebKit's page can read a
   *  position that trails the UI process's, while a delta is added to the UI's own position
   *  (https://github.com/WebKit/WebKit/commit/e8697834ad4b3d036032823f29b7d4329ffb45ec). */
  private writeBy(drift: number): { moved: number; retake: boolean } {
    const top = this.scrollEl.scrollTop;
    const r = holdTarget(top, drift, this.max());
    if (r.kind === "none") {
      return { moved: 0, retake: false };
    }
    if (r.kind === "clamped") {
      return { moved: 0, retake: true };
    }
    const before = viewOffset(this.scope);
    this.scrollEl.scrollBy({ top: r.top - top, behavior: "instant" });
    this.noteOwnWrite();
    return { moved: viewOffset(this.scope) - before, retake: r.clamped };
  }

  /** Record the landing of a move the owner made, so the scroll event it produces is not read as the reader. */
  private noteOwnWrite(): void {
    this.queueNearJump();
    this.ownWrite = this.clampedTop();
    this.lastT = this.ownWrite;
    this.rest = this.ownWrite;
    const gen = ++this.ownWriteGen;
    this.gesture.noteOwnWrite();
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        if (gen === this.ownWriteGen) {
          this.ownWrite = null;
        }
      });
    });
  }

  private clampedTop(): number {
    return Math.max(0, Math.min(this.scrollEl.scrollTop, this.max()));
  }

  /** The scroller's end: under a floor a shrink has not yet been answered for, the content's own end. */
  private max(): number {
    const max = this.scrollEl.scrollHeight - this.scrollEl.clientHeight;
    return Math.max(0, this.floorStale ? max - this.floorExcess() : max);
  }

  /** Where Following belongs: the live block's pin, or the end. */
  private followPosition(): number {
    return Math.max(0, Math.min(Math.round(this.followTarget()), this.max()));
  }

  private followTarget(): number {
    const live = this.anchorProvider?.() ?? null;
    const box = live === null ? null : this.scrollFrameRect(live);
    if (box === null) {
      return this.scrollEl.scrollHeight;
    }
    return box.bottom - this.scrollEl.clientHeight + LIVE_ANCHOR_AIR_PX;
  }

  private onChildResize(entries: readonly ResizeObserverEntry[]): void {
    this.childResizes++;
    this.delivering = true;
    this.pressResized = true;
    let shrank = false;
    for (const e of entries) {
      const size = e.borderBoxSize[0]?.blockSize ?? e.contentRect.height;
      const prev = this.childSize.get(e.target);
      if (prev !== undefined && size < prev) {
        shrank = true;
      }
      this.childSize.set(e.target, size);
    }
    if (shrank) {
      this.floorStale = true;
    }
    this.correct();
    this.floorAfter(false);
    for (const cb of this.contentResizeListeners) {
      cb();
    }
    queueMicrotask(() => {
      this.delivering = false;
    });
  }

  // ---- the clamp floor ----

  /** While the attached view overflows, hold `min-block-size` at its size, so a shrink in any task cannot clamp the
   *  scroller before the owner answers it. Raising never changes the view's box, so it is safe in any delivery. */
  private holdFloor(): void {
    if (!this.attached) {
      return;
    }
    const view = this.viewEl;
    if (this.scrollEl.scrollHeight <= this.scrollEl.clientHeight) {
      this.clearFloor();
      return;
    }
    const size = view.getBoundingClientRect().height;
    if (this.floorPx !== size) {
      view.style.minBlockSize = `${String(size)}px`;
      this.floorPx = size;
    }
    // A same-value attribute write still queues a mutation, which dirties the next read.
    if (!view.hasAttribute("data-scroll-floor")) {
      view.setAttribute("data-scroll-floor", "");
    }
  }

  private clearFloor(): void {
    this.cancelLower();
    this.floorStale = false;
    this.floorPx = null;
    this.viewEl.style.minBlockSize = "";
    this.viewEl.removeAttribute("data-scroll-floor");
  }

  /** After a correction: lower the floor when a shrink left space under it, else hold it at the view's size. Lowering
   *  changes the view's own box, so inside the content delivery it waits for the next frame, where no observer of the
   *  view is skipped; the correction already ran against the content's own end, so the lowering clamps nothing. */
  private floorAfter(now: boolean): void {
    this.attributePending();
    if (this.floorPx === null || !this.floorStale) {
      this.holdFloor();
      return;
    }
    if (this.floorExcess() < 0.01) {
      this.floorStale = false;
      this.holdFloor();
      return;
    }
    if (now) {
      this.lowerFloor();
      return;
    }
    // The lowering's clamp, made now so the paint shows no free space under the content. A view that will fit is
    // packed at the bottom, as the lowered layout will be, and shown at the floored end. During a gesture the
    // platform clamps at the lowering instead: a page write would race its scroll (`holdAnchor`).
    if (!this.gesture.isOpen()) {
      this.clampToFloored();
    }
    if (this.lowerFrame === 0) {
      this.lowerFrame = requestAnimationFrame(() => {
        this.lowerFrame = 0;
        this.lowerFloor();
      });
    }
  }

  private clampToFloored(): void {
    const fits = this.naturalSize() <= this.scrollEl.clientHeight;
    let end = this.max();
    if (fits) {
      this.viewEl.removeAttribute("data-scroll-floor");
      end = this.scrollEl.scrollHeight - this.scrollEl.clientHeight;
    }
    if (this.scrollEl.scrollTop > end + 0.5 || (fits && this.scrollEl.scrollTop < end - 0.5)) {
      const before = viewOffset(this.scope);
      this.scrollEl.scrollTo({ top: end, behavior: "instant" });
      this.noteOwnWrite();
      if (this.state === "reading" && this.press === null) {
        this.retake();
      } else if (this.read !== null) {
        this.read.base += viewOffset(this.scope) - before;
      }
    }
  }

  private cancelLower(): void {
    if (this.lowerFrame !== 0) {
      cancelAnimationFrame(this.lowerFrame);
      this.lowerFrame = 0;
    }
  }

  /** Clear the floor and hold it again at the lowered size. A clamp the lowering causes is the owner's move: recorded
   *  as its write and, in Reading, followed by a re-take, so no hold pays it back later. */
  private lowerFloor(): void {
    this.attributePending();
    this.cancelLower();
    this.floorStale = false;
    if (this.floorPx === null) {
      return;
    }
    const before = viewOffset(this.scope);
    this.floorPx = null;
    this.viewEl.style.minBlockSize = "";
    if (this.scrollEl.scrollHeight <= this.scrollEl.clientHeight) {
      this.viewEl.removeAttribute("data-scroll-floor");
    }
    const moved = viewOffset(this.scope) - before;
    if (Math.abs(moved) > 0.01) {
      this.noteOwnWrite();
      if (this.state === "reading" && this.press === null) {
        this.retake();
      } else if (this.read !== null) {
        this.read.base += moved;
      }
    }
    this.holdFloor();
  }

  /** How much of the held floor the content no longer fills. */
  private floorExcess(): number {
    if (this.floorPx === null) {
      return 0;
    }
    return Math.max(0, this.viewEl.getBoundingClientRect().height - this.naturalSize());
  }

  /** The view's size without the floor: its last laid-out child's bottom, plus that child's margin and the view's own
   *  end padding and border. The floor packs the content at the start, so the children stand where they would. */
  private naturalSize(): number {
    const view = this.viewEl;
    const top = view.getBoundingClientRect().top;
    let bottom = top;
    for (let c = view.lastElementChild; c !== null; c = c.previousElementSibling) {
      if (c.getClientRects().length > 0 && c !== this.topSentinel) {
        bottom =
          c.getBoundingClientRect().bottom + (parseFloat(getComputedStyle(c).marginBlockEnd) || 0);
        break;
      }
    }
    const cs = getComputedStyle(view);
    return (
      bottom -
      top +
      (parseFloat(cs.paddingBlockEnd) || 0) +
      (parseFloat(cs.borderBlockEndWidth) || 0)
    );
  }

  // ---- the follow frame ----

  /** While Following, one frame after a transcript mutation or a follow-target change: the live anchor can change
   *  identity (a seal only clears a class) with no size change. At most one per frame. */
  private queueFollowFrame(): void {
    if (this.state !== "following" || this.followFrame !== 0) {
      return;
    }
    this.followFrame = requestAnimationFrame(() => {
      this.followFrame = 0;
      if (this.state === "following") {
        this.correct();
        this.markAddedBand();
      }
    });
  }

  /** The anchor provider's answer may have changed: while Following, re-read it in the next frame. */
  followTargetChanged(): void {
    this.queueFollowFrame();
  }

  // ---- settle and press windows ----

  private openSettle(): void {
    this.endSettle();
    this.settle = { held: 0, frames: 0, frame: 0 };
    this.queueSettle();
  }

  private queueSettle(): void {
    const s = this.settle;
    if (s?.frame !== 0) {
      return;
    }
    s.frame = requestAnimationFrame(() => {
      s.frame = 0;
      if (this.settle !== s) {
        return;
      }
      s.held = this.settleStep() ? 0 : s.held + 1;
      s.frames++;
      if (s.held >= RESTORE_HOLD_FRAMES || s.frames >= RESTORE_MAX_FRAMES) {
        this.endSettle();
        return;
      }
      this.queueSettle();
    });
  }

  /** Put back a position the platform moved with no size report (WebKit applying a write one rendering update late
   *  after a view becomes visible, #1723); true when it wrote. */
  private settleStep(): boolean {
    if (this.state === "following") {
      return this.writeTop(this.followPosition());
    }
    // Through a local: a null check on `this.anchor` would keep it narrowed past `holdAnchor`, which can clear it.
    const taken = this.anchor;
    if (taken === null) {
      return false;
    }
    // Layout drift first, as a hold booked into `takenTop`: unbooked, the resize delivery after this frame's callbacks
    // would read the same change as drift again and move the text twice. What drift is left is the platform's.
    const before = viewOffset(this.scope);
    this.holdAnchor();
    const a = this.anchor;
    const drift = a === null ? null : screenDrift(this.scope, a);
    const held = viewOffset(this.scope) !== before;
    if (drift === null) {
      return held;
    }
    const r = this.writeBy(drift);
    if (r.retake) {
      this.retake();
    }
    return held || r.moved !== 0;
  }

  private endSettle(): void {
    const s = this.settle;
    this.settle = null;
    if (s !== null && s.frame !== 0) {
      cancelAnimationFrame(s.frame);
    }
  }

  /** A press drops the anchor until its layout settles, so what a click opens is not pushed back. */
  private openPress(from: ReadingState | null): void {
    if (this.press === null) {
      this.press = { still: 0, frames: 0, frame: 0, from };
      this.anchor = null;
      this.pressResized = false;
      this.queuePress();
    } else if (from !== null) {
      this.press.from = from;
    }
  }

  private queuePress(): void {
    const p = this.press;
    if (p?.frame !== 0) {
      return;
    }
    p.frame = requestAnimationFrame(() => {
      p.frame = 0;
      if (this.press !== p) {
        return;
      }
      // A slide the press started can sit pending, or in its delay, for frames that resize nothing.
      p.still = this.pressResized || this.viewAnimating() ? 0 : p.still + 1;
      this.pressResized = false;
      p.frames++;
      if (p.still >= RESTORE_HOLD_FRAMES || p.frames >= RESTORE_MAX_FRAMES) {
        this.closePress();
        return;
      }
      this.queuePress();
    });
  }

  /** Whether a finite animation runs in the view; an endless one (a spinner) never settles. */
  private viewAnimating(): boolean {
    return this.viewEl
      .getAnimations({ subtree: true })
      .some((a) => a.playState === "running" && a.effect?.getTiming().iterations !== Infinity);
  }

  private closePress(): void {
    const p = this.press;
    this.endPress();
    if (p === null) {
      return;
    }
    this.retake();
    this.rebase();
    if (
      p.from === "following" &&
      this.state === "reading" &&
      Math.abs(this.clampedTop() - this.followPosition()) <= edgeSlack()
    ) {
      this.setState("following");
    }
  }

  private endPress(): void {
    const p = this.press;
    this.press = null;
    if (p !== null && p.frame !== 0) {
      cancelAnimationFrame(p.frame);
    }
  }

  /** A collapse or expand the reader pressed: park on the content above it until the press's layout settles. */
  pressHold(): void {
    const from = this.state;
    this.setState("reading");
    this.openPress(from);
  }

  // ---- flights and jumps ----

  private openFlight(target: (() => number | null) | null = null): Promise<boolean> {
    this.endFlight(false);
    return new Promise((resolve) => {
      this.flight = {
        timer: setTimeout(() => {
          this.endFlight(true);
        }, FLIGHT_MAX_MS),
        seen: 0,
        done: [resolve],
        target,
      };
    });
  }

  /** A flight ends at its own `scrollend` or at `FLIGHT_MAX_MS` (landed), or at reader input or another jump (not);
   *  the text it stopped on is held. */
  private endFlight(landed: boolean): void {
    const f = this.flight;
    if (f === null) {
      return;
    }
    this.flight = null;
    clearTimeout(f.timer);
    // A smooth flight's destination is fixed when it starts, and layout above the target can move it meanwhile.
    const now = landed ? (f.target?.() ?? null) : null;
    if (now !== null) {
      this.writeTop(now);
    }
    this.retake();
    this.correct();
    this.landed();
    for (const done of f.done) {
      done(landed);
    }
  }

  /** End a flight unlanded without touching the view. */
  private leaveFlight(): void {
    const f = this.flight;
    if (f === null) {
      return;
    }
    this.flight = null;
    clearTimeout(f.timer);
    for (const done of f.done) {
      done(false);
    }
  }

  jumpInFlight(): boolean {
    return this.flight !== null;
  }

  /** Reduced motion is the owner's decision: a requested smooth jump lands instantly under it. */
  private behaviorFor(requested: ScrollBehavior | undefined): "instant" | "smooth" {
    if (requested === "instant" || requested === "auto") {
      return "instant";
    }
    return matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth";
  }

  /** Motion the caller overrides, a pending unattributed move included. */
  private dropMotion(): void {
    this.lastT = this.lastT < 0 ? -1 : this.clampedTop();
    this.gesture.forget();
    this.releaseRest();
    this.read = null;
    this.endSettle();
    this.endPress();
    this.endFlight(false);
  }

  /** Jump to an absolute offset and park the reader there, or follow when it lands on the end. Resolves true once the
   *  jump has landed, false when the reader's input or another jump took the scroller first. */
  jumpToOffset(px: number, behavior: "instant" | "smooth"): Promise<boolean> {
    this.dropMotion();
    this.edgeArmed = true;
    const max = this.max();
    const landing = Math.max(0, Math.min(Math.round(px), max));
    this.setState(landing >= max - edgeSlack() ? "following" : "reading");
    const b = this.behaviorFor(behavior);
    if (b === "instant" || Math.abs(landing - this.scrollEl.scrollTop) <= edgeSlack()) {
      this.writeTop(landing);
      this.retake();
      this.landed();
      return Promise.resolve(true);
    }
    const landed = this.openFlight();
    this.scrollEl.scrollTo({ top: landing, behavior: "smooth" });
    return landed;
  }

  /** Park the reader on `target`: a turn map jump, a search hit, a run card reveal. A target with no box keeps the
   *  reader Following rather than parking them on a guess. */
  jumpTo(target: HTMLElement, opts: ScrollIntoViewOptions = {}): void {
    this.dropMotion();
    // A jump is the reader moving; a flight's held-back page is asked when it ends (`endFlight`).
    this.edgeArmed = true;
    const behavior = this.behaviorFor(opts.behavior ?? "smooth");
    const before = this.scrollEl.scrollTop;
    target.scrollIntoView({ block: "start", ...opts, behavior });
    // Measured after the write: a skipped row takes its box only once `scrollIntoView` lays it out.
    const block = opts.block ?? "start";
    const landing = this.jumpLanding(target, block);
    const max = this.max();
    this.setState(landing !== null && landing < max - edgeSlack() ? "reading" : "following");
    if (
      landing !== null &&
      behavior === "smooth" &&
      Math.abs(landing - this.scrollEl.scrollTop) >= 1
    ) {
      void this.openFlight(this.relander(target, block, landing));
      return;
    }
    if (landing !== null && behavior === "instant") {
      this.writeTop(landing);
    }
    if (this.scrollEl.scrollTop !== before) {
      this.noteOwnWrite();
    }
    this.retake();
    this.landed();
  }

  /** A jump came to rest: no gesture and no resize says so, and what is around the landing may not be mounted. */
  private landed(): void {
    this.rebase();
    this.pokeTop();
    for (const cb of this.contentResizeListeners) {
      cb();
    }
  }

  /** Where `target`'s landing stands now; a target rebuilt meanwhile (find re-marking its hits) is found through the
   *  transcript entry that held it, which keeps its element. */
  private relander(
    target: HTMLElement,
    block: ScrollLogicalPosition,
    landing: number,
  ): () => number | null {
    const entry = target.closest(ENTRY_STAMP);
    const from = entry === null ? null : this.scrollFrameRect(entry);
    return () => {
      if (target.isConnected) {
        return this.jumpLanding(target, block);
      }
      const now = entry === null ? null : this.scrollFrameRect(entry);
      return from === null || now === null
        ? null
        : Math.max(0, Math.min(landing + now.top - from.top, this.max()));
    };
  }

  /** Move the scroller by `px` as an owner write that sets no reading state: a layout compensation. */
  shiftBy(px: number): void {
    this.attributePending();
    this.endSettle();
    const before = viewOffset(this.scope);
    const top = this.scrollEl.scrollTop;
    const t = Math.max(0, Math.min(Math.round(top + px), this.max()));
    // A delta for the reason `writeBy` gives.
    if (Math.abs(t - top) > edgeSlack()) {
      this.scrollEl.scrollBy({ top: t - top, behavior: "instant" });
      this.noteOwnWrite();
    } else {
      this.rest = t;
    }
    if (this.read !== null) {
      this.read.base += viewOffset(this.scope) - before;
    }
    // The instant write aborted a smooth flight, which fires no `scrollend` of its own (CSSOM View "perform a
    // scroll"), and the write's own falls inside its record.
    this.endFlight(true);
    this.retake();
    this.rebase();
  }

  /** `child`'s border-box block size as the view's resize observer last delivered it, or undefined before its first
   *  delivery; reads no layout. */
  childBlockSize(child: Element): number | undefined {
    return this.childSize.get(child);
  }

  /** The scrollport's block size as the scroller's resize observer last delivered it, or the window's before the
   *  first delivery; reads no layout. */
  portBlockSize(): number {
    return this.portSize > 0 ? this.portSize : window.innerHeight;
  }

  /** The element the owner holds on the reading line while Reading, or null while Following, in a press window or a
   *  flight, or with no laid-out text. A residency plan centres on it, so the owner and the window never hold two
   *  different lines. */
  readerAt(): Element | null {
    this.attributePending();
    if (!this.holding()) {
      return null;
    }
    if (this.anchor === null) {
      this.retake();
    }
    return this.anchor === null ? null : (resolveAnchor(this.viewEl, this.anchor)?.el ?? null);
  }

  /** Run a residency change (a mount, an unmount, a spacer resize, a fold) as one owner hold in this task: no frame
   *  reader, yielded task or later plan sees the change unanswered, and the delivery after it finds no drift. */
  heldMutation(fn: () => void): void {
    // Re-entrant: a nested change is answered by the outermost hold, one layout for the whole batch.
    if (this.mutating) {
      fn();
      return;
    }
    // A pending restore takes the anchor at its own write; a hold before it reads the view at a position the reader
    // is not at, forcing a layout per read.
    const restoring = this.pendingRestore !== null;
    if (!restoring) {
      this.attributePending();
    }
    if (!restoring && this.holding() && this.anchor === null) {
      this.retake();
    }
    this.mutating = true;
    try {
      fn();
    } catch (err) {
      // A change that threw is not complete; its owed landing and fill would fire on the next unrelated hold.
      this.resumeOwed = false;
      this.fillOwed = false;
      throw err;
    } finally {
      this.mutating = false;
    }
    if (this.resumeOwed) {
      // Following lands on the new end, so there is no anchor to hold.
      this.resumeOwed = false;
      this.resume();
    } else if (!restoring && this.holding()) {
      this.markHeldBand();
      this.holdAnchor();
    }
    if (!restoring) {
      this.floorAfter(!this.delivering);
    }
    if (this.fillOwed) {
      this.fillOwed = false;
      this.fillViewport();
    }
  }

  /** Mark the band's boxes the change added before the hold measures, as the follow frame does while Following
   *  (`markAddedBand`): a box left to the engine renders at its real size after the hold, and moves the text a frame
   *  before the near observer's hold answers it. Never inside the content delivery, whose loop the marks' layout
   *  would be (`nearJumpBoxes`). */
  private markHeldBand(): void {
    const records = this.delivering ? [] : (this.contentObserver?.takeRecords() ?? []);
    if (records.length === 0) {
      return;
    }
    this.settleNear(records);
    this.markAddedBand();
    queueMicrotask(() => {
      this.contentMutated();
    });
  }

  private contentMutated(): void {
    this.queueFollowFrame();
    for (const cb of this.mutateListeners) {
      cb();
    }
  }

  /** Whether the owner holds the reader's text now: Reading, with no press window or flight letting it go. */
  private holding(): boolean {
    return this.state === "reading" && this.press === null && this.flight === null;
  }

  private jumpLanding(target: HTMLElement, block: ScrollLogicalPosition): number | null {
    const box = this.scrollFrameRect(target);
    if (box === null) {
      return null;
    }
    const room = this.scrollEl.clientHeight - (box.bottom - box.top);
    let wanted = box.top;
    if (block === "center") {
      wanted = box.top - room / 2;
    } else if (block === "end") {
      wanted = box.top - room;
    }
    return Math.max(0, Math.min(wanted, this.max()));
  }

  /** Return to Following: the live-edge listeners mount what the landing shows, then the owner lands and settles. */
  resume(): void {
    // Inside a hold the content is mid-change: landing now forces a layout per read the hold repeats.
    if (this.mutating) {
      this.resumeOwed = true;
      return;
    }
    this.dropMotion();
    this.setState("following");
    this.anchor = null;
    for (const cb of [...this.liveEdgeListeners]) {
      cb();
    }
    this.rebase();
    this.correct();
    this.openSettle();
    this.publishReaderGesture();
  }

  scrollToBottom(): void {
    this.resume();
  }

  // ---- attach and detach ----

  /** Hand the scroller to a transcript view and take its saved reading state, reading no layout. Its scroll position
   *  lands in `applyPendingRestore`, which the caller runs after its last DOM write of the task. A fresh view attaches
   *  with `{scrollTop: 0, readingState: "following"}`. */
  attach(handle: ViewAttachHandle): void {
    this.dropMotion();
    this.clearFloor();
    this.setHeadroom(0);
    this.observeView(handle.el);
    this.attached = true;
    this.edgeArmed = false;
    this.setState(handle.readingState);
    this.pendingRestore = handle;
  }

  /** Land the attached view on its saved position, or a Following view on its follow position. The saved position is
   *  one scroll write and a Following view's pin a second, both after every DOM write of the task; the reads between
   *  them find the layout the first write laid out. The attach listeners run last, at the restored position. A no-op
   *  with none pending. */
  applyPendingRestore(): void {
    const handle = this.pendingRestore;
    if (handle === null) {
      return;
    }
    this.pendingRestore = null;
    // The write before any read: `writeTop` measures the end first, which would force the task's layout ahead of it.
    // The engine lands on a whole pixel, so the room takes the remainder and the text lands exact.
    const top = Math.max(0, Math.round(handle.scrollTop));
    this.setHeadroom(top - Math.max(0, handle.scrollTop));
    this.scrollEl.scrollTo({ top, behavior: "instant" });
    this.noteOwnWrite();
    // A Following view pins here, before the near marks: a pin left to the first content delivery would move farther
    // than the size change it answers (`correct`'s resize-loop invariant).
    if (this.state === "following") {
      this.correct();
    }
    const saved = handle.anchor;
    if (
      this.state === "reading" &&
      saved !== undefined &&
      resolveAnchor(handle.el, saved) !== null
    ) {
      this.anchor = { marks: saved.marks, takenTop: viewOffset(this.scope) };
    } else {
      this.retake();
    }
    // The task's own insertions reach the near targets only at the content observer's microtask, after this frame's
    // proximity is decided: a box built into a fresh view would show at its intrinsic size, then grow.
    this.observeNear(this.viewEl);
    // Every read before the floor's and the near marks' writes, which would dirty the layout the reads take.
    this.lastT = this.clampedTop();
    const near = this.nearJumpBoxes();
    this.nearQueued = false;
    this.openSettle();
    this.holdFloor();
    this.markNear(near);
    this.rebase();
    for (const cb of [...this.attachListeners]) {
      cb();
    }
  }

  /** Whether the attached view's saved position is not written yet: true from `attach` until `applyPendingRestore`. */
  restorePending(): boolean {
    return this.pendingRestore !== null;
  }

  /** The state `detach` parks the current view with, from layout reads alone, so a caller can take it at a clean
   *  layout ahead of the writes before its detach. It stays true while the view neither scrolls nor changes above the
   *  reader. The position is the one the view has with no headroom, which `attach` starts it with. */
  snapshot(): ViewScrollState {
    const anchor = this.state === "reading" ? readingAnchor(this.scope) : null;
    // The detach takes the older-page skeleton out from above the reader, moving their text up by its slot. The end
    // is read with the skeleton in: the held floor keeps it across the removal.
    const shift = anchor === null ? 0 : this.loadSkeletonSlot();
    return {
      scrollTop: Math.max(
        0,
        Math.min(this.scrollEl.scrollTop - shift - this.headroom, this.max() - this.headroom),
      ),
      readingState: this.state,
      ...(anchor === null ? {} : { anchor }),
    };
  }

  /** How far the content after the older-page skeleton moves up when it is removed; 0 with none in the view. */
  private loadSkeletonSlot(): number {
    const skel = this.viewEl.querySelector(`[id="${SKELETON_ID}"]`);
    if (skel === null) {
      return 0;
    }
    let next = skel.nextElementSibling;
    // The top sentinel follows the prepended skeleton but is drawn at its top (`order: -1`).
    while (next !== null && (next === this.topSentinel || next.getClientRects().length === 0)) {
      next = next.nextElementSibling;
    }
    return next === null ? 0 : next.getBoundingClientRect().top - skel.getBoundingClientRect().top;
  }

  /** Take the scroller from the current view and park it with `taken`, by default its `snapshot` now: abandon the
   *  older-page pass, drop the deferred folds, and disconnect the observers so the parked view produces no callback. */
  detach(taken: ViewScrollState = this.snapshot()): ViewScrollState {
    this.abandonLoadPass();
    // Both ahead of `dropMotion`, which would read the scroller for `lastT` and land a flight with its corrections and
    // its older-page request, for a view that is leaving.
    this.lastT = -1;
    this.leaveFlight();
    this.pendingRestore = null;
    this.deferred = [];
    this.dropMotion();
    this.cancelScrollbarWidth();
    this.cancelFollowFrame();
    this.clearFloor();
    this.attached = false;
    this.rest = -1;
    this.onLoadMore = null;
    this.hasMoreMessages = false;
    this.pageIn = null;
    this.disconnectView();
    this.setHeadroom(0);
    this.setState("following");
    return taken;
  }

  resetScrollState(): void {
    this.deferred = [];
    this.abandonLoadPass();
    this.dropMotion();
    this.cancelScrollbarWidth();
    this.cancelFollowFrame();
    this.anchor = null;
    this.lastT = -1;
    this.rest = -1;
    this.topNear = false;
    this.edgeArmed = false;
    this.pageIn = null;
    this.setLoadMore(null, false);
    this.setState("following");
  }

  private cancelFollowFrame(): void {
    if (this.followFrame !== 0) {
      cancelAnimationFrame(this.followFrame);
      this.followFrame = 0;
    }
  }

  // ---- observers ----

  private observeView(view: HTMLElement): void {
    this.viewEl = view;
    if (this.topSentinel !== null) {
      view.prepend(this.topSentinel);
      this.topObserver?.observe(this.topSentinel);
    }
    this.contentObserver?.disconnect();
    this.contentObserver?.observe(view, { childList: true, subtree: true, characterData: true });
    this.childObserver?.disconnect();
    this.childObserver?.observe(view, { childList: true });
    this.reobserveChildren();
    this.observeNear(view);
  }

  private disconnectView(): void {
    this.contentObserver?.disconnect();
    this.childObserver?.disconnect();
    if (this.topSentinel !== null) {
      this.topObserver?.unobserve(this.topSentinel);
      this.topNear = false;
    }
    for (const child of this.observedChildren) {
      this.resizeObserver?.unobserve(child);
    }
    this.observedChildren.clear();
    this.nearObserver?.disconnect();
    this.nearTargets.clear();
    this.nearTop = Number.NaN;
    this.nearUnseen.clear();
    this.nearAdded = false;
    this.flushNearSettled();
  }

  /** Run `cb` once every box observed so far, the current task's insertions included, has had its
   *  first near notification and a frame has then laid out with no turn resizing, so the next frame
   *  shows each box at its real size and moves none. */
  whenNearSettled(cb: () => void): void {
    const quiet = (): void => {
      this.whenLayoutQuiet(cb);
    };
    // After the content observer's microtask, which a mutation earlier in the task queued first.
    queueMicrotask(() => {
      if (this.nearUnseen.size === 0) {
        quiet();
      } else {
        this.nearSettledWaiters.push(quiet);
      }
    });
  }

  /** Run `cb` in the first animation frame after a frame that resized no turn, or `QUIET_FRAMES_MAX`
   *  frames on. Chromium decides a `content-visibility: auto` box's proximity after layout
   *  (third_party/blink/renderer/core/display_lock/display_lock_document_state.cc), so a box it
   *  starts or stops skipping resizes a frame later, and the pin answers it a frame late. */
  private whenLayoutQuiet(cb: () => void): void {
    let seen = -1;
    let frames = 0;
    const check = (): void => {
      // A frame's resize observations run after its animation-frame callbacks: this frame's read
      // covers the frame before it.
      if (seen === this.childResizes || ++frames > QUIET_FRAMES_MAX) {
        cb();
        return;
      }
      seen = this.childResizes;
      requestAnimationFrame(check);
    };
    requestAnimationFrame(check);
  }

  private flushNearSettled(): void {
    const waiters = this.nearSettledWaiters;
    this.nearSettledWaiters = [];
    for (const cb of waiters) {
      cb();
    }
  }

  /** Build the near observer for the scrollport's current height, if its lead changed: a rootMargin is fixed for an
   *  observer's lifetime. */
  private fitNearObserver(): void {
    const margin = Math.round(this.scrollEl.clientHeight * NEAR_LEAD);
    if (margin === this.nearMargin) {
      return;
    }
    this.nearMargin = margin;
    this.fitTopObserver(margin);
    this.nearObserver?.disconnect();
    const observer = new IntersectionObserver(
      (entries) => {
        this.onNear(entries);
      },
      { root: this.scrollEl, rootMargin: `${String(margin)}px 0px` },
    );
    this.nearObserver = observer;
    for (const box of this.nearTargets) {
      observer.observe(box);
      this.nearUnseen.add(box);
    }
  }

  /** The `[data-near]` toggle changes sizes in this task, after the previous paint and before the next frame's
   *  animation-frame callbacks, so it is corrected here, with the floor raised before the write. */
  private onNear(entries: readonly IntersectionObserverEntry[]): void {
    this.nearTop = this.scrollEl.scrollTop;
    for (const entry of entries) {
      entry.target.toggleAttribute("data-near", entry.isIntersecting);
      this.nearUnseen.delete(entry.target);
      if (!entry.isIntersecting) {
        this.floorStale = true;
      }
    }
    this.holdFloor();
    this.correct();
    this.floorAfter(true);
    if (this.nearUnseen.size === 0) {
      this.flushNearSettled();
    }
  }

  /** In a microtask, so the marks' layout lands after the write's own measurements and before the frame's resize loop. */
  private queueNearJump(): void {
    if (this.nearQueued) {
      return;
    }
    this.nearQueued = true;
    queueMicrotask(() => {
      // Cleared by a caller that ran the pass itself (`applyPendingRestore`).
      if (!this.nearQueued) {
        return;
      }
      this.nearQueued = false;
      this.markNear(this.nearJumpBoxes());
    });
  }

  /** After a move past `NEAR_JUMP`, the unmarked boxes now inside the near band, which `markNear` marks in this task
   *  and re-observes so the observer's next notification confirms or clears the mark. Gecko re-determines `content-visibility: auto` proximity
   *  inside the resize loop and any layout read applies it (`DetermineProximityToViewport`, `DoFlushPendingNotifications`
   *  in https://github.com/mozilla-firefox/firefox/blob/main/layout/base/PresShell.cpp), so a box the observer has not
   *  marked yet lays out mid-loop and resizes a turn already delivered. Never inside the content delivery, whose loop
   *  the marks' layout would be, nor in a microtask after it, which still runs inside that loop: a write the delivery
   *  makes is marked at its scroll event, before the next frame's loop. */
  private nearJumpBoxes(): Element[] {
    const t = this.scrollEl.scrollTop;
    if (this.delivering || Math.abs(t - this.nearTop) <= this.scrollEl.clientHeight * NEAR_JUMP) {
      return [];
    }
    this.nearTop = t;
    return this.bandBoxes();
  }

  /** The unmarked boxes inside the near band at the current layout. */
  private bandBoxes(): Element[] {
    if (this.nearObserver === null) {
      return [];
    }
    const port = this.scrollEl.getBoundingClientRect();
    const top = port.top - this.nearMargin;
    const bottom = port.bottom + this.nearMargin;
    const near: Element[] = [];
    for (const box of this.nearTargets) {
      // A box in a collapsed region is clipped, so the observer would unmark it at once. A box removed in this task
      // leaves the set only at the content observer's microtask.
      if (!box.isConnected || box.hasAttribute("data-near") || box.closest("[inert]") !== null) {
        continue;
      }
      const r = box.getBoundingClientRect();
      if (r.bottom >= top && r.top <= bottom) {
        near.push(box);
      }
    }
    return near;
  }

  /** Mark the band's unmarked boxes and converge, once a mutation added skippable boxes: the near observer meets them
   *  only after this frame renders, so they would show at their intrinsic estimate and grow a frame later. */
  private markAddedBand(): void {
    if (!this.nearAdded) {
      return;
    }
    this.nearAdded = false;
    const near = this.bandBoxes();
    if (near.length === 0) {
      return;
    }
    this.markNear(near);
    this.convergeBand();
    this.nearTop = this.scrollEl.scrollTop;
  }

  /** After marks: pin, then mark what the marks' growth moved into the band, until none is left. Each pass forces one
   *  layout; `BAND_PASSES` bounds them. */
  private convergeBand(): void {
    for (let pass = 0; pass < BAND_PASSES; pass++) {
      this.correct();
      const near = this.bandBoxes();
      if (near.length === 0) {
        return;
      }
      this.markNear(near);
    }
    this.correct();
  }

  /** The write half of the near jump, apart from its reads (`nearJumpBoxes`): a mark changes the box's size, so a
   *  mark between two reads forces a layout per box. */
  private markNear(boxes: readonly Element[]): void {
    const observer = this.nearObserver;
    if (observer === null) {
      return;
    }
    for (const box of boxes) {
      box.setAttribute("data-near", "");
      observer.unobserve(box);
      observer.observe(box);
    }
  }

  private fitTopObserver(margin: number): void {
    this.topObserver?.disconnect();
    const observer = new IntersectionObserver(
      (entries) => {
        const last = entries[entries.length - 1];
        if (last !== undefined) {
          this.noteHistoryEdge(last.isIntersecting);
        }
      },
      { root: this.scrollEl, rootMargin: `${String(margin)}px 0px 0px 0px`, threshold: 0 },
    );
    this.topObserver = observer;
    if (this.topSentinel?.isConnected === true) {
      observer.observe(this.topSentinel);
    }
  }

  /** Record whether the history edge is inside the lead, and ask for the next older page when it is. */
  noteHistoryEdge(near: boolean): void {
    this.topNear = near;
    this.pokeTop();
  }

  /** The reader moved since the view attached; an edge already inside the lead owes its page from here on. */
  private armEdge(): void {
    if (!this.edgeArmed) {
      this.edgeArmed = true;
      // Measured, not the observer's last report: a page that landed since pushed the edge away, and the report of
      // that arrives a frame after the scroll that arms it.
      this.topNear = this.historyEdgeNear();
      this.pokeTop();
    }
  }

  /** Whether the history edge stands inside the lead above the scrollport now; the observer's last report before
   *  its lead is sized. */
  private historyEdgeNear(): boolean {
    const edge = this.topSentinel;
    if (this.nearMargin < 0) {
      return this.topNear;
    }
    if (edge?.isConnected !== true || edge.getClientRects().length === 0) {
      return false;
    }
    return (
      edge.getBoundingClientRect().top >=
      this.scrollEl.getBoundingClientRect().top - this.nearMargin
    );
  }

  private pokeTop(): void {
    if (!this.topNear) {
      return;
    }
    if (this.pageIn !== null) {
      this.seatOlder(this.pageIn);
      return;
    }
    if (this.edgeArmed) {
      this.maybeLoadMore();
    }
  }

  /** Resolves once no reader gesture is open: now, at the gesture's end, or when a jump or a detach drops it. Older
   *  history seats only at rest: a slice can be taller than any room a gesture could absorb it into, so a seat during
   *  one leaves the reader at a false top until the gesture ends. */
  whenAtRest(): Promise<void> {
    if (!this.gesture.isOpen()) {
      return Promise.resolve();
    }
    return new Promise((done) => {
      this.restWaiters.push(done);
    });
  }

  /** The room a growth above the reader can still take inside their gesture: the headroom while one is open, past
   *  which the growth leaves content above the scroller's origin until the rebase; unbounded at rest. */
  roomInGesture(): number {
    return this.gesture.isOpen() ? this.headroom : Number.POSITIVE_INFINITY;
  }

  private releaseRest(): void {
    for (const done of this.restWaiters.splice(0)) {
      done();
    }
  }

  /** Seat one older slice through the view's door with no gesture open, holding the reader's text; a gesture's end
   *  re-asks (`gestureEnded`). A Following reader over content that already overflows asked for nothing older;
   *  Reading re-asks (`setState`). */
  private seatOlder(older: () => boolean): void {
    if (this.gesture.isOpen() || (this.state === "following" && this.scrollableBy() > 0)) {
      return;
    }
    const seat = { seated: false };
    this.heldMutation(() => {
      seat.seated = older();
    });
    // `topNear` is the delivery before the seat; re-observing asks for one measured after it, so the next slice
    // waits for this one's layout instead of seating the whole history in one task.
    const sentinel = this.topSentinel;
    if (seat.seated && sentinel !== null) {
      this.topObserver?.unobserve(sentinel);
      this.topObserver?.observe(sentinel);
    }
  }

  private settleNear(records: readonly MutationRecord[]): void {
    const observer = this.nearObserver;
    if (observer === null) {
      return;
    }
    // Removals first: a node moved within one record is listed as both, and must stay observed.
    for (const record of records) {
      for (const node of record.removedNodes) {
        if (node instanceof Element) {
          forEachSkippable(node, (box) => {
            observer.unobserve(box);
            this.nearTargets.delete(box);
            this.nearUnseen.delete(box);
          });
        }
      }
      for (const node of record.addedNodes) {
        if (node instanceof Element && this.observeNear(node) > 0) {
          this.nearAdded = true;
        }
      }
    }
    if (this.nearUnseen.size === 0) {
      this.flushNearSettled();
    }
  }

  /** Observe the skippable boxes under `root` not observed yet, so one seen stays out of `nearUnseen`; returns how
   *  many. */
  private observeNear(root: Element): number {
    const observer = this.nearObserver;
    if (observer === null) {
      return 0;
    }
    let added = 0;
    forEachSkippable(root, (box) => {
      if (this.nearTargets.has(box)) {
        return;
      }
      observer.observe(box);
      this.nearTargets.add(box);
      this.nearUnseen.add(box);
      added++;
    });
    return added;
  }

  /** Observe every view child but the history sentinel; returns how many observed children went away. */
  private reobserveChildren(): number {
    const observer = this.resizeObserver;
    if (observer === null) {
      return 0;
    }
    const current = new Set<Element>();
    for (const child of this.viewEl.children) {
      if (child !== this.topSentinel) {
        current.add(child);
      }
    }
    let removed = 0;
    for (const child of this.observedChildren) {
      if (!current.has(child)) {
        observer.unobserve(child);
        this.observedChildren.delete(child);
        removed++;
      }
    }
    for (const child of current) {
      if (!this.observedChildren.has(child)) {
        observer.observe(child);
        this.observedChildren.add(child);
      }
    }
    return removed;
  }

  /** `--scrollbar-w` is read by the scroller's own `padding-inline`, so writing it inside the resize delivery would
   *  resize a box already delivered in this loop. */
  private scheduleScrollbarWidth(): void {
    if (this.gutterFrame !== 0) {
      return;
    }
    this.gutterFrame = requestAnimationFrame(() => {
      this.gutterFrame = 0;
      this.publishScrollbarWidth();
    });
  }

  private cancelScrollbarWidth(): void {
    if (this.gutterFrame !== 0) {
      cancelAnimationFrame(this.gutterFrame);
      this.gutterFrame = 0;
    }
  }

  /** A classic scrollbar takes its width out of the scroller's content box, so the column centred inside lands half a
   *  scrollbar off the composer unless the scroller gives that width back. */
  private publishScrollbarWidth(): void {
    if (!this.publishesGutter) {
      return;
    }
    const next = `${String(this.scrollEl.offsetWidth - this.scrollEl.clientWidth)}px`;
    if (next === this.scrollbarWidth) {
      return;
    }
    this.scrollbarWidth = next;
    document.documentElement.style.setProperty("--scrollbar-w", next);
  }

  // ---- reads and registrations ----

  readingState(): ReadingState {
    return this.state;
  }

  /** Where the scroller stands once the owner answers this frame's layout, writing nothing: the follow position while
   *  Following with no gesture or flight holding the write back, else where it stands now. */
  landingTop(): number {
    if (this.state === "following" && this.flight === null && !this.gesture.isOpen()) {
      return this.followPosition();
    }
    return this.clampedTop();
  }

  /** Whether a reader gesture is open on this scroller. */
  gestureOpen(): boolean {
    return this.gesture.isOpen();
  }

  readingLineOffset(): number {
    return readingLineOffset(this.scrollEl);
  }

  onReadingStateChange(cb: (s: ReadingState) => void): void {
    this.stateListeners.push(cb);
  }

  /** Register `cb` on the transcript's own MutationObserver; returns the unregister. */
  onTranscriptMutate(cb: () => void): () => void {
    return register(this.mutateListeners, cb);
  }

  /** Register `cb` for a gesture in which the reader states where they want to be: a scroll of theirs, or a request
   *  for the live edge; returns the unregister. */
  onReaderGesture(cb: () => void): () => void {
    return register(this.readerGestureListeners, cb);
  }

  private publishReaderGesture(): void {
    this.armEdge();
    for (const cb of this.readerGestureListeners) {
      cb();
    }
  }

  /** Register `cb` for a change of what the scrollport shows that no gesture announces: a size change in one of the
   *  view's own cards or in the scrollport, or a jump that came to rest; returns the unregister. */
  onContentResize(cb: () => void): () => void {
    return register(this.contentResizeListeners, cb);
  }

  /** Register `cb` for the reader asking for the live edge, called in Following before the landing write, so what it
   *  mounts is laid out by the frame the reader lands in; returns the unregister. */
  onLiveEdgeRequest(cb: () => void): () => void {
    return register(this.liveEdgeListeners, cb);
  }

  /** Register `cb` for a view taking the scroller; returns the unregister. */
  onAttach(cb: () => void): () => void {
    return register(this.attachListeners, cb);
  }

  /** Register `cb` for a scroll that has settled into one frame; returns the unregister. */
  onViewportChange(cb: () => void): () => void {
    return register(this.viewportListeners, cb);
  }

  private dispatchViewportChange(): void {
    if (this.viewportFrame !== 0 || this.viewportListeners.length === 0) {
      return;
    }
    this.viewportFrame = requestAnimationFrame(() => {
      this.viewportFrame = 0;
      for (const cb of [...this.viewportListeners]) {
        cb();
      }
    });
  }

  setAnchorProvider(fn: (() => HTMLElement | null) | null): void {
    this.anchorProvider = fn;
  }

  /** Set the resume control's label; the tooltip carries it where the label is hidden (the phone, a narrow gutter). */
  setResumeLabel(text: string): void {
    const btn = this.resumeBtn();
    const label = btn.querySelector("span");
    if (label !== null) {
      label.textContent = text;
    }
    btn.dataset["tooltip"] = text;
  }

  /** Apply `mutate` now if Following, or queue it until the reader returns: content must never disappear from above
   *  the reader through no action of their own. */
  deferWhileReading(mutate: () => void): void {
    if (this.state === "following") {
      mutate();
      return;
    }
    this.deferred.push(mutate);
  }

  setLoadMore(fn: (() => void) | null, hasMore: boolean): void {
    this.onLoadMore = fn;
    const moved = this.hasMoreMessages !== hasMore;
    this.hasMoreMessages = hasMore;
    if (moved) {
      this.rebase();
    }
    this.pokeTop();
  }

  /** Give the attached view a door it seats older content through itself: `older` seats one slice in this task and
   *  says whether it seated any. Asked whenever the history edge nears; null closes it. */
  setPageIn(older: (() => boolean) | null): void {
    this.pageIn = older;
    this.pokeTop();
  }

  /** The client-space y above which content sits past the history edge's lead and then some, so unmounting it
   *  asks the door for nothing back. */
  keepsFrom(): number {
    const top = this.scrollEl.getBoundingClientRect().top;
    return top - 2 * NEAR_LEAD * this.scrollEl.clientHeight;
  }

  /** Fetch until the scroller overflows. */
  fillViewport(): void {
    // Inside a hold the content is mid-change: measuring it forces a layout the hold's own read repeats.
    if (this.mutating) {
      this.fillOwed = true;
      return;
    }
    if (this.scrollableBy() > 0) {
      return;
    }
    this.maybeLoadMore(true);
  }

  /** How far the transcript can scroll: content height minus viewport height, 0 when it fits. The headroom is no
   *  content, so a window that only overflows by it still fetches. */
  scrollableBy(): number {
    return Math.max(0, this.scrollEl.scrollHeight - this.headroom - this.scrollEl.clientHeight);
  }

  /** The single owner of the state and of the resume control's visibility (visible while Reading). */
  private setState(next: ReadingState): void {
    if (this.state === next) {
      return;
    }
    this.state = next;
    if (this.read !== null) {
      this.read.base = this.clampedTop();
    }
    // A focused control that hides leaves the focus navigation starting point in place, so the next Tab goes on
    // after it (HTML "sequential focus navigation"); moving focus here would send that Tab back into the transcript.
    this.resumeBtn().classList.toggle("hidden", next === "following");
    if (next === "following") {
      this.flushDeferred();
    } else if (this.topNear && this.pageIn !== null) {
      this.seatOlder(this.pageIn);
    }
    for (const cb of this.stateListeners) {
      cb(next);
    }
  }

  private flushDeferred(): void {
    if (this.deferred.length === 0) {
      return;
    }
    const queue = this.deferred;
    this.deferred = [];
    for (const fn of queue) {
      fn();
    }
  }

  /** Where `el` sits in the scroller's scroll frame, or null with no box. Rects, never `offsetTop`: a bubble's
   *  offsetParent is its own `content-visibility: auto` row, which `contain: paint` makes a containing block. */
  private scrollFrameRect(el: Element): { top: number; bottom: number } | null {
    if (!el.isConnected || el.getClientRects().length === 0) {
      return null;
    }
    const rect = el.getBoundingClientRect();
    const origin = this.scrollEl.getBoundingClientRect().top + this.scrollEl.clientTop;
    return {
      top: this.scrollEl.scrollTop + (rect.top - origin),
      bottom: this.scrollEl.scrollTop + (rect.bottom - origin),
    };
  }

  // ---- older pages ----

  private maybeLoadMore(force = false): void {
    // A smooth flight toward an early turn crosses the history edge on its way; the forced call is a caller stating a
    // need, so it still runs.
    if (!force && this.flight !== null) {
      return;
    }
    if (!this.hasMoreMessages || this.loadingMore || this.onLoadMore === null) {
      return;
    }
    this.loadingMore = true;
    const skel = loadMoreSkeleton();
    skel.id = SKELETON_ID;
    const firstContent = (): Element | null =>
      [...this.viewEl.children].find((c) => c !== this.topSentinel && c !== skel) ?? null;
    const ref = firstContent();
    this.viewEl.prepend(skel);
    this.holdFloor();
    this.correct();
    this.floorAfter(true);
    this.onLoadMore();
    const observer = new MutationObserver(() => {
      if (maybeEl(SKELETON_ID) === null) {
        this.endLoadPass();
        // A short page may leave the edge inside the lead, and before the reader moves only an underfilled window asks
        // again; an empty one stays quiet until the edge re-enters, or the same failing request would loop.
        if (firstContent() !== ref) {
          if (this.edgeArmed) {
            this.pokeTop();
          } else {
            this.fillViewport();
          }
        }
      }
    });
    const safetyTimer = setTimeout(() => {
      this.abandonLoadPass();
    }, 15_000);
    this.pendingLoad = (): void => {
      observer.disconnect();
      clearTimeout(safetyTimer);
    };
    observer.observe(this.viewEl, { childList: true });
  }

  /** End the pagination pass in flight; idempotent, and safe with no pass. */
  private endLoadPass(): void {
    const end = this.pendingLoad;
    this.pendingLoad = null;
    this.loadingMore = false;
    end?.();
  }

  /** Ending the pass first stops the removal below from being read as the fetch completing. */
  private abandonLoadPass(): void {
    this.endLoadPass();
    this.viewEl.querySelector(`[id="${SKELETON_ID}"]`)?.remove();
  }
}

function register<T>(list: T[], cb: T): () => void {
  list.push(cb);
  return () => {
    const at = list.indexOf(cb);
    if (at >= 0) {
      list.splice(at, 1);
    }
  };
}

/** A second scroll-follow over another transcript-shaped view, with the chat's reading rules: it follows the live
 *  edge until the reader scrolls up, and `resumeBtn` takes them back. */
export interface FollowScroller {
  /** Hand the scroller to a view with the state it was parked in, landing it at once. */
  attach(handle: ViewAttachHandle): void;
  /** Take the scroller from the current view and return the state to park it with; closes its page-in door. */
  detach(): ViewScrollState;
  /** Whether the reader follows the live edge. */
  following(): boolean;
  /** `ScrollController.setPageIn` for the attached view. */
  setPageIn(older: (() => boolean) | null): void;
  /** `ScrollController.keepsFrom`. */
  keepsFrom(): number;
}

/** Build a follower over `view` inside `scroller`. It never publishes `--scrollbar-w`, which the chat owns. */
export function createFollowScroller(
  view: HTMLElement,
  scroller: HTMLElement,
  resumeBtn: HTMLElement,
): FollowScroller {
  const c = new ScrollController(view, scroller, () => resumeBtn, false);
  c.init();
  return {
    attach: (handle) => {
      c.attach(handle);
      c.applyPendingRestore();
    },
    detach: () => c.detach(),
    following: () => c.readingState() === "following",
    setPageIn: (older) => {
      c.setPageIn(older);
    },
    keepsFrom: () => c.keepsFrom(),
  };
}
