// How a steer note's message is shaped, decided once for the note that draws it (`fundamentals/steer-note.ts`) and the
// spacer that prices it before it mounts (`block-heights.ts`). Pure: no DOM.

import type { SteerOrigin } from "./types.js";

/** Lines a clamping note's message shows before its opener appears. */
export const STEER_CLAMP_LINES = 4;

/** Whether a note of `origin` clamps its message: only user-origin words do, the reader's or an API caller's; a
 *  workflow's message is the news itself and shows in full. */
export function steerClamps(origin: SteerOrigin): boolean {
  return origin === "user";
}
