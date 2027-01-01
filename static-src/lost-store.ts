// The choice after a loss: marotte's data is gone, and a backup or its key is still there.

import { el, signal } from "@cplieger/reactive";
import { startFresh } from "./actions/settings.js";
import { confirm } from "./confirm.js";
import { restartAsked } from "./server-epoch.js";

/** Whether /healthz says so (runtime-health.ts). What does not open then is no news of its own. */
export const storeLost = signal(false);

export const LOST_TEXT =
  "marotte's data is gone: its chats, settings and sign-ins. A backup or its key is still here. " +
  "When the disk with the data is not mounted, mount it and restart marotte. " +
  "Until you choose, marotte starts no agent, makes no backup and deletes nothing.";

/** One line of a shell. */
function command(text: string): HTMLElement {
  return el("code", {}, `docker compose run --rm marotte ${text}`);
}

async function begin(): Promise<void> {
  const yes = await confirm({
    title: "Start fresh?",
    body:
      "marotte then has no chats, no settings and no sign-ins. The backups stay, and you can still bring one back later. " +
      "What you have done by then is replaced.",
    confirmLabel: "Start fresh",
    variant: "destructive",
  });
  if (yes && (await startFresh.dispatch()) !== null) {
    restartAsked.value = true;
  }
}

/** The two ways on. */
export function lostWays(): HTMLElement {
  const fresh = el("button", { type: "button", className: "btn-small" }, "Start fresh");
  fresh.addEventListener("click", () => void begin());
  return el(
    "div",
    { className: "lost-ways" },
    el(
      "p",
      {},
      el("strong", {}, "From a backup: "),
      "stop marotte, look at the list with ",
      command("store backups"),
      ", bring the newest of each of the two databases back with ",
      command("store restore NAME NAME"),
      ", and start marotte. One that you leave out starts empty.",
    ),
    fresh,
  );
}
