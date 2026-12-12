// Pause Bot and Resume Bot: the one control in a created Bot's chat that stops and restarts it.

import { effect } from "@cplieger/reactive";
import { byId } from "./dom.js";
import { iconEl } from "./icon-el.js";
import { ICON_PAUSE, ICON_RESUME } from "./icons.js";
import { pauseBot, type BotPauseAnswer } from "./actions/bots.js";
import { announce } from "./legacy-ui/announce.js";
import { get, watchPaintedId, watchSession } from "./store.js";

const runs = (n: number): string => `${String(n)} ${n === 1 ? "run" : "runs"}`;

/** What the live region says once a pause or a resume landed, from what the server stopped or continued. */
export function pauseAnnouncement(paused: boolean, a: BotPauseAnswer): string {
  if (paused) {
    const head = "Bot paused. Its rules and other senders' messages wait until you resume it.";
    if (a.turnStopped && a.runsStopped > 0) {
      return `${head} Its turn and ${runs(a.runsStopped)} stopped.`;
    }
    if (a.turnStopped) {
      return `${head} Its turn stopped.`;
    }
    return a.runsStopped > 0 ? `${head} ${runs(a.runsStopped)} stopped.` : head;
  }
  let text = "Bot resumed.";
  if (a.runsResumed > 0) {
    text += ` ${runs(a.runsResumed)} resumed.`;
  }
  if (a.runsNotResumed === 1) {
    text += " 1 run could not be resumed; resume it from its tab.";
  } else if (a.runsNotResumed > 1) {
    text += ` ${String(a.runsNotResumed)} runs could not be resumed; resume them from their tabs.`;
  }
  if (a.continueError !== "") {
    text += ` Its resume message was not sent (${a.continueError}); send it a message to carry on.`;
  }
  return text;
}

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
    void pauseBot.dispatch({ chatID: id, paused }).then((answer) => {
      if (answer !== null) {
        announce(pauseAnnouncement(paused, answer));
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
