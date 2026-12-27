// Which turn cards a transcript view mounts: a band around the reader's card, each run of the turns outside it
// standing as one gap box at their priced height, so the document's height does not depend on the band.

import { join } from "@cplieger/keyenc";
import { TURN_GAP_PX } from "./block-heights.js";

/** How many scrollports of cards the band holds on each side of the reader's card. */
export const CARD_BAND_VIEWPORTS = 2;

/** A run of turns outside the band, drawn as one box. */
export interface TurnGap {
  readonly key: string;
  readonly turnIDs: readonly string[];
  /** The run's cards and the gaps between them; the column draws the gaps around the box itself. */
  readonly px: number;
}

export function isTurnGap(item: object): item is TurnGap {
  return "turnIDs" in item;
}

/** The indices `[from, to)` of `ids` around `at`: each side grows one card at a time until its priced height reaches
 *  `reach` px or the list ends. */
export function bandAround(
  ids: readonly string[],
  at: number,
  reach: number,
  price: (id: string) => number,
): { from: number; to: number } {
  let from = at;
  let to = at + 1;
  for (let above = 0; from > 0 && above < reach;) {
    from--;
    above += price(ids[from] ?? "") + TURN_GAP_PX;
  }
  for (let below = 0; to < ids.length && below < reach; to++) {
    below += price(ids[to] ?? "") + TURN_GAP_PX;
  }
  return { from, to };
}

/** The view's children in order: each banded turn as itself, each run of the others as one gap. */
export function viewItems<T extends { readonly id: string }>(
  turns: readonly T[],
  band: ReadonlySet<string>,
  price: (id: string) => number,
): (T | TurnGap)[] {
  const out: (T | TurnGap)[] = [];
  let run: string[] = [];
  const close = (): void => {
    const first = run[0];
    if (first !== undefined) {
      const px = run.reduce((sum, id) => sum + price(id), (run.length - 1) * TURN_GAP_PX);
      out.push({ key: join("gap", first), turnIDs: run, px });
      run = [];
    }
  };
  for (const t of turns) {
    if (band.has(t.id)) {
      close();
      out.push(t);
    } else {
      run.push(t.id);
    }
  }
  close();
  return out;
}

/** The turn of a gap's run that sits `offset` px below the gap's top, priced as `viewItems` priced it; past the end,
 *  the last. */
export function gapTurnAt(
  turnIDs: readonly string[],
  offset: number,
  price: (id: string) => number,
): string | undefined {
  let top = 0;
  for (const id of turnIDs) {
    top += price(id) + TURN_GAP_PX;
    if (offset < top) {
      return id;
    }
  }
  return turnIDs[turnIDs.length - 1];
}
