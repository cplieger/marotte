// The Workflows sub-tab of the configuration browser (/docs/workflows): the recipes KAS lists. A run
// starts from a chat's agent, so this tab launches nothing itself.

import { el } from "@cplieger/reactive";
import { onSSE } from "./bus.js";
import { engineRead, type EngineRead } from "./engine-read.js";
import { reconcile } from "./reconcile.js";
import { loadRecipes } from "./actions/runs.js";
import type { Recipe } from "./types.js";
import { entryList, entryRow, replaceEntrySub } from "./entry-row.js";
import type { EntrySub } from "./entry-row.js";
import { configStanding, standingBadge, standingLabel } from "./config-standing.js";
import type { ConfigStanding } from "./wire/types.gen.js";

/** Last fetched recipe list, kept so a repaint needs no refetch. */
let recipes: Recipe[] = [];

let recipesRead: EngineRead | null = null;

/** MODULE state, not a render parameter, and that distinction is load-bearing: this panel repaints
 *  itself on its own (a `recipes_changed` refetch, the engine's return), and a parameter
 *  threaded only through the render call would be dropped by the next one — so the filter would
 *  silently lift seconds after it was typed. */
let filterText = "";

let container: HTMLElement | null = null;
let wired = false;

/** How many recipes exist and how many the filter is showing, so the page's one note reads the
 *  same on this tab as on the five document tabs. */
interface RecipeCounts {
  total: number;
  shown: number;
}

/** Every field of a recipe row a reader could plausibly type at, folded once. */
function filterHaystack(r: Recipe): string {
  const standing = standingOf(r);
  return [
    r.name,
    r.description ?? "",
    r.source,
    ...Object.keys(r.inputs ?? {}),
    r.built_in === true ? "bundled" : "",
    standing === undefined ? "" : standingLabel(standing),
  ]
    .join("\n")
    .toLowerCase();
}

function visibleRecipes(): Recipe[] {
  if (filterText === "") {
    return recipes;
  }
  return recipes.filter((r) => filterHaystack(r).includes(filterText));
}

/** Render the Workflows tab into its panel. Called by docs.ts on tab switch and on its inventory
 *  refetches; fetches recipes and repaints. Takes the page's filter, because the box lives on docs.ts
 *  and the rows live here. */
export function renderRecipesPanel(panel: HTMLElement, filter = ""): void {
  container = panel;
  // Folded HERE, so no caller has to know the convention. docs.ts already hands over a folded
  // query; taking it on trust would make this function's answer depend on a rule stated in another
  // module.
  filterText = filter.trim().toLowerCase();
  if (!wired) {
    wired = true;
    // KAS reports a recipe added, edited or removed; the catalog is not cached anywhere, so the
    // list is simply read again while it is on screen.
    onSSE("recipes_changed", () => {
      if (isShowing()) {
        void refreshRecipes();
      }
    });
    recipesRead = engineRead(() => {
      void refreshRecipes();
    }, isShowing);
  }
  if (recipes.length === 0) {
    panel.replaceChildren(el("div", { className: "list-empty" }, "Loading workflows…"));
    onCounts?.(counts());
  } else {
    // Already fetched: paint (and report) in this tick, so a tab switch does not leave the previous
    // tab's count sitting under the box until the refetch lands.
    paint();
  }
  void refreshRecipes();
}

async function refreshRecipes(): Promise<void> {
  const settle = recipesRead?.begin();
  const r = await loadRecipes.dispatch(undefined);
  if (r !== null) {
    recipes = r.recipes;
  }
  paint();
  settle?.(r !== null);
}

function counts(): RecipeCounts {
  return { total: recipes.length, shown: visibleRecipes().length };
}

/** Set once by docs.ts, because the recipe fetch lands long after `renderRecipesPanel` returned its
 *  first answer — without this, the tab's note would read "0 of 0 shown." until the next keystroke. */
let onCounts: ((c: RecipeCounts) => void) | null = null;

export function setRecipeCountsListener(fn: (c: RecipeCounts) => void): void {
  onCounts = fn;
}

/** The row's lines: KAS's reason it cannot launch, else its description; then the declared inputs. */
function subFor(r: Recipe): EntrySub {
  const reason = invalidReason(r);
  return {
    kind: "lines",
    lines: [
      { key: "about", text: reason === "" ? (r.description ?? "") : reason, error: reason !== "" },
      { key: "inputs", text: inputsLine(r) },
    ],
  };
}

function inputsLine(r: Recipe): string {
  const declared = Object.keys(r.inputs ?? {});
  return declared.length === 0 ? "" : `Inputs: ${declared.join(", ")}`;
}

function isShowing(): boolean {
  return (
    container !== null && container.childElementCount > 0 && !container.classList.contains("hidden")
  );
}

function paint(): void {
  if (container === null) {
    return;
  }
  const rows = visibleRecipes();
  // Every repaint path reports, not just the fetch: the note describes what is on screen, so
  // whichever caller changed what is on screen owes the update.
  onCounts?.(counts());
  if (rows.length === 0) {
    // Two different sentences, because they answer different questions. "No workflows available."
    // under an active filter is the same lie docs.ts records for its category text: the workflows
    // exist, they are one keystroke away.
    container.replaceChildren(
      el(
        "div",
        { className: "list-empty" },
        recipes.length === 0 ? "No workflows available." : "No workflows match the filter.",
      ),
    );
    return;
  }
  let list = container.querySelector<HTMLElement>(":scope > .list-container");
  if (list === null) {
    list = entryList();
    container.replaceChildren(list);
  }
  // Keyed on `source`, which is stable across a filter change — so a keystroke removes and re-adds
  // the rows that left and arrived rather than rebuilding the list.
  reconcile(list, rows, {
    key: (r: Recipe) => r.source,
    mount: recipeRow,
    update: (node: HTMLElement, r: Recipe) => {
      // A refetch can fix or break the recipe under a kept row.
      replaceEntrySub(node, subFor(r));
      syncStanding(node, r);
    },
  });
}

function recipeRow(r: Recipe): HTMLElement {
  // A slot, so a standing change updates a kept row; only a file-backed recipe has a file to join.
  const standingSlot =
    r.doc_key === undefined ? null : el("span", { className: "recipe-standing hidden" });
  // No `open`: a recipe row is not a door.
  const row = entryRow({
    key: r.source,
    title: r.name,
    badges: [
      ...(r.built_in === true ? [el("span", { className: "docs-badge" }, "bundled")] : []),
      ...(standingSlot === null ? [] : [standingSlot]),
    ],
    sub: subFor(r),
    data: { "data-recipe": r.source },
  });
  syncStanding(row, r);
  return row;
}

function standingOf(r: Recipe): ConfigStanding | undefined {
  return r.doc_key === undefined ? undefined : configStanding.peek().files.get(r.doc_key);
}

function syncStanding(row: HTMLElement, r: Recipe): void {
  const slot = row.querySelector<HTMLElement>(".recipe-standing");
  if (slot === null) {
    return;
  }
  const s = standingOf(r);
  slot.replaceChildren(...(s === undefined ? [] : [standingBadge(s)]));
  // `.hidden`, not the attribute: `.entry-badges` declares `display`, which beats the UA's `[hidden]`.
  slot.classList.toggle("hidden", s === undefined);
  const badges = slot.parentElement;
  badges?.classList.toggle(
    "hidden",
    [...badges.children].every((b) => b.classList.contains("hidden")),
  );
}

/** KAS's reason the recipe cannot launch, or "" for one it can. */
function invalidReason(r: Recipe): string {
  return (r.validation_error ?? "").trim();
}
