// A sidebar section's header (`.side-section` > `h2.side-section-h`): its fold toggle, the count,
// and the dot that speaks for the rows a fold hides. Every section folds through here; its rows are
// its owner's.

import { sectionFolded, setSectionFolded } from "./device-view.js";
import { slideBox } from "./disclosure-row.js";
import { setAttr, setText } from "./dom.js";
import { dragOwnsStrip, shownForDrop } from "./tabs-drag.js";

/** One section: `key` names its fold in `sidebar_folds`, `list` is what its fold slides. */
export interface SidebarSection {
  readonly key: string;
  readonly list: HTMLElement;
  readonly foldedByDefault: boolean;
  /** The count's word for a screen reader, made plural by an `s`. */
  readonly noun: "tab" | "chat" | "run" | "Bot";
  /** What an empty section hides: the whole section, or only its header. */
  readonly emptyHides: "section" | "header";
}

/** What a header shows; `dot` is the first hidden row state, with the words it is described by.
 *  `count` is every row; `others` counts the rows of another kind than the section's noun apart. */
export interface SectionHeaderView {
  readonly count: number;
  readonly dot: { readonly status: string; readonly phrase: string } | null;
  readonly others?: readonly { readonly noun: SidebarSection["noun"]; readonly count: number }[];
}

/** "4 chats and 1 Bot": each kind's count, the section's noun first, a kind with none left out. */
function countWords(s: SidebarSection, view: SectionHeaderView): string {
  const others = (view.others ?? []).filter((o) => o.count > 0);
  const own = view.count - others.reduce((n, o) => n + o.count, 0);
  const kinds = own > 0 || others.length === 0 ? [{ noun: s.noun, count: own }, ...others] : others;
  return kinds.map((k) => `${String(k.count)} ${k.noun}${k.count === 1 ? "" : "s"}`).join(" and ");
}

const bound = new WeakSet<HTMLElement>();

/** The header toggle of the section holding `list`, or null for a list with no header. */
export function sectionToggle(list: HTMLElement): HTMLButtonElement | null {
  return (
    list
      .closest(".side-section")
      ?.querySelector<HTMLButtonElement>(":scope > .side-section-h > .side-section-toggle") ?? null
  );
}

/** The stored fold of `s`, its default when none is stored. */
export function isSectionFolded(s: SidebarSection): boolean {
  return sectionFolded(s.key, s.foldedByDefault);
}

/** Hide `rows` for `folded`, all but the `selected` one: a folded section still shows the row
 *  you are on, so its slide closes on that row. */
export function foldRows(
  rows: Iterable<HTMLElement>,
  folded: boolean,
  selected: (row: HTMLElement) => boolean,
): void {
  for (const row of rows) {
    const hide = folded && !selected(row);
    if (row.hidden !== hide) {
      row.hidden = hide;
    }
  }
}

/** Wire the toggle once: a press stores the fold and slides the list through `paintRows(folded)`,
 *  whose header paint marks the stored fold at once, since `slideBox` applies before it measures.
 *  A fold that hides the focused row hands focus to the toggle: a press that moves no focus (a
 *  WebKit click, a script) would leave it on `body`. Inert while a drag owns the strip. */
export function bindSectionToggle(s: SidebarSection, paintRows: (folded: boolean) => void): void {
  const toggle = sectionToggle(s.list);
  if (toggle === null || bound.has(toggle)) {
    return;
  }
  bound.add(toggle);
  toggle.addEventListener("click", () => {
    if (dragOwnsStrip()) {
      return;
    }
    const folded = !isSectionFolded(s);
    setSectionFolded(s.key, folded);
    const f = document.activeElement;
    const held = f instanceof HTMLElement && s.list.contains(f) ? f : null;
    slideBox(s.list, !folded, (open) => {
      paintRows(!open);
      const now = document.activeElement;
      if (held !== null && (now === held || now === document.body) && !held.checkVisibility()) {
        toggle.focus({ preventScroll: true });
      }
    });
  });
}

/** Paint the header of `s` from `view`, mark its list's stored fold, and hide what an empty
 *  section hides. */
export function paintSectionHeader(s: SidebarSection, view: SectionHeaderView): void {
  const toggle = sectionToggle(s.list);
  const header = toggle?.parentElement ?? null;
  const target = s.emptyHides === "header" ? header : s.list.closest<HTMLElement>(".side-section");
  const empty = view.count === 0;
  if (target !== null && !shownForDrop(target) && target.hidden !== empty) {
    target.hidden = empty;
  }
  if (toggle === null) {
    return;
  }
  const folded = isSectionFolded(s);
  setAttr(toggle, "aria-expanded", String(!folded));
  s.list.toggleAttribute("data-folded", folded);
  setText(toggle.querySelector(".side-section-count"), String(view.count));
  const words = countWords(s, view);
  setText(
    toggle.querySelector(".sr-only"),
    view.dot === null ? words : `${words}, one ${view.dot.phrase}`,
  );
  const dot = toggle.querySelector(".side-section-dot");
  if (dot !== null) {
    setAttr(dot, "data-status", view.dot?.status ?? null);
  }
}
