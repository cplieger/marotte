// The line that asks a person to look at the settings once, after an update, a restore or a file: until somebody says
// yes, marotte holds back what they would delete, trust, share or start (internal/settings).

import { effect } from "@cplieger/reactive";
import { confirmSettings, readSettingSection, readSettingSections } from "./actions/settings.js";
import { serverSentence } from "./actions/server-sentence.js";
import { apiGetTyped } from "./api-client.js";
import { confirm } from "./confirm.js";
import { setStanding } from "./page-line.js";
import { flushWrites } from "./pending-writes.js";
import { refreshSettings, shownSettingsSignal } from "./persist.js";
import type { Effect, SectionList, Values } from "./settings-calls.js";
import { whatDaysKeptDelete } from "./settings-fewer-days.js";
import { settingLabel, settingText } from "./settings-words.js";
import { openSettingsView } from "./tabs.js";
import * as toast from "./toast.js";
import { decodeSecurityProfileView } from "./wire/decoders.gen.js";
import type { EffectiveSettings } from "./wire/types.gen.js";

const UNREADABLE =
  "marotte cannot read its settings and goes by its standard ones. It deletes nothing by age, starts no agent and saves no setting until it can. Its log says why.";

const HELD: Readonly<Record<Effect, readonly string[]>> = {
  deletes: ["deletes nothing by age"],
  trusts: ["trusts no folder", "starts no agent"],
  shares: ["shares nothing with AWS"],
  starts: ["lets no Bot act"],
};

function held(waits: readonly Effect[]): string {
  return new Intl.ListFormat("en-US", { type: "conjunction" }).format(
    waits.flatMap((e) => HELD[e]),
  );
}

/** Each setting behind what waits, with its value, or null when one cannot be read. */
async function rowsOf(list: SectionList): Promise<{ label: string; value: string }[] | null> {
  const rests = list.rests.filter((r) => list.waits.includes(r.effect));
  const names = [...new Set(rests.map((r) => r.section))];
  const [view, ...sections] = await Promise.all([
    apiGetTyped("/api/permissions/profile", decodeSecurityProfileView),
    ...names.map((section) => readSettingSection.dispatch({ section })),
  ]);
  const values = new Map<string, Values | undefined>(names.map((n, i) => [n, sections[i]?.value]));
  if (view === null || sections.includes(null)) {
    return null;
  }
  const chats = list.waits.includes("deletes") ? values.get("chats") : undefined;
  const goes = chats === undefined ? "" : await whatDaysKeptDelete(chats);
  return rests.flatMap(({ section, fields }) =>
    fields.map((key) => {
      // An empty profile is the server's own choice, which the view names.
      const value = key === "security_profile" ? view.default : values.get(section)?.[key];
      const text = settingText(key, value);
      return {
        label: settingLabel(key),
        value: key === "chat_retention_days" && goes !== "" ? `${text}. ${goes}` : text,
      };
    }),
  );
}

/** Show what a yes is about and send it for exactly that: when a setting changed meanwhile, show it again. */
async function look(): Promise<void> {
  let note = "";
  for (;;) {
    flushWrites();
    const list = await readSettingSections.dispatch(undefined);
    const details = list === null ? null : await rowsOf(list);
    if (list === null || details === null) {
      toast.error("Could not read the settings. Try again.");
      return;
    }
    const yes = await confirm({
      title: "Are these settings right?",
      body: `${note}Until you say so, marotte ${held(list.waits)}. To change one, open Settings first.`,
      details,
      confirmLabel: "These are right",
      cancelLabel: "Not yet",
    });
    if (!yes) {
      return;
    }
    const sent = await confirmSettings.dispatch({ tag: list.tag }).outcome;
    if (sent.status === "success") {
      void refreshSettings();
      return;
    }
    if (sent.status !== "error") {
      return; // the page goes
    }
    if (sent.error.code !== "stale_version") {
      toast.error(serverSentence(sent.error, "Could not confirm the settings"));
      return;
    }
    note = "A setting has just changed, so look at them again. ";
  }
}

async function ask(s: EffectiveSettings): Promise<void> {
  const list = await readSettingSections.dispatch(undefined);
  if (shownSettingsSignal.peek() !== s) {
    return; // a newer one asks
  }
  const what = list === null ? held(["deletes", "trusts", "shares", "starts"]) : held(list.waits);
  setStanding(
    `Nobody has confirmed marotte's settings since an update, a restore or an import. Until you do, it ${what}.`,
    [
      { label: "Look at them", onClick: () => void look() },
      { label: "Open settings", onClick: () => void openSettingsView("general") },
    ],
  );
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
