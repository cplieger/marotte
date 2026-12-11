// Settings → General → Agent engine → Workspace trust: the stored choice, a change confirmed and then applied by a
// restart, and a line while the running engine still has the other trust.

import { effect } from "@cplieger/reactive";
import { restartEngine } from "./actions/settings.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { readEngineStatus, restartImpact, shownEngineStatus } from "./engine-status.js";
import { patchSettings, shownSettingsSignal } from "./persist.js";
import type { EngineStatus } from "./wire/types.gen.js";

const UNTRUSTED = "untrusted";
const TRUSTED = "trusted";
type Trust = typeof UNTRUSTED | typeof TRUSTED;

const LEAD: Readonly<Record<Trust, string>> = {
  [UNTRUSTED]:
    "Untrusted loads nothing from your workspace folders and runs no hook, every agent shell, MCP and power call asks first, and scheduled runs and Bots that use a repository workflow recipe stop launching. The browser Shell and marotte's own file operations are not affected. ",
  [TRUSTED]:
    "Trusted loads steering, skills, custom agents, hooks and MCP servers from your workspace folders again, and the agent's shell, MCP and power calls follow your permission rules. ",
};

const trustName = (untrusted: boolean): string => (untrusted ? "Untrusted" : "Trusted");

/** The line saying the running engine still has the other trust, or that its trust is not read yet; null when the
 *  stored choice is applied, no kiro-cli is installed, or the stored choice is not known yet. */
export function notAppliedText(stored: string | undefined, s: EngineStatus | null): string | null {
  if (stored === undefined) {
    return null;
  }
  if (s === null) {
    return "Running mode not known yet.";
  }
  if (s.unavailable || (stored === UNTRUSTED) === s.untrusted) {
    return null;
  }
  return `Not applied yet: the agent engine is still ${trustName(s.untrusted)}.`;
}

/** Whether the reader's confirmed restart must still be asked for once the write landed. The write's own after-write
 *  starts the automatic restart on a quiet engine before its answer ends, so asking again then gets "already
 *  restarting"; only busy work holds that restart back. A down engine's respawn waits out its backoff unless the
 *  restart wakes it. */
function restartStillNeeded(s: EngineStatus | null): boolean {
  if (s?.state === "down") {
    return true;
  }
  return (
    s?.state === "ready" &&
    s.restart.reasons.includes("workspace_trust") &&
    (s.busy.turns.length > 0 || s.busy.runs.length > 0)
  );
}

/** Keep the row painted from the shown settings and the engine status, and wire its change. Once, after sign-in. */
export function initWorkspaceTrust(): void {
  const select = maybeEl<HTMLSelectElement>("workspace-trust");
  const applied = maybeEl("workspace-trust-applied");
  if (select === null || applied === null) {
    return;
  }
  // Set while the confirm is open, so a repaint does not undo the reader's pick under the dialog.
  let choosing = false;
  const stored = (): string => shownSettingsSignal.peek()?.workspace_trust ?? TRUSTED;
  effect(() => {
    const value = shownSettingsSignal.value?.workspace_trust;
    if (!choosing && value !== undefined) {
      select.value = value;
    }
    return undefined;
  });
  effect(() => {
    const text = notAppliedText(
      shownSettingsSignal.value?.workspace_trust,
      shownEngineStatus.value,
    );
    applied.textContent = text ?? "";
    applied.classList.toggle("hidden", text === null);
    return undefined;
  });
  select.addEventListener("change", () => {
    const value: Trust = select.value === UNTRUSTED ? UNTRUSTED : TRUSTED;
    choosing = true;
    void (async () => {
      const impact = await restartImpact();
      const ok = await confirm({
        title: "Change workspace trust?",
        body: `${LEAD[value]}${impact.body}`,
        confirmLabel: "Change and restart",
        variant: impact.variant,
      });
      choosing = false;
      const answer = ok ? await patchSettings({ workspace_trust: value }) : null;
      if (answer?.outcome === "committed" || answer?.outcome === "unchanged") {
        if (restartStillNeeded(await readEngineStatus())) {
          await restartEngine.dispatch(undefined);
        }
        return;
      }
      select.value = stored();
    })();
  });
}
