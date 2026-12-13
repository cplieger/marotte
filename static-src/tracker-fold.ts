// The fold of a tracker above the composer (the run bar, the jobs tracker): from `HEADER_AT` items a header row heads
// the list with a summary toggle, and the list is a section of the holding area's accordion (`holding-accordion.ts`).

import { el } from "@cplieger/reactive";
import { chevronEl } from "./chevron.js";
import { isSliding, selectableButton, slideBox, targetOpen } from "./disclosure-row.js";
import { setAttr, setText } from "./dom.js";
import { chooseSection, defaultOpen, openSection, sectionChoices } from "./holding-accordion.js";
import { followShortTouchScreen, shortTouchScreen } from "./screen-shape.js";
import { FOLD_AT } from "./stack-fold.js";

/** From this many items the header row shows; one item gets none. */
const HEADER_AT = 2;

interface TrackerFoldSpec {
  /** The list the fold slides and folds (`.tracker-host > [data-folded]`, 26-dock.css). */
  readonly list: HTMLElement;
  /** The header row the toggle opens; the owner may append its own controls after it. */
  readonly header: HTMLElement;
  /** The summary's mark, painted by the owner. */
  readonly glyph: HTMLElement;
  /** How many items the list shows now; tracked where the owner's state is a signal. */
  readonly count: () => number;
  /** The accordion section the list's body is. */
  readonly section: "runs" | "jobs";
  /** Whether an open section lies inside the list (a job's output inside the jobs list), which keeps it open. */
  readonly holds?: (open: string) => boolean;
  /** Repaints the owner after a toggle, which ends in `paint`. */
  readonly repaint: () => void;
}

export interface TrackerFold {
  /** Brings the header and the fold to `count` items under `summary`; `resized` says rows came or went. */
  paint(count: number, summary: string, resized: boolean): void;
  /** The toggle, once a header has shown. */
  toggle(): HTMLElement | null;
  /** Whether the list shows its rows for `count` items; tracked. */
  isOpen(count: number): boolean;
}

export function trackerFold(spec: TrackerFoldSpec): TrackerFold {
  const { list, header, section } = spec;
  let btn: HTMLElement | null = null;
  const words = el("span", { className: "tracker-count" });
  /** A phone on its side leaves the transcript a few lines, so with no choice stored it starts folded from the
   *  header's count. */
  defaultOpen(section, () => {
    const n = spec.count();
    return n >= HEADER_AT && n < FOLD_AT && !shortTouchScreen();
  });
  const isOpen = (count: number): boolean => {
    const open = openSection();
    return count < HEADER_AT || open === section || spec.holds?.(open) === true;
  };
  const apply = (open: boolean): void => {
    list.toggleAttribute("data-folded", !open);
  };

  const build = (): HTMLElement => {
    const b = selectableButton("div", "tracker-toggle", () => {
      chooseSection(isOpen(spec.count()) ? "" : section);
      spec.repaint();
    });
    b.setAttribute("aria-expanded", "false");
    b.append(
      el("span", { className: "tracker-chev", "aria-hidden": "true" }, chevronEl()),
      spec.glyph,
      words,
    );
    return b;
  };

  /** The reader's choice since the last paint, which a list it opens or closes slides to. */
  let choices = sectionChoices();
  /** Brings the list to `open`: a choice slides it, anything else flips it at once unless the reader's slide is
   *  already heading there, which owns the attribute until it ends. An open whose rows came or went slides on to the
   *  new height. */
  const settle = (open: boolean, resized: boolean): void => {
    const chose = sectionChoices() !== choices;
    choices = sectionChoices();
    const sliding = isSliding(list);
    const heading = sliding ? targetOpen(list, open) : !list.hasAttribute("data-folded");
    if (heading !== open) {
      // 0 is `.tracker-host > [data-folded]`'s `block-size` (26-dock.css).
      slideBox(list, open, apply, chose ? { fade: true, closedHeight: 0 } : { motion: false });
    } else if (sliding && open && resized) {
      slideBox(list, true, apply, { fade: true });
    } else if (!sliding) {
      apply(open);
    }
  };

  // The fold lives as long as the page, so the listener does too.
  followShortTouchScreen(spec.repaint);
  return {
    paint(count, summary, resized) {
      const open = isOpen(count);
      settle(open, resized);
      const headed = count >= HEADER_AT;
      setAttr(header, "hidden", headed ? null : "");
      if (!headed) {
        return;
      }
      if (btn === null) {
        btn = build();
        header.prepend(btn);
      }
      setText(words, summary);
      setAttr(btn, "aria-expanded", String(open));
    },
    toggle: () => btn,
    isOpen,
  };
}
