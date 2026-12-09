// Settings → Integrations. Mounts the forge-auth panel into #integrations-forges-mount, which repaints from
// forge-store.ts on its own, and loads the SSH hosts section (ssh-hosts.ts) and Remote environments
// (settings-environments.ts).

import { el } from "@cplieger/reactive";

import { withAsyncFeedback } from "./async-button.js";
import { iconEl } from "./icon-el.js";
import { ICON_REFRESH } from "./icons.js";
import { renderForgesPanel } from "./forge-auth.js";
import { maybeEl } from "./dom.js";
import { initSSHSection, refreshSSH } from "./ssh-hosts.js";
import { initEnvironmentsSection, refreshEnvironments } from "./settings-environments.js";

/** Wire the panel's controls. Reads nothing: the panel's loader does. */
export function initIntegrationsPanel(): void {
  initSSHSection();
  initEnvironmentsSection();
  const refreshBtn = maybeEl<HTMLButtonElement>("integrations-refresh-forges-btn");
  if (refreshBtn === null) {
    return;
  }
  refreshBtn.replaceChildren(iconEl(ICON_REFRESH));
  refreshBtn.addEventListener("click", () => {
    void withAsyncFeedback(refreshBtn, async () => {
      if (!(await refreshForges({ fresh: true }))) {
        throw new Error("a read failed");
      }
    });
  });
}

/** The Integrations panel's loader, run on each activation of the tab. */
export function loadIntegrationsPanel(): void {
  void refreshForges();
  void refreshSSH();
  void refreshEnvironments();
}

/** Mount the forge accounts and read their data again. `fresh` re-reads every repository list from its forge. False
 *  when a read failed (`renderForgesPanel`). */
function refreshForges(opts: { fresh?: boolean } = {}): Promise<boolean> {
  const root = maybeEl("integrations-forges-mount");
  if (root === null) {
    return Promise.resolve(true);
  }
  if (root.querySelector("#forges-panel") === null) {
    const inner = el("div", {
      id: "forges-panel",
      role: "region",
      "aria-label": "Connected forges",
    });
    root.replaceChildren(inner);
  }
  return renderForgesPanel(opts);
}
