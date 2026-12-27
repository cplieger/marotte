// Transcript disclosures: a card header is its disclosure's hit target, forwarding to the one control that keeps
// `aria-expanded`, the Tab stop and the chevron rotation, and every box opens and shuts with one slide.

/**
 * Anything in a header row that owns its click, by kind: `summary` and `label` activate something else,
 * `[contenteditable]` places a caret.
 */
export const OWNS_ITS_CLICK =
  "a[href],area[href],button,input,select,textarea,summary,label," +
  "[role=button],[role=link],[role=checkbox],[role=menuitem],[contenteditable]";

/** Whether `target` in `row` is or sits in a control nested in the row, which keeps its own click. */
export function ownsItsClick(target: Element, row: Element): boolean {
  const owner = target.closest(OWNS_ITS_CLICK);
  // Bounded to the row: `closest` walks past it, and the row may itself be a control.
  return owner !== null && owner !== row && row.contains(owner);
}

/** Make every part of `row` activate `control`, except a nested control and a click that ends a selection in the row. */
export function wireRowToggle(row: HTMLElement, control: HTMLElement): void {
  // A press target with no role or tab stop: the tag lets a hit test find it.
  row.dataset["rowToggle"] = "";
  row.addEventListener("click", (e: Event) => {
    const target = e.target;
    if (!(target instanceof Element)) {
      return;
    }
    if (ownsItsClick(target, row)) {
      return;
    }
    if (hasSelectionIn(row)) {
      return;
    }
    // A detached control keeps its listeners (a tool card removes its chevron), so an unrefused forward would fire it.
    if (!control.isConnected) {
      return;
    }
    control.click();
  });
}

const slides = new WeakMap<HTMLElement, { anim: Animation; open: boolean }>();

/**
 * Slide `box` between its heights on either side of `apply(open)`: the transcript's one disclosure motion, at the
 * `createDisclosure` tween's tokens, in every engine. A CSS `block-size: auto` transition needs `interpolate-size`,
 * which only Chromium ships (https://webkit.org/b/295132, https://bugzil.la/1945962). A close keeps the content
 * applied until the slide ends; reduced motion, an unrendered box and `motion: false` flip at once, cancelling a
 * slide still running. `fade` carries the box's opacity from 0 or to 0 in the same tween. `closedHeight`, when the
 * caller knows it, spares a close its measuring layout of the shut box, which would clamp a scroller beside the box.
 */
export function slideBox(
  box: HTMLElement,
  open: boolean,
  apply: (open: boolean) => void,
  {
    motion = true,
    fade = false,
    closedHeight,
  }: { readonly motion?: boolean; readonly fade?: boolean; readonly closedHeight?: number } = {},
): void {
  // Checked before the first geometry read, so a motionless flip forces no layout. A slide being cut still reads
  // it before the cancel: that layout clamps a scrolling box's offset to the slide's height, and a flip without it
  // leaves the box scrolled past its content.
  const still = !motion || matchMedia("(prefers-reduced-motion: reduce)").matches;
  const measured = !still || slides.has(box);
  const from = measured ? box.getBoundingClientRect().height : 0;
  const offsets = still ? [] : scrolledOffsets(box);
  let fromOpacity: string | undefined;
  if (fade && !still) {
    // A reversed slide fades on from where the one it replaces stood, not from an end.
    fromOpacity = slides.has(box) ? getComputedStyle(box).opacity : open ? "0" : "1";
  }
  slides.get(box)?.anim.cancel();
  slides.delete(box);
  if (still || box.getClientRects().length === 0) {
    apply(open);
    return;
  }
  let to: number;
  if (!open && closedHeight !== undefined) {
    to = closedHeight;
    if (from === to) {
      apply(false);
      return;
    }
  } else {
    apply(open);
    to = box.getBoundingClientRect().height;
    if (from === to) {
      return;
    }
    if (!open) {
      apply(true);
    }
  }
  const style = getComputedStyle(box);
  // `clip` is no scroll container (CSS Overflow 3), so a scroller under it would read and paint offset 0 mid-slide.
  const clip = style.overflowY === "visible" || style.overflowY === "clip" ? "clip" : "hidden";
  // A min or max size still applied until the slide ends can sit outside `from`..`to` (a close's `closedHeight` under
  // a floor, a cap under the floor it yields to); it would beat `blockSize` (CSS 2.1 §10.7), hold the box, then snap.
  const frames: PropertyIndexedKeyframes = {
    blockSize: [`${String(from)}px`, `${String(to)}px`],
    minBlockSize: ["0px", "0px"],
    maxBlockSize: ["none", "none"],
    overflow: [clip, clip],
    ...(fromOpacity !== undefined ? { opacity: [fromOpacity, open ? "1" : "0"] } : {}),
  };
  let anim: Animation;
  try {
    anim = box.animate(frames, {
      duration: durationMs(style.getPropertyValue("--uip-disclosure-duration")),
      easing: style.getPropertyValue("--uip-disclosure-easing").trim() || "ease",
      // A close holds its end until `apply(false)`: an unfilled last frame lays the box out open, which clamps a
      // scroller to that layout. An open's fill would pin the measured height over later growth.
      fill: open ? "none" : "forwards",
    });
  } catch {
    // WAAPI throws a TypeError on an easing the engine cannot parse; the state still flips.
    apply(open);
    return;
  }
  // The layouts read above (a cancel, either end's measure) can clamp the box's offset, or a scroller's around it, at
  // a height the slide is not at. The box's own then clamps to the slide's first frame.
  for (const [scroller, top] of offsets) {
    scroller.scrollTop = top;
  }
  slides.set(box, { anim, open });
  // A cancelled slide rejects `finished`: the slide that replaced it owns the state.
  anim.finished.then(
    () => {
      slides.delete(box);
      if (!open) {
        apply(false);
        anim.cancel();
      }
    },
    () => undefined,
  );
}

