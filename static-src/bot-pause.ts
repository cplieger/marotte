// Pause Bot and Resume Bot (design.md §9.4): the one control in a created Bot's chat that stops and restarts its rules.

import { effect } from "@cplieger/reactive";
import { byId } from "./dom.js";
import { iconEl } from "./icon-el.js";
import { ICON_PAUSE, ICON_RESUME } from "./icons.js";
import { pauseBot } from "./actions/bots.js";
import { announce } from "./legacy-ui/announce.js";
import { get, watchPaintedId, watchSession } from "./store.js";

/** Show the button in a created Bot's chat and keep it on the Bot's state. Called once, from app.ts. */
export function initBotPauseButton(): void {
  const btn = byId<HTMLButtonElement>("bot-pause-btn");
  let drawn = "";

  btn.addEventListener("click", () => {
    const id = watchPaintedId();
    const state = get(id)?.bot?.state;
    if (state !== "active" && state !== "paused") {
      return;
    }
    const paused = state === "active";
    void pauseBot.dispatch({ chatID: id, paused }).then((ok) => {
      if (ok === true) {
        announce(paused ? "Bot paused. No rule runs until you resume it." : "Bot resumed.");
      }
    });
  });

  effect(() => {
    const id = watchPaintedId();
    const state = id === "" ? undefined : watchSession(id)?.bot?.state;
    const shown = state === "active" || state === "paused";
    btn.classList.toggle("hidden", !shown);
    if (!shown) {
      return;
    }
    const label = state === "paused" ? "Resume Bot" : "Pause Bot";
    btn.setAttribute("aria-label", label);
    btn.setAttribute("data-tooltip", label);
    if (drawn !== label) {
      drawn = label;
      btn.replaceChildren(iconEl(state === "paused" ? ICON_RESUME : ICON_PAUSE));
    }
  });
}
