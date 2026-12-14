// The model card's Manage models row: the account's hidden and ordered model lists (settings.model_picker), which KAS
// holds and Kiro syncs across the account's clients. The row drills into a second panel of the card (card-drill.ts)
// with a show switch and move buttons per model. `model-switcher.ts` holds its ManageModelsSlot.

import { el } from "@cplieger/reactive";
import { setModelPicker } from "./actions/model-picker.js";
import { slidePanel, settlePanels } from "./card-drill.js";
import { chevronEl } from "./chevron.js";
import { setBusy } from "./dom.js";
import { iconEl } from "./icon-el.js";
import { ICON_CHEVRON_DOWN, ICON_CHEVRON_UP, modelIcon } from "./icons.js";
import { MODEL_AUTO } from "./model-list.js";
import { reconcile } from "./reconcile.js";
import { humanName } from "./strings.js";
import { showModelPickerAnswer } from "./persist.js";
import type { ModelInfo } from "./types.js";
import type { ModelPicker } from "./wire/types.gen.js";

const PANEL_ID = "model-picker-panel";

/** KAS keeps Kiro's default and Auto in every list and out of both of the account's lists. */
function pinned(m: ModelInfo): boolean {
  return m.is_default === true || m.model_id === MODEL_AUTO;
}

/** The served models in the account's order, as KAS arranges its own select (arrangeModelPicker): the pinned models
 *  and the ones the order does not name first, in served order, then the ordered ones. */
export function arrangeModels(
  models: readonly ModelInfo[],
  picker: ModelPicker | null,
): readonly ModelInfo[] {
  if (picker === null || picker.order.length === 0) {
    return models;
  }
  const ordered = new Set(picker.order);
  const byID = new Map(models.map((m) => [m.model_id, m]));
  const tail = [...ordered]
    .map((id) => byID.get(id))
    .filter((m): m is ModelInfo => m !== undefined && !pinned(m));
  return [...models.filter((m) => pinned(m) || !ordered.has(m.model_id)), ...tail];
}

/** order with each id of the saved order it lacks (one this client does not serve, or a pinned one) put back at
 *  its saved index, since the account's order is every client's. */
function keepUnmovable(saved: readonly string[], order: readonly string[]): string[] {
  const out = [...order];
  const moved = new Set(order);
  saved.forEach((id, i) => {
    if (!moved.has(id)) {
      out.splice(Math.min(i, out.length), 0, id);
    }
  });
  return out;
}

/** The model list the card shows: arranged, less the hidden models other than the chat's own and the pinned ones. */
export function shownModels(
  models: readonly ModelInfo[],
  picker: ModelPicker | null,
  current: string,
): readonly ModelInfo[] {
  const arranged = arrangeModels(models, picker);
  if (picker === null || picker.hidden.length === 0) {
    return arranged;
  }
  const hidden = new Set(picker.hidden);
  return arranged.filter((m) => pinned(m) || m.model_id === current || !hidden.has(m.model_id));
}

/** The model card and its first panel. The row goes right after `after`; the list panel goes in the card. */
interface PickerHost {
  readonly card: HTMLElement;
  readonly main: HTMLElement;
  readonly after: HTMLElement;
}

/** The card's one Manage models row, kept across settings steps and catalog reads so a focused control keeps
 *  focus. While a write the row sent is unanswered it shows that write's lists; `onSettled` runs when the last one
 *  settles, for the card to sync again from the settings shown by then. */
export class ManageModelsSlot {
  private row: HTMLElement | null = null;
  private panel: HTMLElement | null = null;
  private list: HTMLElement | null = null;
  private opener: HTMLButtonElement | null = null;
  private catalog: readonly ModelInfo[] = [];
  private shown: ModelPicker | null = null;
  private pending = 0;

  constructor(private readonly onSettled: () => void) {}

  /** The lists to paint: a pending write's, else the settings'. */
  picker(settings: ModelPicker | null): ModelPicker | null {
    return this.pending > 0 ? this.shown : settings;
  }

  /** Shows, repaints or removes the row: it shows only while KAS holds the account's lists. */
  sync(host: PickerHost, picker: ModelPicker | null, catalog: readonly ModelInfo[]): void {
    if (this.pending > 0) {
      return;
    }
    if (picker === null || catalog.length === 0) {
      this.remove();
      return;
    }
    this.shown = picker;
    this.catalog = catalog;
    if (this.row === null) {
      this.build(host);
    }
    if (host.after.nextElementSibling !== this.row && this.row !== null) {
      host.after.after(this.row);
    }
    if (this.panel !== null && this.panel.parentElement !== host.card) {
      host.card.appendChild(this.panel);
    }
    this.paint();
  }

  /** Back to the first panel at once, as the card closes. */
  reset(): void {
    if (this.panel === null || this.row === null) {
      return;
    }
    settlePanels(this.panel.parentElement ?? this.panel);
    if (!this.panel.hidden) {
      this.panel.hidden = true;
      const main = this.row.parentElement;
      if (main !== null) {
        main.hidden = false;
      }
      this.opener?.setAttribute("aria-expanded", "false");
    }
  }

  private remove(): void {
    this.reset();
    this.row?.remove();
    this.panel?.remove();
    this.row = null;
    this.panel = null;
    this.list = null;
    this.opener = null;
  }

