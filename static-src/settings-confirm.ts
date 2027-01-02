// The line that asks a person to look at the settings once, after an update or a restore: until somebody says
// yes, marotte holds back what they would delete, trust, share or start (internal/settings).

import { effect, touch } from "@cplieger/reactive";
import { confirmSettings, readSettingSection, readSettingSections } from "./actions/settings.js";
import { serverSentence } from "./actions/server-sentence.js";
import { apiGetTyped } from "./api-client.js";
import { confirm } from "./confirm.js";
import { setStanding } from "./page-line.js";
import { shownEngineStatus } from "./engine-status.js";
import { flushWrites } from "./pending-writes.js";
import { refreshSettings, shownSettingsSignal } from "./persist.js";
import type { Effect, SectionList, Values } from "./settings-calls.js";
import { whatGoes } from "./settings-fewer-days.js";
import { settingLabel, settingText } from "./settings-words.js";
import { storeLost } from "./lost-store.js";
import { openSettingsView } from "./tabs.js";
import * as toast from "./toast.js";
import { decodeSecurityProfileView } from "./wire/decoders.gen.js";
import type { EffectiveSettings, SettingsFault } from "./wire/types.gen.js";

/** Why nobody can say yes now, by EffectiveSettings.settings_fault. */
const FAULTS: Readonly<Record<Exclude<SettingsFault, "">, string>> = {
  unread:
    "marotte cannot read its settings. Until it can, it deletes nothing by age, starts nothing by itself and saves no setting. Its log says why, and it tries again by itself.",
  unsaved:
    "marotte cannot save its settings, as when the disk is full. Until it can, it deletes nothing by age, starts nothing by itself and changes no setting. Its log says why, and it tries again by itself.",
  shut: "marotte cannot open the file with its settings. Until marotte starts again, it deletes nothing by age, starts no agent and saves no setting. Its log says why.",
};

/** What marotte leaves alone for `waits`. An agent engine that runs goes on, and so do the chats on it. */
function held(waits: readonly Effect[]): string {
  const runs = shownEngineStatus.peek()?.state === "ready";
  const words: Readonly<Record<Effect, readonly string[]>> = {
    deletes: ["deletes nothing by age"],
    trusts: ["trusts no folder", runs ? "starts nothing by itself" : "starts no agent"],
    shares: ["shares nothing with AWS"],
    starts: [runs ? "starts nothing by itself" : "lets no Bot act"],
  };
  const all = new Set(waits.flatMap((e) => words[e]));
  return new Intl.ListFormat("en-US", { type: "conjunction" }).format(all);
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
  return rests.flatMap(({ section, fields }) =>
    fields.map((key) => {
      // An empty profile is the server's own choice, which the view names.
      const value = key === "security_profile" ? view.default : values.get(section)?.[key];
      const text = settingText(key, value);
      const goes = list.losses.get(key);
      return {
        label: settingLabel(key),
        value: goes === undefined ? text : `${text}. ${whatGoes(section, goes)}`,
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
    `Nobody has confirmed marotte's settings since an update or a restore. Until you do, it ${what}.`,
    [
      { label: "Look at them", onClick: () => void look() },
      { label: "Open settings", onClick: () => void openSettingsView("general") },
    ],
  );
}

export function initSettingsConfirm(): void {
  effect(() => {
    const s = shownSettingsSignal.value;
    if (s === null || s.confirmed || storeLost.value) {
      setStanding(null);
    } else if (s.settings_fault === "") {
      touch(shownEngineStatus); // its words follow the engine
      void ask(s);
    } else {
      setStanding(FAULTS[s.settings_fault]);
    }
  });
}