/** `box` and each element around it that is scrolled down, with its offset. */
function scrolledOffsets(box: HTMLElement): (readonly [Element, number])[] {
  const offsets: (readonly [Element, number])[] = [];
  for (let e: Element | null = box; e !== null; e = e.parentElement) {
    if (e.scrollTop !== 0) {
      offsets.push([e, e.scrollTop]);
    }
  }
  return offsets;
}

/** Whether a `slideBox` slide is running on `box`. */
export function isSliding(box: HTMLElement): boolean {
  return slides.has(box);
}

/** Where `box` is heading: a slide's target while one runs (a closing box still renders open), else `settled`. */
export function targetOpen(box: HTMLElement, settled: boolean): boolean {
  return slides.get(box)?.open ?? settled;
}

const folds = new WeakMap<HTMLElement, Animation[]>();

/** Set on a folding body while it fades and slides shut: 29-turns.css withholds the folded body's rules under it. */
const FOLD_CLOSING_ATTR = "data-fold-closing";

export interface TurnFold {
  readonly body: HTMLElement;
  readonly folded: boolean;
  readonly apply: () => void;
}

/**
 * Fold or unfold each turn `body` on either side of its `apply()`, the card's state flip, in the fold's two beats
 * (29-turns.css `--fold-slide`): a close fades the content out, slides shut once the fade is nearly done, and only then
 * lets the folded rules apply; an open slides first with the content transparent, then fades it in. Script-driven for
 * the same reason as `slideBox`. Every body is measured, then every flip runs; reduced motion returns there. Otherwise
 * each body's renderedness is read once, an unrendered or off-screen one is left flipped, and the rest are planned and
 * animated, so a bulk fold forces a constant number of layouts rather than two per body.
 */
export function slideTurnFolds(items: readonly TurnFold[]): void {
  const froms = items.map(({ body }) => {
    const before = getComputedStyle(body);
    const r = body.getBoundingClientRect();
    const port = body.closest("[data-scroll-owner]")?.getBoundingClientRect() ?? {
      top: 0,
      bottom: document.documentElement.clientHeight,
    };
    return {
      h: r.height,
      // A body outside its scrollport flips with no slide: no one sees it, and a slide there is a composited layer the
      // size of the body, which the window's own folds above the reader would start on every pass.
      seen: r.bottom > port.top && r.top < port.bottom,
      start: before.paddingBlockStart,
      end: before.paddingBlockEnd,
      opacity: before.opacity,
    };
  });
  for (const { body, apply } of items) {
    for (const a of folds.get(body) ?? []) {
      a.cancel();
    }
    folds.delete(body);
    body.removeAttribute(FOLD_CLOSING_ATTR);
    apply();
  }
  if (matchMedia("(prefers-reduced-motion: reduce)").matches) {
    return;
  }
  const moving = items.flatMap((item, i) => {
    const from = froms[i];
    return from === undefined || !from.seen || item.body.getClientRects().length === 0
      ? []
      : [{ ...item, from }];
  });
  for (const { body, folded } of moving) {
    if (folded) {
      body.setAttribute(FOLD_CLOSING_ATTR, "");
    }
  }
  const planned = moving.map(({ body, folded, from }) => ({
    body,
    beats: foldBeats(body, folded, from),
  }));
  for (const { body, beats } of planned) {
    animateFold(body, beats);
  }
}

type FoldBeat = [Keyframe[] | PropertyIndexedKeyframes, KeyframeAnimationOptions];