  private build(host: PickerHost): void {
    const opener = el(
      "button",
      {
        type: "button",
        className: "pill-model-item fallback-open",
        "aria-expanded": "false",
        "aria-controls": PANEL_ID,
      },
      el("span", { className: "pill-model-name" }, "Manage models"),
      chevronEl(),
    ) as HTMLButtonElement;
    const back = el(
      "button",
      { type: "button", className: "pill-model-item fallback-back" },
      chevronEl(),
      el("span", { className: "pill-model-name" }, "Back"),
    ) as HTMLButtonElement;
    const list = el("div", {
      className: "pill-model-scroll",
      role: "list",
      "aria-label": "Models",
    });
    const panel = el(
      "div",
      { id: PANEL_ID, className: "model-panel model-panel-fallback" },
      el(
        "div",
        { className: "fallback-note" },
        "Hidden models leave the model list on every Kiro client of your account. The chat's model, Kiro's default and Auto always show.",
      ),
      list,
      el("div", { className: "effort-row" }, back),
    );
    panel.hidden = true;

    const close = (): void => {
      if (panel.hidden) {
        return;
      }
      slidePanel(host.card, panel, host.main, false);
      opener.setAttribute("aria-expanded", "false");
      opener.focus({ preventScroll: true });
    };
    opener.addEventListener("click", (e) => {
      e.stopPropagation();
      if (!panel.hidden) {
        return;
      }
      panel.style.minInlineSize = `${String(host.main.getBoundingClientRect().width)}px`;
      slidePanel(host.card, host.main, panel, true);
      opener.setAttribute("aria-expanded", "true");
      list
        .querySelector<HTMLElement>("input, button:not(:disabled)")
        ?.focus({ preventScroll: true });
    });
    back.addEventListener("click", (e) => {
      e.stopPropagation();
      close();
    });
    // The first Escape comes back from the list; the next one reaches the card's popup and closes it.
    panel.addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        close();
      }
    });
    // A click inside the card must not reach the pill trigger.
    panel.addEventListener("click", (e) => {
      e.stopPropagation();
    });

    this.row = el("div", { className: "effort-row" }, opener);
    this.panel = panel;
    this.list = list;
    this.opener = opener;
  }

  private paint(): void {
    const list = this.list;
    const picker = this.shown;
    if (list === null || picker === null) {
      return;
    }
    const arranged = arrangeModels(this.catalog, picker);
    const movable = arranged.filter((m) => !pinned(m)).map((m) => m.model_id);
    reconcile(list, arranged, {
      key: (m) => m.model_id,
      mount: (m) => {
        const node = this.option(m);
        this.fill(node, m, picker, movable);
        return node;
      },
      update: (node, m) => {
        this.fill(node, m, picker, movable);
      },
    });
  }

  private option(m: ModelInfo): HTMLElement {
    const name = humanName(m.model_name || m.model_id);
    const box = el("input", { type: "checkbox" }) as HTMLInputElement;
    box.addEventListener("change", () => {
      const hidden = (this.shown?.hidden ?? []).filter((id) => id !== m.model_id);
      this.write({ hidden: box.checked ? hidden : [...hidden, m.model_id] });
    });
    const move = (step: -1 | 1, icon: string, words: string): HTMLButtonElement => {
      const btn = el(
        "button",
        { type: "button", className: "icon-btn", "aria-label": `Move ${name} ${words}` },
        iconEl(icon),
      ) as HTMLButtonElement;
      btn.addEventListener("click", () => {
        const order = arrangeModels(this.catalog, this.shown)
          .filter((x) => !pinned(x))
          .map((x) => x.model_id);
        const i = order.indexOf(m.model_id);
        const j = i + step;
        if (i < 0 || j < 0 || j >= order.length) {
          return;
        }
        [order[i], order[j]] = [order[j] ?? "", order[i] ?? ""];
        this.write({ order: keepUnmovable(this.shown?.order ?? [], order) });
      });
      return btn;
    };
    return el(
      "div",
      { role: "listitem", className: "pill-model-item", "data-model": m.model_id },
      el(
        "span",
        { className: "pill-model-item-icon", "aria-hidden": "true" },
        iconEl(modelIcon(m.model_id, "ui")),
      ),
      el("label", { className: "pill-model-name" }, box, name),
      el(
        "span",
        { className: "pill-model-meta" },
        move(-1, ICON_CHEVRON_UP, "up"),
        move(1, ICON_CHEVRON_DOWN, "down"),
      ),
    );
  }

  private fill(
    node: HTMLElement,
    m: ModelInfo,
    picker: ModelPicker,
    movable: readonly string[],
  ): void {
    const box = node.querySelector<HTMLInputElement>('input[type="checkbox"]');
    const [up, down] = node.querySelectorAll<HTMLButtonElement>(".icon-btn");
    const fixed = pinned(m);
    if (box !== null) {
      box.checked = fixed || !picker.hidden.includes(m.model_id);
      box.disabled = fixed;
    }
    const i = movable.indexOf(m.model_id);
    if (up !== undefined && down !== undefined) {
      up.hidden = fixed;
      down.hidden = fixed;
      up.disabled = i <= 0;
      down.disabled = i < 0 || i >= movable.length - 1;
    }
  }

  private write(args: { hidden: readonly string[] } | { order: readonly string[] }): void {
    const before = this.shown ?? { hidden: [], order: [] };
    this.shown =
      "hidden" in args
        ? { ...before, hidden: [...args.hidden] }
        : { ...before, order: [...args.order] };
    this.pending += 1;
    if (this.opener !== null) {
      setBusy(this.opener, true);
    }
    this.paint();
    void setModelPicker
      .dispatch(args, {
        silent: true,
        onSuccess: (answer) => {
          showModelPickerAnswer(answer);
        },
      })
      .finally(() => {
        this.pending -= 1;
        if (this.pending === 0) {
          if (this.opener !== null) {
            setBusy(this.opener, false);
          }
          this.onSettled();
        }
      });
  }
}
