// The line that asks a person to look at the settings once, after an update or a restore: until somebody says yes,
// marotte deletes nothing by age and starts no agent (internal/settings Begin).

import { effect } from "@cplieger/reactive";
import { confirmSettings } from "./actions/settings.js";
import { apiGetTyped } from "./api-client.js";
import { setStanding } from "./page-line.js";
import { adoptWriteAnswer, shownSettingsSignal } from "./persist.js";
import { profileLabel } from "./security-profiles.js";
import { openSettingsView } from "./tabs.js";
import { decodeSecurityProfileView } from "./wire/decoders.gen.js";
import type { EffectiveSettings } from "./wire/types.gen.js";

const UNREADABLE =
  "marotte cannot read its settings and goes by its standard ones. It deletes nothing by age, starts no agent and saves no setting until it can. Its log says why.";

function question(s: EffectiveSettings, profile: string): string {
  const onOff = (on: boolean): string => (on ? "on" : "off");
  const days = s.chat_retention_days < 0 ? "forever" : String(s.chat_retention_days);
  const looks = [
    `Days kept (${days})`,
    `Prune old workflow logs (${onOff(s.prune_step_logs)})`,
    `Workspace trust (${s.workspace_trust === "untrusted" ? "Untrusted" : "Trusted"})`,
    `the security profile for new chats (${profile === "" ? "unknown" : profileLabel(profile)})`,
    `Share content with AWS (${onOff(s.content_collection_enabled)})`,
  ];
  const list = new Intl.ListFormat("en-US", { type: "conjunction" }).format(looks);
  return `Nobody has confirmed marotte's settings since an update or a restore. Until you do, it deletes nothing by age and starts no agent. Look at ${list}.`;
}

async function sayYes(): Promise<void> {
  const answer = await confirmSettings.dispatch(undefined);
  if (answer !== null) {
    adoptWriteAnswer(answer);
  }
}

/** The settings leave the profile out, so it is read beside them. */
async function ask(s: EffectiveSettings): Promise<void> {
  const view = await apiGetTyped("/api/permissions/profile", decodeSecurityProfileView);
  if (shownSettingsSignal.peek() !== s) {
    return; // a newer one asks
  }
  setStanding(question(s, view?.default ?? ""), [
    { label: "Open settings", onClick: () => void openSettingsView("general") },
    { label: "These are right", onClick: () => void sayYes() },
  ]);
}

export function initSettingsConfirm(): void {
  effect(() => {
    const s = shownSettingsSignal.value;
    if (s === null || s.confirmed) {
      setStanding(null);
    } else if (s.settings_readable) {
      void ask(s);
    } else {
      setStanding(UNREADABLE);
    }
  });
}
