// The banners over what is wrong with marotte itself: its databases, the folders it writes in and its key file. What is
// said elsewhere on the page has no banner here.

import { join as joinKey } from "@cplieger/keyenc";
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

/** What helps when a database does not open, by the reason. The log says it for the others. */
const HELPS: ReadonlyMap<string, string> = new Map([
  ["damaged", "The file is damaged. Stop marotte and bring a backup back."],
  [
    "missing",
    "The file is not there. Put it back in its place and restart the container, or stop marotte and bring a backup back.",
  ],
  [
    "log_alone",
    "The file is gone, and the log beside it can hold your newest changes. Put that same file back in its place. An older copy does not fit the log.",
  ],
  [
    "log_missing",
    "The log beside the file is missing, and it can hold your newest changes. Put that same log back in its place, or stop marotte and bring a backup back.",
  ],
  [
    "newer",
    "A newer version of marotte wrote the file. Start that version again, or stop marotte and run its command store back, which sets aside what was written since the update.",
  ],
  ["full", "The disk is full. Make room, then restart the container. A backup does not help."],
  [
    "read_only",
    "The disk or the folder is read-only. Make it writable, then restart the container.",
  ],
  ["next_start", "Restart the container."],
  [
    "no_access",
    "marotte may not read the file. Give it to marotte's user, then restart the container.",
  ],
]);

/** What each code says. `what` names all that have it for the reason `why`, and `base` is the database or the databases
 *  with that. */
const WORDS: Readonly<Record<string, (what: string, base: string, why: string) => string>> = {
  store_unreadable: (what, base, why) =>
    `marotte cannot open its ${base}, so it runs without ${what}, and no chat can start. It deleted nothing. ${HELPS.get(why) ?? "Look in the container's log for the reason, and restart the container once it is repaired."}`,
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

/** The last sentence of each other banner while only the running marotte has the key. */
const KEY_FIRST =
  "But put the key file back before you stop or restart marotte, or no saved sign-in opens any more.";

async function textOf(all: readonly [Condition, ...Condition[]]): Promise<string> {
  const { code, reason = "" } = all[0];
  const words = WORDS[code];
  if (words === undefined) {
    return `Something is wrong with marotte that this page has no words for (${code}). marotte's log says more.`;
  }
  if (code === "key_file_gone") {
    return words((await apiGetTyped("/api/key-file", decodeKeyFile))?.path ?? "its place", "", "");
  }
  const what = list.format(all.map((c) => NAMES.get(c.id) ?? c.id));
  return words(what, `${all.length > 1 ? "databases" : "database"} with ${what}`, reason);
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
  const keyAway = answer.conditions.some((c) => c.code === "key_file_gone");
  const by = new Map<string, [Condition, ...Condition[]]>();
  for (const c of answer.conditions) {
    if (SAID_ELSEWHERE.has(c.code)) {
      continue;
    }
    const banner = c.reason === undefined ? c.code : joinKey(c.code, c.reason);
    const same = by.get(banner);
    if (same === undefined) {
      by.set(banner, [c]);
    } else {
      same.push(c);
    }
  }
  const banners = await Promise.all(
    [...by].map(async ([banner, all]) => ({
      banner,
      text:
        (await textOf(all)) + (keyAway && all[0].code !== "key_file_gone" ? ` ${KEY_FIRST}` : ""),
      warns: all.every((c) => c.level === "warning"),
    })),
  );
  if (call !== latest) {
    return; // a newer look says it
  }
  clearBannerCodes(
    GLOBAL_BANNER,
    shown.filter((banner) => !by.has(banner)),
  );
  shown = [...by.keys()];
  for (const { banner, text, warns } of banners) {
    showBanner(GLOBAL_BANNER, banner, text, warns ? "warning" : "error", warns);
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
