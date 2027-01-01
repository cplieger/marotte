// The banners over what is wrong with marotte itself: its databases, the folders it writes in and its key file. What is
// said elsewhere on the page has no banner here.

import { apiGetTyped } from "./api-client.js";
import { clearBannerCodes, GLOBAL_BANNER, showBanner } from "./banner-stack.js";
import { BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import { decodeConditions, decodeKeyFile } from "./wire/decoders.gen.js";
import type { Condition } from "./wire/types.gen.js";

/** Who else on the page says it. */
const SAID_ELSEWHERE: ReadonlySet<string> = new Set([
  "store_lost", // runtime-health.ts, with the two ways on
  "loop_stalled", // runtime-health.ts, with the job by its name
  "key_file_missing", // key-file.ts
  "key_file_foreign",
  "key_file_older",
  "key_file_unusable",
  "backup_failed", // backup-warning.ts, and Settings
  "backup_folder_gone",
  "backup_late",
  "backup_old_stay",
  "settings_unconfirmed", // settings-confirm.ts
]);

/** What a file of the store or a folder is called. */
const NAMES: ReadonlyMap<string, string> = new Map([
  ["chats", "the chats"],
  ["marotte", "the settings and sign-ins"],
  ["config", "its configuration folder"],
  ["home", "its home folder"],
  ["kiro_home", "Kiro's folder"],
  ["tools", "the folder of the tools"],
  ["uploads", "the folder of the uploads"],
]);

/** What each code says. `what` names all that have it, and `base` is the database or the databases with that. */
const WORDS: Readonly<Record<string, (what: string, base: string) => string>> = {
  store_unreadable: (what, base) =>
    `marotte cannot open its ${base}, so it runs without ${what}, and no chat can start. It deleted nothing. Look in the container's log for the reason. Restart the container once it is repaired, or bring a backup back.`,
  store_end_unknown: (what) =>
    `Nobody knows whether marotte's last save of ${what} arrived, so it saves nothing more there. Restart marotte.`,
  store_gone: (_, base) =>
    `marotte saves nothing any more in its ${base}, which went away while it runs. Bring the disk or the folder back. When this stays then, restart marotte.`,
  store_damaged: (_, base) =>
    `The last check has found damage in marotte's ${base}. Stop marotte and bring a backup back.`,
  store_saves_failing: (what) =>
    `marotte cannot save ${what}, because the disk takes nothing. Look at its free space and its permissions.`,
  store_limit_reached: (_, base) =>
    `There is soon no more room to save in marotte's ${base}, which may not grow any larger.`,
  store_limit_near: (_, base) => `marotte's ${base} may not grow much larger.`,
  store_disk_low: (what) =>
    `The disk with ${what} has little room left, so an update or a backup may not fit. Make room.`,
  store_log_long: (_, base) => `The log of marotte's ${base} grows and grows. Restart marotte.`,
  folder_takes_nothing: (what) =>
    `marotte can write nothing in ${what}. Look at the free space of the disk, its permissions, and whether it is mounted read-only.`,
  key_file_gone: (path) =>
    `marotte's key file went away while marotte runs, or another file lies in its place. marotte still has the key: put your copy of the right file back at ${path} before you stop marotte, or no saved sign-in opens any more.`,
};

const list = new Intl.ListFormat("en-US", { type: "conjunction" });

async function textOf(code: string, ids: readonly string[]): Promise<string> {
  const words = WORDS[code];
  if (words === undefined) {
    return `Something is wrong with marotte that this page has no words for (${code}). marotte's log says more.`;
  }
  if (code === "key_file_gone") {
    return words((await apiGetTyped("/api/key-file", decodeKeyFile))?.path ?? "its place", "");
  }
  const what = list.format(ids.map((id) => NAMES.get(id) ?? id));
  return words(what, `${ids.length > 1 ? "databases" : "database"} with ${what}`);
}

let shown: string[] = [];
let latest = 0;

/** Read what is wrong now and show it. */
export async function checkConditions(): Promise<void> {
  latest += 1;
  const call = latest;
  const answer = await apiGetTyped("/api/conditions", decodeConditions);
  if (answer === null) {
    return; // the line of the connection says it
  }
  const by = new Map<string, Condition[]>();
  for (const c of answer.conditions) {
    if (!SAID_ELSEWHERE.has(c.code)) {
      by.set(c.code, [...(by.get(c.code) ?? []), c]);
    }
  }
  const banners = await Promise.all(
    [...by].map(async ([code, all]) => ({
      code,
      text: await textOf(
        code,
        all.map((c) => c.id),
      ),
      warns: all.every((c) => c.level === "warning"),
    })),
  );
  if (call !== latest) {
    return; // a newer look says it
  }
  clearBannerCodes(
    GLOBAL_BANNER,
    shown.filter((code) => !by.has(code)),
  );
  shown = [...by.keys()];
  for (const { code, text, warns } of banners) {
    showBanner(GLOBAL_BANNER, code, text, warns ? "warning" : "error", warns);
  }
}

/** The first look waits until the page has loaded what its reader came for. What is red, runtime-health.ts sees at once. */
const FIRST_MS = 10_000;

/** Called once from app.ts. */
export function initConditions(): void {
  setTimeout(() => void checkConditions(), FIRST_MS);
  onSSE("conditions_changed", () => void checkConditions());
  onBus(BUS_RECONCILE, () => void checkConditions());
}
