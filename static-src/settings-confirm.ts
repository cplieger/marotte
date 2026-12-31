// The line that asks a person to look at the settings once, after an update or a restore: until somebody says yes,
// marotte deletes nothing by age and starts no agent (internal/settings Begin).

import { effect } from "@cplieger/reactive";
import { confirmSettings } from "./actions/settings.js";
import { setStanding } from "./page-line.js";
import { adoptWriteAnswer, shownSettingsSignal } from "./persist.js";
import { openSettingsView } from "./tabs.js";
import type { EffectiveSettings } from "./wire/types.gen.js";

function question(s: EffectiveSettings): string {
  const days = s.chat_retention_days < 0 ? "forever" : String(s.chat_retention_days);
  const trust = s.workspace_trust === "untrusted" ? "Untrusted" : "Trusted";
  const shares = s.content_collection_enabled ? "on" : "off";
  return `Nobody has confirmed marotte's settings since an update or a restore. Until you do, it deletes nothing by age and starts no agent. Look at Days kept (${days}), Workspace trust (${trust}) and Share content with AWS (${shares}).`;
}

async function sayYes(): Promise<void> {
  const answer = await confirmSettings.dispatch(undefined);
  if (answer !== null) {
    adoptWriteAnswer(answer);
  }
}

export function initSettingsConfirm(): void {
  effect(() => {
    const s = shownSettingsSignal.value;
    if (s === null || s.confirmed) {
      setStanding(null);
      return;
    }
    setStanding(question(s), [
      { label: "Open settings", onClick: () => void openSettingsView("general") },
      { label: "These are right", onClick: () => void sayYes() },
    ]);
  });
}
