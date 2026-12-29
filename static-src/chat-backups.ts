// Settings > General > Backup of the chats: which backups there are and what is wrong, read when the panel loads.

import { apiGetTyped } from "./api-client.js";
import { maybeEl } from "./dom.js";
import { formatSize } from "./files-shared.js";
import { formatDateClock } from "./locale-time.js";
import { decodeChatBackups } from "./wire/decoders.gen.js";
import type { ChatBackups } from "./types.js";

/** Read how the backups stand and say it under the switch. */
export async function loadChatBackups(): Promise<void> {
  const line = maybeEl("chat-backups-status");
  if (line === null) {
    return;
  }
  const b = await apiGetTyped<ChatBackups>("/api/backups", decodeChatBackups);
  line.textContent = b === null ? "How the backups stand could not be read." : backupsText(b);
}

/** Why the last night has none, by its code. */
const PROBLEMS: ReadonlyMap<string, string> = new Map([
  [
    "backup_failed",
    "The last backup failed. marotte's log says why, and it tries again every hour.",
  ],
  ["backup_late", "Last night's backup is missing. marotte tries again every hour."],
]);

export function backupsText(b: ChatBackups): string {
  const parts: string[] = [];
  const newest = b.backups[0];
  if (b.problem !== undefined) {
    parts.push(
      PROBLEMS.get(b.problem) ??
        "The folder of the backups could not be read. marotte's log says why.",
    );
  }
  if (b.running) {
    parts.push("A backup is being made now.");
  }
  if (newest === undefined) {
    parts.push("There is no backup yet.");
  } else {
    parts.push(
      `Last backup: ${formatDateClock(newest.made_at)}, ${formatSize(newest.bytes)}, in ${b.folder}.`,
    );
  }
  return parts.join(" ");
}
