// Settings > General > Backup of the chats: which backups there are and what is wrong, read when the panel loads.

import { apiGetTyped } from "./api-client.js";
import { maybeEl } from "./dom.js";
import { formatSize } from "./files-shared.js";
import { formatDateClock } from "./locale-time.js";
import { decodeChatBackups } from "./wire/decoders.gen.js";
import type { ChatBackups } from "./types.js";

/** How the backups stand, null when nobody could look. */
export function readChatBackups(): Promise<ChatBackups | null> {
  return apiGetTyped<ChatBackups>("/api/backups", decodeChatBackups);
}

/** Read how the backups stand and say it under the switch. */
export async function loadChatBackups(): Promise<void> {
  const line = maybeEl("chat-backups-status");
  if (line === null) {
    return;
  }
  const b = await readChatBackups();
  line.textContent = b === null ? "How the backups stand could not be read." : backupsText(b);
}

/** Why the last night has none, by its code. */
const PROBLEMS: ReadonlyMap<string, string> = new Map([
  [
    "backup_failed",
    "The last backup of the chats failed. marotte's log says why, and it tries again every 15 minutes.",
  ],
  [
    "backup_late",
    "Last night's backup of the chats is missing. marotte tries again every 15 minutes.",
  ],
  ["backup_unreadable", "The folder of the backups could not be read. marotte's log says why."],
]);

export function problemText(code: string): string {
  return PROBLEMS.get(code) ?? "Something is wrong with the backups. marotte's log says what.";
}

export function backupsText(b: ChatBackups): string {
  const parts: string[] = [];
  if (b.problem !== undefined) {
    parts.push(problemText(b.problem));
  }
  if (b.running) {
    parts.push("A backup is being made now.");
  }
  if (b.last === undefined) {
    if (b.problem !== "backup_unreadable") {
      parts.push("There is no backup yet.");
    }
  } else {
    parts.push(
      `Last backup: ${formatDateClock(b.last.made_at)}, ${formatSize(b.last.bytes)}, in ${b.folder}.`,
    );
  }
  return parts.join(" ");
}
