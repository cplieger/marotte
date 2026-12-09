// The Bot pill (triggers/design.md §14.2): in a created Bot's chat it takes the mode pill's place, which a Bot has no
// use for, says what the Bot does next, and opens the Bot's simple setup.

import { effect, el, signal, touch } from "@cplieger/reactive";
import { byId } from "./dom.js";
import { iconEl } from "./icon-el.js";
import { ICON_MODEL_UI } from "./icons.js";
import { botPillText } from "./bot-pill-text.js";
import { closeBotSetup, openBotSetup, watchBotSetupOpen } from "./bot-setup.js";
import { holdMinuteTick } from "./minute-tick.js";
import { botTurnLive, watchPaintedId, watchSession } from "./store.js";

/** Draw the pill as the painted chat decides. Called once, from app.ts. */
export function initBotPill(): void {
  const pill = byId<HTMLButtonElement>("bot-pill");
  const rolePill = byId<HTMLButtonElement>("role-pill");
  const slot = pill.parentElement;
  const text = el("span", { className: "pill-bot-text" });
  const phone = el("span", { className: "pill-bot-text pill-bot-phone" });
  pill.replaceChildren(
    el("span", { className: "pill-role-icon", "aria-hidden": "true" }, iconEl(ICON_MODEL_UI)),
    text,
    phone,
  );

  const minute = signal(0);
  let release: (() => void) | null = null;

  pill.addEventListener("click", () => {
    const id = watchPaintedId();
    if (watchBotSetupOpen() === id) {
      closeBotSetup();
    } else {
      openBotSetup(id);
    }
  });

  effect(() => {
    const id = watchPaintedId();
    const s = id === "" ? undefined : watchSession(id);
    const bot = s?.bot;
    touch(minute);
    const view =
      s === undefined || bot === undefined ? null : botPillText(bot, botTurnLive(s), Date.now());
    pill.classList.toggle("hidden", view === null);
    rolePill.classList.toggle("hidden", bot !== undefined);
    slot?.toggleAttribute("data-pinned", view !== null);
    pill.setAttribute("aria-expanded", String(view !== null && watchBotSetupOpen() === id));
    if (view === null) {
      release?.();
      release = null;
      return;
    }
    release ??= holdMinuteTick(() => {
      minute.value += 1;
    });
    text.textContent = view.text;
    phone.textContent = view.phoneText;
    pill.setAttribute("aria-label", view.name);
    pill.setAttribute("data-tooltip", view.tooltip);
    pill.classList.toggle("is-warn", view.warn);
  });
}
