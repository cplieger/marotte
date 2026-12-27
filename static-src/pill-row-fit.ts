// Which pills the composer row has room for. A row too narrow for every control at its tier's target moves Mode, then
// Security profile, into the Chat options card (chat-options.ts), then drops Cancel's and Send's words, then the task
// list's count, and undoes each once it fits again. The row's controls never shrink below their square (15-input.css),
// so an overflowing row is the one signal, whatever the device or pointer.

import { signal } from "@cplieger/reactive";

/** The pills that can leave the row, in the order they leave. */
export type MovablePill = "mode" | "profile";
const ORDER: readonly MovablePill[] = ["mode", "profile"];

/** The pills the row has moved into the Chat options card. */
export const movedPills = signal<readonly MovablePill[]>([]);

/** Keep `row` fitting as its width or its controls change. `closeCards` runs when a moved pill's card was open, since
 *  the card leaves with its slot; `placeCards` runs after every fit, since a fit moves the slots an open card is
 *  placed from. Returns the disconnect. */
export function watchPillRow(
  row: HTMLElement,
  closeCards: () => void = () => undefined,
  placeCards: () => void = () => undefined,
): () => void {
  const fit = (): void => {
    // A slot marked `data-pinned` holds a pill that never leaves the row (a Bot's pill in the mode slot).
    const order = ORDER.filter((p) => row.querySelector(`.pill-slot-${p}[data-pinned]`) === null);
    const steps = order.length + 2;
    let n = 0;
    apply(row, order, n);
    while (n < steps && row.scrollWidth > row.clientWidth) {
      n += 1;
      apply(row, order, n);
    }
    commit(row, order.slice(0, n), closeCards);
    placeCards();
  };
  const ro = new ResizeObserver(fit);
  ro.observe(row);
  // Mutations land before the frame paints, so a control that appears (a turn's split Send, the task list) and
  // overflows the row is moved out before it is ever drawn.
  const mo = new MutationObserver((records) => {
    if (records.some((r) => !ownWrite(r) && !sameValue(r))) {
      fit();
    }
  });
  // Among attributes only class and hidden move a control's width (names, tooltips and --ctx-ink do not), and
  // data-pinned changes what may move; text stays observed because the task list's count is a text node.
  mo.observe(row, {
    subtree: true,
    childList: true,
    characterData: true,
    attributeFilter: ["class", "hidden", "data-pinned"],
    attributeOldValue: true,
  });
  fit();
  return () => {
    ro.disconnect();
    mo.disconnect();
    movedPills.value = [];
  };
}

/** Step `n` of the fit: each pill in `order`, then the send buttons' words, then the task list's count. */
function apply(row: HTMLElement, order: readonly MovablePill[], n: number): void {
  const moved = order.slice(0, n).join(" ");
  if (moved === "") {
    row.removeAttribute("data-moved");
  } else if (row.dataset["moved"] !== moved) {
    row.dataset["moved"] = moved;
  }
  flag(row, "data-wordless", n > order.length);
  flag(row, "data-countless", n > order.length + 1);
}

function flag(row: HTMLElement, name: string, on: boolean): void {
  if (row.hasAttribute(name) !== on) {
    row.toggleAttribute(name, on);
  }
}

function commit(row: HTMLElement, moved: readonly MovablePill[], closeCards: () => void): void {
  const before = movedPills.peek();
  if (moved.length === before.length && moved.every((m, i) => before[i] === m)) {
    return;
  }
  movedPills.value = moved;
  if (moved.some((m) => row.querySelector(`.pill-slot-${m} > .pill-expanded`) !== null)) {
    closeCards();
  }
}

/** An attribute write that left its value as it was (`classList.add` of a present class still queues a record), which
 *  moves no width. */
function sameValue(r: MutationRecord): boolean {
  return (
    r.type === "attributes" &&
    r.attributeName !== null &&
    r.target instanceof Element &&
    r.target.getAttribute(r.attributeName) === r.oldValue
  );
}

/** The cards' contents, which take no room in the row. */
function ownWrite(r: MutationRecord): boolean {
  const target = r.target instanceof Element ? r.target : r.target.parentElement;
  return (target?.closest(".pill-expand-content") ?? null) !== null;
}