/** The two beats of one body's fold from `from`, measuring its flipped layout. */
function foldBeats(
  body: HTMLElement,
  folded: boolean,
  from: { h: number; start: string; end: string; opacity: string },
): FoldBeat[] {
  const style = getComputedStyle(body);
  const time = (name: string): number => durationMs(style.getPropertyValue(name));
  const ease = (name: string): string => style.getPropertyValue(name).trim() || "ease";
  const slide = time("--fold-slide");
  const to = folded
    ? { h: 0, start: "0px", end: "0px" }
    : {
        h: body.getBoundingClientRect().height,
        start: style.paddingBlockStart,
        end: style.paddingBlockEnd,
      };
  const box = {
    blockSize: [`${String(from.h)}px`, `${String(to.h)}px`],
    paddingBlockStart: [from.start, to.start],
    paddingBlockEnd: [from.end, to.end],
  };
  const exit = time("--dur-exit");
  return folded
    ? [
        [
          { opacity: [from.opacity, "0"] },
          { duration: exit, easing: ease("--ease-exit"), fill: "forwards" },
        ],
        [
          box,
          { duration: slide, delay: exit * 0.8, easing: ease("--ease-standard"), fill: "both" },
        ],
      ]
    : [
        [box, { duration: slide, easing: ease("--ease-standard") }],
        [
          { opacity: [from.opacity, "1"] },
          {
            duration: time("--dur-standard"),
            delay: slide,
            easing: ease("--ease-enter"),
            fill: "backwards",
          },
        ],
      ];
}

function animateFold(body: HTMLElement, beats: readonly FoldBeat[]): void {
  const anims: Animation[] = [];
  try {
    for (const [frames, timing] of beats) {
      anims.push(body.animate(frames, timing));
    }
  } catch {
    // WAAPI throws a TypeError on an easing the engine cannot parse; the state has already flipped.
    for (const a of anims) {
      a.cancel();
    }
    body.removeAttribute(FOLD_CLOSING_ATTR);
    return;
  }
  folds.set(body, anims);
  // A cancelled beat rejects `finished`: the fold that replaced it owns the body.
  Promise.all(anims.map((a) => a.finished)).then(
    () => {
      folds.delete(body);
      body.removeAttribute(FOLD_CLOSING_ATTR);
      for (const a of anims) {
        a.cancel();
      }
    },
    () => undefined,
  );
}

/** A CSS `<time>` token in ms: `200ms` or `0.2s`. */
function durationMs(token: string): number {
  const t = token.trim();
  const n = parseFloat(t);
  if (!Number.isFinite(n)) {
    return 0;
  }
  return t.endsWith("ms") ? n : n * 1000;
}

/**
 * Give a native `<details>` the slide: its summary's activation (click, Enter, Space) toggles through `slideBox`.
 * A programmatic `open` write still snaps, which find-in-chat's reveal relies on.
 */
export function wireDetailsSlide(details: HTMLDetailsElement): void {
  const summary = details.querySelector<HTMLElement>(":scope > summary");
  summary?.addEventListener("click", (e) => {
    if (e.defaultPrevented) {
      return;
    }
    e.preventDefault();
    slideDetails(details, !targetOpen(details, details.open));
  });
}

/** Open or close `details` through the slide; `motion: false` flips it with no geometry read. */
export function slideDetails(details: HTMLDetailsElement, open: boolean, motion = true): void {
  slideBox(
    details,
    open,
    (o) => {
      details.open = o;
    },
    { motion },
  );
}

/**
 * Whether this click ends a selection in `row`. Checked at click time: a drag leaves the selection standing through
 * `mouseup`, while a selection elsewhere was collapsed by this click's mousedown.
 */
export function hasSelectionIn(row: HTMLElement): boolean {
  const sel = row.ownerDocument.defaultView?.getSelection() ?? null;
  if (sel === null || sel.isCollapsed || sel.rangeCount === 0) {
    return false;
  }
  const anchor = sel.getRangeAt(0).commonAncestorContainer;
  return row.contains(anchor) || anchor.contains(row);
}

/**
 * A `role="button"` element, not a `<button>`, for a control whose words are content (a run's name): neither
 * Chromium nor WebKit selects text inside a `<button>`, and those words must stay selectable to quote. Click, Enter
 * and Space call `activate` with their event; a click that ends a selection in it does not.
 */
export function selectableButton(
  tag: "div" | "span",
  className: string,
  activate: (e: MouseEvent | KeyboardEvent) => void,
): HTMLElement {
  const btn: HTMLElement = document.createElement(tag);
  btn.className = className;
  btn.setAttribute("role", "button");
  btn.tabIndex = 0;
  btn.addEventListener("click", (e: MouseEvent) => {
    if (!hasSelectionIn(btn)) {
      activate(e);
    }
  });
  btn.addEventListener("keydown", (e: KeyboardEvent) => {
    if (e.target === btn && (e.key === "Enter" || e.key === " ")) {
      e.preventDefault();
      activate(e);
    }
  });
  return btn;
}
