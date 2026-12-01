// The screen's shape, decided once from its two edges. The stylesheet copies these queries into each block that draws
// by them, since CSS cannot import a constant; `phone-layout-css.test.ts` pins every copy.

/** A phone upright: a narrow layout viewport. */
const NARROW = "(width <= 48rem)";

/** A phone on its side: 30rem is under every tablet's short edge and over every phone's. The layout viewport is the
 *  one a soft keyboard does not move, so raising the keyboard never changes the shape. */
const SHORT = "(height <= 30rem)";

/** A phone on its side with no fine pointer to drive the wide layout. */
const SHORT_TOUCH_QUERY = `${SHORT} and (not (any-pointer: fine))`;

/** Phone-shaped, narrow or short whatever the pointer: no turn map, and a web page shown at Fill. */
export const PHONE_SHAPED_QUERY = `${NARROW}, ${SHORT}`;

/** The phone layout: the sidebar a drawer behind the header's menu button, upright or on its side. */
export const PHONE_LAYOUT_QUERY = `${NARROW}, ${SHORT_TOUCH_QUERY}`;

/** Whether the screen gets the phone layout now. */
export function phoneLayout(): boolean {
  return matchMedia(PHONE_LAYOUT_QUERY).matches;
}

/** Whether the screen is a phone on its side now. */
export function shortTouchScreen(): boolean {
  return matchMedia(SHORT_TOUCH_QUERY).matches;
}

/** Calls `fn` each time the screen turns into or out of a phone on its side; returns the disposer. */
export function followShortTouchScreen(fn: () => void): () => void {
  const mq = matchMedia(SHORT_TOUCH_QUERY);
  mq.addEventListener("change", fn);
  return () => {
    mq.removeEventListener("change", fn);
  };
}
